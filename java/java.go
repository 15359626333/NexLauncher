// Package java 负责检测本机 Java，并在缺失时下载匹配的运行时。
//
// 下载优先级：
//  1. 版本清单自带的 javaVersions / java-runtime 地址（Mojar 官方托管）
//  2. Adoptium Temurin（Eclipse 基金会官方 JRE 发行版，sha256 校验）
package java

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
)

// Runtime 是一条可用的 Java。
type Runtime struct {
	Path    string `json:"path"`
	Version int    `json:"version"`
	Vendor  string `json:"vendor"`
	Managed bool   `json:"managed"`
}

// AdoptiumAPI 是 Eclipse Temurin 的发布查询接口。
const AdoptiumAPI = "https://api.adoptium.net/v3/assets/latest"

// Detect 扫描托管目录、PATH、JAVA_HOME 与常见安装目录。
func Detect(env *config.Env) []Runtime {
	var out []Runtime
	seen := map[string]bool{}
	add := func(p string, managed bool) {
		if p == "" {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil || seen[abs] {
			return
		}
		if st, err := os.Stat(abs); err != nil || st.IsDir() {
			return
		}
		seen[abs] = true
		ver, vendor := probe(abs)
		if ver >= 8 {
			out = append(out, Runtime{Path: abs, Version: ver, Vendor: vendor, Managed: managed})
		}
	}
	// 启动器托管的运行时优先（版本明确、路径稳定）
	for _, name := range dirNames(filepath.Join(env.DataDir, "runtime")) {
		add(runtimeExe(filepath.Join(env.DataDir, "runtime", name)), true)
	}
	if p, err := exec.LookPath("java"); err == nil {
		add(p, false)
	}
	if h := os.Getenv("JAVA_HOME"); h != "" {
		add(filepath.Join(h, "bin", exeName()), false)
	}
	for _, root := range []string{
		`C:\Program Files\Java`, `C:\Program Files\Eclipse Adoptium`, `C:\Program Files\Zulu`,
		`C:\Program Files\Microsoft`, `C:\Program Files\BellSoft`, `C:\Program Files\Amazon Corretto`,
		`C:\Program Files\BellSoft\LibericaJRE`,
	} {
		for _, name := range dirNames(root) {
			add(filepath.Join(root, name, "bin", exeName()), false)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, name := range dirNames(filepath.Join(home, ".jdks")) {
			add(filepath.Join(home, ".jdks", name, "bin", exeName()), false)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out
}

// Pick 挑选 Java：优先精确版本，其次选择高于需求中最低的一个。
func Pick(all []Runtime, need int) *Runtime {
	if need <= 0 {
		need = 17
	}
	var exact, above []Runtime
	for _, r := range all {
		switch {
		case r.Version == need:
			exact = append(exact, r)
		case r.Version > need:
			above = append(above, r)
		}
	}
	if len(exact) > 0 {
		// 托管版本更可控，同版本时优先
		sort.SliceStable(exact, func(i, j int) bool { return exact[i].Managed && !exact[j].Managed })
		return &exact[0]
	}
	if len(above) > 0 {
		sort.SliceStable(above, func(i, j int) bool { return above[i].Version < above[j].Version })
		return &above[0]
	}
	return nil
}

// Ensure 保证存在满足需求的 Java，缺失时自动下载。
func Ensure(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, need int, manifestURLs ...string) (string, error) {
	if p := env.Config.JavaPath; p != "" {
		if v, _ := probe(p); v >= need {
			tk.Logf("使用设置中指定的 Java %d：%s", v, p)
			return p, nil
		}
	}
	if r := Pick(Detect(env), need); r != nil {
		tk.Logf("使用 Java %d（%s）", r.Version, r.Path)
		return r.Path, nil
	}
	tk.Logf("本机未找到 Java %d，开始下载运行时…", need)
	path, err := Download(ctx, env, c, tk, need, manifestURLs...)
	if err != nil {
		return "", fmt.Errorf("自动下载 Java 失败：%v（也可在设置里手动指定 java_path）", err)
	}
	return path, nil
}

// Download 下载运行时到 data/runtime/<来源>-<major>。
func Download(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, need int, manifestURLs ...string) (string, error) {
	if need < 8 {
		need = 17
	}
	dest := filepath.Join(env.DataDir, "runtime", fmt.Sprintf("jre%d", need))
	zipPath := filepath.Join(env.Cache, fmt.Sprintf("jre%d.zip", need))

	// 1) 版本清单里若带官方运行时地址，优先使用
	if u := mojangRuntimeURL(ctx, c, need, manifestURLs...); u != "" {
		tk.Logf("下载 Mojang 官方 Java %d 运行时…", need)
		if err := c.File(ctx, dl.Item{URL: u, Path: zipPath}, zipPath); err == nil {
			if p, e := unpack(env, tk, dest, zipPath, need); e == nil {
				return p, nil
			} else {
				tk.Logf("官方运行时不可用（%v），改用 Adoptium Temurin", e)
			}
		} else {
			tk.Logf("官方运行时下载失败（%v），改用 Adoptium Temurin", err)
		}
	}

	// 2) Adoptium Temurin（带 sha256 校验）
	info, err := adoptiumLatest(ctx, c, need)
	if err != nil {
		return "", err
	}
	tk.Logf("下载 Adoptium Temurin JRE %d（%.0f MB）…", need, float64(info.Size)/1048576)
	if err := c.File(ctx, dl.Item{URL: info.Link, SHA256: info.Checksum, Size: info.Size, Path: zipPath}, zipPath); err != nil {
		return "", err
	}
	p, err := unpack(env, tk, dest, zipPath, need)
	if err != nil {
		return "", err
	}
	_ = os.Remove(zipPath)
	return p, nil
}

type adoptAsset struct {
	Link     string `json:"link"`
	Checksum string `json:"checksum"`
	Size     int64  `json:"size"`
	Name     string `json:"name"`
}

func adoptiumLatest(ctx context.Context, c *dl.Client, major int) (*adoptAsset, error) {
	osName := map[string]string{"windows": "windows", "darwin": "mac", "linux": "linux"}[runtime.GOOS]
	arch := map[string]string{"amd64": "x64", "arm64": "aarch64", "386": "x86", "arm": "arm"}[runtime.GOARCH]
	if arch == "" {
		arch = "x64"
	}
	u := fmt.Sprintf("%s/%d/hotspot?architecture=%s&image_type=jre&os=%s&vendor=eclipse", AdoptiumAPI, major, arch, osName)
	var resp []struct {
		Binary    adoptAsset `json:"binary"`
		ReleaseName string   `json:"release_name"`
	}
	if err := c.GetJSONMulti(ctx, &resp, u); err != nil {
		return nil, fmt.Errorf("获取 Adoptium 发布信息失败：%w", err)
	}
	for _, r := range resp {
		if r.Binary.Link != "" && strings.HasSuffix(r.Binary.Link, ".zip") {
			return &r.Binary, nil
		}
	}
	for _, r := range resp {
		if r.Binary.Link != "" {
			return &r.Binary, nil
		}
	}
	return nil, fmt.Errorf("Adoptium 未提供 Java %d 的 Windows x64 JRE", major)
}

// mojangRuntimeURL 从版本清单读取官方运行时地址（字段 javaVersions）。
// ref 可以是本地 JSON 路径或 http(s) 地址；本地优先，避免多余联网。
func mojangRuntimeURL(ctx context.Context, c *dl.Client, need int, refs ...string) string {
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		var b []byte
		if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
			get, err := c.GetBytes(ctx, ref)
			if err != nil {
				continue
			}
			b = get
		} else {
			f, err := os.ReadFile(ref)
			if err != nil {
				continue
			}
			b = f
		}
		var v struct {
			JavaVersions map[string]struct {
				MajorVersion int64  `json:"majorVersion"`
				URL          string `json:"url"`
				Runtime      map[string]struct {
					Url string `json:"url"`
				} `json:"runtime"`
			} `json:"javaVersions"`
		}
		if err := json.Unmarshal(b, &v); err != nil || len(v.JavaVersions) == 0 {
			continue
		}
		for key, ref2 := range v.JavaVersions {
			n, _ := strconv.Atoi(key)
			if n != need && ref2.MajorVersion != int64(need) {
				continue
			}
			if ref2.URL != "" {
				return ref2.URL
			}
			for _, plat := range []string{"windows-x64", "windows-x86-64", "windows"} {
				if r, ok := ref2.Runtime[plat]; ok && r.Url != "" {
					return r.Url
				}
			}
		}
	}
	return ""
}

// unpack 解压运行时并定位 java 可执行文件。
func unpack(env *config.Env, tk *task.Task, dest, zipPath string, need int) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	tmp := dest + ".tmp"
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return "", err
	}
	if err := dl.ExtractZip(tk, tmp, zipPath, nil); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	exePath := runtimeExe(tmp)
	if !fileOK(exePath) {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("解压后未找到 java 可执行文件")
	}
	_ = os.RemoveAll(dest)
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	v, vendor := probe(exePath)
	if v < need {
		return "", fmt.Errorf("运行时版本不匹配（得到 %d，需要 %d）", v, need)
	}
	env.Config.JavaPath = exePath
	_ = env.Save()
	tk.Logf("Java %d 就绪（%s）", v, vendor)
	return exePath, nil
}

// runtimeExe 在运行时根目录下定位 java 可执行文件。
func runtimeExe(root string) string {
	cands := []string{
		filepath.Join(root, "bin", exeName()),
		filepath.Join(root, "jre", "bin", exeName()),
	}
	for _, p := range cands {
		if fileOK(p) {
			return p
		}
	}
	// Adoptium 形如 jdk-21.0.13+17-jre/bin/java.exe
	for _, name := range dirNames(root) {
		p := filepath.Join(root, name, "bin", exeName())
		if fileOK(p) {
			return p
		}
		p2 := filepath.Join(root, name, "jre", "bin", exeName())
		if fileOK(p2) {
			return p2
		}
	}
	return cands[0]
}

func fileOK(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

// probe 执行 java -version 解析大版本。
func probe(path string) (int, string) {
	out, err := exec.Command(path, "-version").CombinedOutput()
	if err != nil {
		return 0, ""
	}
	return parseVersion(string(out))
}

func parseVersion(s string) (int, string) {
	vendor := ""
	if i := strings.Index(s, "\""); i >= 0 {
		if j := strings.Index(s[i+1:], "\""); j > 0 {
			raw := s[i+1 : i+1+j]
			if strings.HasPrefix(raw, "1.") {
				raw = raw[2:]
			}
			if k := strings.IndexAny(raw, ".-+ _"); k > 0 {
				raw = raw[:k]
			}
			if n, err := strconv.Atoi(raw); err == nil {
				vendor = n2v(n)
				return n, vendor
			}
		}
	}
	return 0, firstLine(s)
}

// n2v 返回版本来源简述。
func n2v(n int) string {
	if n >= 21 {
		return "Java " + strconv.Itoa(n)
	}
	return "Java " + strconv.Itoa(n)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func dirNames(root string) []string {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

var _ = json.Marshal
