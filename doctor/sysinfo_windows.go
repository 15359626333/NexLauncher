//go:build windows

package doctor

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMem    = kernel32.NewProc("GlobalMemoryStatusEx")
	procDiskFreeEx   = kernel32.NewProc("GetDiskFreeSpaceExW")
)

// windowsMem 读取物理内存（MB）。
func windowsMem() (totalMB, availMB uint64) {
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	ret, _, _ := procGlobalMem.Call(uintptr(unsafe.Pointer(&m)))
	if ret == 0 {
		return 0, 0
	}
	return m.TotalPhys / (1 << 20), m.AvailPhys / (1 << 20)
}

// windowsFreeMB 读取盘符剩余空间（MB）。
func windowsFreeMB(dir string) uint64 {
	root := filepath.VolumeName(dir) + `\`
	if root == `\` {
		root = `C:\`
	}
	p, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return 0
	}
	var freeBytesAvail, totalBytes, totalFree uint64
	ret, _, _ := procDiskFreeEx.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeBytesAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ret == 0 {
		return 0
	}
	return freeBytesAvail / (1 << 20)
}

// diskFreeMB 返回目录所在盘的剩余 MB（Windows 实现）。
func diskFreeMB(dir string) uint64 {
	if _, err := os.Stat(dir); err != nil {
		return 0
	}
	return windowsFreeMB(dir)
}
