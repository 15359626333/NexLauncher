// AI 接入接口：受令牌与权限范围保护的本地 HTTP API。
//
// 鉴权：请求头 Authorization: Bearer <token>，或 X-Nex-Token: <token>
// 只绑定 127.0.0.1，绝不监听外部地址。

package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"nexlauncher/auth"
	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
)

// Server 是 AI 接口服务。
type Server struct {
	env    *config.Env
	tm     *task.Manager
	store  *Store
	ver    string
	client *dl.Client

	mu       sync.Mutex
	running  *gameProc
	servers  map[string]*serverProc
	limiter  map[string]*bucket
	device   *auth.Device
	lastMSGE string
}

type bucket struct {
	count int
	reset time.Time
}

type gameProc struct {
	cmd     *exec.Cmd
	pid     int
	ver     string
	acc     string
	log     []string
	started time.Time
	done    bool
	err     string
	mu      sync.Mutex
}

// NewServer 创建 AI 接口服务。
func NewServer(env *config.Env, tm *task.Manager, store *Store, ver string) *Server {
	return &Server{
		env: env, tm: tm, store: store, ver: ver,
		client: dl.New(env.Config.MaxWorkers, env.Config.DownloadSource),
		limiter: map[string]*bucket{},
		servers: map[string]*serverProc{},
	}
}

// Routes 注册路由。
func (s *Server) Routes(m *http.ServeMux) {
	guard := func(scope Scope, h func(http.ResponseWriter, *http.Request, *Token)) http.HandlerFunc {
		return s.auth(scope, h)
	}
	m.HandleFunc("GET /agent/capabilities", guard(ScopeRead, s.hCapabilities))
	m.HandleFunc("GET /agent/skill", guard(ScopeRead, s.hSkill))
	m.HandleFunc("GET /agent/state", guard(ScopeRead, s.hState))
	m.HandleFunc("GET /agent/versions", guard(ScopeRead, s.hVersions))
	m.HandleFunc("GET /agent/local", guard(ScopeRead, s.hLocal))
	m.HandleFunc("POST /agent/install", guard(ScopeInstall, s.hInstall))
	m.HandleFunc("POST /agent/java", guard(ScopeInstall, s.hJava))
	m.HandleFunc("GET /agent/tasks", guard(ScopeRead, s.hTasks))
	m.HandleFunc("GET /agent/task", guard(ScopeRead, s.hTask))
	m.HandleFunc("POST /agent/loader", guard(ScopeInstall, s.hLoader))
	m.HandleFunc("GET /agent/mods", guard(ScopeRead, s.hMods))
	m.HandleFunc("GET /agent/mod/search", guard(ScopeRead, s.hModSearch))
	m.HandleFunc("POST /agent/mod/install", guard(ScopeInstall, s.hModInstall))
	m.HandleFunc("POST /agent/mod/toggle", guard(ScopeConfig, s.hModToggle))
	m.HandleFunc("POST /agent/launch", guard(ScopeLaunch, s.hLaunch))
	m.HandleFunc("POST /agent/stop", guard(ScopeLaunch, s.hStop))
	m.HandleFunc("GET /agent/log", guard(ScopeRead, s.hLog))
	m.HandleFunc("GET /agent/plan", guard(ScopeLaunch, s.hPlan))
	m.HandleFunc("GET /agent/accounts", guard(ScopeRead, s.hAccounts))
	m.HandleFunc("POST /agent/account/offline", guard(ScopeAccount, s.hAddOffline))
	m.HandleFunc("POST /agent/account/use", guard(ScopeAccount, s.hUseAccount))
	m.HandleFunc("POST /agent/account/microsoft", guard(ScopeAccount, s.hMSStart))
	m.HandleFunc("GET /agent/account/microsoft", guard(ScopeAccount, s.hMSPoll))
	m.HandleFunc("GET /agent/settings", guard(ScopeRead, s.hSettings))
	m.HandleFunc("POST /agent/settings", guard(ScopeConfig, s.hSetSettings))
	m.HandleFunc("POST /agent/uninstall", guard(ScopeDelete, s.hUninstall))
	m.HandleFunc("POST /agent/mod/delete", guard(ScopeDelete, s.hModDelete))

	// 整合包
	m.HandleFunc("GET /agent/modpack/info", guard(ScopeRead, s.hModpackInfo))
	m.HandleFunc("POST /agent/modpack/import", guard(ScopeInstall, s.hModpackImport))
	m.HandleFunc("POST /agent/modpack/export", guard(ScopeConfig, s.hModpackExport))
	// 存档
	m.HandleFunc("GET /agent/saves", guard(ScopeRead, s.hSaves))
	m.HandleFunc("POST /agent/saves/backup", guard(ScopeConfig, s.hSaveBackup))
	m.HandleFunc("GET /agent/saves/backups", guard(ScopeRead, s.hSaveBackups))
	m.HandleFunc("POST /agent/saves/restore", guard(ScopeDelete, s.hSaveRestore))
	// 服务端
	m.HandleFunc("GET /agent/servers", guard(ScopeRead, s.hServers))
	m.HandleFunc("POST /agent/server/install", guard(ScopeInstall, s.hServerInstall))
	m.HandleFunc("POST /agent/server/accept", guard(ScopeAccount, s.hServerAccept))
	m.HandleFunc("POST /agent/server/run", guard(ScopeLaunch, s.hServerRun))
	m.HandleFunc("GET /agent/ping", guard(ScopeRead, s.hPing))
	// 诊断
	m.HandleFunc("GET /agent/doctor", guard(ScopeRead, s.hDoctor))
	m.HandleFunc("GET /agent/doctor/crash", guard(ScopeRead, s.hDoctorCrash))
}

// ---- 鉴权与限流 ----

func (s *Server) auth(scope Scope, h func(http.ResponseWriter, *http.Request, *Token)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Powered-By", "NexLauncher Agent API")
		key := bearer(r)
		if key == "" {
			s.err(w, http.StatusUnauthorized, "缺少访问令牌。请在请求头加 Authorization: Bearer <token>", "")
			return
		}
		t, ok := s.store.Authenticate(key)
		if !ok {
			s.err(w, http.StatusUnauthorized, "令牌无效、已撤销或已过期", "")
			return
		}
		if !t.Allow(scope) {
			s.err(w, http.StatusForbidden, fmt.Sprintf("该令牌缺少 %q 权限，无法执行此操作", scope), string(scope))
			return
		}
		if !s.allow(t.ID) {
			s.err(w, http.StatusTooManyRequests, "请求过于频繁，请稍后再试", "")
			return
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
		}
		h(w, r, t)
	}
}

func bearer(r *http.Request) string {
	if v := r.Header.Get("Authorization"); v != "" {
		if len(v) > 7 && strings.EqualFold(v[:7], "bearer ") {
			return strings.TrimSpace(v[7:])
		}
		return strings.TrimSpace(v)
	}
	if v := r.Header.Get("X-Nex-Token"); v != "" {
		return strings.TrimSpace(v)
	}
	return r.URL.Query().Get("token")
}

// 每令牌每分钟允许的请求数。
const rateLimit = 240

func (s *Server) allow(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.limiter[id]
	now := time.Now()
	if !ok || now.Sub(b.reset) > time.Minute {
		s.limiter[id] = &bucket{count: 1, reset: now}
		return true
	}
	b.count++
	return b.count <= rateLimit
}

// ---- 响应工具 ----

func (s *Server) err(w http.ResponseWriter, code int, msg, need string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "need_scope": need})
}

func jsonOK(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

func p(r *http.Request, keys ...string) string {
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

func pbool(r *http.Request, k string) bool {
	v := strings.ToLower(p(r, k))
	return v == "1" || v == "true" || v == "yes"
}

func pint(r *http.Request, k string) int {
	var v int
	_, _ = fmt.Sscanf(p(r, k), "%d", &v)
	return v
}
