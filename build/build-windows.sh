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
for value in "$version" "$run_id"; do
    case "$value" in [A-Za-z0-9]*) ;; *) die '标签必须以字母或数字开头' ;; esac
    case "$value" in *[!A-Za-z0-9._-]*) die '标签包含无效字符' ;; esac
    [ "${#value}" -le 64 ] || die '标签不能超过64字符'
done
# 此入口可在已准备桌面模块缓存的POSIX构建机交叉编译；编译不等于Windows运行验证。
# 运行编号独占，失败现场不清理；链接拒绝逻辑及原始字节核验继续由notices统一负责。
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT=
export CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
check_go_version
# 严格离线打包：本脚本不调用 npm；生产构建（-tags production）要求前端产物已提前生成至 desktop/uiassets/dist。
frontend_dist_index="$root/desktop/uiassets/dist/index.html"
[ ! -L "$root/desktop" ] && [ ! -L "$root/desktop/uiassets" ] && [ ! -L "$root/desktop/uiassets/dist" ] || die '前端产物路径不得为符号链接'
if [ ! -e "$frontend_dist_index" ]; then
    die '缺少前端构建产物 desktop/uiassets/dist/index.html；请先运行 desktop/build-frontend.sh 构建前端。'
fi
[ ! -L "$frontend_dist_index" ] && [ -f "$frontend_dist_index" ] && [ -s "$frontend_dist_index" ] || die '前端构建产物 desktop/uiassets/dist/index.html 无效或为空；请重新运行 desktop/build-frontend.sh。'
[ ! -L "$root/build" ] && [ ! -L "$root/build/out" ] || die '构建输出不得为符号链接'
if [ ! -e "$root/build/out" ]; then mkdir "$root/build/out"; fi
run=$root/build/out/$run_id
mkdir "$run" || die '运行编号已存在，请使用新编号'
printf '%s\n' displaykvm-windows-build-v1 > "$run/.displaykvm-run"
mkdir "$run/tools" "$run/cache" "$run/cache/gomod" "$run/cache/build" "$run/cache/tmp"
export GOMODCACHE="$run/cache/gomod" GOCACHE="$run/cache/build" GOTMPDIR="$run/cache/tmp" TMPDIR="$run/cache/tmp"
host_os=$(go env GOHOSTOS)
host_arch=$(go env GOHOSTARCH)
cd "$root"
GOOS=$host_os GOARCH=$host_arch go build -mod=readonly -trimpath -buildvcs=false -o "$run/tools/notices" ./packaging/notices
# 当前项目没有额外版本ldflags；预构建前端产物通过 -tags production 离线内嵌。保留调试/构建信息供许可及入口核查，
# 只加Windows GUI子系统标记，不运行Wails模板的tidy、图标生成、npm或安装器任务。
GOMODCACHE="$root/desktop/.cache/gomod" GOOS=windows GOARCH=${target#windows-} \
    go -C "$root/desktop" build -mod=readonly -tags production -trimpath -buildvcs=false \
    -ldflags='-H=windowsgui' -o "$run/displaykvm.exe" .
"$run/tools/notices" record-windows --repo "$root" --run "$run" --version "$version" --target "$target"
printf 'Windows桌面构建候选：%s\n' "$run"
