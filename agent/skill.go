// Skill 生成：按令牌已授予的权限范围，输出可直接交给 AI 的技能说明文本。
//
// 用法：用户在界面点「生成 AI 接入配置」，把输出的 SKILL.md 内容 + token
// 一起交给任意支持本地 HTTP 调用的 AI（或放进 ~/.claude/skills 等目录），
// AI 即可在该 token 的权限范围内驱动启动器。

package agent

import (
	"fmt"
	"sort"
	"strings"
)

// endpoint 描述一个接口。
type endpoint struct {
	Method string
	Path   string
	Scope  Scope
	Summary string
	Params string
	Curl   string
}

func (s *Server) endpoints() []endpoint {
	return []endpoint{
		{"GET", "/agent/capabilities", ScopeRead, "列出本令牌可用接口与全部权限说明（首次调用先读它）", "无", "{BASE}/agent/capabilities"},
		{"GET", "/agent/state", ScopeRead, "启动器总览：已装版本、当前账号、Java、游戏是否在跑、数据目录", "无", "{BASE}/agent/state"},
		{"GET", "/agent/versions", ScopeRead, "可安装的 Minecraft 版本列表（联网获取）", "filter=1.21  all=1  limit=60", "{BASE}/agent/versions?filter=1.21"},
		{"GET", "/agent/local", ScopeRead, "本地已安装版本（含所需 Java 与占用字节）", "无", "{BASE}/agent/local"},
		{"POST", "/agent/install", ScopeInstall, "安装游戏版本（jar+库+资源，断点续传与校验），异步任务", "version=1.21.4", "{BASE}/agent/install  body: version=1.21.4"},
		{"POST", "/agent/java", ScopeInstall, "确保 Java 就绪，缺失时自动下载运行时，异步任务", "version=1.21.4 或 major=21", "{BASE}/agent/java  body: version=1.21.4"},
		{"GET", "/agent/task", ScopeRead, "查询任务进度与日志（安装类接口返回 task_id 后用这个轮询）", "id=<task_id>", "{BASE}/agent/task?id=abc123"},
		{"GET", "/agent/tasks", ScopeRead, "列出全部任务", "无", "{BASE}/agent/tasks"},
		{"POST", "/agent/loader", ScopeInstall, "安装模组加载器，生成 <版本>-fabric 等继承版本，异步", "kind=fabric|neoforge  version=1.21.4", "{BASE}/agent/loader  body: kind=fabric&version=1.21.4"},
		{"GET", "/agent/mods", ScopeRead, "列出实例已安装模组", "无", "{BASE}/agent/mods"},
		{"GET", "/agent/mod/search", ScopeRead, "在 Modrinth 搜索模组，返回 project 标识", "q=sodium  loader=fabric  limit=20", "{BASE}/agent/mod/search?q=sodium&loader=fabric"},
		{"POST", "/agent/mod/install", ScopeInstall, "下载模组到实例 mods 目录，异步", "project=<slug>  version=1.21.4  loader=fabric", "{BASE}/agent/mod/install  body: project=sodium&version=1.21.4&loader=fabric"},
		{"POST", "/agent/mod/toggle", ScopeConfig, "启用/禁用模组（改名实现，可逆）", "name=<文件名>  disable=1", "{BASE}/agent/mod/toggle  body: name=X.jar&disable=1"},
		{"POST", "/agent/launch", ScopeLaunch, "启动游戏进程（需先安装版本并配置账号），异步", "version=1.21.4  ram=4096  server=地址(可选)  account=<id>(可选)", "{BASE}/agent/launch  body: version=1.21.4&ram=4096"},
		{"GET", "/agent/log", ScopeRead, "读取游戏实时日志（最多返回 500 行增量）", "since=<上次 total>", "{BASE}/agent/log?since=0"},
		{"POST", "/agent/stop", ScopeLaunch, "结束由本接口启动的游戏进程", "无", "{BASE}/agent/stop"},
		{"GET", "/agent/plan", ScopeLaunch, "只生成并返回启动命令与类路径，不实际启动（排查用）", "version=1.21.4", "{BASE}/agent/plan?version=1.21.4"},
		{"GET", "/agent/accounts", ScopeRead, "列出账号（令牌字段已脱敏，不会返回访问密钥）", "无", "{BASE}/agent/accounts"},
		{"POST", "/agent/account/offline", ScopeAccount, "添加离线账号", "name=Steve", "{BASE}/agent/account/offline  body: name=Steve"},
		{"POST", "/agent/account/use", ScopeAccount, "切换当前账号", "id=<account_id>", "{BASE}/agent/account/use  body: id=xxx"},
		{"POST", "/agent/account/microsoft", ScopeAccount, "发起微软登录：返回授权网址与一次性代码，必须由用户本人在浏览器完成", "无", "{BASE}/agent/account/microsoft"},
		{"GET", "/agent/account/microsoft", ScopeAccount, "轮询微软登录结果", "无", "{BASE}/agent/account/microsoft"},
		{"GET", "/agent/settings", ScopeRead, "读取设置（不含账号密钥）", "无", "{BASE}/agent/settings"},
		{"POST", "/agent/settings", ScopeConfig, "修改设置：JSON 对象，仅允许白名单键", "{\"download_source\":\"official\"}", "{BASE}/agent/settings  body: {\"max_workers\":16}"},
		{"POST", "/agent/uninstall", ScopeDelete, "删除已安装版本（不可逆）", "version=1.21.4", "{BASE}/agent/uninstall  body: version=1.21.4"},
		{"POST", "/agent/mod/delete", ScopeDelete, "删除模组文件（不可逆）", "name=<文件名>", "{BASE}/agent/mod/delete  body: name=X.jar"},
		{"GET", "/agent/modpack/info", ScopeRead, "读取 .mrpack 整合包信息（不下载）", "file=<绝对路径>", "{BASE}/agent/modpack/info?file=D:/a.mrpack"},
		{"POST", "/agent/modpack/import", ScopeInstall, "导入整合包（装版本+加载器+模组+覆盖），异步", "file=<绝对路径>  as=<名称>  overwrite=1", "{BASE}/agent/modpack/import  body: file=...&overwrite=1"},
		{"POST", "/agent/modpack/export", ScopeConfig, "把实例导出为 .mrpack", "version=1.21.4-fabric  name=名  out=<绝对路径>", "{BASE}/agent/modpack/export  body: version=...&out=..."},
		{"GET", "/agent/saves", ScopeRead, "列出实例存档", "dir=<实例目录>(可选)", "{BASE}/agent/saves"},
		{"POST", "/agent/saves/backup", ScopeConfig, "备份一个存档", "world=<存档名>  note=<备注>", "{BASE}/agent/saves/backup  body: world=新世界"},
		{"GET", "/agent/saves/backups", ScopeRead, "列出存档快照", "world=<存档名>(可选)", "{BASE}/agent/saves/backups"},
		{"POST", "/agent/saves/restore", ScopeDelete, "回滚存档到快照（回滚前自动存当前，不可逆需确认）", "world=存档名  backup=快照ID  confirm=1", "{BASE}/agent/saves/restore  body: world=..&backup=..&confirm=1"},
		{"GET", "/agent/servers", ScopeRead, "列出已装服务端及是否运行", "无", "{BASE}/agent/servers"},
		{"POST", "/agent/server/install", ScopeInstall, "下载官方服务端（自动生成 eula.txt），异步", "version=1.21.4  name=<名>  ram=2048", "{BASE}/agent/server/install  body: version=1.21.4"},
		{"POST", "/agent/server/accept", ScopeAccount, "同意 EULA（必须由用户明确授权，传 confirm=1）", "name=<名>  confirm=1", "{BASE}/agent/server/accept  body: name=..&confirm=1"},
		{"POST", "/agent/server/run", ScopeLaunch, "启动服务端进程（须先同意 EULA）", "name=<名>  ram=2048", "{BASE}/agent/server/run  body: name=.."},
		{"GET", "/agent/ping", ScopeRead, "探测服务器状态（Server List Ping）", "server=地址:端口", "{BASE}/agent/ping?server=mc.hypixel.net"},
		{"GET", "/agent/doctor", ScopeRead, "环境体检：内存/磁盘/Java/版本完整性问题清单", "无", "{BASE}/agent/doctor"},
		{"GET", "/agent/doctor/crash", ScopeRead, "分析最新（或指定）崩溃报告，给出原因与修复建议", "file=<绝对路径>(可选)  dir=<实例>(可选)", "{BASE}/agent/doctor/crash"},
	}
}

// endpointDocs 按令牌权限过滤接口说明。
func (s *Server) endpointDocs(t *Token) []map[string]any {
	out := make([]map[string]any, 0)
	for _, e := range s.endpoints() {
		avail := t.Allow(e.Scope)
		out = append(out, map[string]any{
			"method": e.Method, "path": e.Path, "scope": string(e.Scope),
			"summary": e.Summary, "params": e.Params, "available": avail,
		})
	}
	return out
}

// SkillMarkdown 生成 SKILL.md 文本。
func SkillMarkdown(base, ver string, scopes []Scope) string {
	allowed := map[Scope]bool{}
	for _, sc := range scopes {
		allowed[sc] = true
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: nexlauncher\n")
	b.WriteString("description: 通过本机 NexLauncher 的 HTTP 接口管理 Minecraft：查/装版本、装 Java 与模组加载器、搜索安装模组、启动与结束游戏、读取游戏日志、切换账号。当用户提到「启动 Minecraft」「开个我的世界」「装个模组/光影/ Sodium」「下载某版本」「游戏崩了看下日志」且本机运行着 NexLauncher 时使用。\n")
	b.WriteString("when_to_use: 用户要求操作 Minecraft 游戏本体、版本、模组或启动器设置，且已提供 NexLauncher 访问令牌时。\n")
	b.WriteString("effort: medium\n")
	b.WriteString("---\n\n")

	b.WriteString("# NexLauncher 控制技能\n\n")
	b.WriteString("用本机启动器的 HTTP 接口完成任务。所有请求都要带访问令牌。\n\n")
	b.WriteString("## 连接信息\n\n")
	b.WriteString(fmt.Sprintf("- Base URL：`%s`\n", base))
	b.WriteString(fmt.Sprintf("- 启动器版本：%s\n", ver))
	b.WriteString("- 认证请求头：`Authorization: Bearer <NEX_TOKEN>`（令牌由用户在本机界面生成后提供）\n")
	b.WriteString("- 监听地址仅为 `127.0.0.1`，因此必须在本机执行请求（用 curl / Invoke-RestMethod 均可）\n\n")
	b.WriteString("首次操作前先读能力清单，它会告诉你这个令牌能做哪些事：\n\n")
	b.WriteString(fmt.Sprintf("```\ncurl -s -H \"Authorization: Bearer $NEX_TOKEN\" %s/agent/capabilities\n```\n\n", base))

	// 按 scope 分组列出可用接口
	b.WriteString("## 本令牌可用的接口\n\n")
	b.WriteString("| 方法 | 路径 | 作用 | 参数 |\n|---|---|---|---|\n")
	for _, e := range (&Server{}).endpoints() {
		if !allowed[e.Scope] {
			continue
		}
		b.WriteString(fmt.Sprintf("| %s | `%s` | %s | %s |\n", e.Method, e.Path, e.Summary, e.Params))
	}
	missing := make([]string, 0)
	for _, sc := range AllScopes {
		if !allowed[sc] {
			missing = append(missing, string(sc))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		b.WriteString(fmt.Sprintf("\n未授予的权限：%s。调用对应接口会返回 `403`，此时**不要重试**，直接告诉用户需要在启动器界面里为该令牌勾选哪个权限。\n", strings.Join(missing, "、")))
	}

	b.WriteString(`
## 关键约定

1. **安装类接口是异步的**。` + "`POST /agent/install`" + `、` + "`/agent/java`" + `、` + "`/agent/loader`" + `、` + "`/agent/mod/install`" + `、` + "`/agent/launch`" + ` 立即返回 ` + "`task_id`" + `，需用 ` + "`GET /agent/task?id=...`" + ` 轮询。整轮安装通常要下载 200–400 MB，请耐心轮询（间隔 3–5 秒），**不要因为没立刻好就重复发起**，否则会造成并发重复下载。
2. **启动顺序**：确认版本已装（` + "`GET /agent/local`" + `）→ 有账号（` + "`GET /agent/accounts`" + `）→ ` + "`POST /agent/launch`" + `。Java 不用管，启动接口会自动准备。
3. **模组要先有加载器**。装模组的正确链路：` + "`POST /agent/loader`" + `（得到如 ` + "`1.21.4-fabric`" + ` 的版本）→ 用该新 ID 调 ` + "`POST /agent/mod/install`" + ` → 启动该新 ID。原版 ID 装模组不会生效。
4. **微软登录必须人来**。` + "`POST /agent/account/microsoft`" + ` 会返回网址与一次性代码，你只能把它显示给用户，让用户自己在浏览器完成，然后轮询 ` + "`GET /agent/account/microsoft`" + `。**禁止声称已替用户登录成功**。
5. **失败先看 error 字段**，中文描述，直接转述给用户即可，不要吞掉。

## 典型流程示例

安装并启动 1.21.4（含离线账号）：

` + "```bash" + `
T="$NEX_TOKEN"; H="Authorization: Bearer $T"; B="` + base + `"
# 1. 看本地有什么
curl -s -H "$H" "$B/agent/local"
# 2. 没有就装（异步）
curl -s -X POST -H "$H" -d "version=1.21.4" "$B/agent/install"
# 3. 轮询进度直到 status=done
curl -s -H "$H" "$B/agent/task?id=<上一步的 task_id>"
# 4. 没账号就先建一个
curl -s -X POST -H "$H" -d "name=Steve" "$B/agent/account/offline"
# 5. 启动
curl -s -X POST -H "$H" -d "version=1.21.4&ram=4096" "$B/agent/launch"
# 6. 想看是否崩了
curl -s -H "$H" "$B/agent/log?since=0"
` + "```" + `

装 Fabric 模组（示例 Sodium）：

` + "```bash" + `
curl -s -X POST -H "$H" -d "kind=fabric&version=1.21.4" "$B/agent/loader"   # 轮询完成
curl -s -H "$H" "$B/agent/mod/search?q=sodium&loader=fabric"                  # 取 project 标识
curl -s -X POST -H "$H" -d "project=sodium&version=1.21.4&loader=fabric" "$B/agent/mod/install"
curl -s -X POST -H "$H" -d "version=1.21.4-fabric" "$B/agent/launch"
` + "```" + `

## 安全边界（必须遵守）

- 你调用的是**用户本机的真实程序**，写操作会改磁盘、启动进程。范围之外的需求先问用户。
- ` + "`/agent/uninstall`" + `、` + "`/agent/mod/delete`" + ` 会**永久删除文件且不可恢复**：执行前必须向用户复述将要删除的具体对象并得到明确同意。
- 不要为了「试试看」批量调用写接口；不要修改 ` + "`/agent/settings`" + ` 里与当前任务无关的项。
- 令牌是敏感凭据：**不要**把令牌写进任何会提交到远端的地方（代码仓库、日志文件、公开页面、聊天截图）。它等同于本机的启动器控制权。
- 游戏窗口、账号密码、微软授权都只能由用户本人操作；你的职责是把网址和代码交给用户、然后核对结果。
- 接口不会返回账号访问密钥；如果用户索要密钥，说明设计上拿不到。
`)
	return b.String()
}
