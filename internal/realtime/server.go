package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 8192,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

type subscribeMsg struct {
	Action string   `json:"action"`
	MapIDs []string `json:"mapIds"`
}

// Handler 提供 /ws/v1：ticket 一次性校验 → 订阅地图 → 快照 + 增量事件。
func Handler(hub *Hub, snapshot func(context.Context, string) (*Snapshot, error), consume func(context.Context, string) (string, error), logger *slog.Logger) http.Handler {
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
		c := &client{conn: conn, maps: map[string]bool{}, send: make(chan []byte, 256), user: user}
		hub.Add(c)
		c.sendJSON(map[string]any{"type": "hello", "serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00"), "protocol": "1.0", "user": user})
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
				continue
			}
			switch msg.Action {
			case "subscribe":
				for _, id := range msg.MapIDs {
					c.maps[id] = true
					if snapshot != nil {
						if snap, err := snapshot(r.Context(), id); err == nil {
							c.sendJSON(map[string]any{"type": "snapshot", "mapId": id, "data": snap})
						}
					}
				}
			case "unsubscribe":
				for _, id := range msg.MapIDs {
					delete(c.maps, id)
				}
			case "ping":
				c.sendJSON(map[string]any{"type": "pong", "serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00")})
			}
		}
		hub.Remove(c)
		_ = conn.Close()
	})
}

// FilteredBroadcast 只向订阅了对应地图的客户端推送（当前 Hub 采用全量广播 + 前端过滤，保留接口便于扩展）。
func (h *Hub) FilteredBroadcast(ev Event) { h.Broadcast(ev) }
