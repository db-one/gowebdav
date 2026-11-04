package server

import (
	"net/http"
	"time"

	"github.com/db-one/gowebdav/internal/auth"
	"github.com/db-one/gowebdav/internal/config"
	"github.com/db-one/gowebdav/internal/logging"
)

// handleSession GET /api/session —— 未登录也返回 200（契约 §1）。
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, http.MethodGet)
		return
	}
	authed := !s.cfg.AuthEnabled() // 匿名模式恒为已登录
	if !authed {
		if c, err := r.Cookie(auth.CookieName); err == nil {
			authed = s.sessions.Validate(c.Value)
		}
	}
	if authed {
		writeJSON(w, http.StatusOK, map[string]any{
			"authed":             true,
			"version":            config.Version,
			"name":               "GoWebDav",
			"readonly":           s.cfg.ReadOnly,
			"trashEnabled":       s.trash != nil,
			"trashRetentionDays": int(s.cfg.TrashKeepFor.Hours() / 24),
			"lang":               "zh",
			"webdavPath":         s.cfg.BasePath,
			"maxUploadSize":      s.cfg.MaxUploadSize,
			"thumbnails":         s.thumbs != nil,
			"uiEnabled":          s.cfg.UIEnabled,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authed":  false,
		"version": config.Version,
		"name":    "GoWebDav",
		"lang":    "zh",
	})
}

// handleLogin POST /api/login {"password":"..."}。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}

	remote := s.clientIP(r)
	if !s.cfg.AuthEnabled() {
		// 匿名模式：直接成功（仍下发会话便于后续注销语义一致）
		tok, err := s.sessions.IssueAnonymous()
		if err == nil {
			s.setSessionCookie(w, tok)
		}
		s.log.With(logging.KindAuth).Remote(remote).Msgf("匿名登录（未配置密码）").Info()
		writeJSON(w, http.StatusNoContent, nil)
		return
	}

	token, err := s.sessions.Login(body.Password)
	if err != nil {
		s.log.With(logging.KindAuth).Remote(remote).Msgf("登录失败：密码错误").Warn()
		s.writeErr(w, http.StatusUnauthorized, "unauthorized", "密码错误")
		return
	}
	s.setSessionCookie(w, token)
	s.log.With(logging.KindAuth).Remote(remote).Msgf("登录成功").Info()
	writeJSON(w, http.StatusNoContent, nil)
}

// handleLogout POST /api/logout。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.sessions.Logout(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	s.log.With(logging.KindAuth).Remote(s.clientIP(r)).Msgf("退出登录").Info()
	writeJSON(w, http.StatusNoContent, nil)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	secure := s.cfg.TrustedProxy // 反代终结 HTTPS 时由反代层设置 X-Forwarded-Proto，这里信任则加 Secure
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(s.cfg.SessionTTL / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}
