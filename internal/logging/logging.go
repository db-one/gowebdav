// Package logging 提供三路输出：stdout 结构化日志、内存环形缓冲（供 Web 界面查询）、
// 可选的审计日志文件（JSON Lines）。同时支持 SSE 实时订阅。
package logging

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Level 日志级别。
type Level int

// 级别常量，数值越大越严重。
const (
	Debug Level = iota
	Info
	Warn
	Error
)

func (l Level) String() string {
	switch l {
	case Debug:
		return "debug"
	case Info:
		return "info"
	case Warn:
		return "warn"
	case Error:
		return "error"
	}
	return "info"
}

// ParseLevel 解析字符串级别，无法识别时返回 Info。
func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return Debug
	case "warn", "warning":
		return Warn
	case "error":
		return Error
	}
	return Info
}

// Kind 日志分类。
const (
	KindWebDAV = "webdav"
	KindWeb    = "web"
	KindAuth   = "auth"
	KindSystem = "system"
	KindTrash  = "trash"
	KindFile   = "file"
)

// Record 一条日志。
type Record struct {
	Seq    uint64    `json:"seq"`
	Time   time.Time `json:"time"`
	Level  string    `json:"level"`
	Kind   string    `json:"kind"`
	Remote string    `json:"remote,omitempty"`
	User   string    `json:"user,omitempty"`
	Method string    `json:"method,omitempty"`
	Path   string    `json:"path,omitempty"`
	Status int       `json:"status,omitempty"`
	Bytes  int64     `json:"bytes,omitempty"`
	MS     int64     `json:"ms,omitempty"`
	Msg    string    `json:"msg,omitempty"`
}

// Query 日志过滤条件。
type Query struct {
	Level  string
	Kind   string
	Q      string
	Limit  int
	Before uint64 // 返回 Seq < Before 的记录（分页游标），0 表示不分页
}

// Logger 是环形缓冲 + 订阅中心的实现。
type Logger struct {
	mu       sync.RWMutex
	buf      []*Record
	size     int
	head     int
	count    int
	seq      atomic.Uint64
	minLevel Level
	format   string

	auditMu sync.Mutex
	audit   io.WriteCloser

	subsMu sync.Mutex
	subs   map[chan *Record]struct{}

	start time.Time
}

// New 创建 Logger。ring 为缓冲条数，level 为最低记录级别（内存缓冲始终记录全部级别，
// level 只影响 stdout 输出），format 为 "text"|"json"。
func New(ring int, level Level, format string) *Logger {
	if ring < 1 {
		ring = 100
	}
	return &Logger{
		buf:      make([]*Record, ring),
		size:     ring,
		minLevel: level,
		format:   format,
		subs:     make(map[chan *Record]struct{}),
		start:    time.Now(),
	}
}

// EnableAuditFile 打开审计日志文件（JSON Lines）。
func (l *Logger) EnableAuditFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.audit = f
	l.mu.Unlock()
	return nil
}

// Close 关闭审计文件。
func (l *Logger) Close() error {
	l.mu.Lock()
	a := l.audit
	l.audit = nil
	l.mu.Unlock()
	if a != nil {
		return a.Close()
	}
	return nil
}

// Uptime 返回启动至今的时长。
func (l *Logger) Uptime() time.Duration { return time.Since(l.start) }

// log 内部：写入缓冲与订阅者。
func (l *Logger) log(r *Record) {
	r.Seq = l.seq.Add(1)
	if r.Time.IsZero() {
		r.Time = time.Now()
	}

	l.mu.Lock()
	l.buf[l.head] = r
	l.head = (l.head + 1) % l.size
	if l.count < l.size {
		l.count++
	}
	audit := l.audit
	l.mu.Unlock()

	if audit != nil {
		b, err := json.Marshal(r)
		if err == nil {
			l.auditMu.Lock()
			_, _ = audit.Write(append(b, '\n'))
			l.auditMu.Unlock()
		}
	}

	// stdout
	if levelOf(r.Level) >= l.minLevel {
		l.writeStdout(r)
	}

	l.subsMu.Lock()
	for ch := range l.subs {
		select {
		case ch <- r:
		default: // 订阅者太慢则丢弃
		}
	}
	l.subsMu.Unlock()
}

func (l *Logger) writeStdout(r *Record) {
	var out string
	if l.format == "json" {
		b, err := json.Marshal(r)
		if err != nil {
			return
		}
		out = string(b)
	} else {
		var sb strings.Builder
		sb.WriteString(r.Time.Format("2006-01-02 15:04:05.000"))
		sb.WriteString(" ")
		sb.WriteString(strings.ToUpper(r.Level))
		fmt.Fprintf(&sb, " [%s]", r.Kind)
		if r.Remote != "" {
			fmt.Fprintf(&sb, " %s", r.Remote)
		}
		if r.Method != "" {
			fmt.Fprintf(&sb, " %s %s", r.Method, r.Path)
		} else if r.Path != "" {
			fmt.Fprintf(&sb, " %s", r.Path)
		}
		if r.Status != 0 {
			fmt.Fprintf(&sb, " -> %d", r.Status)
		}
		if r.Bytes > 0 {
			fmt.Fprintf(&sb, " (%s)", humanBytes(r.Bytes))
		}
		if r.MS > 0 {
			fmt.Fprintf(&sb, " %dms", r.MS)
		}
		if r.Msg != "" {
			sb.WriteString(" | ")
			sb.WriteString(r.Msg)
		}
		out = sb.String()
	}
	if r.Level == "error" {
		_, _ = io.WriteString(os.Stderr, out+"\n")
	} else {
		_, _ = io.WriteString(os.Stdout, out+"\n")
	}
}

// Entry 是链式构造日志的辅助类型。
type Entry struct {
	l *Logger
	r Record
}

// With 开始一条日志。
func (l *Logger) With(kind string) *Entry {
	return &Entry{l: l, r: Record{Kind: kind, Time: time.Now()}}
}

func (e *Entry) Remote(v string) *Entry { e.r.Remote = v; return e }
func (e *Entry) User(v string) *Entry   { e.r.User = v; return e }
func (e *Entry) Method(v string) *Entry { e.r.Method = v; return e }
func (e *Entry) Path(v string) *Entry   { e.r.Path = v; return e }
func (e *Entry) Status(v int) *Entry    { e.r.Status = v; return e }
func (e *Entry) Bytes(v int64) *Entry   { e.r.Bytes = v; return e }
func (e *Entry) MS(v int64) *Entry      { e.r.MS = v; return e }
func (e *Entry) Msgf(f string, a ...any) *Entry {
	e.r.Msg = fmt.Sprintf(f, a...)
	return e
}

// Debug 以 debug 级别输出。
func (e *Entry) Debug() { r := e.r; r.Level = "debug"; e.l.log(&r) }

// Info 以 info 级别输出。
func (e *Entry) Info() { r := e.r; r.Level = "info"; e.l.log(&r) }

// Warn 以 warn 级别输出。
func (e *Entry) Warn() { r := e.r; r.Level = "warn"; e.l.log(&r) }

// Error 以 error 级别输出。
func (e *Entry) Error() { r := e.r; r.Level = "error"; e.l.log(&r) }

// Logf 简单格式化日志（kind=system）。
func (l *Logger) Infof(f string, a ...any) { l.With(KindSystem).Msgf(f, a...).Info() }
func (l *Logger) Warnf(f string, a ...any) { l.With(KindSystem).Msgf(f, a...).Warn() }
func (l *Logger) Errorf(f string, a ...any) {
	l.With(KindSystem).Msgf(f, a...).Error()
}

// Query 按条件从新到旧取日志。
func (l *Logger) Query(q Query) []*Record {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	want := levelOf(q.Level)
	needle := strings.ToLower(q.Q)

	l.mu.RLock()
	out := make([]*Record, 0, q.Limit)
	// 从最新往旧遍历
	for i := 0; i < l.count; i++ {
		idx := (l.head - 1 - i + l.size*2) % l.size
		r := l.buf[idx]
		if r == nil {
			continue
		}
		if q.Before != 0 && r.Seq >= q.Before {
			continue
		}
		if q.Level != "" && q.Level != "all" && levelOf(r.Level) < want {
			continue
		}
		if q.Kind != "" && q.Kind != "all" && r.Kind != q.Kind {
			continue
		}
		if needle != "" && !match(r, needle) {
			continue
		}
		out = append(out, r)
		if len(out) >= q.Limit {
			break
		}
	}
	l.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	return out
}

func match(r *Record, needle string) bool {
	for _, s := range []string{r.Path, r.Msg, r.Remote, r.Method, r.Kind, r.User} {
		if strings.Contains(strings.ToLower(s), needle) {
			return true
		}
	}
	return false
}

// Len 返回缓冲中的记录数。
func (l *Logger) Len() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.count
}

// NextSeq 返回下一个可用 seq（不消费）。
func (l *Logger) NextSeq() uint64 { return l.seq.Load() }

// Subscribe 注册一个实时订阅者；返回的通道由调用方读取，用完必须 Unsubscribe。
func (l *Logger) Subscribe() chan *Record {
	ch := make(chan *Record, 64)
	l.subsMu.Lock()
	l.subs[ch] = struct{}{}
	l.subsMu.Unlock()
	return ch
}

// Unsubscribe 注销订阅者。
func (l *Logger) Unsubscribe(ch chan *Record) {
	l.subsMu.Lock()
	delete(l.subs, ch)
	l.subsMu.Unlock()
	close(ch)
}

func levelOf(s string) Level {
	switch strings.ToLower(s) {
	case "debug":
		return Debug
	case "warn", "warning":
		return Warn
	case "error":
		return Error
	}
	return Info
}

func humanBytes(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	f := float64(n)
	i := -1
	for f >= u && i < len(units)-1 {
		f /= u
		i++
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
