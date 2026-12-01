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
case "$run_id" in [A-Za-z0-9]*) ;; *) die '运行编号必须以字母或数字开头' ;; esac
case "$run_id" in *[!A-Za-z0-9._-]*) die '运行编号格式无效' ;; esac
[ "${#run_id}" -le 64 ] || die '运行编号不能超过64字符'
case "$kind" in
    core) [ -z "$app" ] && [ -z "$core_run_id" ] || die 'core不接受--app或--core-run-id' ;;
    desktop) [ -n "$app" ] && [ -z "$core_run_id" ] || die 'desktop必须提供--app且不接受--core-run-id' ;;
    linux-desktop) [ -n "$app" ] && [ -z "$core_run_id" ] || die 'linux-desktop必须提供--app且不接受--core-run-id' ;;
    windows)
        [ -n "$app" ] || die 'windows必须提供--app'
        case "$core_run_id" in [A-Za-z0-9]*) ;; *) die '必须提供合法核心运行编号' ;; esac
        case "$core_run_id" in *[!A-Za-z0-9._-]*) die '核心运行编号格式无效' ;; esac
        [ "${#core_run_id}" -le 64 ] || die '核心运行编号不能超过64字符'
        ;;
    *) die '只接受core、desktop、windows或linux-desktop' ;;
esac
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
check_go_version
[ ! -L "$root/build" ] || die 'build不得为符号链接'
if [ ! -e "$root/build/out" ] && [ ! -L "$root/build/out" ]; then mkdir "$root/build/out"; fi
[ -d "$root/build/out" ] && [ ! -L "$root/build/out" ] || die '输出根目录无效'
run=$root/build/out/$run_id
if [ "$kind" = desktop ] || [ "$kind" = windows ] || [ "$kind" = linux-desktop ]; then
    # 桌面成品只读，包装独占新编号；不会调用原构建脚本或改变原应用签名。
    mkdir "$run" || die '运行编号已存在，请使用新编号'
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
mkdir "$run/dist" || die '此编号已包装或留有失败现场，请使用新编号'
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
