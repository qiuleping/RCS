package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/rdb"
)

// Consumer 把领域事件流（ev:vehicle / ev:task / ev:resource / ev:alarm / ev:map）
// 聚合为前端事件流 rt:stream:{mapId}，并广播给 WS 客户端（architecture 7.6）。
type Consumer struct {
	RDB    *redis.Client
	Env    string
	Hub    *Hub
	Logger *slog.Logger
	MaxLen int64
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
				c.forward(ctx, stream.Stream, msg)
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

func (c *Consumer) forward(ctx context.Context, stream string, msg redis.XMessage) {
	raw, _ := msg.Values["event"].(string)
	if raw == "" {
		return
	}
	var env struct {
		EventID    string         `json:"eventId"`
		Type       string         `json:"type"`
		MapID      string         `json:"mapId"`
		OccurredAt string         `json:"occurredAt"`
		Payload    map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return
	}
	if env.MapID == "" {
		return
	}
	ev := Event{EventID: env.EventID, Type: env.Type, MapID: env.MapID, OccurredAt: env.OccurredAt, Payload: env.Payload}
	if ev.OccurredAt == "" {
		ev.OccurredAt = time.Now().Format("2006-01-02T15:04:05.000-07:00")
	}
	if c.MaxLen > 0 {
		_ = AppendRT(ctx, c.RDB, c.Env, ev, c.MaxLen)
	}
	c.Hub.Broadcast(ev)
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
