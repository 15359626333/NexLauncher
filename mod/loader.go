// Package mod 负责模组加载器（Fabric / NeoForge / Forge）安装与模组文件管理。
package mod

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
	"nexlauncher/version"
)

// Loader 是支持的加载器类型。
type Loader string

// 支持的加载器。
const (
	Fabric   Loader = "fabric"
	NeoForge Loader = "neoforge"
	Forge    Loader = "forge"
)

// 各加载器的元数据地址。
const (
	URLFabricLoader  = "https://meta.fabricmc.net/v2/versions/loader"
	URLFabricInstall = "https://meta.fabricmc.net/v2/versions/installer"
	URLNeoMeta       = "https://maven.neoforged.net/releases/net/neoforged/neoform/neoform-%s/maven-metadata.xml"
)

// FabricVersion 是 Fabric loader 条目。
type FabricVersion struct {
	Loader struct {
		Version string `json:"version"`
		Maven   string `json:"maven"`
	} `json:"loader"`
	Stable bool `json:"stable"`
}

// InstallFabric 为指定游戏版本安装 Fabric，生成继承版本。
func InstallFabric(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, mcID string) (string, error) {
	if err := version.ValidateID(mcID); err != nil {
		return "", err
	}
	if !version.Installed(env, mcID) {
		return "", fmt.Errorf("请先安装 Minecraft %s", mcID)
	}
	var loaders []FabricVersion
	if err := c.GetJSON(ctx, URLFabricLoader+"/"+mcID, &loaders); err != nil {
		return "", fmt.Errorf("获取 Fabric 版本失败：%w", err)
	}
	if len(loaders) == 0 {
		return "", fmt.Errorf("Minecraft %s 暂无 Fabric 版本", mcID)
	}
	pick := loaders[0]
	for _, l := range loaders {
		if l.Stable {
			pick = l
			break
		}
	}
	var inst []struct {
		Version    string `json:"version"`
		URL        string `json:"url"`
		ClientMeta string `json:"client"`
	}
	_ = c.GetJSON(ctx, URLFabricInstall, &inst)
	newID := mcID + "-fabric"
	tk.Logf("Fabric loader %s → %s", pick.Loader.Version, newID)

	// 版本 JSON：优先用官方 meta 的 profile 地址
	var profileURL string
	if len(inst) > 0 && inst[0].ClientMeta != "" {
		profileURL = inst[0].ClientMeta
	}
	if profileURL == "" {
		profileURL = URLFabricLoader + "/" + mcID + "/" + pick.Loader.Version + "/profile/json"
	}
	dir := env.VersionDir(newID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	jsonPath := filepath.Join(dir, newID+".json")
	if err := c.File(ctx, dl.Item{URL: profileURL, Path: jsonPath}, jsonPath); err != nil {
		return "", fmt.Errorf("获取 Fabric 版本配置失败：%w", err)
	}
	var fv version.Version
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(b, &fv); err != nil {
		return "", fmt.Errorf("解析 Fabric 配置失败：%w", err)
	}
	fv.ID = newID
	fv.InheritsFrom = mcID
	if fv.Jar == "" {
		fv.Jar = mcID
	}
	fv.Downloads.Client = version.Artifact{}
	saveVersion(jsonPath, &fv)
	tk.Logf("已写入版本配置 %s.json", newID)

	var items []version.Downloadable
	for _, d := range fv.LibraryItems() {
		items = append(items, d)
	}
	if err := c.Run(ctx, tk, env.DataDir, toDLItems(items)); err != nil {
		return "", err
	}
	// loader 主 jar
	loaderPath := filepath.Join(env.DataDir, "libraries",
		filepath.FromSlash(version.LibPath(pick.Loader.Maven)))
	if !exists(loaderPath) {
		return newID, fmt.Errorf("Fabric loader 主 jar 缺失，请重试")
	}
	tk.Logf("Fabric %s 安装完成", newID)
	return newID, nil
}

// NeoForgeVersion 是 NeoForge/Forge 的一条发布。
type NeoForgeVersion struct {
	Build    int
	Full     string
	Installer string
	Timestamp string
}

// ListNeoForge 列出某游戏版本的 NeoForge 发布。
func ListNeoForge(ctx context.Context, c *dl.Client, mcID string) ([]NeoForgeVersion, error) {
	// NeoForge 使用 <mc>.<build> 形式的 artifact
	url := fmt.Sprintf("https://maven.neoforged.net/releases/net/neoforged/neoforge/maven-metadata.xml")
	body, err := getText(ctx, c, url)
	if err != nil {
		return nil, fmt.Errorf("获取 NeoForge 版本列表失败：%w", err)
	}
	major := strings.Join(strings.Split(mcID, ".")[:2], ".")
	re := regexp.MustCompile(`<version>([^<]+)</version>`)
	var out []NeoForgeVersion
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		v := m[1]
		if !strings.HasPrefix(v, major+".") && !strings.HasPrefix(v, mcID) {
			continue
		}
		build, err := strconv.Atoi(strings.SplitN(v, ".", 3)[2])
		if err != nil {
			continue
		}
		out = append(out, NeoForgeVersion{Build: build, Full: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Build > out[j].Build })
	return out, nil
}

// InstallNeoForge 安装 NeoForge（通过官方 installer 的 install_profile 生成继承版本）。
func InstallNeoForge(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, mcID, nv string) (string, error) {
	if nv == "" {
		list, err := ListNeoForge(ctx, c, mcID)
		if err != nil {
			return "", err
		}
		if len(list) == 0 {
			return "", fmt.Errorf("Minecraft %s 暂无 NeoForge 版本", mcID)
		}
		nv = list[0].Full
	}
	newID := mcID + "-neoforge"
	base := fmt.Sprintf("https://maven.neoforged.net/releases/net/neoforged/neoforge/%s", nv)
	installer := base + "/neoforge-" + nv + "-installer.jar"
	tk.Logf("NeoForge %s → %s", nv, newID)
	jarPath := filepath.Join(env.Cache, "neoforge-"+nv+"-installer.jar")
	if err := c.File(ctx, dl.Item{URL: installer, Path: jarPath}, jarPath); err != nil {
		return "", fmt.Errorf("下载 NeoForge 安装包失败：%w", err)
	}
	// installer 是 zip，内含 install_profile.json
	profile, err := readZipJSON(jarPath, "install_profile.json")
	if err != nil {
		return "", fmt.Errorf("解析 NeoForge 安装包失败：%w（可能结构已变更，建议改用官方安装器）", err)
	}
	dir := env.VersionDir(newID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, newID+".json"), profile, 0o644); err != nil {
		return "", err
	}
	var nv2 version.Version
	if err := json.Unmarshal(profile, &nv2); err != nil {
		return "", err
	}
	if nv2.ID == "" {
		nv2.ID = newID
	}
	if nv2.InheritsFrom == "" {
		nv2.InheritsFrom = mcID
	}
	nv2.Jar = mcID
	saveVersion(filepath.Join(dir, newID+".json"), &nv2)

	items := nv2.LibraryItems()
	if err := c.Run(ctx, tk, env.DataDir, toDLItems(items)); err != nil {
		return "", err
	}
	// installer 内的 universal jar
	uni := filepath.Join(env.DataDir, "libraries", "net", "neoforged", "neoforge", nv,
		"neoforge-"+nv+".jar")
	if err := extractZipEntry(tk, jarPath, "maven/net/neoforged/neoforge/"+nv+"/neoforge-"+nv+".jar", uni); err != nil {
		tk.Logf("universal jar 提取失败：%v", err)
	}
	tk.Logf("NeoForge %s 安装完成", newID)
	return newID, nil
}

func toDLItems(ds []version.Downloadable) []dl.Item {
	out := make([]dl.Item, 0, len(ds))
	for _, d := range ds {
		out = append(out, dl.Item{URL: d.URL, SHA1: d.SHA1, Size: d.Size, Path: d.Path})
	}
	return out
}

func saveVersion(path string, v *version.Version) {
	b, _ := json.MarshalIndent(v, "", "  ")
	_ = os.WriteFile(path, b, 0o644)
}

func exists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}
