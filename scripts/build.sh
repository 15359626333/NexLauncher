#!/usr/bin/env bash
# NexLauncher 多变体构建与打包脚本
#
# 产物矩阵：3 种分发形态 × 2 种构建 × 2 种压缩
#   命令版 (cli)     单个 exe，命令行直接使用
#   install 版 (setup) 安装向导：释放文件 + 快捷方式 + 控制面板卸载项
#   便携 zip 版 (portable) 解压即用，内置便携数据标记
#   full  含内置图形界面      net 纯命令行，体积更小
#   upx   是否经 UPX 压缩
#
# 用法：bash scripts/build.sh [版本号]
set -euo pipefail

VER="${1:-1.0.0}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

TOOLS="$ROOT/../.tools"
GO="$TOOLS/go/bin/go.exe"
UPX="$TOOLS/upx/upx.exe"
[ -x "$GO" ] || GO="$(command -v go || true)"
[ -n "$GO" ] || { echo "找不到 go 编译器"; exit 1; }

export GOPROXY=off GOTOOLCHAIN=local
BUILD="$ROOT/.build"   # 中间产物（不入库）
DIST="$ROOT/dist"      # 最终产物（上传 Release）
DATE="$(date +%Y-%m-%d)"

rm -rf "$BUILD" "$DIST"
mkdir -p "$BUILD" "$DIST" "$ROOT/tools/installer/payload"

echo "=============== 静态检查 ==============="
"$GO" vet ./... >/dev/null
"$GO" vet -tags full ./... >/dev/null
echo "vet 通过（net / full 两种标签）"

echo "=============== 编译主程序 ==============="
compile() { # compile <tag> <mode> <out>
  local tag="$1" mode="$2" out="$3"
  if [ -n "$tag" ]; then
    GOOS=windows GOARCH=amd64 "$GO" build -trimpath -tags "$tag" \
      -ldflags "-s -w -X main.Version=$VER -X main.BuildMode=$mode -X main.BuildDate=$DATE" \
      -o "$out" ./cmd/nexlauncher
  else
    GOOS=windows GOARCH=amd64 "$GO" build -trimpath \
      -ldflags "-s -w -X main.Version=$VER -X main.BuildMode=$mode -X main.BuildDate=$DATE" \
      -o "$out" ./cmd/nexlauncher
  fi
}
compile ""   net  "$BUILD/nexlauncher-net.exe"
compile full full "$BUILD/nexlauncher-full.exe"
echo "  full = $(stat -c%s "$BUILD/nexlauncher-full.exe") 字节"
echo "  net  = $(stat -c%s "$BUILD/nexlauncher-net.exe") 字节"

echo "=============== UPX 压缩 ==============="
pack() { cp -f "$1" "$2"; [ -x "$UPX" ] && "$UPX" --best --lzma "$2" >/dev/null 2>&1 || true; }
pack "$BUILD/nexlauncher-full.exe" "$BUILD/nexlauncher-full-upx.exe"
pack "$BUILD/nexlauncher-net.exe"  "$BUILD/nexlauncher-net-upx.exe"
for m in full net; do
  a=$(stat -c%s "$BUILD/nexlauncher-$m.exe"); b=$(stat -c%s "$BUILD/nexlauncher-$m-upx.exe")
  echo "  $m: $a -> $b ($(awk "BEGIN{printf \"%.1f\", $b*100/$a}")%)"
done
for f in full net full-upx net-upx; do
  printf '  运行校验 %-12s ' "$f"
  "$BUILD/nexlauncher-$f.exe" version-info | head -1
done

echo "=============== 打包辅助工具 ==============="
GOOS=windows GOARCH=amd64 "$GO" build -trimpath -ldflags "-s -w" -o "$BUILD/mkzip.exe" ./tools/mkzip
echo "  mkzip 就绪"

echo "=============== 安装向导 ==============="
setup() { # setup <源exe> <模式名> <输出>
  local src="$1" mode="$2" out="$3" pd="$ROOT/tools/installer/payload"
  mkdir -p "$pd"
  cp -f "$src"        "$pd/nexlauncher.exe"
  cp -f "$ROOT/README.md" "$pd/README.md"
  cp -f "$ROOT/LICENSE"   "$pd/LICENSE"
  ( cd "$ROOT/tools/installer" && GOOS=windows GOARCH=amd64 "$GO" build -trimpath \
      -ldflags "-s -w -X main.Version=$VER -X main.BuildMode=$mode -X main.BuildDate=$DATE" -o "$out" . )
  rm -f "$pd/nexlauncher.exe" "$pd/README.md" "$pd/LICENSE"
}
for m in full net; do
  for s in "" "-upx"; do
    tag="$m$s"
    setup "$BUILD/nexlauncher-$tag.exe" "$m" "$BUILD/setup-$tag.exe"
    echo "  setup-$tag.exe = $(stat -c%s "$BUILD/setup-$tag.exe") 字节"
  done
done

echo "=============== 生成分发产物 ==============="
stage() { # stage <zip名> <exe> <说明>
  local name="$1" exe="$2" note="$3"
  local d="$BUILD/stage/$name"
  rm -rf "$d"; mkdir -p "$d"
  cp -f "$exe" "$d/nexlauncher.exe"
  cp -f "$ROOT/README.md" "$ROOT/LICENSE" "$d/"
  : > "$d/.nexlauncher-portable"
  printf '便携模式标记文件，请勿删除。\n删除后启动器改用系统配置目录存储数据。\n' > "$d/便携模式说明.txt"
  {
    echo "NexLauncher v$VER —— $note"
    echo
    echo "【图形界面】 双击 nexlauncher.exe，会自动在浏览器打开操作界面。"
    echo "【命令行】   在本目录按住 Shift 右键打开终端，执行： .\\nexlauncher.exe help"
    echo "【数据位置】 本包为便携模式，全部数据存放于同级 .nexlauncher 目录，"
    echo "             可整体拷贝到 U 盘或其他电脑继续使用。"
    echo "【Java】     无需预装，首次启动时自动下载匹配的官方运行时。"
  } > "$d/使用说明.txt"
  ( cd "$d" && "$BUILD/mkzip.exe" "$DIST/$name.zip" . )
}

for m in full net; do
  for s in "" "-upx"; do
    tag="$m$s"
    [ -z "$s" ] && tdesc="$m 构建" || tdesc="$m 构建 / UPX 压缩"
    cp -f "$BUILD/nexlauncher-$tag.exe" "$DIST/nexlauncher-$VER-cli-$tag.exe"
    cp -f "$BUILD/setup-$tag.exe"       "$DIST/NexLauncher-$VER-setup-$tag.exe"
    stage "NexLauncher-$VER-portable-$tag" "$BUILD/nexlauncher-$tag.exe" "便携 zip 版（$tdesc）"
  done
done
cp -f "$BUILD/nexlauncher-full.exe" "$DIST/nexlauncher-$VER.exe"

echo "=============== SHA256 校验和 ==============="
( cd "$DIST" && rm -f SHA256SUMS.txt && for f in *; do printf '%s  %s\n' "$(sha256sum "$f" | cut -d' ' -f1)" "$f" >> SHA256SUMS.txt; done )
cat "$DIST/SHA256SUMS.txt" | sed 's/^/  /'

echo
echo "=============== 产物清单 ==============="
ls -la "$DIST" | awk 'NR>1 && $9!="." && $9!=".."{printf "  %10d  %s\n", $5, $9}'
echo
echo "共 $(ls "$DIST" | wc -l) 个文件，总计 $(du -sh "$DIST" | cut -f1)"
echo "版本 $VER 构建完成。"
