package realtime

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Event 是 WS 推送事件（api-contract 6.3）：topic 是前端分支的唯一依据。
type Event struct {
	EventID string         `json:"eventId"`
	Topic   string         `json:"topic"`
	MapID   string         `json:"mapId"`
	TS      string         `json:"ts"`
	Data    map[string]any `json:"data"`
}

const (
	batchWindow   = 50 * time.Millisecond
	maxPending    = 2000
	dropOldAbove  = 500
	degradedAfter = 500
)

type client struct {
	conn     *websocket.Conn
	mu       sync.Mutex
	topics   map[string]bool
	mapID    string
	floors   map[int]bool
	areas    map[string]bool
	send     chan []byte
	wake     chan struct{}
	pending  []Event
	closed   bool
	user     string
	connID   string
	degraded bool
}

type Hub struct {
	mu      sync.RWMutex
	clients map[*client]bool
}

func NewHub() *Hub { return &Hub{clients: map[*client]bool{}} }

func (h *Hub) Add(c *client) {
	h.mu.Lock()
	h.clients[c] = true
	h.mu.Unlock()
}

func (h *Hub) Remove(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	c.mu.Lock()
	c.closed = true
	close(c.send)
	c.mu.Unlock()
}

// Broadcast 把增量事件投递到各连接的 50ms 合并窗口（api-contract 6.2 batch）。
func (h *Hub) Broadcast(ev Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		c.enqueue(ev)
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func (c *client) enqueue(ev Event) {
	if !c.match(ev) {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if ev.Topic == "vehicle.position" {
		if vid, ok := ev.Data["vehicleId"].(string); ok && vid != "" {
			for i := len(c.pending) - 1; i >= 0; i-- {
				if c.pending[i].Topic == "vehicle.position" && c.pending[i].Data["vehicleId"] == vid {
					c.pending[i] = ev // 同车位置合并为最新
					c.mu.Unlock()
					select {
					case c.wake <- struct{}{}:
					default:
					}
					return
				}
			}
		}
	}
	if len(c.pending) >= dropOldAbove && ev.Topic == "vehicle.position" {
		c.dropOldestPositionLocked()
	}
	if len(c.pending) >= maxPending {
		// 先丢最旧位置事件；任务/告警等关键事件不得丢弃（api-contract 6.4）。
		c.dropAllPositionsLocked()
		if len(c.pending) >= maxPending {
			c.mu.Unlock()
			c.sendMessage(map[string]any{"type": "degraded", "mode": "polling", "pollIntervalMs": 3000,
				"reason": "queue_overflow"})
			return
		}
	}
	c.pending = append(c.pending, ev)
	overflow := len(c.pending) >= degradedAfter && !c.degraded
	if overflow {
		c.degraded = true
	}
	c.mu.Unlock()
	if overflow {
		c.sendMessage(map[string]any{"type": "degraded", "mode": "polling", "pollIntervalMs": 3000,
			"reason": "queue_overflow"})
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) dropOldestPositionLocked() {
	for i, ev := range c.pending {
		if ev.Topic == "vehicle.position" {
			c.pending = append(c.pending[:i], c.pending[i+1:]...)
			return
		}
	}
	c.pending = c.pending[1:]
}

func (c *client) dropAllPositionsLocked() {
	out := c.pending[:0]
	for _, ev := range c.pending {
		if ev.Topic != "vehicle.position" {
			out = append(out, ev)
		}
	}
	c.pending = out
}

func (c *client) match(ev Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.mapID == "" {
		return false
	}
	if ev.MapID != c.mapID {
		return false
	}
	if len(c.topics) > 0 && !c.topics[ev.Topic] {
		return false
	}
	if ev.Data != nil {
		if len(c.floors) > 0 {
			if f, ok := numOf(ev.Data["floorId"]); ok && !c.floors[int(f)] {
				return false
			}
		}
		if len(c.areas) > 0 {
			if a, ok := ev.Data["areaId"].(string); ok && a != "" && !c.areas[a] {
				return false
			}
		}
	}
	return true
}

func numOf(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func (c *client) takeBatch() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) == 0 {
		return nil
	}
	out := c.pending
	c.pending = nil
	c.degraded = false
	return out
}

func (c *client) writeLoop() {
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case raw, ok := <-c.send:
			if !ok {
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				return
			}
		case <-c.wake:
			timer := time.NewTimer(batchWindow)
		wait:
			for {
				select {
				case <-timer.C:
					break wait
				case <-c.wake:
					// 合并窗口内继续累积
				}
			}
			events := c.takeBatch()
			if len(events) == 0 {
				continue
			}
			raw, err := json.Marshal(map[string]any{"type": "batch", "events": events})
			if err != nil {
				continue
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				return
			}
		case <-ping.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (c *client) sendJSON(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.send <- raw:
	default:
	}
}

func (c *client) sendMessage(v any) { c.sendJSON(v) }
