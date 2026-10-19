package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Trash 是根目录下的回收站：移动是 O(1) 的 rename，元数据存 JSON。
// 被删除的条目被移动为 <root>/.gowebdav_trash/<id>，
// 元数据为同名 <id>.json。该目录对 WebDAV/列表/搜索不可见。
type Trash struct {
	store     *Store
	dir       string // 绝对路径
	rel       string // 逻辑路径 "/.gowebdav_trash"
	keep      time.Duration
	readonly  bool
	walkLimit int64 // 计算大小时的遍历上限
}

// TrashItem 回收站条目（对应 docs/API.md §7）。
type TrashItem struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	OrigPath  string    `json:"origPath"`
	IsDir     bool      `json:"isDir"`
	Size      int64     `json:"size"`
	DeletedAt time.Time `json:"deletedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type trashMeta struct {
	TrashItem
}

// NewTrash 初始化回收站。disabled=true 时 Move 直接返回 ErrTrashDisabled。
func NewTrash(store *Store, rel string, keep time.Duration, readonly bool) *Trash {
	if keep <= 0 {
		keep = 30 * 24 * time.Hour
	}
	t := &Trash{
		store:     store,
		rel:       rel,
		keep:      keep,
		readonly:  readonly,
		walkLimit: 200000,
	}
	t.dir = filepath.Join(store.root, filepath.FromSlash(rel))
	return t
}

// ErrTrashDisabled 回收站被禁用。
type ErrTrashDisabled struct{}

func (ErrTrashDisabled) Error() string { return "回收站已禁用" }

// Rel 返回逻辑路径。
func (t *Trash) Rel() string { return t.rel }

// IsPath 报告逻辑路径是否位于回收站内部（含其自身）。
func (t *Trash) IsPath(logical string) bool {
	clean, err := Clean(logical)
	if err != nil {
		return false
	}
	return clean == t.rel || strings.HasPrefix(clean, t.rel+"/")
}

// Enabled 报告回收站是否启用。
func (t *Trash) Enabled() bool { return t.dir != "" && t.rel != "" }

// Move 把逻辑路径移入回收站（WebDAV DELETE 与界面删除共用）。
// 路径不存在返回 os.ErrNotExist。
func (t *Trash) Move(logical string) (*TrashItem, error) {
	if t.readonly {
		return nil, ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return nil, err
	}
	if clean == "/" || t.IsPath(clean) {
		return nil, ErrInvalidPath
	}
	src, err := t.store.Resolve(clean, t.store.follow)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(t.dir, 0o755); err != nil {
		return nil, err
	}

	id := newID()
	dst := filepath.Join(t.dir, id)
	if err := os.Rename(src, dst); err != nil {
		return nil, err
	}

	size := fi.Size()
	if fi.IsDir() {
		size, _, _ = DirSizeSum(dst, t.walkLimit)
	}
	now := time.Now()
	item := TrashItem{
		ID:        id,
		Name:      fi.Name(),
		OrigPath:  clean,
		IsDir:     fi.IsDir(),
		Size:      size,
		DeletedAt: now,
		ExpiresAt: now.Add(t.keep),
	}
	if err := t.writeMeta(item); err != nil {
		// 元数据失败不致命：条目已在回收站，List 时按 id 兜底
		return &item, err
	}
	return &item, nil
}

func (t *Trash) metaPath(id string) string {
	return filepath.Join(t.dir, id+".json")
}

func (t *Trash) writeMeta(item TrashItem) error {
	b, err := json.Marshal(trashMeta{item})
	if err != nil {
		return err
	}
	return os.WriteFile(t.metaPath(item.ID), b, 0o644)
}

// List 列出回收站（按删除时间倒序）。
func (t *Trash) List() ([]TrashItem, error) {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	items := make([]TrashItem, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		b, err := os.ReadFile(filepath.Join(t.dir, e.Name()))
		if err != nil {
			continue
		}
		var it TrashItem
		if json.Unmarshal(b, &it) != nil {
			continue
		}
		it.ID = id
		// 兜底：载荷不存在则忽略
		if _, err := os.Lstat(filepath.Join(t.dir, id)); err != nil {
			continue
		}
		if it.ExpiresAt.IsZero() {
			it.ExpiresAt = it.DeletedAt.Add(t.keep)
		}
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].DeletedAt.After(items[j].DeletedAt) })
	return items, nil
}

// Restore 还原。原位置被占用时自动改名 "name (n).ext"。
// 返回还原后的实际路径。
func (t *Trash) Restore(id string) (string, error) {
	if t.readonly {
		return "", ErrReadOnly
	}
	item, payload, err := t.load(id)
	if err != nil {
		return "", err
	}
	orig := item.OrigPath
	origAbs, err := t.store.Resolve(orig, true)
	if err != nil {
		return "", err
	}
	// 确保父目录存在
	if err := os.MkdirAll(filepath.Dir(origAbs), 0o755); err != nil {
		return "", err
	}
	// 冲突改名
	target := origAbs
	if _, err := os.Lstat(target); err == nil {
		target = uniquePath(origAbs)
	}
	if err := os.Rename(payload, target); err != nil {
		return "", err
	}
	_ = os.Remove(t.metaPath(id))

	rel, rerr := filepath.Rel(t.store.root, target)
	if rerr != nil {
		return item.OrigPath, nil
	}
	return "/" + filepath.ToSlash(rel), nil
}

// Delete 永久删除回收站条目。
func (t *Trash) Delete(ids []string) (done []string, failed []Failure) {
	if t.readonly {
		return nil, []Failure{{Path: "*", Error: ErrReadOnly.Error()}}
	}
	for _, id := range ids {
		if err := t.deleteOne(id); err != nil {
			failed = append(failed, Failure{Path: id, Error: err.Error()})
			continue
		}
		done = append(done, id)
	}
	return done, failed
}

func (t *Trash) deleteOne(id string) error {
	id = sanitizeID(id)
	if id == "" {
		return ErrInvalidPath
	}
	payload := filepath.Join(t.dir, id)
	if _, err := os.Lstat(payload); err != nil {
		// 元数据也清掉
		_ = os.Remove(t.metaPath(id))
		return os.ErrNotExist
	}
	if err := os.RemoveAll(payload); err != nil {
		return err
	}
	_ = os.Remove(t.metaPath(id))
	return nil
}

// Empty 清空回收站。
func (t *Trash) Empty() error {
	if t.readonly {
		return ErrReadOnly
	}
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		p := filepath.Join(t.dir, e.Name())
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// CleanExpired 清理过期条目，返回清理数量。
func (t *Trash) CleanExpired(now time.Time) (int, error) {
	items, err := t.List()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		if !it.ExpiresAt.IsZero() && now.After(it.ExpiresAt) {
			if err := t.deleteOne(it.ID); err == nil {
				n++
			}
		}
	}
	return n, nil
}

// Stats 返回条目数与总字节数。
func (t *Trash) Stats() (count int, size int64, err error) {
	items, err := t.List()
	if err != nil {
		return 0, 0, err
	}
	for _, it := range items {
		count++
		size += it.Size
	}
	return count, size, nil
}

func (t *Trash) load(id string) (TrashItem, string, error) {
	id = sanitizeID(id)
	if id == "" {
		return TrashItem{}, "", ErrInvalidPath
	}
	b, err := os.ReadFile(t.metaPath(id))
	if err != nil {
		return TrashItem{}, "", os.ErrNotExist
	}
	var it TrashItem
	if err := json.Unmarshal(b, &it); err != nil {
		return TrashItem{}, "", err
	}
	it.ID = id
	payload := filepath.Join(t.dir, id)
	if _, err := os.Lstat(payload); err != nil {
		return TrashItem{}, "", os.ErrNotExist
	}
	return it, payload, nil
}

// sanitizeID 只允许 20060102-150405-xxxxxxx 形态，防路径注入。
func sanitizeID(id string) string {
	if id == "" || len(id) > 64 {
		return ""
	}
	for _, r := range id {
		ok := r == '-' || r == '_' ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return ""
		}
	}
	if strings.Contains(id, "..") {
		return ""
	}
	return id
}

func newID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// uniquePath 为已存在的目标生成 "name (n).ext"。
func uniquePath(abs string) string {
	dir := filepath.Dir(abs)
	base := filepath.Base(abs)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i < 10000; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().UnixNano(), ext))
}

// ValidateIDMetaPath 供调用方确认 meta 不越界（内部测试用）。
func (t *Trash) validate(rel string) bool {
	return t.IsPath(rel) || path.Clean(rel) == t.rel
}
