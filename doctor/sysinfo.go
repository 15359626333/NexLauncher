package doctor

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// memInfo 返回总/可用内存 MB。跨平台尽力获取，失败返回 0。
func memInfo() (totalMB, availMB uint64) {
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, 0
		}
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			v, _ := strconv.ParseUint(f[1], 10, 64)
			switch f[0] {
			case "MemTotal:":
				totalMB = v / 1024
			case "MemAvailable:":
				availMB = v / 1024
			}
		}
	case "darwin":
		if b, err := os.ReadFile("/proc/meminfo"); err == nil {
			_ = b
		}
		// 简化：mac 上返回 0，界面/CLI 不依赖此值
	default:
		// Windows：用 GlobalMemoryStatusEx 需 syscall，这里用轻量兜底
		totalMB, availMB = windowsMem()
	}
	return totalMB, availMB
}

// diskFreeMB 由具体平台文件提供实现。

