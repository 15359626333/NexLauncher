---
name: nexlauncher
description: 通过本机 NexLauncher 的 HTTP 接口管理 Minecraft：查/装版本、装 Java 与模组加载器、整合包导入导出、模组搜索安装、存档备份回滚、服务端管理与开服、服务器 Ping、启动/停止游戏、读日志、环境体检与崩溃分析。当用户要「启动 Minecraft」「装某版本/模组/整合包」「游戏崩了看日志」「开个服务器」且本机运行着 NexLauncher 时使用。
when_to_use: 用户要求操作 Minecraft 游戏本体、版本、模组、整合包、存档或服务器，且已提供 NexLauncher 访问令牌与接口地址时。
effort: medium
---

# 控制本机 NexLauncher

通过启动器暴露的本地 HTTP 接口完成任务。所有请求都要带访问令牌。

## 连接信息（使用前先向用户索取这两项）

- Base URL：`http://127.0.0.1:<端口>`（默认端口 38484；必须在本机执行请求）
- 认证请求头：`Authorization: Bearer <NEX_TOKEN>`
- 令牌与端口由用户在本机界面「AI 接入」面板或 `nexlauncher agent` 命令生成

首次调用先读能力清单，它会告诉你这个令牌能做哪些事：

```bash
curl -s -H "Authorization: Bearer $NEX_TOKEN" http://127.0.0.1:38484/agent/capabilities
```

## 权限范围（scope）

令牌带一组 scope，接口按 scope 鉴权，越权返回 `403` 并在 `need_scope` 指明缺哪项：

| scope | 能做 |
|---|---|
| `read` | 查询状态、版本列表、已装、任务进度、模组/存档列表、日志、体检 |
| `install` | 安装游戏版本 / Java / 加载器 / 模组 / 整合包导入 / 服务端下载（联网+写盘，耗时） |
| `launch` | 启动游戏、结束游戏、开服、生成启动命令 |
| `account` | 新增离线账号、切换账号、发起微软登录、同意 EULA |
| `config` | 改设置、模组启用禁用、整合包导出、存档备份 |
| `delete` | 卸载版本、删除模组文件、回滚存档（不可逆） |

遇到 `403` **不要重试**，直接告诉用户需要在令牌上补勾哪个 scope。

## 关键接口

| 方法 | 路径 | 作用 | 主要参数 |
|---|---|---|---|
| GET | `/agent/capabilities` | 可用接口与权限 | — |
| GET | `/agent/state` | 总览 | — |
| GET | `/agent/versions` | 可装版本列表（联网） | `filter` `all` `limit` |
| GET | `/agent/local` | 本地已装版本 | — |
| POST | `/agent/install` | 安装版本（异步） | `version` |
| POST | `/agent/java` | 准备 Java（异步） | `version` 或 `major` |
| GET | `/agent/task` | 查任务进度 | `id` |
| POST | `/agent/loader` | 装 Fabric/NeoForge（异步） | `kind` `version` |
| GET | `/agent/mod/search` | Modrinth 搜模组 | `q` `loader` |
| POST | `/agent/mod/install` | 装模组（异步） | `project` `version` `loader` |
| GET | `/agent/modpack/info` | 读整合包信息 | `file`(绝对路径) |
| POST | `/agent/modpack/import` | 导入整合包（异步） | `file` `as` `overwrite` |
| GET | `/agent/saves` | 列存档 | `dir` |
| POST | `/agent/saves/backup` | 备份存档 | `world` `note` |
| POST | `/agent/saves/restore` | 回滚存档（不可逆，需确认） | `world` `backup` `confirm=1` |
| POST | `/agent/server/install` | 下载服务端（异步） | `version` `name` |
| POST | `/agent/server/accept` | 同意 EULA（需用户授权） | `name` `confirm=1` |
| POST | `/agent/server/run` | 开服 | `name` `ram` |
| GET | `/agent/ping` | 探测服务器 | `server` |
| GET | `/agent/doctor` | 环境体检 | — |
| GET | `/agent/doctor/crash` | 崩溃分析 | `file` `dir` |
| POST | `/agent/launch` | 启动游戏（异步） | `version` `ram` `server` `account` |
| POST | `/agent/stop` | 停止游戏 | — |
| GET | `/agent/log` | 游戏日志 | `since` |
| GET | `/agent/plan` | 只生成启动命令不启动 | `version` |
| POST | `/agent/account/offline` | 加离线账号 | `name` |
| POST | `/agent/account/use` | 切换账号 | `id` |
| POST | `/agent/account/microsoft` | 发起微软登录 | — |
| GET | `/agent/account/microsoft` | 轮询登录结果 | — |
| POST | `/agent/uninstall` | 删版本（不可逆） | `version` |
| POST | `/agent/mod/delete` | 删模组（不可逆） | `name` |

## 工作流约定

1. **异步任务**：`install` / `java` / `loader` / `mod/install` / `modpack/import` / `server/install` / `launch` 立即返回 `task_id`，用 `GET /agent/task?id=` 轮询（间隔 3–5 秒）到 `status=done`。整轮可能下载数百 MB，**不要因慢就重复发起**。
2. **启动顺序**：确认版本已装（`local`）→ 有账号（`accounts`）→ `launch`。Java 会自动准备，无需手动管。
3. **模组要先有加载器**：`loader`（得到如 `1.21.4-fabric`）→ 用该新 ID `mod/install` → 启动该新 ID。原版 ID 装模组不生效。
4. **整合包**：`modpack/import` 一条命令即完成「装版本+装加载器+下模组+放覆盖」。
5. **微软登录必须人来**：`account/microsoft` 返回网址与一次性代码，你只能转给用户，由用户在浏览器完成，再轮询 `GET /agent/account/microsoft`。**禁止谎称已替用户登录**。
6. **失败直接转述** `error` 字段（中文），不要吞掉或反复试。

## 安全边界（必须遵守）

- 你调用的是用户本机的真实程序，写操作会改磁盘、起进程。范围外的需求先问用户。
- `uninstall` / `mod/delete` / `saves/restore` **不可逆**：执行前必须复述将删除/覆盖的具体对象并获用户同意；`saves/restore` 需带 `confirm=1`（系统会自动先备份当前）。
- **EULA**：开服前 `server/accept` 必须由用户明确同意 Mojang EULA，带 `confirm=1`。
- 令牌是敏感凭据：**不要**写进任何会提交到远端的地方（仓库、日志、公开页面、截图）。
- 不要为「试试看」批量调写接口；不要改与当前任务无关的设置。
- 接口设计上不会返回游戏账号密钥；用户索要密钥时说明拿不到。

## 典型示例

安装并启动 1.21.4：

```bash
T="$NEX_TOKEN"; H="Authorization: Bearer $T"; B=http://127.0.0.1:38484
curl -s -H "$H" "$B/agent/local"
curl -s -X POST -H "$H" -d "version=1.21.4" "$B/agent/install"      # 轮询 task_id
curl -s -X POST -H "$H" -d "name=Steve" "$B/agent/account/offline"
curl -s -X POST -H "$H" -d "version=1.21.4&ram=4096" "$B/agent/launch"
curl -s -H "$H" "$B/agent/log?since=0"
```

导入整合包：

```bash
curl -s -H "$H" "$B/agent/modpack/info?file=D:/packs/fabric.mrpack"
curl -s -X POST -H "$H" -d "file=D:/packs/fabric.mrpack&overwrite=1" "$B/agent/modpack/import"
curl -s -X POST -H "$H" -d "version=<导入返回的版本>&ram=6144" "$B/agent/launch"
```
