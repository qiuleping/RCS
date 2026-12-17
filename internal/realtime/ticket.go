package realtime

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// NewTicket 生成带过期时间的一次性票据（uuid.unixExpiry），
// 便于区分“从未签发（4401）”与“已过期（4408）”。
func NewTicket(ttl time.Duration) string {
	return fmt.Sprintf("%s.%d", uuid.NewString(), time.Now().Add(ttl).Unix())
}

func IssueTicket(ctx context.Context, c *redis.Client, env, ticket, user string, ttl time.Duration) error {
	return c.Set(ctx, ticketKey(env, ticket), user, ttl).Err()
}

// parseTicket 解析 uuid.unixExpiry 格式，返回过期时间。
func parseTicket(ticket string) (int64, error) {
	parts := strings.Split(ticket, ".")
	if len(parts) != 2 {
		return 0, ErrTicketInvalid
	}
	if _, err := uuid.Parse(parts[0]); err != nil {
		return 0, ErrTicketInvalid
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, ErrTicketInvalid
	}
	return exp, nil
}

// ConsumeTicket 一次性使用（WS 握手），返回用户。
func ConsumeTicket(ctx context.Context, c *redis.Client, env, ticket string) (string, error) {
	exp, err := parseTicket(ticket)
	if err != nil {
		return "", err
	}
	key := ticketKey(env, ticket)
	user, err := c.GetDel(ctx, key).Result()
	if err != nil {
		if err == redis.Nil {
			if time.Now().Unix() > exp {
				return "", ErrTicketExpired
			}
			return "", ErrTicketInvalid
		}
		return "", fmt.Errorf("读取 ticket 失败: %w", err)
	}
	if time.Now().Unix() > exp {
		return "", ErrTicketExpired
	}
	return user, nil
}
