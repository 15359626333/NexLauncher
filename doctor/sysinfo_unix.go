//go:build !windows

package doctor

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// windowsMem 在非 Windows 平台不被调用，这里提供占位以保持可编译。
func windowsMem() (totalMB, availMB uint64) { return 0, 0 }

// windowsFreeMB 在非 Windows 平台不被调用。
func windowsFreeMB(dir string) uint64 { return 0 }

// unixFreeMB 用 statfs 读取剩余空间（MB）。
func unixFreeMB(dir string) uint64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0
	}
	free := st.Bavail * uint64(st.Bsize)
	return free / (1 << 20)
}

// diskFreeMB 返回目录所在盘的剩余 MB（类 Unix 实现）。
func diskFreeMB(dir string) uint64 {
	if _, err := os.Stat(dir); err != nil {
		return 0
	}
	return unixFreeMB(dir)
}

var (
	_ = strconv.Itoa
	_ = strings.TrimSpace
)
