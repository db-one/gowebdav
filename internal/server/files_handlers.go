package server

import (
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/hetykai/gowebdav/internal/filekind"
	"github.com/hetykai/gowebdav/internal/logging"
	"github.com/hetykai/gowebdav/internal/storage"
)

// handleList GET /api/list?path=/。
func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	logical, err := pathParam(r)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusForbidden, "forbidden", "回收站内目录请通过 /api/trash 访问")
		return
	}
	entries, err := s.store.List(logical, trashRelPath(s))
	if err != nil {
		if os.IsNotExist(err) || os.IsPermission(err) {
			s.handleErr(w, err, "列举目录")
			return
		}
		s.handleErr(w, err, "列举目录")
		return
	}
	out := make([]FileEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, s.entryOf(e))
	}
	var parent *string
	if logical != "/" {
		p := path.Dir(logical)
		parent = &p
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    logical,
		"parent":  parent,
		"total":   len(out),
		"entries": out,
	})
}

// handleStat GET /api/stat?path=/a.txt。
func (s *Server) handleStat(w http.ResponseWriter, r *http.Request) {
	logical, err := pathParam(r)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	entry, err := s.entryForPath(logical)
	if err != nil {
		s.handleErr(w, err, "获取文件信息")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

// handleMkdir POST /api/mkdir {"path":"/newdir"}。
func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	logical, err := storage.Clean(body.Path)
	if err != nil || logical == "/" {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusForbidden, "forbidden", "回收站不可直接写入")
		return
	}
	created, err := s.store.Mkdir(logical)
	if err != nil {
		if os.IsExist(err) {
			s.writeErr(w, http.StatusConflict, "conflict", "目录已存在")
			return
		}
		s.handleErr(w, err, "创建目录")
		return
	}
	s.audit(r, logging.KindFile, "mkdir", created, 201, 0).
		Msgf("新建目录 %s", created).Info()
	s.stats.AddOp("mkdir", created, true, 0)
	entry, _ := s.entryForPath(created)
	writeJSON(w, http.StatusCreated, entry)
}

// handleTouch POST /api/touch {"path":"/new.txt"}。
func (s *Server) handleTouch(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	logical, err := storage.Clean(body.Path)
	if err != nil || logical == "/" {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusForbidden, "forbidden", "回收站不可直接写入")
		return
	}
	created, err := s.store.Touch(logical)
	if err != nil {
		if os.IsExist(err) || err == storage.ErrConflict {
			s.writeErr(w, http.StatusConflict, "conflict", "文件已存在")
			return
		}
		s.handleErr(w, err, "创建文件")
		return
	}
	s.audit(r, logging.KindFile, "touch", created, 201, 0).
		Msgf("新建文件 %s", created).Info()
	s.stats.AddOp("edit", created, false, 0)
	entry, _ := s.entryForPath(created)
	writeJSON(w, http.StatusCreated, entry)
}

// handleRename POST /api/rename {"path":"/a.txt","newName":"b.txt"}。
func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	newPath, err := s.store.Rename(body.Path, body.NewName)
	if err != nil {
		if err == storage.ErrConflict || os.IsExist(err) {
			s.writeErr(w, http.StatusConflict, "conflict", "同名文件已存在")
			return
		}
		s.handleErr(w, err, "重命名")
		return
	}
	s.propsMove(body.Path, newPath)
	s.audit(r, logging.KindFile, "rename", body.Path+" → "+newPath, 200, 0).
		Msgf("重命名 %s → %s", body.Path, newPath).Info()
	s.stats.AddOp("rename", newPath, false, 0)
	entry, _ := s.entryForPath(newPath)
	writeJSON(w, http.StatusOK, entry)
}

// handleMoveCopy POST /api/move|/api/copy。
func (s *Server) handleMoveCopy(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		Paths     []string `json:"paths"`
		Dest      string   `json:"dest"`
		Overwrite bool     `json:"overwrite"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	if len(body.Paths) == 0 {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "paths 不能为空")
		return
	}
	if s.trash != nil {
		for _, p := range body.Paths {
			if s.trash.IsPath(p) {
				s.writeErr(w, http.StatusForbidden, "forbidden", "回收站内条目请通过 /api/trash 操作")
				return
			}
		}
	}
	var done []string
	var failed []storage.Failure
	var err error
	if strings.HasSuffix(r.URL.Path, "/copy") {
		done, failed, err = s.store.CopyTo(body.Paths, body.Dest, body.Overwrite, s.propsMove)
	} else {
		done, failed, err = s.store.MoveTo(body.Paths, body.Dest, body.Overwrite, s.propsMove)
	}
	if err != nil {
		s.handleErr(w, err, "移动")
		return
	}
	op := "move"
	if strings.HasSuffix(r.URL.Path, "/copy") {
		op = "copy"
	}
	for _, d := range done {
		s.audit(r, logging.KindFile, op, d, 200, 0).
			Msgf("%s → %s", op, d).Info()
		s.stats.AddOp(op, d, false, 0)
	}
	if done == nil {
		done = []string{}
	}
	if failed == nil {
		failed = []storage.Failure{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     len(failed) == 0,
		"done":   done,
		"failed": failed,
	})
}

// handleDelete POST /api/delete {"paths":[],"permanent":false}。
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		Paths     []string `json:"paths"`
		Permanent bool     `json:"permanent"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	if len(body.Paths) == 0 {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "paths 不能为空")
		return
	}
	useTrash := s.trash != nil && !body.Permanent

	var done []string
	var failed []storage.Failure
	for _, p := range body.Paths {
		logical, cerr := storage.Clean(p)
		if cerr != nil || logical == "/" {
			failed = append(failed, storage.Failure{Path: p, Error: "非法路径"})
			continue
		}
		if s.trash != nil && s.trash.IsPath(logical) {
			failed = append(failed, storage.Failure{Path: p, Error: "回收站条目请通过回收站接口删除"})
			continue
		}
		var err error
		if useTrash {
			_, err = s.trash.Move(logical)
		} else {
			err = s.store.Remove(logical)
		}
		if err != nil {
			failed = append(failed, storage.Failure{Path: p, Error: err.Error()})
			continue
		}
		done = append(done, logical)
		s.propsDelete(logical)
		kind := "trash"
		if !useTrash {
			kind = "purge"
		}
		s.audit(r, logging.KindTrash, kind, logical, 200, 0).
			Msgf("删除 %s（%s）", logical, map[bool]string{true: "移入回收站", false: "永久删除"}[useTrash]).Info()
		s.stats.AddOp("delete", logical, false, 0)
	}
	if done == nil {
		done = []string{}
	}
	if failed == nil {
		failed = []storage.Failure{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     len(failed) == 0,
		"done":   done,
		"failed": failed,
	})
}

// handleSearch GET /api/search。
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opts := storage.SearchOpts{
		Q:      q.Get("q"),
		Path:   q.Get("path"),
		Type:   q.Get("type"),
		Limit:  atoiDefault(q.Get("limit"), 200),
		Offset: atoiDefault(q.Get("offset"), 0),
		Sort:   q.Get("sort"),
		Order:  q.Get("order"),
	}
	if opts.Path == "" {
		opts.Path = "/"
	}
	opts.MinSize = int64(atoiDefault(q.Get("minSize"), 0))
	opts.MaxSize = int64(atoiDefault(q.Get("maxSize"), 0))
	if v := q.Get("mtimeAfter"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			opts.MtimeAfter = t
		}
	}
	if v := q.Get("mtimeBefore"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			opts.MtimeBefore = t
		}
	}
	if opts.Type != "file" && opts.Type != "dir" {
		opts.Type = "all"
	}
	if opts.Sort == "" {
		opts.Sort = "name"
	}
	if opts.Limit <= 0 || opts.Limit > s.cfg.SearchLimit {
		opts.Limit = s.cfg.SearchLimit
	}

	start := time.Now()
	res, err := s.store.Search(opts, s.cfg.TrashDirName, s.cfg.WalkMaxFiles)
	if err != nil {
		s.handleErr(w, err, "搜索")
		return
	}
	out := make([]FileEntry, 0, len(res.Entries))
	for _, e := range res.Entries {
		out = append(out, s.entryOf(e))
	}
	truncated := res.Truncated || res.Escaped
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":   out,
		"total":     res.Total,
		"truncated": truncated,
		"elapsedMs": time.Since(start).Milliseconds(),
	})
}

// handleText GET/PUT /api/text —— 在线编辑（契约 §4）。
func (s *Server) handleText(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		s.putText(w, r)
		return
	}
	s.getText(w, r)
}

func (s *Server) getText(w http.ResponseWriter, r *http.Request) {
	logical, err := pathParam(r)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	f, fi, err := s.store.OpenRead(logical)
	if err != nil {
		s.handleErr(w, err, "读取文件")
		return
	}
	defer f.Close()
	if fi.IsDir() {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "是目录，不可编辑")
		return
	}

	resp := map[string]any{
		"path":      logical,
		"size":      fi.Size(),
		"mtime":     fi.ModTime().UTC().Format(time.RFC3339),
		"etag":      etagOf(fi),
		"truncated": false,
		"binary":    false,
		"encoding":  "utf-8",
	}

	if fi.Size() > filekind.MaxEditTextBytes {
		resp["truncated"] = true
		resp["content"] = ""
		writeJSON(w, http.StatusOK, resp)
		return
	}

	head := make([]byte, 8192)
	n, _ := f.Read(head)
	if filekind.IsBinary(head[:n]) {
		resp["binary"] = true
		resp["content"] = ""
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if _, err := f.Seek(0, 0); err != nil {
		s.handleErr(w, err, "读取文件")
		return
	}
	data, err := s.readFileAll(f, fi.Size())
	if err != nil {
		s.handleErr(w, err, "读取文件")
		return
	}
	// 读取后可能被并发修改：大小超过上限同样截断
	if int64(len(data)) > filekind.MaxEditTextBytes {
		resp["truncated"] = true
		resp["content"] = ""
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp["content"] = string(data)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) readFileAll(f *os.File, size int64) ([]byte, error) {
	if size < 0 {
		size = 0
	}
	if size > filekind.MaxEditTextBytes+1 {
		size = filekind.MaxEditTextBytes + 1
	}
	buf := make([]byte, size)
	var got int
	for got < len(buf) {
		n, err := f.Read(buf[got:])
		got += n
		if err != nil {
			break
		}
	}
	return buf[:got], nil
}

func (s *Server) putText(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		ETag    string `json:"etag"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "请求体必须是 JSON")
		return
	}
	if int64(len(body.Content)) > filekind.MaxEditTextBytes {
		s.writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "内容超过 2MB 编辑上限")
		return
	}
	logical, err := storage.Clean(body.Path)
	if err != nil || logical == "/" {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusForbidden, "forbidden", "回收站不可直接写入")
		return
	}

	// 并发保护：etag 不符 → 409
	if body.ETag != "" {
		if fi, serr := s.store.Stat(logical); serr == nil {
			if etagOf(fi) != body.ETag {
				s.writeErr(w, http.StatusConflict, "conflict", "文件在磁盘上已被修改，请刷新后重试")
				return
			}
		}
	}

	if _, err := s.store.WriteAtomic(logical, strings.NewReader(body.Content), 0o644); err != nil {
		s.handleErr(w, err, "保存文件")
		return
	}
	s.audit(r, logging.KindFile, "edit", logical, 200, int64(len(body.Content))).
		Msgf("在线编辑保存 %s（%d 字节）", logical, len(body.Content)).Info()
	s.stats.AddOp("edit", logical, false, int64(len(body.Content)))

	entry, _ := s.entryForPath(logical)
	writeJSON(w, http.StatusOK, entry)
}

// propsMove 同步死属性到新路径（界面重命名/移动/复制用）。
func (s *Server) propsMove(src, dst string) { s.props.move(src, dst) }

// propsDelete 清除路径及其子路径的死属性（界面删除用）。
func (s *Server) propsDelete(logical string) { s.props.deleteSubtree(logical) }

// audit 构造一条带请求上下文的日志条目。
func (s *Server) audit(r *http.Request, kind, op, target string, status int, n int64) *logging.Entry {
	return s.log.With(kind).
		Remote(s.clientIP(r)).
		User(userOf(r)).
		Method(op).
		Path(target).
		Status(status).
		Bytes(n)
}

func userOf(r *http.Request) string {
	if u, _, ok := r.BasicAuth(); ok && u != "" {
		return u
	}
	return "admin"
}

func trashRelPath(s *Server) string {
	if s.trash == nil {
		return ""
	}
	return s.trash.Rel()
}

func atoiDefault(v string, def int) int {
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
