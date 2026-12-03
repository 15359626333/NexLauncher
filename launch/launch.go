// Package launch 负责组装 JVM/游戏参数并拉起 Minecraft 进程。
package launch

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/version"
)

// Options 是一次启动的参数。
type Options struct {
	VersionID   string
	Username    string
	UUID        string
	Token       string
	GameDir     string
	RAM         int
	QuickPlay   bool
	Server      string
	Fullscreen  bool

	// 以下由 Build 依据版本清单填充
	AssetsIndex string
	VersionType string
	NativeDir   string
}

// Plan 是组装完成、可直接执行的启动计划。
type Plan struct {
	JavaPath string   `json:"java"`
	Args     []string `json:"args"`
	CP       []string `json:"classpath"`
	Native   string   `json:"native_dir"`
	WorkDir  string   `json:"work_dir"`
	Main     string   `json:"main_class"`
	Version  string   `json:"version"`
	Env      []string `json:"env"`
}

// Build 读取版本清单，生成完整启动计划。
func Build(env *config.Env, javaPath string, o Options) (*Plan, error) {
	if err := version.ValidateID(o.VersionID); err != nil {
		return nil, err
	}
	dir := env.VersionDir(o.VersionID)
	v, err := version.LoadVersion(filepath.Join(dir, o.VersionID+".json"))
	if err != nil {
		return nil, err
	}
	if v.MainClass == "" {
		return nil, fmt.Errorf("版本清单缺少 mainClass，可能安装不完整")
	}
	if o.GameDir == "" {
		o.GameDir = env.InstanceDir()
	}
	if o.RAM <= 0 {
		o.RAM = env.Config.DefaultRAM
	}
	o.AssetsIndex = v.Assets
	o.VersionType = v.Type

	jarName := o.VersionID + ".jar"
	if v.Jar != "" {
		jarName = v.Jar + ".jar"
	}
	jar := filepath.Join(dir, jarName)
	if !exists(jar) {
		return nil, fmt.Errorf("缺少 %s，请重新安装该版本", jarName)
	}
	cp := []string{jar}
	nativeDir := filepath.Join(dir, "natives-"+sanitize(o.VersionID))
	_ = os.MkdirAll(nativeDir, 0o755)
	o.NativeDir = nativeDir

	for _, l := range v.Libraries {
		if !l.Applies(osName()) {
			continue
		}
		p := libJar(env, l)
		if p == "" {
			continue
		}
		if n := l.NativeName(); n != "" {
			if err := dl.ExtractZip(nil, nativeDir, p, nativeExclude(l)); err != nil {
				return nil, fmt.Errorf("解包 native %s 失败：%w", n, err)
			}
			continue
		}
		cp = append(cp, p)
	}
	if len(cp) < 2 {
		return nil, fmt.Errorf("类路径中只有游戏 jar，库文件可能未下载完成")
	}

	args := jvmArgs(env, v, o, cp, nativeDir)
	args = append(args, v.MainClass)
	args = append(args, gameArgs(v, o, cp)...)

	return &Plan{
		JavaPath: javaPath, Args: args, CP: cp, Native: nativeDir,
		WorkDir: o.GameDir, Main: v.MainClass, Version: o.VersionID,
		Env: os.Environ(),
	}, nil
}

func nativeExclude(l version.Library) []string {
	if l.NativeExtract != nil {
		return l.NativeExtract.Exclude
	}
	return nil
}

func jvmArgs(env *config.Env, v *version.Version, o Options, cp []string, native string) []string {
	out := []string{
		fmt.Sprintf("-Xmx%dm", o.RAM),
		fmt.Sprintf("-Xms%dm", min(o.RAM, 512)),
		"-Djava.library.path=" + native,
		"-Dlog4j2.formatMsgNoLookups=true",
		"-Dminecraft.launcher.brand=NexLauncher",
		"-Dminecraft.launcher.version=1.0.0",
	}
	if osName() == "osx" {
		out = append(out, "-Xdock:name=Minecraft")
	} else {
		out = append(out,
			"-Dfml.ignoreInvalidMinecraftCertificates=true",
			"-Dfml.ignorePatchDiscrepancies=true")
	}
	if env.Config.ExtraJvmArgs != "" {
		out = append(out, strings.Fields(env.Config.ExtraJvmArgs)...)
	}
	if o.Fullscreen {
		out = append(out, "-Dfullscreen=true")
	}

	if v.Arguments != nil && len(v.Arguments.Jvm) > 0 {
		for _, raw := range v.Arguments.Jvm {
			for _, s := range flatten(raw) {
				if s == "${classpath}" || s == "$classpath" {
					out = append(out, "-cp", strings.Join(cp, listSep()))
					continue
				}
				out = append(out, expand(s, o, cp))
			}
		}
		return dedupProps(out)
	}
	out = append(out, "-cp", strings.Join(cp, listSep()))
	return out
}

func gameArgs(v *version.Version, o Options, cp []string) []string {
	var out []string
	if v.Arguments != nil && len(v.Arguments.Game) > 0 {
		for _, raw := range v.Arguments.Game {
			for _, s := range flatten(raw) {
				out = append(out, expand(s, o, cp))
			}
		}
	} else {
		for _, a := range strings.Fields(v.MinecraftArguments) {
			out = append(out, expand(a, o, cp))
		}
	}
	if o.QuickPlay && o.Server != "" {
		out = append(out, "--quickPlayMultiplayer", o.Server)
	}
	return out
}

// flatten 把 "a" / ["a","b"] / {"value": ...} 统一成字符串列表，并跳过带规则未命中的项。
func flatten(raw any) []string {
	switch t := raw.(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			out = append(out, flatten(x)...)
		}
		return out
	case map[string]any:
		if rules, ok := t["rules"].([]any); ok && !rulesAllow(rules) {
			return nil
		}
		if s, ok := t["value"].(string); ok {
			return []string{s}
		}
		return flatten(t["value"])
	}
	return nil
}

// rulesAllow 判断参数规则在当前系统下是否允许。
func rulesAllow(rules []any) bool {
	allowed := false
	for _, r := range rules {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		action, _ := m["action"].(string)
		if !osMatched(m) {
			continue
		}
		switch action {
		case "allow":
			allowed = true
		case "disallow":
			return false
		}
	}
	return allowed
}

func osMatched(m map[string]any) bool {
	o, ok := m["os"].(map[string]any)
	if !ok {
		return true
	}
	name, _ := o["name"].(string)
	return name == "" || name == osName()
}

func expand(s string, o Options, cp []string) string {
	return strings.NewReplacer(
		"${auth_player_name}", o.Username,
		"${version_name}", o.VersionID,
		"${game_directory}", o.GameDir,
		"${game_assets}", assetsRoot(o.GameDir),
		"${assets_root}", assetsRoot(o.GameDir),
		"${assets_index_name}", o.AssetsIndex,
		"${auth_uuid}", o.UUID,
		"${auth_access_token}", o.Token,
		"${clientid}", o.UUID,
		"${auth_xuid}", "0",
		"${user_type}", "msa",
		"${version_type}", o.VersionType,
		"${user_properties}", "{}",
		"${resolution_width}", "854",
		"${resolution_height}", "480",
		"${launcher_name}", "NexLauncher",
		"${launcher_version}", "1.0.0",
		"${natives_directory}", o.NativeDir,
		"${classpath_separator}", listSep(),
		"${classpath}", strings.Join(cp, listSep()),
		"${library_directory}", filepath.Dir(assetsRoot(o.GameDir)),
	).Replace(s)
}

func assetsRoot(gameDir string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(gameDir)), "assets")
}

func libJar(env *config.Env, l version.Library) string {
	rel := version.LibPath(l.Name)
	if n := l.NativeName(); n != "" {
		rel = version.NativePath(l.Name, n)
	}
	if rel == "" {
		return ""
	}
	p := filepath.Join(env.DataDir, "libraries", filepath.FromSlash(rel))
	if exists(p) {
		return p
	}
	if l.Download != nil && l.Download.Path != "" {
		p2 := filepath.Join(env.DataDir, "libraries", filepath.FromSlash(l.Download.Path))
		if exists(p2) {
			return p2
		}
	}
	return ""
}

// dedupProps 让重复的 -D/-X 参数以最后一次为准。
func dedupProps(in []string) []string {
	var out []string
	for _, s := range in {
		if !strings.HasPrefix(s, "-D") && !strings.HasPrefix(s, "-X") {
			out = append(out, s)
			continue
		}
		key := s
		if i := strings.IndexByte(s, '='); i > 0 {
			key = s[:i]
		}
		replaced := false
		for i := len(out) - 1; i >= 0; i-- {
			k := out[i]
			if j := strings.IndexByte(k, '='); j > 0 {
				k = k[:j]
			}
			if k == key {
				out[i] = s
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, s)
		}
	}
	return out
}

func listSep() string {
	if runtime.GOOS == "windows" {
		return ";"
	}
	return ":"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func exists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func osName() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "osx"
	}
	return "linux"
}

func sanitize(s string) string {
	return strings.NewReplacer(" ", "_", "/", "_", `\`, "_", ":", "_").Replace(s)
}

// String 输出完整命令行，便于排查参数问题。
func (p *Plan) String() string {
	var b bytes.Buffer
	b.WriteString(quote(p.JavaPath))
	for _, a := range p.Args {
		b.WriteByte(' ')
		b.WriteString(quote(a))
	}
	return b.String()
}

func quote(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, ` "'`) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// Run 启动游戏进程；onLine 接收游戏日志行。
func (p *Plan) Run(ctx context.Context, onLine func(string)) (*exec.Cmd, error) {
	if !exists(p.JavaPath) {
		return nil, fmt.Errorf("Java 不可用：%s", p.JavaPath)
	}
	if err := os.MkdirAll(p.WorkDir, 0o755); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, p.JavaPath, p.Args...)
	cmd.Dir = p.WorkDir
	cmd.Env = p.Env
	if onLine != nil {
		cmd.Stdout = &lineWriter{fn: onLine}
		cmd.Stderr = cmd.Stdout
	} else {
		var b bytes.Buffer
		cmd.Stdout = &b
		cmd.Stderr = &b
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动进程失败：%w", err)
	}
	return cmd, nil
}

type lineWriter struct{ fn func(string) }

func (w *lineWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line = strings.TrimSpace(stripANSI(line)); line != "" && w.fn != nil {
			w.fn(line)
		}
	}
	return len(p), nil
}

func stripANSI(s string) string {
	for strings.Contains(s, "\x1b[") {
		i := strings.Index(s, "\x1b[")
		j := i + 2
		for j < len(s) && (s[j] == ';' || (s[j] >= '0' && s[j] <= '9')) {
			j++
		}
		if j < len(s) {
			j++
		}
		s = s[:i] + s[j:]
	}
	return s
}
