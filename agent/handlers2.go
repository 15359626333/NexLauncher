// 新功能端点：整合包、存档、服务端、体检、Ping。

package agent

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// serverProc 记录一个运行中的服务端。
type serverProc struct {
	cmd     *exec.Cmd
	pid     int
	name    string
	log     []string
	started time.Time
	done    bool
	err     string
	mu      sync.Mutex
}

// wireLoaders 注册加载器安装实现给整合包模块。
func (s *Server) wireLoaders() {
	modpack.SetLoaderInstaller("fabric", mod.InstallFabric)
	modpack.SetLoaderInstaller("neoforge", func(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, mcID string) (string, error) {
		return mod.InstallNeoForge(ctx, env, c, tk, mcID, "")
	})
}

// ---- 整合包 ----

func (s *Server) hModpackInfo(w http.ResponseWriter, r *http.Request, t *Token) {
	src := p(r, "file", "path")
	if src == "" {
		s.err(w, http.StatusBadRequest, "缺少 file（.mrpack 本机绝对路径）", "")
		return
	}
	if !filepath.IsAbs(src) {
		s.err(w, http.StatusBadRequest, "file 必须是本机绝对路径", "")
		return
	}
	idx, err := modpack.Read(src)
	if err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	jsonOK(w, idx.Meta())
}

func (s *Server) hModpackImport(w http.ResponseWriter, r *http.Request, t *Token) {
	src := p(r, "file", "path")
	if src == "" || !filepath.IsAbs(src) {
		s.err(w, http.StatusBadRequest, "file 必须是 .mrpack 的本机绝对路径", "")
		return
	}
	if _, err := os.Stat(src); err != nil {
		s.err(w, http.StatusBadRequest, "找不到该文件", "")
		return
	}
	s.wireLoaders()
	installAs := p(r, "as")
	overwrite := pbool(r, "overwrite") || pbool(r, "force")
	tk := s.tm.Start("modpack", "导入整合包 "+filepath.Base(src), func(tk *task.Task) error {
		_, e := modpack.Import(context.Background(), s.env, s.client, tk, src, installAs, overwrite)
		return e
	})
	jsonOK(w, taskView(tk))
}

func (s *Server) hModpackExport(w http.ResponseWriter, r *http.Request, t *Token) {
	ver := p(r, "version")
	if err := version.ValidateID(ver); err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	inst := s.env.InstanceDir()
	if d := p(r, "dir"); d != "" && filepath.IsAbs(d) {
		inst = d
	}
	outPath := p(r, "out")
	if outPath == "" {
		outPath = filepath.Join(s.env.DataDir, fmt.Sprintf("%s.mrpack", orDef(p(r, "name"), "export")))
	} else if !filepath.IsAbs(outPath) {
		s.err(w, http.StatusBadRequest, "out 必须是绝对路径", "")
		return
	}
	loader, loaderVer := detectLoader(s.env, ver)
	tk := s.tm.Start("modpack-export", "导出整合包", func(tk *task.Task) error {
		return modpack.Export(tk, inst, outPath, orDef(p(r, "name"), "NexLauncher 导出"), baseMC(s.env, ver), loader, loaderVer)
	})
	jsonOK(w, map[string]any{"task": taskView(tk), "out": outPath})
}

// ---- 存档 ----

func (s *Server) hSaves(w http.ResponseWriter, r *http.Request, t *Token) {
	gd := s.gameDirOf(r)
	list, err := saves.List(gd)
	if err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, map[string]any{"dir": gd, "saves": list})
}

func (s *Server) hSaveBackup(w http.ResponseWriter, r *http.Request, t *Token) {
	gd := s.gameDirOf(r)
	b, err := saves.Create(s.env, gd, p(r, "world"), p(r, "note"))
	if err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	jsonOK(w, b)
}

func (s *Server) hSaveBackups(w http.ResponseWriter, r *http.Request, t *Token) {
	gd := s.gameDirOf(r)
	bs, err := saves.Backups(s.env, gd, p(r, "world"))
	if err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, bs)
}

func (s *Server) hSaveRestore(w http.ResponseWriter, r *http.Request, t *Token) {
	if !pbool(r, "confirm") {
		s.err(w, http.StatusBadRequest, "回滚会覆盖当前存档，请传 confirm=1 明确同意（系统会在回滚前自动备份当前）", string(ScopeDelete))
		return
	}
	gd := s.gameDirOf(r)
	auto, err := saves.Restore(s.env, gd, p(r, "world"), p(r, "backup"))
	if err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	jsonOK(w, map[string]any{"status": "restored", "auto_backup": auto})
}

// ---- 服务端 ----

func (s *Server) hServers(w http.ResponseWriter, r *http.Request, t *Token) {
	root := filepath.Join(s.env.DataDir, "servers")
	type view struct {
		Name     string `json:"name"`
		EULA     bool   `json:"eula_accepted"`
		Runnable bool   `json:"server_jar_present"`
		Running  bool   `json:"running"`
		PID      int    `json:"pid,omitempty"`
	}
	out := make([]view, 0)
	ents, err := os.ReadDir(root)
	if err == nil {
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			pth := filepath.Join(root, e.Name())
			_, jarErr := os.Stat(filepath.Join(pth, "server.jar"))
			v := view{Name: e.Name(), EULA: server.EULAReady(pth), Runnable: jarErr == nil}
			s.mu.Lock()
			if sp, ok := s.servers[e.Name()]; ok {
				sp.mu.Lock()
				v.Running, v.PID = !sp.done, sp.pid
				sp.mu.Unlock()
			}
			s.mu.Unlock()
			out = append(out, v)
		}
	}
	jsonOK(w, out)
}

func (s *Server) hServerInstall(w http.ResponseWriter, r *http.Request, t *Token) {
	ver := p(r, "version")
	if err := version.ValidateID(ver); err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	name := orDef(p(r, "name"), ver)
	if err := version.ValidateID(name); err != nil {
		s.err(w, http.StatusBadRequest, "name 不合法："+err.Error(), "")
		return
	}
	ram, _ := strconv.Atoi(orDef(p(r, "ram"), "2048"))
	tk := s.tm.Start("server", "安装服务端 "+ver, func(tk *task.Task) error {
		_, e := server.InstallAndPrepare(context.Background(), s.env, s.client, tk, ver, name, ram)
		return e
	})
	jsonOK(w, map[string]any{"task": taskView(tk), "note": "开服前需 POST /agent/server/accept confirm=1 代表用户同意 EULA"})
}

func (s *Server) hServerAccept(w http.ResponseWriter, r *http.Request, t *Token) {
	name := p(r, "name")
	if name == "" {
		s.err(w, http.StatusBadRequest, "缺少 name", "")
		return
	}
	if !pbool(r, "confirm") {
		s.err(w, http.StatusBadRequest, "开服需用户明确同意 Mojang EULA。请先向用户出示 https://account.mojang.com/documents/minecraft_eula 并确认，再传 confirm=1", string(ScopeAccount))
		return
	}
	if err := server.AcceptEULA(filepath.Join(s.env.DataDir, "servers", name)); err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, map[string]string{"status": "accepted"})
}

func (s *Server) hServerRun(w http.ResponseWriter, r *http.Request, t *Token) {
	name := p(r, "name")
	if name == "" {
		s.err(w, http.StatusBadRequest, "缺少 name", "")
		return
	}
	dest := filepath.Join(s.env.DataDir, "servers", name)
	if !server.EULAReady(dest) {
		s.err(w, http.StatusPreconditionFailed, "尚未同意 EULA，无法开服", string(ScopeAccount))
		return
	}
	s.mu.Lock()
	if sp, ok := s.servers[name]; ok {
		sp.mu.Lock()
		alive, pid := !sp.done, sp.pid
		sp.mu.Unlock()
		if alive {
			s.mu.Unlock()
			s.err(w, http.StatusConflict, fmt.Sprintf("服务端 %s 已在运行（PID %d）", name, pid), "")
			return
		}
	}
	s.mu.Unlock()

	jp := s.env.Config.JavaPath
	if jp == "" {
		jp = pickJavaRuntime(s.env, 17)
		if jp == "" {
			s.err(w, http.StatusBadRequest, "本机无可用 Java，请先 POST /agent/java", "")
			return
		}
	}
	ram, _ := strconv.Atoi(orDef(p(r, "ram"), "2048"))
	sp := &serverProc{name: name, started: time.Now()}
	cctx, cancel := context.WithCancel(context.Background())
	cmd, err := server.Run(cctx, jp, dest, ram, func(line string) {
		sp.mu.Lock()
		sp.log = append(sp.log, line)
		if len(sp.log) > 1500 {
			sp.log = sp.log[len(sp.log)-1500:]
		}
		sp.mu.Unlock()
	})
	if err != nil {
		cancel()
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	sp.cmd, sp.pid = cmd, cmd.Process.Pid
	s.mu.Lock()
	s.servers[name] = sp
	s.mu.Unlock()
	go func() {
		e := cmd.Wait()
		sp.mu.Lock()
		sp.done = true
		if e != nil {
			sp.err = e.Error()
		}
		sp.mu.Unlock()
		cancel()
	}()
	jsonOK(w, map[string]any{"status": "running", "name": name, "pid": sp.pid, "ram": ram})
}

// ---- Ping ----

func (s *Server) hPing(w http.ResponseWriter, r *http.Request, t *Token) {
	target := p(r, "server", "host")
	if target == "" {
		s.err(w, http.StatusBadRequest, "缺少 server（地址或 地址:端口）", "")
		return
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
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, st)
}

// ---- 诊断 ----

func (s *Server) hDoctor(w http.ResponseWriter, r *http.Request, t *Token) {
	jsonOK(w, doctor.Check(s.env))
}

func (s *Server) hDoctorCrash(w http.ResponseWriter, r *http.Request, t *Token) {
	gd := s.gameDirOf(r)
	var text, path string
	if f := p(r, "file"); f != "" && filepath.IsAbs(f) {
		b, err := os.ReadFile(f)
		if err != nil {
			s.err(w, http.StatusBadRequest, err.Error(), "")
			return
		}
		text, path = string(b), f
	} else {
		tx, pt, err := doctor.LatestCrash(gd)
		if err != nil {
			s.err(w, http.StatusNotFound, err.Error(), "")
			return
		}
		text, path = tx, pt
	}
	jsonOK(w, map[string]any{"file": path, "analysis": doctor.Analyze(text)})
}

// ---- 辅助 ----

func (s *Server) gameDirOf(r *http.Request) string {
	if d := p(r, "dir"); d != "" && filepath.IsAbs(d) {
		return d
	}
	return s.env.InstanceDir()
}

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

func baseMC(env *config.Env, id string) string {
	v, err := version.LoadVersion(filepath.Join(env.VersionDir(id), id+".json"))
	if err == nil && v.InheritsFrom != "" {
		return v.InheritsFrom
	}
	return id
}

func pickJavaRuntime(env *config.Env, need int) string {
	if r := java.Pick(java.Detect(env), need); r != nil {
		return r.Path
	}
	return ""
}

func orDef(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
