package realtime

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Event 是领域事件在实时通道的内部表示；对外按 api-contract 6.3 转为 topic/data 封包。
type Event struct {
	EventID    string         `json:"eventId"`
	Type       string         `json:"type"`
	MapID      string         `json:"mapId"`
	OccurredAt string         `json:"occurredAt"`
	Payload    map[string]any `json:"payload"`
}

type client struct {
	conn     *websocket.Conn
	mu       sync.Mutex
	mapID    string
	topics   map[string]bool
	floors   map[int]bool
	areas    map[string]bool
	lastID   string
	send     chan []byte
	closed   bool
	user     string
	pending  []map[string]any
	degraded bool
	degAt    time.Time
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
	if !c.closed {
		c.closed = true
		close(c.send)
	}
	c.mu.Unlock()
}

// Broadcast 按契约 topic/map/楼层/区域过滤后投递；慢消费者下发 degraded(queue_overflow)。
func (h *Hub) Broadcast(ev Event) {
	wrapped, ok := wrapEvent(ev)
	if !ok {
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
		if !c.accepts(ev) {
			c.mu.Unlock()
			continue
		}
		c.pending = append(c.pending, wrapped)
		if len(c.pending) > 256 {
			c.pending = c.pending[len(c.pending)-128:]
			c.degraded = true
		}
		if c.lastID == "" || ev.EventID > c.lastID {
			c.lastID = ev.EventID
		}
		c.mu.Unlock()
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// accepts 判断客户端过滤条件（mapId/topics/floorIds/areaIds，api 546-561）。
func (c *client) accepts(ev Event) bool {
	topic := topicOf(ev.Type)
	if topic == "" {
		return false
	}
	if c.mapID != "" && ev.MapID != "" && ev.MapID != c.mapID {
		return false
	}
	if len(c.topics) > 0 && !c.topics[topic] {
		return false
	}
	if len(c.floors) > 0 {
		if f, ok := toInt(ev.Payload["floorId"], ev.Payload["layer"]); ok && f > 0 && !c.floors[f] {
			return false
		}
		if p, ok := ev.Payload["position"].(map[string]any); ok {
			if f, ok := toInt(p["floorId"]); ok && f > 0 && !c.floors[f] {
				return false
			}
		}
	}
	if len(c.areas) > 0 {
		area, _ := ev.Payload["areaId"].(string)
		if area == "" {
			if p, ok := ev.Payload["position"].(map[string]any); ok {
				area, _ = p["areaId"].(string)
			}
		}
		if area != "" && !c.areas[area] {
			return false
		}
	}
	return true
}

// wrapEvent 按 api-contract 6.3 转换事件封包：{type,eventId,topic,mapId,ts,data}。
func wrapEvent(ev Event) (map[string]any, bool) {
	topic := topicOf(ev.Type)
	if topic == "" {
		return nil, false
	}
	data := map[string]any{}
	for k, v := range ev.Payload {
		data[k] = v
	}
	// 位置事件按契约展开 x/y/yaw/floorId/areaId（源事件为嵌套 position）
	if p, ok := data["position"].(map[string]any); ok {
		for _, key := range []string{"x", "y", "yaw", "floorId", "areaId", "stationId"} {
			if v, ok := p[key]; ok {
				data[key] = v
			}
		}
	}
	if topic == "elevator.state" && data["commState"] == nil {
		data["commState"] = "online"
	}
	ts := ev.OccurredAt
	if ts == "" {
		ts = time.Now().Format("2006-01-02T15:04:05.000-07:00")
	}
	return map[string]any{"type": "event", "eventId": ev.EventID, "topic": topic, "mapId": ev.MapID, "ts": ts, "data": data}, true
}

// topicOf 领域事件类型 → 契约 topic（api-contract 6.3；C-08 待契约补充映射表）。
func topicOf(domainType string) string {
	switch domainType {
	case "vehicle.telemetry", "vehicle.arrived", "vehicle.node_reached", "vehicle.position":
		return "vehicle.position"
	case "vehicle.status", "vehicle.fault":
		return "vehicle.status"
	case "vehicle.command", "order.ack":
		return "vehicle.command"
	case "task.created", "task.stage_changed", "task.terminal", "task.priority_changed":
		return "task.status"
	case "resource.state":
		return "resource.state"
	case "elevator.state", "elevator.phase":
		return "elevator.state"
	case "alarm":
		return "alarm"
	case "map.published":
		return "map.published"
	case "area.state":
		return "area.state"
	}
	return ""
}

func toInt(values ...any) (int, bool) {
	for _, v := range values {
		switch n := v.(type) {
		case float64:
			return int(n), true
		case int:
			return n, true
		case int64:
			return int(n), true
		}
	}
	return 0, false
}

// writeLoop 以 50ms 窗口合并推送（api-contract 6.2 batch/backpressure）。
func (c *client) writeLoop() {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-tick.C:
			c.flush()
		case <-ping.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case raw, ok := <-c.send:
			if !ok {
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				return
			}
		}
	}
}

func (c *client) flush() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	events := c.pending
	c.pending = nil
	degraded := c.degraded && time.Since(c.degAt) > 5*time.Second
	if degraded {
		c.degAt = time.Now()
	}
	c.mu.Unlock()
	if degraded {
		c.sendJSON(map[string]any{"type": "degraded", "mode": "polling", "pollIntervalMs": 3000,
			"reason": "queue_overflow", "serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00")})
	}
	if len(events) == 0 {
		return
	}
	if len(events) == 1 {
		c.sendJSON(events[0])
		return
	}
	c.sendJSON(map[string]any{"type": "batch", "events": events})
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
