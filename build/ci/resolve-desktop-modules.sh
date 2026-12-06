#!/bin/sh
# 动态解析 desktop/go.mod 中的外部锁定模块列表（输出 module@version，每行一条）。
# 仅依赖 go 工具链内置的 `go mod edit -json` 与 POSIX awk，不依赖 python3/jq，
# 可在 Ubuntu、macOS 与 Debian 12 slim 容器内 100% 离线解析。
set -eu

mod_file=${1:-desktop/go.mod}
if [ ! -f "$mod_file" ]; then
  printf 'resolve-desktop-modules: 找不到模块文件：%s\n' "$mod_file" >&2
  exit 1
fi

modules=$(
  go mod edit -json "$mod_file" | awk '
    function unquote(s) {
      sub(/^[^"]*"/, "", s)
      sub(/"[^"]*$/, "", s)
      return s
    }
    /"Require":[[:space:]]*\[/ {
      section = "require"
      req_path = ""
      req_ver = ""
      next
    }
    /"Replace":[[:space:]]*\[/ {
      section = "replace"
      sub_sec = ""
      old_path = ""
      new_path = ""
      new_ver = ""
      next
    }
    section != "" && /^[[:space:]]*\],?[[:space:]]*$/ {
      section = ""
      sub_sec = ""
      next
    }
    section == "require" {
      if ($0 ~ /"Path":/) {
        line = $0
        sub(/^.*"Path":[[:space:]]*/, "", line)
        req_path = unquote(line)
      } else if ($0 ~ /"Version":/) {
        line = $0
        sub(/^.*"Version":[[:space:]]*/, "", line)
        req_ver = unquote(line)
      } else if ($0 ~ /^[[:space:]]*\},?[[:space:]]*$/) {
        if (req_path != "" && req_ver != "") {
          req_count++
          req_paths[req_count] = req_path
          req_vers[req_count] = req_ver
        }
        req_path = ""
        req_ver = ""
      }
      next
    }
    section == "replace" {
      if ($0 ~ /"Old":[[:space:]]*\{/) {
        sub_sec = "old"
      } else if ($0 ~ /"New":[[:space:]]*\{/) {
        sub_sec = "new"
      } else if (sub_sec == "old" && $0 ~ /"Path":/) {
        line = $0
        sub(/^.*"Path":[[:space:]]*/, "", line)
        old_path = unquote(line)
      } else if (sub_sec == "new" && $0 ~ /"Path":/) {
        line = $0
        sub(/^.*"Path":[[:space:]]*/, "", line)
        new_path = unquote(line)
      } else if (sub_sec == "new" && $0 ~ /"Version":/) {
        line = $0
        sub(/^.*"Version":[[:space:]]*/, "", line)
        new_ver = unquote(line)
      } else if (sub_sec != "" && $0 ~ /^[[:space:]]*\},?[[:space:]]*$/) {
        sub_sec = ""
      } else if (sub_sec == "" && $0 ~ /^[[:space:]]*\},?[[:space:]]*$/) {
        if (old_path != "") {
          if (new_ver == "") {
            local_replace[old_path] = 1
          } else if (new_path != "") {
            remote_replace[old_path] = new_path "@" new_ver
          }
        }
        old_path = ""
        new_path = ""
        new_ver = ""
      }
      next
    }
    END {
      emitted = 0
      for (i = 1; i <= req_count; i++) {
        p = req_paths[i]
        v = req_vers[i]
        if (p in local_replace) {
          continue
        }
        if (p in remote_replace) {
          out = remote_replace[p]
        } else {
          out = p "@" v
        }
        if (!(out in seen)) {
          seen[out] = 1
          print out
          emitted++
        }
      }
      if (emitted == 0) {
        exit 2
      }
    }
  '
)

if [ -z "$modules" ]; then
  printf 'resolve-desktop-modules: 未从 %s 解析到任何外部依赖模块\n' "$mod_file" >&2
  exit 1
fi

printf '%s\n' "$modules"
