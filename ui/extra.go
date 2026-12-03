//go:build full

// 界面侧的新功能端点：整合包、存档、服务端、体检、Ping。
// 与 /agent/*（需令牌）分离，/api/* 仅供本机内置界面调用。

package ui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/doctor"
	"nexlauncher/java"
	"nexlauncher/mod"
	"nexlauncher/modpack"
	"nexlauncher/saves"
	mcserver "nexlauncher/server"
	"nexlauncher/task"
	"nexlauncher/version"
)

// uiServer 记录界面启动的服务端进程。
type uiServer struct {
	cmd  *exec.Cmd
	pid  int
	done bool
	mu   sync.Mutex
}

var (
	srvMu    sync.Mutex
	srvTable = map[string]*uiServer{}
)

// mountExtra 注册界面侧新功能路由。
func (s *server) mountExtra(m *http.ServeMux) {
	w := s.wrap
	m.HandleFunc("/api/modpack/info", w(s.apiModpackInfo))
	m.HandleFunc("/api/modpack/import", w(s.apiModpackImport))
	m.HandleFunc("/api/modpack/export", w(s.apiModpackExport))
	m.HandleFunc("/api/saves", w(s.apiSaves))
	m.HandleFunc("/api/saves/backup", w(s.apiSaveBackup))
	m.HandleFunc("/api/saves/backups", w(s.apiSaveBackups))
	m.HandleFunc("/api/saves/restore", w(s.apiSaveRestore))
	m.HandleFunc("/api/saves/delete", w(s.apiSaveDelete))
	m.HandleFunc("/api/servers", w(s.apiServers))
	m.HandleFunc("/api/server/install", w(s.apiServerInstall))
	m.HandleFunc("/api/server/accept", w(s.apiServerAccept))
	m.HandleFunc("/api/server/run", w(s.apiServerRun))
	m.HandleFunc("/api/server/stop", w(s.apiServerStop))
	m.HandleFunc("/api/server/delete", w(s.apiServerDelete))
	m.HandleFunc("/api/doctor", w(s.apiDoctor))
	m.HandleFunc("/api/doctor/crash", w(s.apiCrash))
	m.HandleFunc("/api/ping", w(s.apiPing))
}

// wireLoaders 注册整合包所需的加载器安装实现。
func (s *server) wireLoaders() {
	modpack.SetLoaderInstaller("fabric", mod.InstallFabric)
	modpack.SetLoaderInstaller("neoforge", func(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, mcID string) (string, error) {
		return mod.InstallNeoForge(ctx, env, c, tk, mcID, "")
	})
}

// ---- 整合包 ----

func (s *server) apiModpackInfo(w http.ResponseWriter, r *http.Request) {
	f := param(r, "file")
	if !filepath.IsAbs(f) {
		fail(w, 400, fmt.Errorf("请提供 .mrpack 的绝对路径"))
		return
	}
	idx, err := modpack.Read(f)
	if err != nil {
		fail(w, 400, err)
		return
	}
	ok(w, idx.Meta())
}

func (s *server) apiModpackImport(w http.ResponseWriter, r *http.Request) {
	f := param(r, "file")
	if !filepath.IsAbs(f) {
		fail(w, 400, fmt.Errorf("请提供 .mrpack 的绝对路径"))
		return
	}
	if _, err := os.Stat(f); err != nil {
		fail(w, 400, fmt.Errorf("找不到文件：%s", f))
		return
	}
	s.wireLoaders()
	t := s.tm.Start("modpack", "导入整合包 "+filepath.Base(f), func(t *task.Task) error {
		_, e := modpack.Import(context.Background(), s.env, s.client, t, f, param(r, "as"), param(r, "overwrite") == "1")
		return e
	})
	ok(w, t.Snapshot())
}

func (s *server) apiModpackExport(w http.ResponseWriter, r *http.Request) {
	vid := param(r, "version")
	if err := version.ValidateID(vid); err != nil {
		fail(w, 400, err)
		return
	}
	inst := s.gameDir(r)
	out := param(r, "out")
	if out == "" {
		out = filepath.Join(s.env.DataDir, fmt.Sprintf("%s.mrpack", orDef(param(r, "name"), "export")))
	}
	loader, loaderVer := detectLoader(s.env, vid)
	t := s.tm.Start("modpack-export", "导出整合包", func(t *task.Task) error {
		return modpack.Export(t, inst, out, orDef(param(r, "name"), "NexLauncher 导出"), baseMC(s.env, vid), loader, loaderVer)
	})
	ok(w, map[string]any{"task": t.Snapshot(), "out": out})
}

// ---- 存档 ----

func (s *server) apiSaves(w http.ResponseWriter, r *http.Request) {
	gd := s.gameDir(r)
	list, err := saves.List(gd)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if list == nil {
		list = []saves.Info{}
	}
	ok(w, map[string]any{"dir": gd, "saves": list})
}

func (s *server) apiSaveBackup(w http.ResponseWriter, r *http.Request) {
	gd := s.gameDir(r)
	b, err := saves.Create(s.env, gd, param(r, "world"), param(r, "note"))
	if err != nil {
		fail(w, 400, err)
		return
	}
	ok(w, b)
}

func (s *server) apiSaveBackups(w http.ResponseWriter, r *http.Request) {
	gd := s.gameDir(r)
	bs, err := saves.Backups(s.env, gd, param(r, "world"))
	if err != nil {
		fail(w, 500, err)
		return
	}
	if bs == nil {
		bs = []saves.Backup{}
	}
	ok(w, bs)
}

func (s *server) apiSaveRestore(w http.ResponseWriter, r *http.Request) {
	if param(r, "confirm") != "1" {
		fail(w, 400, fmt.Errorf("回滚会覆盖当前存档，请确认后再操作（系统会自动先备份当前）"))
		return
	}
	gd := s.gameDir(r)
	auto, err := saves.Restore(s.env, gd, param(r, "world"), param(r, "backup"))
	if err != nil {
		fail(w, 400, err)
		return
	}
	ok(w, map[string]any{"status": "restored", "auto_backup": auto})
}

func (s *server) apiSaveDelete(w http.ResponseWriter, r *http.Request) {
	if param(r, "confirm") != "1" {
		fail(w, 400, fmt.Errorf("删除快照不可恢复，请确认"))
		return
	}
	if err := saves.DeleteBackup(s.env, s.gameDir(r), param(r, "backup")); err != nil {
		fail(w, 400, err)
		return
	}
	ok(w, map[string]string{"status": "removed"})
}

// ---- 服务端 ----

func (s *server) apiServers(w http.ResponseWriter, r *http.Request) {
	root := filepath.Join(s.env.DataDir, "servers")
	type view struct {
		Name     string `json:"name"`
		EULA     bool   `json:"eula"`
		Runnable bool   `json:"runnable"`
		Running  bool   `json:"running"`
		PID      int    `json:"pid,omitempty"`
		Bytes    int64  `json:"bytes"`
	}
	out := make([]view, 0)
	ents, err := os.ReadDir(root)
	if err == nil {
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(root, e.Name())
			_, jarErr := os.Stat(filepath.Join(p, "mcserver.jar"))
			v := view{Name: e.Name(), EULA: mcserver.EULAReady(p), Runnable: jarErr == nil, Bytes: dirSize(p)}
			srvMu.Lock()
			if sp, ok2 := srvTable[e.Name()]; ok2 {
				sp.mu.Lock()
				v.Running, v.PID = !sp.done, sp.pid
				sp.mu.Unlock()
			}
			srvMu.Unlock()
			out = append(out, v)
		}
	}
	ok(w, out)
}

func (s *server) apiServerInstall(w http.ResponseWriter, r *http.Request) {
	vid := param(r, "version")
	if err := version.ValidateID(vid); err != nil {
		fail(w, 400, err)
		return
	}
	name := orDef(param(r, "name"), vid)
	if err := version.ValidateID(name); err != nil {
		fail(w, 400, fmt.Errorf("名称不合法：%v", err))
		return
	}
	ram, _ := strconv.Atoi(orDef(param(r, "ram"), "2048"))
	t := s.tm.Start("server", "安装服务端 "+vid, func(t *task.Task) error {
		_, e := mcserver.InstallAndPrepare(context.Background(), s.env, s.client, t, vid, name, ram)
		return e
	})
	ok(w, t.Snapshot())
}

func (s *server) apiServerAccept(w http.ResponseWriter, r *http.Request) {
	name := param(r, "name")
	if name == "" {
		fail(w, 400, fmt.Errorf("缺少 name"))
		return
	}
	if param(r, "confirm") != "1" {
		fail(w, 400, fmt.Errorf("开服代表你同意 Mojang EULA（https://account.mojang.com/documents/minecraft_eula），请确认"))
		return
	}
	if err := mcserver.AcceptEULA(filepath.Join(s.env.DataDir, "servers", name)); err != nil {
		fail(w, 500, err)
		return
	}
	ok(w, map[string]string{"status": "accepted"})
}

func (s *server) apiServerRun(w http.ResponseWriter, r *http.Request) {
	name := param(r, "name")
	dest := filepath.Join(s.env.DataDir, "servers", name)
	if name == "" {
		fail(w, 400, fmt.Errorf("缺少 name"))
		return
	}
	if !mcserver.EULAReady(dest) {
		fail(w, 412, fmt.Errorf("尚未同意 EULA，无法开服"))
		return
	}
	srvMu.Lock()
	if sp, ok2 := srvTable[name]; ok2 {
		sp.mu.Lock()
		alive := !sp.done
		sp.mu.Unlock()
		if alive {
			srvMu.Unlock()
			fail(w, 409, fmt.Errorf("服务端 %s 已在运行", name))
			return
		}
	}
	srvMu.Unlock()

	jp := s.env.Config.JavaPath
	if jp == "" {
		if r2 := java.Pick(java.Detect(s.env), 17); r2 != nil {
			jp = r2.Path
		} else {
			fail(w, 400, fmt.Errorf("本机无可用 Java，请先在版本页准备 Java 或安装游戏版本"))
			return
		}
	}
	ram, _ := strconv.Atoi(orDef(param(r, "ram"), "2048"))
	sp := &uiServer{}
	cmd, err := mcserver.Run(context.Background(), jp, dest, ram, nil)
	if err != nil {
		fail(w, 400, err)
		return
	}
	sp.cmd, sp.pid = cmd, cmd.Process.Pid
	srvMu.Lock()
	srvTable[name] = sp
	srvMu.Unlock()
	go func() {
		e := cmd.Wait()
		sp.mu.Lock()
		sp.done = true
		sp.mu.Unlock()
		_ = e
	}()
	ok(w, map[string]any{"status": "running", "pid": sp.pid, "ram": ram})
}

func (s *server) apiServerStop(w http.ResponseWriter, r *http.Request) {
	name := param(r, "name")
	srvMu.Lock()
	sp, ok2 := srvTable[name]
	srvMu.Unlock()
	if !ok2 {
		fail(w, 404, fmt.Errorf("没有运行中的服务端 %s", name))
		return
	}
	sp.mu.Lock()
	done, pid := sp.done, sp.pid
	sp.mu.Unlock()
	if done {
		ok(w, map[string]any{"status": "already_exited", "pid": pid})
		return
	}
	if sp.cmd != nil && sp.cmd.Process != nil {
		_ = sp.cmd.Process.Kill()
	}
	ok(w, map[string]any{"status": "killed", "pid": pid})
}

func (s *server) apiServerDelete(w http.ResponseWriter, r *http.Request) {
	name := param(r, "name")
	if err := version.ValidateID(name); err != nil {
		fail(w, 400, err)
		return
	}
	if param(r, "confirm") != "1" {
		fail(w, 400, fmt.Errorf("删除服务端目录不可恢复，请确认"))
		return
	}
	if err := os.RemoveAll(filepath.Join(s.env.DataDir, "servers", name)); err != nil {
		fail(w, 500, err)
		return
	}
	srvMu.Lock()
	delete(srvTable, name)
	srvMu.Unlock()
	ok(w, map[string]string{"status": "removed"})
}

// ---- 体检 / Ping ----

func (s *server) apiDoctor(w http.ResponseWriter, r *http.Request) {
	ok(w, doctor.Check(s.env))
}

func (s *server) apiCrash(w http.ResponseWriter, r *http.Request) {
	gd := s.gameDir(r)
	var text, path string
	if f := param(r, "file"); filepath.IsAbs(f) {
		b, err := os.ReadFile(f)
		if err != nil {
			fail(w, 400, err)
			return
		}
		text, path = string(b), f
	} else {
		tx, pt, err := doctor.LatestCrash(gd)
		if err != nil {
			fail(w, 404, err)
			return
		}
		text, path = tx, pt
	}
	ok(w, map[string]any{"file": path, "analysis": doctor.Analyze(text)})
}

func (s *server) apiPing(w http.ResponseWriter, r *http.Request) {
	target := param(r, "server")
	if target == "" {
		fail(w, 400, fmt.Errorf("请输入服务器地址"))
		return
	}
	host, portStr, has := cutPort(target)
	port := 25565
	if has {
		if n, err := strconv.Atoi(portStr); err == nil {
			port = n
		}
	}
	st, err := mcserver.Ping(host, port, 6*time.Second)
	if err != nil {
		fail(w, 502, err)
		return
	}
	ok(w, st)
}

// ---- 辅助 ----

func (s *server) gameDir(r *http.Request) string {
	if d := param(r, "dir"); filepath.IsAbs(d) {
		return d
	}
	return s.env.InstanceDir()
}

func detectLoader(env *config.Env, id string) (string, string) {
	v, err := version.LoadVersion(filepath.Join(env.VersionDir(id), id+".json"))
	if err != nil || v.InheritsFrom == "" {
		return "", ""
	}
	switch {
	case containsFold(id, "fabric"):
		return "fabric", ""
	case containsFold(id, "neoforge"):
		return "neoforge", ""
	case containsFold(id, "forge"):
		return "forge", ""
	}
	return "", ""
}

func baseMC(env *config.Env, id string) string {
	v, err := version.LoadVersion(filepath.Join(env.VersionDir(id), id+".json"))
	if err == nil && v.InheritsFrom != "" {
		return v.InheritsFrom
	}
	return id
}

func orDef(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func cutPort(s string) (string, string, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

func containsFold(hay, needle string) bool {
	l := len(needle)
	if l == 0 || len(hay) < l {
		return false
	}
	h := lowerASCII(hay)
	n := lowerASCII(needle)
	for i := 0; i+l <= len(h); i++ {
		if h[i:i+l] == n {
			return true
		}
	}
	return false
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
