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
version_pins_file="$repo_root/build/version-pins.env"
ci_workflow="$repo_root/.github/workflows/ci-test.yml"
build_workflow="$repo_root/.github/workflows/build.yml"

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

# 单源解析 build/version-pins.env 中的锁定版本字段。
parse_version_pins() {
  local pins=$1
  if [ ! -f "$pins" ]; then
    echo "local-check: 缺少单一版本真源文件：$pins" >&2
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
    {
      line = $0
      sub(/\r$/, "", line)
      if (line ~ /^[[:space:]]*$/ || line ~ /^[[:space:]]*#/) next
      eq = index(line, "=")
      if (eq == 0) next
      key = substr(line, 1, eq - 1)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", key)
      val = clean(substr(line, eq + 1))
      if (key == "GO_VERSION") go_ver = val
      else if (key == "DISPLAYKVM_GO_VERSION") disp_go = val
      else if (key == "GOLANGCI_LINT_VERSION") gl_ver = val
      else if (key == "NODE_VERSION") node_ver = val
      else if (key == "LINUX_DEBIAN_IMAGE") debian_img = val
    }
    END {
      printf "%s|%s|%s|%s|%s\n", go_ver, disp_go, gl_ver, node_ver, debian_img
    }
  ' "$pins"
}

# 从 YAML 中提取 env/with 键或 inputs.<name>.default 的标量值（去引号与行内注释）。
extract_yaml_key_values() {
  local file=$1
  local target_key=$2
  awk -v k="$target_key" '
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
    {
      line = $0
      sub(/\r$/, "", line)
      if (line ~ /^[[:space:]]*#/) next
      if (match(line, "^[[:space:]]*" k ":[[:space:]]*")) {
        v = substr(line, RSTART + RLENGTH)
        print clean(v)
      }
    }
  ' "$file"
}

extract_action_input_default() {
  local file=$1
  local input_name=$2
  awk -v inp="$input_name" '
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
    BEGIN { in_inputs = 0; in_target = 0; target_indent = -1 }
    {
      line = $0
      sub(/\r$/, "", line)
      if (line ~ /^inputs:[[:space:]]*$/) { in_inputs = 1; next }
      if (in_inputs && line ~ /^[^[:space:]#]/) { in_inputs = 0; in_target = 0 }
      if (!in_inputs) next
      if (line ~ "^[[:space:]]+" inp ":[[:space:]]*$") {
        match(line, /^[[:space:]]+/)
        target_indent = RLENGTH
        in_target = 1
        next
      }
      if (in_target) {
        if (line ~ /^[[:space:]]*$/ || line ~ /^[[:space:]]*#/) next
        match(line, /^[[:space:]]*/)
        if (RLENGTH <= target_indent) { in_target = 0; next }
        if (match(line, /^[[:space:]]+default:[[:space:]]*/)) {
          print clean(substr(line, RSTART + RLENGTH))
          in_target = 0
        }
      }
    }
  ' "$file"
}

check_gomod_go_version() {
  local mod_file=$1
  local expected_go=$2
  if [ ! -f "$mod_file" ]; then
    echo "local-check: 缺少模块文件：$mod_file" >&2
    return 1
  fi
  local got=""
  got=$(awk '
    {
      line = $0
      sub(/\r$/, "", line)
      if (line ~ /^go[[:space:]]+[0-9]+\.[0-9]+(\.[0-9]+)?[[:space:]]*$/) {
        sub(/^go[[:space:]]+/, "", line)
        gsub(/[[:space:]]+$/, "", line)
        print line
        exit
      }
    }
  ' "$mod_file")
  if [ "$got" != "$expected_go" ]; then
    echo "local-check: $mod_file 的 go 版本（${got:-<空>}）与 build/version-pins.env（${expected_go}）不一致" >&2
    return 1
  fi
}

check_workflow_alignment() {
  local wf=$1
  local expected_go=$2
  local expected_disp_go=$3
  local expected_gl=$4
  local expected_node=$5
  local expected_debian=$6
  local require_debian=${7:-0}

  if [ ! -f "$wf" ]; then
    echo "local-check: 缺少工作流文件：$wf" >&2
    return 1
  fi

  local val="" go_count=0 disp_count=0 gl_count=0 node_count=0 img_count=0
  while IFS= read -r val; do
    go_count=$((go_count + 1))
    if [ -z "$val" ]; then
      echo "local-check: 未能从 $wf 解析 GO_VERSION" >&2
      return 1
    fi
    if [ "$val" != "$expected_go" ]; then
      echo "local-check: $wf 中 GO_VERSION（${val}）与 build/version-pins.env（${expected_go}）不一致" >&2
      return 1
    fi
  done < <(extract_yaml_key_values "$wf" "GO_VERSION")
  if [ "$go_count" -lt 1 ]; then
    echo "local-check: 未能从 $wf 解析 GO_VERSION" >&2
    return 1
  fi

  while IFS= read -r val; do
    disp_count=$((disp_count + 1))
    if [ "$val" != "$expected_disp_go" ]; then
      echo "local-check: $wf 中 DISPLAYKVM_GO_VERSION（${val:-<空>}）与 build/version-pins.env（${expected_disp_go}）不一致" >&2
      return 1
    fi
  done < <(extract_yaml_key_values "$wf" "DISPLAYKVM_GO_VERSION")
  if [ "$disp_count" -lt 1 ]; then
    echo "local-check: 未能从 $wf 解析 DISPLAYKVM_GO_VERSION" >&2
    return 1
  fi

  while IFS= read -r val; do
    gl_count=$((gl_count + 1))
    if [ -z "$val" ]; then
      echo "local-check: $wf 中存在空的 golangci-lint-version" >&2
      return 1
    fi
    case "$val" in
      '${{'*) continue ;;
    esac
    if [ "$val" != "$expected_gl" ]; then
      echo "local-check: $wf 中 golangci-lint-version（${val}）与 build/version-pins.env（${expected_gl}）不一致" >&2
      return 1
    fi
  done < <(extract_yaml_key_values "$wf" "golangci-lint-version")
  if [ "$gl_count" -lt 1 ]; then
    echo "local-check: $wf 缺少 golangci-lint-version 声明" >&2
    return 1
  fi

  while IFS= read -r val; do
    node_count=$((node_count + 1))
    if [ -z "$val" ]; then
      echo "local-check: $wf 中存在空的 node-version" >&2
      return 1
    fi
    case "$val" in
      '${{'*) continue ;;
    esac
    if [ "$val" != "$expected_node" ]; then
      echo "local-check: $wf 中 node-version（${val}）与 build/version-pins.env（${expected_node}）不一致" >&2
      return 1
    fi
  done < <(extract_yaml_key_values "$wf" "node-version")
  if [ "$node_count" -lt 1 ]; then
    echo "local-check: $wf 缺少 node-version 声明" >&2
    return 1
  fi

  if [ "$require_debian" -eq 1 ]; then
    img_count=0
    while IFS= read -r val; do
      img_count=$((img_count + 1))
      if [ "$val" != "$expected_debian" ]; then
        echo "local-check: $wf 中容器镜像（${val}）与 build/version-pins.env（${expected_debian}）不一致" >&2
        return 1
      fi
    done < <(extract_yaml_key_values "$wf" "image")
    if [ "$img_count" -lt 2 ]; then
      echo "local-check: $wf 缺少预期的固定 Debian 镜像声明（实际 ${img_count} 处）" >&2
      return 1
    fi
  fi
}

check_composite_actions_alignment() {
  local expected_go=$1
  local expected_gl=$2
  local expected_node=$3
  local act_setup="$repo_root/.github/actions/setup-go-desktop/action.yml"
  local act_lint="$repo_root/.github/actions/go-lint-gate/action.yml"
  local act_fe="$repo_root/.github/actions/frontend-verify/action.yml"
  local got=""

  for f in "$act_setup" "$act_lint" "$act_fe"; do
    if [ ! -f "$f" ]; then
      echo "local-check: 缺少共享 Composite Action：$f" >&2
      return 1
    fi
  done

  got=$(extract_action_input_default "$act_setup" "go-version")
  if [ "$got" != "$expected_go" ]; then
    echo "local-check: $act_setup 默认 go-version（${got:-<空>}）与 build/version-pins.env（${expected_go}）不一致" >&2
    return 1
  fi

  got=$(extract_action_input_default "$act_lint" "go-version")
  if [ "$got" != "$expected_go" ]; then
    echo "local-check: $act_lint 默认 go-version（${got:-<空>}）与 build/version-pins.env（${expected_go}）不一致" >&2
    return 1
  fi

  got=$(extract_action_input_default "$act_lint" "golangci-lint-version")
  if [ "$got" != "$expected_gl" ]; then
    echo "local-check: $act_lint 默认 golangci-lint-version（${got:-<空>}）与 build/version-pins.env（${expected_gl}）不一致" >&2
    return 1
  fi

  got=$(extract_action_input_default "$act_fe" "node-version")
  if [ "$got" != "$expected_node" ]; then
    echo "local-check: $act_fe 默认 node-version（${got:-<空>}）与 build/version-pins.env（${expected_node}）不一致" >&2
    return 1
  fi

  got=$(extract_action_input_default "$act_fe" "go-version")
  if [ "$got" != "$expected_go" ]; then
    echo "local-check: $act_fe 默认 go-version（${got:-<空>}）与 build/version-pins.env（${expected_go}）不一致" >&2
    return 1
  fi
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
  local parsed="" pin_go_ver="" pin_disp_go="" pin_gl_ver="" pin_node_ver="" pin_debian_img=""
  local nvmrc_file="$repo_root/desktop/frontend/.nvmrc" nvmrc_val=""
  local actual_go="" actual_go_norm="" ci_go_norm=""

  parsed=$(parse_version_pins "$version_pins_file") || return 1
  IFS='|' read -r pin_go_ver pin_disp_go pin_gl_ver pin_node_ver pin_debian_img <<EOF
$parsed
EOF

  if [ -z "$pin_go_ver" ]; then
    echo "local-check: 未能从 $version_pins_file 解析 GO_VERSION" >&2
    return 1
  fi
  if [ "$pin_disp_go" != "go${pin_go_ver}" ]; then
    echo "local-check: $version_pins_file 中 DISPLAYKVM_GO_VERSION（${pin_disp_go:-<空>}）必须等于 go${pin_go_ver}" >&2
    return 1
  fi
  if [ -z "$pin_gl_ver" ]; then
    echo "local-check: 未能从 $version_pins_file 解析 GOLANGCI_LINT_VERSION" >&2
    return 1
  fi
  if [ -z "$pin_node_ver" ]; then
    echo "local-check: 未能从 $version_pins_file 解析 NODE_VERSION" >&2
    return 1
  fi
  if [ -z "$pin_debian_img" ]; then
    echo "local-check: 未能从 $version_pins_file 解析 LINUX_DEBIAN_IMAGE" >&2
    return 1
  fi

  # 校三方一致：build/version-pins.env <-> go.mod / desktop/go.mod / .nvmrc <-> workflows & composite actions。
  check_gomod_go_version "$repo_root/go.mod" "$pin_go_ver" || return 1
  check_gomod_go_version "$repo_root/desktop/go.mod" "$pin_go_ver" || return 1

  if [ ! -f "$nvmrc_file" ]; then
    echo "local-check: 缺少 Node 版本文件：$nvmrc_file" >&2
    return 1
  fi
  nvmrc_val=$(tr -d '\r\n ' < "$nvmrc_file")
  if [ "$nvmrc_val" != "$pin_node_ver" ]; then
    echo "local-check: $nvmrc_file（${nvmrc_val:-<空>}）与 build/version-pins.env NODE_VERSION（${pin_node_ver}）不一致" >&2
    return 1
  fi

  check_workflow_alignment "$ci_workflow" "$pin_go_ver" "$pin_disp_go" "$pin_gl_ver" "$pin_node_ver" "$pin_debian_img" 0 || return 1
  check_workflow_alignment "$build_workflow" "$pin_go_ver" "$pin_disp_go" "$pin_gl_ver" "$pin_node_ver" "$pin_debian_img" 1 || return 1
  check_composite_actions_alignment "$pin_go_ver" "$pin_gl_ver" "$pin_node_ver" || return 1

  echo "CI 锁定版本：Go=${pin_go_ver}, golangci-lint=${pin_gl_ver}, Node=${pin_node_ver}"

  # 由子进程调用 build/lib/common.sh 的 check_go_version，严格遵循最低版本与透传约束。
  (
    # shellcheck source=build/lib/common.sh
    . "$repo_root/build/lib/common.sh"
    check_go_version
    echo "本机 Go 工具链：$actual_go"
  ) || return 1

  actual_go=$(go env GOVERSION) || return 1
  actual_go_norm=$(strip_version_prefix "$actual_go")
  ci_go_norm=$(strip_version_prefix "$pin_go_ver")
  if [ "$actual_go_norm" != "$ci_go_norm" ]; then
    echo "[WARN] 本机 Go 版本 (${actual_go}) 与 CI 锁定版本 (${pin_go_ver}) 不一致。" >&2
  fi

  check_golangci_and_node_drift "$pin_gl_ver" "$pin_node_ver"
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
