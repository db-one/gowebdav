// Package server 是 HTTP 层：自动区分 WebDAV 客户端与浏览器、
// 提供 /api/* 管理接口、静态界面与访问日志。
//
// 路由区分策略（用户选定「两者都监听 /」）：
//  1. /api/* 与已知静态资源 → 管理界面侧
//  2. DAV 方法（PROPFIND/PROPPATCH/MKCOL/COPY/MOVE/LOCK/UNLOCK/...） → WebDAV
//  3. GET/HEAD/POST/PUT/DELETE/OPTIONS：
//     - 带 DAV 头（Depth/Destination/Overwrite/Lock-Token/If） → WebDAV
//     - User-Agent 命中 DAV 客户端特征 → WebDAV
//     - 显式 ?dav=1 / ?ui=1 可强制指定
//     - 其余（浏览器）→ 管理界面 / 直接打开文件
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/net/webdav"

	"github.com/db-one/gowebdav/internal/auth"
	"github.com/db-one/gowebdav/internal/config"
	"github.com/db-one/gowebdav/internal/logging"
	"github.com/db-one/gowebdav/internal/storage"
	"github.com/db-one/gowebdav/internal/webui"
)

// Server 是全部 HTTP 能力的宿主。
type Server struct {
	cfg      *config.Config
	log      *logging.Logger
	store    *storage.Store
	trash    *storage.Trash
	thumbs   *storage.Thumbs
	stats    *storage.Stats
	sessions *auth.Manager
	props    *propStore // WebDAV 死属性
	dav      *webdav.Handler
	uiFS     fs.FS
	started  time.Time

	// 允许注入的接口（测试用）
	now func() time.Time
}

// New 构建 Server。
func New(cfg *config.Config, logger *logging.Logger) (*Server, error) {
	store, err := storage.NewStore(cfg.Root, false, cfg.ReadOnly)
	if err != nil {
		return nil, err
	}
	var trash *storage.Trash
	if cfg.TrashEnabled {
		trash = storage.NewTrash(store, "/"+cfg.TrashDirName, cfg.TrashKeepFor, cfg.ReadOnly)
	}
	var thumbs *storage.Thumbs
	if cfg.Thumbnails {
		thumbs, err = storage.NewThumbs(true, cfg.ThumbCacheDir, 0)
		if err != nil {
			return nil, err
		}
	}
	stats := storage.NewStats(store, cfg.TrashDirName, cfg.WalkMaxFiles, time.Minute)

	s := &Server{
		cfg:      cfg,
		log:      logger,
		store:    store,
		trash:    trash,
		thumbs:   thumbs,
		stats:    stats,
		sessions: auth.New(cfg),
		props:    newPropStore(),
		uiFS:     webui.FS(),
		started:  time.Now(),
		now:      time.Now,
	}
	if s.uiFS == nil {
		return nil, errors.New("管理界面资源未编译进二进制")
	}

	fsys := &davFS{store: store, trash: trash, cfg: cfg, props: s.props}
	// BasePath 由 x/net/webdav 的 Prefix 机制剥离：PROPFIND 的 href 也会自动带前缀。
	var davPrefix string
	if cfg.BasePath != "/" {
		davPrefix = cfg.BasePath
	}
	s.dav = &webdav.Handler{
		Prefix:     davPrefix,
		FileSystem: fsys,
		LockSystem: webdav.NewMemLS(),
		Logger: func(r *http.Request, err error) {
			// x/net/webdav 对每个请求都会回调本函数，err==nil 表示成功，
			// 成功请求由统一访问日志记录，这里只输出真实错误。
			if err == nil {
				return
			}
			// 预期内的冲突：如 MKCOL 建目录但目标已存在（ScriptCat 等客户端
			// 幂等建目录的常规流程），os.IsExist 时库返回 405，属正常业务，
			// 记 debug 而不是 error，避免误报警错刷屏。
			if os.IsExist(err) {
				logger.With(logging.KindWebDAV).
					Method(r.Method).Path(r.URL.Path).
					Msgf("webdav 冲突(目标已存在): %v", err).Debug()
				return
			}
			logger.With(logging.KindWebDAV).
				Method(r.Method).Path(r.URL.Path).
				Msgf("webdav 错误: %v", err).Error()
		},
	}
	return s, nil
}

// Store 返回存储层（后台任务使用）。
func (s *Server) Store() *storage.Store { return s.store }

// Trash 返回回收站（后台清理使用）。
func (s *Server) Trash() *storage.Trash { return s.trash }

// Stats 返回统计器（后台刷新使用）。
func (s *Server) Stats() *storage.Stats { return s.stats }

// Sessions 返回会话管理器（GC 使用）。
func (s *Server) Sessions() *auth.Manager { return s.sessions }

// ---------------------------------------------------------------- 路由入口

// ServeHTTP 实现 http.Handler。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	// BasePath 前缀剥离
	urlPath := r.URL.Path
	if s.cfg.BasePath != "/" {
		if urlPath == s.cfg.BasePath {
			urlPath = "/"
		} else if strings.HasPrefix(urlPath, s.cfg.BasePath+"/") {
			urlPath = strings.TrimPrefix(urlPath, s.cfg.BasePath)
		} else {
			http.NotFound(w, r)
			return
		}
	}

	rec := &statusWriter{ResponseWriter: w, status: 200}
	s.dispatch(rec, r, urlPath)

	// 访问日志（静态资源以 debug 级别记录，减少噪音）
	kind := logging.KindWeb
	if isDAVMethod(r.Method) || r.Header.Get("Depth") != "" {
		kind = logging.KindWebDAV
	}
	level := logging.Info
	switch {
	case rec.status >= 500:
		level = logging.Error
	case rec.status >= 400:
		level = logging.Warn
	}
	if isStaticPath(urlPath) {
		level = logging.Debug
		kind = logging.KindWeb
	}
	entry := s.log.With(kind).
		Remote(s.clientIP(r)).
		Method(r.Method).
		Path(urlPath).
		Status(rec.status).
		Bytes(rec.bytes).
		MS(time.Since(start).Milliseconds())
	switch level {
	case logging.Debug:
		entry.Debug()
	case logging.Warn:
		entry.Warn()
	case logging.Error:
		entry.Error()
	default:
		entry.Info()
	}
}

func (s *Server) dispatch(w *statusWriter, r *http.Request, urlPath string) {
	switch {
	case strings.HasPrefix(urlPath, "/api/"):
		s.serveAPI(w, r, urlPath)
		return
	case isStaticPath(urlPath):
		s.serveStatic(w, r, urlPath)
		return
	}

	q := r.URL.Query()
	forceDAV := q.Get("dav") == "1"
	forceUI := q.Get("ui") == "1"

	if forceDAV {
		s.serveDAV(w, r)
		return
	}
	if forceUI && !isDAVMethod(r.Method) {
		s.serveUI(w, r, urlPath)
		return
	}

	if isDAVMethod(r.Method) || r.Method == http.MethodOptions {
		s.serveDAV(w, r)
		return
	}
	if hasDAVHeaders(r) || davUserAgent(r.Header.Get("User-Agent")) {
		s.serveDAV(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveUI(w, r, urlPath)
	default: // PUT / DELETE / POST 等浏览器不应在此发起的方法
		s.serveDAV(w, r)
	}
}

// serveDAV 转交 x/net/webdav；只读模式下先拦截写方法。
func (s *Server) serveDAV(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ReadOnly {
		switch r.Method {
		case "PUT", "DELETE", "PROPPATCH", "MKCOL", "COPY", "MOVE":
			s.dav403(w, r, "WebDAV: Read Only!!!")
			return
		}
	}
	// 认证（会话 Cookie 或 Basic）
	if !s.authorizeDAV(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="GoWebDav"`)
		s.writeErr(w, http.StatusUnauthorized, "unauthorized", "需要认证")
		return
	}
	// 去掉查询串交给 handler
	s.dav.ServeHTTP(w, r)
}

// dav403 只读模式下的 403 应答（与原版文案兼容）。
func (s *Server) dav403(w http.ResponseWriter, r *http.Request, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, msg)
}

// authorizeDAV 校验 DAV 请求。允许 Basic 或已登录会话。
func (s *Server) authorizeDAV(r *http.Request) bool {
	if !s.cfg.AuthEnabled() {
		return true
	}
	if u, p, ok := r.BasicAuth(); ok {
		return s.sessions.CheckBasic(u, p)
	}
	if c, err := r.Cookie(auth.CookieName); err == nil && s.sessions.Validate(c.Value) {
		return true
	}
	return false
}

// serveUI 浏览器入口：目录跳转哈希路由，文件直接打开，其余返回单页。
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request, urlPath string) {
	if !s.cfg.UIEnabled && urlPath != "/" && !isStaticPath(urlPath) {
		// UI 关闭时文件直链也不提供（DAV 端仍可用）
		s.writeErr(w, http.StatusForbidden, "forbidden", "管理界面已禁用")
		return
	}
	if urlPath == "/" || urlPath == "" {
		s.serveIndex(w, r)
		return
	}

	// 非浏览器导航（Accept 不含 text/html，如 curl/客户端程序按 GET 取文件）
	// 交给 WebDAV 处理：带凭据则返回文件内容，否则 401 挑战，缺失则 404。
	browserness := strings.Contains(r.Header.Get("Accept"), "text/html")
	if !browserness {
		s.serveDAV(w, r)
		return
	}

	clean, err := storage.Clean(urlPath)
	if err != nil {
		s.serveIndex(w, r)
		return
	}

	// 回收站路径对外隐藏
	if s.trash != nil && s.trash.IsPath(clean) {
		http.NotFound(w, r)
		return
	}

	abs, err := s.store.Resolve(clean, false)
	if err != nil {
		s.serveIndex(w, r)
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		// 不存在 → 交给 SPA（界面显示错误/面包屑）
		s.serveIndex(w, r)
		return
	}

	if fi.IsDir() {
		// 目录 → 302 到哈希路由（登录后界面按哈希直达该目录）
		target := s.cfg.BasePath + "/#/files/" + strings.TrimPrefix(clean, "/")
		if clean == "/" {
			target = s.cfg.BasePath + "/#/files/"
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}

	// 直链文件：需已登录（或无认证），或持有有效分享令牌
	if !s.authorizeWeb(r) {
		// 分享令牌免登录下载
		if tok := r.URL.Query().Get("share"); tok != "" {
			if path := s.sessions.ValidateShare(tok); path == clean {
				s.serveRawFile(w, r, abs, clean, true)
				return
			}
		}
		http.Redirect(w, r, s.cfg.BasePath+"/", http.StatusFound)
		return
	}
	s.serveRawFile(w, r, abs, clean, true)
}

// authorizeWeb 浏览器侧校验：未配置密码直接放行，否则需要会话 Cookie 或 Basic。
func (s *Server) authorizeWeb(r *http.Request) bool {
	if !s.cfg.AuthEnabled() {
		return true
	}
	if c, err := r.Cookie(auth.CookieName); err == nil && s.sessions.Validate(c.Value) {
		return true
	}
	if u, p, ok := r.BasicAuth(); ok {
		return s.sessions.CheckBasic(u, p)
	}
	return false
}

// serveIndex 返回单页 HTML。
func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.UIEnabled {
		s.serveUIDisabled(w, r)
		return
	}
	s.serveStaticFile(w, r, "index.html", true)
}

// serveStatic 已知静态资源。
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, urlPath string) {
	name := strings.TrimPrefix(urlPath, "/")
	if !s.cfg.UIEnabled {
		s.serveUIDisabled(w, r)
		return
	}
	s.serveStaticFile(w, r, name, false)
}

// securityHeaders 统一给页面/静态资源/文件直链加安全响应头。
func (s *Server) securityHeaders(w http.ResponseWriter, isHTML bool) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if isHTML {
		// CSP：允许内联脚本/样式（SPA 无构建）、同源图片/字体/连接；
		// default-src 'self' 防止外域资源加载；frame-ancestors 'none' 禁嵌入。
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; "+
				"script-src 'self' 'unsafe-inline'; "+
				"style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data:; "+
				"font-src 'self'; "+
				"connect-src 'self'; "+
				"frame-ancestors 'none'; "+
				"base-uri 'self'; "+
				"form-action 'self'")
	}
}

func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, name string, isIndex bool) {
	b, err := fs.ReadFile(s.uiFS, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctype := contentTypeOf(name)
	w.Header().Set("Content-Type", ctype)
	if isIndex {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	s.securityHeaders(w, strings.HasSuffix(name, ".html"))
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (s *Server) serveUIDisabled(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	s.securityHeaders(w, true)
	_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<title>GoWebDav</title><body style="font-family:sans-serif;max-width:32em;margin:4em auto;padding:0 1em">
<h1>管理界面已禁用</h1><p>本服务当前以 <code>-ui off</code> 运行，仅提供 WebDAV 协议访问。</p>
<p>WebDAV 客户端地址与本页相同。</p></body></html>`)
}

// serveRawFile 直链打开文件（浏览器预览图片/PDF 或下载）。
func (s *Server) serveRawFile(w http.ResponseWriter, r *http.Request, abs, logical string, inline bool) {
	f, fi, err := s.store.OpenRead(logical)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	w.Header().Set("X-Content-Type-Options", "nosniff")
	s.securityHeaders(w, false)
	kind := contentTypeOf(fi.Name())
	if kind == "" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	// inline=true: 预览模式（iframe 嵌入、浏览器直接打开），不发送 attachment
	// inline=false: 下载模式
	if !inline {
		w.Header().Set("Content-Disposition", contentDisposition(fi.Name(), "attachment"))
	} else {
		// 预览时明确声明 inline，避免某些浏览器/插件误触发下载
		w.Header().Set("Content-Disposition", contentDisposition(fi.Name(), "inline"))
	}
	etag := etagOf(fi)
	w.Header().Set("ETag", etag)
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// ---------------------------------------------------------------- 中间件与工具

// statusWriter 记录状态码与字节数。
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Flush 支持 SSE。
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// clientIP 取真实客户端 IP（可选信任 X-Forwarded-For）。
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustedProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[0]); ip != "" {
				return ip
			}
		}
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

var davMethods = map[string]bool{
	"PROPFIND": true, "PROPPATCH": true, "MKCOL": true, "COPY": true,
	"MOVE": true, "LOCK": true, "UNLOCK": true, "SEARCH": true,
	"ACL": true, "REPORT": true, "VERSION-CONTROL": true, "BASELINE-CONTROL": true,
	"CHECKIN": true, "CHECKOUT": true, "LABEL": true, "MERGE": true,
	"MKACTIVITY": true, "MKWORKSPACE": true, "UPDATE": true, "BIND": true,
	"UNBIND": true, "REBIND": true, "PRI": true, "PATCH": true,
}

func isDAVMethod(m string) bool { return davMethods[strings.ToUpper(m)] }

// hasDAVHeaders 判定 DAV 专有请求头。
func hasDAVHeaders(r *http.Request) bool {
	for _, h := range []string{"Depth", "Destination", "Lock-Token", "Overwrite", "If", "X-Litmus"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// davUserAgent 判定常见 WebDAV 客户端 UA。
func davUserAgent(ua string) bool {
	if ua == "" {
		return false
	}
	l := strings.ToLower(ua)
	for _, p := range []string{
		"dav", "cadaver", "rclone", "cyberduck", "mountain duck",
		"microsoft-webdav", "microsoft office", "office/", "onenote",
		"nextcloud", "owncloud", "seafile", "davfs", "netdrive", "expandrive",
		"solid explorer", "es file", "total commander", "goodsync", "carotdav",
		"davical", "litmus", "webdrive", "transmit", "forklift",
		"panic", "directory opus", "xiling", "kodi", "filestash", "raidar",
		"duplicity", "restic", "arq_", "multcloud", "cloud commander",
	} {
		if strings.Contains(l, p) {
			return true
		}
	}
	// macOS Finder 的 WebDAVFS
	if strings.Contains(l, "webdavfs") || strings.Contains(l, "webdav client") {
		return true
	}
	return false
}

// knownStatic 界面静态资源（不含 index.html，由 serveIndex 处理）。
var knownStatic = map[string]bool{
	"/app.css":      true,
	"/app-core.js":  true,
	"/app-views.js": true,
	"/favicon.ico":  true,
	"/favicon.svg":  true,
}

func isStaticPath(p string) bool {
	if knownStatic[p] {
		return true
	}
	return strings.HasPrefix(p, "/assets/")
}

func contentTypeOf(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.HasSuffix(l, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(l, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(l, ".js"):
		return "application/javascript; charset=utf-8"
	case strings.HasSuffix(l, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(l, ".ico"):
		return "image/x-icon"
	case strings.HasSuffix(l, ".json"):
		return "application/json"
	case strings.HasSuffix(l, ".png"):
		return "image/png"
	case strings.HasSuffix(l, ".txt"), strings.HasSuffix(l, ".md"):
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

// contentDisposition 生成 RFC 5987 文件名头。
func contentDisposition(name, typ string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, typ, ascii, rfc5987(name))
}

func rfc5987(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || strings.ContainsRune("-._~", rune(c)) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// etagOf 由 mtime+size 生成弱 ETag。
func etagOf(fi os.FileInfo) string {
	return fmt.Sprintf(`"%x-%x"`, fi.ModTime().Unix(), fi.Size())
}

// ---------------------------------------------------------------- JSON 工具

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (s *Server) writeErr(w http.ResponseWriter, status int, code, msg string) {
	var e apiError
	e.Error.Code = code
	e.Error.Message = msg
	writeJSON(w, status, e)
}

// mapStoreErr 把存储层错误映射为 HTTP 状态与错误码。
func mapStoreErr(err error) (int, string) {
	switch {
	case err == nil:
		return 200, ""
	case errors.Is(err, storage.ErrReadOnly):
		return http.StatusForbidden, "readonly"
	case errors.Is(err, storage.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, storage.ErrEscape), errors.Is(err, storage.ErrInvalidPath):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, os.ErrPermission):
		return http.StatusForbidden, "forbidden"
	case errors.Is(err, os.ErrInvalid):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, storage.ErrTrashDisabled{}):
		return http.StatusForbidden, "forbidden"
	default:
		return http.StatusInternalServerError, "internal"
	}
}

func (s *Server) handleErr(w http.ResponseWriter, err error, what string) {
	st, code := mapStoreErr(err)
	msg := err.Error()
	if st == http.StatusInternalServerError {
		s.log.With(logging.KindSystem).Msgf("%s: %v", what, err).Error()
		msg = what + "失败"
	}
	s.writeErr(w, st, code, msg)
}

// decodeJSON 解析 JSON 请求体（限制 10MB）。
func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 10<<20))
	return dec.Decode(dst)
}

// pathParam 读取 ?path= 并归一化。
func pathParam(r *http.Request) (string, error) {
	return storage.Clean(r.URL.Query().Get("path"))
}
