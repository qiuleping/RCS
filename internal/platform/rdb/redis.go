package rdb

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/redis/go-redis/v9"
)

// Key 统一键前缀：rcs:{env}:{用途}:{域}:{标识}（data-model 5.1）
func Key(env, purpose, domain, id string) string {
	return fmt.Sprintf("rcs:%s:%s:%s:%s", env, purpose, domain, id)
}

// TTLJitter 为 TTL 增加 ±10% 抖动，避免集中过期（R6）。
func TTLJitter(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return ttl
	}
	delta := float64(ttl) * 0.1
	return ttl + time.Duration((rand.Float64()*2-1)*delta)
}

func Connect(ctx context.Context, addr, password string, db int) (*redis.Client, error) {
	c := redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: db})
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx).Err(); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// StreamKey 返回某类事件的 Redis Stream 键（data-model 5.2）。
func StreamKey(env, kind, shard string) string {
	return Key(env, "stream", kind, shard)
}

// RTStreamKey 前端推送流。
func RTStreamKey(env, mapID string) string {
	return Key(env, "rt", "stream", mapID)
}
