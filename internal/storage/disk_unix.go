//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris

package storage

import "syscall"

// DiskUsage 通过 statfs 返回 path 所在文件系统的容量与可用空间。
func DiskUsage(path string) (DiskInfo, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskInfo{}, err
	}
	bs := int64(st.Bsize)
	total := int64(st.Blocks) * bs
	free := int64(st.Bavail) * bs
	used := total - int64(st.Bfree)*bs
	if free < 0 {
		free = 0
	}
	if used < 0 {
		used = 0
	}
	return DiskInfo{Total: total, Free: free, Used: used}, nil
}
