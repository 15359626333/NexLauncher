// AI 接口处理逻辑。

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nexlauncher/auth"
	"nexlauncher/config"
	"nexlauncher/java"
	"nexlauncher/launch"
	"nexlauncher/mod"
	"nexlauncher/task"
	"nexlauncher/version"
)

// Serve 启动 AI 接口（仅监听 127.0.0.1）。
func (s *Server) Serve(ctx context.Context, port int) (string, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// 端口被占用时回退随机端口
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
	}
	m := http.NewServeMux()
	s.Routes(m)
	srv := &http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
		if err := s.store.Save(); err != nil {
			_ = err
		}
	}()
	go func() { _ = srv.Serve(ln) }()
	return fmt.Sprintf("http://%s", ln.Addr()), nil
}

// ---- 元信息 ----

func (s *Server) hCapabilities(w http.ResponseWriter, r *http.Request, t *Token) {
	jsonOK(w, map[string]any{
		"name":          "NexLauncher Agent API",
		"version":       s.ver,
		"base":          fmt.Sprintf("http://%s", localAddr(r)),
		"token":         map[string]any{"id": t.ID, "name": t.Name, "scopes": t.Scopes},
		"scopes_all":    ScopeDocs(),
		"granted_scopes": t.Scopes,
		"presets":       Preset,
		"endpoints":     s.endpointDocs(t),
		"notes": []string{
			"所有写操作接口都是异步的，返回 task_id，请用 GET /agent/task?id= 轮询进度",
			"安装 Minecraft 版本约 200-400MB 资源，耗时取决于网络，不要重复发起",
			"微软登录必须由人在浏览器完成，AI 无法代替用户授权",
			"本接口不会返回账号访问令牌，只会返回脱敏信息",
			"仅监听 127.0.0.1，令牌泄漏影响范围限于本机",
		},
	})
}

func (s *Server) hSkill(w http.ResponseWriter, r *http.Request, t *Token) {
	base := fmt.Sprintf("http://%s", localAddr(r))
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(SkillMarkdown(base, s.ver, t.Scopes)))
}

func (s *Server) hState(w http.ResponseWriter, r *http.Request, t *Token) {
	g := s.gameInfo()
	jsonOK(w, map[string]any{
		"launcher":       map[string]any{"version": s.ver, "portable": s.env.Portable, "go": runtime.Version(), "os": runtime.GOOS + "/" + runtime.GOARCH},
		"installed":      version.Local(s.env),
		"installed_count": len(version.Local(s.env)),
		"current_account": func() map[string]any {
			a := pickAccount(s.env, "")
			if a == nil {
				return nil
			}
			return map[string]any{"id": a.ID, "type": a.Type, "name": a.Name, "uuid": a.UUID, "valid": a.Valid()}
		}(),
		"accounts":  len(s.env.Config.Accounts),
		"mods":      len(mod.Installed(s.env)),
		"java":      java.Detect(s.env),
		"game":      g,
		"data_dir":  s.env.DataDir,
		"game_dir":  s.env.InstanceDir(),
		"settings":  settingsView(s.env.Config),
	})
}

// ---- 版本 ----

func (s *Server) hVersions(w http.ResponseWriter, r *http.Request, t *Token) {
	q := strings.ToLower(p(r, "filter", "q"))
	limit := pint(r, "limit")
	if limit <= 0 || limit > 500 {
		limit = 60
	}
	all := pbool(r, "all")
	list, err := version.List(r.Context(), s.client, s.env)
	if err != nil {
		s.err(w, http.StatusBadGateway, err.Error(), "")
		return
	}
	out := make([]version.View, 0, limit)
	for _, v := range list {
		if !all && v.Type != "release" {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(v.ID), q) {
			continue
		}
		out = append(out, v)
		if len(out) >= limit {
			break
		}
	}
	jsonOK(w, map[string]any{"count": len(out), "total_release": countType(list, "release"), "versions": out})
}

func countType(v []version.View, typ string) int {
	n := 0
	for _, x := range v {
		if x.Type == typ {
			n++
		}
	}
	return n
}

func (s *Server) hLocal(w http.ResponseWriter, r *http.Request, t *Token) {
	type item struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Parent  string `json:"inherits_from,omitempty"`
		Main    string `json:"main_class,omitempty"`
		Java    int    `json:"java"`
		Bytes   int64  `json:"bytes"`
		Modable bool   `json:"loader_ready"`
	}
	out := make([]item, 0)
	for _, id := range version.Local(s.env) {
		it := item{ID: id}
		if v, err := version.LoadVersion(filepath.Join(s.env.VersionDir(id), id+".json")); err == nil {
			it.Type = v.Type
			it.Parent = v.InheritsFrom
			it.Main = v.MainClass
			it.Java = v.MajorJava()
			it.Modable = v.MainClass != ""
		}
		it.Bytes = dirSize(filepath.Join(s.env.Versions, id))
		out = append(out, it)
	}
	jsonOK(w, out)
}

func (s *Server) hInstall(w http.ResponseWriter, r *http.Request, t *Token) {
	id := p(r, "id", "version")
	if err := version.ValidateID(id); err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	tk := s.tm.Start("install", "安装 Minecraft "+id, func(tk *task.Task) error {
		return version.Install(context.Background(), s.env, s.client, tk, id)
	})
	jsonOK(w, taskView(tk))
}

func (s *Server) hUninstall(w http.ResponseWriter, r *http.Request, t *Token) {
	id := p(r, "id", "version")
	if err := version.ValidateID(id); err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	dir := s.env.VersionDir(id)
	if _, err := os.Stat(dir); err != nil {
		s.err(w, http.StatusNotFound, fmt.Sprintf("版本 %s 未安装", id), "")
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, map[string]any{"status": "removed", "id": id})
}

func (s *Server) hJava(w http.ResponseWriter, r *http.Request, t *Token) {
	need := pint(r, "major")
	id := p(r, "version")
	if need <= 0 {
		need = 21
		if id != "" {
			if v, err := version.LoadVersion(filepath.Join(s.env.VersionDir(id), id+".json")); err == nil {
				need = v.MajorJava()
			}
		}
	}
	tk := s.tm.Start("java", "准备 Java "+fmt.Sprint(need), func(tk *task.Task) error {
		var refs []string
		if id != "" {
			refs = append(refs, filepath.Join(s.env.VersionDir(id), id+".json"))
		}
		_, e := java.Ensure(context.Background(), s.env, s.client, tk, need, refs...)
		return e
	})
	jsonOK(w, taskView(tk))
}

func (s *Server) hLoader(w http.ResponseWriter, r *http.Request, t *Token) {
	kind := strings.ToLower(p(r, "kind", "loader"))
	mcID := p(r, "version")
	if err := version.ValidateID(mcID); err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	tk := s.tm.Start("loader", "安装 "+kind+" for "+mcID, func(tk *task.Task) error {
		switch kind {
		case "fabric":
			_, e := mod.InstallFabric(context.Background(), s.env, s.client, tk, mcID)
			return e
		case "neoforge":
			_, e := mod.InstallNeoForge(context.Background(), s.env, s.client, tk, mcID, p(r, "build"))
			return e
		}
		return fmt.Errorf("不支持的加载器 %q（可用 fabric / neoforge）", kind)
	})
	jsonOK(w, taskView(tk))
}

// ---- 任务 ----

func (s *Server) hTasks(w http.ResponseWriter, r *http.Request, t *Token) {
	jsonOK(w, s.tm.List())
}

func (s *Server) hTask(w http.ResponseWriter, r *http.Request, t *Token) {
	tk, ok := s.tm.Get(p(r, "id"))
	if !ok {
		s.err(w, http.StatusNotFound, "找不到该任务（任务只保留在启动接口的进程内）", "")
		return
	}
	jsonOK(w, tk)
}

// ---- 模组 ----

func (s *Server) hMods(w http.ResponseWriter, r *http.Request, t *Token) {
	jsonOK(w, map[string]any{"dir": filepath.Join(s.env.InstanceDir(), "mods"), "files": mod.Installed(s.env)})
}

func (s *Server) hModSearch(w http.ResponseWriter, r *http.Request, t *Token) {
	q := p(r, "q", "query")
	if q == "" {
		s.err(w, http.StatusBadRequest, "缺少查询词 q", "")
		return
	}
	limit := pint(r, "limit")
	hits, err := mod.Search(r.Context(), s.client, q, p(r, "kind"), splitCSV(p(r, "loader")), limit)
	if err != nil {
		s.err(w, http.StatusBadGateway, err.Error(), "")
		return
	}
	jsonOK(w, hits)
}

func (s *Server) hModInstall(w http.ResponseWriter, r *http.Request, t *Token) {
	slug := p(r, "project", "slug")
	if slug == "" {
		s.err(w, http.StatusBadRequest, "缺少 project（Modrinth 项目标识）", "")
		return
	}
	files, err := mod.LatestFiles(r.Context(), s.client, slug, p(r, "version"), p(r, "loader"))
	if err != nil {
		s.err(w, http.StatusBadGateway, err.Error(), "")
		return
	}
	if len(files) == 0 {
		s.err(w, http.StatusNotFound, fmt.Sprintf("%s 没有适配 version=%s loader=%s 的文件", slug, p(r, "version"), p(r, "loader")), "")
		return
	}
	f := files[0]
	tk := s.tm.Start("mod-install", "下载模组 "+f.Filename, func(tk *task.Task) error {
		_, e := mod.Install(context.Background(), s.env, s.client, tk, f)
		return e
	})
	jsonOK(w, map[string]any{"task": taskView(tk), "file": f.Filename, "candidates": len(files)})
}

func (s *Server) hModToggle(w http.ResponseWriter, r *http.Request, t *Token) {
	if err := mod.Toggle(s.env, p(r, "name"), pbool(r, "disable")); err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	jsonOK(w, map[string]string{"status": "ok"})
}

func (s *Server) hModDelete(w http.ResponseWriter, r *http.Request, t *Token) {
	name := filepath.Base(p(r, "name"))
	low := strings.ToLower(name)
	if name == "." || name == `\` || (!strings.HasSuffix(low, ".jar") && !strings.HasPrefix(name, ".")) {
		s.err(w, http.StatusBadRequest, "文件名不合法，只允许删除模组 jar 文件", "")
		return
	}
	if err := os.Remove(filepath.Join(s.env.InstanceDir(), "mods", name)); err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, map[string]string{"status": "removed"})
}

// ---- 启动 ----

func (s *Server) hLaunch(w http.ResponseWriter, r *http.Request, t *Token) {
	if s.busy() {
		s.err(w, http.StatusConflict, "游戏已在运行，请先 POST /agent/stop", "")
		return
	}
	opt, err := s.options(r)
	if err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	cctx, cancel := context.WithCancel(context.Background())
	need := 21
	if v, err := version.LoadVersion(filepath.Join(s.env.VersionDir(opt.VersionID), opt.VersionID+".json")); err == nil {
		need = v.MajorJava()
	}
	tk := s.tm.Start("launch", "启动 "+opt.VersionID, func(tk *task.Task) error {
		jp, e := java.Ensure(cctx, s.env, s.client, tk, need, filepath.Join(s.env.VersionDir(opt.VersionID), opt.VersionID+".json"))
		if e != nil {
			return e
		}
		plan, e := launch.Build(s.env, jp, opt)
		if e != nil {
			return e
		}
		if e := os.MkdirAll(opt.GameDir, 0o755); e != nil {
			return e
		}
		_ = version.EnsureProfiles(s.env)
		g := &gameProc{ver: opt.VersionID, acc: opt.Username, started: time.Now()}
		tk.Logf("主类 %s", plan.Main)
		cmd, e := plan.Run(cctx, func(line string) { g.append(line) })
		if e != nil {
			return e
		}
		g.cmd, g.pid = cmd, cmd.Process.Pid
		s.mu.Lock()
		s.running = g
		s.mu.Unlock()
		go func() {
			werr := cmd.Wait()
			g.mu.Lock()
			g.done = true
			if werr != nil {
				g.err = werr.Error()
			}
			g.mu.Unlock()
			cancel()
		}()
		return nil
	})
	jsonOK(w, map[string]any{"task": taskView(tk), "version": opt.VersionID, "account": opt.Username, "ram": opt.RAM})
}

func (s *Server) hStop(w http.ResponseWriter, r *http.Request, t *Token) {
	s.mu.Lock()
	g := s.running
	s.mu.Unlock()
	if g == nil {
		s.err(w, http.StatusNotFound, "没有由本接口启动的游戏进程", "")
		return
	}
	g.mu.Lock()
	done, pid := g.done, g.pid
	g.mu.Unlock()
	if done {
		jsonOK(w, map[string]any{"status": "already_exited", "pid": pid})
		return
	}
	if g.cmd != nil && g.cmd.Process != nil {
		_ = g.cmd.Process.Kill()
	}
	jsonOK(w, map[string]any{"status": "killed", "pid": pid})
}

func (s *Server) hLog(w http.ResponseWriter, r *http.Request, t *Token) {
	s.mu.Lock()
	g := s.running
	s.mu.Unlock()
	if g == nil {
		jsonOK(w, map[string]any{"running": false, "lines": []string{}, "total": 0})
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	since, _ := fmt.Sscanf(p(r, "since"), "%d", new(int))
	_ = since
	var start int
	if n := pint(r, "since"); n > 0 && n < len(g.log) {
		start = n
	}
	lines := g.log[start:]
	if len(lines) > 500 {
		lines = lines[len(lines)-500:]
	}
	jsonOK(w, map[string]any{"running": !g.done, "pid": g.pid, "version": g.ver, "total": len(g.log), "next": len(g.log), "lines": lines, "error": g.err})
}

func (s *Server) hPlan(w http.ResponseWriter, r *http.Request, t *Token) {
	opt, err := s.options(r)
	if err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	jp := s.env.Config.JavaPath
	if jp == "" {
		need := 21
		if v, err := version.LoadVersion(filepath.Join(s.env.VersionDir(opt.VersionID), opt.VersionID+".json")); err == nil {
			need = v.MajorJava()
		}
		if r2 := java.Pick(java.Detect(s.env), need); r2 != nil {
			jp = r2.Path
		} else {
			s.err(w, http.StatusBadRequest, "本机没有可用 Java，请先 POST /agent/java", "")
			return
		}
	}
	plan, err := launch.Build(s.env, jp, opt)
	if err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, plan)
}

// ---- 账号 ----

func (s *Server) hAccounts(w http.ResponseWriter, r *http.Request, t *Token) {
	out := make([]map[string]any, 0, len(s.env.Config.Accounts))
	for _, a := range s.env.Config.Accounts {
		out = append(out, map[string]any{"id": a.ID, "type": a.Type, "name": a.Name, "uuid": a.UUID, "valid": a.Valid(), "current": a.ID == s.env.Config.CurrentAccount})
	}
	jsonOK(w, out)
}

func (s *Server) hAddOffline(w http.ResponseWriter, r *http.Request, t *Token) {
	a, err := auth.Offline(p(r, "name"))
	if err != nil {
		s.err(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	s.env.Config.Accounts = append(s.env.Config.Accounts, *a)
	if s.env.Config.CurrentAccount == "" {
		s.env.Config.CurrentAccount = a.ID
	}
	if err := s.env.Save(); err != nil {
		s.err(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	jsonOK(w, map[string]any{"id": a.ID, "name": a.Name, "uuid": a.UUID})
}

func (s *Server) hUseAccount(w http.ResponseWriter, r *http.Request, t *Token) {
	id := p(r, "id")
	for _, a := range s.env.Config.Accounts {
		if a.ID == id {
			s.env.Config.CurrentAccount = id
			if err := s.env.Save(); err != nil {
				s.err(w, http.StatusInternalServerError, err.Error(), "")
				return
			}
			jsonOK(w, map[string]any{"status": "ok", "name": a.Name})
			return
		}
	}
	s.err(w, http.StatusNotFound, "找不到该账号", "")
}

// hMSStart 发起设备码登录。注意：仍需人在浏览器完成，AI 不能代替授权。
func (s *Server) hMSStart(w http.ResponseWriter, r *http.Request, t *Token) {
	d, err := auth.BeginDevice(r.Context(), s.env.Config.MicrosoftClientID)
	if err != nil {
		s.err(w, http.StatusBadGateway, err.Error(), "")
		return
	}
	s.mu.Lock()
	s.device = d
	s.mu.Unlock()
	jsonOK(w, map[string]any{
		"verification_uri": d.VerificationURI,
		"user_code":        d.UserCode,
		"expires_in":       d.ExpiresIn,
		"must_do":          "请提示用户用浏览器打开 verification_uri 并输入 user_code；完成后再轮询 GET /agent/account/microsoft",
	})
}

func (s *Server) hMSPoll(w http.ResponseWriter, r *http.Request, t *Token) {
	s.mu.Lock()
	d := s.device
	s.mu.Unlock()
	if d == nil {
		s.err(w, http.StatusBadRequest, "尚未发起登录，请先 POST /agent/account/microsoft", "")
		return
	}
	cctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	a, err := d.QuickCheck(cctx)
	if err != nil && !strings.Contains(err.Error(), "pending") {
		s.mu.Lock()
		s.device = nil
		s.mu.Unlock()
		jsonOK(w, map[string]any{"status": "failed", "error": err.Error()})
		return
	}
	if a == nil {
		jsonOK(w, map[string]any{"status": "pending"})
		return
	}
	s.env.Config.Accounts = append(s.env.Config.Accounts, *a)
	s.env.Config.CurrentAccount = a.ID
	_ = s.env.Save()
	s.mu.Lock()
	s.device = nil
	s.mu.Unlock()
	jsonOK(w, map[string]any{"status": "done", "name": a.Name, "uuid": a.UUID, "id": a.ID})
}

// ---- 设置 ----

func (s *Server) hSettings(w http.ResponseWriter, r *http.Request, t *Token) {
	jsonOK(w, settingsView(s.env.Config))
}

func (s *Server) hSetSettings(w http.ResponseWriter, r *http.Request, t *Token) {
	body := map[string]string{}
	_ = json.NewDecoder(r.Body).Decode(&body)
	for k, v := range body {
		if k == "accounts" || k == "current_account" {
			continue
		}
		if err := setSetting(s.env, k, v); err != nil {
			s.err(w, http.StatusBadRequest, err.Error(), "")
			return
		}
	}
	jsonOK(w, settingsView(s.env.Config))
}

// ---- 内部 ----

func (s *Server) options(r *http.Request) (launch.Options, error) {
	opt := launch.Options{RAM: s.env.Config.DefaultRAM, GameDir: s.env.InstanceDir()}
	id := p(r, "version", "id")
	if err := version.ValidateID(id); err != nil {
		return opt, fmt.Errorf("version 参数无效：%v", err)
	}
	if !version.Installed(s.env, id) {
		return opt, fmt.Errorf("版本 %s 未安装，请先 POST /agent/install", id)
	}
	opt.VersionID = id
	if n := pint(r, "ram"); n >= 256 {
		opt.RAM = n
	}
	if d := p(r, "dir"); d != "" {
		if !filepath.IsAbs(d) {
			return opt, fmt.Errorf("dir 必须是绝对路径")
		}
		opt.GameDir = d
	}
	if srv := p(r, "server"); srv != "" {
		opt.Server, opt.QuickPlay = srv, true
	}
	acc := pickAccount(s.env, p(r, "account"))
	if acc == nil {
		return opt, fmt.Errorf("尚未添加账号，请先 POST /agent/account/offline 或由用户完成微软登录")
	}
	opt.Username, opt.UUID, opt.Token = acc.Name, acc.UUID, acc.Token
	if acc.Type == "offline" {
		opt.Token = "0"
	}
	return opt, nil
}

func (s *Server) busy() bool {
	s.mu.Lock()
	g := s.running
	s.mu.Unlock()
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.done
}

func (s *Server) gameInfo() map[string]any {
	s.mu.Lock()
	g := s.running
	s.mu.Unlock()
	if g == nil {
		return map[string]any{"running": false}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return map[string]any{"running": !g.done, "pid": g.pid, "version": g.ver, "account": g.acc, "lines": len(g.log), "uptime": int(time.Since(g.started).Seconds()), "error": g.err}
}

func (g *gameProc) append(line string) {
	g.mu.Lock()
	g.log = append(g.log, line)
	if len(g.log) > 3000 {
		g.log = g.log[len(g.log)-3000:]
	}
	g.mu.Unlock()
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

// settingsView 输出可安全暴露的设置（不含账号令牌）。
func settingsView(c *config.Config) map[string]any {
	return map[string]any{
		"max_workers": c.MaxWorkers, "download_source": c.DownloadSource,
		"default_ram": c.DefaultRAM, "java_path": c.JavaPath, "instance": c.Instance,
		"extra_jvm_args": c.ExtraJvmArgs,
	}
}

func setSetting(env *config.Env, key, val string) error {
	switch key {
	case "max_workers":
		var n int
		fmt.Sscanf(val, "%d", &n)
		if n < 1 || n > 64 {
			return fmt.Errorf("max_workers 需在 1-64")
		}
		env.Config.MaxWorkers = n
	case "download_source":
		if val != "official" && val != "bmclapi" {
			return fmt.Errorf("download_source 只能是 official 或 bmclapi")
		}
		env.Config.DownloadSource = val
	case "default_ram":
		var n int
		fmt.Sscanf(val, "%d", &n)
		if n < 512 || n > 65536 {
			return fmt.Errorf("default_ram 需在 512-65536 MB")
		}
		env.Config.DefaultRAM = n
	case "java_path":
		if val != "" && !filepath.IsAbs(val) {
			return fmt.Errorf("java_path 需为绝对路径")
		}
		env.Config.JavaPath = val
	case "instance":
		if val != "" && !filepath.IsAbs(val) {
			return fmt.Errorf("instance 需为绝对路径")
		}
		env.Config.Instance = val
	case "extra_jvm_args":
		if strings.ContainsAny(val, "&|;`") {
			return fmt.Errorf("extra_jvm_args 含非法字符")
		}
		env.Config.ExtraJvmArgs = val
	case "microsoft_client_id":
		env.Config.MicrosoftClientID = val
	default:
		return fmt.Errorf("不允许修改的设置项 %q（可改：%s）", key, strings.Join([]string{"max_workers", "download_source", "default_ram", "java_path", "instance", "extra_jvm_args", "microsoft_client_id"}, ", "))
	}
	return env.Save()
}

func taskView(t *task.Task) map[string]any {
	s := t.Snapshot()
	return map[string]any{"task_id": s.ID, "title": s.Title, "status": s.Status, "files": s.Files, "files_done": s.FilesDone, "total_bytes": s.Total, "done_bytes": s.Done}
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if st, e := d.Info(); e == nil {
			total += st.Size()
		}
		return nil
	})
	return total
}

func localAddr(r *http.Request) string {
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		return h
	}
	return r.Host
}

var (
	_ = exec.Command
	_ = net.Listen
)
