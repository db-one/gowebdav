package storage

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SearchOpts 搜索条件（对应 docs/API.md §6）。
type SearchOpts struct {
	Q           string // 关键字，支持 * ? 通配；空表示全部
	Path        string // 起始目录，默认 /
	Type        string // all | file | dir
	MinSize     int64  // 字节，0 = 不限
	MaxSize     int64  // 0 = 不限
	MtimeAfter  time.Time
	MtimeBefore time.Time
	Limit       int // 最多返回条数
	Offset      int
	Sort        string // name | size | mtime
	Order       string // asc | desc
}

// SearchResult 搜索结果。
type SearchResult struct {
	Entries   []Entry
	Total     int  // 命中并返回的总数（受 limit 约束）
	Truncated bool // 因 limit 提前截断
	Escaped   bool // 有条目因遍历上限被跳过
}

// Search 递归搜索。trashRel 为根目录下回收站的相对名（跳过）。
func (s *Store) Search(opts SearchOpts, trashRel string, walkLimit int) (SearchResult, error) {
	start := opts.Path
	if start == "" {
		start = "/"
	}
	clean, err := Clean(start)
	if err != nil {
		return SearchResult{}, err
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return SearchResult{}, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return SearchResult{}, err
	}
	if !fi.IsDir() {
		return SearchResult{}, os.ErrInvalid
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	if walkLimit <= 0 {
		walkLimit = 500000
	}
	matcher := newMatcher(opts.Q)
	res := SearchResult{Entries: make([]Entry, 0, 64)}
	var walked int
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 无权限/竞态：跳过
		}
		walked++
		if walked > walkLimit {
			res.Escaped = true
			return fs.SkipAll
		}
		// 跳过回收站（仅从根开始时才有意义）
		if d.IsDir() && p != abs && trashRel != "" {
			if filepath.Base(p) == trashRel && filepath.Dir(p) == filepath.Clean(s.root) {
				return fs.SkipDir
			}
		}
		// 排除起始目录自身
		if p == abs {
			return nil
		}
		if opts.Type == "file" && d.IsDir() {
			return nil
		}
		if opts.Type == "dir" && !d.IsDir() {
			return nil
		}
		name := d.Name()
		if !matcher.Match(name) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		// 尺寸过滤只针对文件（目录的磁盘占用不具备搜索意义）
		if opts.MinSize > 0 || opts.MaxSize > 0 {
			if info.IsDir() {
				return nil
			}
			if opts.MinSize > 0 && info.Size() < opts.MinSize {
				return nil
			}
			if opts.MaxSize > 0 && info.Size() > opts.MaxSize {
				return nil
			}
		}
		if !opts.MtimeAfter.IsZero() && info.ModTime().Before(opts.MtimeAfter) {
			return nil
		}
		if !opts.MtimeBefore.IsZero() && info.ModTime().After(opts.MtimeBefore) {
			return nil
		}
		rel, rerr := filepath.Rel(s.root, p)
		if rerr != nil {
			return nil
		}
		res.Entries = append(res.Entries, Entry{
			Name: name,
			Path: "/" + filepath.ToSlash(rel),
			Info: info,
		})
		return nil
	})
	if err != nil {
		return res, err
	}
	sortEntries(res.Entries, opts.Sort, opts.Order)
	res.Total = len(res.Entries)
	if len(res.Entries) > limit {
		res.Entries = res.Entries[:limit]
		res.Truncated = true
	}
	if opts.Offset > 0 {
		if opts.Offset >= len(res.Entries) {
			res.Entries = nil
		} else {
			res.Entries = res.Entries[opts.Offset:]
		}
	}
	return res, nil
}

// sortEntries 按指定字段排序（目录与文件混合，自然序兜底）。
func sortEntries(list []Entry, sortBy, order string) {
	desc := strings.EqualFold(order, "desc")
	less := func(a, b Entry) bool { return NaturalLess(a.Name, b.Name) }
	switch strings.ToLower(sortBy) {
	case "size":
		less = func(a, b Entry) bool {
			if a.Info.Size() != b.Info.Size() {
				return a.Info.Size() < b.Info.Size()
			}
			return NaturalLess(a.Name, b.Name)
		}
	case "mtime":
		less = func(a, b Entry) bool {
			at, bt := a.Info.ModTime(), b.Info.ModTime()
			if !at.Equal(bt) {
				return at.Before(bt)
			}
			return NaturalLess(a.Name, b.Name)
		}
	default:
	}
	// 目录始终在前（与列表一致），组内按字段排序
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.IsDir() != b.IsDir() {
			return a.IsDir()
		}
		if desc {
			return less(b, a)
		}
		return less(a, b)
	})
}

// matcher 名字匹配器：含通配符用 filepath.Match（忽略大小写），否则子串匹配。
type matcher struct {
	wildcard bool
	pattern  string
	raw      string
}

func newMatcher(q string) matcher {
	q = strings.TrimSpace(q)
	m := matcher{raw: q}
	if q == "" {
		return m
	}
	if strings.ContainsAny(q, "*?") {
		m.wildcard = true
		m.pattern = strings.ToLower(q)
	}
	return m
}

// Match 报告文件名是否命中。
func (m matcher) Match(name string) bool {
	if m.raw == "" {
		return true
	}
	if m.wildcard {
		ok, err := filepath.Match(m.pattern, strings.ToLower(name))
		return err == nil && ok
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(m.raw))
}
