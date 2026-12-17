package realtime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/redis/go-redis/v9"
)

var (
	// ErrTicketInvalid 票据格式非法（关闭码 4401）。
	ErrTicketInvalid = errors.New("ticket 无效")
	// ErrTicketExpired 票据已过期或已被使用（关闭码 4408）。
	ErrTicketExpired = errors.New("ticket 已过期")
)

func ticketKey(env, ticket string) string { return rdb.Key(env, "ws", "ticket", ticket) }

func IssueTicket(ctx context.Context, c *redis.Client, env, ticket, user string, ttl time.Duration) error {
	return c.Set(ctx, ticketKey(env, ticket), user, ttl).Err()
}

// ConsumeTicket 一次性使用（WS 握手），返回用户。
func ConsumeTicket(ctx context.Context, c *redis.Client, env, ticket string) (string, error) {
	if _, err := uuid.Parse(ticket); err != nil {
		return "", ErrTicketInvalid
	}
	key := ticketKey(env, ticket)
	user, err := c.GetDel(ctx, key).Result()
	if err != nil {
		if err == redis.Nil {
			return "", ErrTicketExpired
		}
		return "", fmt.Errorf("读取 ticket 失败: %w", err)
	}
	return user, nil
}
