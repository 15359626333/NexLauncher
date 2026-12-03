// Package modrinth 对接 Modrinth 开放接口，支持模组/整合包检索与下载。
package mod

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
)

// 官方接口地址（无需鉴权、支持匿名调用）。
const (
	ModrinthSearch = "https://api.modrinth.com/v2/search"
	ModrinthMod    = "https://api.modrinth.com/v2/project"
	ModrinthCDN    = "https://cdn.modrinth.com/data"
)

// 支持的模组分类。
var Categories = []string{"fabric", "forge", "neoforge", "quilt", "optifine", "adventure", "decor", "technology", "utility", "decoration", "modloader", "food", "game-mechanics", "library", "management", "mini-game", "misc", "worldgen", "social", "transportation", "building", "published", "curseforge", "decosheets"}

// Hit 是一条搜索结果。
type Hit struct {
	ProjectID   string   `json:"project_id"`
	Slug        string   `json:"slug"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Author      string   `json:"author"`
	Downloads   int64    `json:"downloads"`
	Categories  []string `json:"categories"`
	ProjectType string   `json:"project_type"`
	IconURL     string   `json:"icon_url"`
}

// searchResp 是搜索响应。
type searchResp struct {
	Hits   []Hit `json:"hits"`
	Total  int   `json:"total"`
	Offset int   `json:"offset"`
	Limit  int   `json:"limit"`
}

// VersionFile 是某个版本的可下载文件。
type VersionFile struct {
	ProjectID string            `json:"project_id"`
	VersionID string            `json:"id"`
	Name      string            `json:"name"`
	Downloads int64             `json:"downloads"`
	Filename  string            `json:"filename"`
	Prime     bool              `json:"primary"`
	Size      int64             `json:"size"`
	URL       string            `json:"url"`
	Hashes    map[string]string `json:"hashes"`
	Loaders   []string          `json:"loaders"`
	GameVer   []string          `json:"game_versions"`
}

type versionResp struct {
	ID      string        `json:"id"`
	Files   []VersionFile `json:"files"`
	Loaders []string      `json:"loaders"`
	GameVer []string      `json:"game_versions"`
}

// Search 检索项目。kind: mod | modpack | datapack | resourcepack；loaders 为加载器过滤。
func Search(ctx context.Context, c *dl.Client, query, kind string, loaders []string, limit int) ([]Hit, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	filters := [][]string{}
	if len(loaders) > 0 {
		for _, l := range loaders {
			filters = append(filters, []string{"categories", l})
		}
	}
	if kind != "" && kind != "all" {
		filters = append(filters, []string{"project_type", kind})
	}
	fb, _ := json.Marshal(filters)
	q := url.Values{
		"query":   {query},
		"facets":  {string(fb)},
		"limit":   {strconv.Itoa(limit)},
		"index":   {"downloads"},
	}
	body, err := fetch(ctx, c, ModrinthSearch+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("Modrinth 检索失败：%w", err)
	}
	var r searchResp
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	sort.SliceStable(r.Hits, func(i, j int) bool { return r.Hits[i].Downloads > r.Hits[j].Downloads })
	return r.Hits, nil
}

// LatestFiles 返回某项目适配该游戏版本与加载器的可下载文件。
func LatestFiles(ctx context.Context, c *dl.Client, slug, mcID, loader string) ([]VersionFile, error) {
	body, err := fetch(ctx, c, ModrinthMod+"/"+url.PathEscape(slug)+"/version")
	if err != nil {
		return nil, fmt.Errorf("获取版本列表失败：%w", err)
	}
	var vs []versionResp
	if err := json.Unmarshal(body, &vs); err != nil {
		return nil, err
	}
	var out []VersionFile
	for _, v := range vs {
		if loader != "" && !containsFold(v.Loaders, loader) {
			continue
		}
		if mcID != "" && !containsExact(v.GameVer, mcID) {
			continue
		}
		for _, f := range v.Files {
			if f.URL == "" {
				continue
			}
			f.Loaders = v.Loaders
			f.GameVer = v.GameVer
			out = append(out, f)
		}
	}
	return out, nil
}

// Install 下载模组文件到实例 mods 目录。
func Install(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, f VersionFile) (string, error) {
	name := f.Filename
	if name == "" {
		name = filepath.Base(strings.Split(f.URL, "?")[0])
	}
	if !isModName(name) {
		name = "mod.jar"
	}
	dir := filepath.Join(env.InstanceDir(), "mods")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, name)
	tk.Logf("下载模组 %s（%.1f MB）", name, float64(f.Size)/1048576)
	sha := ""
	if f.Hashes != nil {
		sha = f.Hashes["sha1"]
	}
	it := dl.Item{URL: f.URL, SHA1: sha, Size: f.Size, Path: dest}
	if err := c.File(ctx, it, dest); err != nil {
		return "", fmt.Errorf("下载模组失败：%w", err)
	}
	tk.AddFile()
	if f.Size > 0 {
		tk.AddDone(f.Size)
	}
	return dest, nil
}

// Installed 列出实例已安装的模组文件。
func Installed(env *config.Env) []map[string]any {
	dir := filepath.Join(env.InstanceDir(), "mods")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, e := range ents {
		if e.IsDir() || !isModName(e.Name()) {
			continue
		}
		st, err := e.Info()
		size := int64(0)
		if err == nil {
			size = st.Size()
		}
		out = append(out, map[string]any{"name": e.Name(), "size": size, "disabled": strings.HasPrefix(e.Name(), ".")})
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := out[i]["name"].(string)
		b, _ := out[j]["name"].(string)
		return a < b
	})
	return out
}

// Toggle 启用/禁用某个模组（通过改名实现，安全可逆）。
func Toggle(env *config.Env, name string, disable bool) error {
	dir := filepath.Join(env.InstanceDir(), "mods")
	src := filepath.Join(dir, name)
	if disable && strings.HasPrefix(name, ".") {
		return fmt.Errorf("模组已禁用")
	}
	dst := filepath.Join(dir, name)
	if disable {
		dst = filepath.Join(dir, "."+name)
	} else {
		if !strings.HasPrefix(name, ".") {
			return fmt.Errorf("模组已启用")
		}
		dst = filepath.Join(dir, strings.TrimPrefix(name, "."))
	}
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("找不到 %s", name)
	}
	return os.Rename(src, dst)
}

func isModName(n string) bool {
	l := strings.ToLower(n)
	return strings.HasSuffix(l, ".jar") || strings.HasSuffix(l, ".litemod") || strings.HasSuffix(l, ".zip")
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}

func containsExact(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func fetch(ctx context.Context, c *dl.Client, u string) ([]byte, error) {
	b, err := c.GetBytes(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("%w（%s）", err, firstLines(u, 1))
	}
	return b, nil
}

func firstLines(s string, n int) string {
	out := ""
	for i, line := range strings.Split(s, "\n") {
		if i >= n {
			break
		}
		out += strings.TrimSpace(line) + " "
	}
	if len(out) > 200 {
		out = out[:200]
	}
	return strings.TrimSpace(out)
}
