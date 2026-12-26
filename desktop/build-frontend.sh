#!/bin/sh
set -eu

die() {
  printf '%s\n' "$*" >&2
  exit 1
}

# 解析脚本与仓库真实根目录，避免相对调用路径导致 npm --prefix 偏移。
desktop_root=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
repo_root=$(CDPATH='' cd "$desktop_root/.." && pwd -P)
frontend_dir="$repo_root/desktop/frontend"
dist_dir="$repo_root/desktop/uiassets/dist"
dist_index="$dist_dir/index.html"
licenses_dir="$repo_root/desktop/uiassets/dist-licenses"
licenses_manifest="$licenses_dir/frontend-licenses.json"

skip_install=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --skip-install)
      skip_install=1
      shift
      ;;
    -h|--help)
      printf '用法：%s [--skip-install]\n' "$(basename "$0")"
      exit 0
      ;;
    *)
      die "未知参数：$1；用法：$(basename "$0") [--skip-install]"
      ;;
  esac
done

command -v node >/dev/null 2>&1 || die "缺少 node 工具，请先安装 Node.js 22 LTS。"
command -v npm >/dev/null 2>&1 || die "缺少 npm 工具，请先安装 Node.js 22 LTS。"
[ -f "$frontend_dir/package.json" ] || die "缺少前端清单：$frontend_dir/package.json"
[ -f "$frontend_dir/package-lock.json" ] || die "缺少前端锁文件：$frontend_dir/package-lock.json"

if [ "$skip_install" -eq 0 ]; then
  npm --prefix "$frontend_dir" ci
else
  [ -d "$frontend_dir/node_modules" ] || die "使用 --skip-install 前需先安装依赖：$frontend_dir/node_modules 不存在"
fi

if [ -L "$repo_root/desktop" ] || [ -L "$repo_root/desktop/uiassets" ] || [ -L "$dist_dir" ] || [ -L "$licenses_dir" ]; then
  die "前端构建输出路径包含符号链接"
fi

npm --prefix "$frontend_dir" run build
node "$frontend_dir/scripts/export-frontend-licenses.mjs" --frontend-dir "$frontend_dir" --out-dir "$licenses_dir"
node "$frontend_dir/scripts/check-frontend-guards.mjs" --src-dir "$frontend_dir/src" --dist-dir "$dist_dir" --licenses-dir "$licenses_dir"

if [ -L "$dist_dir" ] || [ -L "$dist_index" ] || [ -L "$licenses_dir" ] || [ -L "$licenses_manifest" ]; then
  die "前端构建产物路径包含符号链接：$dist_index"
fi
if [ ! -f "$dist_index" ] || [ ! -s "$dist_index" ]; then
  die "前端构建未生成有效的 desktop/uiassets/dist/index.html"
fi
if [ ! -f "$licenses_manifest" ] || [ ! -s "$licenses_manifest" ]; then
  die "前端构建未生成有效的 desktop/uiassets/dist-licenses/frontend-licenses.json"
fi

printf '前端构建产物已就绪：%s\n前端许可清单已就绪：%s\n' "$dist_index" "$licenses_manifest"
