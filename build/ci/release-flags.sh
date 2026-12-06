#!/bin/sh
# 根据语义化标签判定 GitHub Release 是否标记为预发布：
# - 标签含 '-'（如 v1.0.0-rc.1、v1.0.0-beta.1）输出 --prerelease；
# - 正式语义化标签（如 v1.0.0、v1.2.3）无输出，按正式 Release 发布。
set -eu

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
  printf '用法：%s <release-tag>\n' "$0" >&2
  exit 1
fi

tag=$1
case "$tag" in
  *-*)
    printf '%s\n' '--prerelease'
    ;;
esac
