// Command mkzip 把目录打包为 zip（本机无 zip 命令，用 Go 标准库实现）。
package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "用法: mkzip <输出.zip> <输入目录> [附加文件...]")
		os.Exit(2)
	}
	out, src := os.Args[1], os.Args[2]
	extra := os.Args[3:]
	f, err := os.Create(out)
	if err != nil {
		fail(err)
	}
	zw := zip.NewWriter(f)
	n := 0
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, e := filepath.Rel(src, p)
		if e != nil {
			return e
		}
		if strings.Contains(filepath.ToSlash(rel), "/.nexlauncher/") ||
			strings.HasPrefix(rel, ".nexlauncher/") {
			return nil // 跳过运行期数据，只打包程序与文档
		}
		if e := add(zw, p, filepath.ToSlash(rel)); e != nil {
			return e
		}
		n++
		return nil
	})
	if err != nil {
		fail(err)
	}
	for _, p := range extra {
		if e := add(zw, p, filepath.Base(p)); e != nil {
			fail(e)
		}
		n++
	}
	if err := zw.Close(); err != nil {
		fail(err)
	}
	if err := f.Close(); err != nil {
		fail(err)
	}
	fmt.Printf("已打包 %d 个文件 -> %s\n", n, filepath.Base(out))
}

func add(zw *zip.Writer, path, name string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(st)
	if err != nil {
		return err
	}
	h.Name = name
	h.Method = zip.Deflate
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = io.Copy(w, src)
	return err
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}
