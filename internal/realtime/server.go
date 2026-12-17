package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 8192,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// subscribeMsg 兼容契约首帧（type/topics/mapId/...）与历史 action/mapIds 客户端。
type subscribeMsg struct {
	Type        string   `json:"type"`
	Action      string   `json:"action"`
	Topics      []string `json:"topics"`
	MapID       string   `json:"mapId"`
	MapIDs      []string `json:"mapIds"`
	FloorIDs    []int    `json:"floorIds"`
	AreaIDs     []string `json:"areaIds"`
	LastEventID string   `json:"lastEventId"`
}

// ReplayFunc 从 rt:stream 重放指定游标之后的事件；valid=false 表示游标早于 Stream 起点。
type ReplayFunc func(ctx context.Context, mapID, since string) ([]Event, bool, error)

// Handler 提供 /ws/v1：ticket 一次性校验 → 订阅（主题/地图/楼层/区域）→ 快照或续传 + 增量事件。
func Handler(hub *Hub, snapshot func(context.Context, string) (*Snapshot, error), consume func(context.Context, string) (string, error),
	replay ReplayFunc, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ticket := r.URL.Query().Get("ticket")
		if ticket == "" {
			http.Error(w, "missing ticket", http.StatusUnauthorized)
			return
		}
		user, err := consume(r.Context(), ticket)
		if err != nil {
			http.Error(w, "invalid ticket", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.Warn("ws upgrade failed", "err", err)
			return
		}
		c := &client{conn: conn, mapID: "", topics: map[string]bool{}, floors: map[int]bool{},
			areas: map[string]bool{}, send: make(chan []byte, 256), user: user}
		hub.Add(c)
		c.sendJSON(map[string]any{"type": "hello", "connectionId": "ws-" + uuid.NewString(), "serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00"),
			"heartbeatSec": 25, "protocol": "1.0", "user": user})
		go c.writeLoop()

		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(90 * time.Second)) })
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				break
			}
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			var msg subscribeMsg
			if err := json.Unmarshal(raw, &msg); err != nil {
				c.sendJSON(map[string]any{"type": "error", "code": "RCS-1001", "message": "消息不是合法 JSON"})
				continue
			}
			kind := msg.Type
			if kind == "" {
				kind = msg.Action
			}
			switch kind {
			case "subscribe":
				mapID := msg.MapID
				if mapID == "" && len(msg.MapIDs) > 0 {
					mapID = msg.MapIDs[0]
				}
				if mapID == "" {
					c.sendJSON(map[string]any{"type": "error", "code": "RCS-1001", "message": "mapId 不能为空"})
					continue
				}
				c.mu.Lock()
				c.mapID = mapID
				c.topics = map[string]bool{}
				for _, t := range msg.Topics {
					c.topics[t] = true
				}
				if len(msg.Topics) == 0 {
					for _, t := range []string{"vehicle.position", "vehicle.status", "vehicle.command", "task.status",
						"resource.state", "elevator.state", "alarm", "map.published", "area.state"} {
						c.topics[t] = true
					}
				}
				c.floors = map[int]bool{}
				for _, f := range msg.FloorIDs {
					c.floors[f] = true
				}
				c.areas = map[string]bool{}
				for _, a := range msg.AreaIDs {
					c.areas[a] = true
				}
				c.lastID = msg.LastEventID
				c.mu.Unlock()

				if msg.LastEventID != "" && replay != nil {
					events, valid, err := replay(r.Context(), mapID, msg.LastEventID)
					if err == nil && valid {
						for _, ev := range events {
							hub.BroadcastTo(c, ev)
						}
						c.sendJSON(map[string]any{"type": "resumed", "mapId": mapID, "replayed": len(events), "lastEventId": lastID(events, msg.LastEventID)})
						continue
					}
				}
				sendSnapshot(c, snapshot, r.Context(), mapID)
			case "unsubscribe":
				c.mu.Lock()
				for _, id := range msg.MapIDs {
					if c.mapID == id {
						c.mapID = ""
					}
				}
				if msg.MapID != "" && c.mapID == msg.MapID {
					c.mapID = ""
				}
				c.mu.Unlock()
			case "resume":
				c.mu.Lock()
				mapID := c.mapID
				if mapID == "" {
					mapID = msg.MapID
				}
				since := msg.LastEventID
				c.mu.Unlock()
				if mapID == "" || since == "" || replay == nil {
					sendSnapshot(c, snapshot, r.Context(), mapID)
					continue
				}
				events, valid, err := replay(r.Context(), mapID, since)
				if err != nil || !valid {
					sendSnapshot(c, snapshot, r.Context(), mapID)
					continue
				}
				for _, ev := range events {
					hub.BroadcastTo(c, ev)
				}
				c.sendJSON(map[string]any{"type": "resumed", "mapId": mapID, "replayed": len(events), "lastEventId": lastID(events, since)})
			case "ping":
				c.sendJSON(map[string]any{"type": "pong", "serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00")})
			default:
				c.sendJSON(map[string]any{"type": "error", "code": "RCS-1001", "message": "未知消息类型: " + kind})
			}
		}
		hub.Remove(c)
		_ = conn.Close()
	})
}

func sendSnapshot(c *client, snapshot func(context.Context, string) (*Snapshot, error), ctx context.Context, mapID string) {
	if snapshot == nil || mapID == "" {
		return
	}
	snap, err := snapshot(ctx, mapID)
	if err != nil {
		c.sendJSON(map[string]any{"type": "error", "code": "RCS-6001", "message": "快照不可用"})
		return
	}
	c.sendJSON(map[string]any{"type": "snapshot", "mapId": mapID, "snapshotEventId": snap.SnapshotEventID, "data": snap})
}

func lastID(events []Event, fallback string) string {
	if len(events) == 0 {
		return fallback
	}
	return events[len(events)-1].EventID
}

// FilteredBroadcast 只向订阅了对应地图的客户端推送（保留兼容入口）。
func (h *Hub) FilteredBroadcast(ev Event) { h.Broadcast(ev) }

// BroadcastTo 向单客户端投递（续传补发，复用统一封包与过滤）。
func (h *Hub) BroadcastTo(c *client, ev Event) {
	wrapped, ok := wrapEvent(ev)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.accepts(ev) {
		return
	}
	c.pending = append(c.pending, wrapped)
	if len(c.pending) > 256 {
		c.pending = c.pending[len(c.pending)-128:]
		c.degraded = true
	}
}
