// 新增功能的命令实现：整合包、存档备份回滚、服务端、环境体检、服务器 Ping。
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/doctor"
	"nexlauncher/java"
	"nexlauncher/mod"
	"nexlauncher/modpack"
	"nexlauncher/saves"
	"nexlauncher/server"
	"nexlauncher/task"
	"nexlauncher/version"
)

// wireLoaders 把 mod 包的加载器安装注册给 modpack，避免包间循环依赖。
func wireLoaders() {
	modpack.SetLoaderInstaller("fabric", mod.InstallFabric)
	modpack.SetLoaderInstaller("neoforge", func(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, mcID string) (string, error) {
		return mod.InstallNeoForge(ctx, env, c, tk, mcID, "")
	})
}

// ---- modpack ----

func cmdModpack(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	wireLoaders()
	sub := a.sub()
	if sub == "" {
		sub = "help"
	}
	c := client(env)
	switch sub {
	case "info", "read":
		src := absArg(a)
		if src == "" {
			return fmt.Errorf("请提供 .mrpack 文件路径")
		}
		idx, err := modpack.Read(src)
		if err != nil {
			return err
		}
		m := idx.Meta()
		if a.has("json") {
			return out(m)
		}
		fmt.Printf("整合包：%s\n作者：%s\nMinecraft：%s  加载器：%s %s\n模组文件：%d 个（跳过不支持客户端 %d）\n预计下载：%.0f MB\n建议安装为：%s\n",
			m.Name, orDash(m.Author), m.MCVersion, orNone(m.Loader), m.LoaderVer, m.FileCount, m.SkipCount, float64(m.TotalBytes)/1048576, m.VersionID)
		return nil
	case "import", "install":
		src := absArg(a)
		if src == "" {
			return fmt.Errorf("请提供 .mrpack 文件路径，例如：modpack import \"D:\\下载\\fabric 整合包.mrpack\" --wait")
		}
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("找不到文件：%s", src)
		}
		as := a.get("as")
		force := a.has("overwrite") || a.has("force")
		var meta *modpack.Meta
		t := tm.Start("modpack", "导入整合包 "+filepath.Base(src), func(t *task.Task) error {
			var e error
			meta, e = modpack.Import(ctx, env, c, t, src, as, force)
			return e
		})
		if err := orWait(t, a.has("wait")); err != nil {
			return err
		}
		if a.has("wait") && meta != nil {
			fmt.Printf("\n导入完成。启动：nexlauncher launch %s --dir %q\n", meta.VersionID, filepath.Join(env.DataDir, "games", meta.VersionID))
		}
		return nil
	case "export":
		name := a.get("name")
		ver := a.get("version")
		if ver == "" {
			if r := a.rest(); len(r) > 0 {
				ver = r[0]
			}
		}
		if err := version.ValidateID(ver); err != nil {
			return fmt.Errorf("请提供 --version <游戏ID>：%v", err)
		}
		inst := env.InstanceDir()
		if d := a.get("dir"); d != "" {
			inst = d
		}
		outPath := a.get("out")
		if outPath == "" {
			outPath = filepath.Join(env.DataDir, fmt.Sprintf("%s.mrpack", orDefault(name, "export")))
		}
		loader, loaderVer := detectLoader(env, ver)
		t := tm.Start("modpack-export", "导出整合包", func(t *task.Task) error {
			return modpack.Export(t, inst, outPath, orDefault(name, "NexLauncher 导出"), baseMC(env, ver), loader, loaderVer)
		})
		if err := orWait(t, true); err != nil {
			return err
		}
		if abs, e := filepath.Abs(outPath); e == nil {
			fmt.Println("已导出：", abs)
		}
		return nil
	default:
		fmt.Println(`整合包（.mrpack）命令：
  modpack info <文件.mrpack>          查看整合包信息（不下载）
  modpack import <文件> [--as 名称] [--overwrite] [--wait]   导入
  modpack export --version <ID> --name <名> [--dir 目录] [--out 路径]  导出`)
		return nil
	}
}

// detectLoader 从版本 ID 推断加载器类型。
func detectLoader(env *config.Env, id string) (string, string) {
	v, err := version.LoadVersion(filepath.Join(env.VersionDir(id), id+".json"))
	if err != nil || v.InheritsFrom == "" {
		return "", ""
	}
	lower := strings.ToLower(id)
	switch {
	case strings.Contains(lower, "fabric"):
		return "fabric", ""
	case strings.Contains(lower, "neoforge"):
		return "neoforge", ""
	case strings.Contains(lower, "forge"):
		return "forge", ""
	}
	return "", ""
}

// baseMC 返回继承版本对应的原版 ID。
func baseMC(env *config.Env, id string) string {
	v, err := version.LoadVersion(filepath.Join(env.VersionDir(id), id+".json"))
	if err == nil && v.InheritsFrom != "" {
		return v.InheritsFrom
	}
	return id
}

// ---- saves ----

func cmdSaves(env *config.Env, tm *task.Manager, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" {
		sub = "list"
	}
	gameDir := env.InstanceDir()
	if d := a.get("dir"); d != "" {
		gameDir = d
	}
	switch sub {
	case "list":
		list, err := saves.List(gameDir)
		if err != nil {
			return err
		}
		if a.has("json") {
			return out(list)
		}
		if len(list) == 0 {
			fmt.Println("该实例没有存档：", filepath.Join(gameDir, "saves"))
			return nil
		}
		fmt.Printf("存档（%s）\n\n", gameDir)
		for _, s := range list {
			hc := ""
			if s.HardCore {
				hc = " [硬核对]"
			}
			fmt.Printf("  %-26s %-10s %s%s\n", s.Name, s.SizeText, time.Unix(s.LastPlayed, 0).Format("2006-01-02 15:04"), hc)
		}
		return nil
	case "backup":
		w := a.rest()
		if len(w) == 0 {
			return fmt.Errorf("请指定存档名，例如：save backup 新世界 --note 打完末影龙")
		}
		b, err := saves.Create(env, gameDir, w[0], a.get("note"))
		if err != nil {
			return err
		}
		fmt.Printf("已备份：%s\n  ID %s\n  大小 %.1f MB\n  位置 %s\n", b.World, b.ID, float64(b.Bytes)/1048576, b.File)
		return nil
	case "restore":
		rest := a.rest()
		if len(rest) < 2 {
			return fmt.Errorf("用法：save restore <存档名> <快照ID> --yes")
		}
		if !a.has("yes") {
			fmt.Printf("将把存档「%s」回滚到快照 %s（回滚前会自动保存当前）。\n确认请加 --yes\n", rest[0], rest[1])
			return fmt.Errorf("未确认")
		}
		auto, err := saves.Restore(env, gameDir, rest[0], rest[1])
		if err != nil {
			return err
		}
		fmt.Printf("已回滚。回滚前的状态自动备份为快照：%s\n", orDash(auto))
		return nil
	case "backups", "snapshots":
		w := ""
		if r := a.rest(); len(r) > 0 {
			w = r[0]
		}
		bs, err := saves.Backups(env, gameDir, w)
		if err != nil {
			return err
		}
		if a.has("json") {
			return out(bs)
		}
		if len(bs) == 0 {
			fmt.Println("没有备份快照。用 save backup <存档名> 创建。")
			return nil
		}
		for _, b := range bs {
			fmt.Printf("  %-34s %-14s %.1f MB  %s\n", b.ID, b.World, float64(b.Bytes)/1048576, time.Unix(b.Created, 0).Format("2006-01-02 15:04"))
		}
		return nil
	case "delete":
		rest := a.rest()
		if len(rest) == 0 {
			return fmt.Errorf("请提供快照 ID")
		}
		if !a.has("yes") {
			return fmt.Errorf("删除快照不可恢复，请加 --yes 确认")
		}
		return saves.DeleteBackup(env, gameDir, rest[0])
	default:
		fmt.Println(`存档命令：
  save list [--dir 实例目录]              列出存档
  save backup <存档名> [--note 备注]      备份存档
  save backups [存档名]                   列出快照
  save restore <存档名> <快照ID> --yes    回滚（自动先存当前）
  save delete <快照ID> --yes              删除快照`)
		return nil
	}
}

// ---- server ----

func cmdServer(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	sub := a.sub()
	if sub == "" {
		sub = "list"
	}
	c := client(env)
	name := a.get("name")
	serversRoot := filepath.Join(env.DataDir, "servers")
	switch sub {
	case "install", "i":
		ver := a.get("version")
		if ver == "" {
			if r := a.rest(); len(r) > 0 {
				ver = r[0]
			}
		}
		if err := version.ValidateID(ver); err != nil {
			return fmt.Errorf("请提供有效版本 ID：%v", err)
		}
		if name == "" {
			name = ver
		}
		t := tm.Start("server", "安装服务端 "+ver, func(t *task.Task) error {
			_, e := server.InstallAndPrepare(ctx, env, c, t, ver, name, 2048)
			return e
		})
		if err := orWait(t, a.has("wait")); err != nil {
			return err
		}
		if a.has("wait") {
			fmt.Printf("服务端已就绪：%s\n先同意 EULA 再开服：\n  nexlauncher server accept --name %s --yes\n  nexlauncher server run --name %s\n",
				filepath.Join(serversRoot, name), name, name)
		}
		return nil
	case "list", "ls":
		ents, err := os.ReadDir(serversRoot)
		if err != nil || len(ents) == 0 {
			fmt.Println("尚未安装任何服务端。用 server install <版本ID>")
			return nil
		}
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(serversRoot, e.Name())
			state := "未同意EULA"
			if server.EULAReady(p) {
				state = "已同意EULA"
			}
			runnable := "缺 server.jar"
			if _, err := os.Stat(filepath.Join(p, "server.jar")); err == nil {
				runnable = "可运行"
			}
			fmt.Printf("  %-24s %-14s %s\n", e.Name(), state, runnable)
		}
		return nil
	case "accept", "eula":
		if name == "" {
			return fmt.Errorf("请提供 --name")
		}
		if !a.has("yes") {
			return fmt.Errorf("运行服务端代表你同意 Mojang EULA（见 server accept 输出的链接）。确认请加 --yes")
		}
		if err := server.AcceptEULA(filepath.Join(serversRoot, name)); err != nil {
			return err
		}
		fmt.Println("已同意 EULA。开服：nexlauncher server run --name", name)
		return nil
	case "run":
		if name == "" {
			return fmt.Errorf("请提供 --name")
		}
		dest := filepath.Join(serversRoot, name)
		jp := env.Config.JavaPath
		if jp == "" {
			jp = pickJava(env, 17)
			if jp == "" {
				return fmt.Errorf("未找到可用 Java，请先 java ensure")
			}
		}
		ram, _ := strconv.Atoi(defaultIf(a.get("ram"), "2048"))
		cmd, err := server.Run(ctx, jp, dest, ram, func(line string) { fmt.Println("│", line) })
		if err != nil {
			return err
		}
		fmt.Printf("服务端进程已启动（PID %d），Ctrl+C 结束。\n", cmd.Process.Pid)
		return cmd.Wait()
	case "delete", "rm":
		if name == "" {
			return fmt.Errorf("请提供 --name")
		}
		if !a.has("yes") {
			return fmt.Errorf("删除服务端目录不可恢复，请加 --yes")
		}
		return os.RemoveAll(filepath.Join(serversRoot, name))
	default:
		fmt.Println(`服务端命令：
  server install <版本ID> [--name 名] [--wait]   下载官方服务端
  server list                                    列出已装服务端
  server accept --name 名 --yes                  同意 EULA
  server run --name 名 [--ram 2048]              启动服务端（前台）
  server delete --name 名 --yes                  删除服务端`)
		return nil
	}
}

// ---- doctor ----

func cmdDoctor(env *config.Env, a *parsedArgs) error {
	sub := a.sub()
	if sub == "crash" || sub == "analyze" {
		gameDir := env.InstanceDir()
		if d := a.get("dir"); d != "" {
			gameDir = d
		}
		text, path, err := doctor.LatestCrash(gameDir)
		if err != nil {
			if f := a.get("file"); f != "" {
				b, e := os.ReadFile(f)
				if e != nil {
					return e
				}
				text, path = string(b), f
			} else {
				return err
			}
		}
		cr := doctor.Analyze(text)
		if a.has("json") {
			return out(cr)
		}
		fmt.Printf("崩溃报告：%s\n分类：%s\n摘要：%s\n", orDash(path), cr.Category, orDash(cr.Summary))
		fmt.Println("\n可能原因：")
		for i, s := range cr.Causes {
			fmt.Printf("  %d. %s\n", i+1, s)
		}
		fmt.Println("建议处理：")
		for i, s := range cr.Fixes {
			fmt.Printf("  %d. %s\n", i+1, s)
		}
		if len(cr.Mods) > 0 {
			fmt.Println("涉及模组：", strings.Join(cr.Mods, ", "))
		}
		if len(cr.Stack) > 0 {
			fmt.Println("\n关键堆栈：")
			for _, l := range cr.Stack[minInt(8, len(cr.Stack))] {
				fmt.Println("  ", l)
			}
		}
		return nil
	}
	rep := doctor.Check(env)
	if a.has("json") {
		return out(rep)
	}
	fmt.Printf("环境体检（%s/%s，%d 核，内存 %d/%d MB 可用，磁盘剩 %d MB）\n\n",
		rep.Sys.GOOS, rep.Sys.Arch, rep.Sys.CPUs, rep.Sys.MemAvailMB, rep.Sys.MemTotalMB, rep.Sys.DiskFreeMB)
	for _, f := range rep.Findings {
		icon := "✓"
		switch f.Level {
		case "warn":
			icon = "!"
		case "error":
			icon = "✗"
		}
		fmt.Printf("  %s %-14s %s\n", icon, f.Title, f.Detail)
		if f.Fix != "" {
			fmt.Printf("      → %s\n", f.Fix)
		}
	}
	if rep.OK {
		fmt.Println("\n体检通过，可以正常游玩。")
	} else {
		fmt.Println("\n存在问题，请按上面带 ✗/! 的建议处理。")
	}
	return nil
}

// ---- ping ----

func cmdPing(a *parsedArgs) error {
	target := a.get("server")
	if target == "" {
		if r := a.pos; len(r) > 0 {
			target = r[len(r)-1]
		}
	}
	if target == "" {
		return fmt.Errorf("请提供服务器地址，例如：ping mc.example.com:25565")
	}
	host, portStr, has := strings.Cut(target, ":")
	port := 25565
	if has {
		if n, err := strconv.Atoi(portStr); err == nil {
			port = n
		}
	}
	st, err := server.Ping(host, port, 6*time.Second)
	if err != nil {
		return err
	}
	if a.has("json") {
		return out(st)
	}
	if !st.Online {
		fmt.Printf("%s:%d  离线  (%s)\n", host, port, st.Error)
		return nil
	}
	fmt.Printf("%s:%d  在线  延迟 %dms  版本 %s  玩家 %d/%d\n", host, port, st.LatencyMs, st.Version, st.PlayersOn, st.PlayersMax)
	if st.MOTD != "" {
		fmt.Println("  MOTD:", st.MOTD)
	}
	return nil
}

// ---- 小工具 ----

func absArg(a *parsedArgs) string {
	src := a.get("file")
	if src == "" {
		src = a.get("path")
	}
	if src == "" {
		skip := map[string]bool{"modpack": true, "pack": true, "import": true, "install": true, "info": true, "read": true}
		for _, p := range a.pos {
			if !skip[strings.ToLower(p)] {
				src = p
				break
			}
		}
	}
	if src == "" {
		return ""
	}
	if abs, err := filepath.Abs(src); err == nil {
		return abs
	}
	return src
}

// pickJava 返回本机满足需求的 Java 路径。
func pickJava(env *config.Env, need int) string {
	if r := java.Pick(java.Detect(env), need); r != nil {
		return r.Path
	}
	return ""
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
func orNone(s string) string {
	if s == "" {
		return "无"
	}
	return s
}
func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
func defaultIf(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
