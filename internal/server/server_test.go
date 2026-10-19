package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hetykai/gowebdav/internal/auth"
	"github.com/hetykai/gowebdav/internal/config"
	"github.com/hetykai/gowebdav/internal/logging"
)

func TestDavUserAgent(t *testing.T) {
	davUAs := []string{
		"Microsoft-WebDAV-MiniRedir/10.0.19045",
		"rclone/v1.66.0",
		"Cyberduck/8.5.1",
		"WebDAVFS/1.0 (00000000) Darwin/21.6.0",
		"davfs2/1.6.12 Linux/5.10",
		"Nextcloud Server Crawler",
		"ownCloud Server Crawler",
		"litmus/0.13",
		"cadaver/0.10.3",
	}
	for _, ua := range davUAs {
		if !davUserAgent(ua) {
			t.Errorf("应识别为 DAV: %q", ua)
		}
	}
	browserUAs := []string{
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:121.0) Gecko/20100101 Firefox/121.0",
		"Mozilla/5.0 (Macintosh) AppleWebKit/537.36 Chrome/120.0 Safari/537.36 Arc/1.28.0", // Arc 浏览器不能被误判
		"Mozilla/5.0 AppleWebKit/605.1.15 Spark/3.0",                                       // 含 arc 子串的应用
		"curl/8.4.0",
		"Wget/1.21",
		"",
	}
	for _, ua := range browserUAs {
		if davUserAgent(ua) {
			t.Errorf("不应识别为 DAV: %q", ua)
		}
	}
}

func TestHasDAVHeaders(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if hasDAVHeaders(r) {
		t.Error("无头应为 false")
	}
	for _, h := range []string{"Depth", "Destination", "Overwrite", "Lock-Token", "If", "X-Litmus"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set(h, "1")
		if !hasDAVHeaders(r) {
			t.Errorf("%s 头应识别为 DAV", h)
		}
	}
}

func TestContentDispositionRFC5987(t *testing.T) {
	got := contentDisposition("文件 名.txt", "attachment")
	if !strings.Contains(got, `filename="`) {
		t.Errorf("缺 ascii filename: %s", got)
	}
	if !strings.Contains(got, "filename*=UTF-8''%E6%96%87%E4%BB%B6%20%E5%90%8D.txt") {
		t.Errorf("RFC5987 编码错误: %s", got)
	}
	// 引号与反斜杠被转出 ascii 段、在扩展段做百分号编码
	got = contentDisposition(`we"ird\name.txt`, "attachment")
	if !strings.Contains(got, `filename="we_ird_name.txt"`) {
		t.Errorf("ascii 段应把特殊字符替换为 _: %s", got)
	}
	if !strings.Contains(got, "we%22ird%5Cname.txt") {
		t.Errorf("扩展段应编码引号与反斜杠: %s", got)
	}
}

// newTestServer 构建带临时根目录的 Server。
func newTestServer(t *testing.T, mut ...func(*config.Config)) *Server {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{
		Root:         root,
		Addr:         ":0",
		BasePath:     "/",
		User:         "admin",
		Password:     "secret",
		SessionTTL:   3600e9,
		TrashEnabled: true,
		TrashDirName: ".trash",
		TrashKeepFor: 86400e9,
		Thumbnails:   true,
		SearchLimit:  100,
		WalkMaxFiles: 100000,
		LogLevel:     "error",
		LogFormat:    "text",
		LogRing:      500,
		UIEnabled:    true,
	}
	for _, m := range mut {
		m(cfg)
	}
	logger := logging.New(500, logging.Error, "text")
	s, err := New(cfg, logger)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func TestRoutingDiscrimination(t *testing.T) {
	srv := newTestServer(t)
	if err := os.WriteFile(filepath.Join(srv.cfg.Root, "file.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(srv.cfg.Root, "dir1"), 0o755); err != nil {
		t.Fatal(err)
	}
	auth := func(r *http.Request) *http.Request {
		r.SetBasicAuth("admin", "secret")
		return r
	}

	cases := []struct {
		name   string
		method string
		path   string
		ua     string
		accept string
		hdrs   map[string]string
		auth   bool
		want   int
	}{
		{"PROPFIND 走 DAV", "PROPFIND", "/", "", "", map[string]string{"Depth": "1"}, true, 207},
		{"浏览器 GET / 返回界面", "GET", "/", "Mozilla/5.0 Chrome", "text/html", nil, false, 200},
		{"浏览器 GET 目录 302 哈希", "GET", "/dir1", "Mozilla/5.0 Chrome", "text/html", nil, false, 302},
		{"无 HTML Accept 的 GET 文件走 DAV 认证", "GET", "/file.txt", "test-client", "*/*", nil, true, 200},
		{"无凭据 GET 文件 401", "GET", "/file.txt", "test-client", "*/*", nil, false, 401},
		{"浏览器 GET 文件需登录 → 302", "GET", "/file.txt", "Mozilla/5.0 Chrome", "text/html", nil, false, 302},
		{"浏览器 GET 登录后直开文件", "GET", "/file.txt", "Mozilla/5.0 Chrome", "text/html", nil, true, 200},
		{"GET 不存在文件（curl）→ 404", "GET", "/missing.txt", "curl/8", "*/*", nil, true, 404},
		{"PUT 走 DAV", "PUT", "/new.txt", "curl/8", "*/*", nil, true, 201},
		{"MKCOL 走 DAV", "MKCOL", "/davdir", "curl/8", "*/*", nil, true, 201},
		{"DAV UA GET 文件 → DAV", "GET", "/file.txt", "rclone/v1.66", "*/*", nil, true, 200},
		{"?dav=1 强制 DAV", "GET", "/?dav=1", "Mozilla/5.0 Chrome", "text/html", nil, false, 401},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, c.path, nil)
			if c.ua != "" {
				r.Header.Set("User-Agent", c.ua)
			}
			if c.accept != "" {
				r.Header.Set("Accept", c.accept)
			}
			for k, v := range c.hdrs {
				r.Header.Set(k, v)
			}
			if c.auth {
				r = auth(r)
			}
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Errorf("status = %d, want %d (body %.120q)", w.Code, c.want, w.Body.String())
			}
		})
	}
}

func TestRoutingReadOnlyIntercept(t *testing.T) {
	srv := newTestServer(t, func(c *config.Config) { c.ReadOnly = true })
	authFn := func(r *http.Request) *http.Request {
		r.SetBasicAuth("admin", "secret")
		return r
	}
	for _, m := range []string{"PUT", "DELETE", "MKCOL", "PROPPATCH", "COPY", "MOVE"} {
		r := httptest.NewRequest(m, "/x", nil)
		r = authFn(r)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s 只读下应 403，得到 %d", m, w.Code)
		}
		if !strings.Contains(w.Body.String(), "Read Only") {
			t.Errorf("%s 文案应含 Read Only: %q", m, w.Body.String())
		}
	}
	// 读操作不受影响
	r := authFn(httptest.NewRequest("PROPFIND", "/", nil))
	r.Header.Set("Depth", "1")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 207 {
		t.Errorf("只读下 PROPFIND 应 207，得到 %d", w.Code)
	}
}

func TestAPIAuthGate(t *testing.T) {
	srv := newTestServer(t)

	// 未登录
	r := httptest.NewRequest("GET", "/api/list?path=/", nil)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("未登录应 401，得到 %d", w.Code)
	}

	// 登录拿 cookie
	r = httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"secret"}`))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatalf("登录应 204，得到 %d body=%s", w.Code, w.Body.String())
	}
	sc := w.Result().Cookies()
	if len(sc) == 0 || sc[0].Name != auth.CookieName || sc[0].Value == "" {
		t.Fatalf("应下发会话 Cookie: %v", sc)
	}

	// 带 cookie 访问
	r = httptest.NewRequest("GET", "/api/list?path=/", nil)
	r.AddCookie(sc[0])
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("带会话应 200，得到 %d body=%s", w.Code, w.Body.String())
	}

	// 错误密码
	r = httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"nope"}`))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("错误密码应 401，得到 %d", w.Code)
	}

	// 未知接口
	r = httptest.NewRequest("GET", "/api/nope", nil)
	r.AddCookie(sc[0])
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Errorf("未知 API 应 404，得到 %d", w.Code)
	}
}

func TestTrashHiddenFromDAVAndPathEscape(t *testing.T) {
	srv := newTestServer(t)
	// 回收站里放一个文件
	trashDir := filepath.Join(srv.cfg.Root, ".trash")
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trashDir, "secret-in-trash.txt"), []byte("hidden"), 0o644); err != nil {
		t.Fatal(err)
	}

	// WebDAV PROPFIND 根目录不应看到回收站
	r := httptest.NewRequest("PROPFIND", "/", nil)
	r.SetBasicAuth("admin", "secret")
	r.Header.Set("Depth", "1")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 207 {
		t.Fatalf("PROPFIND: %d", w.Code)
	}
	if strings.Contains(w.Body.String(), ".trash") {
		t.Error("PROPFIND 泄露了回收站目录")
	}

	// 直接 GET 回收站内容 → 404
	r = httptest.NewRequest("GET", "/.trash/secret-in-trash.txt", nil)
	r.SetBasicAuth("admin", "secret")
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Errorf("回收站直链应 404，得到 %d", w.Code)
	}

	// API 层也拒绝
	r = httptest.NewRequest("GET", "/api/raw?path=/.trash/secret-in-trash.txt", nil)
	// 会话
	lr := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"secret"}`))
	lw := httptest.NewRecorder()
	srv.ServeHTTP(lw, lr)
	cookie := lw.Result().Cookies()[0]
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code == 200 {
		t.Error("API raw 不应读取回收站内容")
	}
}
