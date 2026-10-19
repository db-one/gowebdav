package storage

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Snapshot 是全量统计快照（由后台任务定期刷新）。
type Snapshot struct {
	FileCount int64     `json:"fileCount"`
	DirCount  int64     `json:"dirCount"`
	TotalSize int64     `json:"totalSize"`
	Scanning  bool      `json:"scanning"`
	Truncated bool      `json:"truncated"` // 因 walk 上限截断
	UpdatedAt time.Time `json:"updatedAt"`
}

// DiskInfo 磁盘用量。
type DiskInfo struct {
	Total int64 `json:"total"`
	Free  int64 `json:"free"`
	Used  int64 `json:"used"`
}

// RecentOp 最近操作（界面“最近动态”）。
type RecentOp struct {
	Name  string    `json:"name"`
	Path  string    `json:"path"`
	IsDir bool      `json:"isDir"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	Op    string    `json:"op"` // upload | mkdir | delete | rename | move | copy | edit | restore
	At    time.Time `json:"at"`
}

// Stats 维护根目录的统计快照与最近操作环。
type Stats struct {
	store    *Store
	trashRel string
	maxFiles int
	interval time.Duration

	mu   sync.RWMutex
	snap Snapshot

	opMu     sync.Mutex
	recent   []RecentOp
	opLimit  int
	scanning bool
}

// NewStats 创建统计器。maxFiles 为遍历上限，interval 为刷新周期。
func NewStats(store *Store, trashRel string, maxFiles int, interval time.Duration) *Stats {
	if interval <= 0 {
		interval = time.Minute
	}
	return &Stats{
		store:    store,
		trashRel: trashRel,
		maxFiles: maxFiles,
		interval: interval,
		snap:     Snapshot{Scanning: true},
		opLimit:  12,
	}
}

// Snapshot 返回缓存快照（立即可用）。
func (s *Stats) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.snap
	// 首扫未完成前也报告 scanning，避免界面先显示 0 误导
	out.Scanning = s.scanning || s.snap.UpdatedAt.IsZero()
	return out
}

// Run 启动后台刷新循环，直到 ctx 结束。
func (s *Stats) Run(ctx context.Context) {
	// 先做一次快速首扫（阻塞调用方可忽略）
	s.Refresh(ctx)

	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Refresh(ctx)
		}
	}
}

// Refresh 执行一次全量扫描。
func (s *Stats) Refresh(ctx context.Context) {
	s.mu.Lock()
	if s.scanning {
		s.mu.Unlock()
		return
	}
	s.scanning = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.scanning = false
		s.mu.Unlock()
	}()

	var files, dirs, total int64
	truncated := false
	limit := int64(s.maxFiles)
	if limit <= 0 {
		limit = 500000
	}
	var walked int64

	root := s.store.root
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fs.SkipAll
		default:
		}
		walked++
		if walked > limit {
			truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			// 跳过回收站与临时文件
			if p != root && s.trashRel != "" && filepath.Base(p) == s.trashRel &&
				filepath.Dir(p) == root {
				return fs.SkipDir
			}
			dirs++
			return nil
		}
		files++
		if info, e := d.Info(); e == nil {
			total += info.Size()
		}
		return nil
	})

	s.mu.Lock()
	s.snap = Snapshot{
		FileCount: files,
		DirCount:  dirs,
		TotalSize: total,
		Truncated: truncated,
		UpdatedAt: time.Now(),
	}
	s.mu.Unlock()
}

// AddOp 记录一次最近操作。
func (s *Stats) AddOp(op, logical string, isDir bool, size int64) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	item := RecentOp{
		Name:  filepath.Base(strings.TrimSuffix(logical, "/")),
		Path:  logical,
		IsDir: isDir,
		Size:  size,
		Op:    op,
		At:    time.Now(),
	}
	if item.Name == "/" || item.Name == "." {
		item.Name = "/"
	}
	if fi, err := s.store.Stat(logical); err == nil {
		item.MTime = fi.ModTime()
		if size == 0 && !isDir {
			item.Size = fi.Size()
		}
	}
	s.recent = append([]RecentOp{item}, s.recent...)
	if len(s.recent) > s.opLimit {
		s.recent = s.recent[:s.opLimit]
	}
}

// Recent 返回最近操作（新→旧）。
func (s *Stats) Recent(limit int) []RecentOp {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if limit <= 0 || limit > len(s.recent) {
		limit = len(s.recent)
	}
	out := make([]RecentOp, limit)
	copy(out, s.recent[:limit])
	return out
}

// ClearOps 清空最近操作（用于测试与配置变更）。
func (s *Stats) ClearOps() {
	s.opMu.Lock()
	s.recent = nil
	s.opMu.Unlock()
}

// SortRecent 按时间倒序（导出给测试使用）。
func SortRecent(list []RecentOp) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.After(list[j].At) })
}
