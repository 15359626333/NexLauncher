//go:build full

// 界面侧的 AI 令牌管理端点。
//
// 这些路由挂在界面服务上（/api/agent/*），只用于本机界面读写令牌，
// 与 AI 调用的 /agent/* 接口分离：后者必须带令牌才可用。

package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"nexlauncher/agent"
	"nexlauncher/config"
)

// mountAgentUI 注册令牌管理路由。
func mountAgentUI(m *http.ServeMux, env *config.Env, store *agent.Store, ver, agentURL string, agentErr error) {
	h := func(fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
			}
			fn(w, r)
		}
	}
	m.HandleFunc("/api/agent/info", h(func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{
			"enabled":   agentErr == nil,
			"base":      agentURL,
			"port":      store.Port,
			"error":     "",
			"version":   ver,
			"scopes":    agent.ScopeDocs(),
			"presets":   agent.Preset,
			"tokens":    store.List(),
			"has_token": store.HasAny(),
		}
		if agentErr != nil {
			out["error"] = agentErr.Error()
		}
		_ = json.NewEncoder(w).Encode(out)
	}))

	m.HandleFunc("/api/agent/token", h(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.FormValue("name"))
		scopes := agentScopeParam(r)
		days, _ := strconv.Atoi(defaultStr(r.FormValue("days"), "0"))
		t, key, err := store.Issue(name, scopes, days)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = store.Save()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": t.ID, "name": t.Name, "scopes": t.Scopes, "key": key,
			"expires": t.Expires, "base": agentURL,
		})
	}))

	m.HandleFunc("/api/agent/config", h(func(w http.ResponseWriter, r *http.Request) {
		id := r.FormValue("id")
		if id == "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "缺少 id"})
			return
		}
		var err error
		switch {
		case r.FormValue("revoke") == "1":
			err = store.Revoke(id)
		case r.FormValue("delete") == "1":
			err = store.Delete(id)
		case r.FormValue("scopes") != "":
			err = store.Resize(id, agentScopeParam(r))
		default:
			err = store.Rename(id, r.FormValue("name"), r.FormValue("note"))
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = store.Save()
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "tokens": store.List()})
	}))

	m.HandleFunc("/api/agent/skill", h(func(w http.ResponseWriter, r *http.Request) {
		id := r.FormValue("id")
		t, ok := store.Find(id)
		if !ok || !t.Live() {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "令牌不存在或已失效，请先生成令牌"})
			return
		}
		key := r.FormValue("key") // 明文仅生成时返回，此处允许用户回填以渲染示例
		md := agent.SkillMarkdown(baseOr(agentURL, r), ver, t.Scopes)
		_ = json.NewEncoder(w).Encode(map[string]any{"skill": md, "key_hint": key != ""})
	}))

	m.HandleFunc("/api/agent/port", h(func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.FormValue("port"))
		if err != nil || n < 1024 || n > 65535 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "端口需在 1024-65535，改完需重启启动器生效"})
			return
		}
		store.Port = n
		if err := store.Save(); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "saved", "port": n, "restart_needed": true})
	}))
}

// agentScopeParam 解析 scope 参数（支持逗号分隔与 preset:<名>）。
func agentScopeParam(r *http.Request) []agent.Scope {
	raw := strings.TrimSpace(r.FormValue("scopes"))
	if raw == "" {
		raw = r.FormValue("preset")
	}
	if raw == "" {
		return []agent.Scope{agent.ScopeRead}
	}
	if preset, ok := agent.Preset[raw]; ok {
		return preset
	}
	var out []agent.Scope
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, agent.Scope(s))
		}
	}
	return out
}

func baseOr(fallback string, r *http.Request) string {
	if fallback != "" {
		return fallback
	}
	return fmt.Sprintf("http://%s", r.Host)
}

func defaultStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
