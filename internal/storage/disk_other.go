//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris)

package storage

// DiskUsage 在不支持 statfs 的平台返回零值（界面显示为不可用）。
func DiskUsage(path string) (DiskInfo, error) {
	return DiskInfo{}, nil
}
