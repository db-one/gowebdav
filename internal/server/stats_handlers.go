package server

import (
	"net/http"
	"runtime"
	"time"

	"github.com/hetykai/gowebdav/internal/config"
	"github.com/hetykai/gowebdav/internal/storage"
)

// handleStats GET /api/stats（契约 §9）。
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	disk, err := storage.DiskUsage(s.store.Root())
	if err != nil {
		disk = storage.DiskInfo{}
	}
	snap := s.stats.Snapshot()

	var trashCount int
	var trashSize int64
	if s.trash != nil {
		trashCount, trashSize, _ = s.trash.Stats()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"disk":       disk,
		"root":       s.store.Root(),
		"fileCount":  snap.FileCount,
		"dirCount":   snap.DirCount,
		"totalSize":  snap.TotalSize,
		"scanning":   snap.Scanning,
		"scannedAt":  snap.UpdatedAt,
		"trashCount": trashCount,
		"trashSize":  trashSize,
		"uptimeSec":  int64(time.Since(s.started).Seconds()),
		"goVersion":  runtime.Version(),
		"version":    config.Version,
		"readonly":   s.cfg.ReadOnly,
		"basePath":   s.cfg.BasePath,
		"recent":     s.stats.Recent(8),
	})
}
