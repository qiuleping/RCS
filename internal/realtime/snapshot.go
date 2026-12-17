package realtime

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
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
	alarms, err := s.ListAlarms(ctx, mapID, nil, nil, "", "", time.Time{})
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
		Values: map[string]any{"event": string(raw), "type": ev.Type}}).Err()
}

// CursorValid 判断续传游标是否仍在 Stream 保留窗口内；早于起点时应回退快照（api-contract 6.4）。
func CursorValid(ctx context.Context, c *redis.Client, env, mapID, since string) bool {
	if since == "" {
		return false
	}
	info, err := c.XInfoStream(ctx, rdb.RTStreamKey(env, mapID)).Result()
	if err != nil || info.FirstEntry.ID == "" {
		return false
	}
	return since >= info.FirstEntry.ID
}

// ReadSince 供轮询兜底：XRANGE 读取 since 之后的事件。
func ReadSince(ctx context.Context, c *redis.Client, env, mapID, since string, limit int64) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	start := "(" + since
	if since == "" {
		start = "-"
	}
	msgs, err := c.XRangeN(ctx, rdb.RTStreamKey(env, mapID), start, "+", limit).Result()
	if err != nil {
		return nil, err
	}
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
	return out, nil
}
