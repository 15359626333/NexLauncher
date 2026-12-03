//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// registryInstall 写入控制面板卸载项（HKCU，无需管理员权限）。
func registryInstall(dir, exe string) error {
	key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\` + app
	run := func(arg ...string) error {
		c := exec.Command("reg.exe", arg...)
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w：%s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	vals := map[string]string{
		"DisplayName":    app,
		"DisplayIcon":    exe,
		"DisplayVersion": "1.0.0",
		"Publisher":      "NexLauncher (open source)",
		"InstallLocation": dir,
		"UninstallString":  fmt.Sprintf(`"%s" /uninstall`, filepath.Join(dir, "uninstall.exe")),
		"QuietUninstallString": fmt.Sprintf(`"%s" /uninstall`, filepath.Join(dir, "uninstall.exe")),
		"NoRepair": "1",
	}
	for k, v := range vals {
		if err := run("add", key, "/f", "/v", k, "/t", "REG_SZ", "/d", v); err != nil {
			return fmt.Errorf("写入注册表 %s 失败：%w", k, err)
		}
	}
	if err := run("add", key, "/f", "/v", "EstimatedSize", "/t", "REG_DWORD", "/d", fmt.Sprint(dirKB(dir))); err != nil {
		return fmt.Errorf("写入注册表 EstimatedSize 失败：%w", err)
	}
	return nil
}

func dirKB(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if st, e := d.Info(); e == nil {
			total += st.Size()
		}
		return nil
	})
	return total / 1024
}

// shortcuts 创建开始菜单与桌面快捷方式（用 PowerShell 的 WScript.Shell）。
func shortcuts(dir, exe string) error {
	desktop := filepath.Join(os.Getenv("USERPROFILE"), "Desktop")
	startMenu := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs")
	targets := []string{filepath.Join(startMenu, app+".lnk")}
	if st, err := os.Stat(desktop); err == nil && st.IsDir() {
		targets = append(targets, filepath.Join(desktop, app+".lnk"))
	}
	for _, lnk := range targets {
		if err := makeLnk(lnk, exe, dir); err != nil {
			return err
		}
	}
	return nil
}

func makeLnk(lnk, exe, workDir string) error {
	ps := fmt.Sprintf(`$s=(New-Object -ComObject WScript.Shell).CreateShortcut('%s');$s.TargetPath='%s';$s.WorkingDirectory='%s';$s.IconLocation='%s,0';$s.Description='%s';$s.Save()`,
		escape(lnk), escape(exe), escape(workDir), escape(exe), app)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w：%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func escape(s string) string { return strings.ReplaceAll(s, "'", "''") }

// registryUninstall 清理注册表项。
func registryUninstall() {
	key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\` + app
	_ = exec.Command("reg.exe", "delete", key, "/f").Run()
}
