// agent 子命令：在本机签发/管理 AI 访问令牌，并单独启动 AI 接口。
// 便携版与 net 版（无图形界面）也能完整使用这套能力。
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"nexlauncher/agent"
	"nexlauncher/config"
	"nexlauncher/task"
)

func cmdAgent(ctx context.Context, env *config.Env, tm *task.Manager, a *parsedArgs) error {
	store := agent.OpenStore(env)
	sub := a.sub()
	if sub == "" {
		sub = "list"
	}
	switch sub {
	case "list":
		return agentList(store)
	case "new", "add", "issue":
		return agentNew(env, store, a)
	case "show":
		return agentShow(store, a)
	case "revoke":
		return agentRevoke(store, a)
	case "delete", "rm":
		return agentDelete(store, a)
	case "scopes":
		return agentScopes()
	case "serve":
		return agentServe(ctx, env, tm, store, a)
	case "skill":
		return agentSkill(env, store, a)
	case "port":
		return agentPort(store, a)
	default:
		return fmt.Errorf("未知子命令 %q（可用：list / new / show / revoke / delete / scopes / serve / skill / port）", sub)
	}
}

func agentList(store *agent.Store) error {
	ts := store.List()
	if len(ts) == 0 {
		fmt.Println("尚未签发任何 AI 令牌。")
		fmt.Println("创建：nexlauncher agent new --name 我的AI --scopes read,install,launch")
		return nil
	}
	fmt.Printf("AI 访问令牌（端口 %d）\n\n", store.Port)
	fmt.Printf("  %-14s %-16s %-9s %-28s %s\n", "ID", "名称", "状态", "权限", "使用情况")
	for _, t := range ts {
		st := "有效"
		switch {
		case t.Revoked:
			st = "已撤销"
		case t.Expired():
			st = "已过期"
		}
		use := fmt.Sprintf("%d 次", t.UseCount)
		if !t.LastUse.IsZero() {
			use += "，最近 " + t.LastUse.Format("01-02 15:04")
		}
		exp := ""
		if !t.Expires.IsZero() {
			exp = " 到期 " + t.Expires.Format("2006-01-02")
		}
		fmt.Printf("  %-14s %-16s %-9s %-28s %s%s\n", t.ID, trunc(t.Name, 14), st, strings.Join(scopeStr(t.Scopes), ","), use, exp)
	}
	fmt.Println("\n令牌原文只在创建时显示一次，此处无法找回；如需新令牌请重新签发。")
	return nil
}

func scopeStr(in []agent.Scope) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, string(s))
	}
	return out
}

func agentNew(env *config.Env, store *agent.Store, a *parsedArgs) error {
	rest := a.rest()
	name := strings.TrimSpace(a.get("name"))
	if name == "" && len(rest) > 0 {
		name = rest[0]
	}
	scopes := agentScopesFrom(a)
	days, _ := strconv.Atoi(defaultArg(a.get("days"), "0"))
	t, key, err := store.Issue(name, scopes, days)
	if err != nil {
		return err
	}
	if err := store.Save(); err != nil {
		return fmt.Errorf("令牌已生成但保存失败：%w", err)
	}
	fmt.Println("已签发 AI 访问令牌：")
	fmt.Printf("  ID     %s\n", t.ID)
	fmt.Printf("  名称   %s\n", t.Name)
	fmt.Printf("  权限   %s\n", strings.Join(scopeStr(t.Scopes), ", "))
	if !t.Expires.IsZero() {
		fmt.Printf("  到期   %s\n", t.Expires.Format("2006-01-02 15:04"))
	}
	fmt.Printf("  令牌   %s\n\n", key)
	fmt.Println("⚠ 令牌原文仅此一次显示，请立即保存。它等同于本机启动器的操作权限（限定在已授予范围内）。")
	fmt.Println("\n下一步：把下面这条命令的输出连同令牌一起交给 AI，即可让 AI 驱动启动器：")
	fmt.Printf("  nexlauncher agent skill --id %s --show-token\n", t.ID)
	fmt.Printf("\n启动 AI 接口：nexlauncher agent serve\n接口地址：http://127.0.0.1:%d/agent/capabilities\n", store.Port)
	_ = env
	return nil
}

func agentScopesFrom(a *parsedArgs) []agent.Scope {
	if raw := a.get("preset"); raw != "" {
		if p, ok := agent.Preset[raw]; ok {
			return p
		}
	}
	raw := a.get("scopes")
	if raw == "" {
		raw = strings.Join(a.rest(), ",")
	}
	var out []agent.Scope
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, agent.Scope(s))
		}
	}
	if len(out) == 0 {
		out = []agent.Scope{agent.ScopeRead}
	}
	return out
}

func defaultArg(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func agentShow(store *agent.Store, a *parsedArgs) error {
	rest := a.rest()
	if len(rest) == 0 {
		return fmt.Errorf("请提供令牌 ID")
	}
	t, ok := store.Find(rest[0])
	if !ok {
		return fmt.Errorf("找不到令牌 %s", rest[0])
	}
	st := "有效"
	switch {
	case t.Revoked:
		st = "已撤销"
	case t.Expired():
		st = "已过期"
	}
	fmt.Printf("ID     %s\n名称   %s\n状态   %s\n权限   %s\n创建   %s\n使用   %d 次\n",
		t.ID, t.Name, st, strings.Join(scopeStr(t.Scopes), ", "), t.Created.Format("2006-01-02 15:04"), t.UseCount)
	if !t.LastUse.IsZero() {
		fmt.Printf("最近   %s\n", t.LastUse.Format("2006-01-02 15:04"))
	}
	if !t.Expires.IsZero() {
		fmt.Printf("到期   %s\n", t.Expires.Format("2006-01-02 15:04"))
	}
	if t.Note != "" {
		fmt.Printf("备注   %s\n", t.Note)
	}
	fmt.Printf("前缀   %s（令牌原文不可找回）\n", t.Prefix)
	return nil
}

func agentRevoke(store *agent.Store, a *parsedArgs) error {
	rest := a.rest()
	if len(rest) == 0 {
		return fmt.Errorf("请提供令牌 ID")
	}
	if err := store.Revoke(rest[0]); err != nil {
		return err
	}
	if err := store.Save(); err != nil {
		return err
	}
	fmt.Printf("已撤销令牌 %s（立即失效，无法恢复，可删除后重新签发）\n", rest[0])
	return nil
}

func agentDelete(store *agent.Store, a *parsedArgs) error {
	rest := a.rest()
	if len(rest) == 0 {
		return fmt.Errorf("请提供令牌 ID")
	}
	if !a.has("yes") {
		return fmt.Errorf("删除令牌记录需追加 --yes 确认")
	}
	if err := store.Delete(rest[0]); err != nil {
		return err
	}
	return store.Save()
}

func agentScopes() error {
	fmt.Println("可用权限范围：")
	for _, s := range agent.ScopeDocs() {
		tag := "常规"
		if s.Risky {
			tag = "受限"
		}
		fmt.Printf("  %-9s [%s] %s\n            %s\n", s.Scope, tag, s.Title, s.Description)
	}
	fmt.Println("\n预置组合：")
	names := agent.PresetNames()
	sort.Strings(names)
	for _, n := range names {
		fmt.Printf("  %-10s %s\n", n, strings.Join(scopeStr(agent.Preset[n]), ", "))
	}
	fmt.Println("\n说明：授予任意写权限时会自动附带 read。")
	return nil
}

func agentPort(store *agent.Store, a *parsedArgs) error {
	rest := a.rest()
	if len(rest) == 0 {
		fmt.Printf("当前 AI 接口端口：%d（配置文件 %s）\n", store.Port, "agent-tokens.json")
		return nil
	}
	n, err := strconv.Atoi(rest[0])
	if err != nil || n < 1024 || n > 65535 {
		return fmt.Errorf("端口需在 1024-65535")
	}
	store.Port = n
	if err := store.Save(); err != nil {
		return err
	}
	fmt.Printf("已设置 AI 接口端口：%d\n", n)
	return nil
}

func agentServe(ctx context.Context, env *config.Env, tm *task.Manager, store *agent.Store, a *parsedArgs) error {
	if !store.HasAny() {
		return fmt.Errorf("尚无有效令牌，出于安全不启动接口。请先执行：nexlauncher agent new --name 我的AI --preset manage")
	}
	as := agent.NewServer(env, tm, store, Version)
	url, err := as.Serve(ctx, store.Port)
	if err != nil {
		return fmt.Errorf("AI 接口启动失败：%w", err)
	}
	fmt.Printf("NexLauncher AI 接口已启动：%s\n", url)
	fmt.Printf("  能力清单：%s/agent/capabilities\n", url)
	fmt.Printf("  技能文档：%s/agent/skill\n", url)
	fmt.Printf("  有效令牌：%d 条（执行 nexlauncher agent list 查看）\n", len(store.List()))
	fmt.Printf("  监听范围：仅 127.0.0.1（外部设备无法访问）\n")
	fmt.Println("\n按 Ctrl+C 退出。命令行模式继续可用，另开一个终端窗口即可。")

	// 定期落盘使用计数
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	<-ctx.Done()
	_ = store.Save()
	fmt.Println("\nAI 接口已停止。")
	return nil
}

func agentSkill(env *config.Env, store *agent.Store, a *parsedArgs) error {
	rest := a.rest()
	id := ""
	if len(rest) > 0 {
		id = rest[0]
	}
	if id == "" {
		id = a.get("id")
	}
	if id == "" {
		ts := store.List()
		for _, t := range ts {
			if t.Live() {
				id = t.ID
				break
			}
		}
	}
	if id == "" {
		return fmt.Errorf("没有可用令牌。先执行：nexlauncher agent new --name 我的AI --preset manage")
	}
	t, ok := store.Find(id)
	if !ok {
		return fmt.Errorf("找不到令牌 %s", id)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", store.Port)
	md := agent.SkillMarkdown(base, Version, t.Scopes)

	if a.has("show-token") {
		fmt.Println("⚠ 令牌原文无法找回（只存哈希）。请按下面方式把令牌交给 AI：")
		fmt.Println("   在环境变量或对话里单独提供 NEX_TOKEN，不要写进会提交到远端的文件。")
		fmt.Println("   如需重新获取，请撤销本令牌并签发新的。")
		fmt.Println()
	}
	if out := a.get("out"); out != "" {
		abs, err := filepath.Abs(out)
		if err != nil {
			return err
		}
		if err := os.WriteFile(abs, []byte(md), 0o644); err != nil {
			return err
		}
		fmt.Printf("技能说明已写入：%s\n\n把它连同令牌交给 AI 即可。令牌 ID %s，权限 %s\n",
			abs, t.ID, strings.Join(scopeStr(t.Scopes), ", "))
		return nil
	}
	fmt.Println(md)
	fmt.Printf("\n<!-- 令牌 ID：%s；权限：%s；接口地址：%s -->\n", t.ID, strings.Join(scopeStr(t.Scopes), ", "), base)
	return nil
}
