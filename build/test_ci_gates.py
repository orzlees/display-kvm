#!/usr/bin/env python3
"""CI 根治与本地门禁单元测试（覆盖 ci-test.yml、local-check.sh 与 .githooks/pre-push）。"""
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import tempfile
import unittest

REPO_ROOT = Path(__file__).resolve().parent.parent
CI_WORKFLOW_PATH = REPO_ROOT / ".github" / "workflows" / "ci-test.yml"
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
    def test_script_permissions_lf_and_zero_mktemp(self):
        for script_path in (LOCAL_CHECK_PATH, PRE_PUSH_PATH):
            mode = stat.S_IMODE(script_path.stat().st_mode)
            self.assertEqual(mode, 0o755, f"{script_path} 权限必须为 0755，实际为 {oct(mode)}")
            raw = script_path.read_bytes()
            self.assertNotIn(b"\r", raw, f"{script_path} 禁止包含 CRLF")
        self.assertNotIn(b"\r", CI_WORKFLOW_PATH.read_bytes(), "ci-test.yml 禁止包含 CRLF")
        local_check_text = LOCAL_CHECK_PATH.read_text(encoding="utf-8")
        self.assertNotIn("mktemp", local_check_text, "local-check.sh 必须零 mktemp")

    def test_ci_workflow_contract(self):
        text = CI_WORKFLOW_PATH.read_text(encoding="utf-8")
        self.assertIn("permissions:\n  contents: read", text)
        self.assertEqual(text.count("'.githooks/**'"), 2)
        self.assertEqual(text.count("'.gitattributes'"), 2)
        self.assertEqual(text.count("golangci/golangci-lint-action@ba0d7d2ec06a0ea1cb5fa41b2e4a3ab91d21278a"), 2)
        self.assertIn("timeout-minutes: 30", text)
        self.assertEqual(text.count("timeout-minutes: 15"), 2)
        for step_id in ("lint-root", "lint-desktop", "cross-vet", "lint-summary"):
            self.assertIn(f"id: {step_id}", text)
        self.assertEqual(text.count("continue-on-error: true"), 3)
        self.assertIn("if: ${{ !cancelled() }}", text)
        self.assertIn("steps.lint-root.outcome", text)
        self.assertIn("steps.lint-desktop.outcome", text)
        self.assertIn("steps.cross-vet.outcome", text)
        self.assertNotIn(".conclusion", text)
        self.assertIn(
            "PYTHONDONTWRITEBYTECODE=1 python3 -m unittest build/linux/test_bundle.py build/test_ci_artifacts.py build/test_ci_gates.py build/test_windows_ci_guards.py",
            text,
        )


@unittest.skipIf(os.name == "nt", "Unix bash 工作流片段实跑仅在 Unix 执行")
class CiWorkflowExecutionTests(_GateFixtureMixin, unittest.TestCase):
    def test_cross_vet_runs_all_8_targets_even_when_first_fails(self):
        script = _extract_step_run_script(CI_WORKFLOW_PATH.read_text(encoding="utf-8"), "cross-vet")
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
        script = _extract_step_run_script(CI_WORKFLOW_PATH.read_text(encoding="utf-8"), "lint-summary")
        tmp = self._make_tmp()
        stub_bin = tmp / "bin"
        stub_bin.mkdir()

        # 1) 全成功且 GITHUB_STEP_SUMMARY 为空 -> 安全退出 0
        ok = subprocess.run(
            ["bash", "-eo", "pipefail", "-c", script],
            env=self._clean_env(stub_bin, {
                "LINT_ROOT": "success",
                "LINT_DESKTOP": "success",
                "CROSS_VET": "success",
                "GITHUB_STEP_SUMMARY": "",
            }),
            capture_output=True,
            text=True,
        )
        self.assertEqual(ok.returncode, 0, ok.stderr)

        # 2) skipped + failure + 非空 GITHUB_STEP_SUMMARY -> 写汇总且报错退出非 0
        summary_file = tmp / "summary.md"
        fail = subprocess.run(
            ["bash", "-eo", "pipefail", "-c", script],
            env=self._clean_env(stub_bin, {
                "LINT_ROOT": "skipped",
                "LINT_DESKTOP": "failure",
                "CROSS_VET": "success",
                "GITHUB_STEP_SUMMARY": str(summary_file),
            }),
            capture_output=True,
            text=True,
        )
        self.assertNotEqual(fail.returncode, 0)
        self.assertIn("::error::go-lint step did not succeed: lint-root (outcome=skipped)", fail.stdout)
        self.assertIn("::error::go-lint step did not succeed: lint-desktop (outcome=failure)", fail.stdout)
        summary_text = summary_file.read_text(encoding="utf-8")
        self.assertIn("| lint-root | skipped |", summary_text)
        self.assertIn("| lint-desktop | failure |", summary_text)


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
        orig_wf = CI_WORKFLOW_PATH.read_text(encoding="utf-8")

        ok = self._run_local_check(root, stub_bin, ["--lint"], base_env)
        self.assertEqual(ok.returncode, 0, ok.stdout + ok.stderr)
        gl_logs = [l for l in log_file.read_text(encoding="utf-8").splitlines() if l.startswith("GL|")]
        self.assertEqual(len(gl_logs), 2, "Linux 宿主仅跑 2 项宿主 golangci-lint，不重复跑 -linux")
        self.assertTrue(all(f"BIN={custom_gobin / 'golangci-lint'}" in l for l in gl_logs))

        def replace_second(src: str, old: str, new: str) -> str:
            first = src.index(old) + len(old)
            second = src.index(old, first)
            return src[:second] + new + src[second + len(old) :]

        for label, bad_wf, expected_err in (
            ("version_mismatch", orig_wf.replace("version: v2.15.0", "version: v2.14.0", 1), "version 不一致"),
            ("second_empty_quotes", replace_second(orig_wf, "version: v2.15.0", 'version: ""'), "空的 golangci-lint version"),
            ("second_bare_version", replace_second(orig_wf, "version: v2.15.0", "version:"), "空的 golangci-lint version"),
            ("go_version_comment_only", re.sub(r"GO_VERSION:.*", "GO_VERSION: # comment", orig_wf, count=1), "解析 GO_VERSION"),
        ):
            with self.subTest(workflow_case=label):
                (root / ".github/workflows/ci-test.yml").write_text(bad_wf, encoding="utf-8", newline="\n")
                res = self._run_local_check(root, stub_bin, ["--lint"], base_env)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn(expected_err, res.stderr)

        # 通配符防展开：工作目录含 v2.a/v2.b 时 version: v2.* 不得发生 glob 展开误判
        glob_dir = root.parent / "glob_cwd"
        glob_dir.mkdir()
        (glob_dir / "v2.a").write_text("", encoding="utf-8")
        (glob_dir / "v2.b").write_text("", encoding="utf-8")
        (root / ".github/workflows/ci-test.yml").write_text(
            orig_wf.replace("version: v2.15.0", "version: v2.*"), encoding="utf-8", newline="\n"
        )
        glob_res = self._run_local_check(root, stub_bin, ["--lint"], base_env, cwd=glob_dir)
        self.assertEqual(glob_res.returncode, 0, glob_res.stdout + glob_res.stderr)

        (root / ".github/workflows/ci-test.yml").write_text(orig_wf, encoding="utf-8", newline="\n")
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
