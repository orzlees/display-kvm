#!/usr/bin/env bash
# 统一 Linux / macOS 的 Go 单元测试与静态检查入口，供 ci-test.yml 与 build.yml 共用。
set -euo pipefail

script_dir=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
repo_root=$(CDPATH='' cd "$script_dir/../.." && pwd -P)

# 复用共享工具链校验函数（修复 DISPLAYKVM_GO_VERSION 漏检并严格对齐 go/version 语义）。
# shellcheck source=build/lib/common.sh
. "$repo_root/build/lib/common.sh"

mode=""
enable_race=false
offline=false
skip_cross_check=false

while [ "$#" -gt 0 ]; do
  case "$1" in
    --mode)
      [ "$#" -ge 2 ] || { echo "unix-go-test: --mode 缺少参数值" >&2; exit 1; }
      mode=$2
      shift 2
      ;;
    --race)
      enable_race=true
      shift
      ;;
    --offline)
      offline=true
      shift
      ;;
    --skip-cross-check)
      skip_cross_check=true
      shift
      ;;
    *)
      echo "unix-go-test: 未知参数：$1" >&2
      exit 1
      ;;
  esac
done

case "$mode" in
  linux|macos) ;;
  *)
    echo "unix-go-test: --mode 必须为 linux 或 macos（当前：${mode:-<空>}）" >&2
    exit 1
    ;;
esac

check_go_version
echo "Go toolchain: $actual_go"

cd "$repo_root"

# 统一在 desktop/.cache 下预取动态解析的锁定模块（配合 actions/cache 复用），
# 预取结束后切换 GOPROXY=off / GOSUMDB=off 确保测试与静态检查严格离线执行。
export GOMODCACHE="$repo_root/desktop/.cache/gomod"
export GOCACHE="$repo_root/desktop/.cache/build"
export GOTMPDIR="$repo_root/desktop/.cache/tmp"
export TMPDIR="$repo_root/desktop/.cache/tmp"
mkdir -p "$GOMODCACHE" "$GOCACHE" "$GOTMPDIR"

if [ "$offline" = false ]; then
  modules=()
  while IFS= read -r mod; do
    [ -n "$mod" ] && modules+=("$mod")
  done < <(sh build/ci/resolve-desktop-modules.sh desktop/go.mod)
  [ "${#modules[@]}" -gt 0 ] || {
    echo "未解析到 desktop/go.mod 外部模块列表" >&2
    exit 1
  }
  GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org go -C desktop mod download "${modules[@]}"
else
  echo "unix-go-test: --offline enabled, reusing local desktop/.cache/gomod"
fi
export GOPROXY=off
export GOSUMDB=off

if [ "$mode" = "linux" ]; then
  if [ "$enable_race" = true ]; then
    # -race 需要 CGO 支持；根模块为纯 Go 标准库，开启 CGO 仅用于竞态检测器运行时。
    CGO_ENABLED=1 go test -race -count=1 ./cmd/... ./internal/... ./packaging/...
  else
    CGO_ENABLED=0 go test -count=1 ./cmd/... ./internal/... ./packaging/...
  fi
  CGO_ENABLED=0 go vet ./cmd/... ./internal/... ./packaging/...
  # Linux 无头 runner 不安装 GTK/WebKit 开发头，桌面契约测试使用 Wails purego 标签执行。
  CGO_ENABLED=0 go -C desktop test -tags purego -count=1 ./...
  CGO_ENABLED=0 go -C desktop vet -tags purego ./...
else
  export CGO_ENABLED=1
  export MACOSX_DEPLOYMENT_TARGET=13.0
  export CGO_CFLAGS='-mmacosx-version-min=13.0'
  export CGO_LDFLAGS='-mmacosx-version-min=13.0'
  if [ "$enable_race" = true ]; then
    go test -race -count=1 ./cmd/... ./internal/... ./packaging/...
    go vet ./cmd/... ./internal/... ./packaging/...
    go -C desktop test -race -count=1 ./...
    go -C desktop vet ./...
  else
    go test -count=1 ./cmd/... ./internal/... ./packaging/...
    go vet ./cmd/... ./internal/... ./packaging/...
    go -C desktop test -count=1 ./...
    go -C desktop vet ./...
  fi
fi

# 固化跨平台交叉静态检查与测试编译门禁（B03-X4 / 线索-4）：
# 对 windows/{amd64,arm64} 与 linux/{amd64,arm64}（linux 桌面加 -tags=purego）
# 执行 CGO_ENABLED=0 的 go vet 与逐包 go test -c -o /dev/null。
compile_check_target() {
  local target_os=$1
  local target_arch=$2
  local desktop_tags=$3
  local pkg

  echo "Cross check: ${target_os}/${target_arch} (root + desktop)"
  GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
    go vet ./cmd/... ./internal/... ./packaging/...
  while IFS= read -r pkg; do
    [ -n "$pkg" ] || continue
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
      go test -c -o /dev/null "$pkg"
  done < <(GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 go list ./cmd/... ./internal/... ./packaging/...)

  if [ -n "$desktop_tags" ]; then
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
      go -C desktop vet -tags "$desktop_tags" ./...
    while IFS= read -r pkg; do
      [ -n "$pkg" ] || continue
      GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
        go -C desktop test -tags "$desktop_tags" -c -o /dev/null "$pkg"
    done < <(GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 go -C desktop list -tags "$desktop_tags" ./...)
  else
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
      go -C desktop vet ./...
    while IFS= read -r pkg; do
      [ -n "$pkg" ] || continue
      GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
        go -C desktop test -c -o /dev/null "$pkg"
    done < <(GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 go -C desktop list ./...)
  fi
}

if [ "$skip_cross_check" = false ]; then
  compile_check_target windows amd64 ""
  compile_check_target windows arm64 ""
  compile_check_target linux amd64 "purego"
  compile_check_target linux arm64 "purego"
else
  echo "unix-go-test: --skip-cross-check enabled, skipping cross compile checks"
fi
