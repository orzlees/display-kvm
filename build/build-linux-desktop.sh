#!/bin/sh
set -eu
umask 077
root=$(CDPATH= cd "$(dirname "$0")/.." && pwd -P)
. "$root/build/lib/common.sh"

target=
arch=
version=
run_id=
while [ "$#" -gt 0 ]; do
    [ "$#" -ge 2 ] || die '参数必须提供值'
    case "$1" in
        --target) target=$2 ;;
        --arch) arch=$2 ;;
        --version) version=$2 ;;
        --run-id) run_id=$2 ;;
        *) die "未知参数：$1；用法：build-linux-desktop.sh [--target linux-amd64|linux-arm64 | --arch amd64|arm64] --version 标签 --run-id 编号" ;;
    esac
    shift 2
done

valid_label "$version" '版本标签'
valid_label "$run_id" '运行编号'

# 禁止读取个人Go配置、隐式下载或继承构建标签，确保工件与许可查询使用同一契约。
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=1 GOAMD64=v1 GOARM64=v8.0
validate_gocache_override
check_go_version

host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)

if [ -n "$target" ] && [ -n "$arch" ]; then
    [ "$target" = "linux-$arch" ] || die "--target（$target）与 --arch（$arch）不一致"
elif [ -n "$target" ]; then
    case "$target" in
        linux-amd64|linux-arm64) arch=${target#linux-} ;;
        *) die '只接受 linux-amd64 或 linux-arm64 目标' ;;
    esac
elif [ -n "$arch" ]; then
    case "$arch" in
        amd64|arm64) target="linux-$arch" ;;
        *) die '只接受 amd64 或 arm64 架构' ;;
    esac
else
    case "$host_arch" in
        amd64|arm64)
            arch=$host_arch
            target="linux-$arch"
            ;;
        *) die "默认宿主架构不受支持：$host_arch（仅支持 amd64 或 arm64）" ;;
    esac
fi

# Wails v3.1.0 Linux GTK3/WebKit2GTK 桌面构建依赖本机 CGO 头文件与动态库，不接受跨系统或跨架构伪装构建。
[ "$(uname -s)" = Linux ] && [ "$host_os" = linux ] || die '此入口仅用于原生 Linux 宿主构建（需要本机 GTK3 / WebKit2GTK 4.1 / X11 CGO 依赖）'
[ "$host_arch" = "$arch" ] || die "当前宿主架构（$host_arch）与目标（$target）不符；须在对应原生架构 Linux 宿主构建"
command -v pkg-config >/dev/null 2>&1 || die '缺少 pkg-config，无法解析 Wails v3.1.0 GTK3 CGO 依赖'
for pc in gtk+-3.0 gdk-3.0 webkit2gtk-4.1 glib-2.0 gobject-2.0 gio-unix-2.0 libsoup-3.0 x11; do
    pkg-config --exists "$pc" || die "缺少 pkg-config 模块：$pc（Debian 12 请安装 build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev libglib2.0-dev libsoup-3.0-dev libx11-dev）"
done

# 严格离线打包：本脚本不调用 npm；生产构建（-tags production,gtk3）要求前端产物已提前生成至 desktop/uiassets/dist。
frontend_dist="$root/desktop/uiassets/dist"
frontend_dist_index="$frontend_dist/index.html"
frontend_licenses="$root/desktop/uiassets/dist-licenses"
if [ ! -e "$frontend_dist" ] && [ ! -L "$frontend_dist" ]; then
    die '缺少前端构建产物 desktop/uiassets/dist/index.html；请先运行 desktop/build-frontend.sh 构建前端。'
fi
verify_dist_tree "$frontend_dist" '前端构建产物目录'
if [ -e "$frontend_licenses" ] || [ -L "$frontend_licenses" ]; then
    verify_dist_tree "$frontend_licenses" '前端许可产物目录'
fi
if [ ! -e "$frontend_dist_index" ]; then
    die '缺少前端构建产物 desktop/uiassets/dist/index.html；请先运行 desktop/build-frontend.sh 构建前端。'
fi
[ -f "$frontend_dist_index" ] && [ -s "$frontend_dist_index" ] || die '前端构建产物 desktop/uiassets/dist/index.html 无效或为空；请重新运行 desktop/build-frontend.sh。'

no_links "$root/desktop/go.sum"
[ -f "$root/desktop/go.sum" ] && [ -s "$root/desktop/go.sum" ] || die '缺少 desktop/go.sum；请先在依赖准备阶段恢复模块。'

desktop_entry="$root/desktop/build/linux/DisplayKvm.desktop"
desktop_icon="$root/desktop/build/linux/displaykvm.png"
no_links "$root/desktop/build/linux"
[ ! -L "$desktop_entry" ] && [ -f "$desktop_entry" ] && [ -s "$desktop_entry" ] || die "缺少或无效的桌面入口文件：$desktop_entry"
[ ! -L "$desktop_icon" ] && [ -f "$desktop_icon" ] && [ -s "$desktop_icon" ] || die "缺少或无效的应用图标文件：$desktop_icon"

no_links "$root/build"
no_links "$root/build/out"
if [ ! -e "$root/build/out" ]; then mkdir "$root/build/out"; fi
[ -d "$root/build/out" ] || die '构建输出目录无效'
run=$root/build/out/$run_id
# mkdir独占编号，已有目录、断链或未知内容均不接管；失败现场保留，无自动删除。
mkdir "$run" || die '运行编号已存在，请使用新编号'
printf '%s\n' displaykvm-linux-desktop-build-v1 > "$run/.displaykvm-run"
mkdir "$run/tools" "$run/cache" "$run/cache/gomod" "$run/cache/build" "$run/cache/tmp" "$run/stage"
export GOMODCACHE="$run/cache/gomod" GOTMPDIR="$run/cache/tmp" TMPDIR="$run/cache/tmp"
setup_build_gocache "$run/cache/build"

cd "$root"
GOOS=$host_os GOARCH=$host_arch CGO_ENABLED=0 \
    go build -mod=readonly -trimpath -buildvcs=false -o "$run/tools/notices" ./packaging/notices

# Debian 12 兼容基线采用 Wails v3.1.0 GTK3/WebKit2GTK 4.1 后端（-tags production,gtk3）；
# 预构建前端静态产物已内嵌，离线构建不调用 npm、wails3 CLI 或网络代理，保留 debug/buildinfo（禁加 -s -w）。
linux_ldflags=$(buildinfo_ldflags "$root" "$version")
GOMODCACHE="$root/desktop/.cache/gomod" GOOS=linux GOARCH="$arch" CGO_ENABLED=1 \
    go -C "$root/desktop" build -mod=readonly -tags production,gtk3 -trimpath -buildvcs=false \
    -ldflags="$linux_ldflags" -o "$run/stage/displaykvm" .

cp "$desktop_entry" "$run/stage/DisplayKvm.desktop"
cp "$desktop_icon" "$run/stage/displaykvm.png"
chmod 0755 "$run/stage/displaykvm"
chmod 0644 "$run/stage/DisplayKvm.desktop" "$run/stage/displaykvm.png"

"$run/tools/notices" record-linux-desktop --repo "$root" --run "$run" --version "$version" --target "$target"
printf 'Linux桌面构建候选：%s\n' "$run"
