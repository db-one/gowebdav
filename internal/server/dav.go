package server

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/net/webdav"

	"github.com/hetykai/gowebdav/internal/config"
	"github.com/hetykai/gowebdav/internal/storage"
)

// davFS 把 storage.Store 接入 golang.org/x/net/webdav.FileSystem。
// 职责：
//   - 路径安全（越界与符号链接策略）
//   - 只读模式拦截写操作
//   - DELETE → 移入回收站（启用时）
//   - 对 WebDAV 客户端隐藏回收站目录
//   - 死属性（PROPPATCH 自定义属性）存取
type davFS struct {
	store *storage.Store
	trash *storage.Trash
	cfg   *config.Config
	props *propStore
}

var _ webdav.FileSystem = (*davFS)(nil)

func (fsys *davFS) visibleSkip(name string) string {
	// 仅在列举根目录时隐藏回收站
	if fsys.trash == nil {
		return ""
	}
	clean, err := storage.Clean(name)
	if err != nil {
		return ""
	}
	if clean == "/" {
		return filepath.Base(fsys.trash.Rel())
	}
	return ""
}

// isHiddenPath 报告逻辑路径是否位于回收站（对 DAV 表现为不存在）。
func (fsys *davFS) isHiddenPath(name string) bool {
	return fsys.trash != nil && fsys.trash.IsPath(name)
}

func (fsys *davFS) notExist() error { return os.ErrNotExist }

// Mkdir 创建目录（MKCOL）。
func (fsys *davFS) Mkdir(_ context.Context, name string, _ os.FileMode) error {
	if fsys.cfg.ReadOnly {
		return storage.ErrReadOnly
	}
	if fsys.isHiddenPath(name) {
		return fsys.notExist()
	}
	_, err := fsys.store.Mkdir(name)
	return err
}

// OpenFile 打开文件。写入类 flag 受只读模式与回收站保护约束。
func (fsys *davFS) OpenFile(_ context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if fsys.isHiddenPath(name) {
		return nil, fsys.notExist()
	}
	writing := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
	if writing && fsys.cfg.ReadOnly {
		return nil, storage.ErrReadOnly
	}
	clean, err := storage.Clean(name)
	if err != nil {
		return nil, err
	}
	abs, err := fsys.store.Resolve(clean, fsys.cfg.FollowSymlinks)
	if err != nil {
		return nil, err
	}
	// PROPPATCH 会以 O_RDWR 打开目标（含目录），但并不真正写文件内容。
	// 目录无法以 O_RDWR 打开，这里降级为只读句柄，属性改动走 propStore。
	if fi, lerr := os.Lstat(abs); lerr == nil && fi.IsDir() &&
		flag&(os.O_CREATE|os.O_TRUNC|os.O_APPEND) == 0 {
		if f, oerr := os.Open(abs); oerr == nil {
			return &davFile{File: f, skip: fsys.visibleSkip(clean), path: clean, ps: fsys.props}, nil
		}
	}
	f, err := os.OpenFile(abs, flag, perm)
	if err != nil {
		return nil, err
	}
	skip := ""
	if !writing {
		skip = fsys.visibleSkip(clean)
	}
	return &davFile{File: f, skip: skip, path: clean, ps: fsys.props}, nil
}

// RemoveAll 删除（DELETE）。启用回收站时改为移入回收站。
func (fsys *davFS) RemoveAll(_ context.Context, name string) error {
	if fsys.cfg.ReadOnly {
		return storage.ErrReadOnly
	}
	if fsys.isHiddenPath(name) {
		return fsys.notExist()
	}
	clean, err := storage.Clean(name)
	if err != nil {
		return err
	}
	if clean == "/" {
		return os.ErrInvalid
	}
	if fsys.trash != nil {
		_, terr := fsys.trash.Move(clean)
		if terr == nil {
			fsys.props.deleteSubtree(clean)
			return nil
		}
		if errors.Is(terr, storage.ErrTrashDisabled{}) {
			// 回收站禁用：直接删除
			if err := fsys.store.Remove(clean); err != nil {
				return err
			}
			fsys.props.deleteSubtree(clean)
			return nil
		}
		if errors.Is(terr, os.ErrNotExist) {
			return os.ErrNotExist
		}
		// 其余错误（权限等）暴露给客户端
		return terr
	}
	if err := fsys.store.Remove(clean); err != nil {
		return err
	}
	fsys.props.deleteSubtree(clean)
	return nil
}

// Rename 重命名/目录内移动（MOVE）。
func (fsys *davFS) Rename(_ context.Context, oldName, newName string) error {
	if fsys.cfg.ReadOnly {
		return storage.ErrReadOnly
	}
	if fsys.isHiddenPath(oldName) || fsys.isHiddenPath(newName) {
		return fsys.notExist()
	}
	src, err := fsys.store.Resolve(oldName, fsys.cfg.FollowSymlinks)
	if err != nil {
		return err
	}
	dst, err := fsys.store.Resolve(newName, fsys.cfg.FollowSymlinks)
	if err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	fsys.props.move(oldName, newName)
	return nil
}

// Stat 元数据（PROPFIND/GET 前置）。回收站表现为不存在。
func (fsys *davFS) Stat(_ context.Context, name string) (os.FileInfo, error) {
	if fsys.isHiddenPath(name) {
		return nil, fsys.notExist()
	}
	return fsys.store.Stat(name)
}

// davFile 包装 *os.File：列举时过滤隐藏条目（仅根目录），并承载死属性。
type davFile struct {
	*os.File
	skip    string
	pending []os.FileInfo
	eof     bool
	path    string // 逻辑路径（死属性键）
	ps      *propStore
}

var _ webdav.File = (*davFile)(nil)
var _ webdav.DeadPropsHolder = (*davFile)(nil)

// DeadProps 返回该资源的死属性副本（PROPFIND 读取用）。
func (d *davFile) DeadProps() (map[xml.Name]webdav.Property, error) {
	return d.ps.get(d.path), nil
}

// Patch 应用 PROPPATCH 的 set/remove（语义对齐上游 memFSNode.Patch：
// 单个 200 propstat 覆盖全部被触及的属性名）。
func (d *davFile) Patch(patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	return d.ps.patch(d.path, patches), nil
}

func (d *davFile) filter(list []os.FileInfo) []os.FileInfo {
	if d.skip == "" {
		return list
	}
	out := make([]os.FileInfo, 0, len(list))
	for _, fi := range list {
		if fi.Name() == d.skip {
			continue
		}
		out = append(out, fi)
	}
	return out
}

// Readdir 兼容 os.File 的分页语义，同时过滤隐藏目录。
func (d *davFile) Readdir(count int) ([]os.FileInfo, error) {
	if count <= 0 {
		all, err := d.File.Readdir(-1)
		return d.filter(all), err
	}
	for len(d.pending) == 0 && !d.eof {
		batch, err := d.File.Readdir(count)
		if err != nil {
			if errors.Is(err, io.EOF) {
				d.eof = true
			} else {
				return nil, err
			}
		}
		d.pending = d.filter(batch)
		if len(batch) == 0 {
			break
		}
	}
	if len(d.pending) == 0 {
		return nil, io.EOF
	}
	if len(d.pending) > count {
		out := d.pending[:count]
		d.pending = d.pending[count:]
		return out, nil
	}
	out := d.pending
	d.pending = nil
	return out, nil
}

// ReadDir 兼容 fs.ReadDirFile（Go 1.16+）。
func (d *davFile) ReadDir(n int) ([]fs.DirEntry, error) {
	infos, err := d.Readdir(n)
	if err != nil && len(infos) == 0 {
		return nil, err
	}
	out := make([]fs.DirEntry, 0, len(infos))
	for _, fi := range infos {
		out = append(out, fs.FileInfoToDirEntry(fi))
	}
	return out, err
}

// ---------------------------------------------------------------- 死属性

// propStore 按逻辑路径保存 WebDAV 死属性（PROPPATCH 写入的自定义属性）。
//
// 存储于内存：随重命名/MOVE 跟随目标路径、随 DELETE/清空删除；
// 服务重启或条目被删除后不保留（原版与上游 x/net 原生文件系统干脆完全
// 不支持写入，本实现已覆盖 litmus 死属性用例；跨重启持久化见 README）。
type propStore struct {
	mu sync.RWMutex
	m  map[string]map[xml.Name]webdav.Property
}

// newPropStore 创建空存储。
func newPropStore() *propStore {
	return &propStore{m: make(map[string]map[xml.Name]webdav.Property)}
}

// get 返回属性副本（无属性返回 nil）。
func (ps *propStore) get(logical string) map[xml.Name]webdav.Property {
	if ps == nil {
		return nil
	}
	clean, err := storage.Clean(logical)
	if err != nil {
		return nil
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	src := ps.m[clean]
	if len(src) == 0 {
		return nil
	}
	out := make(map[xml.Name]webdav.Property, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// patch 应用 set/remove，返回一个覆盖全部触及属性的 200 propstat。
func (ps *propStore) patch(logical string, patches []webdav.Proppatch) []webdav.Propstat {
	pstat := webdav.Propstat{Status: http.StatusOK}
	if ps == nil {
		return []webdav.Propstat{pstat}
	}
	clean, err := storage.Clean(logical)
	if err != nil {
		return []webdav.Propstat{pstat}
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, patch := range patches {
		for _, p := range patch.Props {
			pstat.Props = append(pstat.Props, webdav.Property{XMLName: p.XMLName})
			if patch.Remove {
				delete(ps.m[clean], p.XMLName)
				continue
			}
			if ps.m[clean] == nil {
				ps.m[clean] = make(map[xml.Name]webdav.Property)
			}
			ps.m[clean][p.XMLName] = p
		}
	}
	if len(ps.m[clean]) == 0 {
		delete(ps.m, clean)
	}
	return []webdav.Propstat{pstat}
}

// move 在重命名/移动时迁移属性（目录移动级联子路径）。
func (ps *propStore) move(from, to string) {
	if ps == nil {
		return
	}
	src, err1 := storage.Clean(from)
	dst, err2 := storage.Clean(to)
	if err1 != nil || err2 != nil || src == dst {
		return
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if props, ok := ps.m[src]; ok {
		ps.m[dst] = props
		delete(ps.m, src)
	}
	// 目录整体移动：级联迁移子路径
	prefix := src + "/"
	for k, v := range ps.m {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			ps.m[dst+k[len(src):]] = v
			delete(ps.m, k)
		}
	}
}

// delete 删除单个路径的属性。
func (ps *propStore) delete(logical string) {
	if ps == nil {
		return
	}
	clean, err := storage.Clean(logical)
	if err != nil {
		return
	}
	ps.mu.Lock()
	delete(ps.m, clean)
	ps.mu.Unlock()
}

// deleteSubtree 删除路径及其所有子路径的属性（删除目录/回收站时用）。
func (ps *propStore) deleteSubtree(logical string) {
	if ps == nil {
		return
	}
	clean, err := storage.Clean(logical)
	if err != nil {
		return
	}
	prefix := clean + "/"
	ps.mu.Lock()
	for k := range ps.m {
		if k == clean || (len(k) > len(prefix) && k[:len(prefix)] == prefix) {
			delete(ps.m, k)
		}
	}
	ps.mu.Unlock()
}
