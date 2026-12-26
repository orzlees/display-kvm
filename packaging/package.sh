#!/bin/sh
set -eu
umask 077
root=$(CDPATH= cd "$(dirname "$0")/.." && pwd -P)
. "$root/build/lib/common.sh"
[ "$#" -gt 0 ] || die '用法：package.sh core|desktop|windows|linux-desktop --run-id 编号 [--app 路径] [--core-run-id 编号]'
kind=$1
shift
run_id=
app=
core_run_id=
while [ "$#" -gt 0 ]; do
    [ "$#" -ge 2 ] || die '参数必须提供值'
    case "$1" in
        --run-id) run_id=$2 ;;
        --app) app=$2 ;;
        --core-run-id) core_run_id=$2 ;;
        *) die "未知参数：$1" ;;
    esac
    shift 2
done
valid_label "$run_id" '运行编号'
case "$kind" in
    core) [ -z "$app" ] && [ -z "$core_run_id" ] || die 'core不接受--app或--core-run-id' ;;
    desktop) [ -n "$app" ] && [ -z "$core_run_id" ] || die 'desktop必须提供--app且不接受--core-run-id' ;;
    linux-desktop) [ -n "$app" ] && [ -z "$core_run_id" ] || die 'linux-desktop必须提供--app且不接受--core-run-id' ;;
    windows)
        [ -n "$app" ] || die 'windows必须提供--app'
        valid_label "$core_run_id" '核心运行编号'
        ;;
    *) die '只接受core、desktop、windows或linux-desktop' ;;
esac
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
check_go_version
no_links "$root/build"
no_links "$root/build/out"
if [ ! -e "$root/build/out" ]; then mkdir "$root/build/out"; fi
[ -d "$root/build/out" ] || die '输出根目录无效'
run=$root/build/out/$run_id
suggested_run_id="${kind}-$(date +%Y%m%d-%H%M%S)"
if [ "$kind" = desktop ] || [ "$kind" = windows ] || [ "$kind" = linux-desktop ]; then
    # 桌面成品只读，包装独占新编号；不会调用原构建脚本或改变原应用签名。
    mkdir "$run" || die "运行编号已存在，请使用新编号（例如：--run-id ${suggested_run_id}）"
    if [ "$kind" = desktop ]; then
        printf '%s\n' displaykvm-desktop-v1 > "$run/.displaykvm-run"
    elif [ "$kind" = linux-desktop ]; then
        printf '%s\n' displaykvm-linux-desktop-v1 > "$run/.displaykvm-run"
    else
        printf '%s\n' displaykvm-windows-v1 > "$run/.displaykvm-run"
    fi
    mkdir "$run/tools" "$run/cache" "$run/cache/gomod" "$run/cache/build" "$run/cache/tmp"
else
    [ -d "$run" ] && [ ! -L "$run" ] || die '核心运行目录不存在或为链接'
    [ -f "$run/.displaykvm-run" ] && [ ! -L "$run/.displaykvm-run" ] || die '缺少核心运行标记'
    IFS= read -r owner < "$run/.displaykvm-run"
    [ "$owner" = displaykvm-core-v1 ] || die '不是本入口拥有的核心运行目录'
fi
# mkdir dist同时作为包装锁；不覆盖已有归档，也不删除失败现场或用户配置。
mkdir "$run/dist" || die "此编号已包装或留有失败现场，请使用新编号（例如：--run-id ${suggested_run_id}）"
for dir in cache cache/gomod cache/build cache/tmp; do
    [ -d "$run/$dir" ] && [ ! -L "$run/$dir" ] || die '隔离缓存无效'
done
export GOMODCACHE="$run/cache/gomod" GOCACHE="$run/cache/build" GOTMPDIR="$run/cache/tmp" TMPDIR="$run/cache/tmp"
host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
cd "$root"
GOOS=$host_os GOARCH=$host_arch go build -mod=readonly -trimpath -buildvcs=false -o "$run/dist/notices" ./packaging/notices
if [ "$kind" = desktop ]; then
    "$run/dist/notices" desktop --repo "$root" --run "$run" --app "$app"
elif [ "$kind" = linux-desktop ]; then
    "$run/dist/notices" linux-desktop --repo "$root" --run "$run" --app "$app"
elif [ "$kind" = windows ]; then
    "$run/dist/notices" windows --repo "$root" --run "$run" --app "$app" --core-run "$root/build/out/$core_run_id"
else
    "$run/dist/notices" core --repo "$root" --run "$run"
fi
printf '包装候选产物：%s\n' "$run/dist"
