package server

import (
	"archive/zip"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hetykai/gowebdav/internal/filekind"
	"github.com/hetykai/gowebdav/internal/logging"
	"github.com/hetykai/gowebdav/internal/storage"
)

// handleUpload POST /api/upload?path=/dir&overwrite=0|1
// multipart/form-data，逐文件流式落盘（不整体缓冲到内存）。
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !s.requireWritable(w) {
		return
	}
	q := r.URL.Query()
	logical, err := storage.Clean(q.Get("path"))
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusForbidden, "forbidden", "回收站不可写入")
		return
	}
	overwrite := q.Get("overwrite") == "1"
	if logical != "/" {
		if fi, serr := s.store.Stat(logical); serr != nil || !fi.IsDir() {
			s.writeErr(w, http.StatusNotFound, "not_found", "目标目录不存在")
			return
		}
	}

	mediaType := r.Header.Get("Content-Type")
	if !strings.HasPrefix(mediaType, "multipart/") {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "需要 multipart/form-data")
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "无法解析上传表单")
		return
	}

	var uploaded []map[string]any
	var failed []map[string]string
	var totalBytes int64

	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			s.writeErr(w, http.StatusBadRequest, "bad_request", "上传流被中断")
			return
		}
		fname := part.FileName()
		if fname == "" {
			part.Close()
			continue // 非文件字段
		}
		base := path.Base(filepath.ToSlash(fname))
		base = strings.ReplaceAll(base, "\x00", "")
		if base == "" || base == "." || base == ".." {
			part.Close()
			failed = append(failed, map[string]string{"name": fname, "error": "非法文件名"})
			continue
		}
		target := path.Join(logical, base)
		abs, rerr := s.store.Resolve(target, s.cfg.FollowSymlinks)
		if rerr != nil {
			part.Close()
			failed = append(failed, map[string]string{"name": base, "error": rerr.Error()})
			continue
		}
		if _, serr := os.Lstat(abs); serr == nil && !overwrite {
			part.Close()
			failed = append(failed, map[string]string{"name": base, "error": "文件已存在（未勾选覆盖）"})
			continue
		}

		n, werr := s.streamToTemp(part, abs, s.cfg.MaxUploadSize)
		part.Close()
		if werr == errTooLarge {
			s.writeErr(w, http.StatusRequestEntityTooLarge, "too_large",
				"文件 "+base+" 超过上传上限 "+filekind.HumanSize(s.cfg.MaxUploadSize))
			return
		}
		if werr != nil {
			failed = append(failed, map[string]string{"name": base, "error": werr.Error()})
			continue
		}
		totalBytes += n
		uploaded = append(uploaded, map[string]any{
			"name": base, "path": target, "size": n,
		})
		s.audit(r, logging.KindFile, "upload", target, 201, n).
			Msgf("上传 %s（%s）", target, filekind.HumanSize(n)).Info()
		s.stats.AddOp("upload", target, false, n)
	}

	if uploaded == nil {
		uploaded = []map[string]any{}
	}
	if failed == nil {
		failed = []map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       len(failed) == 0,
		"uploaded": uploaded,
		"failed":   failed,
		"total":    totalBytes,
	})
}

var errTooLarge = &tooLargeError{}

type tooLargeError struct{}

func (e *tooLargeError) Error() string { return "超过上传大小限制" }

// streamToTemp 先写入同目录临时文件（限速限量），完成后原子替换目标。
func (s *Server) streamToTemp(r io.Reader, abs string, limit int64) (int64, error) {
	tmp := abs + ".gwdupload~"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	var src io.Reader = r
	if limit > 0 {
		src = io.LimitReader(r, limit+1)
	}
	n, err := io.Copy(f, src)
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return 0, err
	}
	if limit > 0 && n > limit {
		f.Close()
		os.Remove(tmp)
		return 0, errTooLarge
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, abs); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, nil
}

// handleDownload 单文件 GET / 或 多选打包 POST /api/download。
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.downloadZip(w, r)
		return
	}
	logical, err := pathParam(r)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	s.guardHidden(w, logical)
	if w.Header().Get("Content-Type") == "application/json; charset=utf-8" {
		return // guardHidden 已写错误
	}
	abs, rerr := s.store.Resolve(logical, s.cfg.FollowSymlinks)
	if rerr != nil {
		s.handleErr(w, rerr, "下载")
		return
	}
	s.serveRawFile(w, r, abs, logical, false)
}

// downloadZip POST /api/download {"paths":[...]} → application/zip 流。
func (s *Server) downloadZip(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Paths []string `json:"paths"`
	}
	if err := decodeJSON(r, &body); err != nil || len(body.Paths) == 0 {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "paths 不能为空")
		return
	}
	type item struct {
		abs  string
		base string
	}
	items := make([]item, 0, len(body.Paths))
	for _, p := range body.Paths {
		logical, cerr := storage.Clean(p)
		if cerr != nil || logical == "/" {
			s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径: "+p)
			return
		}
		if s.trash != nil && s.trash.IsPath(logical) {
			s.writeErr(w, http.StatusForbidden, "forbidden", "回收站条目不可打包")
			return
		}
		abs, rerr := s.store.Resolve(logical, s.cfg.FollowSymlinks)
		if rerr != nil {
			s.handleErr(w, rerr, "打包")
			return
		}
		if _, serr := os.Lstat(abs); serr != nil {
			s.handleErr(w, serr, "打包")
			return
		}
		items = append(items, item{abs: abs, base: path.Base(logical)})
	}

	filename := "gowebdav-" + time.Now().Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition(filename, "attachment"))
	w.Header().Set("Cache-Control", "no-store")

	zw := zip.NewWriter(w)
	trashDir := ""
	if s.trash != nil {
		trashDir = filepath.Join(s.store.Root(), s.cfg.TrashDirName)
	}
	for _, it := range items {
		fi, err := os.Lstat(it.abs)
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			fw, err := zw.Create(it.base)
			if err != nil {
				return
			}
			src, err := os.Open(it.abs)
			if err != nil {
				continue
			}
			_, _ = io.Copy(fw, src)
			src.Close()
			continue
		}
		// 目录：递归写入
		_ = filepath.Walk(it.abs, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if p != it.abs && trashDir != "" && strings.HasPrefix(p, trashDir+string(filepath.Separator)) {
				return filepath.SkipDir
			}
			rel, rerr := filepath.Rel(it.abs, p)
			if rerr != nil {
				return nil
			}
			name := it.base
			if rel != "." {
				name = path.Join(it.base, filepath.ToSlash(rel))
			}
			if info.IsDir() {
				_, e := zw.CreateHeader(&zip.FileHeader{Name: name + "/", Method: zip.Store})
				_ = e
				return nil
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			fw, e := zw.Create(name)
			if e != nil {
				return nil
			}
			src, e := os.Open(p)
			if e != nil {
				return nil
			}
			_, _ = io.Copy(fw, src)
			src.Close()
			return nil
		})
	}
	_ = zw.Close()

	s.audit(r, logging.KindFile, "zip", strings.Join(body.Paths, ","), 200, 0).
		Msgf("打包下载 %d 项", len(body.Paths)).Info()
}

// handleRaw GET /api/raw?path=&inline=1 —— 预览用。
func (s *Server) handleRaw(w http.ResponseWriter, r *http.Request) {
	logical, err := pathParam(r)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusNotFound, "not_found", "回收站条目请先还原")
		return
	}
	abs, rerr := s.store.Resolve(logical, s.cfg.FollowSymlinks)
	if rerr != nil {
		s.handleErr(w, rerr, "读取")
		return
	}
	inline := r.URL.Query().Get("inline") == "1"
	s.serveRawFile(w, r, abs, logical, inline)
}

// handleThumb GET /api/thumb?path=&size=256。
func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	if s.thumbs == nil || !s.thumbs.Enabled() {
		s.writeErr(w, http.StatusNotFound, "not_found", "缩略图功能已禁用")
		return
	}
	logical, err := pathParam(r)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "非法路径")
		return
	}
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusNotFound, "not_found", "回收站条目请先还原")
		return
	}
	abs, rerr := s.store.Resolve(logical, s.cfg.FollowSymlinks)
	if rerr != nil {
		s.handleErr(w, rerr, "缩略图")
		return
	}
	size := atoiDefault(r.URL.Query().Get("size"), 256)
	data, terr := s.thumbs.Get(abs, size)
	if terr != nil {
		s.writeErr(w, http.StatusNotFound, "not_found", "无法生成缩略图")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// guardHidden 对隐藏/回收站路径写 404/403 错误（写入 writer 后返回）。
func (s *Server) guardHidden(w http.ResponseWriter, logical string) {
	if s.trash != nil && s.trash.IsPath(logical) {
		s.writeErr(w, http.StatusNotFound, "not_found", "路径不存在")
	}
}
