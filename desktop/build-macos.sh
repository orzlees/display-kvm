#!/bin/sh
set -eu
umask 077

desktop_root=$(CDPATH= cd "$(dirname "$0")" && pwd -P)
repo_root=$(CDPATH= cd "$desktop_root/.." && pwd -P)
. "$repo_root/build/lib/common.sh"

# 固定来源、完整许可及每个编译输入都必须是普通非空原件；仅核对清单自报哈希不足以防来源被替换。
# 该函数也用于核对复制件与签名后的工具，失败保留当前独占输出，不接管或清理旧目录。
pin_file() {
  pin_path=$1
  pin_expected=$2
  no_links "$pin_path"
  [ -f "$pin_path" ] && [ -s "$pin_path" ] || die "固定输入缺失、为空或不是普通文件：$pin_path"
  pin_actual=$(/usr/bin/shasum -a 256 "$pin_path")
  pin_actual=${pin_actual%% *}
  [ "$pin_actual" = "$pin_expected" ] || die "固定文件SHA-256不匹配：$pin_path"
}

app_bundle="$desktop_root/bin/DisplayKvm.app"
output_set=0
version=
version_set=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output)
      [ "$output_set" = 0 ] || die '--output不能重复'
      [ "$#" -ge 2 ] && [ -n "$2" ] || die '--output必须提供非空绝对路径'
      app_bundle=$2
      output_set=1
      shift 2
      ;;
    --version)
      [ "$version_set" = 0 ] || die '--version不能重复'
      [ "$#" -ge 2 ] && [ -n "$2" ] || die '--version必须提供非空版本标签'
      version=$2
      version_set=1
      shift 2
      ;;
    *) die "未知参数：$1；用法：build-macos.sh [--output 绝对路径] [--version 版本标签]" ;;
  esac
done

if [ "$version_set" = 1 ]; then
  valid_label "$version" '版本标签'
fi

if [ "$output_set" = 1 ]; then
  case "$app_bundle" in
    "$repo_root/build/out/"*/DisplayKvm.app) ;;
    *) die '--output必须为项目build/out/单个编号/DisplayKvm.app的绝对路径' ;;
  esac
  candidate_run=${app_bundle#"$repo_root/build/out/"}
  candidate_run=${candidate_run%/DisplayKvm.app}
  valid_label "$candidate_run" '构建编号'
fi
app_parent=$(dirname "$app_bundle")
# 与 K03 外部快照映射一致：仅 desktop/bin/DisplayKvm.app 对应隐藏快照，其余输出目录对应 build.json。
if [ "$output_set" = 1 ]; then
  snapshot_path="$app_parent/build.json"
else
  snapshot_path="$desktop_root/bin/.displaykvm-desktop-build.json"
fi
suggested_ts=$(date +%Y%m%d-%H%M%S)
suggested_output="build/out/macos-$suggested_ts/DisplayKvm.app"
no_links "$app_bundle"
no_links "$snapshot_path"
[ ! -e "$app_bundle" ] || die "应用目标已存在，拒绝覆盖：${app_bundle}（请保留/清理既有产物，或使用新输出路径：--output \"${repo_root}/${suggested_output}\"）"
[ ! -e "$snapshot_path" ] || die "外部构建快照已存在，拒绝覆盖：${snapshot_path}（请先清理既有隐藏快照，或使用新输出路径：--output \"${repo_root}/${suggested_output}\"）"

# 候选编号也不复用未知目录，避免与核心构建、旧包装或失败现场混用。
# 无参入口仍选择desktop/bin，但已有应用与外部快照同样拒绝覆盖。
if [ "$output_set" = 1 ]; then
  no_links "$app_parent"
  [ ! -e "$app_parent" ] || die "候选构建编号已存在，请保留现场并使用新编号：${app_parent}（例如：--output \"${repo_root}/${suggested_output}\"）"
fi

# 构建只允许使用已准备的本机工具与桌面模块缓存，不自动恢复依赖、
# 下载工具链、写入根模块或调用 Wails/Task/Node 的全局安装入口。
if [ "$(uname -s)" != "Darwin" ]; then
  printf '%s\n' '此入口仅用于本机 macOS 定向构建。' >&2
  exit 1
fi

if [ ! -f "$desktop_root/go.sum" ]; then
  printf '%s\n' '缺少 desktop/go.sum；请先在获准的依赖准备阶段恢复模块。' >&2
  exit 1
fi

export GOENV=off GOWORK=off GOFLAGS= GOEXPERIMENT=
export GOTOOLCHAIN=local
export GOMODCACHE="$desktop_root/.cache/gomod"
export GOCACHE="$desktop_root/.cache/build"
export GOTMPDIR="$desktop_root/.cache/tmp"
export TMPDIR="$desktop_root/.cache/tmp"
# 离线构建使缺失模块直接失败，不让独立验收隐式补充依赖或访问代理。
export GOPROXY=off
export GOSUMDB=off
export CGO_ENABLED=1
export GOOS=darwin
export GOAMD64=v1 GOARM64=v8.0
check_go_version
GOARCH=$(go env GOHOSTARCH)
export GOARCH
[ "$GOARCH" = arm64 ] || die '此桌面与m1ddc候选仅支持原生macOS arm64构建'
[ -x /usr/bin/codesign ] || die '缺少本机codesign工具'
[ -x /usr/bin/xcrun ] || die '缺少已准备的Apple构建工具；此脚本不会安装CLT'
# 仅使用构建机已经选择的Apple编译器和SDK；客户端运行随包工具，不依赖CLT或PATH定位。
native_clang=$(/usr/bin/xcrun --sdk macosx --find clang)
native_sdk=$(/usr/bin/xcrun --sdk macosx --show-sdk-path)
case "$native_clang" in /*) ;; *) die 'clang必须来自已准备的Apple工具链绝对路径' ;; esac
case "$native_sdk" in /*) ;; *) die 'macOS SDK必须是已准备的绝对路径' ;; esac
[ -x "$native_clang" ] && [ -d "$native_sdk" ] || die '已选择的clang或macOS SDK不可用'
# Go 1.27+ 官方最低支持为 macOS 13，Wails 模板的 12.0 目标不能降低 Go 对象的实际要求。
# C、链接和 Info.plist 必须同为 13，避免对象按 13 编译却按 12 链接的警告，以及错误声明可在 macOS 12 运行。
# 此限制针对当前应用包，不改变 go.mod 的最低 Go 版本（go1.27.5）或承诺其他系统兼容。
export CGO_CFLAGS='-mmacosx-version-min=13.0'
export CGO_LDFLAGS='-mmacosx-version-min=13.0'
export MACOSX_DEPLOYMENT_TARGET=13.0

m1ddc_root="$repo_root/third_party/m1ddc"
m1ddc_source_sha=148224cba5b8e6b573db67d62570b24763fc78580a76152413e53d140a750407
m1ddc_license_sha=b01d3d1de4baa142bb3746588e70814d04eae071d104f8aff580f88e30bb4547
pin_file "$m1ddc_root/SOURCE.json" "$m1ddc_source_sha"

# 严格离线打包：本脚本不调用 npm；生产构建（-tags production）要求前端产物已提前生成至 desktop/uiassets/dist。
frontend_dist="$desktop_root/uiassets/dist"
frontend_dist_index="$frontend_dist/index.html"
frontend_licenses="$desktop_root/uiassets/dist-licenses"
if [ ! -e "$frontend_dist" ] && [ ! -L "$frontend_dist" ]; then
  die "缺少前端构建产物 desktop/uiassets/dist/index.html；请先运行 desktop/build-frontend.sh 构建前端。"
fi
verify_dist_tree "$frontend_dist" '前端构建产物目录'
if [ -e "$frontend_licenses" ] || [ -L "$frontend_licenses" ]; then
  verify_dist_tree "$frontend_licenses" '前端许可产物目录'
fi
if [ ! -e "$frontend_dist_index" ]; then
  die "缺少前端构建产物 desktop/uiassets/dist/index.html；请先运行 desktop/build-frontend.sh 构建前端。"
fi
[ -f "$frontend_dist_index" ] && [ -s "$frontend_dist_index" ] || die "前端构建产物 desktop/uiassets/dist/index.html 无效或为空；请重新运行 desktop/build-frontend.sh。"

# 应用图标须在临时签名前复制到 Contents/Resources，纳入 .app 资源封印。
app_icon="$desktop_root/build/darwin/AppIcon.icns"
no_links "$desktop_root/build/darwin"
if [ ! -e "$app_icon" ]; then
  die "缺少 macOS 应用图标：$app_icon"
fi
no_links "$app_icon"
[ -f "$app_icon" ] && [ -s "$app_icon" ] || die "macOS 应用图标无效或为空：$app_icon"

for cache_dir in "$GOMODCACHE" "$GOCACHE" "$GOTMPDIR"; do
  no_links "$cache_dir"
done
mkdir -p "$GOMODCACHE" "$GOCACHE" "$GOTMPDIR"
if [ "$output_set" = 1 ]; then
  no_links "$repo_root/build/out"
  mkdir -p "$repo_root/build/out"
  mkdir "$app_parent" || die '候选构建编号已存在，拒绝接管'
  printf '%s\n' displaykvm-desktop-build-v1 > "$app_parent/.displaykvm-run"
else
  mkdir -p "$app_parent"
fi
no_links "$app_parent"
mkdir "$app_bundle" || die '应用目标已存在，拒绝覆盖'
notices_tmp=
# 失败只报告本次独占的新目标，不删除失败现场或用户已有成果；仓外临时 notices 目录始终清理。
# 将中断信号显式转发为 exit，确保触发 EXIT/0 trap 清理 notices_tmp。
trap 'build_status=$?; if [ -n "${notices_tmp:-}" ] && [ -d "$notices_tmp" ]; then rm -rf "$notices_tmp"; fi; if [ "$build_status" -ne 0 ]; then printf "构建失败，保留现场：%s\n" "$app_bundle" >&2; fi; exit "$build_status"' 0
trap 'exit 130' INT
trap 'exit 143' TERM HUP
mkdir "$app_bundle/Contents" "$app_bundle/Contents/MacOS" "$app_bundle/Contents/Resources"
cp "$desktop_root/build/darwin/Info.plist" "$app_bundle/Contents/Info.plist"
cp "$app_icon" "$app_bundle/Contents/Resources/AppIcon.icns"
# 登录项登记据此区分具备新启动行为的应用包与旧单GUI包；字符串版本需与核心校验一致。
# 只标记本次生成的副本，且在签名前写入；该能力版本不代表正式签名或分发认证。
/usr/libexec/PlistBuddy -c 'Add :DisplayKVMStartupVersion string 1' "$app_bundle/Contents/Info.plist"
if [ "$version_set" = 1 ]; then
  # 仅对本次临时 .app 副本在签名前注入版本，绝不修改源码树 desktop/build/darwin/Info.plist。
  /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $version" "$app_bundle/Contents/Info.plist"
  /usr/libexec/PlistBuddy -c "Set :CFBundleVersion $version" "$app_bundle/Contents/Info.plist"
fi

# 固定m1ddc v1.3.1 / 7339ceebb03f691b1eaeb8471dca301d215d19c8的九个官方原件。
# 保留完整源码、原始Makefile、README和MIT许可，以便随包来源清单逐字节追溯；不执行上游安装规则。
native_license="$app_bundle/Contents/Resources/licenses/m1ddc"
native_source="$native_license/upstream"
native_build="$app_parent/.displaykvm-m1ddc-build"
no_links "$native_build"
mkdir "$native_build" || die '原生工具构建目录已存在，拒绝接管'
mkdir "$native_build/module-cache"
mkdir "$app_bundle/Contents/Resources/licenses" "$native_license" "$native_source"
mkdir "$native_source/headers" "$native_source/sources"
cp "$m1ddc_root/SOURCE.json" "$native_license/SOURCE.json"
pin_file "$native_license/SOURCE.json" "$m1ddc_source_sha"
native_source_records=
native_separator=
while read -r expected_sha source_rel; do
  pin_file "$m1ddc_root/upstream/$source_rel" "$expected_sha"
  cp "$m1ddc_root/upstream/$source_rel" "$native_source/$source_rel"
  pin_file "$native_source/$source_rel" "$expected_sha"
  native_source_records="$native_source_records$native_separator
      {\"file\": \"Contents/Resources/licenses/m1ddc/upstream/$source_rel\", \"sha256\": \"$expected_sha\"}"
  native_separator=,
done <<'M1DDC_PINS'
336e0bd09cd6328fd9dfae08a018a9b349cfe25000c6a95f135da92df7a5c01d Makefile
b01d3d1de4baa142bb3746588e70814d04eae071d104f8aff580f88e30bb4547 LICENSE
d24debe644f97bfc92d309a2105e0248d2119359bb31380d7c5b1e7096f1a730 README.md
7e0ae57dccbe53d84ddbc4c10f3efc036a06269583b788a854a89f8de81d326d headers/i2c.h
10a4833144b6168afa978f8ac63da30fe6dc67df24d881f22cb58f8a6e2b5ad2 headers/ioregistry.h
fcd87a2495f5bb7ca1d86253e3bab7ee1758f939c079106bf81c8bcaf6599b64 headers/utils.h
0f21bfb03a9f851f4dec72d6df1eae1809fe8ec49b0b74d3f4b9be601c2902d6 sources/i2c.m
39bbc789169aa1d7132bfc3da6005f8e5aeb41052195992181e7c61addcfe0a8 sources/ioregistry.m
37794b3c9d0831796496a11500f33b12c3c1a05f781d94c90c9762727b50f678 sources/m1ddc.m
M1DDC_PINS
cp "$native_source/LICENSE" "$native_license/LICENSE"
pin_file "$native_license/LICENSE" "$m1ddc_license_sha"

# 沿用原Makefile的编译/链接参数，只将所有输出和模块缓存移出源码树，并明确架构与部署目标。
# 私有CoreDisplay/IOAVService是否兼容具体系统及显示器仍需实机证据，部署标记不代表硬件验收。
for source_name in i2c ioregistry m1ddc; do
  "$native_clang" -arch arm64 -isysroot "$native_sdk" -mmacosx-version-min=13.0 \
    -c "$native_source/sources/$source_name.m" -o "$native_build/$source_name.o" \
    -I "$native_source/headers" -Wall -Werror -Wextra -fmodules \
    "-fmodules-cache-path=$native_build/module-cache" "-ffile-prefix-map=$repo_root=." \
    -DMAX_DISPLAYS=16 -ftrivial-auto-var-init=zero \
    -MMD -MF "$native_build/$source_name.d"
done
"$native_clang" -arch arm64 -isysroot "$native_sdk" -mmacosx-version-min=13.0 \
  -framework CoreDisplay "$native_build/i2c.o" "$native_build/ioregistry.o" "$native_build/m1ddc.o" \
  -o "$app_bundle/Contents/MacOS/m1ddc"
/usr/bin/codesign --force --sign - "$app_bundle/Contents/MacOS/m1ddc"
/usr/bin/codesign --verify --strict "$app_bundle/Contents/MacOS/m1ddc"
native_sha=$(/usr/bin/shasum -a 256 "$app_bundle/Contents/MacOS/m1ddc")
native_sha=${native_sha%% *}
# 元数据记录的是签名后的实际程序；所有路径相对应用根，不记录构建机或用户业务路径。
printf '%s\n' "{
  \"schema_version\": 1,
  \"tools\": [{
    \"name\": \"m1ddc\", \"file\": \"Contents/MacOS/m1ddc\", \"sha256\": \"$native_sha\",
    \"goos\": \"darwin\", \"goarch\": \"arm64\", \"version\": \"1.3.1\",
    \"repository\": \"https://github.com/waydabber/m1ddc\", \"tag\": \"v1.3.1\",
    \"commit\": \"7339ceebb03f691b1eaeb8471dca301d215d19c8\", \"license\": \"MIT\",
    \"source_manifest\": {\"file\": \"Contents/Resources/licenses/m1ddc/SOURCE.json\", \"sha256\": \"$m1ddc_source_sha\"},
    \"licenses\": [{\"file\": \"Contents/Resources/licenses/m1ddc/LICENSE\", \"sha256\": \"$m1ddc_license_sha\"}],
    \"sources\": [$native_source_records
    ]
  }]
}" > "$app_bundle/Contents/Resources/bundled-tools.json"

# 前端静态产物已由前置步骤生成于 desktop/uiassets/dist，这里通过 -tags production 离线内嵌，不调用 npm。
# readonly 使模块声明缺失时立即失败，不能在验证阶段修补工程输入；保留 debug/buildinfo（禁加 -s -w）。
macos_build_ver=$version
if [ "$version_set" != 1 ]; then
  macos_build_ver='0.0.0-dev'
fi
macos_ldflags=$(buildinfo_ldflags "$repo_root" "$macos_build_ver")
go -C "$desktop_root" build -mod=readonly -tags production \
  -trimpath -buildvcs=false -ldflags="$macos_ldflags" \
  -o "$app_bundle/Contents/MacOS/displaykvm" .

# 两个辅助程序来自根模块的真实入口；后台保持CGO=1以保留macOS原生事件。
# 共用本机离线缓存及13.0部署约束，不借用旧核心构建目录或伪装GUI副本。
go -C "$repo_root" build -mod=readonly -trimpath -buildvcs=false \
  -ldflags="$macos_ldflags" \
  -o "$app_bundle/Contents/MacOS/displaykvmd" ./cmd/displaykvmd
go -C "$repo_root" build -mod=readonly -trimpath -buildvcs=false \
  -ldflags="$macos_ldflags" \
  -o "$app_bundle/Contents/MacOS/displaykvm-cli" ./cmd/displaykvm

# 签名前归一化权限，消除脚本 umask 077 导致的组/其他用户不可读或不可执行问题。
# 目录设为 0755，普通文件设为 0644，Contents/MacOS 下可执行文件设为 0755。
no_links "$app_bundle"
find -P "$app_bundle" -type d -exec chmod 0755 {} +
find -P "$app_bundle" -type f -exec chmod 0644 {} +
chmod 0755 "$app_bundle/Contents/MacOS/displaykvm" \
  "$app_bundle/Contents/MacOS/displaykvmd" \
  "$app_bundle/Contents/MacOS/displaykvm-cli" \
  "$app_bundle/Contents/MacOS/m1ddc"

# 临时签名只作用于本地 .app，便于本机启动；不选择开发者证书、
# 不访问公证服务，不代表可对外分发或已经通过发布验收。
# 先签嵌套的真实辅助程序，再签应用整体；逐个严格验证以防漏签内层载荷。
for program in displaykvmd displaykvm-cli; do
  /usr/bin/codesign --force --sign - "$app_bundle/Contents/MacOS/$program"
done
/usr/bin/codesign --force --sign - "$app_bundle"
for program in displaykvm displaykvmd displaykvm-cli m1ddc; do
  /usr/bin/codesign --verify --strict "$app_bundle/Contents/MacOS/$program"
done
/usr/bin/codesign --verify --deep --strict "$app_bundle"
pin_file "$app_bundle/Contents/MacOS/m1ddc" "$native_sha"
# 将临时 notices 编译至仓外物理路径（规避 macOS /tmp 符号链接导致 no_links 拒绝），
# 在 codesign 成功后写入外部构建快照（K03），不污染工作树或 .app 签名封印。
notices_base=$(CDPATH= cd /tmp && pwd -P)
notices_tmp=$(mktemp -d "${notices_base%/}/displaykvm-notices.XXXXXX")
no_links "$notices_tmp"
GOOS=$(go env GOHOSTOS) GOARCH=arm64 CGO_ENABLED=0 \
  go -C "$repo_root" build -mod=readonly -trimpath -buildvcs=false \
  -o "$notices_tmp/notices" ./packaging/notices
"$notices_tmp/notices" record-desktop --repo "$repo_root" --app "$app_bundle"
printf '本地应用包：%s\n' "$app_bundle"
printf '外部构建快照：%s\n' "$snapshot_path"
