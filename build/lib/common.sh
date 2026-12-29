#!/bin/sh
# 构建与打包脚本共享 POSIX 辅助库（兼容 /bin/sh 与 bash）。
# 统一错误退出、逐级软链拦截、标签校验、产物全树扫描与 Go 工具链版本门禁（对齐 Go go/version）。

die() {
    printf '%s\n' "$*" >&2
    exit 1
}

# 逐级向上遍历目标及其所有祖先目录至 /，拦截符号链接（含尚不存在目标的父链、悬空软链及末尾斜杠软链）。
no_links() {
    _nl_path=$1
    [ -n "$_nl_path" ] || die '路径不能为空'
    case "$_nl_path" in
        /*) ;;
        *) _nl_path="$(pwd -P)/$_nl_path" ;;
    esac
    # POSIX 下对末尾带 "/" 的路径执行 [ -L ] 会跟随符号链接，先剥离多余尾斜杠。
    while [ "$_nl_path" != / ]; do
        case "$_nl_path" in
            */) _nl_path=${_nl_path%/} ;;
            *) break ;;
        esac
    done
    while :; do
        [ ! -L "$_nl_path" ] || die "路径包含符号链接：${_nl_path}"
        [ "$_nl_path" != / ] || break
        _nl_path=$(dirname "$_nl_path")
    done
}

# 校验版本标签与运行编号：首字符须为 ASCII 字母或数字，仅允许 [A-Za-z0-9._-]，长度 1..64。
valid_label() {
    _vl_value=$1
    _vl_name=${2:-标签}
    case "$_vl_value" in
        [abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789]*) ;;
        *) die "${_vl_name}必须以字母或数字开头" ;;
    esac
    case "$_vl_value" in
        ''|*[!abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-]*)
            die "${_vl_name}包含无效字符（仅允许字母、数字、点、下划线、短横线）"
            ;;
    esac
    [ "${#_vl_value}" -le 64 ] || die "${_vl_name}不能超过64字符"
}

# 全树校验产物目录：先拦截父链与自身软链，再拦截目录内任意深度软链及非常规文件（FIFO/设备/socket 等）。
verify_dist_tree() {
    _vdt_dir=$1
    _vdt_name=${2:-产物目录}
    no_links "$_vdt_dir"
    [ -d "$_vdt_dir" ] || die "${_vdt_name}不存在或不是目录：${_vdt_dir}"
    # -P 明确禁止跟随符号链接，避免成环软链导致遍历死循环。
    _vdt_bad=$(find -P "$_vdt_dir" \( -type l -o \( ! -type f ! -type d \) \) -print) || die "扫描${_vdt_name}失败：${_vdt_dir}"
    [ -z "$_vdt_bad" ] || die "${_vdt_name}包含符号链接或非常规文件：${_vdt_bad}"
}

# 判断字符串是否为无前导零的非负十进制整数（"0" 或 [1-9][0-9]*）。
_is_uint_no_leading_zero() {
    case "$1" in
        0) return 0 ;;
        ''|0*|*[!0-9]*) return 1 ;;
        *) return 0 ;;
    esac
}

# 比较无前导零的非负整数 $1 >= $2（按长度再按字典序，避免大数导致 shell integer overflow）。
_uint_ge() {
    if [ "${#1}" -gt "${#2}" ]; then return 0; fi
    if [ "${#1}" -lt "${#2}" ]; then return 1; fi
    [ "$1" = "$2" ] && return 0
    # 相同长度的纯数字字符串可通过 awk 或 expr/字典序安全比较；此处用 expr/case 或受控分段。
    # 为保持纯 POSIX 无外部进程开销，若长度 <= 9 直接用 [ -ge ]，否则用字符串逐位比。
    if [ "${#1}" -le 9 ]; then
        [ "$1" -ge "$2" ]
        return $?
    fi
    awk -v a="$1" -v b="$2" 'BEGIN { exit (a >= b ? 0 : 1) }'
}

# 解析并校验单个 Go 版本号是否严格符合 Go go/version 且 >= go1.27.5：
# - 必须带小写 "go" 前缀，禁前导零、禁 "+meta"、禁空白/控制字符
# - 正式版：go<major>.<minor>[.<patch>]，且 >= (1, 27, 5)
# - 预发布：仅允许无 patch 段的 go<major>.<minor>(beta|rc)<n>（n 为 [1-9][0-9]*），且 major > 1 || (major == 1 && minor >= 28)
_validate_go_version_string() {
    _vg_ver=$1
    _vg_desc=$2
    case "$_vg_ver" in
        go*) _vg_body=${_vg_ver#go} ;;
        *) die "${_vg_desc}必须以小写 go 开头：${_vg_ver}" ;;
    esac
    case "$_vg_body" in
        ''|*[!0-9.abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ+-]*)
            die "${_vg_desc}格式无效：${_vg_ver}"
            ;;
        *+*|*-*|*A*|*B*|*C*|*D*|*E*|*F*|*G*|*H*|*I*|*J*|*K*|*L*|*M*|*N*|*O*|*P*|*Q*|*R*|*S*|*T*|*U*|*V*|*W*|*X*|*Y*|*Z*)
            die "${_vg_desc}包含非法字符或构建元数据：${_vg_ver}"
            ;;
    esac
    # 分离正式版与预发布（beta|rc）。
    _vg_is_pre=0
    case "$_vg_body" in
        *beta*)
            _vg_base=${_vg_body%%beta*}
            _vg_pre_num=${_vg_body#*beta}
            # 拒绝重复 beta 或同时含 rc。
            case "$_vg_pre_num" in
                ''|0*|*[!0-9]*) die "${_vg_desc}预发布版本号无效：${_vg_ver}" ;;
            esac
            _vg_is_pre=1
            ;;
        *rc*)
            _vg_base=${_vg_body%%rc*}
            _vg_pre_num=${_vg_body#*rc}
            case "$_vg_pre_num" in
                ''|0*|*[!0-9]*) die "${_vg_desc}预发布版本号无效：${_vg_ver}" ;;
            esac
            _vg_is_pre=1
            ;;
        *[abcdefghijklmnopqrstuvwxyz]*)
            die "${_vg_desc}预发布标识不受支持：${_vg_ver}"
            ;;
        *)
            _vg_base=$_vg_body
            ;;
    esac

    case "$_vg_base" in
        .*|*.|*..*) die "${_vg_desc}版本号格式无效：${_vg_ver}" ;;
    esac

    _vg_major=${_vg_base%%.*}
    _vg_rest=${_vg_base#*.}
    [ "$_vg_rest" != "$_vg_base" ] || die "${_vg_desc}缺少次版本号：${_vg_ver}"

    case "$_vg_rest" in
        *.*)
            # 含 patch 段：预发布禁止携带 patch 段（如 go1.26.10rc1、go1.27.0rc1）。
            [ "$_vg_is_pre" -eq 0 ] || die "${_vg_desc}预发布版本不得包含补丁号：${_vg_ver}"
            _vg_minor=${_vg_rest%%.*}
            _vg_patch=${_vg_rest#*.}
            case "$_vg_patch" in
                *.*) die "${_vg_desc}版本号段数过多：${_vg_ver}" ;;
            esac
            ;;
        *)
            _vg_minor=$_vg_rest
            _vg_patch=0
            ;;
    esac

    _is_uint_no_leading_zero "$_vg_major" || die "${_vg_desc}主版本号无效或含前导零：${_vg_ver}"
    _is_uint_no_leading_zero "$_vg_minor" || die "${_vg_desc}次版本号无效或含前导零：${_vg_ver}"
    _is_uint_no_leading_zero "$_vg_patch" || die "${_vg_desc}补丁版本号无效或含前导零：${_vg_ver}"

    if [ "$_vg_is_pre" -eq 1 ]; then
        if [ "$_vg_major" = 1 ]; then
            _uint_ge "$_vg_minor" 28 || die "预发布 Go 工具链须 >= go1.28（当前：${_vg_ver}）"
        elif [ "$_vg_major" = 0 ]; then
            die "必须使用 Go >= go1.27.5 工具链（当前：${_vg_ver}）"
        fi
    else
        if [ "$_vg_major" = 0 ]; then
            die "必须使用 Go >= go1.27.5 工具链（当前：${_vg_ver}）"
        elif [ "$_vg_major" = 1 ]; then
            if [ "$_vg_minor" = 27 ]; then
                _uint_ge "$_vg_patch" 5 || die "必须使用 Go >= go1.27.5 工具链（当前：${_vg_ver}）"
            else
                _uint_ge "$_vg_minor" 28 || die "必须使用 Go >= go1.27.5 工具链（当前：${_vg_ver}）"
            fi
        fi
    fi
}

check_go_version() {
    actual_go=$(go env GOVERSION) || die '无法执行 go env GOVERSION'
    _validate_go_version_string "$actual_go" '实际Go工具链版本'
    if [ -n "${DISPLAYKVM_GO_VERSION+x}" ] && [ -n "$DISPLAYKVM_GO_VERSION" ]; then
        expected_go=$DISPLAYKVM_GO_VERSION
        case "$expected_go" in
            go*) ;;
            *) expected_go="go$expected_go" ;;
        esac
        _validate_go_version_string "$expected_go" 'DISPLAYKVM_GO_VERSION'
        [ "$actual_go" = "$expected_go" ] || die "当前Go工具链（${actual_go}）与DISPLAYKVM_GO_VERSION（${expected_go}）不符"
    fi
}

# 预校验受控构建缓存覆写变量 DISPLAYKVM_GOCACHE（未设或为空时沿用隔离默认目录）：
# 必须为绝对路径、禁止根目录/换行符/父目录穿越段、整条路径及祖先不得含符号链接、不得指向非目录文件。
validate_gocache_override() {
    if [ -n "${DISPLAYKVM_GOCACHE+x}" ] && [ -n "$DISPLAYKVM_GOCACHE" ]; then
        _vgo_nl=$(printf '\nx')
        _vgo_nl=${_vgo_nl%x}
        case "$DISPLAYKVM_GOCACHE" in
            *"$_vgo_nl"*) die 'DISPLAYKVM_GOCACHE 不允许包含换行符' ;;
        esac
        case "$DISPLAYKVM_GOCACHE" in
            /*) ;;
            *) die "DISPLAYKVM_GOCACHE 必须为绝对路径：${DISPLAYKVM_GOCACHE}" ;;
        esac
        if [ -z "$(printf '%s' "$DISPLAYKVM_GOCACHE" | tr -d '/')" ]; then
            die "DISPLAYKVM_GOCACHE 不允许指向根目录：${DISPLAYKVM_GOCACHE}"
        fi
        case "$DISPLAYKVM_GOCACHE" in
            */../*|*/..) die "DISPLAYKVM_GOCACHE 不允许包含父目录穿越段：${DISPLAYKVM_GOCACHE}" ;;
        esac
        no_links "$DISPLAYKVM_GOCACHE"
        if [ -e "$DISPLAYKVM_GOCACHE" ] && [ ! -d "$DISPLAYKVM_GOCACHE" ]; then
            die "DISPLAYKVM_GOCACHE 已存在且不是目录：${DISPLAYKVM_GOCACHE}"
        fi
    fi
}

# 落位并导出构建使用的 GOCACHE；始终不替代调用方对 $run/cache/build 的创建。
setup_build_gocache() {
    _sbg_default=$1
    if [ -n "${DISPLAYKVM_GOCACHE+x}" ] && [ -n "$DISPLAYKVM_GOCACHE" ]; then
        validate_gocache_override
        mkdir -p "$DISPLAYKVM_GOCACHE"
        no_links "$DISPLAYKVM_GOCACHE"
        [ -d "$DISPLAYKVM_GOCACHE" ] || die "DISPLAYKVM_GOCACHE 无效或不是目录：${DISPLAYKVM_GOCACHE}"
        export GOCACHE="$DISPLAYKVM_GOCACHE"
    else
        export GOCACHE="$_sbg_default"
    fi
}

# 构造 internal/buildinfo 注入用 -ldflags（绝不加 -s -w，保留 debug/buildinfo 供 notices 与 loginstart 核验）。
# 参数：$1=repo_root $2=version（默认 0.0.0-dev） $3=extra_ldflags（可选，例如 Windows 的 -H=windowsgui）
buildinfo_ldflags() {
    _bi_root=$1
    _bi_ver=${2:-0.0.0-dev}
    _bi_extra=${3:-}
    if [ -z "$_bi_ver" ]; then
        _bi_ver='0.0.0-dev'
    fi
    valid_label "$_bi_ver" '构建版本'
    _bi_commit=${DISPLAYKVM_BUILD_COMMIT:-}
    if [ -z "$_bi_commit" ]; then
        _bi_commit=$(git -C "$_bi_root" rev-parse HEAD 2>/dev/null || true)
    fi
    if [ -n "$_bi_commit" ]; then
        _bi_commit=$(printf '%s' "$_bi_commit" | LC_ALL=C tr 'A-F' 'a-f')
        case "$_bi_commit" in
            *[!0-9a-f]*) _bi_commit= ;;
            *)
                if [ "${#_bi_commit}" -ne 40 ]; then
                    _bi_commit=
                fi
                ;;
        esac
    fi
    _bi_date=${DISPLAYKVM_BUILD_DATE:-}
    if [ -z "$_bi_date" ]; then
        _bi_date=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    fi
    case "$_bi_date" in
        *[!0-9A-Za-z:+._-]*) die "DISPLAYKVM_BUILD_DATE 含非法字符：${_bi_date}" ;;
    esac
    _bi_pkg='github.com/orzlee/displayKvm/internal/buildinfo'
    _bi_flags="-X ${_bi_pkg}.Version=${_bi_ver} -X ${_bi_pkg}.Commit=${_bi_commit} -X ${_bi_pkg}.BuildDate=${_bi_date}"
    if [ -n "$_bi_extra" ]; then
        printf '%s %s' "$_bi_extra" "$_bi_flags"
    else
        printf '%s' "$_bi_flags"
    fi
}
