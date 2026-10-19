package server

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hetykai/gowebdav/internal/logging"
)

// handleLogs GET /api/logs?level=&q=&limit=&before=&format=。
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := atoiDefault(q.Get("limit"), 200)
	if limit < 1 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}
	var before uint64
	if v := q.Get("before"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			before = n
		}
	}
	query := logging.Query{
		Level:  q.Get("level"),
		Kind:   q.Get("kind"),
		Q:      q.Get("q"),
		Limit:  limit,
		Before: before,
	}
	entries := s.log.Query(query)

	switch q.Get("format") {
	case "csv":
		s.writeLogsCSV(w, entries, "csv")
		return
	case "text":
		s.writeLogsCSV(w, entries, "text")
		return
	}

	hasMore := len(entries) == limit
	var nextBefore uint64
	if len(entries) > 0 {
		nextBefore = entries[len(entries)-1].Seq
	}
	if entries == nil {
		entries = []*logging.Record{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":    entries,
		"nextBefore": nextBefore,
		"hasMore":    hasMore,
	})
}

// writeLogsCSV 导出日志（csv 或制表符文本）。
func (s *Server) writeLogsCSV(w http.ResponseWriter, entries []*logging.Record, format string) {
	name := "gowebdav-logs-" + time.Now().Format("20060102-150405")
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", contentDisposition(name+".csv", "attachment"))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"time", "level", "kind", "remote", "user", "method", "path", "status", "bytes", "ms", "msg"})
		for _, e := range entries {
			_ = cw.Write([]string{
				e.Time.Format(time.RFC3339Nano), e.Level, e.Kind, e.Remote, e.User,
				e.Method, e.Path, strconv.Itoa(e.Status), strconv.FormatInt(e.Bytes, 10),
				strconv.FormatInt(e.MS, 10), e.Msg,
			})
		}
		cw.Flush()
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", contentDisposition(name+".log", "attachment"))
	for _, e := range entries {
		fmt.Fprintf(w, "%s\t%s\t[%s]\t%s\t%s\t%s\t%s\t%d\t%v\t%s\n",
			e.Time.Format(time.RFC3339), strings.ToUpper(e.Level), e.Kind,
			e.Remote, e.User, e.Method, e.Path, e.Status, e.MS, e.Msg)
	}
}

// handleLogsStream GET /api/logs/stream —— SSE 实时日志（契约 §8）。
func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeErr(w, http.StatusInternalServerError, "internal", "不支持流式输出")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	flusher.Flush()

	ch := s.log.Subscribe()
	defer s.log.Unsubscribe(ch)

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case rec, open := <-ch:
			if !open {
				return
			}
			b, err := json.Marshal(rec)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
