// Package auth 提供单一凭据校验与管理界面会话。
//
// 设计约束（见需求）：不做多用户、不做权限、不提供 HTTPS。
// WebDAV 端使用 HTTP Basic（由客户端发起）；管理界面使用会话 Cookie。
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/db-one/gowebdav/internal/config"
)

// 错误。
var (
	// ErrBadPassword 密码错误。
	ErrBadPassword = errors.New("密码错误")
	// ErrExpired 会话过期。
	ErrExpired = errors.New("会话已过期")
)

// CookieName 管理界面会话 Cookie。
const CookieName = "gwd_sid"

// Manager 管理会话表（内存态；重启后需重新登录）。
type Manager struct {
	hasBcrypt  bool
	bcryptHash string
	password   string
	user       string
	ttl        time.Duration
	shareTTL   time.Duration // 分享链接有效期

	mu       sync.Mutex
	sessions map[string]time.Time

	shareMu     sync.Mutex
	shareTokens map[string]shareToken // token -> {path, expireAt}
}

type shareToken struct {
	path     string
	expireAt time.Time
}

// New 创建会话管理器。
func New(cfg *config.Config) *Manager {
	return &Manager{
		hasBcrypt:  cfg.HasBcrypt(),
		bcryptHash: cfg.PasswordBcrypt,
		password:   cfg.Password,
		user:       cfg.User,
		ttl:        cfg.SessionTTL,
		shareTTL:   cfg.ShareTTL,
		sessions:   make(map[string]time.Time),
		shareTokens: make(map[string]shareToken),
	}
}

// AuthEnabled 报告是否配置了密码。
func (m *Manager) AuthEnabled() bool {
	return m.hasBcrypt || m.password != ""
}

// CheckPassword 校验管理界面密码。
func (m *Manager) CheckPassword(pw string) error {
	if !m.AuthEnabled() {
		return nil // 匿名模式
	}
	if m.hasBcrypt {
		if bcrypt.CompareHashAndPassword([]byte(m.bcryptHash), []byte(pw)) != nil {
			return ErrBadPassword
		}
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(pw), []byte(m.password)) != 1 {
		return ErrBadPassword
	}
	return nil
}

// CheckBasic 校验 WebDAV Basic 凭据。未启用认证时直接放行。
// 用户名仅在配置了 -user 时校验（与原版兼容：两者都配才生效）。
func (m *Manager) CheckBasic(user, pass string) bool {
	if !m.AuthEnabled() {
		return true
	}
	if m.user != "" && subtle.ConstantTimeCompare([]byte(user), []byte(m.user)) != 1 {
		return false
	}
	if m.hasBcrypt {
		return bcrypt.CompareHashAndPassword([]byte(m.bcryptHash), []byte(pass)) == nil
	}
	return subtle.ConstantTimeCompare([]byte(pass), []byte(m.password)) == 1
}

// Login 校验密码并签发会话，返回 token。
func (m *Manager) Login(pw string) (string, error) {
	if err := m.CheckPassword(pw); err != nil {
		return "", err
	}
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.sessions[tok] = time.Now().Add(m.ttl)
	m.mu.Unlock()
	return tok, nil
}

// IssueAnonymous 在匿名模式下签发一个无凭据会话（仅 UI 关闭认证时使用）。
func (m *Manager) IssueAnonymous() (string, error) {
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.sessions[tok] = time.Now().Add(m.ttl)
	m.mu.Unlock()
	return tok, nil
}

// Validate 校验 token 是否有效（过期返回 false 并顺带清理）。
func (m *Manager) Validate(tok string) bool {
	if tok == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.sessions[tok]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(m.sessions, tok)
		return false
	}
	return true
}

// IssueShareToken 签发一个分享下载令牌，令牌对应文件路径，有效期为 shareTTL。
func (m *Manager) IssueShareToken(path string) (string, error) {
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	m.shareMu.Lock()
	m.shareTokens[tok] = shareToken{path: path, expireAt: time.Now().Add(m.shareTTL)}
	m.shareMu.Unlock()
	return tok, nil
}

// ValidateShare 校验分享令牌，返回对应文件路径；过期或不存在返回 ""。
func (m *Manager) ValidateShare(tok string) string {
	if tok == "" {
		return ""
	}
	m.shareMu.Lock()
	defer m.shareMu.Unlock()
	t, ok := m.shareTokens[tok]
	if !ok {
		return ""
	}
	if time.Now().After(t.expireAt) {
		delete(m.shareTokens, tok)
		return ""
	}
	return t.path
}

// Logout 注销 token（幂等）。
func (m *Manager) Logout(tok string) {
	if tok == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, tok)
	m.mu.Unlock()
}

// SessionCount 当前有效会话数。
func (m *Manager) SessionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// GC 清理过期会话；调用方可放入定时循环。
func (m *Manager) GC() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for tok, exp := range m.sessions {
		if now.After(exp) {
			delete(m.sessions, tok)
		}
	}
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
