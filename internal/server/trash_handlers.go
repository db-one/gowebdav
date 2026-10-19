package server

import (
	"net/http"

	"github.com/hetykai/gowebdav/internal/logging"
	"github.com/hetykai/gowebdav/internal/storage"
)

func (s *Server) requireTrash(w http.ResponseWriter) bool {
	if s.trash == nil {
		s.writeErr(w, http.StatusForbidden, "forbidden", "回收站功能已被禁用")
		return false
	}
	return true
}

// handleTrashList GET /api/trash。
func (s *Server) handleTrashList(w http.ResponseWriter, r *http.Request) {
	if !s.requireTrash(w) {
		return
	}
	items, err := s.trash.List()
	if err != nil {
		s.handleErr(w, err, "读取回收站")
		return
	}
	if items == nil {
		items = make([]storage.TrashItem, 0)
	}
	count, size, _ := s.trash.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": count,
		"size":  size,
	})
}

// handleTrashRestore POST /api/trash/restore {"ids":[...]}。
func (s *Server) handleTrashRestore(w http.ResponseWriter, r *http.Request) {
	if !s.requireTrash(w) {
		return
	}
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil || len(body.IDs) == 0 {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "ids 不能为空")
		return
	}
	var done []string
	var failed []map[string]string
	for _, id := range body.IDs {
		newPath, err := s.trash.Restore(id)
		if err != nil {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		done = append(done, newPath)
		s.audit(r, logging.KindTrash, "restore", newPath, 200, 0).
			Msgf("还原回收站条目 → %s", newPath).Info()
		s.stats.AddOp("restore", newPath, false, 0)
	}
	if done == nil {
		done = []string{}
	}
	if failed == nil {
		failed = []map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": len(failed) == 0, "done": done, "failed": failed,
	})
}

// handleTrashDelete POST /api/trash/delete {"ids":[...]} 彻底删除。
func (s *Server) handleTrashDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireTrash(w) {
		return
	}
	if !s.requireWritable(w) {
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil || len(body.IDs) == 0 {
		s.writeErr(w, http.StatusBadRequest, "bad_request", "ids 不能为空")
		return
	}
	done, failed := s.trash.Delete(body.IDs)
	for _, id := range done {
		s.audit(r, logging.KindTrash, "purge", id, 200, 0).
			Msgf("彻底删除回收站条目 %s", id).Info()
	}
	if done == nil {
		done = []string{}
	}
	out := make([]map[string]string, 0, len(failed))
	for _, f := range failed {
		out = append(out, map[string]string{"id": f.Path, "error": f.Error})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": len(out) == 0, "done": done, "failed": out,
	})
}

// handleTrashEmpty POST /api/trash/empty 清空回收站。
func (s *Server) handleTrashEmpty(w http.ResponseWriter, r *http.Request) {
	if !s.requireTrash(w) {
		return
	}
	if !s.requireWritable(w) {
		return
	}
	if err := s.trash.Empty(); err != nil {
		s.handleErr(w, err, "清空回收站")
		return
	}
	s.audit(r, logging.KindTrash, "empty", "/"+s.cfg.TrashDirName, 200, 0).
		Msgf("清空回收站").Info()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleTrashClean POST /api/trash/clean 立即清理过期条目。
func (s *Server) handleTrashClean(w http.ResponseWriter, r *http.Request) {
	if !s.requireTrash(w) {
		return
	}
	if !s.requireWritable(w) {
		return
	}
	n, err := s.trash.CleanExpired(s.now())
	if err != nil {
		s.handleErr(w, err, "清理回收站")
		return
	}
	if n > 0 {
		s.audit(r, logging.KindTrash, "clean", "/"+s.cfg.TrashDirName, 200, 0).
			Msgf("清理 %d 个过期条目", n).Info()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cleaned": n})
}
