"""发布清单（release-manifest.json）生成、签验与发布前严格校验单向模块。"""
import base64
import binascii
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys

HEX64_RE = re.compile(r"^[0-9a-f]{64}$")
COMMIT40_RE = re.compile(r"^[0-9a-f]{40}$")
GH_REPO_RE = re.compile(r"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$")
KEY_ID_RE = re.compile(r"^[a-z0-9][a-z0-9._-]{0,31}$")
UTC_RFC3339_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]00:00)$")
ASCII_DIGITS_RE = re.compile(r"^[0-9]+$")
VERSION_IDENT_RE = re.compile(r"^[0-9A-Za-z-]+$")
MAX_UINT64 = (1 << 64) - 1

DEFAULT_RELEASE_REPO = "orzlees/display-kvm"
DEFAULT_KEY_ID = "prod-2026-01"
DEFAULT_MIN_UPDATER_VERSION = "0.0.0"
RELEASE_MANIFEST_NAME = "release-manifest.json"
RELEASE_MANIFEST_SIG_NAME = "release-manifest.json.sig"
RELEASE_MANIFEST_MAX_BYTES = 256 * 1024
RELEASE_MANIFEST_SIG_MAX_BYTES = 4 * 1024
SIGNING_PRIVATE_KEY_ENV = "DISPLAYKVM_UPDATE_SIGNING_PRIVATE_KEY"

MANIFEST_FIELDS = frozenset({
    "schema_version",
    "repo",
    "version",
    "commit",
    "published_at",
    "min_updater_version",
    "assets",
})
ASSET_FIELDS = frozenset({"name", "size", "sha256"})
SIG_FIELDS = frozenset({"schema_version", "key_id", "algorithm", "signature"})


def _is_exact_int(value, target):
    """严格判定整数等于 target，拦截 Python bool（True == 1）。"""
    return not isinstance(value, bool) and isinstance(value, int) and value == target


def _is_valid_version(value):
    """精确对齐 Go internal/update.ParseVersion：
    [vV]?<major>.<minor>.<patch>[-<prerelease>][+<buildmeta>]，
    核心 3 段及预发布纯数字段均为 ASCII 非负 uint64，拒绝空白、控制字符、空段及非法字符。
    """
    if not isinstance(value, str) or not value:
        return False
    if any(ord(ch) <= 0x20 or ord(ch) == 0x7F for ch in value):
        return False
    s = value[1:] if value[0] in ("v", "V") else value
    if "+" in s:
        s, build_meta = s.split("+", 1)
        if not build_meta:
            return False
        if any(not seg or not VERSION_IDENT_RE.fullmatch(seg) for seg in build_meta.split(".")):
            return False
    pre_raw = None
    if "-" in s:
        s, pre_raw = s.split("-", 1)
    parts = s.split(".")
    if len(parts) != 3:
        return False
    for seg in parts:
        if not ASCII_DIGITS_RE.fullmatch(seg) or int(seg) > MAX_UINT64:
            return False
    if pre_raw is not None:
        if not pre_raw:
            return False
        for seg in pre_raw.split("."):
            if not seg or not VERSION_IDENT_RE.fullmatch(seg):
                return False
            if ASCII_DIGITS_RE.fullmatch(seg) and int(seg) > MAX_UINT64:
                return False
    return True


is_valid_version = _is_valid_version


def _is_valid_utc_rfc3339(value):
    if not isinstance(value, str) or not UTC_RFC3339_RE.fullmatch(value):
        return False
    norm = value[:-1] + "+00:00" if value.endswith("Z") else value
    try:
        dt = datetime.fromisoformat(norm)
    except ValueError:
        return False
    return dt.utcoffset() == timedelta(0)


def _check_regular_no_links(path):
    current = Path(os.path.abspath(str(path)))
    for item in (current, *current.parents):
        if item.is_symlink():
            raise ValueError(f"CI路径不允许符号链接：{item}")
    if not current.is_file():
        raise ValueError(f"缺少普通文件：{current}")
    return current


def resolve_manifest_commit(repo_root, raw_commit):
    if raw_commit is not None and raw_commit != "":
        if not COMMIT40_RE.fullmatch(raw_commit):
            raise ValueError(f"--commit 必须为 40 位小写十六进制 SHA：{raw_commit!r}")
        return raw_commit
    proc = subprocess.run(
        ["git", "-C", str(repo_root), "rev-parse", "HEAD"],
        text=True,
        capture_output=True,
        check=False,
    )
    commit = (proc.stdout or "").strip()
    if proc.returncode != 0 or not COMMIT40_RE.fullmatch(commit):
        raise ValueError("无法解析当前仓库 40 位小写十六进制提交 SHA，请显式传入 --commit")
    return commit


def sign_and_verify_release_manifest(repo_root, manifest_path, sig_path, key_id, notices_bin):
    base_cmd = [str(_check_regular_no_links(notices_bin))] if notices_bin else ["go", "run", "./packaging/notices"]
    sign_cmd = [
        *base_cmd,
        "sign-manifest",
        "--manifest", str(manifest_path),
        "--sig-out", str(sig_path),
        "--key-id", key_id,
        "--key-env", SIGNING_PRIVATE_KEY_ENV,
    ]
    signed = subprocess.run(sign_cmd, cwd=str(repo_root), text=True, capture_output=True, check=False)
    if signed.returncode != 0:
        sig_path.unlink(missing_ok=True)
        raise RuntimeError(f"签发 {RELEASE_MANIFEST_SIG_NAME} 失败：{signed.stderr.strip() or signed.stdout.strip()}")

    pubkey_hex = None
    for line in (signed.stdout or "").splitlines():
        if line.startswith("pubkey_hex="):
            candidate = line.split("=", 1)[1].strip()
            if HEX64_RE.fullmatch(candidate):
                pubkey_hex = candidate
                break
    if not pubkey_hex:
        sig_path.unlink(missing_ok=True)
        raise RuntimeError("sign-manifest 未输出有效的 pubkey_hex，无法执行签后自验")

    verify_cmd = [
        *base_cmd,
        "verify-manifest",
        "--manifest", str(manifest_path),
        "--sig", str(sig_path),
        "--pubkey-hex", pubkey_hex,
        "--key-id", key_id,
    ]
    verified = subprocess.run(verify_cmd, cwd=str(repo_root), text=True, capture_output=True, check=False)
    if verified.returncode != 0:
        # 签后自验失败必须先清理不可信 .sig 文件再报错，防止残余伪签文件流入上传步骤。
        sig_path.unlink(missing_ok=True)
        raise RuntimeError(f"签发后 verify-manifest 自验失败：{verified.stderr.strip() or verified.stdout.strip()}")


def write_and_sign_release_manifest(
    repo_root,
    output,
    *,
    repo,
    version,
    commit,
    min_updater_version,
    key_id,
    notices_bin,
    require_signature,
    manifest_assets,
):
    if not _is_valid_version(version):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} version 无效：{version!r}")
    if not _is_valid_version(min_updater_version):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} min_updater_version 无效：{min_updater_version!r}")
    manifest_assets = sorted(manifest_assets, key=lambda item: item["name"])
    manifest_doc = {
        "schema_version": 1,
        "repo": repo,
        "version": version,
        "commit": commit,
        "published_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "min_updater_version": min_updater_version,
        "assets": manifest_assets,
    }
    manifest_path = output / RELEASE_MANIFEST_NAME
    manifest_path.write_text(json.dumps(manifest_doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    signing_key = os.environ.get(SIGNING_PRIVATE_KEY_ENV, "").strip()
    if signing_key:
        sign_and_verify_release_manifest(
            repo_root,
            manifest_path,
            output / RELEASE_MANIFEST_SIG_NAME,
            key_id,
            notices_bin,
        )
    elif require_signature:
        raise RuntimeError(f"已启用 --require-signature，但未设置环境变量 {SIGNING_PRIVATE_KEY_ENV}")
    else:
        print(f"WARNING: 未设置 {SIGNING_PRIVATE_KEY_ENV}，跳过 {RELEASE_MANIFEST_SIG_NAME} 签发", file=sys.stderr)


def validate_release_manifest_for_publish(
    manifest_file,
    expected_archive_map,
    expected_version,
    expected_repo,
    expected_commit,
):
    size = manifest_file.stat().st_size
    if size == 0 or size > RELEASE_MANIFEST_MAX_BYTES:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} 大小超出允许范围")
    try:
        manifest = json.loads(manifest_file.read_text(encoding="utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} JSON 无效：{exc}") from exc
    if not isinstance(manifest, dict):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} 顶层必须是对象")
    if set(manifest.keys()) != MANIFEST_FIELDS:
        missing = sorted(MANIFEST_FIELDS - set(manifest.keys()))
        extra = sorted(set(manifest.keys()) - MANIFEST_FIELDS)
        raise ValueError(f"{RELEASE_MANIFEST_NAME} 字段与契约不符（missing={missing}, extra={extra}）")
    if not _is_exact_int(manifest["schema_version"], 1):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} schema_version 必须为整数 1")
    if not isinstance(manifest["repo"], str) or not GH_REPO_RE.fullmatch(manifest["repo"]):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} repo 格式无效：{manifest['repo']!r}")
    if expected_repo is not None and manifest["repo"] != expected_repo:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} repo（{manifest['repo']!r}）与目标仓库（{expected_repo!r}）不一致")
    if not _is_valid_version(manifest["version"]):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} version 无效：{manifest['version']!r}")
    if expected_version is not None and manifest["version"] != expected_version:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} version（{manifest['version']!r}）与发布标签（{expected_version!r}）不一致")
    commit = manifest["commit"]
    if not isinstance(commit, str) or not COMMIT40_RE.fullmatch(commit):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} commit 无效：{commit!r}")
    if expected_commit is not None and commit != expected_commit:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} commit（{commit!r}）与目标提交（{expected_commit!r}）不一致")
    if not _is_valid_utc_rfc3339(manifest["published_at"]):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} published_at 必须为合法 UTC RFC3339 时间")
    min_ver = manifest["min_updater_version"]
    if not _is_valid_version(min_ver):
        raise ValueError(f"{RELEASE_MANIFEST_NAME} min_updater_version 无效：{min_ver!r}")
    _validate_manifest_assets(manifest["assets"], expected_archive_map)


def _validate_manifest_assets(raw_assets, expected_archive_map):
    if not isinstance(raw_assets, list) or len(raw_assets) != 11:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} assets 必须恰好包含 11 项归档记录")
    manifest_map = {}
    for entry in raw_assets:
        if not isinstance(entry, dict) or set(entry.keys()) != ASSET_FIELDS:
            raise ValueError(f"{RELEASE_MANIFEST_NAME} assets 条目字段与契约不符")
        name, size, digest = entry["name"], entry["size"], entry["sha256"]
        if not isinstance(name, str) or name in manifest_map:
            raise ValueError(f"{RELEASE_MANIFEST_NAME} 资产名无效或重复：{name!r}")
        if isinstance(size, bool) or not isinstance(size, int) or size <= 0:
            raise ValueError(f"{RELEASE_MANIFEST_NAME} 资产 {name} 大小无效：{size!r}")
        if not isinstance(digest, str) or not HEX64_RE.fullmatch(digest):
            raise ValueError(f"{RELEASE_MANIFEST_NAME} 资产 {name} sha256 格式无效")
        manifest_map[name] = (size, digest)
    if manifest_map != expected_archive_map:
        raise ValueError(f"{RELEASE_MANIFEST_NAME} 资产元数据与本地 11 份归档不一致")


def validate_release_sig_file(sig_file):
    size = sig_file.stat().st_size
    if size == 0 or size > RELEASE_MANIFEST_SIG_MAX_BYTES:
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} 大小超出允许范围")
    try:
        sig = json.loads(sig_file.read_text(encoding="utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} JSON 无效：{exc}") from exc
    if not isinstance(sig, dict):
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} 顶层必须是对象")
    if set(sig.keys()) != SIG_FIELDS:
        missing = sorted(SIG_FIELDS - set(sig.keys()))
        extra = sorted(set(sig.keys()) - SIG_FIELDS)
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} 字段与契约不符（missing={missing}, extra={extra}）")
    if not _is_exact_int(sig["schema_version"], 1) or sig["algorithm"] != "ed25519":
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} schema_version 必须为整数 1 且 algorithm 必须为 ed25519")
    if not isinstance(sig["key_id"], str) or not KEY_ID_RE.fullmatch(sig["key_id"]):
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} key_id 格式无效")
    signature = sig["signature"]
    if not isinstance(signature, str) or not signature or any(ch.isspace() for ch in signature):
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} signature 必须为无空白非空 Base64 字符串")
    try:
        raw_sig = base64.b64decode(signature, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} signature 不是合法 Standard Base64：{exc}") from exc
    if len(raw_sig) != 64:
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} signature 解码后必须严格为 64 字节（实际 {len(raw_sig)}）")
    # 对齐 Go base64.StdEncoding.Strict()，拦截末尾非零填充位 Base64 变体。
    if base64.b64encode(raw_sig).decode("ascii") != signature:
        raise ValueError(f"{RELEASE_MANIFEST_SIG_NAME} signature 含非规范 Base64 填充位")
