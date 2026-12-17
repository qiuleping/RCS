package httpx

import (
	crand "crypto/rand"
	"encoding/base32"
)

// NewTraceID 生成时间有序、可读的追踪 ID（ULID 风格，26 字符 Crockford Base32）。
func NewTraceID() string {
	return NewID()
}

var enc = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

// NewID 返回 26 字符 ULID：48bit 毫秒时间戳 + 80bit 随机。
func NewID() string {
	var b [16]byte
	_, _ = crand.Read(b[:])
	ms := uint64(nowMillis())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	return enc.EncodeToString(b[:])
}

func nowMillis() int64 {
	return timeNow().UnixMilli()
}
