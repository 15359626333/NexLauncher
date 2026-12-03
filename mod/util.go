package mod

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"nexlauncher/dl"
	"nexlauncher/task"
)

// getText 抓取纯文本/XML。
func getText(ctx context.Context, c *dl.Client, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Mirror(url), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "NexLauncher/1.0")
	resp, err := c.HTTP().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d %s", resp.StatusCode, url)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return string(b), err
}

// zipFind 在 zip 内按后缀/精确名查找成员。
func zipFind(zr *zip.Reader, want string) *zip.File {
	want = filepath.ToSlash(want)
	for _, f := range zr.File {
		n := filepath.ToSlash(f.Name)
		if n == want || strings.HasSuffix(n, "/"+want) {
			return f
		}
	}
	return nil
}

// readZipJSON 读取 zip 内的 JSON 文本。
func readZipJSON(path, name string) ([]byte, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	f := zipFind(&zr.Reader, name)
	if f == nil {
		return nil, fmt.Errorf("压缩包内找不到 %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 16<<20))
}

// extractZipEntry 释放 zip 内单个成员到目标路径。
func extractZipEntry(t *task.Task, path, name, dest string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer zr.Close()
	f := zipFind(&zr.Reader, name)
	if f == nil {
		return fmt.Errorf("找不到 %s", name)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	w, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer w.Close()
	_, err = io.Copy(w, rc)
	if err == nil && t != nil {
		t.Logf("释放 %s", filepath.Base(dest))
	}
	return err
}
