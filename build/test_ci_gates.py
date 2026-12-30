#!/usr/bin/env python3
"""CI 根治与本地门禁单元测试（覆盖 ci-test.yml、local-check.sh 与 .githooks/pre-push）。"""
import io
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import tarfile
import tempfile
import unittest

REPO_ROOT = Path(__file__).resolve().parent.parent
CI_WORKFLOW_PATH = REPO_ROOT / ".github" / "workflows" / "ci-test.yml"
BUILD_WORKFLOW_PATH = REPO_ROOT / ".github" / "workflows" / "build.yml"
ACTIONS_DIR = REPO_ROOT / ".github" / "actions"
VERSION_PINS_PATH = REPO_ROOT / "build" / "version-pins.env"
TARGETS_JSON_PATH = REPO_ROOT / "build" / "targets.json"
NVMRC_PATH = REPO_ROOT / "desktop" / "frontend" / ".nvmrc"
ROOT_GO_MOD_PATH = REPO_ROOT / "go.mod"
DESKTOP_GO_MOD_PATH = REPO_ROOT / "desktop" / "go.mod"
LOCAL_CHECK_PATH = REPO_ROOT / "build" / "ci" / "local-check.sh"
PRE_PUSH_PATH = REPO_ROOT / ".githooks" / "pre-push"
COMMON_SH_PATH = REPO_ROOT / "build" / "lib" / "common.sh"

ZERO40 = "0" * 40
ZERO64 = "0" * 64
OID40 = "a" * 40
OID64 = "b" * 64


def _extract_step_run_script(workflow_text: str, step_id: str) -> str:
    """从 ci-test.yml 中提取指定 step id 的 run: | 多行脚本。"""
    lines = workflow_text.splitlines()
    target_re = re.compile(rf"^(\s*)id:\s*{re.escape(step_id)}\s*$")
    for idx, line in enumerate(lines):
        m = target_re.match(line)
        if not m:
            continue
        step_indent = len(m.group(1))
        run_idx = None
        for j in range(idx + 1, len(lines)):
            cur = lines[j]
            if cur.strip() and (len(cur) - len(cur.lstrip(" "))) < step_indent:
                break
            if re.match(rf"^\s{{{step_indent}}}run:\s*\|\s*$", cur):
                run_idx = j
                break
        if run_idx is None:
            raise AssertionError(f"step {step_id!r} 缺少 run: | 块")
        body = []
        body_indent = None
        for k in range(run_idx + 1, len(lines)):
            cur = lines[k]
            if not cur.strip():
                body.append("")
                continue
            indent = len(cur) - len(cur.lstrip(" "))
            if body_indent is None:
                if indent <= step_indent:
                    break
                body_indent = indent
            if indent < body_indent:
                break
            body.append(cur[body_indent:])
        return "\n".join(body).rstrip() + "\n"
    raise AssertionError(f"未在 ci-test.yml 中找到 id: {step_id}")


def _write_executable(path: Path, content: str) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8", newline="\n")
    path.chmod(0o755)
    return path


class _GateFixtureMixin:
    def _make_tmp(self) -> Path:
        td = tempfile.TemporaryDirectory()
        self.addCleanup(td.cleanup)
        return Path(td.name).resolve()

    def _clean_env(self, stub_bin: Path, extra: dict | None = None) -> dict:
        env = {
            "PATH": f"{stub_bin}:/usr/bin:/bin",
            "HOME": str(stub_bin.parent / "home"),
            "LANG": "C",
        }
        (stub_bin.parent / "home").mkdir(parents=True, exist_ok=True)
        if extra:
            env.update(extra)
        env.pop("DISPLAYKVM_LOCAL_CHECK_ACTIVE", None)
        return env

    def _setup_fake_repo(self, workflow_text: str | None = None) -> tuple[Path, Path, Path]:
        root = self._make_tmp() / "repo"
        stub_bin = root.parent / "stub_bin"
        log_file = root.parent / "calls.log"
        stub_bin.mkdir(parents=True, exist_ok=True)

        (root / ".github" / "workflows").mkdir(parents=True, exist_ok=True)
        (root / "build" / "ci").mkdir(parents=True, exist_ok=True)
        (root / "build" / "lib").mkdir(parents=True, exist_ok=True)
        (root / ".githooks").mkdir(parents=True, exist_ok=True)
        (root / "desktop" / "frontend" / "node_modules" / ".bin").mkdir(parents=True, exist_ok=True)
        (root / "desktop" / "uiassets" / "dist").mkdir(parents=True, exist_ok=True)
        (root / "desktop" / "uiassets" / "dist-licenses").mkdir(parents=True, exist_ok=True)

        wf_content = CI_WORKFLOW_PATH.read_text(encoding="utf-8") if workflow_text is None else workflow_text
        (root / ".github" / "workflows" / "ci-test.yml").write_text(wf_content, encoding="utf-8", newline="\n")
        shutil.copy2(BUILD_WORKFLOW_PATH, root / ".github" / "workflows" / "build.yml")
        shutil.copytree(ACTIONS_DIR, root / ".github" / "actions")
        shutil.copy2(VERSION_PINS_PATH, root / "build" / "version-pins.env")
        shutil.copy2(ROOT_GO_MOD_PATH, root / "go.mod")
        shutil.copy2(DESKTOP_GO_MOD_PATH, root / "desktop" / "go.mod")
        shutil.copy2(NVMRC_PATH, root / "desktop" / "frontend" / ".nvmrc")
        shutil.copy2(COMMON_SH_PATH, root / "build" / "lib" / "common.sh")
        shutil.copy2(LOCAL_CHECK_PATH, root / "build" / "ci" / "local-check.sh")
        shutil.copy2(PRE_PUSH_PATH, root / ".githooks" / "pre-push")

        _write_executable(
            root / "build" / "ci" / "unix-go-test.sh",
            f'#!/usr/bin/env bash\necho "UNIX_GO_TEST|$*|GOPROXY=${{GOPROXY:-}}|GOSUMDB=${{GOSUMDB:-}}" >> "{log_file}"\n',
        )
        _write_executable(
            root / "desktop" / "build-frontend.sh",
            f'#!/bin/sh\necho "BUILD_FRONTEND|$*" >> "{log_file}"\n'
            'if [ "${STUB_EMPTY_DIST:-0}" = "1" ]; then : > desktop/uiassets/dist/index.html; '
            'else printf "<html></html>" > desktop/uiassets/dist/index.html; fi\n'
            'printf "[]" > desktop/uiassets/dist-licenses/frontend-licenses.json\n',
        )
        _write_executable(
            root / "desktop" / "frontend" / "node_modules" / ".bin" / "vitest",
            f'#!/usr/bin/env bash\necho "VITEST|$*" >> "{log_file}"\n',
        )
        return root, stub_bin, log_file

    def _install_default_stubs(self, stub_bin: Path, log_file: Path, *, include_golangci: bool = True) -> None:
        _write_executable(
            stub_bin / "go",
            f"""#!/usr/bin/env bash
if [ "$1" = "env" ] && [ "$2" = "GOVERSION" ]; then
  echo "${{STUB_GO_VERSION:-go1.27.5}}"
  exit 0
fi
if [ "$1" = "env" ] && [ "$2" = "GOBIN" ]; then
  if [ "${{GOENV:-}}" != "off" ] && [ -n "${{STUB_GOENV_GOBIN:-}}" ]; then
    echo "$STUB_GOENV_GOBIN"
  fi
  exit 0
fi
if [ "$1" = "env" ] && [ "$2" = "GOPATH" ]; then
  if [ "${{GOENV:-}}" != "off" ] && [ -n "${{STUB_GOENV_GOPATH:-}}" ]; then
    echo "$STUB_GOENV_GOPATH"
  fi
  exit 0
fi
echo "GO|GOOS=${{GOOS:-}}|GOARCH=${{GOARCH:-}}|CGO=${{CGO_ENABLED:-}}|GOENV=${{GOENV:-}}|GOWORK=${{GOWORK:-}}|GOTOOLCHAIN=${{GOTOOLCHAIN:-}}|GOFLAGS=${{GOFLAGS:-}}|GOMODCACHE=${{GOMODCACHE:-}}|GOCACHE=${{GOCACHE:-}}|GOTMPDIR=${{GOTMPDIR:-}}|GOPROXY=${{GOPROXY:-}}|GOSUMDB=${{GOSUMDB:-}}|DISPGO=${{DISPLAYKVM_GO_VERSION-UNSET}}|$*" >> "{log_file}"
if [ -n "${{STUB_FAIL_VET_MATCH:-}}" ] && printf '%s' "${{GOOS:-}}/${{GOARCH:-}} $*" | grep -Fq "$STUB_FAIL_VET_MATCH"; then
  exit 1
fi
""",
        )
        if include_golangci:
            self._write_golangci_stub(stub_bin / "golangci-lint", log_file)
        _write_executable(
            stub_bin / "node",
            '#!/usr/bin/env bash\necho "${STUB_NODE_VERSION:-v22.14.0}"\n',
        )
        _write_executable(
            stub_bin / "npm",
            f'#!/usr/bin/env bash\necho "NPM|$*" >> "{log_file}"\n',
        )
        _write_executable(
            stub_bin / "python3",
            f'#!/usr/bin/env bash\necho "PY3|NOBYTE=${{PYTHONDONTWRITEBYTECODE:-}}|$*" >> "{log_file}"\n',
        )
        _write_executable(
            stub_bin / "uname",
            '#!/usr/bin/env bash\necho "${STUB_UNAME:-Darwin}"\n',
        )

    def _run_local_check(
        self, root: Path, stub_bin: Path, args: list[str], extra_env: dict | None = None, cwd: Path | None = None
    ):
        return subprocess.run(
            ["bash", str(root / "build/ci/local-check.sh"), *args],
            env=self._clean_env(stub_bin, extra_env),
            cwd=str(cwd) if cwd is not None else None,
            capture_output=True,
            text=True,
        )

    def _write_golangci_stub(self, target: Path, log_file: Path) -> Path:
        return _write_executable(
            target,
            f"""#!/usr/bin/env bash
if [ "$1" = "--version" ]; then
  echo "golangci-lint has version ${{STUB_GL_VERSION:-2.15.0}} built with go1.27.0"
  exit 0
fi
echo "GL|BIN=$0|PWD=$PWD|GOOS=${{GOOS:-}}|GOARCH=${{GOARCH:-}}|CGO=${{CGO_ENABLED:-}}|$*" >> "{log_file}"
if [ "${{STUB_FAIL_GL_HOST_ROOT:-0}}" = "1" ] && [ -z "${{GOOS:-}}" ] && [ "$*" = "run ./cmd/... ./internal/... ./packaging/..." ]; then
  exit 1
fi
""",
        )


class CiWorkflowAndHygieneTests(unittest.TestCase):
    def _parse_pins(self) -> dict[str, str]:
        pins: dict[str, str] = {}
        for line in VERSION_PINS_PATH.read_text(encoding="utf-8").splitlines():
            s = line.strip()
            if not s or s.startswith("#") or "=" not in s:
                continue
            k, v = s.split("=", 1)
            pins[k.strip()] = v.strip().strip("'\"")
        return pins

    def test_script_permissions_lf_and_zero_mktemp(self):
        for script_path in (LOCAL_CHECK_PATH, PRE_PUSH_PATH):
            mode = stat.S_IMODE(script_path.stat().st_mode)
            self.assertEqual(mode, 0o755, f"{script_path} 权限必须为 0755，实际为 {oct(mode)}")
            raw = script_path.read_bytes()
            self.assertNotIn(b"\r", raw, f"{script_path} 禁止包含 CRLF")
        for yaml_path in (
            CI_WORKFLOW_PATH,
            BUILD_WORKFLOW_PATH,
            VERSION_PINS_PATH,
            NVMRC_PATH,
            *sorted(ACTIONS_DIR.glob("*/action.yml")),
        ):
            self.assertNotIn(b"\r", yaml_path.read_bytes(), f"{yaml_path} 禁止包含 CRLF")
        local_check_text = LOCAL_CHECK_PATH.read_text(encoding="utf-8")
        self.assertNotIn("mktemp", local_check_text, "local-check.sh 必须零 mktemp")

    def test_ci_workflow_and_composite_actions_contract(self):
        ci_text = CI_WORKFLOW_PATH.read_text(encoding="utf-8")
        self.assertIn("permissions:\n  contents: read", ci_text)
        for path_glob in ("'.githooks/**'", "'.gitattributes'", "'.github/actions/**'", "'build/version-pins.env'"):
            self.assertEqual(ci_text.count(path_glob), 2, f"ci-test.yml push/pull_request 均须包含 {path_glob}")
        self.assertIn("include_windows_arm64:", ci_text)
        self.assertIn("bash build/ci/unix-go-test.sh --mode macos --race --skip-cross-check", ci_text)
        self.assertIn("uses: ./.github/actions/setup-go-desktop", ci_text)
        self.assertIn("uses: ./.github/actions/go-lint-gate", ci_text)
        self.assertIn("uses: ./.github/actions/frontend-verify", ci_text)

        lint_action = (ACTIONS_DIR / "go-lint-gate" / "action.yml").read_text(encoding="utf-8")
        self.assertEqual(
            lint_action.count("golangci/golangci-lint-action@ba0d7d2ec06a0ea1cb5fa41b2e4a3ab91d21278a"),
            6,
            "go-lint-gate 须覆盖 Linux/Windows/Darwin 共 6 组 golangci-lint 检查",
        )
        for step_id in (
            "lint-root",
            "lint-desktop",
            "lint-windows-root",
            "lint-windows-desktop",
            "lint-darwin-root",
            "lint-darwin-desktop",
            "cross-vet",
            "lint-summary",
        ):
            self.assertIn(f"id: {step_id}", lint_action)
        self.assertEqual(lint_action.count("continue-on-error: true"), 7)
        self.assertIn("if: ${{ !cancelled() }}", lint_action)
        self.assertNotIn(".conclusion", lint_action)

        fe_action = (ACTIONS_DIR / "frontend-verify" / "action.yml").read_text(encoding="utf-8")
        self.assertIn("actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e", fe_action)
        self.assertIn("cache: false", fe_action)
        self.assertIn("npm ci --no-audit --no-fund", fe_action)
        self.assertIn(
            "PYTHONDONTWRITEBYTECODE=1 python3 -m unittest build/linux/test_bundle.py build/test_ci_artifacts.py build/test_ci_gates.py build/test_windows_ci_guards.py",
            fe_action,
        )

    def test_build_workflow_timeouts_permissions_linux_cache_and_promotion_guards(self):
        text = BUILD_WORKFLOW_PATH.read_text(encoding="utf-8")
        self.assertIn("uses: ./.github/actions/frontend-verify", text)
        self.assertIn("uses: ./.github/actions/go-lint-gate", text)
        self.assertIn("uses: ./.github/actions/setup-go-desktop", text)
        self.assertIn("bash build/ci/unix-go-test.sh --mode macos --skip-cross-check", text)

        # 提取所有顶层 job，校验全部 job 显式设置 timeout-minutes。
        jobs_section = text.split("\njobs:\n", 1)[1]
        job_blocks: dict[str, str] = {}
        cur_job = None
        buf: list[str] = []
        for line in jobs_section.splitlines():
            m = re.match(r"^  ([a-z0-9-]+):\s*$", line)
            if m:
                if cur_job is not None:
                    job_blocks[cur_job] = "\n".join(buf)
                cur_job = m.group(1)
                buf = []
            elif cur_job is not None:
                buf.append(line)
        if cur_job is not None:
            job_blocks[cur_job] = "\n".join(buf)

        expected_jobs = {
            "prepare", "frontend-build", "go-lint", "linux-tools",
            "linux-test", "macos-test", "windows-native",
            "core-cross", "core-darwin-arm64",
            "desktop-windows", "desktop-macos-arm64", "desktop-linux", "release",
        }
        self.assertEqual(set(job_blocks), expected_jobs)
        for jname, jbody in job_blocks.items():
            self.assertRegex(jbody, r"(?m)^    timeout-minutes:\s+\d+\s*$", f"job {jname} 缺少 timeout-minutes")

        # 最小权限：仅 prepare 与 release 含 actions: read，仅 release 含 contents: write。
        for jname, jbody in job_blocks.items():
            if jname == "prepare":
                self.assertIn("actions: read", jbody)
                self.assertNotIn("contents: write", jbody)
            elif jname == "release":
                self.assertIn("contents: write", jbody)
                self.assertIn("actions: read", jbody)
            else:
                self.assertNotIn("permissions:", jbody, f"job {jname} 不应扩展额外权限")

        # linux-tools：所有构建步骤必须统一由 LINUX_TOOLS_CACHE_VALID != 'true' 门控，严禁使用 cache-hit != 'true' 或易触 SIGPIPE 的管道 grep -Fxq。
        lt_body = job_blocks["linux-tools"]
        self.assertIn("key: linux-tools-${{ matrix.arch }}-${{ needs.prepare.outputs.linux_tools_hash }}-v1", lt_body)
        self.assertNotIn("cache-hit != 'true'", lt_body)
        self.assertNotIn("| grep -Fxq", lt_body, "verify-tools-cache 禁止使用 printf ... | grep -Fxq（>64KB tar 清单下 pipefail 会触发 SIGPIPE 141）")
        self.assertIn('grep -Fxq ".displaykvm-run" <<< "$tar_list"', lt_body)
        self.assertIn('grep -Fxq "$manifest_entry" <<< "$tar_list"', lt_body)
        self.assertEqual(lt_body.count("if: env.LINUX_TOOLS_CACHE_VALID != 'true'"), 4)

        # core-cross 与 core-darwin-arm64 不下载/解包 frontend-dist，且透传 DISPLAYKVM_GOCACHE。
        for core_job in ("core-cross", "core-darwin-arm64"):
            non_comment = "\n".join(
                line for line in job_blocks[core_job].splitlines() if not line.lstrip().startswith("#")
            )
            self.assertNotIn("frontend-dist", non_comment, f"{core_job} 不应下载/解包 frontend-dist")
            self.assertNotIn("unpack-frontend", non_comment)
            self.assertIn('export DISPLAYKVM_GOCACHE="$PWD/.cache/core-build"', non_comment)
        self.assertIn("--target cross", job_blocks["core-cross"])
        self.assertIn("--target darwin-arm64", job_blocks["core-darwin-arm64"])

        # desktop-macos-arm64 显式透传 BUILD_VERSION 到 desktop/build-macos.sh --version。
        self.assertIn("BUILD_VERSION: ${{ needs.prepare.outputs.version }}", job_blocks["desktop-macos-arm64"])
        self.assertIn('sh desktop/build-macos.sh --version "$BUILD_VERSION"', job_blocks["desktop-macos-arm64"])

        # release 互斥下载 + 显式 run-id/github-token/merge-multiple: false + publish-release --version。
        rel_body = job_blocks["release"]
        self.assertIn("!cancelled()", rel_body)
        self.assertIn("needs.prepare.outputs.source_run_id != ''", rel_body)
        self.assertIn("run-id: ${{ needs.prepare.outputs.source_run_id }}", rel_body)
        self.assertIn("github-token: ${{ github.token }}", rel_body)
        self.assertEqual(rel_body.count("merge-multiple: false"), 2)
        self.assertIn('--version "$BUILD_VERSION"', rel_body)

    def test_single_source_version_pins_consistency_across_repo(self):
        pins = self._parse_pins()
        go_ver = pins["GO_VERSION"]
        disp_go = pins["DISPLAYKVM_GO_VERSION"]
        gl_ver = pins["GOLANGCI_LINT_VERSION"]
        node_ver = pins["NODE_VERSION"]
        debian_img = pins["LINUX_DEBIAN_IMAGE"]

        self.assertEqual(disp_go, f"go{go_ver}")
        self.assertIn(f"\ngo {go_ver}\n", "\n" + ROOT_GO_MOD_PATH.read_text(encoding="utf-8") + "\n")
        self.assertIn(f"\ngo {go_ver}\n", "\n" + DESKTOP_GO_MOD_PATH.read_text(encoding="utf-8") + "\n")
        self.assertEqual(NVMRC_PATH.read_text(encoding="utf-8").strip(), node_ver)

        targets = json.loads(TARGETS_JSON_PATH.read_text(encoding="utf-8"))
        self.assertEqual(targets["minimum_go"], go_ver)
        self.assertEqual(targets["build_go"], f">={go_ver}")

        common_sh = COMMON_SH_PATH.read_text(encoding="utf-8")
        self.assertIn(f"go{go_ver}", common_sh)

        for wf in (CI_WORKFLOW_PATH, BUILD_WORKFLOW_PATH):
            wf_text = wf.read_text(encoding="utf-8")
            self.assertIn(f"GO_VERSION: '{go_ver}'", wf_text, wf.name)
            self.assertIn(f"DISPLAYKVM_GO_VERSION: '{disp_go}'", wf_text, wf.name)
            self.assertIn(f"golangci-lint-version: '{gl_ver}'", wf_text, wf.name)
            self.assertIn(f"node-version: '{node_ver}'", wf_text, wf.name)

        build_text = BUILD_WORKFLOW_PATH.read_text(encoding="utf-8")
        self.assertEqual(build_text.count(debian_img), 2, "build.yml 两处 Debian 容器镜像须与 build/version-pins.env 一致且 prepare 动态读取 pins")
        self.assertIn("LINUX_DEBIAN_IMAGE", build_text)
        self.assertIn("build/version-pins.env", build_text)

        self.assertIn(f"default: '{go_ver}'", (ACTIONS_DIR / "setup-go-desktop" / "action.yml").read_text(encoding="utf-8"))
        lint_act = (ACTIONS_DIR / "go-lint-gate" / "action.yml").read_text(encoding="utf-8")
        self.assertIn(f"default: '{go_ver}'", lint_act)
        self.assertIn(f"default: '{gl_ver}'", lint_act)
        fe_act = (ACTIONS_DIR / "frontend-verify" / "action.yml").read_text(encoding="utf-8")
        self.assertIn(f"default: '{node_ver}'", fe_act)
        self.assertIn(f"default: '{go_ver}'", fe_act)
        self.assertIn(f"go-version: ${{{{ inputs.go-version || '{go_ver}' }}}}", fe_act)

        for wf in (CI_WORKFLOW_PATH, BUILD_WORKFLOW_PATH):
            wf_text = wf.read_text(encoding="utf-8")
            m = re.search(
                r"^(?P<indent>[ \t]*)-\s+uses:\s+\./\.github/actions/frontend-verify[ \t]*\r?\n"
                r"(?P<block>(?:(?P=indent)[ \t]+[^\r\n]*(?:\r?\n|$)|[ \t]*\r?\n)*)",
                wf_text,
                flags=re.MULTILINE,
            )
            self.assertIsNotNone(m, f"{wf.name} 缺少 ./.github/actions/frontend-verify 调用")
            self.assertIn(
                "go-version: ${{ env.GO_VERSION }}",
                m.group("block"),
                f"{wf.name} 调用 frontend-verify 时必须显式绑定 go-version: ${{{{ env.GO_VERSION }}}}",
            )


@unittest.skipIf(os.name == "nt", "Unix bash 工作流片段实跑仅在 Unix 执行")
class CiWorkflowExecutionTests(_GateFixtureMixin, unittest.TestCase):
    def test_cross_vet_runs_all_8_targets_even_when_first_fails(self):
        script = _extract_step_run_script((ACTIONS_DIR / "go-lint-gate" / "action.yml").read_text(encoding="utf-8"), "cross-vet")
        tmp = self._make_tmp()
        stub_bin = tmp / "bin"
        log_file = tmp / "vet.log"
        _write_executable(
            stub_bin / "go",
            f"""#!/usr/bin/env bash
echo "${{GOOS:-}}|${{GOARCH:-}}|${{CGO_ENABLED:-}}|$*" >> "{log_file}"
if [ "${{GOOS:-}}" = "windows" ] && [ "${{GOARCH:-}}" = "amd64" ] && [ "$1" = "vet" ]; then
  exit 1
fi
""",
        )
        proc = subprocess.run(
            ["bash", "-eo", "pipefail", "-c", script],
            env=self._clean_env(stub_bin),
            capture_output=True,
            text=True,
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("::error::cross-vet failed: windows/amd64 root", proc.stdout)
        lines = log_file.read_text(encoding="utf-8").splitlines()
        self.assertEqual(len(lines), 8)
        expected = [
            "windows|amd64|0|vet ./cmd/... ./internal/... ./packaging/...",
            "windows|amd64|0|-C desktop vet ./...",
            "darwin|amd64|0|vet ./cmd/... ./internal/... ./packaging/...",
            "darwin|amd64|0|-C desktop vet -tags purego ./...",
            "windows|arm64|0|vet ./cmd/... ./internal/... ./packaging/...",
            "windows|arm64|0|-C desktop vet ./...",
            "darwin|arm64|0|vet ./cmd/... ./internal/... ./packaging/...",
            "darwin|arm64|0|-C desktop vet -tags purego ./...",
        ]
        self.assertEqual(lines, expected)

    def test_lint_summary_handles_skipped_failure_and_empty_summary_env(self):
        script = _extract_step_run_script((ACTIONS_DIR / "go-lint-gate" / "action.yml").read_text(encoding="utf-8"), "lint-summary")
        tmp = self._make_tmp()
        stub_bin = tmp / "bin"
        stub_bin.mkdir()
        all_ok = {
            "LINT_ROOT": "success",
            "LINT_DESKTOP": "success",
            "LINT_WINDOWS_ROOT": "success",
            "LINT_WINDOWS_DESKTOP": "success",
            "LINT_DARWIN_ROOT": "success",
            "LINT_DARWIN_DESKTOP": "success",
            "CROSS_VET": "success",
        }

        # 1) 全成功且 GITHUB_STEP_SUMMARY 为空 -> 安全退出 0
        ok = subprocess.run(
            ["bash", "-eo", "pipefail", "-c", script],
            env=self._clean_env(stub_bin, {**all_ok, "GITHUB_STEP_SUMMARY": ""}),
            capture_output=True,
            text=True,
        )
        self.assertEqual(ok.returncode, 0, ok.stderr)

        # 2) skipped + failure + 非空 GITHUB_STEP_SUMMARY -> 写汇总且报错退出非 0
        summary_file = tmp / "summary.md"
        fail = subprocess.run(
            ["bash", "-eo", "pipefail", "-c", script],
            env=self._clean_env(stub_bin, {
                **all_ok,
                "LINT_ROOT": "skipped",
                "LINT_WINDOWS_DESKTOP": "failure",
                "GITHUB_STEP_SUMMARY": str(summary_file),
            }),
            capture_output=True,
            text=True,
        )
        self.assertNotEqual(fail.returncode, 0)
        self.assertIn("::error::go-lint step did not succeed: lint-root (outcome=skipped)", fail.stdout)
        self.assertIn("::error::go-lint step did not succeed: lint-windows-desktop (outcome=failure)", fail.stdout)
        summary_text = summary_file.read_text(encoding="utf-8")
        self.assertIn("| lint-root | skipped |", summary_text)
        self.assertIn("| lint-windows-desktop | failure |", summary_text)

    def test_linux_tools_verify_cache_step_valid_corrupt_and_missing_entries(self):
        script = _extract_step_run_script(BUILD_WORKFLOW_PATH.read_text(encoding="utf-8"), "verify-tools-cache")

        def make_case(entries: list[tuple[str, bytes]], *, tamper_tar: bool = False, cache_hit: str = "true"):
            work = self._make_tmp()
            transfer = work / "ci-transfer"
            transfer.mkdir()
            tar_path = transfer / "linux-tools-amd64.tar"
            with tarfile.open(tar_path, "w") as tf:
                for name, data in entries:
                    info = tarfile.TarInfo(name)
                    info.size = len(data)
                    tf.addfile(info, io.BytesIO(data))
            import hashlib
            digest = hashlib.sha256(tar_path.read_bytes()).hexdigest()
            sha_path = transfer / "linux-tools-amd64.tar.sha256"
            sha_path.write_text(f"{digest}  linux-tools-amd64.tar\n", encoding="utf-8")
            if tamper_tar:
                tar_path.write_bytes(tar_path.read_bytes() + b"corrupt")
            gh_env = work / "github_env"
            gh_env.write_text("", encoding="utf-8")
            stub_bin = work / "bin"
            stub_bin.mkdir()
            # _clean_env 仅保留 stub_bin:/usr/bin:/bin；若 /usr/bin 无 sha256sum，注入指向本机 sha256sum 或 shasum -a 256 的桩。
            real_sha256sum = shutil.which("sha256sum")
            if real_sha256sum:
                _write_executable(stub_bin / "sha256sum", f'#!/bin/sh\nexec "{real_sha256sum}" "$@"\n')
            else:
                _write_executable(stub_bin / "sha256sum", '#!/bin/sh\nexec /usr/bin/shasum -a 256 "$@"\n')
            proc = subprocess.run(
                ["bash", "-eo", "pipefail", "-c", script],
                cwd=str(work),
                env=self._clean_env(stub_bin, {
                    "BUILD_ARCH": "amd64",
                    "TOOLS_CACHE_HIT": cache_hit,
                    "GITHUB_ENV": str(gh_env),
                }),
                capture_output=True,
                text=True,
            )
            return proc, gh_env.read_text(encoding="utf-8"), tar_path, sha_path

        valid_entries = [
            (".displaykvm-run", b"displaykvm-linux-tools-v1\n"),
            ("linux/amd64/bundled-tools.json", b"{}"),
        ]
        # 1) 完整有效缓存 -> LINUX_TOOLS_CACHE_VALID=true
        p1, env1, tar1, sha1 = make_case(valid_entries)
        self.assertEqual(p1.returncode, 0, p1.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=true", env1)
        self.assertTrue(tar1.exists() and sha1.exists())

        # 2) tar 被篡改 -> 清空脏缓存并回退 LINUX_TOOLS_CACHE_VALID=false
        p2, env2, tar2, sha2 = make_case(valid_entries, tamper_tar=True)
        self.assertEqual(p2.returncode, 0, p2.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=false", env2)
        self.assertFalse(tar2.exists() or sha2.exists())

        # 3) 缺少 .displaykvm-run -> 清空脏缓存并回退 false
        p3, env3, tar3, sha3 = make_case([("linux/amd64/bundled-tools.json", b"{}")])
        self.assertEqual(p3.returncode, 0, p3.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=false", env3)
        self.assertFalse(tar3.exists() or sha3.exists())

        # 4) 缺少 bundled-tools.json -> 清空脏缓存并回退 false
        p4, env4, tar4, sha4 = make_case([(".displaykvm-run", b"displaykvm-linux-tools-v1\n")])
        self.assertEqual(p4.returncode, 0, p4.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=false", env4)
        self.assertFalse(tar4.exists() or sha4.exists())

        # 5) 缓存未命中 -> LINUX_TOOLS_CACHE_VALID=false
        p5, env5, _, _ = make_case(valid_entries, cache_hit="false")
        self.assertEqual(p5.returncode, 0, p5.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=false", env5)

        # 6) >150KB（>=2200 条目）大清单真实缓存（.displaykvm-run 在首条、bundled-tools.json 在末条）不得触发 SIGPIPE 141
        large_entries: list[tuple[str, bytes]] = [(".displaykvm-run", b"displaykvm-linux-tools-v1\n")]
        for idx in range(2200):
            large_entries.append((f"linux/amd64/sources/debian-pkg-{idx:04d}/usr/share/doc/long-license-segment-{idx:04d}/copyright", b"x"))
        large_entries.append(("linux/amd64/bundled-tools.json", b"{}"))
        est_list_bytes = sum(len(name) + 1 for name, _ in large_entries)
        self.assertGreater(est_list_bytes, 150 * 1024, f"大清单夹具必须 >150KB，当前 {est_list_bytes}B")
        p6, env6, tar6, sha6 = make_case(large_entries)
        self.assertEqual(p6.returncode, 0, p6.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=true", env6)
        self.assertTrue(tar6.exists() and sha6.exists())

        # 7) 多行或错文件名 .sha256 侧车被精确格式守卫拦截并清理
        work_bad_sha = self._make_tmp()
        transfer_bad = work_bad_sha / "ci-transfer"
        transfer_bad.mkdir()
        tar_bad = transfer_bad / "linux-tools-amd64.tar"
        with tarfile.open(tar_bad, "w") as tf:
            for name, data in valid_entries:
                info = tarfile.TarInfo(name)
                info.size = len(data)
                tf.addfile(info, io.BytesIO(data))
        import hashlib
        dig = hashlib.sha256(tar_bad.read_bytes()).hexdigest()
        sha_bad = transfer_bad / "linux-tools-amd64.tar.sha256"
        sha_bad.write_text(f"{dig}  linux-tools-amd64.tar\n{dig}  extra.tar\n", encoding="utf-8")
        gh_env_bad = work_bad_sha / "github_env"
        gh_env_bad.write_text("", encoding="utf-8")
        stub_bad = work_bad_sha / "bin"
        stub_bad.mkdir()
        real_sha = shutil.which("sha256sum")
        if real_sha:
            _write_executable(stub_bad / "sha256sum", f'#!/bin/sh\nexec "{real_sha}" "$@"\n')
        else:
            _write_executable(stub_bad / "sha256sum", '#!/bin/sh\nexec /usr/bin/shasum -a 256 "$@"\n')
        p7 = subprocess.run(
            ["bash", "-eo", "pipefail", "-c", script],
            cwd=str(work_bad_sha),
            env=self._clean_env(stub_bad, {"BUILD_ARCH": "amd64", "TOOLS_CACHE_HIT": "true", "GITHUB_ENV": str(gh_env_bad)}),
            capture_output=True,
            text=True,
        )
        self.assertEqual(p7.returncode, 0, p7.stderr)
        self.assertIn("LINUX_TOOLS_CACHE_VALID=false", gh_env_bad.read_text(encoding="utf-8"))
        self.assertFalse(tar_bad.exists() or sha_bad.exists())

    def test_prepare_identity_enforces_version_eq_tag_anchor_and_linux_hash(self):
        script = _extract_step_run_script(BUILD_WORKFLOW_PATH.read_text(encoding="utf-8"), "identity")
        tmp = self._make_tmp()
        work = tmp / "repo"
        (work / "build" / "linux").mkdir(parents=True)
        shutil.copy2(VERSION_PINS_PATH, work / "build" / "version-pins.env")
        (work / "build" / "linux" / "source-lock.json").write_text("{}", encoding="utf-8")
        (work / "build" / "linux" / "bundle.py").write_text("# bundle\n", encoding="utf-8")
        (work / "build" / "ci-artifacts.py").write_text("# artifacts\n", encoding="utf-8")
        stub_bin = tmp / "bin"
        py_log = tmp / "py.log"
        stub_bin.mkdir()
        real_sha256sum = shutil.which("sha256sum")
        if real_sha256sum:
            _write_executable(stub_bin / "sha256sum", f'#!/bin/sh\nexec "{real_sha256sum}" "$@"\n')
        else:
            _write_executable(stub_bin / "sha256sum", '#!/bin/sh\nexec /usr/bin/shasum -a 256 "$@"\n')
        _write_executable(
            stub_bin / "git",
            f"""#!/usr/bin/env bash
if [ "$1" = "rev-parse" ] && [ "$2" = "HEAD" ]; then
  echo "{OID40}"
  exit 0
fi
if [ "$1" = "check-ref-format" ]; then
  exit 0
fi
if [ "$1" = "rev-parse" ] && [ "$2" = "--verify" ] && [ "$3" = "refs/tags/v1.2.3^{{commit}}" ]; then
  echo "{OID64[:40]}"
  exit 0
fi
exit 1
""",
        )
        _write_executable(
            stub_bin / "python3",
            f'#!/usr/bin/env bash\necho "$*" >> "{py_log}"\n',
        )

        def run_prepare(extra_env: dict[str, str]):
            out_file = tmp / f"out_{len(list(tmp.glob('out_*')))}.txt"
            out_file.write_text("", encoding="utf-8")
            env = self._clean_env(stub_bin, {
                "GITHUB_EVENT_NAME": "workflow_dispatch",
                "GITHUB_REF_TYPE": "branch",
                "GITHUB_REF_NAME": "main",
                "GITHUB_OUTPUT": str(out_file),
                "GH_TOKEN": "tok",
                "GH_REPO": "orzlee/displayKvm",
                "CURRENT_RUN_ID": "9002",
                "INPUT_VERSION": "0.0.1-candidate",
                "INPUT_PUBLISH": "false",
                "INPUT_TAG": "",
                "INPUT_SOURCE_RUN_ID": "",
                **extra_env,
            })
            proc = subprocess.run(
                ["bash", "-eo", "pipefail", "-c", script],
                cwd=str(work),
                env=env,
                capture_output=True,
                text=True,
            )
            kv = dict(line.split("=", 1) for line in out_file.read_text(encoding="utf-8").splitlines() if "=" in line)
            return proc, kv

        # 1) 普通候选构建：生成 64 位十六进制 linux_tools_hash
        p_cand, kv_cand = run_prepare({})
        self.assertEqual(p_cand.returncode, 0, p_cand.stderr)
        self.assertRegex(kv_cand["linux_tools_hash"], r"^[0-9a-f]{64}$")

        # 2) publish=true 但 version != release_tag -> 拦截并给出修复示例
        p_mismatch, _ = run_prepare({"INPUT_PUBLISH": "true", "INPUT_TAG": "v1.2.3", "INPUT_VERSION": "0.0.1-candidate"})
        self.assertNotEqual(p_mismatch.returncode, 0)
        self.assertIn("修复示例", p_mismatch.stderr)
        self.assertIn("version=v1.2.3", p_mismatch.stderr)

        # 3) source_run_id 非空但 publish=false -> 拦截
        p_nopub, _ = run_prepare({"INPUT_SOURCE_RUN_ID": "9001", "INPUT_PUBLISH": "false"})
        self.assertNotEqual(p_nopub.returncode, 0)
        self.assertIn("publish=true", p_nopub.stderr)

        # 4) source_run_id 转正：即使 HEAD != tag_commit，也直接锚定 refs/tags/v1.2.3^{commit} 并调用 verify-source-run
        p_promo, kv_promo = run_prepare({
            "INPUT_PUBLISH": "true",
            "INPUT_VERSION": "v1.2.3",
            "INPUT_TAG": "v1.2.3",
            "INPUT_SOURCE_RUN_ID": "9001",
        })
        self.assertEqual(p_promo.returncode, 0, p_promo.stderr)
        self.assertEqual(kv_promo["commit"], OID64[:40])
        self.assertEqual(kv_promo["source_run_id"], "9001")
        self.assertIn(f"verify-source-run --repo orzlee/displayKvm --current-run-id 9002 --source-run-id 9001 --expected-commit {OID64[:40]}", py_log.read_text(encoding="utf-8"))


@unittest.skipIf(os.name == "nt", "local-check.sh 仅在 Unix 运行")
class LocalCheckTests(_GateFixtureMixin, unittest.TestCase):
    def test_recursion_guard_and_arg_validation(self):
        root, stub_bin, _ = self._setup_fake_repo()
        self._install_default_stubs(stub_bin, root.parent / "calls.log")

        env_active = self._clean_env(stub_bin)
        env_active["DISPLAYKVM_LOCAL_CHECK_ACTIVE"] = "1"
        rec = subprocess.run(
            ["bash", str(root / "build/ci/local-check.sh"), "--lint"],
            env=env_active,
            capture_output=True,
            text=True,
        )
        self.assertNotEqual(rec.returncode, 0)
        self.assertIn("递归调用", rec.stderr)
        self.assertEqual(self._run_local_check(root, stub_bin, ["--help"]).returncode, 0)
        self.assertNotEqual(self._run_local_check(root, stub_bin, ["--unknown-flag"]).returncode, 0)

    def test_darwin_lint_matrix_env_alignment_and_non_short_circuit(self):
        root, stub_bin, log_file = self._setup_fake_repo()
        self._install_default_stubs(stub_bin, log_file)
        (root / "desktop" / ".cache" / "gomod" / "dummy").parent.mkdir(parents=True, exist_ok=True)
        (root / "desktop" / ".cache" / "gomod" / "dummy").write_text("ok", encoding="utf-8")

        proc = self._run_local_check(
            root,
            stub_bin,
            ["--full", "--lint"],
            {
                "STUB_UNAME": "Darwin",
                "STUB_GO_VERSION": "go1.27.6",
                "STUB_GL_VERSION": "2.14.0",
                "STUB_NODE_VERSION": "v24.16.0",
                "STUB_FAIL_GL_HOST_ROOT": "1",
                "STUB_FAIL_VET_MATCH": "linux/arm64 -C desktop vet",
            },
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("[WARN] 本机 Go 版本", proc.stderr)
        self.assertIn("[WARN] 本机 golangci-lint 版本", proc.stderr)
        self.assertIn("[WARN] 本机 Node 主版本", proc.stderr)
        self.assertIn("失败：2 项", proc.stdout)
        logs = log_file.read_text(encoding="utf-8").splitlines()
        gl_logs = [line for line in logs if line.startswith("GL|")]
        go_logs = [line for line in logs if line.startswith("GO|")]
        py_logs = [line for line in logs if line.startswith("PY3|")]
        self.assertEqual((len(gl_logs), len(go_logs), len(py_logs)), (4, 12, 1))
        self.assertIn("NOBYTE=1", py_logs[0])
        self.assertFalse(any(line.startswith("UNIX_GO_TEST|") for line in logs))
        self.assertIn("GOENV=off|GOWORK=off|GOTOOLCHAIN=local|GOFLAGS=-mod=readonly", go_logs[0])
        self.assertIn(f"GOMODCACHE={root / 'desktop/.cache/gomod'}", go_logs[0])
        self.assertIn("DISPGO=UNSET", go_logs[0])
        self.assertTrue(any("GOOS=windows|GOARCH=amd64|CGO=0" in l and l.endswith("|-C desktop vet ./...") for l in go_logs))
        self.assertTrue(any("GOOS=darwin|GOARCH=arm64|CGO=0" in l and l.endswith("|-C desktop vet -tags purego ./...") for l in go_logs))
        self.assertTrue(any("GOOS=linux|GOARCH=amd64|CGO=0" in l and l.endswith("|-C desktop vet -tags purego ./...") for l in go_logs))

    def test_explicit_golangci_bin_invalid_and_relative_paths(self):
        root, stub_bin, log_file = self._setup_fake_repo()
        self._install_default_stubs(stub_bin, log_file, include_golangci=True)
        exec_dir = root.parent / "exec_dir"
        exec_dir.mkdir()
        exec_dir.chmod(0o755)
        non_exec = root.parent / "non_exec_lint"
        non_exec.write_text("#!/bin/sh\n", encoding="utf-8")
        non_exec.chmod(0o644)

        for label, bad_path in (
            ("dir", str(exec_dir)),
            ("missing", str(root.parent / "missing_lint")),
            ("non_exec", str(non_exec)),
        ):
            with self.subTest(bad_bin=label):
                if log_file.exists():
                    log_file.unlink()
                proc = self._run_local_check(root, stub_bin, ["--lint"], {"GOLANGCI_LINT_BIN": bad_path})
                self.assertNotEqual(proc.returncode, 0)
                self.assertIn("不可执行或不是常规文件", proc.stderr)
                logs = log_file.read_text(encoding="utf-8").splitlines() if log_file.exists() else []
                self.assertFalse(any(line.startswith("GL|") for line in logs), "禁止静默回退到 PATH")

        # 从子目录 desktop/ 传入相对路径 ../my-lint，root 与 desktop 步骤均应调用同一绝对路径桩脚本
        rel_bin = self._write_golangci_stub(root / "my-lint", log_file)
        if log_file.exists():
            log_file.unlink()
        ok = self._run_local_check(
            root, stub_bin, ["--lint"], {"STUB_UNAME": "Linux", "GOLANGCI_LINT_BIN": "../my-lint"}, cwd=root / "desktop"
        )
        self.assertEqual(ok.returncode, 0, ok.stdout + ok.stderr)
        gl_logs = [l for l in log_file.read_text(encoding="utf-8").splitlines() if l.startswith("GL|")]
        self.assertEqual(len(gl_logs), 2)
        self.assertTrue(all(f"BIN={rel_bin}|" in l for l in gl_logs), gl_logs)

    def test_precaptures_gobin_before_goenv_off_and_rejects_workflow_drift(self):
        root, stub_bin, log_file = self._setup_fake_repo()
        self._install_default_stubs(stub_bin, log_file, include_golangci=False)
        custom_gobin = root.parent / "custom_gobin"
        self._write_golangci_stub(custom_gobin / "golangci-lint", log_file)
        base_env = {"STUB_UNAME": "Linux", "STUB_GOENV_GOBIN": str(custom_gobin)}
        orig_ci = CI_WORKFLOW_PATH.read_text(encoding="utf-8")
        orig_pins = VERSION_PINS_PATH.read_text(encoding="utf-8")
        orig_gomod = ROOT_GO_MOD_PATH.read_text(encoding="utf-8")
        orig_nvmrc = NVMRC_PATH.read_text(encoding="utf-8")
        orig_lint_action = (ACTIONS_DIR / "go-lint-gate" / "action.yml").read_text(encoding="utf-8")

        ok = self._run_local_check(root, stub_bin, ["--lint"], base_env)
        self.assertEqual(ok.returncode, 0, ok.stdout + ok.stderr)
        gl_logs = [l for l in log_file.read_text(encoding="utf-8").splitlines() if l.startswith("GL|")]
        self.assertEqual(len(gl_logs), 2, "Linux 宿主仅跑 2 项宿主 golangci-lint，不重复跑 -linux")
        self.assertTrue(all(f"BIN={custom_gobin / 'golangci-lint'}" in l for l in gl_logs))

        drift_cases = [
            ("ci_go_mismatch", root / ".github/workflows/ci-test.yml", orig_ci.replace("GO_VERSION: '1.27.5'", "GO_VERSION: '1.27.4'", 1), orig_ci, "不一致"),
            ("ci_second_go_drift", root / ".github/workflows/ci-test.yml", orig_ci + "\n  GO_VERSION: '1.27.4'\n", orig_ci, "不一致"),
            ("ci_gl_mismatch", root / ".github/workflows/ci-test.yml", orig_ci.replace("golangci-lint-version: 'v2.15.0'", "golangci-lint-version: 'v2.14.0'", 1), orig_ci, "不一致"),
            ("ci_gl_deleted", root / ".github/workflows/ci-test.yml", orig_ci.replace("golangci-lint-version: 'v2.15.0'\n", ""), orig_ci, "缺少 golangci-lint-version"),
            ("ci_node_deleted", root / ".github/workflows/ci-test.yml", orig_ci.replace("node-version: '22'\n", ""), orig_ci, "缺少 node-version"),
            ("ci_go_comment_only", root / ".github/workflows/ci-test.yml", re.sub(r"GO_VERSION:.*", "GO_VERSION: # comment", orig_ci, count=1), orig_ci, "解析 GO_VERSION"),
            ("gomod_drift", root / "go.mod", orig_gomod.replace("go 1.27.5", "go 1.27.4"), orig_gomod, "不一致"),
            ("nvmrc_drift", root / "desktop/frontend/.nvmrc", "20\n", orig_nvmrc, "不一致"),
            ("action_default_drift", root / ".github/actions/go-lint-gate/action.yml", orig_lint_action.replace("default: 'v2.15.0'", "default: 'v2.14.0'"), orig_lint_action, "不一致"),
            ("pins_disp_mismatch", root / "build/version-pins.env", orig_pins.replace("DISPLAYKVM_GO_VERSION=go1.27.5", "DISPLAYKVM_GO_VERSION=go1.27.4"), orig_pins, "必须等于 go1.27.5"),
        ]
        for label_name, target_path, bad_content, restore_content, expected_err in drift_cases:
            with self.subTest(drift_case=label_name):
                target_path.write_text(bad_content, encoding="utf-8", newline="\n")
                try:
                    res = self._run_local_check(root, stub_bin, ["--lint"], base_env)
                    self.assertNotEqual(res.returncode, 0)
                    self.assertIn(expected_err, res.stderr)
                finally:
                    target_path.write_text(restore_content, encoding="utf-8", newline="\n")

        # 通配符防展开：工作目录含 v2.a/v2.b 时三方统一为 v2.* 不得发生 glob 展开误判
        glob_dir = root.parent / "glob_cwd"
        glob_dir.mkdir()
        (glob_dir / "v2.a").write_text("", encoding="utf-8")
        (glob_dir / "v2.b").write_text("", encoding="utf-8")
        (root / "build/version-pins.env").write_text(
            orig_pins.replace("GOLANGCI_LINT_VERSION=v2.15.0", "GOLANGCI_LINT_VERSION=v2.*"), encoding="utf-8", newline="\n"
        )
        (root / ".github/workflows/ci-test.yml").write_text(
            orig_ci.replace("golangci-lint-version: 'v2.15.0'", "golangci-lint-version: 'v2.*'"), encoding="utf-8", newline="\n"
        )
        (root / ".github/workflows/build.yml").write_text(
            BUILD_WORKFLOW_PATH.read_text(encoding="utf-8").replace("golangci-lint-version: 'v2.15.0'", "golangci-lint-version: 'v2.*'"), encoding="utf-8", newline="\n"
        )
        (root / ".github/actions/go-lint-gate/action.yml").write_text(
            orig_lint_action.replace("default: 'v2.15.0'", "default: 'v2.*'"), encoding="utf-8", newline="\n"
        )
        glob_res = self._run_local_check(root, stub_bin, ["--lint"], base_env, cwd=glob_dir)
        self.assertEqual(glob_res.returncode, 0, glob_res.stdout + glob_res.stderr)

        (root / "build/version-pins.env").write_text(orig_pins, encoding="utf-8", newline="\n")
        (root / ".github/workflows/ci-test.yml").write_text(orig_ci, encoding="utf-8", newline="\n")
        (root / ".github/workflows/build.yml").write_text(BUILD_WORKFLOW_PATH.read_text(encoding="utf-8"), encoding="utf-8", newline="\n")
        (root / ".github/actions/go-lint-gate/action.yml").write_text(orig_lint_action, encoding="utf-8", newline="\n")
        mismatch_disp = self._run_local_check(
            root, stub_bin, ["--lint"], {**base_env, "STUB_GO_VERSION": "go1.27.6", "DISPLAYKVM_GO_VERSION": "go1.27.5"}
        )
        self.assertNotEqual(mismatch_disp.returncode, 0)
        self.assertIn("DISPLAYKVM_GO_VERSION", mismatch_disp.stderr)

    def test_full_online_and_offline_modes(self):
        root, stub_bin, log_file = self._setup_fake_repo()
        self._install_default_stubs(stub_bin, log_file)

        res = self._run_local_check(root, stub_bin, ["--lint", "--full"], {"STUB_UNAME": "Darwin"})
        self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
        logs = log_file.read_text(encoding="utf-8").splitlines()
        for expected in (
            "UNIX_GO_TEST|--mode macos --race|GOPROXY=|GOSUMDB=",
            "NPM|ci --no-audit --no-fund",
            "NPM|run lint",
            "NPM|run typecheck",
            "VITEST|run",
            "NPM|run test:scripts",
            "BUILD_FRONTEND|--skip-install",
        ):
            self.assertIn(expected, logs)

        log_file.unlink()
        shutil.rmtree(root / "desktop/frontend/node_modules")
        off = self._run_local_check(root, stub_bin, ["--full", "--offline"], {"STUB_UNAME": "Darwin"})
        self.assertNotEqual(off.returncode, 0)
        self.assertIn("desktop/.cache/gomod 为空", off.stderr)
        self.assertIn("缺少 desktop/frontend/node_modules", off.stderr)
        off_logs = log_file.read_text(encoding="utf-8").splitlines()
        self.assertIn("UNIX_GO_TEST|--mode macos --race --offline|GOPROXY=off|GOSUMDB=off", off_logs)
        self.assertFalse(any(l.startswith("NPM|ci") for l in off_logs))

        (root / "desktop/frontend/node_modules/.bin").mkdir(parents=True, exist_ok=True)
        _write_executable(
            root / "desktop/frontend/node_modules/.bin/vitest",
            f'#!/usr/bin/env bash\necho "VITEST|$*" >> "{log_file}"\n',
        )
        (root / "desktop/.cache/gomod").mkdir(parents=True, exist_ok=True)
        (root / "desktop/.cache/gomod/sentinel").write_text("x", encoding="utf-8")
        log_file.unlink()
        empty_dist = self._run_local_check(
            root, stub_bin, ["--full", "--offline"], {"STUB_UNAME": "Darwin", "STUB_EMPTY_DIST": "1", "GOMODCACHE": "/custom/gomod"}
        )
        self.assertNotEqual(empty_dist.returncode, 0)
        self.assertIn("desktop/uiassets/dist/index.html", empty_dist.stderr)
        empty_logs = log_file.read_text(encoding="utf-8").splitlines()
        self.assertTrue(any("GOMODCACHE=/custom/gomod|" in l for l in empty_logs if l.startswith("GO|")))


@unittest.skipIf(os.name == "nt", "pre-push 钩子仅在 Unix 运行")
class PrePushHookTests(_GateFixtureMixin, unittest.TestCase):
    def _setup_prepush_fixture(self) -> tuple[Path, Path, Path]:
        root = self._make_tmp() / "repo"
        stub_bin = root.parent / "stub_bin"
        log_file = root.parent / "hook.log"
        stub_bin.mkdir(parents=True, exist_ok=True)
        (root / "build" / "lib").mkdir(parents=True, exist_ok=True)
        (root / "build" / "ci").mkdir(parents=True, exist_ok=True)
        (root / ".githooks").mkdir(parents=True, exist_ok=True)

        shutil.copy2(COMMON_SH_PATH, root / "build" / "lib" / "common.sh")
        shutil.copy2(PRE_PUSH_PATH, root / ".githooks" / "pre-push")
        _write_executable(
            root / "build" / "ci" / "local-check.sh",
            f'#!/usr/bin/env bash\necho "LOCAL_CHECK|$*" >> "{log_file}"\nexit "${{STUB_LOCAL_CHECK_RC:-0}}"\n',
        )
        return root, stub_bin, log_file

    def _run_hook(self, root: Path, stub_bin: Path, stdin_data: str, extra_env: dict | None = None):
        return subprocess.run(
            ["bash", str(root / ".githooks/pre-push"), "origin", "https://example.invalid/repo.git"],
            input=stdin_data,
            env=self._clean_env(stub_bin, extra_env),
            capture_output=True,
            text=True,
        )

    def test_skip_and_pure_delete_cases(self):
        root, stub_bin, log_file = self._setup_prepush_fixture()

        skip = self._run_hook(root, stub_bin, f"refs/heads/main {OID40} refs/heads/main {OID40}\n", {"DISPLAYKVM_SKIP_PREPUSH": "1"})
        self.assertEqual(skip.returncode, 0)
        self.assertFalse(log_file.exists())

        del40 = self._run_hook(root, stub_bin, f"refs/heads/old {ZERO40} refs/heads/old {OID40}\n")
        self.assertEqual(del40.returncode, 0)
        self.assertFalse(log_file.exists())

        del64 = self._run_hook(
            root,
            stub_bin,
            f"refs/heads/old1 {ZERO64} refs/heads/old1 {OID64}\nrefs/heads/old2 {ZERO64} refs/heads/old2 {OID64}",
        )
        self.assertEqual(del64.returncode, 0)
        self.assertFalse(log_file.exists())

    def test_negative_stdin_cases_must_run_local_check(self):
        cases = [
            ("empty_stdin", ""),
            ("truncated_3_fields", f"refs/heads/a {ZERO40} refs/heads/a\n"),
            ("extra_5th_field", f"refs/heads/a {ZERO40} refs/heads/a {OID40} extra\n"),
            ("delete_then_nonzero_no_trailing_nl", f"refs/heads/old {ZERO40} refs/heads/old {OID40}\nrefs/heads/main {OID40} refs/heads/main {ZERO40}"),
            ("bad_zero_len_39", f"refs/heads/old {'0' * 39} refs/heads/old {OID40}\n"),
        ]
        for label, payload in cases:
            with self.subTest(label=label):
                root, stub_bin, log_file = self._setup_prepush_fixture()
                res = self._run_hook(root, stub_bin, payload)
                self.assertEqual(res.returncode, 0, res.stderr)
                self.assertEqual(log_file.read_text(encoding="utf-8").strip(), "LOCAL_CHECK|--lint")

    def test_env_flags_exit_propagation_and_symlink_rejection(self):
        root, stub_bin, log_file = self._setup_prepush_fixture()
        payload = f"refs/heads/main {OID40} refs/heads/main {ZERO40}\n"

        res = self._run_hook(
            root,
            stub_bin,
            payload,
            {"DISPLAYKVM_PREPUSH_FULL": "1", "DISPLAYKVM_PREPUSH_OFFLINE": "1", "STUB_LOCAL_CHECK_RC": "7"},
        )
        self.assertEqual(res.returncode, 7)
        self.assertEqual(log_file.read_text(encoding="utf-8").strip(), "LOCAL_CHECK|--full --offline")

        # 软链拦截：将 local-check.sh 替换为符号链接，必须被 no_links 拒绝且不执行目标
        real_target = root.parent / "evil_check.sh"
        _write_executable(real_target, f'#!/usr/bin/env bash\necho "EVIL" >> "{log_file}"\n')
        (root / "build/ci/local-check.sh").unlink()
        (root / "build/ci/local-check.sh").symlink_to(real_target)
        log_file.unlink()

        sym = self._run_hook(root, stub_bin, payload)
        self.assertNotEqual(sym.returncode, 0)
        self.assertIn("符号链接", sym.stderr)
        self.assertFalse(log_file.exists())


if __name__ == "__main__":
    unittest.main()
