# NexLauncher

> 用 Go 编写的 Windows 原生 Minecraft 启动器。单文件 exe，无运行库依赖，开箱即玩。

一个把「装好即用」放在首位的启动器：**下载、校验、续传、Java 适配、微软登录、模组生态**全部内建，
不预装 Java 也能直接进游戏。所有功能同时提供**图形界面**与**命令行**两套等价入口。

## 特性

| 能力 | 说明 |
|---|---|
| 原生单文件 | Go 编译，约 2.5 MB（UPX 后），不需要 .NET / VC++ 运行库 |
| 断点续传下载 | 并发 + Range 续传 + sha1 逐文件校验，中断重跑不重复下载 |
| Java 自动适配 | 扫描本机 Java；缺失时自动下载运行时（Mojang 清单地址优先，Adoptium Temurin 兜底，按版本选 Java 8/16/17/21） |
| 微软正式登录 | 设备码流程（Device Code），无需内嵌浏览器，令牌仅存本机 |
| 离线账号 | 复刻 Mojang 离线 UUID 算法，本地存档/离线服务器可用 |
| 模组生态 | Fabric / NeoForge 一键安装；Modrinth 检索与安装；模组启用/禁用 |
| 整合包 | 导入/导出 Modrinth .mrpack（自动装版本+加载器+模组+覆盖文件） |
| 存档管理 | 查看存档、zip 快照备份、一键回滚（回滚前自动存当前） |
| 服务端 | 下载官方服务端、EULA 门禁、开服、Server List Ping 探测（版本/延迟/人数/MOTD） |
| 环境体检 | doctor 命令查内存/磁盘/Java/版本完整性；崩溃报告分析给出原因与修复建议 |
| **AI 接入** | 软件内签发带权限范围的访问令牌，配套自动生成 SKILL.md，交给 AI 即可驱动启动器 |
| 版本继承 | Forge 类继承版本自动补齐父版本依赖，不污染原版文件 |
| 便携模式 | 目录内放置标记文件即可把所有数据锁在 exe 同级，拷到 U 盘继续用 |
| 安全防护 | 版本 ID / zip 路径校验防穿越；注入 `log4j2.formatMsgNoLookups`；令牌只存哈希 |
| 双入口 | 双击开界面；命令行等价能力便于脚本化与服务器批量部署 |

## AI 接入（独有能力）

在软件里签发一个 **带权限范围（scope）的访问令牌**，把令牌和自动生成的 SKILL.md 一起交给任意支持本地 HTTP 调用的 AI，AI 就能在你授权的范围内驱动启动器——查版本、装游戏、装模组、整合包导入、开存档备份、开服、读崩溃日志。

```powershell
# 1. 签发一个只允许「读取 + 安装」的令牌（可随时撤销）
.\nexlauncher.exe agent new --name 我的AI --preset manage
# 2. 启动 AI 接口（仅监听 127.0.0.1:38484）
.\nexlauncher.exe agent serve
# 3. 生成技能说明文本，连同令牌交给 AI
.\nexlauncher.exe agent skill --id <令牌ID>
```

权限范围：`read` / `install` / `launch` / `account` / `config` / `delete`，逐级收紧；破坏性接口（删除、回滚、同意 EULA）额外要求 `confirm=1`。安全边界：令牌磁盘仅存 SHA-256 哈希、只绑回环地址、每令牌限流、任何接口都不会返回账号访问密钥。界面「AI 接入」面板可图形化完成同样操作。

## 下载

到 [Releases](../../releases) 页面选择需要的组合。命名规则：

```
nexlauncher-<版本>-cli-<构建><压缩>.exe        命令版（单文件，直接命令行）
NexLauncher-<版本>-setup-<构建><压缩>.exe     install 版（安装向导 + 卸载器）
NexLauncher-<版本>-portable-<构建><压缩>.zip  便携版（解压即用，数据同目录）
nexlauncher-<版本>.exe                        默认构建（full / 未压缩）
SHA256SUMS.txt                                所有产物的校验和
```

- `<构建>` = `full`（含图形界面）或 `net`（纯命令行，体积最小）
- `<压缩>` = 留空（原始）或 `-upx`（UPX --best --lzma 压缩，约减到 32%）

**不知道该选哪个**：下载 `NexLauncher-<版本>-setup-full.exe` 安装，或 `NexLauncher-<版本>-portable-full.zip` 解压即用。

### 校验下载

```powershell
Get-FileHash .\NexLauncher-1.0.0-setup-full.exe -Algorithm SHA256
```

与 `SHA256SUMS.txt` 对比一致即可。

## 快速开始

### 图形界面

双击 `nexlauncher.exe` → 浏览器自动打开界面 → 添加账号 → 选版本 → 安装 → 启动。

界面包含：概览、版本管理（在线列表/本地列表/安装进度）、模组（Modrinth 搜索 + 已装管理）、账号（微软登录 + 离线）、启动（内存/直连服务器/实时日志）、设置。

### 命令行

```powershell
.\nexlauncher.exe version list --all            # 查看可安装版本
.\nexlauncher.exe install 1.21.4 --wait          # 安装（带进度条）
.\nexlauncher.exe account add Steve              # 离线账号
.\nexlauncher.exe account microsoft              # 微软登录（设备码）
.\nexlauncher.exe launch 1.21.4 --ram 8192       # 启动
.\nexlauncher.exe launch 1.21.4 --server mc.example.com   # 直连服务器
.\nexlauncher.exe mod search sodium              # 搜索模组
.\nexlauncher.exe mod install sodium --version 1.21.4 --loader fabric
.\nexlauncher.exe loader fabric 1.21.4           # 安装 Fabric
.\nexlauncher.exe help                           # 查看全部命令
```

所有下载类命令默认后台执行，加 `--wait` 同步等待并显示进度；加 `--json` 输出结构化结果，便于脚本处理。

## 从源码构建

需要 Go 1.27+（可选 UPX 用于压缩变体）。

```bash
# 单个二进制
go build -trimpath -tags full -ldflags "-s -w -X main.Version=1.0.0" -o nexlauncher.exe ./cmd/nexlauncher

# 全套 14 个产物（3 形态 × full/net × 原始/UPX + 裸 exe + 校验和）
bash scripts/build.sh 1.0.0
```

工具链自动发现顺序：`../.tools/go/bin` → 系统 `go`。若使用自备 UPX，放到 `../.tools/upx/upx.exe`。

### 工程结构

```
cmd/nexlauncher/     入口：参数解析、全部 CLI 命令（含 agent/modpack/save/server/doctor/ping）
config/              数据目录发现（标准/便携）、设置持久化、账号结构
dl/                  并发下载器：Range 续传、sha1/sha256、zip 解包、多源回退、镜像降级
version/             Mojang 版本清单、继承链合并、库与虚拟资产、安装/卸载、服务端地址
java/                本机 Java 探测、版本挑选、Mojang/Adoptium 运行时下载
auth/                微软设备码登录（MS→XBL→XSTS→Minecraft→Profile）、离线 UUID
launch/              JVM/游戏参数组装、native 解包、进程启动、日志清洗
mod/                 Fabric/NeoForge 安装、Modrinth 检索与下载、模组启用禁用删除
modpack/             .mrpack 整合包导入导出（含 overrides 安全解包）
saves/               存档列表、zip 快照备份、回滚（自动存当前）
server/              官方服务端下载、EULA 门禁、开服、Server List Ping
doctor/              环境体检（内存/磁盘/Java/完整性）、崩溃报告规则分析
agent/               AI 接入层：scope 令牌、鉴权路由、限流、动态 SKILL.md 生成
ui/                  full 版内置界面服务 + 单文件前端 + 令牌管理面板；net 版空实现
tools/installer/     install 版：内嵌 payload、快捷方式、控制面板卸载项、卸载器
tools/mkzip/         打包辅助（本机无 zip 命令）
scripts/build.sh     多变体矩阵构建
```

## 构建差异说明

`full` 与 `net` 通过 Go build tag 切换，不是简单删文件：

- `-tags full`：编译 `ui/server.go`（约 900 行 HTTP 服务 + 内嵌前端），双击 exe 直接进入图形界面。
- 默认（net）：编译 `ui/stub.go`，`ui` 包只提供错误提示，二进制不含 HTML/CSS/JS，体积更小；命令行能力完全一致。

`install` 版把主程序作为 `go:embed` 载荷编进安装向导，安装时释放文件、创建开始菜单/桌面快捷方式，
并写入 `HKCU` 卸载项——因此在控制面板里能正常卸载，且全程无需管理员权限。

## 隐私与安全

- 账号令牌、下载缓存、游戏数据全部保存在本机（`%APPDATA%\NexLauncher` 或便携目录），不上传任何第三方。
- 微软登录走设备码，令牌请求只发给微软与 Mojang 官方域名。
- 下载源可选 Mojang 官方或 BMCLAPI 国内镜像，随时在设置里切换。
- 建议使用自己的 Azure 应用客户端 ID 登录（设置项 `microsoft_client_id`）。

## 已知边界

诚实说明当前状态，避免踩坑：

- **面向 Windows 构建**。核心逻辑跨平台，但安装包、快捷方式、发布产物均针对 Windows；Linux/macOS 可自行 `go build`。
- **Forge 未内置**，可用 NeoForge（同为模组加载器，新版 Mod 多已提供 NeoForge 版）或 Fabric。老 Forge 版本因安装器结构差异暂未支持。
- **整合包（Modpack）自动导入**尚未实现，可手动把模组放入实例 `mods` 目录。
- **游戏窗口管理、截图、好友列表**等启动器外围功能未做。
- 首次启动会自动下载 Java 运行时（约 40–180 MB），需要联网。

## 许可

MIT，见 [LICENSE](LICENSE)。

Minecraft 是 Mojang Studios / Microsoft 的商标。本项目不提供游戏文件，所有游戏资源均从官方接口获取，使用者需自行持有正版授权。
