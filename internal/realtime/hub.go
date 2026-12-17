package realtime

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Event 是前端推送的统一事件（api-contract /ws/v1）。
type Event struct {
	EventID    string         `json:"eventId"`
	Type       string         `json:"type"`
	MapID      string         `json:"mapId"`
	OccurredAt string         `json:"occurredAt"`
	Payload    map[string]any `json:"payload"`
}

type client struct {
	conn    *websocket.Conn
	mu      sync.Mutex
	maps    map[string]bool
	send    chan []byte
	closed  bool
	user    string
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

func (h *Hub) Broadcast(ev Event) {
	raw, err := json.Marshal(map[string]any{"type": "event", "event": ev})
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			continue
		}
		// 仅向订阅该地图的客户端推送（api-contract 6.1）。
		if ev.MapID != "" && !c.maps[ev.MapID] {
			c.mu.Unlock()
			continue
		}
		select {
		case c.send <- raw:
		default:
			// 慢消费者丢弃，避免阻塞调度（实时以快照补偿）
		}
		c.mu.Unlock()
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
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

var _ = context.Background
