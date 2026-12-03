// Package modpack 支持导入/导出 Modrinth 整合包（.mrpack）。
//
// .mrpack 本质是 zip：内含 modrinth.index.json 与 overrides/ 目录。
// 导入链路 = 解析依赖 → 装 MC 版本 → 装加载器 → 下载 files[] → 解包 overrides。
package modpack

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
	"nexlauncher/version"
)

// Index 是 modrinth.index.json 的结构。
type Index struct {
	FormatVersion int               `json:"formatVersion"`
	ProjectID     string            `json:"projectID,omitempty"`
	Name          string            `json:"name"`
	Author        string            `json:"author,omitempty"`
	VersionID     string            `json:"versionId,omitempty"`
	Description   string            `json:"description,omitempty"`
	Dependencies  map[string]string `json:"dependencies"`
	Files         []File            `json:"files"`
}

// File 是整合包内的一个待下载文件。
type File struct {
	Path   string            `json:"path"`
	Hashes map[string]string `json:"hashes"` // sha1 / sha512
	Env    *struct {
		Client string `json:"client"` // required | optional | unsupported
		Server string `json:"server"`
	} `json:"env,omitempty"`
	Downloads []string `json:"downloads"`
	FileSize  int64    `json:"fileSize"`
}

// Meta 是整合包摘要（供界面与 AI 展示）。
type Meta struct {
	Name       string `json:"name"`
	Author     string `json:"author,omitempty"`
	MCVersion  string `json:"mc_version"`
	Loader     string `json:"loader"`
	LoaderVer  string `json:"loader_version,omitempty"`
	FileCount  int    `json:"file_count"`
	TotalBytes int64  `json:"total_bytes"`
	SkipCount  int    `json:"skip_unsupported"`
	VersionID  string `json:"install_as"`
	Format     int    `json:"format_version"`
}

// Read 只解析索引，不下载任何内容。
func Read(path string) (*Index, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("打开整合包失败（需为 .mrpack/.zip）：%w", err)
	}
	defer zr.Close()
	f := find(&zr.Reader, "modrinth.index.json")
	if f == nil {
		return nil, fmt.Errorf("包内缺少 modrinth.index.json，可能不是 mrpack 整合包")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 32<<20))
	if err != nil {
		return nil, err
	}
	var idx Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return nil, fmt.Errorf("解析整合包索引失败：%w", err)
	}
	if idx.FormatVersion == 0 || idx.FormatVersion > 1 {
		return nil, fmt.Errorf("不支持的整合包格式版本 %d（当前支持 1）", idx.FormatVersion)
	}
	return &idx, nil
}

// Meta 提取整合包元信息。
func (idx *Index) Meta() Meta {
	m := Meta{Name: idx.Name, Author: idx.Author, Format: idx.FormatVersion}
	if m.Name == "" {
		m.Name = "未命名整合包"
	}
	for k, v := range idx.Dependencies {
		switch k {
		case "minecraft":
			m.MCVersion = v
		case "fabric-loader":
			m.Loader, m.LoaderVer = "fabric", v
		case "quilt-loader":
			m.Loader, m.LoaderVer = "quilt", v
		case "neoforge":
			m.Loader, m.LoaderVer = "neoforge", v
		case "forge":
			m.Loader, m.LoaderVer = "forge", v
		}
	}
	var total int64
	for _, f := range idx.Files {
		if skip(f) {
			m.SkipCount++
			continue
		}
		total += f.FileSize
	}
	m.FileCount = len(idx.Files) - m.SkipCount
	m.TotalBytes = total
	m.VersionID = fmt.Sprintf("%s-%s", slugify(m.Name), m.MCVersion)
	if m.Loader != "" {
		m.VersionID += "-" + m.Loader
	}
	return m
}

func skip(f File) bool {
	return f.Env != nil && strings.EqualFold(f.Env.Client, "unsupported")
}

// LoaderInstaller 是上层注入的加载器安装函数（打破 mod → modpack 的循环依赖）。
type LoaderInstaller func(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, mcID string) (string, error)

var installers = map[string]LoaderInstaller{}

// SetLoaderInstaller 注册某类加载器的安装实现。
func SetLoaderInstaller(kind string, fn LoaderInstaller) { installers[kind] = fn }

// Import 导入整合包。overwrite 为 false 时，若实例已有配置则报错。
func Import(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, src, installAs string, overwrite bool) (*Meta, error) {
	st, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("找不到整合包文件：%s", src)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("请指定 .mrpack 文件，而不是目录")
	}
	idx, err := Read(src)
	if err != nil {
		return nil, err
	}
	meta := idx.Meta()
	if installAs != "" {
		if err := version.ValidateID(installAs); err != nil {
			return nil, fmt.Errorf("安装名称无效：%v", err)
		}
		meta.VersionID = installAs
	}
	tk.Logf("整合包「%s」：Minecraft %s / %s，模组 %d 个，约 %.0f MB",
		meta.Name, meta.MCVersion, orNone(meta.Loader), meta.FileCount, float64(meta.TotalBytes)/1048576)

	if meta.MCVersion == "" {
		return nil, fmt.Errorf("整合包未声明 minecraft 版本")
	}
	// 1. 基础版本
	if !version.Installed(env, meta.MCVersion) {
		tk.Logf("未安装 Minecraft %s，开始安装…", meta.MCVersion)
		if err := version.Install(ctx, env, c, tk, meta.MCVersion); err != nil {
			return nil, fmt.Errorf("安装基础版本失败：%w", err)
		}
	} else {
		tk.Logf("Minecraft %s 已存在，跳过", meta.MCVersion)
	}

	// 2. 加载器
	finalVer := meta.MCVersion
	if meta.Loader != "" {
		fn, ok := installers[meta.Loader]
		if !ok {
			return &meta, fmt.Errorf("该整合包依赖 %s 加载器，本启动器当前内置支持 fabric / neoforge", meta.Loader)
		}
		v, e := fn(ctx, env, c, tk, meta.MCVersion)
		if e != nil {
			return &meta, fmt.Errorf("安装 %s 失败：%w", meta.Loader, e)
		}
		finalVer = v
		meta.VersionID = v
	}

	// 3. 实例目录
	inst := filepath.Join(env.DataDir, "games", meta.VersionID)
	if !overwrite {
		if _, err := os.Stat(filepath.Join(inst, "config")); err == nil {
			return &meta, fmt.Errorf("实例 %s 已有配置，如需覆盖请传 overwrite=true", meta.VersionID)
		}
	}
	if err := os.MkdirAll(filepath.Join(inst, "mods"), 0o755); err != nil {
		return nil, err
	}

	// 4. 下载模组文件
	var items []dl.Item
	var total, n int64
	for _, f := range idx.Files {
		if skip(f) || f.Path == "" {
			continue
		}
		rel, e := safeRel(f.Path)
		if e != nil {
			tk.Logf("跳过可疑路径：%s", f.Path)
			continue
		}
		sha := ""
		if f.Hashes != nil {
			sha = f.Hashes["sha1"]
		}
		items = append(items, dl.Item{
			URLs: f.Downloads, SHA1: sha, Size: f.FileSize,
			Path: filepath.Join(inst, filepath.FromSlash(rel)),
		})
		total += f.FileSize
		n++
	}
	tk.Logf("下载 %d 个文件（约 %.0f MB）", n, float64(total)/1048576)
	if len(items) > 0 {
		if err := c.Run(ctx, tk, "", items); err != nil {
			return &meta, fmt.Errorf("模组文件下载未全部成功：%w", err)
		}
	}

	// 5. 覆盖文件
	if err := extractOverrides(tk, src, inst); err != nil {
		return &meta, err
	}
	if err := version.EnsureProfilesAt(inst); err != nil {
		tk.Logf("launcher_profiles.json 写入失败：%v", err)
	}
	meta.VersionID = finalVer
	tk.Logf("整合包导入完成：版本 %s，目录 %s", finalVer, inst)
	return &meta, nil
}

func extractOverrides(tk *task.Task, src, inst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	count := 0
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		if !strings.HasPrefix(name, "overrides/") {
			continue
		}
		rel, e := safeRel(strings.TrimPrefix(name, "overrides/"))
		if e != nil {
			tk.Logf("跳过可疑覆盖文件：%s", name)
			continue
		}
		dest := filepath.Join(inst, filepath.FromSlash(rel))
		if !insideDir(inst, dest) {
			continue
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(dest, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(w, io.LimitReader(rc, 256<<20))
		w.Close()
		rc.Close()
		if err != nil {
			return err
		}
		count++
	}
	tk.Logf("已释放 %d 个配置/资源覆盖文件", count)
	return nil
}

// Export 把实例导出为 .mrpack（含 mods 清单与 overrides）。
func Export(tk *task.Task, inst, out, name, mcVer, loader, loaderVer string) error {
	var modFiles []string
	modsDir := filepath.Join(inst, "mods")
	if ents, err := os.ReadDir(modsDir); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			if n := e.Name(); strings.HasSuffix(strings.ToLower(n), ".jar") && !strings.HasPrefix(n, ".") {
				modFiles = append(modFiles, filepath.Join(modsDir, n))
			}
		}
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	idx := Index{FormatVersion: 1, Name: name, Dependencies: map[string]string{"minecraft": mcVer}}
	if loader != "" && loaderVer != "" {
		key := loader
		if loader == "fabric" || loader == "quilt" {
			key = loader + "-loader"
		}
		idx.Dependencies[key] = loaderVer
	}
	for _, p := range modFiles {
		sum, size, e := sha1Size(p)
		if e != nil {
			continue
		}
		idx.Files = append(idx.Files, File{
			Path:     "mods/" + filepath.Base(p),
			Hashes:   map[string]string{"sha1": sum},
			FileSize: size,
		})
	}
	h := &zip.FileHeader{Name: "modrinth.index.json", Method: zip.Deflate, Modified: time.Now()}
	w, err := zw.CreateHeader(h)
	if err != nil {
		zw.Close()
		f.Close()
		return err
	}
	b, _ := json.MarshalIndent(idx, "", "  ")
	_, _ = w.Write(b)

	var ov int
	err = filepath.WalkDir(inst, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(inst, p)
		rel = filepath.ToSlash(rel)
		switch {
		case strings.HasPrefix(rel, "mods/"), strings.HasPrefix(rel, "saves/"),
			strings.HasPrefix(rel, ".nexlauncher"), rel == "launcher_profiles.json":
			return nil
		}
		if e := addFile(zw, p, "overrides/"+rel); e != nil {
			return e
		}
		ov++
		return nil
	})
	if err != nil {
		zw.Close()
		f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if tk != nil {
		tk.Logf("已导出整合包：%d 个模组 + %d 个覆盖文件 → %s", len(idx.Files), ov, filepath.Base(out))
	}
	return nil
}

func addFile(zw *zip.Writer, path, name string) error {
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

func sha1Size(path string) (string, int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), st.Size(), nil
}

func find(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if filepath.ToSlash(f.Name) == name {
			return f
		}
	}
	return nil
}

// safeRel 清洗包内路径，防目录穿越。
func safeRel(p string) (string, error) {
	p = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "/")
	if p == "" {
		return "", fmt.Errorf("空路径")
	}
	var keep []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("含 .. 的非法路径")
		}
		keep = append(keep, s)
	}
	if len(keep) == 0 {
		return "", fmt.Errorf("路径清洗后为空")
	}
	return strings.Join(keep, "/"), nil
}

func insideDir(base, target string) bool {
	b, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	t, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	return t == b || strings.HasPrefix(t, b+string(os.PathSeparator))
}

func slugify(s string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_':
			if !lastDash {
				b.WriteRune(r)
				lastDash = true
			}
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		out = "modpack"
	}
	if len(out) > 28 {
		out = out[:28]
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "无加载器"
	}
	return s
}

// SortFiles 稳定排序，供界面展示。
func SortFiles(files []File) []File {
	out := append([]File(nil), files...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
