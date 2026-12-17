package realtime

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
	"github.com/redis/go-redis/v9"
)

type Snapshot struct {
	ServerTime      string               `json:"serverTime"`
	SnapshotEventID string               `json:"snapshotEventId"`
	MapID           string               `json:"mapId"`
	Overview        *store.Overview      `json:"overview,omitempty"`
	Vehicles        []store.Vehicle      `json:"vehicles"`
	Tasks           []store.TaskListItem `json:"tasks"`
	Alarms          []store.Alarm        `json:"alarms"`
	Resources       []store.Resource     `json:"resources"`
	Elevators       []store.ElevatorView `json:"elevators"`
}

func BuildSnapshot(ctx context.Context, s *store.Store, mapID string) (*Snapshot, error) {
	ov, err := s.Overview(ctx, mapID)
	if err != nil {
		return nil, err
	}
	vehicles, err := s.ListVehicles(ctx, mapID, nil, "", "", 0)
	if err != nil {
		return nil, err
	}
	tasks, _, _, _, err := s.ListTasks(ctx, store.TaskFilter{MapID: mapID, Limit: 200})
	if err != nil {
		return nil, err
	}
	alarms, err := s.ListAlarms(ctx, store.AlarmFilter{MapID: mapID, Limit: 100})
	if err != nil {
		return nil, err
	}
	resources, err := s.ListResources(ctx, mapID, "", "")
	if err != nil {
		return nil, err
	}
	elevators, err := s.ListElevators(ctx, mapID)
	if err != nil {
		return nil, err
	}
	return &Snapshot{ServerTime: store.NowISO(), SnapshotEventID: "snap-" + time.Now().Format("20060102150405.000"),
		MapID: mapID, Overview: ov, Vehicles: vehicles, Tasks: tasks, Alarms: alarms, Resources: resources, Elevators: elevators}, nil
}

// AppendRT 把事件写入前端可回放的实时流（有界长度）。
func AppendRT(ctx context.Context, c *redis.Client, env string, ev Event, maxLen int64) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return c.XAdd(ctx, &redis.XAddArgs{Stream: rdb.RTStreamKey(env, ev.MapID), MaxLen: maxLen, Approx: true,
		Values: map[string]any{"event": string(raw), "type": ev.Topic}}).Err()
}

// ReadSince 断线续传：lastEventId 为事件 ID（契约 6.1/6.4），
// 扫描 rt:stream 找到该事件后返回其后的增量；找不到返回空由调用方下发 snapshot。
func ReadSince(ctx context.Context, c *redis.Client, env, mapID, since string, limit int64) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if since == "" {
		msgs, err := c.XRangeN(ctx, rdb.RTStreamKey(env, mapID), "-", "+", limit).Result()
		if err != nil {
			return nil, err
		}
		return decodeEvents(msgs), nil
	}
	// 兼容旧客户端以 Redis Stream ID 作为游标。
	if isStreamID(since) {
		msgs, err := c.XRangeN(ctx, rdb.RTStreamKey(env, mapID), "("+since, "+", limit).Result()
		if err != nil {
			return nil, err
		}
		return decodeEvents(msgs), nil
	}
	msgs, err := c.XRangeN(ctx, rdb.RTStreamKey(env, mapID), "-", "+", 5000).Result()
	if err != nil {
		return nil, err
	}
	for i, m := range msgs {
		raw, ok := m.Values["event"].(string)
		if !ok {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		if ev.EventID == since {
			return decodeEvents(msgs[i+1:]), nil
		}
	}
	return nil, nil
}

func decodeEvents(msgs []redis.XMessage) []Event {
	out := make([]Event, 0, len(msgs))
	for _, m := range msgs {
		raw, ok := m.Values["event"].(string)
		if !ok {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(raw), &ev); err == nil {
			out = append(out, ev)
		}
	}
	return out
}

func isStreamID(s string) bool {
	dash := strings.IndexByte(s, '-')
	if dash <= 0 || dash == len(s)-1 {
		return false
	}
	for i, r := range s {
		if i == dash {
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
