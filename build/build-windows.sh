#!/bin/sh
set -eu
umask 077
root=$(CDPATH= cd "$(dirname "$0")/.." && pwd -P)
. "$root/build/lib/common.sh"
target=
version=
run_id=
while [ "$#" -gt 0 ]; do
    [ "$#" -ge 2 ] || die '参数必须提供值'
    case "$1" in
        --target) target=$2 ;;
        --version) version=$2 ;;
        --run-id) run_id=$2 ;;
        *) die "未知参数：$1" ;;
    esac
    shift 2
done
case "$target" in windows-amd64|windows-arm64) ;; *) die '只接受Windows amd64或arm64目标' ;; esac
valid_label "$version" '版本标签'
valid_label "$run_id" '运行编号'
# 此入口可在已准备桌面模块缓存的POSIX构建机交叉编译；编译不等于Windows运行验证。
# 运行编号独占，失败现场不清理；链接拒绝逻辑及原始字节核验继续由notices统一负责。
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
validate_gocache_override
check_go_version
# 严格离线打包：本脚本不调用 npm；生产构建（-tags production）要求前端产物已提前生成至 desktop/uiassets/dist。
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
no_links "$root/build"
no_links "$root/build/out"
if [ ! -e "$root/build/out" ]; then mkdir "$root/build/out"; fi
[ -d "$root/build/out" ] || die '构建输出目录无效'
run=$root/build/out/$run_id
mkdir "$run" || die '运行编号已存在，请使用新编号'
printf '%s\n' displaykvm-windows-build-v1 > "$run/.displaykvm-run"
mkdir "$run/tools" "$run/cache" "$run/cache/gomod" "$run/cache/build" "$run/cache/tmp"
export GOMODCACHE="$run/cache/gomod" GOTMPDIR="$run/cache/tmp" TMPDIR="$run/cache/tmp"
setup_build_gocache "$run/cache/build"
host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
cd "$root"
GOOS=$host_os GOARCH=$host_arch go build -mod=readonly -trimpath -buildvcs=false -o "$run/tools/notices" ./packaging/notices
# 预构建前端产物通过 -tags production 离线内嵌；合并 Windows GUI 子系统标记与 buildinfo 注入，
# 严禁加 -s -w，保留调试/构建信息供 notices 与 loginstart 核查。
win_ldflags=$(buildinfo_ldflags "$root" "$version" '-H=windowsgui')
GOMODCACHE="$root/desktop/.cache/gomod" GOOS=windows GOARCH=${target#windows-} \
    go -C "$root/desktop" build -mod=readonly -tags production -trimpath -buildvcs=false \
    -ldflags="$win_ldflags" -o "$run/displaykvm.exe" .
"$run/tools/notices" record-windows --repo "$root" --run "$run" --version "$version" --target "$target"
printf 'Windows桌面构建候选：%s\n' "$run"
