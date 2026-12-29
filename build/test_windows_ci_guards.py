#!/usr/bin/env python3
"""Windows CI 缓存隔离、脱敏失败日志上传与静态防退化单元测试。"""
import itertools
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time
import unittest

REPO_ROOT = Path(__file__).resolve().parent.parent
CI_TEST_YML = REPO_ROOT / ".github" / "workflows" / "ci-test.yml"
BUILD_YML = REPO_ROOT / ".github" / "workflows" / "build.yml"
ACTIONS_DIR = REPO_ROOT / ".github" / "actions"
WINDOWS_PS1 = REPO_ROOT / "build" / "ci" / "windows-native.ps1"

PINNED_UPLOAD_ARTIFACT = "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9"
REDACTED_ARTIFACT_PATH = "${{ runner.temp }}/displaykvm-windows-logs-redacted-*/*.redacted.log"
EXPECTED_GO_VERSION = "1.27.5"
EXPECTED_DISPLAYKVM_GO = "go1.27.5"

_NON_WINDOWS_OS_TAGS = frozenset({
    "aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos",
    "ios", "js", "linux", "nacl", "netbsd", "openbsd", "plan9", "solaris",
    "unix", "wasip1", "zos",
})
_SKIP_DIRS = frozenset({
    ".git", ".cache", ".omc", "out", "bin", "dist", "dist-licenses",
    "node_modules", "__pycache__", "third_party",
})

_RE_SID_PTR = re.compile(r"\*\s*syscall\.SID\b")
_RE_SID_STRING = re.compile(
    r"(?:\b[A-Za-z0-9_]*[Ss][Ii][Dd][A-Za-z0-9_]*|\.User\.Sid|\bowner)\s*\.\s*String\s*\("
)
_RE_GO_SLICE_ELEM_ADDR = re.compile(
    r"^\(\s*\*\s*[A-Za-z0-9_.*]+\s*\)\s*\(\s*unsafe\.Pointer\s*\(\s*&\s*[A-Za-z_][A-Za-z0-9_]*\s*\[[^\]]+\]\s*\)\s*\)$"
)
_BUILD_EXPR_OPS = frozenset({"&&", "||", "!", "(", ")"})
_RE_PEM_BEGIN = re.compile(r"(?i)-----\s*BEGIN [A-Z0-9 ]*PRIVATE KEY\s*-----")
_RE_PEM_END = re.compile(r"(?i)-----\s*END [A-Z0-9 ]*PRIVATE KEY\s*-----")
_RE_PEM_SINGLE = re.compile(
    r"(?i)-----\s*BEGIN [A-Z0-9 ]*PRIVATE KEY\s*-----.*-----\s*END [A-Z0-9 ]*PRIVATE KEY\s*-----"
)
_RE_UNSAFE_PTR_VAR = re.compile(
    r"\bvar\s+([A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s+unsafe\.Pointer\b"
)
_RE_UNSAFE_PTR_VAR_ASSIGN = re.compile(
    r"\bvar\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*unsafe\.Pointer\s*\("
)
_RE_UNSAFE_PTR_SHORT = re.compile(r"\b([A-Za-z_][A-Za-z0-9_]*)\s*:=\s*unsafe\.Pointer\s*\(")
_RE_VAR_BLOCK = re.compile(r"\bvar\s*\(([^)]*)\)")
_RE_VAR_BLOCK_UNSAFE_PTR = re.compile(
    r"(?m)^\s*([A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s+unsafe\.Pointer\b"
)
_RE_SYSCALL_OR_CALL = re.compile(r"\.(?:Call|Syscall\w*)\s*\(")


def _extract_cache_blocks(text: str, *, prefix: str = "go-desktop-", actions_dir: Path | None = None, _seen_actions: set[Path] | None = None, _source: str = "workflow") -> list[dict[str, object]]:
    """提取工作流（及递归展开引用的本地 ./.github/actions/* composite action）中匹配前缀的 actions/cache 步骤。"""
    lines = text.splitlines()
    blocks: list[dict[str, object]] = []
    seen = set(_seen_actions) if _seen_actions else set()
    i = 0
    while i < len(lines):
        line = lines[i]
        m_local = re.search(r"uses:\s*\./\.github/actions/([A-Za-z0-9._/-]+)", line)
        if m_local and actions_dir is not None:
            action_name = m_local.group(1)
            action_yml = (actions_dir / action_name / "action.yml").resolve()
            if not action_yml.is_file():
                raise AssertionError(f"引用的本地 composite action 不存在：{action_yml}")
            if action_yml in seen:
                raise AssertionError(f"检测到循环引用本地 composite action：{action_yml}")
            # 提取调用处 with.go-version（如有），核验调用方显式透传 ${{ env.GO_VERSION }}。
            step_indent = len(line) - len(line.lstrip(" "))
            passed_go_version = ""
            k = i + 1
            while k < len(lines):
                cur = lines[k]
                stripped = cur.strip()
                if stripped and (len(cur) - len(cur.lstrip(" "))) <= step_indent and stripped.startswith("- "):
                    break
                if stripped and (len(cur) - len(cur.lstrip(" "))) < step_indent:
                    break
                if stripped.startswith("go-version:"):
                    passed_go_version = stripped.split(":", 1)[1].strip()
                k += 1
            nested_seen = set(seen)
            nested_seen.add(action_yml)
            nested_blocks = _extract_cache_blocks(
                action_yml.read_text(encoding="utf-8"),
                prefix=prefix,
                actions_dir=actions_dir,
                _seen_actions=nested_seen,
                _source=f"action:{action_name}",
            )
            for blk in nested_blocks:
                blk["caller_go_version"] = passed_go_version
            blocks.extend(nested_blocks)
            i += 1
            continue
        if "uses: actions/cache@" not in line:
            i += 1
            continue
        step_indent = len(line) - len(line.lstrip(" "))
        key = ""
        restore_keys: list[str] = []
        j = i + 1
        in_restore = False
        restore_indent = -1
        while j < len(lines):
            cur = lines[j]
            stripped = cur.strip()
            if stripped and (len(cur) - len(cur.lstrip(" "))) <= step_indent and stripped.startswith("- "):
                break
            if stripped and (len(cur) - len(cur.lstrip(" "))) < step_indent:
                break
            indent = len(cur) - len(cur.lstrip(" "))
            if in_restore:
                if stripped and indent > restore_indent:
                    restore_keys.append(stripped)
                    j += 1
                    continue
                if stripped:
                    in_restore = False
            if stripped.startswith("key:"):
                key = stripped.split(":", 1)[1].strip()
            elif stripped.startswith("restore-keys:"):
                in_restore = True
                restore_indent = indent
            j += 1
        if key.startswith(prefix):
            blocks.append({"key": key, "restore_keys": restore_keys, "source": _source, "caller_go_version": ""})
        i = j
    return blocks


def _extract_step_by_name(text: str, step_name: str) -> str:
    """按精确 step name 提取整个 YAML step 文本块。"""
    lines = text.splitlines()
    marker = f"- name: {step_name}"
    for idx, line in enumerate(lines):
        if line.strip() != marker:
            continue
        indent = len(line) - len(line.lstrip(" "))
        end = idx + 1
        while end < len(lines):
            cur = lines[end]
            stripped = cur.strip()
            if stripped:
                cur_indent = len(cur) - len(cur.lstrip(" "))
                if cur_indent < indent or (cur_indent == indent and stripped.startswith("- ")):
                    break
            end += 1
        return "\n".join(lines[idx:end])
    raise AssertionError(f"未找到步骤：{step_name!r}")


def _apply_ps_redaction_rules(ps1_text: str, sample: str) -> str:
    """从 ConvertTo-RedactedDiagnosticLine 提取脱敏正则并在 Python 侧顺序执行。"""
    fn_start = ps1_text.index("function ConvertTo-RedactedDiagnosticLine {")
    fn_end = ps1_text.index("function Write-RedactedLogFile {", fn_start)
    fn_body = ps1_text[fn_start:fn_end]
    rules = re.findall(r"\[regex\]::Replace\(\$excerpt,\s*'((?:''|[^'])*)',\s*'((?:''|[^'])*)'\)", fn_body)
    if len(rules) < 11:
        raise AssertionError(f"期望至少 11 条脱敏正则，实际提取 {len(rules)} 条")
    out = sample
    for pat, rep in rules:
        pat_py = pat.replace("''", "'")
        rep_py = re.sub(r"\$(\d+)", r"\\\1", rep.replace("''", "'"))
        out = re.sub(pat_py, rep_py, out)
    return out


def _apply_ps_redaction_stream(ps1_text: str, lines: list[str]) -> list[str]:
    """按 Write-RedactedLogFile 的 PEM Fail-Closed 状态机与脱敏规则逐行仿真。"""
    out: list[str] = []
    in_pem = False
    for line in lines:
        if in_pem:
            if _RE_PEM_END.search(line):
                in_pem = False
            continue
        if _RE_PEM_BEGIN.search(line):
            out.append("<redacted-private-key>")
            if not _RE_PEM_SINGLE.search(line):
                in_pem = True
            continue
        out.append(_apply_ps_redaction_rules(ps1_text, line))
    return out


def _strip_go_comments_and_strings(src: str) -> str:
    """单趟 Go 词法扫描：跳过引号/反引号/字符字面量，并将注释与字面量内容替换为空格（保留换行以保行号）。"""
    out: list[str] = []
    n = len(src)
    i = 0
    while i < n:
        ch = src[i]
        nxt = src[i + 1] if i + 1 < n else ""
        if ch == "/" and nxt == "/":
            out.append("  ")
            i += 2
            while i < n and src[i] != "\n":
                out.append(" ")
                i += 1
            continue
        if ch == "/" and nxt == "*":
            out.append("  ")
            i += 2
            while i < n:
                if src[i] == "*" and i + 1 < n and src[i + 1] == "/":
                    out.append("  ")
                    i += 2
                    break
                out.append("\n" if src[i] == "\n" else " ")
                i += 1
            continue
        if ch == '"':
            out.append('"')
            i += 1
            while i < n:
                c = src[i]
                if c == "\\" and i + 1 < n:
                    out.append("  ")
                    i += 2
                    continue
                if c == '"':
                    out.append('"')
                    i += 1
                    break
                out.append("\n" if c == "\n" else " ")
                i += 1
            continue
        if ch == "`":
            out.append("`")
            i += 1
            while i < n:
                c = src[i]
                if c == "`":
                    out.append("`")
                    i += 1
                    break
                out.append("\n" if c == "\n" else " ")
                i += 1
            continue
        if ch == "'":
            out.append("'")
            i += 1
            while i < n:
                c = src[i]
                if c == "\\" and i + 1 < n:
                    out.append("  ")
                    i += 2
                    continue
                if c == "'":
                    out.append("'")
                    i += 1
                    break
                out.append("\n" if c == "\n" else " ")
                i += 1
            continue
        out.append(ch)
        i += 1
    return "".join(out)


def _eval_go_build_expr(expr: str) -> bool:
    """求值 //go:build 表达式在 windows=True、非 Windows OS/unix=False 下是否可满足。"""
    tokens = re.findall(r"&&|\|\||!|\(|\)|[A-Za-z0-9_.-]+", expr)
    if not tokens:
        return False

    def eval_with(env: dict[str, bool]) -> bool:
        pos = 0

        def parse_or() -> bool:
            nonlocal pos
            val = parse_and()
            while pos < len(tokens) and tokens[pos] == "||":
                pos += 1
                right = parse_and()
                val = val or right
            return val

        def parse_and() -> bool:
            nonlocal pos
            val = parse_unary()
            while pos < len(tokens) and tokens[pos] == "&&":
                pos += 1
                right = parse_unary()
                val = val and right
            return val

        def parse_unary() -> bool:
            nonlocal pos
            if pos < len(tokens) and tokens[pos] == "!":
                pos += 1
                return not parse_unary()
            if pos < len(tokens) and tokens[pos] == "(":
                pos += 1
                val = parse_or()
                if pos < len(tokens) and tokens[pos] == ")":
                    pos += 1
                return val
            if pos >= len(tokens):
                return False
            tok = tokens[pos]
            pos += 1
            if tok == "windows":
                return True
            if tok in _NON_WINDOWS_OS_TAGS:
                return False
            return env.get(tok, True)

        return parse_or()

    unknown = sorted({
        t for t in tokens
        if t not in _BUILD_EXPR_OPS and t != "windows" and t not in _NON_WINDOWS_OS_TAGS
    })
    if len(unknown) <= 4:
        return any(
            eval_with(dict(zip(unknown, vals)))
            for vals in itertools.product((False, True), repeat=len(unknown))
        )
    return eval_with({k: True for k in unknown}) or eval_with({k: False for k in unknown})


def _matches_windows_build_tag(src: str) -> bool:
    """检查文件 package 声明之前的 //go:build 指令是否匹配 windows。"""
    for line in src.splitlines():
        stripped = line.strip()
        if stripped.startswith("package "):
            break
        if stripped.startswith("//go:build "):
            return _eval_go_build_expr(stripped[len("//go:build "):])
    return False


def _collect_windows_go_files(root: Path) -> list[Path]:
    """收集仓库内所有 *_windows*.go、**/windows/*.go 及 //go:build 匹配 windows 的 .go 文件。"""
    matched: list[Path] = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in _SKIP_DIRS)
        cur_dir = Path(dirpath)
        in_windows_dir = "windows" in cur_dir.relative_to(root).parts
        for fname in sorted(filenames):
            if not fname.endswith(".go"):
                continue
            fpath = cur_dir / fname
            if "_windows" in fname or in_windows_dir:
                matched.append(fpath)
                continue
            head = fpath.read_text(encoding="utf-8", errors="replace")
            if _matches_windows_build_tag(head):
                matched.append(fpath)
    return matched


def _extract_first_call_arg(text: str, open_paren_idx: int) -> str:
    """从 '(' 索引提取函数调用首个实参（处理嵌套括号）。"""
    depth = 0
    i = open_paren_idx + 1
    n = len(text)
    while i < n:
        ch = text[i]
        if ch in "([{":
            depth += 1
        elif ch in ")]}":
            if depth == 0:
                return text[open_paren_idx + 1:i].strip()
            depth -= 1
        elif ch == "," and depth == 0:
            return text[open_paren_idx + 1:i].strip()
        i += 1
    return text[open_paren_idx + 1:].strip()


def _extract_call_args(text: str, open_paren_idx: int) -> str:
    """从 '(' 索引提取函数调用完整参数区文本（处理嵌套括号）。"""
    depth = 0
    i = open_paren_idx + 1
    n = len(text)
    while i < n:
        ch = text[i]
        if ch in "([{":
            depth += 1
        elif ch in ")]}":
            if depth == 0:
                return text[open_paren_idx + 1:i]
            depth -= 1
        i += 1
    return text[open_paren_idx + 1:]


def _collect_unsafe_pointer_vars(cleaned: str) -> set[str]:
    """收集去注释去字面量后的源码中声明为 unsafe.Pointer 的变量名。"""
    names: set[str] = set()
    for m in _RE_UNSAFE_PTR_VAR.finditer(cleaned):
        for name in m.group(1).split(","):
            names.add(name.strip())
    for m in _RE_UNSAFE_PTR_VAR_ASSIGN.finditer(cleaned):
        names.add(m.group(1))
    for m in _RE_UNSAFE_PTR_SHORT.finditer(cleaned):
        names.add(m.group(1))
    for block in _RE_VAR_BLOCK.finditer(cleaned):
        for m in _RE_VAR_BLOCK_UNSAFE_PTR.finditer(block.group(1)):
            for name in m.group(1).split(","):
                names.add(name.strip())
    return names


def _scan_windows_go_source(src: str) -> list[tuple[int, str]]:
    """扫描单份 Go 源码，返回 (行号, 违规说明) 列表。"""
    cleaned = _strip_go_comments_and_strings(src)
    violations: list[tuple[int, str]] = []
    for m in _RE_SID_PTR.finditer(cleaned):
        lineno = cleaned.count("\n", 0, m.start()) + 1
        violations.append((lineno, f"禁止使用 *syscall.SID: {m.group(0)}"))
    for m in _RE_SID_STRING.finditer(cleaned):
        lineno = cleaned.count("\n", 0, m.start()) + 1
        violations.append((lineno, f"禁止 SID .String() 误用: {m.group(0)}"))
    for m in re.finditer(r"\bunsafe\.Slice\s*\(", cleaned):
        first_arg = _extract_first_call_arg(cleaned, m.end() - 1)
        if not _RE_GO_SLICE_ELEM_ADDR.match(first_arg):
            lineno = cleaned.count("\n", 0, m.start()) + 1
            violations.append((lineno, f"禁止对原生堆指针使用 unsafe.Slice: {first_arg}"))
    if "syscall" in src or "unsafe" in src:
        unsafe_vars = _collect_unsafe_pointer_vars(cleaned)
        if unsafe_vars:
            addr_re = re.compile(
                r"&\s*(?:" + "|".join(re.escape(v) for v in sorted(unsafe_vars)) + r")\b(?!\s*[.\[])"
            )
            for m in _RE_SYSCALL_OR_CALL.finditer(cleaned):
                args_text = _extract_call_args(cleaned, m.end() - 1)
                hit = addr_re.search(args_text)
                if hit:
                    lineno = cleaned.count("\n", 0, m.start()) + 1
                    violations.append((lineno, f"禁止将 unsafe.Pointer 变量地址传入 syscall 出参: {hit.group(0)}"))
    return violations


class CiCacheAndArtifactContractTests(unittest.TestCase):
    def test_all_go_desktop_and_core_caches_include_go_version(self):
        ci_text = CI_TEST_YML.read_text(encoding="utf-8")
        build_text = BUILD_YML.read_text(encoding="utf-8")
        for label, wf_text in (("ci-test.yml", ci_text), ("build.yml", build_text)):
            self.assertIn(f"GO_VERSION: '{EXPECTED_GO_VERSION}'", wf_text, label)
            self.assertIn(f"DISPLAYKVM_GO_VERSION: '{EXPECTED_DISPLAYKVM_GO}'", wf_text, label)

        ci_caches = _extract_cache_blocks(ci_text, prefix="go-desktop-", actions_dir=ACTIONS_DIR)
        build_caches = _extract_cache_blocks(build_text, prefix="go-desktop-", actions_dir=ACTIONS_DIR)
        self.assertEqual(len(ci_caches), 2, f"ci-test.yml 期望 2 处 go-desktop cache（含 windows-arm64），实际 {len(ci_caches)}")
        self.assertEqual(len(build_caches), 6, f"build.yml 期望 6 处 go-desktop cache，实际 {len(build_caches)}")
        for idx, block in enumerate(ci_caches + build_caches, 1):
            key = str(block["key"])
            rkeys = list(block["restore_keys"])
            src = str(block["source"])
            if src == "action:setup-go-desktop":
                expected_token = "go${{ inputs.go-version }}"
                self.assertEqual(
                    block["caller_go_version"],
                    "${{ env.GO_VERSION }}",
                    f"第 {idx} 处 setup-go-desktop 调用必须显式传入 go-version: ${{{{ env.GO_VERSION }}}}，实际：{block['caller_go_version']!r}",
                )
            else:
                expected_token = "go${{ env.GO_VERSION }}"
            self.assertIn(expected_token, key, f"第 {idx} 处 cache key 缺少 Go 版本隔离（{expected_token}）：{key}")
            self.assertTrue(rkeys, f"第 {idx} 处 cache 缺少 restore-keys")
            for rk in rkeys:
                self.assertIn(expected_token, rk, f"第 {idx} 处 restore-keys 缺少 Go 版本隔离（{expected_token}）：{rk}")

        # 核验 core-cross 与 core-darwin-arm64 的 go-core-* 缓存同样按 Go 版本隔离。
        core_caches = _extract_cache_blocks(build_text, prefix="go-core-", actions_dir=ACTIONS_DIR)
        self.assertEqual(len(core_caches), 2, f"build.yml 期望 2 处 go-core cache，实际 {len(core_caches)}")
        for idx, block in enumerate(core_caches, 1):
            key = str(block["key"])
            rkeys = list(block["restore_keys"])
            self.assertIn("go${{ env.GO_VERSION }}", key, f"第 {idx} 处 go-core cache key 缺少 Go 版本隔离：{key}")
            self.assertTrue(rkeys, f"第 {idx} 处 go-core cache 缺少 restore-keys")
            for rk in rkeys:
                self.assertIn("go${{ env.GO_VERSION }}", rk, f"第 {idx} 处 go-core restore-keys 缺少 Go 版本隔离：{rk}")

        # 核验 linux-tools 缓存强绑定宿主机预计算 hash 且禁用 restore-keys。
        linux_tools_caches = _extract_cache_blocks(build_text, prefix="linux-tools-", actions_dir=ACTIONS_DIR)
        self.assertEqual(len(linux_tools_caches), 1, f"build.yml 期望 1 处 linux-tools cache，实际 {len(linux_tools_caches)}")
        self.assertIn("needs.prepare.outputs.linux_tools_hash", str(linux_tools_caches[0]["key"]))
        self.assertEqual(linux_tools_caches[0]["restore_keys"], [], "linux-tools 缓存严禁配置 restore-keys")

    def test_windows_failure_log_upload_steps_and_permissions(self):
        ci_text = CI_TEST_YML.read_text(encoding="utf-8")
        build_text = BUILD_YML.read_text(encoding="utf-8")

        self.assertIn("permissions:\n  contents: read", ci_text)
        self.assertNotIn("contents: write", ci_text)
        self.assertIn("permissions:\n  contents: read", build_text)
        self.assertEqual(build_text.count("contents: write"), 1, "build.yml 仅允许 release job 具备 contents: write")

        for label, wf_text in (("ci-test.yml", ci_text), ("build.yml", build_text)):
            self.assertNotIn("displaykvm-windows-tests-", wf_text, f"{label} 严禁上传未脱敏原始日志目录")

        ci_step = _extract_step_by_name(ci_text, "上传 Windows 测试失败日志")
        self.assertIn("if: ${{ failure() && matrix.platform == 'windows' }}", ci_step)
        self.assertIn(f"uses: {PINNED_UPLOAD_ARTIFACT}", ci_step)
        self.assertIn("name: windows-test-logs-${{ matrix.arch }}", ci_step)
        self.assertIn(f"path: {REDACTED_ARTIFACT_PATH}", ci_step)
        self.assertIn("if-no-files-found: ignore", ci_step)
        self.assertIn("retention-days: 7", ci_step)

        ci_arm_step = _extract_step_by_name(ci_text, "上传 Windows ARM64 测试失败日志")
        self.assertIn("if: failure()", ci_arm_step)
        self.assertIn(f"uses: {PINNED_UPLOAD_ARTIFACT}", ci_arm_step)
        self.assertIn("name: windows-test-logs-arm64", ci_arm_step)
        self.assertIn(f"path: {REDACTED_ARTIFACT_PATH}", ci_arm_step)
        self.assertIn("if-no-files-found: ignore", ci_arm_step)
        self.assertIn("retention-days: 7", ci_arm_step)

        build_step = _extract_step_by_name(build_text, "保留 Windows 原生测试失败日志")
        self.assertIn("if: failure()", build_step)
        self.assertIn(f"uses: {PINNED_UPLOAD_ARTIFACT}", build_step)
        self.assertIn(f"path: {REDACTED_ARTIFACT_PATH}", build_step)
        self.assertIn("if-no-files-found: ignore", build_step)
        self.assertIn("retention-days: 7", build_step)
        m_name = re.search(r"^\s+name:\s*(.+?)\s*$", build_step, re.MULTILINE)
        self.assertIsNotNone(m_name, "build.yml Windows 上传步缺少 artifact name")
        artifact_name = m_name.group(1)
        self.assertEqual(artifact_name, "windows-native-failure-${{ matrix.arch }}")
        self.assertFalse(artifact_name.startswith("candidate-"), artifact_name)
        self.assertFalse(artifact_name.startswith("linux-tools-"), artifact_name)


class WindowsNativeRedactionAndLoggingTests(unittest.TestCase):
    def test_ps1_static_contract_and_python_redaction_equivalence(self):
        raw = WINDOWS_PS1.read_bytes()
        self.assertEqual(raw[:3], b"\xef\xbb\xbf", "windows-native.ps1 必须保留 UTF-8 BOM")
        text = raw.decode("utf-8-sig")

        for marker in (
            "param(", "if ($MyInvocation.InvocationName -ne '.') {",
            "function ConvertTo-RedactedDiagnosticLine {", "function Write-RedactedLogFile {",
            "[IO.File]::ReadLines(", "[IO.StreamWriter]::new(", "displaykvm-windows-logs-redacted-",
        ):
            self.assertIn(marker, text)
        self.assertLess(
            text.index("$redactedRoot = Join-Path $RunnerTemp"),
            text.index("$env:TEMP = $testTempRoot"),
            "$redactedRoot 必须在改写 $env:TEMP 之前基于 $RunnerTemp 构造",
        )
        finally_body = text[text.index("  } finally {"):]
        self.assertLess(
            finally_body.index("Write-RedactedLogFile"),
            finally_body.index("[IO.Directory]::Delete($testTempRoot"),
            "finally 块中脱敏日志落盘必须在清理 $testTempRoot 之前执行",
        )
        for step_name in ("'root'", "'root-vet'", "'desktop'", "'desktop-vet'"):
            self.assertIn(step_name, finally_body)

        # 校验 Write-RedactedLogFile 软链防护、原子写与 PEM 状态机合约（两处行循环均覆盖）。
        ann_body = text[text.index("function Write-TestFailureAnnotation {"):text.index("function ConvertTo-RedactedDiagnosticLine {")]
        log_fn_body = text[text.index("function Write-RedactedLogFile {"):text.index("\n$stepPhase = 'toolchain'")]
        self.assertIn("$inPemPrivateKey", ann_body)
        self.assertIn("<redacted-private-key>", ann_body)
        for marker in (
            "ReparsePoint", ".tmp.$PID",
            "Move-Item -LiteralPath $tmpPath -Destination $DestinationPath -Force",
            "Remove-Item -LiteralPath $tmpPath", "$inPemPrivateKey",
        ):
            self.assertIn(marker, log_fn_body)

    def test_python_redaction_rules_and_pem_fail_closed(self):
        text = WINDOWS_PS1.read_bytes().decode("utf-8-sig")
        cases = [
            ("D:/a/repo/foo.go:179: fail", "<redacted-path>/foo.go:179: fail"),
            (r"open C:\dir.go\secret\cfg.json denied", "open <redacted-path> denied"),
            (r"C:\Users\alice\a.go:10 vs D:/work/b.go:20", "<redacted-path>/a.go:10 vs <redacted-path>/b.go:20"),
            (r"\\srv\share\pkg\x.go:8 and \\srv\dir.go\secret\k.json", "<redacted-path>/x.go:8 and <redacted-path>"),
            ("sid1=S-1-0x000102030405 sid2=S-1-5-21-12345-67890-1001", "sid1=<redacted-sid> sid2=<redacted-sid>"),
            ("Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.abc.def", "Authorization: Bearer <redacted>"),
            ("Authorization: Bearer <redacted>", "Authorization: Bearer <redacted>"),
            ("Authorization: Basic dXNlcjpwYXNz", "Authorization: <redacted>"),
            ("{authorization: Basic dXNlcjpwYXNz}", "{authorization: <redacted>}"),
            ("header token=secret123 cookie: sess=xyz", "header token=<redacted> cookie:<redacted>"),
            ("GITHUB_TOKEN=<redacted>", "GITHUB_TOKEN=<redacted>"),
            ("GITHUB_TOKEN=abc123 ACTIONS_RUNTIME_TOKEN=xyz access_token=foo client_secret=bar api_key=baz",
             "GITHUB_TOKEN=<redacted> ACTIONS_RUNTIME_TOKEN=<redacted> access_token=<redacted> client_secret=<redacted> api_key=<redacted>"),
            ('{"token": "secret123", "client_secret": "s3cr3t"}', '{"token":<redacted>, "client_secret":<redacted>}'),
            ("{'client_secret': 'xyz'}", "{'client_secret':<redacted>}"),
            ("https://alice:s3cr3t@example.com/repo.git", "https://<redacted>@example.com/repo.git"),
            ("https://user:pa:ss@host/repo.git", "https://<redacted>@host/repo.git"),
            ("git+ssh://u:p@host/r.git", "git+ssh://<redacted>@host/r.git"),
            ("https://example.com:8443/path", "https://example.com:8443/path"),
            ("leaked ghp_1234567890abcdefghij123456", "leaked <redacted-token>"),
            ("pat github_pat_11AAAAAA_0123456789abcdef done", "pat <redacted-token> done"),
        ]
        for raw_line, expected in cases:
            self.assertEqual(_apply_ps_redaction_rules(text, raw_line), expected, raw_line)

        for payload in ("a" * 16384, "https://" + ":" * 16370, "https://" + "a:" * 8180):
            t0 = time.monotonic()
            _apply_ps_redaction_rules(text, payload)
            elapsed = time.monotonic() - t0
            self.assertLess(elapsed, 0.5, f"脱敏正则疑似 ReDoS（耗时 {elapsed:.3f}s）")

        closed_pem = _apply_ps_redaction_stream(text, [
            "before", "-----BEGIN RSA PRIVATE KEY-----", "SECRET_BODY_LINE_1", "SECRET_BODY_LINE_2",
            "-----END RSA PRIVATE KEY-----", "after",
        ])
        self.assertEqual(closed_pem, ["before", "<redacted-private-key>", "after"])
        unclosed_pem = _apply_ps_redaction_stream(text, [
            "before", "-----BEGIN EC PRIVATE KEY-----", "UNCLOSED_SECRET_1", "UNCLOSED_SECRET_2",
        ])
        self.assertEqual(unclosed_pem, ["before", "<redacted-private-key>"])
        single_line_pem = _apply_ps_redaction_stream(text, [
            "before", "-----BEGIN PRIVATE KEY-----INLINE_SECRET-----END PRIVATE KEY-----", "after",
        ])
        self.assertEqual(single_line_pem, ["before", "<redacted-private-key>", "after"])

    def _require_pwsh_or_skip(self) -> str:
        pwsh = shutil.which("pwsh")
        if not pwsh:
            if os.environ.get("GITHUB_ACTIONS") == "true":
                self.fail("GitHub Actions 环境缺少 pwsh，禁止静默跳过 windows-native.ps1 实测")
            self.skipTest("本地环境未安装 pwsh，跳过真实点源实测（已由静态合约与正则等价测试覆盖）")
        return pwsh

    def test_ps1_dot_source_real_pwsh_redaction_and_streaming(self):
        pwsh = self._require_pwsh_or_skip()
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            src_log = tmp / "root.log"
            dst_log = tmp / "root.redacted.log"
            sample_lines = [
                "D:/a/repo/foo.go:179: boom",
                r"open C:\dir.go\secret\cfg.json denied",
                "sid hex S-1-0x000102030405 dec S-1-5-21-12345-67890-1001",
                "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.tok.val",
                "GITHUB_TOKEN=abc123 ACTIONS_RUNTIME_TOKEN=xyz access_token=foo client_secret=bar",
                '{"token": "secret123", "client_secret": "s3cr3t"}',
                "https://alice:s3cr3t@example.com/repo.git",
                "ghp_1234567890abcdefghij123456 and github_pat_11AAAAAA_0123456789abcdef",
                "-----BEGIN RSA PRIVATE KEY-----",
                "PEM_CLOSED_SECRET_LINE",
                "-----END RSA PRIVATE KEY-----",
                "after-closed-pem",
                "-----BEGIN PRIVATE KEY-----",
                "PEM_UNCLOSED_EOF_SECRET_LINE",
            ]
            src_log.write_text("\n".join(sample_lines) + "\n", encoding="utf-8")

            ps_cmd = (
                "Set-StrictMode -Version Latest\n"
                "$ErrorActionPreference = 'Stop'\n"
                f". '{str(WINDOWS_PS1).replace(chr(39), chr(39) * 2)}' -BuildArch amd64\n"
                f"Write-RedactedLogFile -SourcePath '{str(src_log).replace(chr(39), chr(39) * 2)}' "
                f"-DestinationPath '{str(dst_log).replace(chr(39), chr(39) * 2)}' "
                "-Step 'root' -Arch 'amd64' -ExitCode 1\n"
                f"Write-TestFailureAnnotation -Phase 'root' -LogPath '{str(src_log).replace(chr(39), chr(39) * 2)}' -TestExitCode 1\n"
            )
            proc = subprocess.run([pwsh, "-NoProfile", "-Command", ps_cmd], capture_output=True, text=True, encoding="utf-8", check=False)
            self.assertEqual(proc.returncode, 0, f"pwsh 点源实测失败: stderr={proc.stderr}")
            self.assertEqual(list(tmp.glob("*.tmp.*")), [], "原子写入成功后不得遗留 .tmp.* 文件")
            out_lines = dst_log.read_text(encoding="utf-8").splitlines()
            self.assertEqual(out_lines, [
                "# step=root arch=amd64 exit_code=1",
                "<redacted-path>/foo.go:179: boom",
                "open <redacted-path> denied",
                "sid hex <redacted-sid> dec <redacted-sid>",
                "Authorization: Bearer <redacted>",
                "GITHUB_TOKEN=<redacted> ACTIONS_RUNTIME_TOKEN=<redacted> access_token=<redacted> client_secret=<redacted>",
                '{"token":<redacted>, "client_secret":<redacted>}',
                "https://<redacted>@example.com/repo.git",
                "<redacted-token> and <redacted-token>",
                "<redacted-private-key>",
                "after-closed-pem",
                "<redacted-private-key>",
            ])
            for leaked in ("PEM_CLOSED_SECRET_LINE", "PEM_UNCLOSED_EOF_SECRET_LINE", "s3cr3t", "abc123", "ghp_123456"):
                self.assertNotIn(leaked, proc.stdout)

    def test_ps1_dot_source_real_pwsh_rejects_symlinks(self):
        pwsh = self._require_pwsh_or_skip()
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            real_src = tmp / "real.log"
            real_src.write_text("ok\n", encoding="utf-8")
            link_src = tmp / "link.log"
            real_dir = tmp / "real_dir"
            real_dir.mkdir()
            link_dir = tmp / "link_dir"
            real_dst = tmp / "real_dst.redacted.log"
            real_dst.write_text("keep\n", encoding="utf-8")
            link_dst = tmp / "link_dst.redacted.log"
            try:
                os.symlink(real_src, link_src)
                os.symlink(real_dir, link_dir, target_is_directory=True)
                os.symlink(real_dst, link_dst)
            except OSError as exc:
                self.skipTest(f"当前环境无符号链接创建权限：{exc}")

            for label, src_p, dst_p, expect_absent in (
                ("symlink-source", link_src, tmp / "out1.redacted.log", True),
                ("symlink-dest-dir", real_src, link_dir / "out2.redacted.log", True),
                ("symlink-dest-file", real_src, link_dst, False),
            ):
                ps_cmd = (
                    "Set-StrictMode -Version Latest\n"
                    "$ErrorActionPreference = 'Stop'\n"
                    f". '{str(WINDOWS_PS1).replace(chr(39), chr(39) * 2)}' -BuildArch amd64\n"
                    f"Write-RedactedLogFile -SourcePath '{str(src_p).replace(chr(39), chr(39) * 2)}' "
                    f"-DestinationPath '{str(dst_p).replace(chr(39), chr(39) * 2)}' "
                    "-Step 'root' -Arch 'amd64' -ExitCode 1\n"
                )
                proc = subprocess.run([pwsh, "-NoProfile", "-Command", ps_cmd], capture_output=True, text=True, encoding="utf-8", check=False)
                self.assertNotEqual(proc.returncode, 0, f"{label} 必须拒绝软链，实际成功")
                if expect_absent:
                    self.assertFalse(dst_p.exists(), f"{label} 拒绝后不得生成目标文件")
                else:
                    self.assertEqual(real_dst.read_text(encoding="utf-8"), "keep\n", f"{label} 拒绝后不得覆盖软链目标")


class WindowsGoStaticRegressionGuardTests(unittest.TestCase):
    def test_lexer_and_regression_scanner_fixtures(self):
        # 1) 注释、双引号字符串与跨行反引号字符串中的伪命中必须放行；Go 堆切片元素视图 unsafe.Slice 放行。
        clean_src = (
            "package winsec\n"
            "// *syscall.SID owner.String() unsafe.Slice((*byte)(dacl), 8)\n"
            "/* block comment:\n"
            "   var s *syscall.SID\n"
            "   _ = entrySID.String()\n"
            "*/\n"
            'const msg = "/* not comment */ *syscall.SID sid.String() unsafe.Slice((*byte)(p), 4)"\n'
            'const esc = "quote \\" // still string *syscall.SID"\n'
            "const raw = `raw // *syscall.SID\n"
            "unsafe.Slice((*byte)(ptr), 8)\n"
            "copySID.String()`\n"
            "func ok(buf []byte, n int) []uint16 {\n"
            "    return unsafe.Slice((*uint16)(unsafe.Pointer(&buf[4])), n)\n"
            "}\n"
        )
        self.assertEqual(_scan_windows_go_source(clean_src), [])

        # 2) 双引号内含 // 或 /* 之后同行的真实违规必须被捕获（防朴素注释剥离被绕过）。
        tricky_bad = (
            'package p\n'
            'const s = "https://example.com/*" ; var x *syscall.SID\n'
            'func f(copySID any, dacl unsafe.Pointer) {\n'
            '    _ = copySID.String()\n'
            '    _ = unsafe.Slice((*byte)(dacl), 8)\n'
            '}\n'
        )
        hits = _scan_windows_go_source(tricky_bad)
        self.assertEqual([ln for ln, _ in hits], [2, 4, 5], hits)

        # 3) //go:build 表达式求值正反样本（含 !unix 与 windows && !cgo）。
        self.assertTrue(_matches_windows_build_tag("//go:build windows\npackage p\n"))
        self.assertTrue(_matches_windows_build_tag("//go:build windows && amd64\npackage p\n"))
        self.assertTrue(_matches_windows_build_tag("//go:build windows && !cgo\npackage p\n"))
        self.assertTrue(_matches_windows_build_tag("//go:build !unix\npackage p\n"))
        self.assertTrue(_matches_windows_build_tag("//go:build linux || windows\npackage p\n"))
        self.assertFalse(_matches_windows_build_tag("//go:build !windows\npackage p\n"))
        self.assertFalse(_matches_windows_build_tag("//go:build linux || darwin\npackage p\n"))
        self.assertFalse(_matches_windows_build_tag("//go:build !darwin && !linux && !windows\npackage p\n"))
        self.assertFalse(_matches_windows_build_tag("package p\n//go:build windows\n"))

        # 4) &unsafePtrVar 传入 .Call/.Syscall 出参的正反向拦截。
        safe_ptr_src = (
            'package winsec\nimport ("syscall"; "unsafe")\n'
            "func ok(p *syscall.LazyProc, fn uintptr) {\n"
            "    var out uintptr\n"
            "    _, _, _ = p.Call(uintptr(unsafe.Pointer(&out)))\n"
            "    var inPtr unsafe.Pointer\n"
            "    _, _, _ = syscall.SyscallN(fn, uintptr(inPtr))\n"
            "}\n"
        )
        self.assertEqual(_scan_windows_go_source(safe_ptr_src), [])

        bad_ptr_src = (
            'package winsec\nimport ("syscall"; "unsafe")\n'
            "func bad(p *syscall.LazyProc, fn uintptr) {\n"
            "    var out unsafe.Pointer\n"
            "    _, _, _ = p.Call(uintptr(unsafe.Pointer(&out)))\n"
            "    var (\n"
            "        raw unsafe.Pointer\n"
            "    )\n"
            "    _, _, _ = syscall.SyscallN(fn, uintptr(unsafe.Pointer(&raw)))\n"
            "}\n"
        )
        ptr_hits = _scan_windows_go_source(bad_ptr_src)
        self.assertEqual([ln for ln, _ in ptr_hits], [5, 9], ptr_hits)

    def test_repo_windows_go_files_have_no_regressions(self):
        targets = _collect_windows_go_files(REPO_ROOT)
        rels = {p.relative_to(REPO_ROOT).as_posix() for p in targets}
        for must_include in (
            "internal/winsec/winsec_windows.go",
            "internal/backend/windows/adl_abi.go",
            "internal/events/windows/notify_windows.go",
            "desktop/app/host/daemon_windows.go",
        ):
            self.assertIn(must_include, rels, f"静态扫描未覆盖 {must_include}")

        all_violations: list[str] = []
        for fpath in targets:
            src = fpath.read_text(encoding="utf-8")
            for lineno, reason in _scan_windows_go_source(src):
                all_violations.append(f"{fpath.relative_to(REPO_ROOT).as_posix()}:{lineno}: {reason}")
        self.assertEqual(all_violations, [], "检测到 Windows 静态防退化违规：\n" + "\n".join(all_violations))


if __name__ == "__main__":
    unittest.main()
