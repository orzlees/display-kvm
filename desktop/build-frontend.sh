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

npm --prefix "$frontend_dir" run build

if [ -L "$dist_dir" ] || [ -L "$dist_index" ]; then
  die "前端构建产物路径包含符号链接：$dist_index"
fi
if [ ! -f "$dist_index" ] || [ ! -s "$dist_index" ]; then
  die "前端构建未生成有效的 desktop/uiassets/dist/index.html"
fi

printf '前端构建产物已就绪：%s\n' "$dist_index"
