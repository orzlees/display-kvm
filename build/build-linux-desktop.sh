#!/bin/sh
set -eu
umask 077
root=$(CDPATH= cd "$(dirname "$0")/.." && pwd -P)
die() { printf '%s\n' "$*" >&2; exit 1; }
check_go_version() {
    actual_go=$(go env GOVERSION)
    case "$actual_go" in
        go[0-9]*) ;;
        *) die "无法识别实际Go工具链版本：$actual_go" ;;
    esac
    ver_body=${actual_go#go}
    major=${ver_body%%.*}
    rest=${ver_body#*.}
    [ "$rest" != "$ver_body" ] || die "Go工具链版本格式无效：$actual_go"
    minor=${rest%%[!0-9]*}
    patch=0
    case "$rest" in
        *.*)
            patch_rest=${rest#*.}
            patch=${patch_rest%%[!0-9]*}
            ;;
    esac
    case "$major" in ''|*[!0-9]*) die "Go主版本无效：$actual_go" ;; esac
    case "$minor" in ''|*[!0-9]*) die "Go次版本无效：$actual_go" ;; esac
    case "$patch" in ''|*[!0-9]*) patch=0 ;; esac
    if [ "$major" -lt 1 ] || { [ "$major" -eq 1 ] && [ "$minor" -lt 26 ]; } || { [ "$major" -eq 1 ] && [ "$minor" -eq 26 ] && [ "$patch" -lt 10 ]; }; then
        die "必须使用 Go >= go1.26.10 工具链（当前：$actual_go）"
    fi
    if [ -n "${DISPLAYKVM_GO_VERSION:-}" ]; then
        expected_go=$DISPLAYKVM_GO_VERSION
        case "$expected_go" in
            go*) ;;
            *) expected_go="go$expected_go" ;;
        esac
        [ "$actual_go" = "$expected_go" ] || die "当前Go工具链（$actual_go）与DISPLAYKVM_GO_VERSION（$expected_go）不符"
    fi
}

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

for value in "$version" "$run_id"; do
    case "$value" in [A-Za-z0-9]*) ;; *) die '标签必须以字母或数字开头' ;; esac
    case "$value" in *[!A-Za-z0-9._-]*) die '标签包含无效字符' ;; esac
    [ "${#value}" -le 64 ] || die '标签不能超过64字符'
done

# 禁止读取个人Go配置、隐式下载或继承构建标签，确保工件与许可查询使用同一契约。
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=1 GOAMD64=v1 GOARM64=v8.0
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
frontend_dist_index="$root/desktop/uiassets/dist/index.html"
[ ! -L "$root/desktop" ] && [ ! -L "$root/desktop/uiassets" ] && [ ! -L "$root/desktop/uiassets/dist" ] || die '前端产物路径不得为符号链接'
if [ ! -e "$frontend_dist_index" ]; then
    die '缺少前端构建产物 desktop/uiassets/dist/index.html；请先运行 desktop/build-frontend.sh 构建前端。'
fi
[ ! -L "$frontend_dist_index" ] && [ -f "$frontend_dist_index" ] && [ -s "$frontend_dist_index" ] || die '前端构建产物 desktop/uiassets/dist/index.html 无效或为空；请重新运行 desktop/build-frontend.sh。'

[ ! -L "$root/desktop/go.sum" ] && [ -f "$root/desktop/go.sum" ] && [ -s "$root/desktop/go.sum" ] || die '缺少 desktop/go.sum；请先在依赖准备阶段恢复模块。'

desktop_entry="$root/desktop/build/linux/DisplayKvm.desktop"
desktop_icon="$root/desktop/build/linux/displaykvm.png"
[ ! -L "$root/desktop/build" ] && [ ! -L "$root/desktop/build/linux" ] || die 'Linux桌面资源目录不得为符号链接'
[ ! -L "$desktop_entry" ] && [ -f "$desktop_entry" ] && [ -s "$desktop_entry" ] || die "缺少或无效的桌面入口文件：$desktop_entry"
[ ! -L "$desktop_icon" ] && [ -f "$desktop_icon" ] && [ -s "$desktop_icon" ] || die "缺少或无效的应用图标文件：$desktop_icon"

[ ! -L "$root/build" ] && [ ! -L "$root/build/out" ] || die '构建输出不得为符号链接'
if [ ! -e "$root/build/out" ]; then mkdir "$root/build/out"; fi
run=$root/build/out/$run_id
# mkdir独占编号，已有目录、断链或未知内容均不接管；失败现场保留，无自动删除。
mkdir "$run" || die '运行编号已存在，请使用新编号'
printf '%s\n' displaykvm-linux-desktop-build-v1 > "$run/.displaykvm-run"
mkdir "$run/tools" "$run/cache" "$run/cache/gomod" "$run/cache/build" "$run/cache/tmp" "$run/stage"
export GOMODCACHE="$run/cache/gomod" GOCACHE="$run/cache/build" GOTMPDIR="$run/cache/tmp" TMPDIR="$run/cache/tmp"

cd "$root"
GOOS=$host_os GOARCH=$host_arch CGO_ENABLED=0 \
    go build -mod=readonly -trimpath -buildvcs=false -o "$run/tools/notices" ./packaging/notices

# Debian 12 兼容基线采用 Wails v3.1.0 GTK3/WebKit2GTK 4.1 后端（-tags production,gtk3）；
# 预构建前端静态产物已内嵌，离线构建不调用 npm、wails3 CLI 或网络代理。
GOMODCACHE="$root/desktop/.cache/gomod" GOOS=linux GOARCH="$arch" CGO_ENABLED=1 \
    go -C "$root/desktop" build -mod=readonly -tags production,gtk3 -trimpath -buildvcs=false \
    -o "$run/stage/displaykvm" .

cp "$desktop_entry" "$run/stage/DisplayKvm.desktop"
cp "$desktop_icon" "$run/stage/displaykvm.png"
chmod 0755 "$run/stage/displaykvm"
chmod 0644 "$run/stage/DisplayKvm.desktop" "$run/stage/displaykvm.png"

"$run/tools/notices" record-linux-desktop --repo "$root" --run "$run" --version "$version" --target "$target"
printf 'Linux桌面构建候选：%s\n' "$run"
