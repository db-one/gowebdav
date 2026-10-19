package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/hetykai/gowebdav/internal/config"
)

func testCfg(mut ...func(*config.Config)) *config.Config {
	c := &config.Config{
		User:       "admin",
		Password:   "s3cret",
		SessionTTL: time.Hour,
	}
	for _, m := range mut {
		m(c)
	}
	return c
}

func TestCheckPasswordPlain(t *testing.T) {
	m := New(testCfg())
	if m.CheckPassword("s3cret") != nil {
		t.Error("正确密码应通过")
	}
	if !errors.Is(m.CheckPassword("wrong"), ErrBadPassword) {
		t.Error("错误密码应 ErrBadPassword")
	}
}

func TestCheckPasswordBcrypt(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("hashed-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	m := New(testCfg(func(c *config.Config) {
		c.Password = ""
		c.PasswordBcrypt = string(hash)
	}))
	if m.CheckPassword("hashed-pw") != nil {
		t.Error("bcrypt 正确密码应通过")
	}
	if m.CheckPassword("nope") == nil {
		t.Error("bcrypt 错误密码应失败")
	}
}

func TestCheckPasswordAnonymous(t *testing.T) {
	m := New(testCfg(func(c *config.Config) { c.Password = ""; c.User = "" }))
	if m.AuthEnabled() {
		t.Error("无密码应视为未启用认证")
	}
	if m.CheckPassword("anything") != nil {
		t.Error("匿名模式任意密码应通过")
	}
}

func TestCheckBasicUserMatrix(t *testing.T) {
	m := New(testCfg())
	cases := []struct {
		user, pass string
		want       bool
	}{
		{"admin", "s3cret", true},
		{"admin", "bad", false},
		{"other", "s3cret", false}, // 配置了用户名 → 必须匹配
		{"", "", false},
	}
	for _, c := range cases {
		if got := m.CheckBasic(c.user, c.pass); got != c.want {
			t.Errorf("CheckBasic(%q,%q) = %v, want %v", c.user, c.pass, got, c.want)
		}
	}
	// 未配置用户名 → 任意用户名 + 正确密码即可（与原版兼容）
	m2 := New(testCfg(func(c *config.Config) { c.User = "" }))
	if !m2.CheckBasic("anything", "s3cret") {
		t.Error("未配置用户名时应只校验密码")
	}
	// 未启用认证 → 放行
	m3 := New(testCfg(func(c *config.Config) { c.Password = ""; c.User = "" }))
	if !m3.CheckBasic("", "") {
		t.Error("无认证应放行")
	}
}

func TestSessionLifecycle(t *testing.T) {
	m := New(testCfg())
	tok, err := m.Login("s3cret")
	if err != nil || tok == "" {
		t.Fatalf("Login: %q %v", tok, err)
	}
	if !m.Validate(tok) {
		t.Error("新会话应有效")
	}
	if _, err := m.Login("bad"); !errors.Is(err, ErrBadPassword) {
		t.Error("错误密码不应签发会话")
	}
	if m.Validate("nonexistent") {
		t.Error("伪造 token 应无效")
	}
	m.Logout(tok)
	if m.Validate(tok) {
		t.Error("注销后应无效")
	}
	m.Logout("idempotent-ok") // 不 panic 即可
}

func TestSessionExpiryAndGC(t *testing.T) {
	m := New(testCfg(func(c *config.Config) { c.SessionTTL = -time.Second })) // 已过期的 TTL
	tok, err := m.Login("s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if m.Validate(tok) {
		t.Error("过期会话应无效")
	}

	m2 := New(testCfg(func(c *config.Config) { c.SessionTTL = time.Hour }))
	tok2, _ := m2.Login("s3cret")
	m2.mu.Lock()
	m2.sessions[tok2] = time.Now().Add(-time.Minute) // 手动过期
	m2.mu.Unlock()
	m2.GC()
	m2.mu.Lock()
	_, remains := m2.sessions[tok2]
	m2.mu.Unlock()
	if remains {
		t.Error("GC 应清理过期会话")
	}
}

func TestSessionCount(t *testing.T) {
	m := New(testCfg())
	if m.SessionCount() != 0 {
		t.Error("初始应为 0")
	}
	a, _ := m.Login("s3cret")
	b, _ := m.Login("s3cret")
	if m.SessionCount() != 2 {
		t.Errorf("应有 2 个会话，得到 %d", m.SessionCount())
	}
	m.Logout(a)
	m.Logout(b)
	if m.SessionCount() != 0 {
		t.Error("注销后应为 0")
	}
}

func TestTokenLength(t *testing.T) {
	m := New(testCfg())
	a, _ := m.Login("s3cret")
	b, _ := m.Login("s3cret")
	if len(a) != 64 || len(b) != 64 {
		t.Errorf("token 应为 64 个十六进制字符: %d/%d", len(a), len(b))
	}
	if a == b || strings.Contains(a, " ") {
		t.Error("token 应唯一且无空白")
	}
}
