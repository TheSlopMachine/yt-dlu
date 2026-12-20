//go:build !windows

package cli

import "syscall"

func freeDiskBytes(path string) (uint64, error) {
	var stats syscall.Statfs_t
	if err := syscall.Statfs(path, &stats); err != nil {
		return 0, err
	}
	if stats.Bavail <= 0 || stats.Bsize <= 0 {
		return 0, nil
	}
	return uint64(stats.Bavail) * uint64(stats.Bsize), nil
}
