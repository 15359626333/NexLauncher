# 安装载荷目录

本目录内容会被 `go:embed` 编进安装向导（install 版）。

- 正式构建时由 `scripts/build.sh` 写入真实的 `nexlauncher.exe`、`README.md`、`LICENSE`。
- 本文件仅用于保证目录在仓库中存在，使源码 clone 后可以直接编译。
- 安装程序会校验载荷的 PE 头，若仍是占位内容会明确报错而不是释放无效文件。
