package storage

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Entry 是目录列举/搜索的基本单元。
type Entry struct {
	Name       string      // 文件名（不含路径）
	Path       string      // 逻辑路径（/ 开头）
	Info       os.FileInfo // 底层元数据
	ChildCount int         // 子项数量（仅目录有效，0 表示空目录）
}

// IsDir 是否为目录。
func (e Entry) IsDir() bool { return e.Info.IsDir() }

// HasChildren 是否有子项（仅目录）。
func (e Entry) HasChildren() bool { return e.ChildCount > 0 }

// Mkdir 创建单级目录。
func (s *Store) Mkdir(logical string) (string, error) {
	if s.readonly {
		return "", ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return "", err
	}
	if clean == "/" {
		return "", ErrConflict
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return "", err
	}
	if err := os.Mkdir(abs, 0o755); err != nil {
		return "", err
	}
	return clean, nil
}

// MkdirAll 创建多级目录（用于上传子目录）。
func (s *Store) MkdirAll(logical string) (string, error) {
	if s.readonly {
		return "", ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return "", err
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	return clean, nil
}

// Touch 创建空文件；已存在返回 ErrConflict。
func (s *Store) Touch(logical string) (string, error) {
	if s.readonly {
		return "", ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return "", err
	}
	if clean == "/" || strings.HasSuffix(clean, "/") {
		return "", ErrInvalidPath
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(abs); err == nil {
		return "", ErrConflict
	} else if !os.IsNotExist(err) {
		return "", err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	f.Close()
	return clean, nil
}

// Stat 获取元数据。
func (s *Store) Stat(logical string) (os.FileInfo, error) {
	clean, err := Clean(logical)
	if err != nil {
		return nil, err
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return nil, err
	}
	return os.Lstat(abs)
}

// List 列举目录。根目录下的回收站目录被隐藏。
// 返回值已按「目录在前 + 自然序」排序。hideHidden=false 时保留点开头文件。
func (s *Store) List(logical string, trashRel string) ([]Entry, error) {
	clean, err := Clean(logical)
	if err != nil {
		return nil, err
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, os.ErrInvalid
	}
	dirEntries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		// 根目录下隐藏回收站
		if clean == "/" && trashRel != "" && name == strings.TrimPrefix(trashRel, "/") {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue // 中途被删等竞态
		}
		entry := Entry{
			Name: name,
			Path: path.Join(clean, name),
			Info: fi,
		}
		// 目录统计子项数量（空目录显示不同图标）
		if fi.IsDir() {
			childAbs := path.Join(abs, name)
			if children, err := os.ReadDir(childAbs); err == nil {
				entry.ChildCount = len(children)
			}
		}
		out = append(out, entry)
	}
	SortEntries(out)
	return out, nil
}

// SortEntries 「目录在前，其次按自然序（不区分大小写、数字段按数值比较）」。
func SortEntries(list []Entry) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.IsDir() != b.IsDir() {
			return a.IsDir()
		}
		return NaturalLess(a.Name, b.Name)
	})
}

// NaturalLess 自然序比较：数字按数值、字母忽略大小写。
func NaturalLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	i, j := 0, 0
	for i < len(la) && j < len(lb) {
		ca, cb := la[i], lb[j]
		if isDigit(ca) && isDigit(cb) {
			// 跳过前导零，取数字段
			si, sj := i, j
			for i < len(la) && isDigit(la[i]) {
				i++
			}
			for j < len(lb) && isDigit(lb[j]) {
				j++
			}
			na := strings.TrimLeft(la[si:i], "0")
			nb := strings.TrimLeft(lb[sj:j], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue
		}
		if ca != cb {
			return ca < cb
		}
		i++
		j++
	}
	// 前缀相同：短的在前；"a.txt" vs "a1"：非数字结束符优先
	return len(la)-i < len(lb)-j
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// Rename 同目录改名。newName 不能含路径分隔符。
func (s *Store) Rename(logical, newName string) (string, error) {
	if s.readonly {
		return "", ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return "", err
	}
	if clean == "/" {
		return "", ErrInvalidPath
	}
	newName = strings.TrimSpace(newName)
	if newName == "" || newName == "." || newName == ".." ||
		strings.ContainsAny(newName, `/\`) || strings.ContainsRune(newName, 0) {
		return "", ErrInvalidPath
	}
	srcAbs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return "", err
	}
	dirAbs := filepath.Dir(srcAbs)
	dstAbs := filepath.Join(dirAbs, newName)
	// 目标必须仍在根内（newName 无分隔符，天然满足）
	if _, err := os.Lstat(dstAbs); err == nil {
		return "", ErrConflict
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.Rename(srcAbs, dstAbs); err != nil {
		return "", err
	}
	return path.Join(path.Dir(clean), newName), nil
}

// MoveTo 把多个源移动到目标目录。overwrite=false 时冲突返回 ErrConflict。
// 返回成功与失败列表。
func (s *Store) MoveTo(sources []string, destDir string, overwrite bool, onMoved func(src, dst string)) (done []string, failed []Failure, err error) {
	if s.readonly {
		return nil, nil, ErrReadOnly
	}
	dest, err := Clean(destDir)
	if err != nil {
		return nil, nil, err
	}
	destAbs, err := s.Resolve(dest, s.follow)
	if err != nil {
		return nil, nil, err
	}
	if fi, err := os.Stat(destAbs); err != nil || !fi.IsDir() {
		return nil, nil, os.ErrNotExist
	}
	for _, src := range sources {
		sc, err := Clean(src)
		if err != nil {
			failed = append(failed, Failure{Path: src, Error: err.Error()})
			continue
		}
		if sc == "/" {
			failed = append(failed, Failure{Path: src, Error: "不能移动根目录"})
			continue
		}
		if isUnder(dest, sc) || sc == dest {
			failed = append(failed, Failure{Path: src, Error: "不能移动到自身或其子目录"})
			continue
		}
		srcAbs, err := s.Resolve(sc, s.follow)
		if err != nil {
			failed = append(failed, Failure{Path: src, Error: err.Error()})
			continue
		}
		name := filepath.Base(srcAbs)
		dstAbs := filepath.Join(destAbs, name)
		dstPath := path.Join(dest, name)

		if _, err := os.Lstat(dstAbs); err == nil {
			if !overwrite {
				failed = append(failed, Failure{Path: src, Error: "目标已存在: " + dstPath})
				continue
			}
			if err := os.RemoveAll(dstAbs); err != nil {
				failed = append(failed, Failure{Path: src, Error: err.Error()})
				continue
			}
		}
		if err := os.Rename(srcAbs, dstAbs); err != nil {
			failed = append(failed, Failure{Path: src, Error: err.Error()})
			continue
		}
		if onMoved != nil {
			onMoved(sc, dstPath)
		}
		done = append(done, dstPath)
	}
	return done, failed, nil
}

// CopyTo 复制多个源到目标目录（递归）。
func (s *Store) CopyTo(sources []string, destDir string, overwrite bool, onCopied func(src, dst string)) (done []string, failed []Failure, err error) {
	if s.readonly {
		return nil, nil, ErrReadOnly
	}
	dest, err := Clean(destDir)
	if err != nil {
		return nil, nil, err
	}
	destAbs, err := s.Resolve(dest, s.follow)
	if err != nil {
		return nil, nil, err
	}
	if fi, err := os.Stat(destAbs); err != nil || !fi.IsDir() {
		return nil, nil, os.ErrNotExist
	}
	for _, src := range sources {
		sc, err := Clean(src)
		if err != nil {
			failed = append(failed, Failure{Path: src, Error: err.Error()})
			continue
		}
		if sc == "/" {
			failed = append(failed, Failure{Path: src, Error: "不能复制根目录"})
			continue
		}
		srcAbs, err := s.Resolve(sc, s.follow)
		if err != nil {
			failed = append(failed, Failure{Path: src, Error: err.Error()})
			continue
		}
		name := filepath.Base(srcAbs)
		dstAbs := filepath.Join(destAbs, name)
		dstPath := path.Join(dest, name)

		if _, err := os.Lstat(dstAbs); err == nil {
			if !overwrite {
				failed = append(failed, Failure{Path: src, Error: "目标已存在: " + dstPath})
				continue
			}
			if err := os.RemoveAll(dstAbs); err != nil {
				failed = append(failed, Failure{Path: src, Error: err.Error()})
				continue
			}
		}
		if err := copyPath(srcAbs, dstAbs); err != nil {
			failed = append(failed, Failure{Path: src, Error: err.Error()})
			continue
		}
		if onCopied != nil {
			onCopied(sc, dstPath)
		}
		done = append(done, dstPath)
	}
	return done, failed, nil
}

// Failure 批量操作的单项失败。
type Failure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// Remove 永久删除（不进回收站）。
func (s *Store) Remove(logical string) error {
	if s.readonly {
		return ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return err
	}
	if clean == "/" {
		return ErrInvalidPath
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(abs); err != nil {
		return err
	}
	return os.RemoveAll(abs)
}

// OpenRead 打开只读句柄（下载/预览/文本读取）。
func (s *Store) OpenRead(logical string) (*os.File, os.FileInfo, error) {
	clean, err := Clean(logical)
	if err != nil {
		return nil, nil, err
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if fi.IsDir() {
		f.Close()
		return nil, nil, os.ErrInvalid
	}
	return f, fi, nil
}

// WriteAtomic 写入临时文件后原子替换（文本编辑保存用），保留原 mtime 可选。
func (s *Store) WriteAtomic(logical string, r io.Reader, perm os.FileMode) (int64, error) {
	if s.readonly {
		return 0, ErrReadOnly
	}
	clean, err := Clean(logical)
	if err != nil {
		return 0, err
	}
	abs, err := s.Resolve(clean, s.follow)
	if err != nil {
		return 0, err
	}
	// 继承原权限
	if fi, err := os.Lstat(abs); err == nil && !fi.IsDir() {
		perm = fi.Mode().Perm()
	}
	tmp := abs + ".gwdtmp~"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return 0, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return 0, err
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

// copyPath 递归复制文件或目录，保留权限与修改时间。
func copyPath(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		// 符号链接：复制目标内容（跟随时才允许到这里）
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if fi.IsDir() {
		if err := os.MkdirAll(dst, fi.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyPath(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return os.Chtimes(dst, time.Now(), fi.ModTime())
	}
	if !fi.Mode().IsRegular() {
		// 设备/FIFO 等特殊文件跳过
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, time.Now(), fi.ModTime())
}

// isUnder 报告 child 是否等于 parent 或位于其下。
func isUnder(child, parent string) bool {
	if child == parent {
		return true
	}
	if parent == "/" {
		return false // 根目录不是任何路径的「子目录」，移动到根目录应始终允许
	}
	return strings.HasPrefix(child, parent+"/")
}

// DirSizeSum 递归求和目录占用（用于统计与回收站），最多 walk 个条目；
// truncated 为 true 表示因上限截断（返回值为已累加部分）。
func DirSizeSum(abs string, limit int64) (size int64, count int64, truncated bool) {
	if limit <= 0 {
		limit = 1 << 62
	}
	err := filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 跳过不可读
		}
		if count >= limit {
			truncated = true
			return fs.SkipAll
		}
		count++
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	if err != nil {
		return size, count, true
	}
	return size, count, truncated
}
