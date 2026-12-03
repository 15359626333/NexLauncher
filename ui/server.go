//go:build full

// Package ui 提供内置图形界面：本地 HTTP 服务 + 单文件前端，
// 通过 /api/* 暴露与命令行完全等价的能力。
package ui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"nexlauncher/agent"
	"nexlauncher/auth"
	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/java"
	"nexlauncher/launch"
	"nexlauncher/mod"
	"nexlauncher/task"
	"nexlauncher/version"
)

//go:embed web
var webFS embed.FS

type server struct {
	env   *config.Env
	tm    *task.Manager
	ver   string
	mode  string
	client *dl.Client

	mu        sync.Mutex
	device    *auth.Device
	lastErr   string
	game      *gameState
	cancelAll context.CancelFunc
}

type gameState struct {
	cmd    *exec.Cmd
	pid    int
	ver    string
	acc    string
	log    []string
	lines  int64
	started time.Time
	done   bool
	err    string
	mu     sync.Mutex
}

// Serve 启动界面服务。open 为 true 时自动打开浏览器。
func Serve(ctx context.Context, env *config.Env, tm *task.Manager, ver, mode string, open bool) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("无法监听本地端口：%w", err)
	}
	s := &server{env: env, tm: tm, ver: ver, mode: mode, client: dl.New(env.Config.MaxWorkers, env.Config.DownloadSource)}
	cctx, cancel := context.WithCancel(ctx)
	s.cancelAll = cancel
	defer cancel()

	mux := http.NewServeMux()
	s.routes(mux)

	// AI 接入层：独立监听固定端口（保证 AI 侧地址稳定）；
	// 令牌管理接口挂在界面服务上，只供本机界面调用。
	store := agent.OpenStore(env)
	as := agent.NewServer(env, tm, store, ver)
	agentURL, agentErr := as.Serve(cctx, store.Port)
	mountAgentUI(mux, env, store, ver, agentURL, agentErr)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	fmt.Printf("NexLauncher %s（%s 版）界面已启动：http://%s\n", ver, mode, ln.Addr())
	if agentErr != nil {
		fmt.Printf("AI 接入接口未启动：%v（可在命令行执行 nexlauncher agent serve 重试）\n", agentErr)
	} else {
		fmt.Printf("AI 接入接口：%s/agent/capabilities（先在界面「AI 接入」生成令牌）\n", agentURL)
	}
	fmt.Println("关闭此窗口即退出启动器。命令行能力请用 nexlauncher help")

	if open {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(fmt.Sprintf("http://%s", ln.Addr()))
		}()
	}
	go func() {
		<-cctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *server) routes(m *http.ServeMux) {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		sub = nil
	}
	m.HandleFunc("/", s.handleIndex(sub))
	api := m
	api.HandleFunc("/api/state", s.wrap(s.apiState))
	api.HandleFunc("/api/versions", s.wrap(s.apiVersions))
	api.HandleFunc("/api/local", s.wrap(s.apiLocal))
	api.HandleFunc("/api/install", s.wrap(s.apiInstall))
	api.HandleFunc("/api/uninstall", s.wrap(s.apiUninstall))
	api.HandleFunc("/api/task", s.wrap(s.apiTask))
	api.HandleFunc("/api/tasks", s.wrap(s.apiTasks))
	api.HandleFunc("/api/log", s.wrap(s.apiGameLog))
	api.HandleFunc("/api/java", s.wrap(s.apiJava))
	api.HandleFunc("/api/account/list", s.wrap(s.apiAccounts))
	api.HandleFunc("/api/account/offline", s.wrap(s.apiAddOffline))
	api.HandleFunc("/api/account/microsoft", s.wrap(s.apiMicrosoftStart))
	api.HandleFunc("/api/account/microsoft/poll", s.wrap(s.apiMicrosoftPoll))
	api.HandleFunc("/api/account/use", s.wrap(s.apiUseAccount))
	api.HandleFunc("/api/account/remove", s.wrap(s.apiRemoveAccount))
	api.HandleFunc("/api/settings", s.wrap(s.apiSettings))
	api.HandleFunc("/api/paths", s.wrap(s.apiPaths))
	api.HandleFunc("/api/mods", s.wrap(s.apiMods))
	api.HandleFunc("/api/mod/toggle", s.wrap(s.apiModToggle))
	api.HandleFunc("/api/mod/delete", s.wrap(s.apiModDelete))
	api.HandleFunc("/api/modsearch", s.wrap(s.apiModSearch))
	api.HandleFunc("/api/modinstall", s.wrap(s.apiModInstall))
	api.HandleFunc("/api/loader", s.wrap(s.apiLoader))
	api.HandleFunc("/api/launch", s.wrap(s.apiLaunch))
	api.HandleFunc("/api/stop", s.wrap(s.apiStop))
	api.HandleFunc("/api/plan", s.wrap(s.apiPlan))
	s.mountExtra(api)
}

func (s *server) wrap(h func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
		}
		h(w, r)
	}
}

func (s *server) handleIndex(sub fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && !strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if sub == nil {
			http.Error(w, "界面资源缺失", 500)
			return
		}
		b, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "界面资源读取失败", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(b)
	}
}

// ---- 工具 ----

func param(r *http.Request, keys ...string) string {
	for _, k := range keys {
		if v := r.FormValue(k); v != "" {
			return strings.TrimSpace(v)
		}
		if v := r.URL.Query().Get(k); v != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func fail(w http.ResponseWriter, code int, err error) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func ok(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

// ---- API ----

func (s *server) apiState(w http.ResponseWriter, r *http.Request) {
	g := s.gameInfo()
	ok(w, map[string]any{
		"version":    s.ver,
		"mode":       s.mode,
		"portable":   s.env.Portable,
		"data_dir":   s.env.DataDir,
		"game_dir":   s.env.InstanceDir(),
		"accounts":   len(s.env.Config.Accounts),
		"current":    s.currentAccount(),
		"installed":  len(version.Local(s.env)),
		"running":    g != nil && !g["done"].(bool),
		"game":       g,
		"disk_free":  diskFree(s.env.DataDir),
		"download_source": s.env.Config.DownloadSource,
	})
}

func (s *server) currentAccount() *config.Account {
	return pickAccount(s.env, "")
}

func (s *server) apiVersions(w http.ResponseWriter, r *http.Request) {
	list, err := version.List(r.Context(), s.client, s.env)
	if err != nil {
		fail(w, 502, err)
		return
	}
	ok(w, list)
}

func (s *server) apiLocal(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID     string `json:"id"`
		Type   string `json:"type"`
		Parent string `json:"parent,omitempty"`
		Size   int64  `json:"size"`
		Main   string `json:"main_class,omitempty"`
		Java   int    `json:"java"`
	}
	out := make([]item, 0)
	for _, id := range version.Local(s.env) {
		it := item{ID: id}
		if v, err := version.LoadVersion(filepath.Join(s.env.VersionDir(id), id+".json")); err == nil {
			it.Type = v.Type
			it.Parent = v.InheritsFrom
			it.Main = v.MainClass
			it.Java = javaVersionOf(v.JavaVersion.Component)
		}
		it.Size = dirSize(s.env.VersionDir(id))
		out = append(out, it)
	}
	ok(w, out)
}

func (s *server) apiInstall(w http.ResponseWriter, r *http.Request) {
	id := param(r, "id", "version")
	if id == "" {
		fail(w, 400, fmt.Errorf("缺少版本 ID"))
		return
	}
	if err := version.ValidateID(id); err != nil {
		fail(w, 400, err)
		return
	}
	t := s.tm.Start("install", "安装 Minecraft "+id, func(t *task.Task) error {
		return version.Install(r.Context(), s.env, s.client, t, id)
	})
	ok(w, t)
}

func (s *server) apiUninstall(w http.ResponseWriter, r *http.Request) {
	id := param(r, "id", "version")
	if err := version.ValidateID(id); err != nil {
		fail(w, 400, err)
		return
	}
	dir := s.env.VersionDir(id)
	if _, err := os.Stat(dir); err != nil {
		fail(w, 404, fmt.Errorf("版本 %s 未安装", id))
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		fail(w, 500, err)
		return
	}
	ok(w, map[string]string{"status": "removed", "id": id})
}

func (s *server) apiTask(w http.ResponseWriter, r *http.Request) {
	id := param(r, "id")
	t, found := s.tm.Get(id)
	if !found {
		fail(w, 404, fmt.Errorf("找不到任务 %s", id))
		return
	}
	ok(w, t)
}

func (s *server) apiTasks(w http.ResponseWriter, r *http.Request) { ok(w, s.tm.List()) }

func (s *server) apiJava(w http.ResponseWriter, r *http.Request) {
	rs := java.Detect(s.env)
	if rs == nil {
		rs = []java.Runtime{}
	}
	ok(w, rs)
}

func (s *server) apiAccounts(w http.ResponseWriter, r *http.Request) {
	type view struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Name    string `json:"name"`
		UUID    string `json:"uuid"`
		Valid   bool   `json:"valid"`
		Current bool   `json:"current"`
	}
	out := make([]view, 0, len(s.env.Config.Accounts))
	cur := s.env.Config.CurrentAccount
	for _, a := range s.env.Config.Accounts {
		out = append(out, view{a.ID, a.Type, a.Name, a.UUID, a.Valid(), a.ID == cur})
	}
	ok(w, out)
}

func (s *server) apiAddOffline(w http.ResponseWriter, r *http.Request) {
	name := param(r, "name")
	a, err := auth.Offline(name)
	if err != nil {
		fail(w, 400, err)
		return
	}
	s.env.Config.Accounts = append(s.env.Config.Accounts, *a)
	if s.env.Config.CurrentAccount == "" {
		s.env.Config.CurrentAccount = a.ID
	}
	if err := s.env.Save(); err != nil {
		fail(w, 500, err)
		return
	}
	ok(w, a)
}

func (s *server) apiMicrosoftStart(w http.ResponseWriter, r *http.Request) {
	d, err := auth.BeginDevice(r.Context(), s.env.Config.MicrosoftClientID)
	if err != nil {
		fail(w, 502, err)
		return
	}
	s.mu.Lock()
	s.device = d
	s.lastErr = ""
	s.mu.Unlock()
	ok(w, map[string]any{"user_code": d.UserCode, "uri": d.VerificationURI, "expires_in": d.ExpiresIn})
}

func (s *server) apiMicrosoftPoll(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	d := s.device
	e := s.lastErr
	s.mu.Unlock()
	if d == nil {
		fail(w, 400, fmt.Errorf("尚未发起登录"))
		return
	}
	if e != "" {
		s.mu.Lock()
		s.lastErr = ""
		s.device = nil
		s.mu.Unlock()
		fail(w, 400, fmt.Errorf("%s", e))
		return
	}
	cctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	a, err := d.QuickCheck(cctx)
	if err != nil && !isPending(err) {
		s.mu.Lock()
		s.device = nil
		s.lastErr = err.Error()
		s.mu.Unlock()
		fail(w, 400, err)
		return
	}
	if a == nil {
		ok(w, map[string]any{"status": "pending"})
		return
	}
	s.env.Config.Accounts = append(s.env.Config.Accounts, *a)
	s.env.Config.CurrentAccount = a.ID
	_ = s.env.Save()
	s.mu.Lock()
	s.device = nil
	s.mu.Unlock()
	ok(w, map[string]any{"status": "done", "account": a})
}

func isPending(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "pending") || errorsIsDeadline(err)
}

func errorsIsDeadline(err error) bool {
	return os.IsTimeout(err) || strings.Contains(err.Error(), "context deadline exceeded")
}

func (s *server) apiUseAccount(w http.ResponseWriter, r *http.Request) {
	id := param(r, "id")
	for _, a := range s.env.Config.Accounts {
		if a.ID == id {
			s.env.Config.CurrentAccount = id
			if err := s.env.Save(); err != nil {
				fail(w, 500, err)
				return
			}
			ok(w, map[string]string{"status": "ok"})
			return
		}
	}
	fail(w, 404, fmt.Errorf("找不到账号"))
}

func (s *server) apiRemoveAccount(w http.ResponseWriter, r *http.Request) {
	id := param(r, "id")
	var keep []config.Account
	for _, a := range s.env.Config.Accounts {
		if a.ID != id {
			keep = append(keep, a)
		}
	}
	s.env.Config.Accounts = keep
	if s.env.Config.CurrentAccount == id {
		s.env.Config.CurrentAccount = ""
	}
	if err := s.env.Save(); err != nil {
		fail(w, 500, err)
		return
	}
	ok(w, map[string]string{"status": "removed"})
}

func (s *server) apiSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		ok(w, s.env.Config)
		return
	}
	for _, k := range []string{"max_workers", "download_source", "default_ram", "java_path", "instance", "extra_jvm_args", "microsoft_client_id"} {
		v := param(r, k)
		if v == "" {
			continue
		}
		if err := setSetting(s.env, k, v); err != nil {
			fail(w, 400, err)
			return
		}
	}
	ok(w, s.env.Config)
}

func (s *server) apiPaths(w http.ResponseWriter, r *http.Request) {
	ok(w, map[string]any{
		"portable":   s.env.Portable,
		"data_dir":   s.env.DataDir,
		"versions":   s.env.Versions,
		"game_dir":   s.env.InstanceDir(),
		"logs":       s.env.Logs,
		"cache":      s.env.Cache,
		"mode":       s.mode,
		"version":    s.ver,
		"go":         runtime.Version(),
		"os_arch":    runtime.GOOS + "/" + runtime.GOARCH,
	})
}

func (s *server) apiMods(w http.ResponseWriter, r *http.Request) {
	ok(w, map[string]any{"dir": filepath.Join(s.env.InstanceDir(), "mods"), "files": mod.Installed(s.env)})
}

func (s *server) apiModToggle(w http.ResponseWriter, r *http.Request) {
	name := param(r, "name")
	disable := param(r, "disable") == "1" || param(r, "disable") == "true"
	if err := mod.Toggle(s.env, name, disable); err != nil {
		fail(w, 400, err)
		return
	}
	ok(w, map[string]string{"status": "ok"})
}

func (s *server) apiModDelete(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(param(r, "name"))
	p := filepath.Join(s.env.InstanceDir(), "mods", name)
	if name == "." || name == "/" || !strings.HasSuffix(strings.ToLower(name), ".jar") && !strings.HasPrefix(name, ".") {
		fail(w, 400, fmt.Errorf("文件名不合法"))
		return
	}
	if err := os.Remove(p); err != nil {
		fail(w, 500, err)
		return
	}
	ok(w, map[string]string{"status": "removed"})
}

func (s *server) apiModSearch(w http.ResponseWriter, r *http.Request) {
	q := param(r, "q", "query")
	loader := param(r, "loader")
	limit, _ := strconv.Atoi(param(r, "limit"))
	hits, err := mod.Search(r.Context(), s.client, q, param(r, "kind"), splitCSV(loader), limit)
	if err != nil {
		fail(w, 502, err)
		return
	}
	ok(w, hits)
}

func (s *server) apiModInstall(w http.ResponseWriter, r *http.Request) {
	slug := param(r, "project", "slug")
	files, err := mod.LatestFiles(r.Context(), s.client, slug, param(r, "version"), param(r, "loader"))
	if err != nil {
		fail(w, 502, err)
		return
	}
	if len(files) == 0 {
		fail(w, 404, fmt.Errorf("没有适配当前版本与加载器的文件"))
		return
	}
	idx, _ := strconv.Atoi(param(r, "index"))
	if idx < 0 || idx >= len(files) {
		idx = 0
	}
	f := files[idx]
	t := s.tm.Start("mod-install", "下载模组 "+f.Filename, func(t *task.Task) error {
		_, e := mod.Install(r.Context(), s.env, s.client, t, f)
		return e
	})
	ok(w, t)
}

func (s *server) apiLoader(w http.ResponseWriter, r *http.Request) {
	kind := param(r, "kind")
	mcID := param(r, "version")
	t := s.tm.Start("loader", "安装 "+kind+" for "+mcID, func(t *task.Task) error {
		switch kind {
		case "fabric":
			_, e := mod.InstallFabric(r.Context(), s.env, s.client, t, mcID)
			return e
		case "neoforge":
			_, e := mod.InstallNeoForge(r.Context(), s.env, s.client, t, mcID, param(r, "build"))
			return e
		}
		return fmt.Errorf("不支持的加载器 %q", kind)
	})
	ok(w, t)
}

func (s *server) apiPlan(w http.ResponseWriter, r *http.Request) {
	opt, err := s.options(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	jp := s.env.Config.JavaPath
	if jp == "" {
		if r2 := java.Pick(java.Detect(s.env), 21); r2 != nil {
			jp = r2.Path
		} else {
			fail(w, 400, fmt.Errorf("未找到可用 Java，请先在命令行执行 java ensure"))
			return
		}
	}
	plan, err := launch.Build(s.env, jp, opt)
	if err != nil {
		fail(w, 500, err)
		return
	}
	ok(w, plan)
}

func (s *server) apiLaunch(w http.ResponseWriter, r *http.Request) {
	if g := s.game; g != nil {
		g.mu.Lock()
		running := !g.done
		g.mu.Unlock()
		if running {
			fail(w, 409, fmt.Errorf("游戏已在运行"))
			return
		}
	}
	opt, err := s.options(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	cctx, cancel := context.WithCancel(context.Background())
	need := 21
	if v, err := version.LoadVersion(filepath.Join(s.env.VersionDir(opt.VersionID), opt.VersionID+".json")); err == nil {
		need = javaVersionOf(v.JavaVersion.Component)
	}
	t := s.tm.Start("launch", "准备启动 "+opt.VersionID, func(t *task.Task) error {
		jp, e := java.Ensure(cctx, s.env, s.client, t, need)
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
		g := &gameState{ver: opt.VersionID, acc: opt.Username, started: time.Now(), log: make([]string, 0, 512)}
		t.Logf("命令：%s", trunc(plan.String(), 400))
		cmd, e := plan.Run(cctx, func(line string) { g.append(line) })
		if e != nil {
			return e
		}
		g.cmd, g.pid = cmd, cmd.Process.Pid
		s.game = g
		go func() {
			err := cmd.Wait()
			g.mu.Lock()
			g.done = true
			if err != nil {
				g.err = err.Error()
			}
			g.mu.Unlock()
			cancel()
		}()
		t.Logf("游戏进程已启动（PID %d）", cmd.Process.Pid)
		return nil
	})
	ok(w, t)
}

func (s *server) apiStop(w http.ResponseWriter, r *http.Request) {
	g := s.game
	if g == nil {
		fail(w, 404, fmt.Errorf("没有运行中的游戏"))
		return
	}
	g.mu.Lock()
	done, pid := g.done, g.pid
	g.mu.Unlock()
	if done {
		ok(w, map[string]string{"status": "already"})
		return
	}
	if g.cmd != nil && g.cmd.Process != nil {
		_ = g.cmd.Process.Kill()
	}
	ok(w, map[string]any{"status": "killed", "pid": pid})
}

func (s *server) apiGameLog(w http.ResponseWriter, r *http.Request) {
	g := s.game
	if g == nil {
		ok(w, map[string]any{"lines": []string{}, "running": false})
		return
	}
	g.mu.Lock()
	since, _ := strconv.ParseInt(param(r, "since"), 10, 64)
	var out []string
	total := int64(len(g.log))
	if since < 0 || since > total {
		since = 0
	}
	if total-since > 400 {
		since = total - 400
	}
	out = append(out, g.log[since:]...)
	done := g.done
	err := g.err
	g.mu.Unlock()
	ok(w, map[string]any{"lines": out, "total": total, "running": !done, "done": done, "error": err,
		"pid": g.pid, "version": g.ver, "account": g.acc, "started": g.started.Unix()})
}

func (g *gameState) append(line string) {
	g.mu.Lock()
	g.log = append(g.log, line)
	if len(g.log) > 4000 {
		g.log = g.log[len(g.log)-4000:]
	}
	g.lines++
	g.mu.Unlock()
}

func (s *server) gameInfo() map[string]any {
	g := s.game
	if g == nil {
		return map[string]any{"running": false, "done": true, "lines": int64(0)}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return map[string]any{
		"running": !g.done, "done": g.done, "pid": g.pid, "version": g.ver,
		"account": g.acc, "lines": g.lines, "error": g.err, "started": g.started.Unix(),
		"uptime": time.Since(g.started).Seconds(),
	}
}

func (s *server) options(r *http.Request) (launch.Options, error) {
	opt := launch.Options{RAM: s.env.Config.DefaultRAM, GameDir: s.env.InstanceDir()}
	if v := param(r, "version"); v != "" {
		if err := version.ValidateID(v); err != nil {
			return opt, err
		}
		opt.VersionID = v
	} else {
		return opt, fmt.Errorf("请选择版本")
	}
	if n, err := strconv.Atoi(param(r, "ram")); err == nil && n >= 256 {
		opt.RAM = n
	}
	if d := param(r, "dir"); d != "" && filepath.IsAbs(d) {
		opt.GameDir = d
	}
	if srv := param(r, "server"); srv != "" {
		opt.Server, opt.QuickPlay = srv, true
	}
	acc := pickAccount(s.env, param(r, "account"))
	if acc == nil {
		return opt, fmt.Errorf("请先添加账号")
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

func javaVersionOf(comp string) int {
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

func setSetting(env *config.Env, key, val string) error {
	b, _ := json.Marshal(env.Config)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if _, okk := m[key]; !okk {
		return fmt.Errorf("未知设置项 %q", key)
	}
	if n, err := strconv.Atoi(val); err == nil {
		m[key] = n
	} else if key == "java_path" || key == "instance" {
		if !filepath.IsAbs(val) {
			return fmt.Errorf("%s 需要绝对路径", key)
		}
		m[key] = val
	} else {
		m[key] = val
	}
	nb, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(env.DataDir, "settings.json"), nb, 0o644); err != nil {
		return err
	}
	env.Config = env.Load()
	return nil
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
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

func diskFree(dir string) int64 {
	if _, err := os.Stat(dir); err != nil {
		return 0
	}
	var out []byte
	if runtime.GOOS == "windows" {
		out, _ = exec.Command("wmic", "logicaldisk", "get", "FreeSpace,DeviceID").Output()
	} else {
		out, _ = exec.Command("df", "-PB1", dir).Output()
	}
	fields := strings.Fields(string(out))
	for i := len(fields) - 1; i >= 0; i-- {
		if n, err := strconv.ParseInt(fields[i], 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
