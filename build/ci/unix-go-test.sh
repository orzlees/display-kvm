#!/usr/bin/env bash
# 统一 Linux / macOS 的 Go 单元测试与静态检查入口，供 ci-test.yml 与 build.yml 共用。
set -euo pipefail

mode=""
enable_race=false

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

actual_go=$(go env GOVERSION)
echo "Go toolchain: $actual_go"
[[ "$actual_go" =~ ^go([0-9]+)\.([0-9]+)(\.([0-9]+))? ]] || {
  echo "无法识别Go版本：$actual_go" >&2
  exit 1
}
major=${BASH_REMATCH[1]}
minor=${BASH_REMATCH[2]}
patch=${BASH_REMATCH[4]:-0}
if [ "$major" -lt 1 ] || { [ "$major" -eq 1 ] && [ "$minor" -lt 26 ]; } || { [ "$major" -eq 1 ] && [ "$minor" -eq 26 ] && [ "$patch" -lt 10 ]; }; then
  echo "必须使用 Go >= go1.26.10 工具链（当前：$actual_go）" >&2
  exit 1
fi

# 统一在 desktop/.cache 下预取动态解析的锁定模块（配合 actions/cache 复用），
# 预取结束后切换 GOPROXY=off / GOSUMDB=off 确保测试与静态检查严格离线执行。
export GOMODCACHE="$PWD/desktop/.cache/gomod"
export GOCACHE="$PWD/desktop/.cache/build"
export GOTMPDIR="$PWD/desktop/.cache/tmp"
export TMPDIR="$PWD/desktop/.cache/tmp"
mkdir -p "$GOMODCACHE" "$GOCACHE" "$GOTMPDIR"

modules=()
while IFS= read -r mod; do
  [ -n "$mod" ] && modules+=("$mod")
done < <(sh build/ci/resolve-desktop-modules.sh desktop/go.mod)
[ "${#modules[@]}" -gt 0 ] || {
  echo "未解析到 desktop/go.mod 外部模块列表" >&2
  exit 1
}

GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org go -C desktop mod download "${modules[@]}"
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
