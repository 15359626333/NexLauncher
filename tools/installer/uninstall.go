package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// uninstall 删除安装目录内由安装器释放的文件，并清理注册表与快捷方式。
// 用户数据目录（%APPDATA%\NexLauncher）默认保留，除非指定 --purge。
func uninstall() {
	purge := false
	dir := ""
	for _, a := range os.Args[1:] {
		switch strings.ToLower(a) {
		case "--purge", "/purge":
			purge = true
		default:
			if !strings.HasPrefix(a, "/") && !strings.HasPrefix(a, "-") && filepath.IsAbs(a) {
				dir = filepath.Clean(a)
			}
		}
	}
	if dir == "" {
		if self, err := os.Executable(); err == nil {
			dir = filepath.Dir(self)
		}
	}
	if dir == "" || filepath.Base(dir) != app {
		fmt.Fprintf(os.Stderr, "无法确定安装目录（当前：%q）。请以 uninstall.exe 直接运行，或传入安装目录。\n", dir)
		os.Exit(1)
	}
	fmt.Printf("准备卸载：%s\n", dir)
	if purge {
		fmt.Printf("同时删除数据目录：%s\n", dataDir())
	}
	if !isTTY() {
		fmt.Println("非交互环境，需要显式追加 --yes 确认。")
		for _, a := range os.Args[1:] {
			if strings.EqualFold(a, "--yes") {
				doUninstall(dir, purge)
				return
			}
		}
		os.Exit(1)
	}
	fmt.Print("确认卸载？输入 yes 继续：")
	r := bufio.NewReader(os.Stdin)
	line, _ := r.ReadString('\n')
	if strings.TrimSpace(strings.ToLower(line)) != "yes" {
		fmt.Println("已取消。")
		return
	}
	doUninstall(dir, purge)
}

func doUninstall(dir string, purge bool) {
	registryUninstall()
	for _, n := range []string{"nexlauncher.exe", "README.md", "LICENSE"} {
		_ = os.Remove(filepath.Join(dir, n))
	}
	removeLnk(filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", app+".lnk"))
	removeLnk(filepath.Join(os.Getenv("USERPROFILE"), "Desktop", app+".lnk"))
	// 目录内已无我们的文件时才删除目录，避免误删用户放置的内容
	if empty(dir) {
		_ = os.Remove(dir)
	}
	if purge {
		d := dataDir()
		if strings.HasSuffix(d, `\`+app) && emptyAny(d) {
			_ = os.RemoveAll(d)
			fmt.Println("已删除数据目录", d)
		}
	}
	// 最后删除自身
	self, err := os.Executable()
	if err == nil && strings.EqualFold(filepath.Base(self), "uninstall.exe") {
		_ = os.Remove(self)
	}
	fmt.Println("卸载完成。")
}

func dataDir() string {
	if b, err := os.UserConfigDir(); err == nil {
		return filepath.Join(b, app)
	}
	return filepath.Join(os.Getenv("APPDATA"), app)
}

func removeLnk(p string) {
	if p == "" || !strings.HasSuffix(strings.ToLower(p), ".lnk") {
		return
	}
	_ = os.Remove(p)
}

func empty(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.Name() != "uninstall.exe" {
			return false
		}
	}
	return true
}

func emptyAny(dir string) bool {
	if dir == "" {
		return false
	}
	// 必须存在本程序特征文件，才认定是启动器数据目录
	for _, probe := range []string{"settings.json", "versions", "runtime", "logs"} {
		if _, err := os.Stat(filepath.Join(dir, probe)); err == nil {
			return true
		}
	}
	return false
}

func isTTY() bool {
	st, err := os.Stdin.Stat()
	return err == nil && (st.Mode()&os.ModeCharDevice) != 0
}
