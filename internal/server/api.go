package server

import (
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/db-one/gowebdav/internal/auth"

	"github.com/db-one/gowebdav/internal/filekind"
	"github.com/db-one/gowebdav/internal/storage"
)

// FileEntry 是所有涉及文件的 API 对象（契约见 docs/API.md §通用约定）。
type FileEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsDir      bool   `json:"isDir"`
	Size       int64  `json:"size"`
	MTime      string `json:"mtime"`
	Mode       string `json:"mode"`
	MIME       string `json:"mime"`
	Ext        string `json:"ext"`
	IsImage    bool   `json:"isImage"`
	IsText     bool   `json:"isText"`
	IsPDF      bool   `json:"isPdf"`
	IsSymlink  bool   `json:"isSymlink"`
	CanPreview bool   `json:"canPreview"`
	CanEdit    bool   `json:"canEdit"`
	ETag       string `json:"etag"`
	ThumbURL   string `json:"thumbUrl,omitempty"`
	ChildCount int    `json:"childCount,omitempty"` // 目录子项数量（用于区分空/非空目录图标）
}

// entryFromInfo 构建 FileEntry。thumb=true 时对可缩略图片附上 thumbUrl。
func (s *Server) entryFromInfo(name, logical string, fi os.FileInfo, thumb bool) FileEntry {
	kind := filekind.Classify(name, fi.Size())
	isSymlink := fi.Mode()&os.ModeSymlink != 0
	isDir := fi.IsDir()

	e := FileEntry{
		Name:       name,
		Path:       logical,
		IsDir:      isDir,
		Size:       fi.Size(),
		MTime:      fi.ModTime().UTC().Format(time.RFC3339),
		Mode:       fi.Mode().String(),
		Ext:        kind.Ext,
		IsImage:    !isDir && kind.IsImage,
		IsText:     !isDir && kind.IsText,
		IsPDF:      !isDir && kind.IsPDF,
		IsSymlink:  isSymlink,
		CanPreview: !isDir && kind.CanPreview,
		CanEdit:    !isDir && kind.CanEdit,
		ETag:       etagOf(fi),
	}
	if isDir {
		e.MIME = "httpd/unix-directory"
		e.Ext = ""
		e.CanPreview = false
		e.CanEdit = false
		e.IsImage = false
		e.IsText = false
		e.IsPDF = false
	} else {
		e.MIME = kind.MIME
		if thumb && s.thumbs != nil && s.thumbs.Enabled() && kind.IsThumbable() {
			e.ThumbURL = s.thumbURLFor(logical)
		}
	}
	return e
}

func (s *Server) thumbURLFor(logical string) string {
	return "/api/thumb?path=" + url.QueryEscape(logical) + "&size=256"
}

// entryOf 把存储条目转换为 API 对象（附缩略图地址）。
func (s *Server) entryOf(e storage.Entry) FileEntry {
	entry := s.entryFromInfo(e.Name, e.Path, e.Info, true)
	if e.IsDir() {
		entry.ChildCount = e.ChildCount
	}
	return entry
}

// serveAPI 分发 /api/* 请求。
func (s *Server) serveAPI(w *statusWriter, r *http.Request, urlPath string) {
	// 静态资源里 /assets/* 也可能落在 /api 下？不会——assets 是独立前缀。
	// 认证豁免端点
	switch urlPath {
	case "/api/session":
		s.handleSession(w, r)
		return
	case "/api/login":
		if r.Method != http.MethodPost {
			s.methodNotAllowed(w, http.MethodPost)
			return
		}
		s.handleLogin(w, r)
		return
	}

	// 其余 API 均需登录（或无认证模式直接放行）
	if !s.authorizeAPI(r) {
		s.writeErr(w, http.StatusUnauthorized, "unauthorized", "未登录或会话已过期")
		return
	}
	// UI 被显式关闭时，除 session 外的接口一律拒绝
	if !s.cfg.UIEnabled {
		s.writeErr(w, http.StatusForbidden, "forbidden", "管理界面已禁用")
		return
	}

	type rule struct {
		methods []string
		handle  func(http.ResponseWriter, *http.Request)
	}
	var h rule
	switch urlPath {
	case "/api/list":
		h = rule{[]string{http.MethodGet}, s.handleList}
	case "/api/stat":
		h = rule{[]string{http.MethodGet}, s.handleStat}
	case "/api/mkdir":
		h = rule{[]string{http.MethodPost}, s.handleMkdir}
	case "/api/touch":
		h = rule{[]string{http.MethodPost}, s.handleTouch}
	case "/api/rename":
		h = rule{[]string{http.MethodPost}, s.handleRename}
	case "/api/move":
		h = rule{[]string{http.MethodPost}, s.handleMoveCopy}
	case "/api/copy":
		h = rule{[]string{http.MethodPost}, s.handleMoveCopy}
	case "/api/delete":
		h = rule{[]string{http.MethodPost}, s.handleDelete}
	case "/api/upload":
		h = rule{[]string{http.MethodPost}, s.handleUpload}
	case "/api/download":
		h = rule{[]string{http.MethodGet, http.MethodPost}, s.handleDownload}
	case "/api/raw":
		h = rule{[]string{http.MethodGet}, s.handleRaw}
	case "/api/thumb":
		h = rule{[]string{http.MethodGet}, s.handleThumb}
	case "/api/text":
		h = rule{[]string{http.MethodGet, http.MethodPut}, s.handleText}
	case "/api/share":
		h = rule{[]string{http.MethodPost}, s.handleShare}
	case "/api/search":
		h = rule{[]string{http.MethodGet}, s.handleSearch}
	case "/api/trash":
		h = rule{[]string{http.MethodGet}, s.handleTrashList}
	case "/api/trash/restore":
		h = rule{[]string{http.MethodPost}, s.handleTrashRestore}
	case "/api/trash/delete":
		h = rule{[]string{http.MethodPost}, s.handleTrashDelete}
	case "/api/trash/empty":
		h = rule{[]string{http.MethodPost}, s.handleTrashEmpty}
	case "/api/trash/clean":
		h = rule{[]string{http.MethodPost}, s.handleTrashClean}
	case "/api/logs":
		h = rule{[]string{http.MethodGet}, s.handleLogs}
	case "/api/logs/stream":
		h = rule{[]string{http.MethodGet}, s.handleLogsStream}
	case "/api/stats":
		h = rule{[]string{http.MethodGet}, s.handleStats}
	case "/api/logout":
		h = rule{[]string{http.MethodPost}, s.handleLogout}
	default:
		s.writeErr(w, http.StatusNotFound, "not_found", "接口不存在: "+urlPath)
		return
	}

	ok := false
	for _, m := range h.methods {
		if r.Method == m {
			ok = true
			break
		}
	}
	if !ok {
		s.methodNotAllowed(w, strings.Join(h.methods, ", "))
		return
	}
	h.handle(w, r)
}

func (s *Server) methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	s.writeErr(w, http.StatusMethodNotAllowed, "bad_request", "方法不允许")
}

// authorizeAPI 校验管理接口：未配置密码（匿名模式）放行，否则需有效会话或 Basic。
func (s *Server) authorizeAPI(r *http.Request) bool {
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

// requireWritable 只读模式下统一 403。
func (s *Server) requireWritable(w http.ResponseWriter) bool {
	if s.cfg.ReadOnly {
		s.writeErr(w, http.StatusForbidden, "readonly", "只读模式已启用，无法写入")
		return false
	}
	return true
}

// entryForPath 单条目查询（不存在返回错误）。
func (s *Server) entryForPath(logical string) (FileEntry, error) {
	fi, err := s.store.Stat(logical)
	if err != nil {
		return FileEntry{}, err
	}
	return s.entryFromInfo(path.Base(logical), logical, fi, true), nil
}

// handleShare POST /api/share {"path": "/dir/file.txt"} -> {"token": "..."}
func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	if body.Path == "" || body.Path == "/" {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	clean, err := storage.Clean(body.Path)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if _, err := s.store.Stat(clean); err != nil {
		s.writeErr(w, http.StatusNotFound, "not_found", "文件不存在")
		return
	}
	tok, err := s.sessions.IssueShareToken(clean)
	if err != nil {
		s.writeErr(w, http.StatusInternalServerError, "internal", "签发令牌失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok,
		"ttl":   int64(s.cfg.ShareTTL.Seconds()),
	})
}
