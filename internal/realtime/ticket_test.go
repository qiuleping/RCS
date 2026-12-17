package realtime

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestParseTicket 覆盖 P3-03：区分“从未签发/格式非法（4401）”与“已过期（4408）”。
func TestParseTicket(t *testing.T) {
	ticket := NewTicket(60 * time.Second)
	exp, err := parseTicket(ticket)
	if err != nil {
		t.Fatalf("合法票据解析失败: %v", err)
	}
	if exp <= time.Now().Unix() {
		t.Fatalf("票据过期时间应晚于当前: %d", exp)
	}
	cases := []struct {
		name   string
		ticket string
		want   error
	}{
		{"纯 UUID 无过期后缀", uuid.NewString(), ErrTicketInvalid},
		{"随机字符串", "bad-ticket", ErrTicketInvalid},
		{"非数字过期", uuid.NewString() + ".abc", ErrTicketInvalid},
		{"过期时间非法", uuid.NewString() + ".1.2", ErrTicketInvalid},
	}
	for _, tc := range cases {
		if _, err := parseTicket(tc.ticket); !errors.Is(err, tc.want) {
			t.Errorf("%s: err=%v want %v", tc.name, err, tc.want)
		}
	}
	expired := fmt.Sprintf("%s.%d", uuid.NewString(), time.Now().Add(-time.Minute).Unix())
	if got, err := parseTicket(expired); err != nil || got >= time.Now().Unix() {
		t.Errorf("过期票据应可解析出已过期时间: exp=%d err=%v", got, err)
	}
}
