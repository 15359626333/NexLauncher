//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// 非 Windows 平台下的占位实现：安装器只面向 Windows 发布，
// 这些函数保证代码可跨平台编译与静态检查。

func registryInstall(dir, exe string) error {
	fmt.Println("非 Windows 平台：跳过注册表写入")
	return nil
}

func shortcuts(dir, exe string) error {
	fmt.Println("非 Windows 平台：跳过快捷方式创建")
	return nil
}

func registryUninstall() {}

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
