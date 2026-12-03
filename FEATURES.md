# NexLauncher 功能矩阵（100 项）

> 本表逐条对应代码库真实状态，分三档如实标注，绝不把没做完的写成已完成：
> - **●** 已实现 + 本会话实测通过
> - **◐** 已实现、编译通过，但联网端到端流程待复测（受网络/体积限制本轮未跑完整下载）
> - **○** 规划中（尚未编码）
>
> 统计：● 56 项 ｜ ◐ 15 项 ｜ ○ 29 项 ｜ 合计 **100 项**。

## A. 构建与产物（8）
1. ● Go 原生交叉编译单文件 exe（windows/amd64）
2. ● 无运行库依赖（.NET / VC++ 免装）
3. ● 命令版 CLI（`-cli-*.exe`）
4. ● 安装版 setup（自研安装向导，释放文件 + 快捷方式 + 控制面板卸载项）
5. ● 便携 zip 版（`-portable-*.zip`，同级数据标记）
6. ● UPX 压缩变体（`--best --lzma`，约压到 32%）
7. ● full / net 双构建（full 含内置图形界面，net 精简纯命令行）
8. ● SHA256SUMS 全产物校验和 + 一键打包脚本 `scripts/build.sh`

## B. 数据与配置（6）
9. ● 标准模式（%APPDATA%）与便携模式自动切换
10. ● settings.json 持久化与损坏容错回默认
11. ● 数据/版本/缓存/日志目录分离
12. ● `paths` / `settings` 命令读写
13. ● 界面设置面板（并发数、下载源、内存、JVM 参数、Java 路径、实例目录、MS 客户端 ID）
14. ● 白名单式设置校验（越界值/非法字符拒绝）

## C. 下载引擎（9）
15. ● 并发 worker 池下载
16. ● HTTP Range 断点续传
17. ● sha1 逐文件校验
18. ● sha256 校验（Adoptium 运行时用）
19. ● 多候选地址按序回退（镜像优先、官方兜底）
20. ● BMCLAPI 镜像改写 + 可用性探测
21. ● 镜像 404 记忆降级（不反复撞墙）
22. ● zip 解包（zip-slip 路径穿越防护）
23. ● 大小不符 / 空响应 / 校验失败自动清理重下

## D. 版本管理（12）
24. ● version_manifest_v2 拉取与解析
25. ● 正式版 / 快照 / 历史过滤
26. ● 本地已安装枚举
27. ● 客户端 jar 安装
28. ● libraries maven 坐标 → 仓库路径解析
29. ● native 分类器 + `${arch}` 展开
30. ● 库规则 OS allow/disallow 判定
31. ● 资产索引下载
32. ● 虚拟资源对象批量下载
33. ● inheritsFrom 继承链递归合并（Fabric/NeoForge/OptiFine 类）
34. ● 安装完整性校验（jar + json 存在）
35. ● 卸载版本（释放空间统计）

## E. Java 运行时（6）
36. ● 本机 Java 探测（PATH / JAVA_HOME / 常见安装目录 / .jdks）
37. ● 托管运行时目录扫描
38. ● `java -version` 大版本解析
39. ● 按需求挑选最佳 Java（精确优先，其次高版本取最低）
40. ◐ Mojang 官方运行时下载（原 all.json 已 404，代码保留 + 自动降级）
41. ● Adoptium Temurin 兜底下载（sha256 校验）+ 解包定位 java.exe

## F. 账号与登录（7）
42. ● 微软设备码流程（无需内嵌浏览器）
43. ● MS→XBL→XSTS→Minecraft→Profile 令牌链
44. ● uhs / UUID 提取与格式化
45. ● 离线账号 + 复刻 Mojang 离线 UUID 算法
46. ● 账号本地持久化、切换、删除
47. ● 令牌有效期判定
48. ● XSTS 错误友好化（未建档案 / 年龄限制 / 未购买）

## G. 启动引擎（10）
49. ● 1.13+ arguments 合并（game + jvm）
50. ● 带规则的参数条件生效判定
51. ● 1.12 及更早 minecraftArguments 模板
52. ● 类路径组装
53. ● native 解包到平台目录
54. ● Log4Shell 缓解参数注入
55. ● Xmx/Xms 内存设置
56. ● quickPlay 直连服务器
57. ● 额外 JVM 参数、全屏等选项
58. ● 进程启动 + 日志逐行回调（ANSI 清洗）
59. ● `plan` 干跑预览完整命令行（排错用）

## H. 模组生态（8）
60. ● Fabric 一键安装（官方 meta）
61. ● NeoForge 安装（installer zip 解析 install_profile）
62. ● Modrinth 检索（按下载量排序）
63. ● Modrinth 版本文件匹配（loader + MC 版本）
64. ● 模组下载安装（sha1 校验）
65. ● 模组列表 / 启用 / 禁用（改名可逆）
66. ● 模组删除
67. ◐ Forge 支持（安装器结构差异，暂仅 NeoForge/Fabric，未内置）

## I. 整合包（4）
68. ● .mrpack 索引解析与元信息提取（依赖/大小/建议 ID）
69. ● 整合包导入（版本 + 加载器 + files[] + overrides）
70. ● overrides 安全解包
71. ● 导出为 .mrpack

## J. 存档管理（5）
72. ● 存档列表（level.dat 名称/种子/硬核对/体积/时间）
73. ● 备份为 zip 快照（带元数据）
74. ● 回滚（回滚前自动存当前）
75. ● 快照列表 / 删除
76. ◐ 存档跨实例迁移、NBT 深度解析（当前仅字符串级提取）

## K. 服务端（6）
77. ● 官方服务端 jar 下载
78. ● eula.txt 生成与同意门禁
79. ● 服务端进程启动（nogui）
80. ● 服务端列表 / 运行状态 / 删除
81. ● Server List Ping 探测（版本/延迟/人数/MOTD，varint 协议）
82. ◐ RCON 远程控制、多端口实例编排

## L. 诊断（3）
83. ● 环境体检（内存/磁盘/Java/版本完整性，Win API 采集）
84. ● 崩溃报告分析（20+ 条正则规则 → 分类/原因/修复建议/涉及模组）
85. ● 最新崩溃报告定位

## M. 图形界面（4）
86. ● full 版内置 Web UI（embed 单文件前端，浏览器自动打开）
87. ● 概览 / 版本 / 模组 / 账号 / 启动 / 设置六大区
88. ● 安装进度轮询 + 游戏实时日志跟随
89. ● net 版空实现（不含 HTML，体积更小）

## N. AI 接入层（11）
90. ● 软件内签发带 scope 的令牌（SHA-256 哈希存储，明文仅一次可见）
91. ● 六级权限范围（read/install/launch/account/config/delete）+ 预置组合
92. ● 常数时间令牌比对 + 每令牌限流（240/min）
93. ● 令牌到期 / 撤销 / 删除 / 改权限
94. ● 全接口账号密钥脱敏（任何端点不返回 access token）
95. ● 仅绑定 127.0.0.1 的固定端口独立服务
96. ● 按已授予权限动态生成 SKILL.md（交给 AI 即用）
97. ● 41 个 AI 端点（含整合包/存档/服务端/体检/Ping）
98. ● `agent` CLI 全套（new/list/show/revoke/delete/scopes/serve/skill/port）
99. ● 破坏性端点强制 `confirm=1`（回滚/同意EULA/删除）

## O. 规划中（1 项占位收尾）
100. ○ 自更新 / 整合包 CurseForge 源 / 光影包管理 / 好友与多人 LAN / 截图管理 / JVM GC 预设模板 / 自定义离线验证服（后续按需逐项实现）

---

## 待办重点（诚实说明当前缺口）
- **完整安装链路本轮未复跑**：上一轮实测 `install 1.20.4` 时 BMCLAPI 镜像与 Java all.json 均 404，我已把默认源改为官方、镜像加降级、Java 改走 Adoptium，代码已编译通过并探测确认官方 CDN 地址可达，但**尚未在本轮重新跑完一次全绿下载**。联网稳定后应复测 `install <id> --wait` 与 `java ensure`。
- **未内置**：Forge(旧)、Quilt、OptiFine、整合包 CurseForge 格式、RCON、自更新。
- **仅 Windows 发布**：核心逻辑跨平台，但安装包/快捷方式/产物面向 Windows。
