// Package doctor 做环境体检与崩溃日志分析。
package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"nexlauncher/config"
	"nexlauncher/java"
	"nexlauncher/version"
)

// Finding 是一条体检结论。
type Finding struct {
	Level   string `json:"level"` // ok | warn | error
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	Fix     string `json:"fix,omitempty"`
}

// Report 是完整体检结果。
type Report struct {
	OK       bool      `json:"ok"`
	Findings []Finding `json:"findings"`
	Sys      SysInfo   `json:"system"`
}

// SysInfo 是系统概览。
type SysInfo struct {
	GOOS       string `json:"os"`
	Arch       string `json:"arch"`
	CPUs       int    `json:"cpus"`
	MemTotalMB uint64 `json:"mem_total_mb"`
	MemAvailMB uint64 `json:"mem_avail_mb"`
	DiskFreeMB uint64 `json:"disk_free_mb"`
	Portable   bool   `json:"portable"`
	DataDir    string `json:"data_dir"`
}

// Check 运行全部体检项。
func Check(env *config.Env) *Report {
	r := &Report{OK: true, Sys: SysInfo{
		GOOS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(),
		Portable: env.Portable, DataDir: env.DataDir,
	}}
	r.Sys.MemTotalMB, r.Sys.MemAvailMB = memInfo()
	r.Sys.DiskFreeMB = diskFreeMB(env.DataDir)

	// 数据目录可写
	probe := filepath.Join(env.DataDir, ".write-test")
	if f, err := os.Create(probe); err != nil {
		r.add("error", "数据目录不可写", err.Error(), "检查磁盘权限或改用便携模式")
	} else {
		f.Close()
		_ = os.Remove(probe)
		r.add("ok", "数据目录可写", env.DataDir, "")
	}

	// 磁盘空间
	switch {
	case r.Sys.DiskFreeMB == 0:
		r.add("warn", "磁盘剩余空间未知", "无法读取盘符信息", "")
	case r.Sys.DiskFreeMB < 2048:
		r.add("warn", "磁盘空间偏紧", fmt.Sprintf("剩余 %d MB，安装新版本可能需要 1-2 GB", r.Sys.DiskFreeMB), "清理缓存 nexlauncher cache clean")
	default:
		r.add("ok", "磁盘空间充足", fmt.Sprintf("剩余 %.1f GB", float64(r.Sys.DiskFreeMB)/1024), "")
	}

	// Java
	rs := java.Detect(env)
	if len(rs) == 0 {
		r.add("warn", "未检测到 Java", "启动游戏时会自动下载运行时", "或执行 nexlauncher java ensure")
	} else {
		r.add("ok", "Java 可用", fmt.Sprintf("%d 个：%s", len(rs), rs[0].Path), "")
		if rs[0].Version < 17 {
			r.add("warn", "最高 Java 版本偏低", fmt.Sprintf("当前 %d，1.18+ 需要 Java 17/21", rs[0].Version), "安装 Java 21 或让启动器自动下载")
		}
	}

	// 已安装版本完整性
	local := version.Local(env)
	if len(local) == 0 {
		r.add("warn", "未安装任何版本", "用 install 命令或界面安装", "")
	}
	broken := 0
	for _, id := range local {
		if !version.Installed(env, id) {
			broken++
			r.add("error", "版本不完整", id+" 缺少 jar 或清单", "重新安装：nexlauncher install "+id)
		}
	}
	if len(local) > 0 && broken == 0 {
		r.add("ok", "已安装版本完整", fmt.Sprintf("%d 个版本校验通过", len(local)), "")
	}

	// assets 缓存
	if n, size := assetStats(env); n > 0 {
		r.add("ok", "资源缓存", fmt.Sprintf("%d 个对象，%.1f MB", n, float64(size)/1048576), "")
	}

	// 32 位系统风险
	if runtime.GOARCH == "386" {
		r.add("error", "32 位环境", "x86 无法分配足够内存运行新版本", "请改用 64 位系统")
	}
	sort.SliceStable(r.Findings, func(i, j int) bool { return rank(r.Findings[i].Level) < rank(r.Findings[j].Level) })
	for _, f := range r.Findings {
		if f.Level == "error" {
			r.OK = false
		}
	}
	return r
}

func (r *Report) add(level, title, detail, fix string) {
	r.Findings = append(r.Findings, Finding{Level: level, Title: title, Detail: detail, Fix: fix})
}

func rank(s string) int {
	switch s {
	case "error":
		return 0
	case "warn":
		return 1
	default:
		return 2
	}
}

func assetStats(env *config.Env) (int, int64) {
	root := filepath.Join(env.DataDir, "assets", "objects")
	var n int
	var size int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if st, e := d.Info(); e == nil {
			n++
			size += st.Size()
		}
		return nil
	})
	return n, size
}

// Crash 分析结果。
type Crash struct {
	Summary  string   `json:"summary"`
	Category string   `json:"category"`
	Causes   []string `json:"causes"`
	Fixes    []string `json:"fixes"`
	Stack    []string `json:"key_frames"`
	Mods     []string `json:"involved_mods,omitempty"`
}

type rule struct {
	re       *regexp.Regexp
	category string
	cause    string
	fix      string
}

var rules []rule

func init() {
	pat := func(s string) *regexp.Regexp { return regexp.MustCompile(s) }
	rules = []rule{
		{pat(`java\.lang\.OutOfMemoryError|OutOfMemoryError: Java heap`), "内存不足", "JVM 堆内存耗尽", "提高启动内存（建议 8.2+ 用 4096MB 起，大整合包 8192MB）"},
		{pat(`UnsupportedClassVersionError.*Unsupported class file major version (\d+)`), "Java 版本过低", "class 版本号高于当前 JRE 支持范围", "换用更新版本的 Java（21 支持 major 65）"},
		{pat(`ClassNotFoundException: (com\.mojang\.|net\.minecraft\.)`), "缺少游戏库", "版本 jar/库不完整或路径错误", "重新安装该版本"},
		{pat(`NoSuchMethodError|IncompatibleClassChangeError`), "模组版本不兼容", "某 Mod 编译时的 API 与当前不一致", "更新或移除报错相关 Mod"},
		{pat(`Found a duplicate mod|DuplicateModException|ModResolutionException`), "模组重复", "mods 目录存在同一模组的多个副本", "删除重复 jar，仅保留一个"},
		{pat(`Mod (\S+) requires (?:fabricloader|neoforge|forge) (\S+) or later`), "加载器版本过低", "某个 Mod 要求更高版本加载器", "升级 Fabric/NeoForge"},
		{pat(`requires \S+ (\d+) or later|dependency .+ requires version`), "缺少前置 Mod", "存在未满足的模组依赖", "按提示补装前置库 Mod"},
		{pat(`Could not resolve version conflict|Failed to resolve`), "依赖冲突", "多个 Mod 要求互不兼容的版本", "移除其一或换整合包"},
		{pat(`Couldn't create world|level\.dat.*(?:corrupt|Exception)`), "存档损坏", "level.dat 读取失败", "从启动器备份回滚该存档"},
		{pat(`GL_INVALID_OPERATION|OpenGL|lwjgl.*GL|GraphicsDriver`), "显卡/驱动", "OpenGL 初始化失败或驱动过旧", "更新显卡驱动；核显注意内存"},
		{pat(`WGL.*failed|lwjgl\.LWJGLException: (?:Could not|Pixel format)`), "显卡窗口创建失败", "无法创建 GL 上下文", "更新驱动，或检查远程桌面环境"},
		{pat(`No suitable (?:driver|pixel format) for requested configuration`), "无可用渲染配置", "显卡不支持请求的配置", "更新驱动或降低设置"},
		{pat(`java\.io\.FileNotFoundException.*(assets|libraries)`), "文件缺失", "被安全软件删除或未下载完整", "重新安装版本并恢复被隔离文件"},
		{pat(`Access is denied|Permission denied|拒绝访问`), "权限不足", "无权限写入游戏/数据目录", "把启动器放到有写权限的目录，或用便携模式"},
		{pat(`Too many open files`), "句柄耗尽", "打开文件数超限", "重启释放句柄，减少 Mod 数量"},
		{pat(`StackOverflowError`), "递归过深", "某 Mod 或数据包存在递归缺陷", "二分定位并禁用肇事 Mod"},
		{pat(`java\.lang\.ClassCastException|AbstractMethodError`), "API 不匹配", "模组与核心或其它模组冲突", "更新所有相关模组"},
		{pat(`Mixin apply failed|Mixin.*failed|target.*was not found`), "Mixin 注入失败", "Mod 的 Mixin 找不到目标（多为版本不匹配）", "更新/移除对应 Mod"},
		{pat(`Caused by: (?:java\.io\.)?IOException: (?:Pipe closed|连接中断)`), "网络/中断", "下载或验证中断", "确认网络后重试"},
		{pat(`net\.minecraft\.server|server\.properties`), "服务端", "服务端配置或加载问题", "检查 server.properties 与端口占用"},
		{pat(`java\.lang\.NoClassDefFoundError: (?:com|net|org)\.(\w+)`), "缺依赖", "某模组的依赖类未加载", "补装前置模组"},
	}
}

// Analyze 分析崩溃文本（crash-reports 或日志片段）。
func Analyze(text string) *Crash {
	c := &Crash{Category: "未知", Causes: []string{}, Fixes: []string{}, Stack: []string{}}
	lines := strings.Split(text, "\n")
	// 摘要：crash-report 头部 "Affected level" / 第一处 Exception
	for _, l := range lines {
		if m := regexp.MustCompile(`^---- .*crash report ----`).FindString(l); m != "" {
			continue
		}
		if re := regexp.MustCompile(`java\.[\w.]*Exception.*|java\.[\w.]*Error.*|net\.minecraft\..*Exception.*`).FindString(l); re != "" && c.Summary == "" {
			c.Summary = strings.TrimSpace(re)
			break
		}
	}
	if c.Summary == "" {
		// 取首个非空、含 Exception/Error 的行
		for _, l := range lines {
			if strings.Contains(l, "Exception") || strings.Contains(l, "Error") {
				c.Summary = strings.TrimSpace(l)
				break
			}
		}
	}
	for _, r := range rules {
		if r.re.MatchString(text) {
			c.Category = r.category
			if !contains(c.Causes, r.cause) {
				c.Causes = append(c.Causes, r.cause)
			}
			if !contains(c.Fixes, r.fix) {
				c.Fixes = append(c.Fixes, r.fix)
			}
		}
	}
	if len(c.Causes) == 0 {
		c.Causes = append(c.Causes, "未能匹配已知崩溃模式，需查看完整堆栈")
		c.Fixes = append(c.Fixes, "在 crash-reports 目录里找最新文件，把开头 40 行发给我进一步分析")
	}
	// 关键栈帧 + 涉及的模组
	modRe := regexp.MustCompile(`\(([a-zA-Z][\w._-]*?)\)\s*at\s|mod[.\s]?(\w+)`)
	frameRe := regexp.MustCompile(`^\s*at\s+\S+`)
	for _, l := range lines {
		if frameRe.MatchString(l) && len(c.Stack) < 12 {
			c.Stack = append(c.Stack, strings.TrimSpace(l))
		}
		if m := modRe.FindStringSubmatch(l); m != nil {
			for _, g := range m[1:] {
				if g != "" && len(c.Mods) < 6 && !contains(c.Mods, g) && !strings.Contains(g, ".") {
					c.Mods = append(c.Mods, g)
				}
			}
		}
	}
	return c
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// LatestCrash 返回实例最新的 crash-report 文本。
func LatestCrash(gameDir string) (string, string, error) {
	dir := filepath.Join(gameDir, "crash-reports")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", "", fmt.Errorf("没有崩溃报告目录：%s", dir)
	}
	var files []string
	var newest time.Time
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		if st, err := e.Info(); err == nil && st.ModTime().After(newest) {
			newest = st.ModTime()
			files = files[0:0]
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	if len(files) == 0 {
		return "", "", fmt.Errorf("没有发现崩溃报告")
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		return "", files[0], err
	}
	return string(b), files[0], nil
}
