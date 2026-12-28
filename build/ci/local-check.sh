#!/usr/bin/env bash
# 本地 CI 等价检查入口（零临时文件，全阶段非短路并汇总全部失败项）。
# 默认执行 --lint（静态检查 + 交叉 go vet + Python 门禁单测）；
# 指定 --full 追加执行 unix-go-test（含 -race）与前端完整检查。
set -euo pipefail

# 递归调用熔断哨兵：防止被子测试或 git hook 再次唤起导致无限递归。
if [ "${DISPLAYKVM_LOCAL_CHECK_ACTIVE:-0}" = "1" ]; then
  echo "local-check: 检测到递归调用（DISPLAYKVM_LOCAL_CHECK_ACTIVE=1），已中止执行。" >&2
  exit 1
fi
export DISPLAYKVM_LOCAL_CHECK_ACTIVE=1

usage() {
  cat <<'EOF'
用法：bash build/ci/local-check.sh [--lint | --full] [--offline] [-h | --help]

选项：
  --lint      仅执行静态检查、交叉 go vet 与 Python CI 单测（默认）
  --full      在 --lint 基础上追加 unix-go-test（--race）与前端完整门禁
  --offline   严格离线模式（导出 GOPROXY=off、GOSUMDB=off，跳过在线依赖下载）
  -h, --help  显示帮助信息
EOF
}

mode="lint"
offline=false

while [ "$#" -gt 0 ]; do
  case "$1" in
    --lint)
      mode="lint"
      shift
      ;;
    --full)
      mode="full"
      shift
      ;;
    --offline)
      offline=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "local-check: 未知参数：$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

caller_pwd=$(pwd -P)
script_dir=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
repo_root=$(CDPATH='' cd "$script_dir/../.." && pwd -P)
ci_workflow="$repo_root/.github/workflows/ci-test.yml"

# 在 export GOENV=off 之前预采集用户 go env 中的 GOBIN 与 GOPATH，避免丢失 go env -w 配置。
user_gobin=""
user_gopath=""
if command -v go >/dev/null 2>&1; then
  user_gobin=$(go env GOBIN 2>/dev/null || true)
  user_gopath=$(go env GOPATH 2>/dev/null || true)
fi

# 对齐 CI Go 环境；不主动 export DISPLAYKVM_GO_VERSION，仅透传调用方显式值。
export GOENV=off
export GOWORK=off
export GOTOOLCHAIN=local
export GOFLAGS=-mod=readonly

# 与 unix-go-test.sh 对齐缓存目录：仅当 desktop/.cache/gomod 非空且调用方未显式设置三项缓存变量时统一复用。
desktop_gomod_cache="$repo_root/desktop/.cache/gomod"
desktop_gomod_nonempty=false
if [ -d "$desktop_gomod_cache" ] && [ -n "$(ls -A "$desktop_gomod_cache" 2>/dev/null || true)" ]; then
  desktop_gomod_nonempty=true
fi

if [ "$desktop_gomod_nonempty" = true ] && [ -z "${GOMODCACHE:-}" ] && [ -z "${GOCACHE:-}" ] && [ -z "${GOTMPDIR:-}" ]; then
  export GOMODCACHE="$desktop_gomod_cache"
  export GOCACHE="$repo_root/desktop/.cache/build"
  export GOTMPDIR="$repo_root/desktop/.cache/tmp"
  mkdir -p "$GOCACHE" "$GOTMPDIR"
fi

if [ "$offline" = true ]; then
  export GOPROXY=off
  export GOSUMDB=off
  if [ "$mode" = "full" ] && [ "$desktop_gomod_nonempty" = false ]; then
    echo "[WARN] --full --offline 模式下 desktop/.cache/gomod 为空；请先在线执行一次 'bash build/ci/local-check.sh --full' 或 'bash build/ci/unix-go-test.sh --mode <macos|linux> --race' 预热模块缓存。" >&2
  fi
fi

is_exec_file() {
  [ -n "${1:-}" ] && [ -f "$1" ] && [ -x "$1" ]
}

# 基于调用方原始工作目录将文件路径规范化为绝对物理路径，避免后续切到 desktop/ 后相对路径漂移。
to_abs_file() {
  local raw=${1:-}
  local base_dir="" file_name="" abs_dir=""
  [ -n "$raw" ] || return 1
  base_dir=$(dirname "$raw")
  file_name=$(basename "$raw")
  case "$raw" in
    /*) abs_dir=$(CDPATH='' cd "$base_dir" 2>/dev/null && pwd -P) || return 1 ;;
    *) abs_dir=$(CDPATH='' cd "$caller_pwd/$base_dir" 2>/dev/null && pwd -P) || return 1 ;;
  esac
  if [ "$abs_dir" = "/" ]; then
    printf '/%s\n' "$file_name"
  else
    printf '%s/%s\n' "$abs_dir" "$file_name"
  fi
}

golangci_lint_bin=""
golangci_lint_err=""

resolve_golangci_lint() {
  local cand="" abs_cand="" gp="" rest=""

  if [ -n "${GOLANGCI_LINT_BIN:-}" ]; then
    abs_cand=$(to_abs_file "$GOLANGCI_LINT_BIN" 2>/dev/null || true)
    if is_exec_file "$abs_cand"; then
      golangci_lint_bin="$abs_cand"
      return 0
    fi
    # 显式指定无效时严禁静默回退 PATH，避免误用非预期二进制或可执行目录。
    golangci_lint_err="显式指定的 GOLANGCI_LINT_BIN 不可执行或不是常规文件：$GOLANGCI_LINT_BIN"
    return 1
  fi

  cand=$(command -v golangci-lint 2>/dev/null || true)
  abs_cand=$(to_abs_file "$cand" 2>/dev/null || true)
  if is_exec_file "$abs_cand"; then
    golangci_lint_bin="$abs_cand"
    return 0
  fi

  if [ -n "${HOME:-}" ]; then
    abs_cand=$(to_abs_file "$HOME/.local/bin/golangci-lint" 2>/dev/null || true)
    if is_exec_file "$abs_cand"; then
      golangci_lint_bin="$abs_cand"
      return 0
    fi
  fi

  if [ -n "$user_gobin" ]; then
    abs_cand=$(to_abs_file "$user_gobin/golangci-lint" 2>/dev/null || true)
    if is_exec_file "$abs_cand"; then
      golangci_lint_bin="$abs_cand"
      return 0
    fi
  fi

  if [ -n "$user_gopath" ]; then
    rest="${user_gopath}:"
    while [ -n "$rest" ]; do
      gp=${rest%%:*}
      rest=${rest#*:}
      if [ -n "$gp" ]; then
        abs_cand=$(to_abs_file "$gp/bin/golangci-lint" 2>/dev/null || true)
        if is_exec_file "$abs_cand"; then
          golangci_lint_bin="$abs_cand"
          return 0
        fi
      fi
    done
  fi

  if [ -n "${HOME:-}" ]; then
    abs_cand=$(to_abs_file "$HOME/go/bin/golangci-lint" 2>/dev/null || true)
    if is_exec_file "$abs_cand"; then
      golangci_lint_bin="$abs_cand"
      return 0
    fi
  fi

  golangci_lint_err="未找到可执行的 golangci-lint（已查找 PATH、~/.local/bin、GOBIN、GOPATH/bin、~/go/bin）"
  return 1
}

resolve_golangci_lint || true

# 单源解析 .github/workflows/ci-test.yml 中的 GO_VERSION、两步 golangci-lint version 与 node-version。
parse_ci_versions() {
  local wf=$1
  if [ ! -f "$wf" ]; then
    echo "local-check: 缺少 CI 工作流文件：$wf" >&2
    return 1
  fi

  awk '
    function clean(val) {
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", val)
      sub(/(^|[[:space:]]+)#.*/, "", val)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", val)
      if ((substr(val, 1, 1) == "\x27" && substr(val, length(val), 1) == "\x27") ||
          (substr(val, 1, 1) == "\"" && substr(val, length(val), 1) == "\"")) {
        val = substr(val, 2, length(val) - 2)
      }
      return val
    }
    BEGIN {
      go_ver = ""
      node_ver = ""
      in_gl = 0
      gl_actions = 0
      gl_count = 0
    }
    {
      line = $0
      sub(/\r$/, "", line)

      if (go_ver == "" && line ~ /^[[:space:]]*GO_VERSION:[[:space:]]*/) {
        v = line
        sub(/^[[:space:]]*GO_VERSION:[[:space:]]*/, "", v)
        go_ver = clean(v)
      }

      if (node_ver == "" && line ~ /^[[:space:]]*node-version:[[:space:]]*/) {
        v = line
        sub(/^[[:space:]]*node-version:[[:space:]]*/, "", v)
        node_ver = clean(v)
      }

      if (line ~ /^[[:space:]]*-?[[:space:]]*uses:[[:space:]]*golangci\/golangci-lint-action@/) {
        in_gl = 1
        gl_actions++
        next
      }

      if (in_gl == 1) {
        if (line ~ /^[[:space:]]*version:[[:space:]]*/) {
          v = line
          sub(/^[[:space:]]*version:[[:space:]]*/, "", v)
          gl_count++
          gl_vers[gl_count] = clean(v)
          in_gl = 0
          next
        }
        if (line ~ /^[[:space:]]*-[[:space:]]+/) {
          in_gl = 0
        }
      }
    }
    END {
      gl_joined = ""
      for (i = 1; i <= gl_count; i++) {
        gl_joined = (i == 1 ? gl_vers[i] : gl_joined "," gl_vers[i])
      }
      printf "%s|%s|%s|%d|%d\n", go_ver, gl_joined, node_ver, gl_count, gl_actions
    }
  ' "$wf"
}

strip_version_prefix() {
  local v=$1
  v=${v#go}
  v=${v#v}
  printf '%s' "$v"
}

check_golangci_and_node_drift() {
  local ci_gl_ver=$1
  local ci_node_ver=$2
  local gl_out="" actual_gl="" actual_gl_norm="" ci_gl_norm=""
  local node_out="" actual_node_major="" ci_node_major=""

  if [ -z "$golangci_lint_bin" ]; then
    echo "local-check: ${golangci_lint_err:-缺少 golangci-lint}" >&2
    return 1
  fi

  gl_out=$("$golangci_lint_bin" --version 2>&1) || {
    echo "local-check: 执行 $golangci_lint_bin --version 失败：$gl_out" >&2
    return 1
  }
  echo "本机 golangci-lint：$golangci_lint_bin ($gl_out)"
  actual_gl=$(printf '%s\n' "$gl_out" | sed -nE 's/.*version[[:space:]]+v?([0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?).*/\1/p' | head -n 1)
  if [ -z "$actual_gl" ]; then
    actual_gl=$(printf '%s\n' "$gl_out" | sed -nE 's/^v?([0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?)$/\1/p' | head -n 1)
  fi
  actual_gl_norm=$(strip_version_prefix "$actual_gl")
  ci_gl_norm=$(strip_version_prefix "$ci_gl_ver")
  if [ -z "$actual_gl_norm" ]; then
    echo "[WARN] 无法从 golangci-lint --version 输出解析版本号：$gl_out" >&2
  elif [ "$actual_gl_norm" != "$ci_gl_norm" ]; then
    echo "[WARN] 本机 golangci-lint 版本 (${actual_gl_norm}) 与 CI 锁定版本 (${ci_gl_ver}) 不一致。" >&2
  fi

  if command -v node >/dev/null 2>&1; then
    node_out=$(node -v 2>/dev/null || true)
    actual_node_major=$(strip_version_prefix "$node_out")
    actual_node_major=${actual_node_major%%.*}
    ci_node_major=$(strip_version_prefix "$ci_node_ver")
    ci_node_major=${ci_node_major%%.*}
    echo "本机 Node：$node_out"
    if [ -n "$actual_node_major" ] && [ "$actual_node_major" != "$ci_node_major" ]; then
      echo "[WARN] 本机 Node 主版本 (${actual_node_major}) 与 CI 锁定主版本 (${ci_node_major}) 不一致。" >&2
    fi
  else
    echo "[WARN] 未检测到 node，跳过与 CI 锁定 Node 版本 (${ci_node_ver}) 的比对。" >&2
  fi
}

step_toolchain_check() {
  local parsed="" ci_go_ver="" ci_gl_joined="" ci_node_ver=""
  local ci_gl_count=0 ci_gl_actions=0 ci_gl_ver=""
  local actual_go="" actual_go_norm="" ci_go_norm=""

  parsed=$(parse_ci_versions "$ci_workflow") || return 1
  IFS='|' read -r ci_go_ver ci_gl_joined ci_node_ver ci_gl_count ci_gl_actions <<EOF
$parsed
EOF

  if [ -z "$ci_go_ver" ]; then
    echo "local-check: 未能从 $ci_workflow 解析 GO_VERSION" >&2
    return 1
  fi
  if [ "$ci_gl_actions" -lt 2 ] || [ "$ci_gl_count" -ne "$ci_gl_actions" ] || [ -z "$ci_gl_joined" ]; then
    echo "local-check: 未能从 $ci_workflow 解析出全部 golangci-lint-action version（步骤 ${ci_gl_actions} 处，版本 ${ci_gl_count} 处）" >&2
    return 1
  fi

  local rest="${ci_gl_joined}," item="" gl_seen=0
  while [ -n "$rest" ]; do
    item=${rest%%,*}
    rest=${rest#*,}
    gl_seen=$((gl_seen + 1))
    if [ -z "$item" ]; then
      echo "local-check: $ci_workflow 中存在空的 golangci-lint version（第 ${gl_seen} 处）" >&2
      return 1
    fi
    if [ -z "$ci_gl_ver" ]; then
      ci_gl_ver="$item"
    elif [ "$item" != "$ci_gl_ver" ]; then
      echo "local-check: $ci_workflow 中多个 golangci-lint-action 的 version 不一致：$ci_gl_joined" >&2
      return 1
    fi
  done
  if [ "$gl_seen" -ne "$ci_gl_actions" ]; then
    echo "local-check: $ci_workflow 中 golangci-lint version 数量不匹配（解析 ${gl_seen} 处，期望 ${ci_gl_actions} 处）" >&2
    return 1
  fi

  if [ -z "$ci_node_ver" ]; then
    echo "local-check: 未能从 $ci_workflow 解析 node-version" >&2
    return 1
  fi

  echo "CI 锁定版本：Go=${ci_go_ver}, golangci-lint=${ci_gl_ver}, Node=${ci_node_ver}"

  # 由子进程调用 build/lib/common.sh 的 check_go_version，严格遵循最低版本与透传约束。
  (
    # shellcheck source=build/lib/common.sh
    . "$repo_root/build/lib/common.sh"
    check_go_version
    echo "本机 Go 工具链：$actual_go"
  ) || return 1

  actual_go=$(go env GOVERSION) || return 1
  actual_go_norm=$(strip_version_prefix "$actual_go")
  ci_go_norm=$(strip_version_prefix "$ci_go_ver")
  if [ "$actual_go_norm" != "$ci_go_norm" ]; then
    echo "[WARN] 本机 Go 版本 (${actual_go}) 与 CI 锁定版本 (${ci_go_ver}) 不一致。" >&2
  fi

  check_golangci_and_node_drift "$ci_gl_ver" "$ci_node_ver"
}

step_golangci_root_host() {
  [ -n "$golangci_lint_bin" ] || { echo "local-check: ${golangci_lint_err:-缺少 golangci-lint}" >&2; return 1; }
  cd "$repo_root"
  "$golangci_lint_bin" run ./cmd/... ./internal/... ./packaging/...
}

step_golangci_desktop_host() {
  [ -n "$golangci_lint_bin" ] || { echo "local-check: ${golangci_lint_err:-缺少 golangci-lint}" >&2; return 1; }
  cd "$repo_root/desktop"
  "$golangci_lint_bin" run --config=../.golangci.yml --build-tags purego ./...
}

step_golangci_root_linux() {
  [ -n "$golangci_lint_bin" ] || { echo "local-check: ${golangci_lint_err:-缺少 golangci-lint}" >&2; return 1; }
  cd "$repo_root"
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 "$golangci_lint_bin" run ./cmd/... ./internal/... ./packaging/...
}

step_golangci_desktop_linux() {
  [ -n "$golangci_lint_bin" ] || { echo "local-check: ${golangci_lint_err:-缺少 golangci-lint}" >&2; return 1; }
  cd "$repo_root/desktop"
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 "$golangci_lint_bin" run --config=../.golangci.yml --build-tags purego ./...
}

step_cross_vet_root() {
  local target_os=$1
  local target_arch=$2
  cd "$repo_root"
  GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 go vet ./cmd/... ./internal/... ./packaging/...
}

step_cross_vet_desktop() {
  local target_os=$1
  local target_arch=$2
  local tags=${3:-}
  cd "$repo_root"
  if [ -n "$tags" ]; then
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 go -C desktop vet -tags "$tags" ./...
  else
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 go -C desktop vet ./...
  fi
}

step_python_ci_tests() {
  cd "$repo_root"
  PYTHONDONTWRITEBYTECODE=1 python3 -m unittest build/linux/test_bundle.py build/test_ci_artifacts.py build/test_ci_gates.py build/test_windows_ci_guards.py
}

step_unix_go_test() {
  local host_os=$1
  local os_mode=""
  case "$host_os" in
    Darwin) os_mode="macos" ;;
    Linux) os_mode="linux" ;;
    *)
      echo "local-check: 不支持的宿主系统：$host_os" >&2
      return 1
      ;;
  esac
  cd "$repo_root"
  if [ "$offline" = true ]; then
    bash "$repo_root/build/ci/unix-go-test.sh" --mode "$os_mode" --race --offline
  else
    bash "$repo_root/build/ci/unix-go-test.sh" --mode "$os_mode" --race
  fi
}

step_frontend_missing_node_modules() {
  echo "local-check: --offline 模式下缺少 desktop/frontend/node_modules，请先在线执行 npm ci。" >&2
  return 1
}

step_frontend_npm_ci() {
  cd "$repo_root/desktop/frontend"
  npm ci --no-audit --no-fund
}

step_frontend_lint() {
  cd "$repo_root/desktop/frontend"
  npm run lint
}

step_frontend_typecheck() {
  cd "$repo_root/desktop/frontend"
  npm run typecheck
}

step_frontend_vitest() {
  cd "$repo_root/desktop/frontend"
  ./node_modules/.bin/vitest run
}

step_frontend_test_scripts() {
  cd "$repo_root/desktop/frontend"
  npm run test:scripts
}

step_frontend_build() {
  cd "$repo_root"
  sh desktop/build-frontend.sh --skip-install || return 1
  if [ ! -f "$repo_root/desktop/uiassets/dist/index.html" ] || [ ! -s "$repo_root/desktop/uiassets/dist/index.html" ]; then
    echo "local-check: 缺少非空产物 desktop/uiassets/dist/index.html" >&2
    return 1
  fi
  if [ ! -f "$repo_root/desktop/uiassets/dist-licenses/frontend-licenses.json" ] || [ ! -s "$repo_root/desktop/uiassets/dist-licenses/frontend-licenses.json" ]; then
    echo "local-check: 缺少非空产物 desktop/uiassets/dist-licenses/frontend-licenses.json" >&2
    return 1
  fi
}

step_names=()
step_results=()
failed=0

run_step() {
  local name=$1
  shift
  local rc=0
  echo ""
  echo "==> [${name}]"
  # 使用子进程隔离并在子进程内部显式维持 set -euo pipefail，避免 bash 在 if 条件下关闭 errexit。
  set +e
  (
    set -euo pipefail
    "$@"
  )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    step_names+=("$name")
    step_results+=("PASS")
    echo "<== [${name}] PASS"
  else
    step_names+=("$name")
    step_results+=("FAIL")
    failed=$((failed + 1))
    echo "<== [${name}] FAIL (exit ${rc})" >&2
  fi
}

host_os=$(uname -s)

# 1. 工具链与版本单源校验
run_step "toolchain-check" step_toolchain_check

# 2. 本机宿主口径 golangci-lint
run_step "golangci-lint-root-host" step_golangci_root_host
run_step "golangci-lint-desktop-host" step_golangci_desktop_host

# 3. 非 Linux 宿主追加 CI Linux 口径 golangci-lint
if [ "$host_os" != "Linux" ]; then
  run_step "golangci-lint-root-linux" step_golangci_root_linux
  run_step "golangci-lint-desktop-linux" step_golangci_desktop_linux
fi

# 4. 跨平台交叉 go vet（12 项全量执行，windows 不带 purego，darwin/linux desktop 带 purego）
for arch in amd64 arm64; do
  run_step "cross-vet-windows-${arch}-root" step_cross_vet_root windows "$arch"
  run_step "cross-vet-windows-${arch}-desktop" step_cross_vet_desktop windows "$arch" ""
  run_step "cross-vet-darwin-${arch}-root" step_cross_vet_root darwin "$arch"
  run_step "cross-vet-darwin-${arch}-desktop" step_cross_vet_desktop darwin "$arch" "purego"
  run_step "cross-vet-linux-${arch}-root" step_cross_vet_root linux "$arch"
  run_step "cross-vet-linux-${arch}-desktop" step_cross_vet_desktop linux "$arch" "purego"
done

# 5. Python CI 门禁与构建脚本单测
run_step "python-ci-tests" step_python_ci_tests

# 6-7. --full 追加 Go 单测（含 -race）与前端完整门禁
if [ "$mode" = "full" ]; then
  run_step "unix-go-test" step_unix_go_test "$host_os"

  if [ "$offline" = true ] && [ ! -d "$repo_root/desktop/frontend/node_modules" ]; then
    run_step "frontend-check" step_frontend_missing_node_modules
  else
    if [ "$offline" = false ]; then
      run_step "frontend-npm-ci" step_frontend_npm_ci
    fi
    run_step "frontend-lint" step_frontend_lint
    run_step "frontend-typecheck" step_frontend_typecheck
    run_step "frontend-vitest" step_frontend_vitest
    run_step "frontend-test-scripts" step_frontend_test_scripts
    run_step "frontend-build" step_frontend_build
  fi
fi

echo ""
echo "==================== local-check 汇总 (${mode}, offline=${offline}) ===================="
printf '%-36s | %s\n' "步骤" "状态"
printf '%-36s-+-%s\n' "------------------------------------" "------"
total=${#step_names[@]}
for ((i = 0; i < total; i++)); do
  printf '%-36s | %s\n' "${step_names[$i]}" "${step_results[$i]}"
done
echo "================================================================================"
echo "总计：${total} 项，通过：$((total - failed)) 项，失败：${failed} 项"

[ "$failed" -eq 0 ]
