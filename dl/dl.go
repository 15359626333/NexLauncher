// Package dl 实现并发、可断点续传、带校验与多源回退的下载器。
package dl

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nexlauncher/task"
)

// Item 描述一个下载目标。URLs 为额外候选地址（如镜像）。
type Item struct {
	URL    string
	URLs   []string
	SHA1   string
	SHA256 string
	Size   int64
	Path   string
}

// Client 是带连接池复用的下载客户端。
type Client struct {
	hc       *http.Client
	workers  int
	source   string
	mu       sync.Mutex
	mirrorOK *bool
}

// New 创建下载客户端。source 取 official 或 bmclapi。
func New(workers int, source string) *Client {
	if workers <= 0 {
		workers = 8
	}
	if source == "" {
		source = "official"
	}
	tr := &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	}
	return &Client{hc: &http.Client{Transport: tr, Timeout: 300 * time.Second}, workers: workers, source: source}
}

// HTTP 暴露内部 client，供其他模块复用连接池。
func (c *Client) HTTP() *http.Client { return c.hc }

// mirrorBase 是 BMCLAPI 站点根。
const mirrorBase = "https://bmclapi2.bangbang93.com/"

// Mirror 按下载源改写 Mojang 官方地址。镜像不可用时原样返回。
func (c *Client) Mirror(u string) string {
	if c.source != "bmclapi" || !c.mirrorAlive() {
		return u
	}
	switch {
	case strings.HasPrefix(u, "https://resources.download.minecraft.net/"):
		return mirrorBase + "minecraft/assets/" + strings.TrimPrefix(u, "https://resources.download.minecraft.net/")
	case strings.HasPrefix(u, "https://libraries.minecraft.net/"):
		return mirrorBase + "libraries/" + strings.TrimPrefix(u, "https://libraries.minecraft.net/")
	case strings.HasPrefix(u, "https://piston-meta.mojang.com/"):
		return mirrorBase + "meta/" + strings.TrimPrefix(u, "https://piston-meta.mojang.com/")
	case strings.HasPrefix(u, "https://piston-data.mojang.com/"):
		return mirrorBase + "data/" + strings.TrimPrefix(u, "https://piston-data.mojang.com/")
	}
	return u
}

// mirrorAlive 探测一次镜像可用性并记忆结论，避免反复撞墙。
func (c *Client) mirrorAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mirrorOK != nil {
		return *c.mirrorOK
	}
	ok := false
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirrorBase, nil)
	if err == nil {
		if resp, err := c.hc.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			ok = resp.StatusCode < 400
		}
	}
	c.mirrorOK = &ok
	return ok
}

// Candidates 返回按优先级排列的候选地址：镜像在前，官方兜底。
func (c *Client) Candidates(it Item) []string {
	var list []string
	if it.URL != "" {
		list = append(list, it.URL)
	}
	list = append(list, it.URLs...)
	out := make([]string, 0, len(list)*2)
	seen := map[string]bool{}
	push := func(u string) {
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, u := range list {
		if m := c.Mirror(u); m != u {
			push(m)
		}
		push(u)
	}
	return out
}

// GetBytes 按顺序尝试多个地址，返回首个成功的响应体。
func (c *Client) GetBytes(ctx context.Context, urls ...string) ([]byte, error) {
	var lastErr error
	for _, u := range urls {
		if u == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "NexLauncher/1.0")
		resp, err := c.hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d %s", resp.StatusCode, u)
			continue
		}
		if rerr != nil {
			lastErr = rerr
			continue
		}
		return b, nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的下载地址")
	}
	return nil, lastErr
}

// GetJSON 拉取 JSON 并解码到 out；启用镜像时先试镜像、失败回落官方。
func (c *Client) GetJSON(ctx context.Context, url string, out any) error {
	b, err := c.GetBytes(ctx, c.Mirror(url), url)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// GetJSONMulti 依次尝试多个地址（不做镜像改写），解码到 out。
func (c *Client) GetJSONMulti(ctx context.Context, out any, urls ...string) error {
	b, err := c.GetBytes(ctx, dedupStr(urls)...)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// GetText 依次尝试多个地址，返回纯文本。
func (c *Client) GetText(ctx context.Context, urls ...string) (string, error) {
	b, err := c.GetBytes(ctx, dedupStr(urls)...)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// File 下载单个文件到 dest：Range 续传 + 多源回退 + sha1/sha256 校验。
func (c *Client) File(ctx context.Context, it Item, dest string) error {
	if it.SHA1 != "" && Verify(dest, it.SHA1) {
		return nil
	}
	if it.SHA256 != "" && VerifySHA256(dest, it.SHA256) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	var lastErr error
	for _, url := range c.Candidates(it) {
		if err := c.fetchOne(ctx, it, url, dest); err != nil {
			lastErr = err
			// 镜像 404：记忆结论，后续不再浪费时间
			if strings.Contains(err.Error(), "HTTP 404") && url != it.URL {
				c.markMirrorDead(url)
			}
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的下载地址")
	}
	return lastErr
}

func (c *Client) fetchOne(ctx context.Context, it Item, url, dest string) error {
	var have int64
	if st, err := os.Stat(dest); err == nil {
		have = st.Size()
		if it.Size > 0 && have > it.Size {
			_ = os.Remove(dest)
			have = 0
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "NexLauncher/1.0")
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		have = 0 // 不支持 Range，整体重下
	case http.StatusPartialContent:
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(dest)
		return fmt.Errorf("续传偏移无效，已清空重下 %s", filepath.Base(dest))
	default:
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, url)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Seek(have, io.SeekStart); err != nil {
		f.Close()
		return err
	}
	n, err := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n == 0 && have == 0 {
		return fmt.Errorf("未下载到数据：%s", filepath.Base(dest))
	}
	if it.Size > 0 {
		st, serr := os.Stat(dest)
		if serr != nil {
			return serr
		}
		if st.Size() != it.Size {
			return fmt.Errorf("大小不符：期望 %d 实际 %d", it.Size, st.Size())
		}
	}
	if it.SHA1 != "" {
		got, verr := sha1File(dest)
		if verr != nil {
			return verr
		}
		if !strings.EqualFold(got, it.SHA1) {
			_ = os.Remove(dest)
			return fmt.Errorf("sha1 校验失败 %s", filepath.Base(dest))
		}
	}
	if it.SHA256 != "" {
		got, verr := sha256File(dest)
		if verr != nil {
			return verr
		}
		if !strings.EqualFold(got, it.SHA256) {
			_ = os.Remove(dest)
			return fmt.Errorf("sha256 校验失败 %s", filepath.Base(dest))
		}
	}
	return nil
}

// Run 并发下载一批文件，base 为相对路径根目录，进度写入 t。
func (c *Client) Run(ctx context.Context, t *task.Task, base string, items []Item) error {
	if len(items) == 0 {
		return nil
	}
	var total int64
	skipped := 0
	for _, it := range items {
		if complete(filepath.Join(base, filepath.FromSlash(it.Path)), it) {
			skipped++
			continue
		}
		if it.Size > 0 {
			total += it.Size
		}
	}
	t.AddTotal(total)
	t.Files = len(items)
	for i := 0; i < skipped; i++ {
		t.AddFile()
	}
	if skipped == len(items) {
		t.Logf("全部文件已就绪（跳过 %d 项）", skipped)
		return nil
	}
	t.Logf("待下载 %d 个文件，共 %.1f MB（已就绪 %d 项）", len(items)-skipped, float64(total)/1048576, skipped)
	ch := make(chan Item, len(items))
	for _, it := range items {
		ch <- it
	}
	close(ch)
	var wg sync.WaitGroup
	for w := 0; w < c.workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range ch {
				if ctx.Err() != nil {
					return
				}
				dest := filepath.Join(base, filepath.FromSlash(it.Path))
				if complete(dest, it) {
					continue
				}
				if err := c.File(ctx, it, dest); err != nil {
					t.Fail()
					t.Logf("失败：%s（%v）", filepath.Base(dest), err)
					continue
				}
				if it.Size > 0 {
					t.AddDone(it.Size)
				}
				t.AddFile()
			}
		}()
	}
	wg.Wait()
	if n := t.FailedCount(); n > 0 {
		return fmt.Errorf("%d 个文件下载失败", n)
	}
	return nil
}

func complete(p string, it Item) bool {
	if it.SHA1 != "" {
		return Verify(p, it.SHA1)
	}
	if it.SHA256 != "" {
		return VerifySHA256(p, it.SHA256)
	}
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0 && (it.Size <= 0 || st.Size() == it.Size)
}

// Verify 检查文件 sha1 是否匹配。
func Verify(path, want string) bool {
	if want == "" {
		st, err := os.Stat(path)
		return err == nil && st.Size() > 0
	}
	got, err := sha1File(path)
	return err == nil && strings.EqualFold(got, want)
}

// VerifySHA256 检查文件 sha256 是否匹配。
func VerifySHA256(path, want string) bool {
	if want == "" {
		st, err := os.Stat(path)
		return err == nil && st.Size() > 0
	}
	got, err := sha256File(path)
	return err == nil && strings.EqualFold(got, want)
}

func sha1File(path string) (string, error) {
	h := sha1.New()
	if err := hashFile(path, h); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha256File(path string) (string, error) {
	h := sha256.New()
	if err := hashFile(path, h); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFile(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func dedupStr(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
