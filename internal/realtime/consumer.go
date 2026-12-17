package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/redis/go-redis/v9"
)

// Consumer 把领域事件流（ev:vehicle / ev:task / ev:resource / ev:alarm / ev:map）
// 按契约 C-08 映射为 WS topic，写入 rt:stream:{map} 并广播（architecture 7.6）。
type Consumer struct {
	RDB    *redis.Client
	Env    string
	Hub    *Hub
	Logger *slog.Logger
	MaxLen int64
}

type domainEnvelope struct {
	EventID    string         `json:"eventId"`
	Type       string         `json:"type"`
	MapID      string         `json:"mapId"`
	OccurredAt string         `json:"occurredAt"`
	Payload    map[string]any `json:"payload"`
}

func (c *Consumer) Run(ctx context.Context) {
	last := map[string]string{}
	for {
		if err := c.refreshKeys(ctx, last); err != nil {
			c.Logger.Warn("scan streams failed", "err", err)
		}
		if len(last) == 0 {
			sleep(ctx, time.Second)
			continue
		}
		keys := make([]string, 0, len(last))
		ids := make([]string, 0, len(last))
		for k, id := range last {
			keys = append(keys, k)
			ids = append(ids, id)
		}
		res, err := c.RDB.XRead(ctx, &redis.XReadArgs{Block: 1500 * time.Millisecond, Count: 200, Streams: append(keys, ids...)}).Result()
		if err != nil {
			if err == redis.Nil || strings.Contains(err.Error(), "context") {
				continue
			}
			c.Logger.Warn("xread failed", "err", err)
			sleep(ctx, time.Second)
			continue
		}
		for _, stream := range res {
			for _, msg := range stream.Messages {
				last[stream.Stream] = msg.ID
				c.forward(ctx, msg)
			}
		}
	}
}

func (c *Consumer) refreshKeys(ctx context.Context, last map[string]string) error {
	patterns := []string{
		rdb.Key(c.Env, "stream", "ev:vehicle", "*"),
		rdb.Key(c.Env, "stream", "ev:task", "*"),
		rdb.Key(c.Env, "stream", "ev:resource", "*"),
		rdb.Key(c.Env, "stream", "ev:alarm", "*"),
		rdb.Key(c.Env, "stream", "ev:map", "*"),
	}
	for _, p := range patterns {
		var cursor uint64
		for {
			keys, next, err := c.RDB.Scan(ctx, cursor, p, 100).Result()
			if err != nil {
				return err
			}
			for _, k := range keys {
				if _, ok := last[k]; !ok {
					last[k] = "$"
				}
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}
	return nil
}

// topicFor 领域事件 type → WS topic（api-contract 6.3 映射表）。
func topicFor(domainType string) []string {
	switch domainType {
	case "vehicle.telemetry":
		return []string{"vehicle.position"}
	case "vehicle.status":
		return []string{"vehicle.status"}
	case "vehicle.fault":
		return []string{"vehicle.status", "alarm"}
	case "order.ack", "vehicle.control", "vehicle.command":
		return []string{"vehicle.command"}
	case "task.created", "task.stage_changed", "task.terminal":
		return []string{"task.status"}
	case "resource.state", "resource.occupied":
		return []string{"resource.state"}
	case "elevator.phase", "elevator.state":
		return []string{"elevator.state"}
	case "map.published":
		return []string{"map.published"}
	case "area.state":
		return []string{"area.state"}
	case "alarm", "alarm.raise", "alarm.ack", "alarm.close", "alarm.suppress", "alarm.notify":
		return []string{"alarm"}
	}
	return nil
}

func (c *Consumer) forward(ctx context.Context, msg redis.XMessage) {
	raw, _ := msg.Values["event"].(string)
	if raw == "" {
		return
	}
	var env domainEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return
	}
	if env.MapID == "" {
		return
	}
	ts := env.OccurredAt
	if ts == "" {
		ts = time.Now().Format("2006-01-02T15:04:05.000-07:00")
	}
	topics := topicFor(env.Type)
	for i, topic := range topics {
		eventID := env.EventID
		if i > 0 {
			eventID = env.EventID + "-" + topic
		}
		ev := Event{EventID: eventID, Topic: topic, MapID: env.MapID, TS: ts, Data: env.Payload}
		if ev.Data == nil {
			ev.Data = map[string]any{}
		}
		if c.MaxLen > 0 {
			_ = AppendRT(ctx, c.RDB, c.Env, ev, c.MaxLen)
		}
		c.Hub.Broadcast(ev)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
