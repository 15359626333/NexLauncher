package version

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
)

// Manifest 是 version_manifest_v2.json。
type Manifest struct {
	Latest struct {
		Release  string `json:"release"`
		Snapshot string `json:"snapshot"`
	} `json:"latest"`
	Versions []Entry `json:"versions"`
}

// Entry 是版本列表条目。
type Entry struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	URL         string `json:"url"`
	ReleaseTime string `json:"releaseTime"`
}

// View 是面向界面的版本条目。
type View struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	ReleaseTime string `json:"release_time"`
	Installed   bool   `json:"installed"`
}

// 版本清单地址。官方为主，BMCLAPI 作为可选镜像（不可用时自动回落）。
const (
	URLManifestOfficial = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"
	URLManifestBmclapi  = "https://bmclapi2.bangbang93.com/minecraft/version_manifest_v2.json"
)

// List 拉取版本列表并标记本地已安装。
func List(ctx context.Context, c *dl.Client, env *config.Env) ([]View, error) {
	var m Manifest
	if err := c.GetJSON(ctx, URLManifestOfficial, &m); err != nil {
		return nil, fmt.Errorf("获取版本列表失败：%w", err)
	}
	if len(m.Versions) == 0 {
		return nil, fmt.Errorf("版本列表为空，请稍后重试")
	}
	installed := map[string]bool{}
	for _, id := range Local(env) {
		installed[id] = true
	}
	seen := map[string]bool{}
	out := make([]View, 0, len(m.Versions))
	for _, v := range m.Versions {
		if v.ID == "" || seen[v.ID] || ValidateID(v.ID) != nil {
			continue
		}
		seen[v.ID] = true
		out = append(out, View{ID: v.ID, Type: v.Type, ReleaseTime: v.ReleaseTime, Installed: installed[v.ID]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := out[i].Type == "release", out[j].Type == "release"
		if ri != rj {
			return ri
		}
		return out[i].ReleaseTime > out[j].ReleaseTime
	})
	return out, nil
}

// Installed 判断版本是否已安装（清单与 jar 均存在）。
func Installed(env *config.Env, id string) bool {
	d := env.VersionDir(id)
	if !fileExists(filepath.Join(d, id+".json")) {
		return false
	}
	// 继承版本（Fabric/NeoForge）不自带 jar，复用父版本 jar
	v, err := LoadVersion(filepath.Join(d, id+".json"))
	if err != nil {
		return false
	}
	jarID := id
	if v.Jar != "" {
		jarID = v.Jar
	} else if v.InheritsFrom != "" {
		return true // 加载器版本：只要清单在即可
	}
	return fileExists(filepath.Join(env.VersionDir(jarID), jarID+".jar"))
}

// Local 列出本地已安装版本。
func Local(env *config.Env) []string {
	var out []string
	for _, name := range dirNames(env.Versions) {
		if fileExists(filepath.Join(env.Versions, name, name+".json")) {
			out = append(out, name)
		}
	}
	return SortedIDs(out)
}

// ManifestURL 找到指定版本的清单地址。
func ManifestURL(ctx context.Context, c *dl.Client, id string) (string, error) {
	var m Manifest
	if err := c.GetJSON(ctx, URLManifestOfficial, &m); err != nil {
		return "", fmt.Errorf("获取版本列表失败：%w", err)
	}
	for _, v := range m.Versions {
		if v.ID == id && v.URL != "" {
			return v.URL, nil
		}
	}
	return "", fmt.Errorf("未找到版本 %s（可用 version list --all 查看全部 ID）", id)
}

// Install 安装版本：清单、jar、库、虚拟资源，全部下载到数据目录。
func Install(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, id string) error {
	if err := ValidateID(id); err != nil {
		return err
	}
	tk.Logf("开始安装 Minecraft %s", id)
	dir := env.VersionDir(id)
	if err := ensureDir(dir); err != nil {
		return err
	}

	// 1. 版本清单
	url, err := ManifestURL(ctx, c, id)
	if err != nil {
		return err
	}
	jsonPath := filepath.Join(dir, id+".json")
	if err := c.File(ctx, dl.Item{URL: url, Path: jsonPath}, jsonPath); err != nil {
		return fmt.Errorf("下载版本清单失败：%w", err)
	}
	v, err := LoadVersion(jsonPath)
	if err != nil {
		return err
	}

	// 2. 继承链（Fabric/NeoForge/OptiFine 等）
	if err := mergeInherited(ctx, env, c, tk, v); err != nil {
		return err
	}
	tk.Logf("主类 %s｜资源索引 %s｜需要 Java %d", v.MainClass, v.Assets, v.MajorJava())
	if v.MainClass == "" {
		return fmt.Errorf("版本清单缺少 mainClass")
	}

	// 3. 汇总下载项（路径均相对数据目录）
	var items []Downloadable

	// 3a. 客户端 jar：仅原版/自带 jar 的版本需要
	jarID := id
	if v.Jar != "" {
		jarID = v.Jar
	}
	if v.InheritsFrom == "" || v.Jar != "" {
		if v.Downloads.Client.URL != "" {
			items = append(items, Downloadable{
				URL: v.Downloads.Client.URL, SHA1: v.Downloads.Client.SHA1, Size: v.Downloads.Client.Size,
				Path: "versions/" + jarID + "/" + jarID + ".jar",
			})
		} else {
			return fmt.Errorf("版本清单缺少客户端下载地址")
		}
	}

	// 3b. 库（含 native）
	items = append(items, v.LibraryItems()...)

	// 3c. 虚拟资源
	if v.AssetIndex.URL != "" {
		idxRel := "assets/indexes/" + v.Assets + ".json"
		idxAbs := filepath.Join(env.DataDir, filepath.FromSlash(idxRel))
		if err := c.File(ctx, dl.Item{URL: v.AssetIndex.URL, SHA1: v.AssetIndex.SHA1, Size: v.AssetIndex.Size, Path: idxAbs}, idxAbs); err != nil {
			tk.Logf("资产索引下载失败：%v（游戏会自行在线拉取资源）", err)
		} else if objs, bytes, e := assetObjects(idxAbs); e == nil {
			items = append(items, objs...)
			tk.Logf("虚拟资源 %d 个，约 %.0f MB", len(objs), float64(bytes)/1048576)
		} else {
			tk.Logf("资产索引解析失败：%v", e)
		}
	}

	// 4. 并发下载（断点续传 + 校验）
	if err := c.Run(ctx, tk, env.DataDir, dlItems(items)); err != nil {
		return err
	}

	// 5. 游戏目录基础文件
	if err := EnsureProfiles(env); err != nil {
		tk.Logf("launcher_profiles.json 写入失败：%v", err)
	}
	if !Installed(env, id) {
		return fmt.Errorf("安装校验未通过，请重试")
	}
	tk.Logf("Minecraft %s 安装完成", id)
	return nil
}

// JavaURLs 返回该版本清单地址，供 Java 模块读取官方运行时地址。
func JavaURLs(env *config.Env, id string) []string {
	if ValidateID(id) != nil {
		return nil
	}
	return []string{filepath.ToSlash(filepath.Join(env.Versions, id, id+".json"))}
}

// ServerURL 返回某版本官方服务端 jar 地址。
func ServerURL(ctx context.Context, c *dl.Client, id string) (string, error) {
	url, err := ManifestURL(ctx, c, id)
	if err != nil {
		return "", err
	}
	var v Version
	if err := c.GetJSON(ctx, url, &v); err != nil {
		return "", fmt.Errorf("读取服务端信息失败：%w", err)
	}
	if v.Downloads.Server.URL == "" {
		return "", fmt.Errorf("版本 %s 无官方服务端下载", id)
	}
	return v.Downloads.Server.URL, nil
}

// dlItems 批量转换并去重。
func dlItems(ds []Downloadable) []dl.Item {
	seen := map[string]bool{}
	out := make([]dl.Item, 0, len(ds))
	for _, d := range ds {
		if d.Path == "" || seen[d.Path] {
			continue
		}
		seen[d.Path] = true
		out = append(out, d.ToItems())
	}
	return out
}

// mergeInherited 递归合并 inheritsFrom 链（最多 5 层）。
func mergeInherited(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, v *Version) error {
	guard := 0
	for v.InheritsFrom != "" && guard < 5 {
		guard++
		pid := v.InheritsFrom
		if ValidateID(pid) != nil {
			return fmt.Errorf("非法父版本 %s", pid)
		}
		ppath := filepath.Join(env.VersionDir(pid), pid+".json")
		if !fileExists(ppath) {
			if err := ensureDir(filepath.Dir(ppath)); err != nil {
				return err
			}
			url, err := ManifestURL(ctx, c, pid)
			if err != nil {
				return err
			}
			if err := c.File(ctx, dl.Item{URL: url, Path: ppath}, ppath); err != nil {
				return fmt.Errorf("下载父版本 %s 失败：%w", pid, err)
			}
			tk.Logf("已获取被继承版本 %s", pid)
		}
		parent, err := LoadVersion(ppath)
		if err != nil {
			return err
		}
		mergeInto(v, parent)
		v.InheritsFrom = parent.InheritsFrom
	}
	return nil
}

// mergeInto 用 parent 补齐 v 的缺失字段，并把父库追加进来。
func mergeInto(v, parent *Version) {
	if v.MainClass == "" {
		v.MainClass = parent.MainClass
	}
	if v.Assets == "" {
		v.Assets = parent.Assets
		v.AssetIndex = parent.AssetIndex
	}
	if v.JavaVersion.Component == "" && v.JavaVersion.MajorVersion == 0 {
		v.JavaVersion = parent.JavaVersion
	}
	if len(v.JavaVersions) == 0 {
		v.JavaVersions = parent.JavaVersions
	}
	if v.Downloads.Client.URL == "" {
		v.Downloads.Client = parent.Downloads.Client
	}
	if v.Arguments == nil {
		v.Arguments = parent.Arguments
	}
	if v.MinecraftArguments == "" {
		v.MinecraftArguments = parent.MinecraftArguments
	}
	if v.Type == "" {
		v.Type = parent.Type
	}
	v.Libraries = append(v.Libraries, parent.Libraries...)
}

// assetObjects 解析资产索引，返回对象下载项（路径相对数据目录）。
func assetObjects(indexPath string) ([]Downloadable, int64, error) {
	var idx struct {
		Objects map[string]struct {
			Hash string `json:"hash"`
			Size int64  `json:"size"`
		} `json:"objects"`
	}
	if err := ReadJSONFile(indexPath, &idx); err != nil {
		return nil, 0, err
	}
	out := make([]Downloadable, 0, len(idx.Objects))
	var total int64
	for _, o := range idx.Objects {
		if len(o.Hash) < 2 {
			continue
		}
		out = append(out, Downloadable{
			URL:  "https://resources.download.minecraft.net/" + o.Hash[:2] + "/" + o.Hash,
			SHA1: o.Hash, Size: o.Size,
			Path: "assets/objects/" + o.Hash[:2] + "/" + o.Hash,
		})
		total += o.Size
	}
	return out, total, nil
}

// EnsureProfiles 保证默认实例存在 launcher_profiles.json（游戏本体强依赖）。
func EnsureProfiles(env *config.Env) error {
	return EnsureProfilesAt(env.InstanceDir())
}

// EnsureProfilesAt 保证指定游戏目录存在 launcher_profiles.json。
func EnsureProfilesAt(inst string) error {
	p := filepath.Join(inst, "launcher_profiles.json")
	if fileExists(p) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(defaultProfiles), 0o644)
}

const defaultProfiles = `{
  "profiles": {},
  "selectedProfile": "NexLauncher",
  "clientToken": "00000000000000000000000000000000",
  "authenticationDatabase": {},
  "selectedUser": {"clientName": "NexLauncher", "storageLocation": "Mojang"}
}`

func ensureDir(p string) error { return os.MkdirAll(p, 0o755) }

func writeFileIfAbsent(p string, b []byte) error {
	if fileExists(p) {
		return nil
	}
	return os.WriteFile(p, b, 0o644)
}

var _ = strings.TrimSpace
