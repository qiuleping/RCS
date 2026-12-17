package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/platform/httpx"
)

type Claims struct {
	Sub   string   `json:"sub"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
	Perms []string `json:"perms"`
	Typ   string   `json:"typ"`
	JTI   string   `json:"jti"`
	Iat   int64    `json:"iat"`
	Exp   int64    `json:"exp"`
}

var b64 = base64.RawURLEncoding

func Sign(secret string, c Claims) (string, error) {
	if c.Iat == 0 {
		c.Iat = time.Now().Unix()
	}
	header := b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	signing := header + "." + b64.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signing))
	return signing + "." + b64.EncodeToString(mac.Sum(nil)), nil
}

func Parse(secret, token string) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("invalid token")
	}
	signing := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signing))
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(sig, mac.Sum(nil)) != 1 {
		return nil, errors.New("invalid signature")
	}
	raw, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var c Claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Exp > 0 && time.Now().Unix() > c.Exp {
		return nil, errors.New("token expired")
	}
	return &c, nil
}

// Middleware 校验 Bearer JWT 并把 actor/roles/perms 注入 context。
func Middleware(secret string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := r.Header.Get("Authorization")
			if !strings.HasPrefix(raw, "Bearer ") {
				httpx.Fail(w, r, httpx.Unauthorized("未登录或令牌缺失"))
				return
			}
			c, err := Parse(secret, strings.TrimPrefix(raw, "Bearer "))
			if err != nil {
				httpx.Fail(w, r, httpx.Unauthorized("令牌无效或已过期"))
				return
			}
			ctx := context.WithValue(r.Context(), httpx.CtxActor, c.Sub)
			ctx = context.WithValue(ctx, httpx.CtxRoles, c.Roles)
			ctx = context.WithValue(ctx, httpx.CtxPerms, c.Perms)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func VerifyPassword(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 3 || parts[0] != "sha256" {
		return false
	}
	salt := []byte(parts[1])
	want, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, 120000, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func HashPassword(password string) string {
	salt := make([]byte, 12)
	_, _ = rand.Read(salt)
	// 盐必须以可打印且不含分隔符的编码写入，否则随机字节命中 '$' 会破坏三段式哈希格式（概率约 5%）。
	saltStr := b64.EncodeToString(salt)
	sum := pbkdf2SHA256([]byte(password), []byte(saltStr), 120000, 32)
	return fmt.Sprintf("sha256$%s$%s", saltStr, hex.EncodeToString(sum))
}

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hLen := sha256.Size
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	for block := 1; block <= blocks; block++ {
		mac := hmac.New(sha256.New, password)
		_, _ = mac.Write(salt)
		var idx [4]byte
		binary.BigEndian.PutUint32(idx[:], uint32(block))
		_, _ = mac.Write(idx[:])
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			mac = hmac.New(sha256.New, password)
			_, _ = mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}
