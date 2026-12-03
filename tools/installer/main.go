// Command installer 是 NexLauncher 的安装向导（install 版）。
// 不依赖任何外部打包工具：内嵌主程序与文档，负责释放文件、
// 创建快捷方式、写入控制面板卸载项，并自带同名卸载器。
//
// 构建方式：scripts/build.sh 会先把真实 nexlauncher.exe 等文件写入
// tools/installer/payload/，编译完成后再清理，仓库内只保留占位说明。
package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed all:payload
var payloadFS embed.FS

const app = "NexLauncher"

func main() {
	args := os.Args[1:]
	mode := "install"
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "/uninstall", "--uninstall", "uninstall":
			mode = "uninstall"
		case "/silent", "--silent", "/s":
			mode = "install"
		case "/help", "--help", "-h":
			fmt.Print(`NexLauncher 安装程序

用法:
  NexLauncher-Setup.exe [安装目录]     交互式安装（默认 %APPDATA%\Programs\NexLauncher）
  NexLauncher-Setup.exe /silent [目录]  静默安装
  NexLauncher-Setup.exe /uninstall     卸载

安装内容:
  nexlauncher.exe        主程序（双击打开界面，或命令行使用）
  README.md / LICENSE    文档
  卸载器 uninstall.exe   可在控制面板卸载
`)
			return
		}
	}
	if mode == "uninstall" {
		uninstall()
		return
	}
	install(args)
}

func target(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "/") && !strings.HasPrefix(a, "-") {
			return filepath.Clean(a)
		}
	}
	base, err := os.UserHomeDir()
	if err != nil {
		base = os.Getenv("SystemDrive") + "\\"
	}
	return filepath.Join(base, "AppData", "Roaming", "Programs", app)
}

func install(args []string) {
	dir := target(args)
	fmt.Printf("安装到：%s\n", dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fatal("创建目录失败", err)
	}
	exe, err := payloadFile("nexlauncher.exe")
	if err != nil {
		fatal("内嵌主程序缺失", err)
	}
	if err := write(filepath.Join(dir, "nexlauncher.exe"), exe, 0o755); err != nil {
		fatal("释放主程序失败", err)
	}
	for _, n := range []string{"README.md", "LICENSE"} {
		b, err := payloadFile(n)
		if err != nil {
			continue
		}
		if err := write(filepath.Join(dir, n), b, 0o644); err != nil {
			fatal("释放文档失败", err)
		}
	}
	// 卸载器 = 自己（复制到目标目录，带 /uninstall 参数行为）
	self, err := os.Executable()
	if err == nil {
		b, e := os.ReadFile(self)
		if e == nil {
			_ = write(filepath.Join(dir, "uninstall.exe"), b, 0o755)
		}
	}
	exePath := filepath.Join(dir, "nexlauncher.exe")
	if err := registryInstall(dir, exePath); err != nil {
		fmt.Println("提示：", err)
	}
	if err := shortcuts(dir, exePath); err != nil {
		fmt.Println("提示：快捷方式创建未完成 —", err)
	}
	fmt.Println("\n安装完成。")
	fmt.Println("  图形界面：双击 nexlauncher.exe")
	fmt.Println("  命令行：  nexlauncher.exe help")
	fmt.Println("  数据目录：%APPDATA%\\NexLauncher")
}

func payloadFile(name string) ([]byte, error) {
	b, err := payloadFS.ReadFile("payload/" + name)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("payload/%s 为空", name)
	}
	if name == "nexlauncher.exe" && !isPE(b) {
		return nil, fmt.Errorf("内嵌主程序不是有效的 Windows 可执行文件（请先运行 scripts/build.sh 生成载荷）")
	}
	return b, nil
}

// isPE 检查 PE/MZ 头。
func isPE(b []byte) bool { return len(b) > 64 && b[0] == 'M' && b[1] == 'Z' }

func write(p string, b []byte, mode os.FileMode) error {
	if len(b) == 0 {
		return fmt.Errorf("内容为空：%s", filepath.Base(p))
	}
	return os.WriteFile(p, b, mode)
}

func fatal(step string, err error) {
	fmt.Fprintf(os.Stderr, "%s：%v\n", step, err)
	os.Exit(1)
}
