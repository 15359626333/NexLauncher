// NexLauncher —— 轻量高性能 Minecraft 启动器。
// 命令版入口：所有功能均可通过命令行完成；无参数启动时打开内置图形界面。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nexlauncher/auth"
	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/java"
	"nexlauncher/launch"
	"nexlauncher/mod"
	"nexlauncher/task"
	"nexlauncher/ui"
	"nexlauncher/version"
)

var (
	Version   = "1.0.0"
	BuildMode = "full" // full | net（由构建脚本注入）
	BuildDate = ""
)

func main() {
	env := config.Discover()
	tm := task.NewManager()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	args := os.Args[1:]
	if len(args) == 0 {
		if err := ui.Serve(ctx, env, tm, Version, BuildMode, true); err != nil {
			fatal(err)
		}
		return
	}
	a := parseArgs(args[1:])
	var err error
	switch args[0] {
	case "version", "v":
		err = cmdVersion(ctx, env, tm, a)
	case "install", "i":
		err = cmdInstall(ctx, env, tm, a)
	case "uninstall", "remove-version":
		err = cmdUninstall(env, a)
	case "java":
		err = cmdJava(ctx, env, tm, a)
	case "account", "acc":
		err = cmdAccount(ctx, env, a)
	case "mod":
		err = cmdMod(ctx, env, tm, a)
	case "loader":
		err = cmdLoader(ctx, env, tm, a)
	case "launch", "run", "l":
		err = cmdLaunch(ctx, env, tm, a)
	case "plan":
		err = cmdPlan(env, a)
	case "ui", "gui":
		err = ui.Serve(ctx, env, tm, Version, BuildMode, true)
	case "api":
		err = ui.Serve(ctx, env, tm, Version, BuildMode, false)
	case "settings":
		err = cmdSettings(env, a)
	case "paths":
		err = cmdPaths(env)
	case "task":
		err = cmdTask(tm, a)
	case "agent":
		err = cmdAgent(ctx, env, tm, a)
	case "modpack", "pack":
		err = cmdModpack(ctx, env, tm, a)
	case "save", "saves", "world":
		err = cmdSaves(env, tm, a)
	case "server", "srv":
		err = cmdServer(ctx, env, tm, a)
	case "doctor", "check", "diag":
		err = cmdDoctor(env, a)
	case "ping":
		err = cmdPing(a)
	case "version-info", "--version", "-V":
		fmt.Printf("NexLauncher %s (%s build, go %s, %s/%s)\n", Version, BuildMode, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误：", err)
	os.Exit(1)
}

func usage() {
	fmt.Print(`NexLauncher ` + Version + ` —— 轻量高性能 Minecraft 启动器（` + BuildMode + ` 版）

直接运行 exe（不带参数）即可打开图形界面。命令行用法：

  nexlauncher.exe <命令> [参数]

版本与安装
  version list [--all] [--json]          列出可安装版本
  version local                          列出本地已安装版本
  install <版本ID> [--wait]              安装版本（jar+库+资源，断点续传/sha1 校验）
  uninstall <版本ID>                     删除已安装版本

Java 运行时
  java list [--json]                     检测本机 Java
  java ensure [版本ID] [--wait]          确保 Java 就绪，缺失时下载官方运行时

账号
  account list                           列出账号
  account add <游戏名>                   添加离线账号
  account microsoft                      微软登录（设备码，无需浏览器窗口）
  account use <ID> | remove <ID>         切换 / 删除账号

模组
  mod search <关键词> [--loader fabric] [--limit 20]
  mod install <项目标识> --version <游戏ID> --loader <加载器>
  mod list                               列出实例模组
  mod toggle <文件名> --disable          启用/禁用模组
  loader fabric <游戏ID>                 安装 Fabric
  loader neoforge <游戏ID>               安装 NeoForge

启动
  launch <版本ID> [--server 地址] [--ram 8192] [--account ID] [--wait]
  plan <版本ID>                          仅打印启动命令（调试参数）

整合包
  modpack info <文件.mrpack>             查看整合包信息（不下载）
  modpack import <文件> [--as 名] [--overwrite] [--wait]   导入整合包
  modpack export --version <ID> --name <名>                导出为 .mrpack

存档
  save list | backup <存档名> | backups | restore <存档名> <快照ID> --yes

服务端
  server install <版本ID> [--name 名]    下载官方服务端
  server list | accept --name 名 --yes | run --name 名 | delete --name 名 --yes

诊断与联网
  doctor [--json]                        环境体检（内存/磁盘/Java/版本完整性）
  doctor crash [--file 路径]             分析崩溃报告，给出原因与修复建议
  ping <地址:端口>                       探测服务器状态（版本/延迟/人数/MOTD）

AI 接入
  agent new --name 名 --scopes read,install,launch [--days 30]   签发令牌
  agent list | show <ID> | revoke <ID> | scopes | serve | skill --id <ID>
  agent port <端口>                      设置 AI 接口端口（默认 38484）

界面与配置
  ui                                     打开图形界面
  settings [键] [值]                     查看/修改设置
  paths                                  显示数据目录
  task list | task get <ID>              查看后台任务

通用参数
  --wait        等待后台任务完成并显示进度条（默认立即返回）
  --json        以 JSON 输出，便于脚本处理
  --yes         危险操作（删除/回滚/同意EULA）的确认标志
`)
}

// ---- 参数解析 ----

type parsedArgs struct {
	pos   []string
	bools map[string]bool
	kv    map[string]string
}

func parseArgs(in []string) *parsedArgs {
	a := &parsedArgs{bools: map[string]bool{}, kv: map[string]string{}}
	isBool := map[string]bool{"wait": true, "json": true, "all": true, "disable": true, "fullscreen": true, "yes": true, "overwrite": true, "force": true, "show-token": true}
	short := map[string]string{"v": "version", "j": "json", "w": "wait", "h": "help"}
	for i := 0; i < len(in); i++ {
		s := in[i]
		switch {
		case strings.HasPrefix(s, "--"):
			name := strings.TrimPrefix(s, "--")
			if k, v, ok := strings.Cut(name, "="); ok {
				a.kv[k] = v
				continue
			}
			if isBool[name] {
				a.bools[name] = true
				continue
			}
			if i+1 < len(in) && !strings.HasPrefix(in[i+1], "-") {
				a.kv[name] = in[i+1]
				i++
				continue
			}
			a.bools[name] = true
		case len(s) > 1 && s[0] == '-':
			name := s[1:]
			if n, ok := short[name]; ok {
				name = n
			}
			if isBool[name] {
				a.bools[name] = true
				continue
			}
			if i+1 < len(in) && !strings.HasPrefix(in[i+1], "-") {
				a.kv[name] = in[i+1]
				i++
			}
		default:
			a.pos = append(a.pos, s)
		}
	}
	return a
}

func (a *parsedArgs) has(k string) bool  { return a.bools[k] }
func (a *parsedArgs) get(k string) string { return a.kv[k] }
func (a *parsedArgs) sub() string {
	if len(a.pos) == 0 {
		return ""
	}
	return a.pos[0]
}
func (a *parsedArgs) rest() []string { return a.pos[min(1, len(a.pos)):] }

func client(env *config.Env) *dl.Client { return dl.New(env.Config.MaxWorkers, env.Config.DownloadSource) }

// ---- 进度显示 ----

func waitFor(t *task.Task, quiet bool) error {
	if t == nil {
		return fmt.Errorf("任务未创建")
	}
	for {
		s := t.Snapshot()
		if !quiet {
			pct := 0.0
			if s.Total > 0 {
				pct = float64(s.Done) / float64(s.Total) * 100
			}
			fmt.Printf("\r%s %s  %d/%d 文件 %.1f%%   ", bar(pct), s.Title, s.FilesDone, s.Files, pct)
		}
		switch s.Status {
		case "done":
			if !quiet {
				fmt.Printf("\r%s %s  完成\n", bar(100), s.Title)
			}
			return nil
		case "error":
			if !quiet {
				fmt.Println()
			}
			for _, l := range tail(s.Log, 8) {
				fmt.Fprintln(os.Stderr, "  "+l)
			}
			return fmt.Errorf("%s", s.Error)
		}
		time.Sleep(350 * time.Millisecond)
	}
}

func orWait(t *task.Task, wait bool) error {
	if !wait {
		fmt.Printf("后台任务已启动：%s（ID %s）\n查看进度：nexlauncher task get %s\n", t.Title, t.ID, t.ID)
		return nil
	}
	return waitFor(t, false)
}

func bar(pct float64) string {
	n := int(pct / 100 * 22)
	n = max(0, min(22, n))
	return "[" + strings.Repeat("#", n) + strings.Repeat("·", 22-n) + "]"
}

func tail(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// ---- version ----

func cmdVersion(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" {
		sub = "local"
	}
	switch sub {
	case "local":
		list := version.Local(env)
		if a.has("json") {
			return out(list)
		}
		if len(list) == 0 {
			fmt.Println("本地暂无已安装版本。执行：install <版本ID>")
			return nil
		}
		for _, id := range list {
			note := ""
			if v, err := version.LoadVersion(filepath.Join(env.VersionDir(id), id+".json")); err == nil {
				note = " (" + v.Type + ")"
				if v.InheritsFrom != "" {
					note += " 继承自 " + v.InheritsFrom
				}
			}
			fmt.Printf("  ✓ %s%s\n", id, note)
		}
		return nil
	case "list":
		var list []version.View
		var err error
		if a.has("wait") {
			list, err = version.List(ctx, client(env), env)
		} else {
			t := tm.Start("list", "获取版本列表", func(t *task.Task) error {
				var e error
				list, e = version.List(ctx, client(env), env)
				return e
			})
			err = waitFor(t, true)
		}
		if err != nil {
			return err
		}
		if a.has("json") {
			return out(list)
		}
		shown, total := 0, 0
		for _, v := range list {
			if !a.has("all") && v.Type != "release" {
				continue
			}
			total++
			if shown >= 50 {
				continue
			}
			flag := ""
			if v.Installed {
				flag = "  ✓已安装"
			}
			rt := v.ReleaseTime
			if len(rt) > 10 {
				rt = rt[:10]
			}
			fmt.Printf("  %-16s %-10s %s%s\n", v.ID, v.Type, rt, flag)
			shown++
		}
		fmt.Printf("\n共 %d 个版本。安装：nexlauncher install <ID> --wait\n", total)
		if !a.has("all") {
			fmt.Println("（默认仅显示正式版，加 --all 含快照与历史版本）")
		}
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（可用：list / local）", sub)
	}
}

// ---- install / uninstall ----

func cmdInstall(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	id := firstID(a)
	if id == "" {
		return fmt.Errorf("请指定版本 ID，例如：install 1.21.4 --wait")
	}
	t := tm.Start("install", "安装 Minecraft "+id, func(t *task.Task) error {
		return version.Install(ctx, env, client(env), t, id)
	})
	if err := orWait(t, a.has("wait")); err != nil {
		return err
	}
	if a.has("wait") {
		fmt.Printf("Minecraft %s 已就绪。启动：nexlauncher launch %s\n", id, id)
	}
	return nil
}

func firstID(a *parsedArgs) string {
	for _, p := range a.pos {
		if !strings.EqualFold(p, "install") && !strings.EqualFold(p, "i") {
			return p
		}
	}
	return ""
}

func cmdUninstall(env *config.Env, a *parsedArgs) error {
	id := ""
	for _, p := range a.pos {
		if !strings.EqualFold(p, "uninstall") && !strings.EqualFold(p, "remove-version") {
			id = p
			break
		}
	}
	if err := version.ValidateID(id); err != nil {
		return err
	}
	dir := env.VersionDir(id)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("版本 %s 未安装", id)
	}
	size := dirSize(dir)
	if !a.has("yes") && !a.has("y") {
		fmt.Printf("将删除 %s（释放 %s）\n确认请加 --yes\n", dir, human(size))
		return fmt.Errorf("未确认删除")
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	fmt.Printf("已删除版本 %s，释放 %s\n", id, human(size))
	return nil
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if st, e := d.Info(); e == nil {
			total += st.Size()
		}
		return nil
	})
	return total
}

func human(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	default:
		return fmt.Sprintf("%.0f KB", float64(b)/1024)
	}
}

// human2 输出千分位整数。
func human2(n int64) string {
	s := strconv.FormatInt(n, 10)
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	out = append([]string{s}, out...)
	return strings.Join(out, ",")
}

// ---- java ----

func cmdJava(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" || sub == "list" {
		rs := java.Detect(env)
		if a.has("json") {
			return out(rs)
		}
		if len(rs) == 0 {
			fmt.Println("未检测到 Java。启动时会自动下载官方运行时，也可先执行：java ensure")
			return nil
		}
		for _, r := range rs {
			fmt.Printf("  Java %-3d  %s\n", r.Version, r.Path)
		}
		fmt.Printf("\n共 %d 个可用 Java。\n", len(rs))
		return nil
	}
	if sub == "ensure" {
		need := 21
		if id := a.rest(); len(id) > 0 {
			if v, err := version.LoadVersion(filepath.Join(env.VersionDir(id[0]), id[0]+".json")); err == nil {
				need = javaComponentVersion(v.JavaVersion.Component)
			}
		}
		t := tm.Start("java", "准备 Java "+strconv.Itoa(need), func(t *task.Task) error {
			_, e := java.Ensure(ctx, env, client(env), t, need)
			return e
		})
		return orWait(t, true)
	}
	return fmt.Errorf("未知子命令 %q（可用：list / ensure）", sub)
}

func javaComponentVersion(comp string) int {
	switch comp {
	case "java-runtime-gamma", "java-runtime-omega":
		return 21
	case "java-runtime-delta":
		return 17
	case "java-runtime-beta":
		return 16
	case "java-runtime-alpha":
		return 8
	}
	return 21
}

// ---- account ----

func cmdAccount(ctx context.Context, env *config.Env, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" {
		sub = "list"
	}
	switch sub {
	case "list":
		if len(env.Config.Accounts) == 0 {
			fmt.Println("尚无账号：account microsoft 或 account add <游戏名>")
			return nil
		}
		for _, acc := range env.Config.Accounts {
			cur := ""
			if acc.ID == env.Config.CurrentAccount {
				cur = "  ← 当前"
			}
			st := "可用"
			if acc.Type == "microsoft" && !acc.Valid() {
				st = "令牌过期"
			}
			fmt.Printf("  %-14s %-10s %-14s [%s]%s\n", acc.ID, acc.Type, acc.Name, st, cur)
		}
		return nil
	case "add":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供游戏名，例如：account add Steve")
		}
		acc, err := auth.Offline(rest[0])
		if err != nil {
			return err
		}
		env.Config.Accounts = append(env.Config.Accounts, *acc)
		if env.Config.CurrentAccount == "" {
			env.Config.CurrentAccount = acc.ID
		}
		if err := env.Save(); err != nil {
			return err
		}
		fmt.Printf("已添加离线账号 %s（ID %s，UUID %s）\n", acc.Name, acc.ID, acc.UUID)
		return nil
	case "microsoft":
		fmt.Println("正在申请设备码…")
		d, err := auth.BeginDevice(ctx, env.Config.MicrosoftClientID)
		if err != nil {
			return err
		}
		fmt.Printf("\n在任意设备的浏览器打开：%s\n输入一次性代码：%s\n\n", d.VerificationURI, d.UserCode)
		fmt.Println("等待授权（不要关闭本窗口，约 15 分钟有效）…")
		acc, err := d.Wait(ctx)
		if err != nil {
			return err
		}
		env.Config.Accounts = append(env.Config.Accounts, *acc)
		env.Config.CurrentAccount = acc.ID
		if err := env.Save(); err != nil {
			return err
		}
		fmt.Printf("登录成功：%s（ID %s）\n", acc.Name, acc.ID)
		return nil
	case "use":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供账号 ID")
		}
		for _, acc := range env.Config.Accounts {
			if acc.ID == rest[0] {
				env.Config.CurrentAccount = acc.ID
				if err := env.Save(); err != nil {
					return err
				}
				fmt.Printf("当前账号：%s\n", acc.Name)
				return nil
			}
		}
		return fmt.Errorf("找不到账号 %s", rest[0])
	case "remove":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供账号 ID")
		}
		var keep []config.Account
		found := false
		for _, acc := range env.Config.Accounts {
			if acc.ID == rest[0] {
				found = true
				continue
			}
			keep = append(keep, acc)
		}
		if !found {
			return fmt.Errorf("找不到账号 %s", rest[0])
		}
		env.Config.Accounts = keep
		if env.Config.CurrentAccount == rest[0] {
			env.Config.CurrentAccount = ""
		}
		if err := env.Save(); err != nil {
			return err
		}
		fmt.Println("已删除账号", rest[0])
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（可用：list / add / microsoft / use / remove）", sub)
	}
}

// ---- mod ----

func cmdMod(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" {
		sub = "list"
	}
	c := client(env)
	switch sub {
	case "search":
		q := strings.Join(a.rest(), " ")
		loader := a.get("loader")
		limit := 20
		if n, err := strconv.Atoi(a.get("limit")); err == nil && n > 0 {
			limit = n
		}
		hits, err := mod.Search(ctx, c, q, "mod", splitCSV(loader), limit)
		if err != nil {
			return err
		}
		if a.has("json") {
			return out(hits)
		}
		if len(hits) == 0 {
			fmt.Println("没有匹配结果。")
			return nil
		}
		fmt.Printf("找到 %d 个结果。安装：mod install <标识> --version <游戏ID> --loader <加载器>\n\n", len(hits))
		for _, h := range hits {
			fmt.Printf("  %-26s %s 下载\n", h.Slug, human2(h.Downloads))
			fmt.Printf("  %-26s %s\n\n", "", trunc(h.Description, 72))
		}
		return nil
	case "install":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供项目标识，例如：mod install sodium --version 1.21.4 --loader fabric")
		}
		proj := rest[0]
		files, err := mod.LatestFiles(ctx, c, proj, a.get("version"), a.get("loader"))
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return fmt.Errorf("%s 没有适配 %s / %s 的文件", proj, a.get("version"), a.get("loader"))
		}
		pick := files[0]
		t := tm.Start("mod-install", "下载模组 "+pick.Filename, func(t *task.Task) error {
			_, e := mod.Install(ctx, env, c, t, pick)
			return e
		})
		if err := orWait(t, true); err != nil {
			return err
		}
		fmt.Printf("已安装模组：%s（共 %d 个可选文件，已取最新）\n", pick.Filename, len(files))
		return nil
	case "list":
		list := mod.Installed(env)
		if a.has("json") {
			return out(list)
		}
		if len(list) == 0 {
			fmt.Println("实例 mods 目录为空。")
			return nil
		}
		for _, m := range list {
			st := "启用"
			if b, _ := m["disabled"].(bool); b {
				st = "禁用"
			}
			size, _ := m["size"].(int64)
			fmt.Printf("  [%s] %-48s %7.1f KB\n", st, m["name"], float64(size)/1024)
		}
		return nil
	case "toggle":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供模组文件名")
		}
		if err := mod.Toggle(env, rest[0], a.has("disable")); err != nil {
			return err
		}
		fmt.Println("已切换", rest[0])
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（可用：search / install / list / toggle）", sub)
	}
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdLoader(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	rest := a.pos
	if len(rest) < 2 {
		return fmt.Errorf("用法：loader <fabric|neoforge> <游戏版本ID>")
	}
	kind, mcID := rest[0], rest[1]
	c := client(env)
	var newID string
	t := tm.Start("loader", "安装 "+kind+" for "+mcID, func(t *task.Task) error {
		var e error
		switch kind {
		case "fabric":
			newID, e = mod.InstallFabric(ctx, env, c, t, mcID)
		case "neoforge":
			newID, e = mod.InstallNeoForge(ctx, env, c, t, mcID, a.get("build"))
		default:
			return fmt.Errorf("暂不支持 %q，可用：fabric / neoforge", kind)
		}
		return e
	})
	if err := orWait(t, true); err != nil {
		return err
	}
	if newID != "" {
		fmt.Printf("加载器版本已创建：%s\n启动：nexlauncher launch %s\n", newID, newID)
	}
	return nil
}

// ---- launch ----

func cmdLaunch(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	opt, err := parseLaunch(env, a)
	if err != nil {
		return err
	}
	c := client(env)
	need := 21
	if v, err := version.LoadVersion(filepath.Join(env.VersionDir(opt.VersionID), opt.VersionID+".json")); err == nil {
		need = javaComponentVersion(v.JavaVersion.Component)
	}
	var jp string
	if err := waitFor(tm.Start("pre", "准备运行环境", func(t *task.Task) error {
		var e error
		jp, e = java.Ensure(ctx, env, c, t, need)
		return e
	}), true); err != nil {
		return err
	}
	plan, err := launch.Build(env, jp, opt)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(opt.GameDir, 0o755); err != nil {
		return err
	}
	_ = version.EnsureProfiles(env)
	fmt.Printf("启动 Minecraft %s｜%d MB｜账号 %s\n", opt.VersionID, opt.RAM, opt.Username)
	logPath := filepath.Join(env.Logs, time.Now().Format("200601-150405")+".log")
	lf, _ := os.Create(logPath)
	defer func() {
		if lf != nil {
			_ = lf.Close()
		}
	}()
	cmd, err := plan.Run(ctx, func(line string) {
		if lf != nil {
			_, _ = lf.WriteString(line + "\n")
		}
		fmt.Println("│", line)
	})
	if err != nil {
		return err
	}
	if !a.has("wait") {
		fmt.Printf("游戏进程已启动（PID %d）。日志：%s\n", cmd.Process.Pid, logPath)
		return nil
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("游戏退出：%v（日志 %s）", err, logPath)
	}
	return nil
}

func cmdPlan(env *config.Env, a *parsedArgs) error {
	opt, err := parseLaunch(env, a)
	if err != nil {
		return err
	}
	jp := env.Config.JavaPath
	if jp == "" {
		if r := java.Pick(java.Detect(env), 21); r != nil {
			jp = r.Path
		} else {
			return fmt.Errorf("未找到可用 Java，请先执行：java ensure")
		}
	}
	plan, err := launch.Build(env, jp, opt)
	if err != nil {
		return err
	}
	fmt.Println(plan.String())
	fmt.Printf("\n主类 %s\n工作目录 %s\nnative %s\n类路径条目 %d\n", plan.Main, plan.WorkDir, plan.Native, len(plan.CP))
	return nil
}

func parseLaunch(env *config.Env, a *parsedArgs) (launch.Options, error) {
	opt := launch.Options{RAM: env.Config.DefaultRAM, GameDir: env.InstanceDir()}
	if a.get("version") != "" {
		opt.VersionID = a.get("version")
	}
	for _, p := range a.pos {
		if !strings.EqualFold(p, "launch") && !strings.EqualFold(p, "run") && !strings.EqualFold(p, "l") && !strings.EqualFold(p, "plan") {
			opt.VersionID = p
			break
		}
	}
	if opt.VersionID == "" {
		return opt, fmt.Errorf("请指定版本 ID")
	}
	if n, err := strconv.Atoi(a.get("ram")); err == nil && n >= 256 {
		opt.RAM = n
	}
	if d := a.get("dir"); d != "" {
		opt.GameDir = d
	}
	if s := a.get("server"); s != "" {
		opt.Server, opt.QuickPlay = s, true
	}
	opt.Fullscreen = a.has("fullscreen")
	acc := pickAccount(env, a.get("account"))
	if acc == nil {
		return opt, fmt.Errorf("尚未添加账号。执行：account add <游戏名> 或 account microsoft")
	}
	opt.Username, opt.UUID, opt.Token = acc.Name, acc.UUID, acc.Token
	if acc.Type == "offline" {
		opt.Token = "0"
	}
	return opt, nil
}

func pickAccount(env *config.Env, id string) *config.Account {
	if len(env.Config.Accounts) == 0 {
		return nil
	}
	want := id
	if want == "" {
		want = env.Config.CurrentAccount
	}
	for i := range env.Config.Accounts {
		if env.Config.Accounts[i].ID == want {
			return &env.Config.Accounts[i]
		}
	}
	return &env.Config.Accounts[0]
}

// ---- 杂项 ----

func cmdSettings(env *config.Env, a *parsedArgs) error {
	if len(a.pos) == 0 {
		b, _ := json.MarshalIndent(env.Config, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	key := a.pos[0]
	if len(a.pos) == 1 {
		b, _ := json.Marshal(env.Config)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		v, ok := m[key]
		if !ok {
			return fmt.Errorf("没有设置项 %q", key)
		}
		fmt.Printf("%v\n", v)
		return nil
	}
	return setSetting(env, key, a.pos[1])
}

func setSetting(env *config.Env, key, val string) error {
	b, _ := json.Marshal(env.Config)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if _, ok := m[key]; !ok {
		return fmt.Errorf("没有设置项 %q（可用 settings 查看列表）", key)
	}
	m[key] = cast(val)
	nb, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(env.DataDir, "settings.json"), nb, 0o644); err != nil {
		return err
	}
	env.Config = env.Load()
	fmt.Printf("%s = %v\n", key, m[key])
	return nil
}

func cast(s string) any {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	return s
}

func cmdPaths(env *config.Env) error {
	mode := "标准（系统配置目录）"
	if env.Portable {
		mode = "便携（exe 同目录）"
	}
	fmt.Printf("运行模式：%s\n数据目录：%s\n版本目录：%s\n默认实例：%s\n日志目录：%s\n构建：%s 版\n",
		mode, env.DataDir, env.Versions, env.InstanceDir(), env.Logs, BuildMode)
	return nil
}

func cmdTask(tm *task.Manager, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" {
		sub = "list"
	}
	switch sub {
	case "list":
		list := tm.List()
		if len(list) == 0 {
			fmt.Println("当前进程没有后台任务（每次命令运行是独立进程，任务不跨进程）。")
			return nil
		}
		for _, t := range list {
			fmt.Printf("  %-14s %-8s %-28s %d/%d 文件\n", t.ID, t.Status, t.Title, t.FilesDone, t.Files)
		}
		return nil
	case "get":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供任务 ID")
		}
		t, ok := tm.Get(rest[0])
		if !ok {
			return fmt.Errorf("找不到任务 %s", rest[0])
		}
		return out(t)
	default:
		return fmt.Errorf("未知子命令 %q（可用：list / get）", sub)
	}
}

func out(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
