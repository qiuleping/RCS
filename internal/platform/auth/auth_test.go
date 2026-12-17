package auth

import (
	"strings"
	"testing"
	"time"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash := HashPassword("Rcs@12345")
	if !strings.HasPrefix(hash, "sha256$") {
		t.Fatalf("口令哈希格式错误: %s", hash)
	}
	if !VerifyPassword(hash, "Rcs@12345") {
		t.Fatal("正确口令应校验通过")
	}
	if VerifyPassword(hash, "Rcs@123456") {
		t.Fatal("错误口令不应通过")
	}
	if VerifyPassword("bad-format", "Rcs@12345") {
		t.Fatal("非法哈希格式应返回 false")
	}
}

func TestSignAndParse(t *testing.T) {
	secret := "unit-test-secret"
	token, err := Sign(secret, Claims{Sub: "u1", Name: "ops.wang", Roles: []string{"admin"},
		Perms: []string{"monitor.view"}, Typ: "access", Exp: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(secret, token)
	if err != nil {
		t.Fatal(err)
	}
	if c.Sub != "u1" || c.Name != "ops.wang" || len(c.Perms) != 1 {
		t.Fatalf("解析结果不一致: %+v", c)
	}
	if _, err := Parse("other-secret", token); err == nil {
		t.Fatal("签名不匹配应报错")
	}
	if _, err := Parse(secret, token+"x"); err == nil {
		t.Fatal("篡改后的令牌应报错")
	}
}

func TestParseExpired(t *testing.T) {
	secret := "unit-test-secret"
	token, err := Sign(secret, Claims{Sub: "u1", Typ: "access", Exp: time.Now().Add(-time.Second).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(secret, token); err == nil {
		t.Fatal("过期令牌应报错")
	}
}
