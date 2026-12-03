//go:build !full

package ui

import "fmt"

// errUnavailable 说明 net 版不含内置界面。
func errUnavailable(mode, ver string) error {
	return fmt.Errorf("当前是 %s 版（v%s），不含内置图形界面以压缩体积。请改用命令行：nexlauncher help；或下载 full 版获得图形界面", mode, ver)
}
