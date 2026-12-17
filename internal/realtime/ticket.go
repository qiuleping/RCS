package realtime

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/rdb"
)

func ticketKey(env, ticket string) string { return rdb.Key(env, "ws", "ticket", ticket) }

func IssueTicket(ctx context.Context, c *redis.Client, env, ticket, user string, ttl time.Duration) error {
	return c.Set(ctx, ticketKey(env, ticket), user, ttl).Err()
}

// ConsumeTicket 一次性使用（WS 握手），返回用户。
func ConsumeTicket(ctx context.Context, c *redis.Client, env, ticket string) (string, error) {
	key := ticketKey(env, ticket)
	user, err := c.GetDel(ctx, key).Result()
	if err != nil {
		if err == redis.Nil {
			return "", fmt.Errorf("ticket 无效或已过期")
		}
		return "", err
	}
	return user, nil
}
