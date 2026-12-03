package dl

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nexlauncher/task"
)

// ExtractZip 把 dest 指向的 zip 解包到 base，可按前缀排除；进度计入 t。
func ExtractZip(t *task.Task, base, dest string, exclude []string) error {
	zr, err := zip.OpenReader(dest)
	if err != nil {
		return fmt.Errorf("打开压缩包失败：%w", err)
	}
	defer zr.Close()
	skipped := 0
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		if skip(name, exclude) {
			skipped++
			continue
		}
		out := filepath.Join(base, filepath.FromSlash(name))
		if !inside(base, out) {
			return fmt.Errorf("压缩包含非法路径：%s", name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(out, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := extractOne(f, out); err != nil {
			return err
		}
	}
	if t != nil {
		t.Logf("解包完成：%s（跳过 %d 项）", filepath.Base(dest), skipped)
	}
	return nil
}

func skip(name string, exclude []string) bool {
	for _, e := range exclude {
		e = strings.TrimSuffix(filepath.ToSlash(e), "/")
		if e == "" {
			continue
		}
		if name == e || strings.HasPrefix(name, e+"/") {
			return true
		}
	}
	return false
}

// inside 防 zip slip。
func inside(base, target string) bool {
	b, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	tg, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	prefix := b + string(os.PathSeparator)
	return tg == b || strings.HasPrefix(tg, prefix)
}

func extractOne(f *zip.File, out string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	mode := f.Mode()
	if mode&0o111 != 0 {
		mode = 0o755
	} else {
		mode = 0o644
	}
	w, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, rc); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

var _ = context.Background
