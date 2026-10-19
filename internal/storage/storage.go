// Package storage 是文件系统核心层：路径安全、目录列举、增删改移、搜索、
// 回收站与缩略图。所有对外的「逻辑路径」都以 / 开头、相对 WebDAV 根目录。
package storage

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// 公共错误。
var (
	// ErrReadOnly 表示只读模式下拒绝写操作。
	ErrReadOnly = errors.New("只读模式已启用，无法写入")
	// ErrEscape 表示路径经符号链接逃出根目录。
	ErrEscape = errors.New("路径越界")
	// ErrNotFound 表示目标不存在（包装为 os.ErrNotExist 语义）。
	ErrNotFound = os.ErrNotExist
	// ErrInvalidPath 表示非法逻辑路径。
	ErrInvalidPath = errors.New("非法路径")
	// ErrConflict 表示目标已存在。
	ErrConflict = errors.New("目标已存在")
)

// Clean 将任意输入的逻辑路径归一化为 "/a/b" 形式；非法输入返回错误。
// 归一化会消除 "."/".."（path.Clean 保证结果仍在根下）。
func Clean(logical string) (string, error) {
	if strings.ContainsRune(logical, 0) {
		return "", ErrInvalidPath
	}
	// Windows 反斜杠统一按 / 处理（浏览器可能误传）
	logical = strings.ReplaceAll(logical, `\`, "/")
	p := path.Clean("/" + strings.TrimPrefix(logical, "/"))
	if p == "" {
		return "/", nil
	}
	// path.Clean 后不可能残留 ".."（以 / 开头的路径中 ".." 都被消掉），
	// 但再显式兜底一次，防未来改动。
	if strings.Contains(p, "..") {
		return "", ErrInvalidPath
	}
	return p, nil
}

// Store 封装根目录之上的文件操作。
type Store struct {
	root     string // 绝对路径根目录（清理过）
	realRoot string // EvalSymlinks 后的根目录，用于越界判定
	readonly bool   // 只读模式
	follow   bool   // 是否允许跟随符号链接
}

// NewStore 创建 Store。root 必须已存在且为目录。
func NewStore(root string, followSymlinks, readonly bool) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs = filepath.Clean(abs)
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("解析根目录失败: %w", err)
	}
	return &Store{
		root:     abs,
		realRoot: filepath.Clean(real),
		readonly: readonly,
		follow:   followSymlinks,
	}, nil
}

// Root 返回根目录绝对路径。
func (s *Store) Root() string { return s.root }

// RealRoot 返回符号链接解析后的根目录。
func (s *Store) RealRoot() string { return s.realRoot }

// Resolve 把逻辑路径映射为绝对物理路径，并保证结果不越出根目录。
// follow=false 时逐级校验符号链接；不存在的末端不报错（用于创建）。
func (s *Store) Resolve(logical string, followSymlinks bool) (string, error) {
	clean, err := Clean(logical)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(s.root, filepath.FromSlash(clean))
	if followSymlinks {
		return abs, nil
	}
	return s.verifyNoSymlinkEscape(clean, abs)
}

// verifyNoSymlinkEscape 在禁止跟随符号链接时，确保从根到目标的每一段
// 解析后仍位于 realRoot 内部。
func (s *Store) verifyNoSymlinkEscape(clean, abs string) (string, error) {
	// 1) 目标已存在：整体解析一次
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		if !within(s.realRoot, resolved) {
			return "", ErrEscape
		}
		return abs, nil
	} else if !os.IsNotExist(err) {
		// 权限等错误也直接暴露
		if resolved, e2 := evalBestEffort(abs); e2 == nil {
			if !within(s.realRoot, resolved) {
				return "", ErrEscape
			}
		}
		return abs, err
	}

	// 2) 目标不存在：校验最深的已存在祖先
	dir := filepath.Dir(abs)
	base := filepath.Base(abs)
	if dir == abs {
		// 到达根之上，异常
		return "", ErrEscape
	}
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			if !within(s.realRoot, resolved) {
				return "", ErrEscape
			}
			if dir == s.root {
				return filepath.Join(resolved, base), nil
			}
			return filepath.Join(resolved, base), nil
		}
		if !os.IsNotExist(err) {
			// 祖先存在但不可解析（权限）：退回按原样返回
			return abs, nil
		}
		if dir == s.root || dir == filepath.Dir(dir) {
			return "", os.ErrNotExist
		}
		parent := filepath.Dir(dir)
		base = filepath.Join(filepath.Base(dir), base)
		dir = parent
	}
}

func evalBestEffort(p string) (string, error) { return filepath.EvalSymlinks(p) }

// within 报告 p 是否位于 root 内（含 root 本身）。
func within(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(filepath.Separator))
}

// MustWriteWrite 在只读模式下返回 ErrReadOnly。
func mustWritable(readonly bool) error {
	if readonly {
		return ErrReadOnly
	}
	return nil
}
