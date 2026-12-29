#!/bin/sh
set -eu
umask 077
root=$(CDPATH= cd "$(dirname "$0")/.." && pwd -P)
. "$root/build/lib/common.sh"
target=all
version=
run_id=
linux_tools_run_id=
while [ "$#" -gt 0 ]; do
    [ "$#" -ge 2 ] || die '参数必须提供值'
    case "$1" in
        --target) target=$2 ;;
        --version) version=$2 ;;
        --run-id) run_id=$2 ;;
        --linux-tools-run-id) linux_tools_run_id=$2 ;;
        *) die "未知参数：$1" ;;
    esac
    shift 2
done
if [ -n "$linux_tools_run_id" ]; then
    valid_label "$linux_tools_run_id" 'Linux载荷编号'
fi
valid_label "$version" '版本标签'
valid_label "$run_id" '运行编号'
all_targets='darwin-amd64 darwin-arm64 linux-amd64 linux-arm64 windows-amd64 windows-arm64'
cross_targets='darwin-amd64 linux-amd64 linux-arm64 windows-amd64 windows-arm64'
case "$target" in
    all) targets=$all_targets ;;
    cross) targets=$cross_targets ;;
    darwin-amd64|darwin-arm64|linux-amd64|linux-arm64|windows-amd64|windows-arm64) targets=$target ;;
    *) die '未知核心目标' ;;
esac
case "$target" in
    all|cross|linux-*) [ -n "$linux_tools_run_id" ] || die 'Linux目标必须提供--linux-tools-run-id原生工具载荷编号' ;;
    *) [ -z "$linux_tools_run_id" ] || die '非Linux目标不接受Linux载荷编号' ;;
esac
# 禁止读取个人Go配置、隐式下载或继承构建标签，确保工件与许可查询使用同一契约。
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
validate_gocache_override
check_go_version
no_links "$root/build"
no_links "$root/build/out"
if [ ! -e "$root/build/out" ]; then mkdir "$root/build/out"; fi
[ -d "$root/build/out" ] || die '输出根目录无效'
run=$root/build/out/$run_id
# mkdir独占编号，已有目录、断链或未知内容均不接管；失败现场保留，无自动删除。
mkdir "$run" || die '运行编号已存在，请使用新编号'
printf '%s\n' displaykvm-core-v1 > "$run/.displaykvm-run"
mkdir "$run/bin" "$run/tools" "$run/cache" "$run/cache/gomod" "$run/cache/build" "$run/cache/tmp"
export GOMODCACHE="$run/cache/gomod" GOTMPDIR="$run/cache/tmp" TMPDIR="$run/cache/tmp"
setup_build_gocache "$run/cache/build"
host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
cd "$root"
core_ldflags=$(buildinfo_ldflags "$root" "$version")
GOOS=$host_os GOARCH=$host_arch go build -mod=readonly -trimpath -buildvcs=false -o "$run/tools/notices" ./packaging/notices
for item in $targets; do
    os=${item%-*}
    arch=${item#*-}
    mkdir "$run/bin/$item"
    suffix=
    [ "$os" != windows ] || suffix=.exe
    for program in displaykvm displaykvmd; do
        if [ "$host_os" = darwin ] && [ "$os" = darwin ] && [ "$arch" = "$host_arch" ] && [ "$program" = displaykvmd ]; then
            # macOS 本机架构构建 displaykvmd 启用 CGO，以保留 IOKit USB/唤醒事件能力；
            # 部署目标固定为 13.0，与桌面应用包及 Go 1.27+ macOS 最低支持保持一致。
            GOOS=$os GOARCH=$arch CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0 \
                CGO_CFLAGS='-mmacosx-version-min=13.0' CGO_LDFLAGS='-mmacosx-version-min=13.0' \
                go build -mod=readonly -trimpath -buildvcs=false -ldflags="$core_ldflags" -o "$run/bin/$item/$program$suffix" "./cmd/$program"
        else
            GOOS=$os GOARCH=$arch CGO_ENABLED=0 \
                go build -mod=readonly -trimpath -buildvcs=false -ldflags="$core_ldflags" -o "$run/bin/$item/$program$suffix" "./cmd/$program"
        fi
    done
done
if [ -n "$linux_tools_run_id" ]; then
    "$run/tools/notices" record-core --repo "$root" --run "$run" --version "$version" --linux-tools-run "$root/build/out/$linux_tools_run_id"
else
    "$run/tools/notices" record-core --repo "$root" --run "$run" --version "$version"
fi
printf '核心候选产物：%s\n' "$run"
