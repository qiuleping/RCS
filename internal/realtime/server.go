package realtime

import (
	"context"
	"encoding/json"
	"errors"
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

// 服务端可推送 topic（api-contract 6.3）。
var allowedTopics = map[string]bool{
	"vehicle.position": true, "vehicle.status": true, "vehicle.command": true,
	"task.status": true, "resource.state": true, "elevator.state": true,
	"alarm": true, "map.published": true, "area.state": true,
}

// clientMsg 订阅/续传帧。兼容旧前端 action/mapIds，但契约字段 type/topics/mapId 优先（I-01）。
type clientMsg struct {
	Type        string   `json:"type"`
	Action      string   `json:"action"`
	Topics      []string `json:"topics"`
	MapID       string   `json:"mapId"`
	MapIDs      []string `json:"mapIds"`
	FloorIDs    []int    `json:"floorIds"`
	AreaIDs     []string `json:"areaIds"`
	LastEventID string   `json:"lastEventId"`
}

// Handler 提供 /ws/v1：ticket → hello → subscribe → snapshot/增量 batch（api-contract 6）。
func Handler(hub *Hub, snapshot func(context.Context, string) (*Snapshot, error),
	consume func(context.Context, string) (string, error),
	replay func(context.Context, string, string) ([]Event, error), logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 先升级再校验票据：契约 6.5 要求鉴权失败以 WS 关闭码 4401 结束（而非 HTTP 401）。
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.Warn("ws upgrade failed", "err", err)
			return
		}
		ticket := r.URL.Query().Get("ticket")
		if ticket == "" {
			closeWS(conn, 4401, "missing ticket")
			return
		}
		user, err := consume(r.Context(), ticket)
		if err != nil {
			code := 4401
			reason := "invalid ticket"
			if errors.Is(err, ErrTicketExpired) {
				code, reason = 4408, "ticket expired"
			} else if !errors.Is(err, ErrTicketInvalid) {
				code, reason = 4500, "auth backend error"
			}
			closeWS(conn, code, reason)
			return
		}
		c := &client{conn: conn, topics: map[string]bool{}, floors: map[int]bool{}, areas: map[string]bool{},
			send: make(chan []byte, 256), ctrl: make(chan []byte, ctrlQueue), wake: make(chan struct{}, 1), user: user,
			connID: "ws-" + time.Now().Format("20060102150405.000000")}
		hub.Add(c)
		c.sendMessage(map[string]any{"type": "hello", "connectionId": c.connID,
			"serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00"), "heartbeatSec": 25})
		go c.writeLoop()

		_ = conn.SetReadDeadline(time.Now().Add(75 * time.Second))
		conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(75 * time.Second)) })
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				break
			}
			_ = conn.SetReadDeadline(time.Now().Add(75 * time.Second))
			var msg clientMsg
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			typ := msg.Type
			if typ == "" {
				typ = msg.Action
			}
			switch typ {
			case "subscribe":
				mapID := msg.MapID
				if mapID == "" && len(msg.MapIDs) > 0 {
					mapID = msg.MapIDs[0]
				}
				if mapID == "" {
					c.sendError("RCS-1001", "mapId 必填")
					continue
				}
				topics := make(map[string]bool, len(msg.Topics))
				for _, t := range msg.Topics {
					if allowedTopics[t] {
						topics[t] = true
					}
				}
				if len(msg.Topics) > 0 && len(topics) == 0 {
					c.sendError("RCS-1001", "topics 均不在契约主题内")
					continue
				}
				c.mu.Lock()
				c.mapID = mapID
				c.topics = topics
				c.floors = make(map[int]bool, len(msg.FloorIDs))
				for _, f := range msg.FloorIDs {
					c.floors[f] = true
				}
				c.areas = make(map[string]bool, len(msg.AreaIDs))
				for _, a := range msg.AreaIDs {
					c.areas[a] = true
				}
				c.mu.Unlock()
				if msg.LastEventID != "" && replay != nil {
					if events, err := replay(r.Context(), mapID, msg.LastEventID); err == nil && len(events) > 0 {
						c.sendMessage(map[string]any{"type": "batch", "events": events})
						continue
					}
				}
				sendSnapshot(r.Context(), c, snapshot, mapID)
			case "unsubscribe":
				c.mu.Lock()
				c.topics = map[string]bool{}
				c.mapID = ""
				c.mu.Unlock()
			case "resume":
				c.mu.Lock()
				mapID := c.mapID
				c.mu.Unlock()
				if mapID == "" {
					c.sendError("RCS-1001", "尚未订阅地图")
					continue
				}
				if replay == nil {
					sendSnapshot(r.Context(), c, snapshot, mapID)
					continue
				}
				events, err := replay(r.Context(), mapID, msg.LastEventID)
				if err != nil || len(events) == 0 {
					sendSnapshot(r.Context(), c, snapshot, mapID)
					continue
				}
				c.sendMessage(map[string]any{"type": "batch", "events": events})
			case "ping":
				c.sendMessage(map[string]any{"type": "pong", "serverTime": time.Now().Format("2006-01-02T15:04:05.000-07:00")})
			}
		}
		hub.Remove(c)
		_ = conn.Close()
	})
}

func sendSnapshot(ctx context.Context, c *client, snapshot func(context.Context, string) (*Snapshot, error), mapID string) {
	if snapshot == nil {
		return
	}
	snap, err := snapshot(ctx, mapID)
	if err != nil {
		c.sendError("RCS-6001", "快照生成失败")
		return
	}
	c.sendMessage(map[string]any{"type": "snapshot", "mapId": mapID,
		"snapshotEventId": snap.SnapshotEventID, "data": snap})
}

func (c *client) sendError(code, message string) {
	c.sendMessage(map[string]any{"type": "error", "code": code, "message": message})
}

func closeWS(conn *websocket.Conn, code int, reason string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	_ = conn.Close()
}
