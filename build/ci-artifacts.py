#!/usr/bin/env python3
"""CI仅转运既有载荷与归档；产品manifest、许可和归档仍由notices负责。"""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

_BUILD_DIR = str(Path(__file__).resolve().parent)
if _BUILD_DIR not in sys.path:
    sys.path.insert(0, _BUILD_DIR)

import release_manifest  # noqa: E402
from release_manifest import (  # noqa: E402
    COMMIT40_RE, DEFAULT_KEY_ID, DEFAULT_MIN_UPDATER_VERSION, DEFAULT_RELEASE_REPO,
    GH_REPO_RE, HEX64_RE, KEY_ID_RE, RELEASE_MANIFEST_MAX_BYTES, RELEASE_MANIFEST_NAME,
    RELEASE_MANIFEST_SIG_MAX_BYTES, RELEASE_MANIFEST_SIG_NAME, SIGNING_PRIVATE_KEY_ENV,
    is_valid_version, resolve_manifest_commit, validate_release_manifest_for_publish,
    validate_release_sig_file, write_and_sign_release_manifest,
)

ROOT = Path(__file__).resolve().parent.parent
OWNER = b"displaykvm-linux-tools-v1\n"
UNPACK_MAX_BYTES = 128 * 1024 * 1024
UNPACK_MAX_ENTRIES = 10000
MANIFEST_MAX_BYTES = 16 * 1024 * 1024
RUN_ID_RE = re.compile(r"^[1-9][0-9]{0,19}$")
TOP_PREFIXES = ("dist", "dist-licenses")
DEFAULT_RELEASE_FLAGS_SCRIPT = ROOT / "build/ci/release-flags.sh"
ALLOWED_SOURCE_RUN_EVENTS = frozenset({"workflow_dispatch", "push"})


def label(value):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}", value):
        raise ValueError("运行编号或版本标签无效")
    return value


def no_links_ancestors(path):
    """逐级校验路径及其全部祖先（含尚不存在目标的父链）均非符号链接。"""
    raw = str(path)
    if not raw:
        raise ValueError("路径不能为空")
    current = Path(os.path.abspath(raw))
    for item in (current, *current.parents):
        if item.is_symlink():
            raise ValueError(f"CI路径不允许符号链接：{item}")
    return current


def regular(path):
    target = no_links_ancestors(path)
    if not target.is_file():
        raise ValueError(f"缺少普通文件：{target}")
    return target


def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def _has_control_chars(value):
    return any(ord(ch) < 32 or ord(ch) == 127 for ch in value)


def _validate_empty_target_dir(path, desc):
    target = no_links_ancestors(path)
    if target.exists():
        if not target.is_dir():
            raise ValueError(f"{desc}已存在且不是目录：{target}")
        if any(target.iterdir()):
            raise ValueError(f"{desc}非空，拒绝覆盖：{target}")
    return target


def _parse_sha256_sidecar(sidecar_path, expected_name):
    content = sidecar_path.read_text(encoding="utf-8")
    expected_suffix = f"  {expected_name}\n"
    if not content.endswith(expected_suffix):
        raise ValueError(f"SHA-256 校验文件格式或文件名不匹配：{sidecar_path}")
    digest = content[: -len(expected_suffix)]
    if not HEX64_RE.fullmatch(digest):
        raise ValueError(f"SHA-256 摘要格式无效：{sidecar_path}")
    return digest


def _normalize_frontend_member(member):
    """校验并规范化前端归档条目，返回 (kind, parts)。"""
    if not (member.isfile() or member.isdir()):
        raise ValueError(f"前端归档仅允许普通文件或目录，拒绝链接或特殊条目：{member.name}")
    if member.linkname:
        raise ValueError(f"前端归档条目不得携带链接目标：{member.name}")
    raw = member.name
    if not raw or _has_control_chars(raw) or "\\" in raw or raw.startswith("/") or "//" in raw:
        raise ValueError(f"前端归档路径非法：{raw!r}")
    if raw.endswith("/"):
        if not member.isdir():
            raise ValueError(f"前端归档普通文件不得以斜杠结尾：{raw!r}")
        norm = raw[:-1]
    else:
        norm = raw
    parts = norm.split("/")
    if any(part in ("", ".", "..") for part in parts):
        raise ValueError(f"前端归档路径含非法段：{raw!r}")
    if parts[0] not in TOP_PREFIXES:
        raise ValueError(f"前端归档含未允许的顶层目录：{raw!r}")
    if member.isfile() and len(parts) < 2:
        raise ValueError(f"前端归档顶层不得为普通文件：{raw!r}")
    kind = "dir" if member.isdir() else "file"
    return kind, parts


def _install_staged_dir(stage_dir, target_dir, existed_empty):
    target_dir.parent.mkdir(parents=True, exist_ok=True)
    no_links_ancestors(target_dir)
    if existed_empty:
        # 复核空目录后再原子替换，避免并发写入或残余内容被静默覆盖。
        if not target_dir.is_dir() or any(target_dir.iterdir()):
            raise ValueError(f"目标目录在解包期间发生变化：{target_dir}")
        os.rmdir(target_dir)
    try:
        os.replace(stage_dir, target_dir)
    except Exception:
        if existed_empty and not target_dir.exists():
            os.mkdir(target_dir, 0o755)
        raise


def unpack_frontend(args):
    archive_path = regular(args.archive)
    sidecar_path = regular(args.sha256)
    dist_out = _validate_empty_target_dir(args.dist_out, "dist 输出目录")
    licenses_out = _validate_empty_target_dir(args.licenses_out, "dist-licenses 输出目录")

    if dist_out == licenses_out or dist_out in licenses_out.parents or licenses_out in dist_out.parents:
        raise ValueError("dist-out 与 licenses-out 不得相同或互为父子目录")

    expected_sha = _parse_sha256_sidecar(sidecar_path, archive_path.name)
    actual_sha = sha256_file(archive_path)
    if actual_sha != expected_sha:
        raise ValueError(f"前端归档 SHA-256 校验失败：期望 {expected_sha}，实际 {actual_sha}")

    dist_existed = dist_out.exists()
    licenses_existed = licenses_out.exists()
    dist_out.parent.mkdir(parents=True, exist_ok=True)
    licenses_out.parent.mkdir(parents=True, exist_ok=True)
    no_links_ancestors(dist_out)
    no_links_ancestors(licenses_out)

    dist_stage = Path(tempfile.mkdtemp(prefix=".displaykvm-dist-", dir=dist_out.parent))
    licenses_stage = Path(tempfile.mkdtemp(prefix=".displaykvm-licenses-", dir=licenses_out.parent))
    os.chmod(dist_stage, 0o755)
    os.chmod(licenses_stage, 0o755)

    stage_roots = {"dist": dist_stage, "dist-licenses": licenses_stage}
    dist_installed = False
    licenses_installed = False

    try:
        seen = {}
        entry_count = 0
        total_bytes = 0

        with tarfile.open(archive_path, "r:gz") as archive:
            for member in archive:
                entry_count += 1
                if entry_count > UNPACK_MAX_ENTRIES:
                    raise ValueError(f"前端归档条目数超过上限 {UNPACK_MAX_ENTRIES}")

                kind, parts = _normalize_frontend_member(member)
                norm_key = "/".join(parts)
                if norm_key in seen:
                    raise ValueError(f"前端归档包含规范化重复条目：{norm_key}")

                # 拦截文件/目录前缀冲突（例如先有文件 dist/a 再有 dist/a/b）。
                for idx in range(1, len(parts)):
                    parent_key = "/".join(parts[:idx])
                    if seen.get(parent_key) == "file":
                        raise ValueError(f"前端归档路径与已存在普通文件冲突：{norm_key}")
                seen[norm_key] = kind

                top = parts[0]
                rel_parts = parts[1:]

                # 兼容 Python tarfile 剥除目录尾斜杠：放行顶层目录 dist / dist-licenses。
                if kind == "dir" and norm_key in TOP_PREFIXES:
                    continue

                target = stage_roots[top].joinpath(*rel_parts)
                if kind == "dir":
                    target.mkdir(parents=True, exist_ok=True)
                    os.chmod(target, 0o755)
                    continue

                if member.size < 0:
                    raise ValueError(f"前端归档文件大小非法：{norm_key}")
                if total_bytes + member.size > UNPACK_MAX_BYTES:
                    raise ValueError(f"前端归档累计解压体积超过上限 {UNPACK_MAX_BYTES} 字节")

                target.parent.mkdir(parents=True, exist_ok=True)
                os.chmod(target.parent, 0o755)
                src = archive.extractfile(member)
                if src is None:
                    raise ValueError(f"前端归档文件不可读：{norm_key}")
                with target.open("xb") as out:
                    while True:
                        chunk = src.read(64 * 1024)
                        if not chunk:
                            break
                        total_bytes += len(chunk)
                        if total_bytes > UNPACK_MAX_BYTES:
                            raise ValueError(f"前端归档累计解压体积超过上限 {UNPACK_MAX_BYTES} 字节")
                        out.write(chunk)
                os.chmod(target, 0o644)

        dist_index = dist_stage / "index.html"
        licenses_manifest = licenses_stage / "frontend-licenses.json"
        if not dist_index.is_file() or dist_index.is_symlink() or dist_index.stat().st_size == 0:
            raise ValueError("前端归档缺少非空 dist/index.html")
        if (
            not licenses_manifest.is_file()
            or licenses_manifest.is_symlink()
            or licenses_manifest.stat().st_size == 0
        ):
            raise ValueError("前端归档缺少非空 dist-licenses/frontend-licenses.json")

        _install_staged_dir(dist_stage, dist_out, dist_existed)
        dist_installed = True
        _install_staged_dir(licenses_stage, licenses_out, licenses_existed)
        licenses_installed = True
    except Exception:
        if dist_installed and not licenses_installed:
            # 第二阶段安装失败时回滚已落位的 dist_out，避免留下半成品目录。
            if dist_out.exists() and not dist_out.is_symlink():
                shutil.rmtree(dist_out, ignore_errors=True)
            if dist_existed and not dist_out.exists():
                os.mkdir(dist_out, 0o755)
        raise
    finally:
        if not dist_installed and dist_stage.exists():
            shutil.rmtree(dist_stage, ignore_errors=True)
        if not licenses_installed and licenses_stage.exists():
            shutil.rmtree(licenses_stage, ignore_errors=True)


def pack_linux(args):
    run = ROOT / "build/out" / label(args.run_id)
    marker = run / ".displaykvm-run"
    regular(marker)
    if marker.read_bytes() != OWNER:
        raise ValueError("Linux载荷构建身份不符")
    payload = run / "linux" / args.arch
    if not payload.is_dir():
        raise ValueError("原生Linux载荷尚未生成")
    output = Path(args.output).absolute()
    no_links_ancestors(output)
    output.parent.mkdir(parents=True, exist_ok=True)
    sidecar = output.with_name(output.name + ".sha256")
    no_links_ancestors(sidecar)
    tar_created = False
    sidecar_created = False
    try:
        # 只传身份与该架构载荷；work包含构建中间文件，不能混进发布材料。
        with output.open("xb") as stream:
            tar_created = True
            with tarfile.open(fileobj=stream, mode="w") as archive:
                archive.add(marker, arcname=".displaykvm-run", recursive=False)
                for path in sorted(payload.rglob("*")):
                    if path.is_dir() and not path.is_symlink():
                        continue
                    regular(path)
                    archive.add(path, arcname=path.relative_to(run).as_posix(), recursive=False)
        # 同步生成侧车 SHA-256 校验文件，供容器命中缓存时用纯 POSIX sha256sum -c 零依赖验签。
        digest = sha256_file(output)
        with sidecar.open("xb") as sidecar_stream:
            sidecar_created = True
            sidecar_stream.write(f"{digest}  {output.name}\n".encode("utf-8"))
    except Exception:
        if sidecar_created:
            sidecar.unlink(missing_ok=True)
        if tar_created:
            output.unlink(missing_ok=True)
        raise


def merge_linux(args):
    run = ROOT / "build/out" / label(args.run_id)
    run.parent.mkdir(parents=True, exist_ok=True)
    run.mkdir()  # 不覆盖上次失败现场或其他编号的材料。
    for arch in ("amd64", "arm64"):
        source = Path(args.artifacts) / f"linux-tools-{arch}.tar"
        regular(source)
        with tarfile.open(source, "r:") as archive:
            seen = set()
            owner = None
            for entry in archive:
                name = PurePosixPath(entry.name)
                if entry.name in seen or name.is_absolute() or ".." in name.parts or "\\" in entry.name:
                    raise ValueError("Linux转运归档路径重复或越界")
                seen.add(entry.name)
                if not entry.isfile():
                    raise ValueError("Linux转运仅允许普通文件，不接受链接或特殊条目")
                data = archive.extractfile(entry)
                if data is None:
                    raise ValueError("Linux转运文件不可读")
                if entry.name == ".displaykvm-run":
                    owner = data.read(128)
                    if owner != OWNER or entry.size != len(OWNER):
                        raise ValueError("Linux转运身份不符")
                    continue
                if len(name.parts) < 3 or name.parts[:2] != ("linux", arch):
                    raise ValueError("Linux转运含非本架构载荷或work目录")
                dest = run.joinpath(*name.parts)
                dest.parent.mkdir(parents=True, exist_ok=True)
                with dest.open("xb") as out:
                    shutil.copyfileobj(data, out)
                # 官方artifact会丢失执行位，tar中显式保留；不继承setuid等特殊位。
                os.chmod(dest, entry.mode & 0o777)
            if owner != OWNER or f"linux/{arch}/bundled-tools.json" not in seen:
                raise ValueError("Linux转运缺少身份或完整清单")
    (run / ".displaykvm-run").write_bytes(OWNER)
    # 此处只检查转运边界；原来源/hash/许可仍由后续record-core及core包装完整复验。


def _archive_stem(filename):
    if filename.endswith(".tar.gz"):
        return filename[: -len(".tar.gz")]
    if filename.endswith(".zip"):
        return filename[: -len(".zip")]
    raise ValueError(f"不支持的归档格式：{filename}")


def _read_archive_manifest(path):
    stem = _archive_stem(path.name)
    target_name = f"{stem}/manifest.json"
    if path.name.endswith(".zip"):
        with zipfile.ZipFile(path, "r") as zf:
            matches = [info for info in zf.infolist() if info.filename == target_name]
            if len(matches) != 1:
                raise ValueError(f"归档 {path.name} 缺少唯一 {target_name}（匹配数：{len(matches)}）")
            info = matches[0]
            if info.file_size > MANIFEST_MAX_BYTES:
                raise ValueError(f"归档 {path.name} 的 {target_name} 超过大小上限")
            raw = zf.read(info)
            if len(raw) > MANIFEST_MAX_BYTES:
                raise ValueError(f"归档 {path.name} 的 {target_name} 实际字节超过大小上限")
    else:
        with tarfile.open(path, "r:gz") as tf:
            found_bytes = None
            for member in tf:
                if member.name != target_name:
                    continue
                if found_bytes is not None:
                    raise ValueError(f"归档 {path.name} 含重复 {target_name}")
                if not member.isfile():
                    raise ValueError(f"归档 {path.name} 的 {target_name} 不是普通文件")
                if member.size > MANIFEST_MAX_BYTES:
                    raise ValueError(f"归档 {path.name} 的 {target_name} 超过大小上限")
                stream = tf.extractfile(member)
                if stream is None:
                    raise ValueError(f"归档 {path.name} 的 {target_name} 不可读")
                raw = stream.read(MANIFEST_MAX_BYTES + 1)
                if len(raw) > MANIFEST_MAX_BYTES:
                    raise ValueError(f"归档 {path.name} 的 {target_name} 实际字节超过大小上限")
                found_bytes = raw
            if found_bytes is None:
                raise ValueError(f"归档 {path.name} 缺少 {target_name}")
            raw = found_bytes

    try:
        manifest = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ValueError(f"归档 {path.name} 的 {target_name} JSON 无效：{exc}") from exc
    if not isinstance(manifest, dict):
        raise ValueError(f"归档 {path.name} 的 {target_name} 顶层必须是对象")
    return manifest


def _check_archive_toolchain(path, expected_toolchain):
    manifest = _read_archive_manifest(path)
    binaries = manifest.get("binaries")
    if not isinstance(binaries, list) or len(binaries) == 0:
        raise ValueError(f"归档 {path.name} 的 manifest.json 缺少非空 binaries 数组")
    mismatches = []
    for item in binaries:
        if not isinstance(item, dict):
            raise ValueError(f"归档 {path.name} 的 binaries 条目不是对象")
        bin_name = str(item.get("file") or "<unknown>")
        actual_version = item.get("go_version")
        if not isinstance(actual_version, str) or actual_version != expected_toolchain:
            mismatches.append((path.name, bin_name, str(actual_version), expected_toolchain))
    return mismatches


def _expected_release_archive_names(version):
    ver = label(version)
    expected = {
        f"displaykvm-{ver}-{target}.{extension}"
        for target, extension in (
            ("darwin-amd64", "tar.gz"), ("darwin-arm64", "tar.gz"),
            ("linux-amd64", "tar.gz"), ("linux-arm64", "tar.gz"),
            ("windows-amd64", "zip"), ("windows-arm64", "zip"),
        )
    }
    expected.add(f"displaykvm-desktop-{ver}-darwin-arm64.tar.gz")
    expected.update(f"displaykvm-desktop-{ver}-windows-{arch}.zip" for arch in ("amd64", "arm64"))
    expected.update(f"displaykvm-desktop-{ver}-linux-{arch}.tar.gz" for arch in ("amd64", "arm64"))
    return expected


def collect_release(args):
    version = label(args.version)
    if not is_valid_version(version):
        raise ValueError(f"--version 不是合法版本号：{version!r}")
    expected_toolchain = None
    if args.expected_toolchain is not None:
        expected_toolchain = args.expected_toolchain.strip()
        if not expected_toolchain:
            raise ValueError("--expected-toolchain 不能为空")
    repo = getattr(args, "repo", None) or DEFAULT_RELEASE_REPO
    if not GH_REPO_RE.fullmatch(repo):
        raise ValueError(f"--repo 格式无效：{repo!r}")
    commit = resolve_manifest_commit(ROOT, getattr(args, "commit", None))
    min_updater_version = getattr(args, "min_updater_version", None) or DEFAULT_MIN_UPDATER_VERSION
    if not is_valid_version(min_updater_version):
        raise ValueError(f"--min-updater-version 不是合法版本号：{min_updater_version!r}")
    key_id = getattr(args, "key_id", None) or DEFAULT_KEY_ID
    if not KEY_ID_RE.fullmatch(key_id):
        raise ValueError(f"--key-id 格式无效：{key_id!r}")

    artifacts = Path(args.artifacts)
    output = Path(args.output)
    output.mkdir()
    expected = _expected_release_archive_names(version)
    found = set()
    toolchain_mismatches = []
    manifest_assets = []
    for path in sorted(artifacts.rglob("*")):
        if not (path.name.endswith(".zip") or path.name.endswith(".tar.gz")):
            continue
        regular(path)
        if path.name in found:
            raise ValueError("发布材料归档名称重复")
        if path.name not in expected:
            raise ValueError(f"发布材料包含意外归档：{path.name}")
        sidecar = path.with_name(path.name + ".sha256")
        regular(sidecar)
        digest = sha256_file(path)
        if sidecar.read_text(encoding="utf-8") != f"{digest}  {path.name}\n":
            raise ValueError(f"发布归档摘要不匹配：{path.name}")
        if expected_toolchain is not None:
            toolchain_mismatches.extend(_check_archive_toolchain(path, expected_toolchain))
        for source in (path, sidecar):
            with source.open("rb") as src, (output / source.name).open("xb") as dest:
                shutil.copyfileobj(src, dest)
        manifest_assets.append({"name": path.name, "size": path.stat().st_size, "sha256": digest})
        found.add(path.name)
    if found != expected or len(found) != 11:
        raise ValueError("完整发布必须包含六平台核心、macOS arm64 GUI、Windows双架构GUI及Linux双架构GUI共十一份归档；不能降级发布")
    if toolchain_mismatches:
        lines = [
            "发布归档 Go 工具链版本不匹配：",
            "归档名 | 二进制名 | 实际版本 | 期望版本",
        ]
        for archive_name, bin_name, actual, exp in toolchain_mismatches:
            lines.append(f"{archive_name} | {bin_name} | {actual} | {exp}")
        raise ValueError("\n".join(lines))

    write_and_sign_release_manifest(
        ROOT, output, repo=repo, version=version, commit=commit,
        min_updater_version=min_updater_version, key_id=key_id,
        notices_bin=getattr(args, "notices_bin", None),
        require_signature=bool(getattr(args, "require_signature", False)),
        manifest_assets=manifest_assets,
    )

    notes = (
        f"DisplayKVM {version} 候选版\n\n"
        "各归档内保留manifest.json、完整许可、来源材料与SHA256SUMS；归档旁附.sha256。\n"
        "Windows ZIP含同目录displaykvm.exe、displaykvmd.exe、displaykvm-cli.exe；桌面启动时会自动拉起同目录后台（手动启动后台可使用 displaykvmd.exe -settings <绝对路径> 指定配置文件），需WebView2 Runtime。\n"
        "Linux 桌面 tar.gz 含 displaykvm（Wails GTK3/WebKit2GTK 4.1，Debian 12 / glibc 2.36 基线）、DisplayKvm.desktop 与 displaykvm.png；须与对应架构 Linux 核心包内的 displaykvmd 搭配运行（桌面启动时自动拉起后台；手动启动后台可使用 displaykvmd -settings <绝对路径> 指定配置文件）。\n"
        "macOS arm64 GUI 与其余候选包统一版本标签，桌面启动时自动拉起后台（手动启动后台可使用 displaykvmd -settings <绝对路径> 指定配置文件）；候选包未完成开发者签名/公证。\n"
        "配置与运行目录：主配置位于 ~/.config/displaykvm/settings.json（跨平台）；锁文件与历史记录等位于 os.UserConfigDir()/DisplayKVM。\n"
        "CI通过不替代DDC、USB、登录启动、休眠与多显示器的最终实机验收。\n"
    )
    (output / "RELEASE-NOTES.txt").write_text(notes, encoding="utf-8")


def _run_cmd(cmd):
    return subprocess.run(cmd, text=True, capture_output=True, check=False)


def _is_release_not_found(stderr):
    text = (stderr or "").lower()
    return "release not found" in text or "http 404" in text


def _collect_local_release_assets(
    release_dir, expected_version=None, expected_repo=None, expected_commit=None, require_signature=False,
):
    root = no_links_ancestors(release_dir)
    if not root.is_dir():
        raise ValueError(f"发布目录不存在或不是目录：{root}")
    archives, sidecars = [], {}
    manifest_file = sig_file = notes_file = None
    for item in sorted(root.iterdir()):
        regular(item)
        if item.name == "RELEASE-NOTES.txt":
            notes_file = item
        elif item.name == RELEASE_MANIFEST_NAME:
            manifest_file = item
        elif item.name == RELEASE_MANIFEST_SIG_NAME:
            sig_file = item
        elif item.name.endswith(".zip") or item.name.endswith(".tar.gz"):
            archives.append(item)
        elif item.name.endswith(".sha256"):
            sidecars[item.name] = item
        else:
            raise ValueError(f"发布目录包含未允许的未知文件：{item.name}")
    if len(archives) != 11:
        raise ValueError(f"发布目录必须包含 11 份归档，当前：{len(archives)}")
    if expected_version is not None:
        expected_names = _expected_release_archive_names(expected_version)
        actual_names = {arc.name for arc in archives}
        if actual_names != expected_names:
            missing = sorted(expected_names - actual_names)
            unexpected = sorted(actual_names - expected_names)
            raise ValueError(
                f"发布目录归档与版本 {expected_version} 不匹配"
                f"（missing={missing}, unexpected={unexpected}）"
            )
    asset_paths = []
    archive_meta = {}
    for arc in archives:
        sidecar_name = arc.name + ".sha256"
        if sidecar_name not in sidecars:
            raise ValueError(f"发布目录缺少摘要文件：{sidecar_name}")
        sidecar_digest = _parse_sha256_sidecar(sidecars[sidecar_name], arc.name)
        actual_digest = sha256_file(arc)
        if sidecar_digest != actual_digest:
            raise ValueError(f"发布归档 {arc.name} 与 .sha256 校验文件不一致")
        archive_meta[arc.name] = (arc.stat().st_size, actual_digest)
        asset_paths.append(arc)
        asset_paths.append(sidecars[sidecar_name])
    if len(sidecars) != 11 or len(asset_paths) != 22:
        raise ValueError(f"发布目录必须恰好包含 11 份归档与 11 份 .sha256，当前摘要数：{len(sidecars)}")
    if manifest_file is None:
        raise ValueError(f"发布目录缺少必需清单：{RELEASE_MANIFEST_NAME}")
    validate_release_manifest_for_publish(
        manifest_file, archive_meta, expected_version, expected_repo, expected_commit,
    )
    asset_paths.append(manifest_file)
    if sig_file is not None:
        validate_release_sig_file(sig_file)
        asset_paths.append(sig_file)
    elif require_signature:
        raise ValueError(f"已启用 --require-signature，但发布目录缺少 {RELEASE_MANIFEST_SIG_NAME}")
    asset_paths.sort(key=lambda p: p.name)
    asset_sizes = {p.name: p.stat().st_size for p in asset_paths}
    if notes_file is None or notes_file.stat().st_size == 0:
        raise ValueError("RELEASE-NOTES.txt 缺失或为空")
    return asset_paths, asset_sizes, notes_file


def _fetch_workflow_run(gh_bin, repo, run_id):
    proc = _run_cmd([gh_bin, "api", f"repos/{repo}/actions/runs/{run_id}"])
    if proc.returncode != 0:
        raise RuntimeError(
            f"查询 GitHub Actions Run {run_id} 失败（exit {proc.returncode}）：{proc.stderr.strip()}"
        )
    try:
        data = json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"无法解析 Actions Run {run_id} 响应 JSON：{exc}") from exc
    if not isinstance(data, dict):
        raise RuntimeError(f"Actions Run {run_id} 响应顶层必须是对象")
    return data


def verify_source_run(args):
    """核验 source_run_id 候选转正的 5 项安全约束：workflow_id/status/conclusion/event/head_sha。"""
    repo = args.repo
    if not repo or not GH_REPO_RE.fullmatch(repo):
        raise ValueError(f"仓库名无效：{repo!r}")
    current_run_id = args.current_run_id
    source_run_id = args.source_run_id
    if not RUN_ID_RE.fullmatch(current_run_id):
        raise ValueError(f"当前 Run ID 无效：{current_run_id!r}")
    if not RUN_ID_RE.fullmatch(source_run_id):
        raise ValueError(f"source_run_id 无效：{source_run_id!r}")
    if source_run_id == current_run_id:
        raise ValueError("source_run_id 不能指向当前正在运行的 workflow run")
    expected_commit = args.expected_commit
    if not COMMIT40_RE.fullmatch(expected_commit):
        raise ValueError(f"目标提交必须为 40 位小写十六进制 SHA：{expected_commit!r}")
    gh_bin = args.gh or "gh"

    current_run = _fetch_workflow_run(gh_bin, repo, current_run_id)
    current_wf_id = current_run.get("workflow_id")
    if isinstance(current_wf_id, bool) or not isinstance(current_wf_id, int) or current_wf_id <= 0:
        raise RuntimeError(f"当前 Run {current_run_id} 缺少有效 workflow_id：{current_wf_id!r}")

    source_run = _fetch_workflow_run(gh_bin, repo, source_run_id)
    source_wf_id = source_run.get("workflow_id")
    if isinstance(source_wf_id, bool) or not isinstance(source_wf_id, int) or source_wf_id != current_wf_id:
        raise RuntimeError(
            f"source_run_id {source_run_id} 的 workflow_id（{source_wf_id!r}）与当前工作流（{current_wf_id}）不一致"
        )
    status = source_run.get("status")
    if status != "completed":
        raise RuntimeError(f"source_run_id {source_run_id} 状态未完成（status={status!r}），拒绝转正")
    conclusion = source_run.get("conclusion")
    if conclusion != "success":
        raise RuntimeError(f"source_run_id {source_run_id} 结论非成功（conclusion={conclusion!r}），拒绝转正")
    event = source_run.get("event")
    if event not in ALLOWED_SOURCE_RUN_EVENTS:
        raise RuntimeError(
            f"source_run_id {source_run_id} 触发事件不受信任（event={event!r}，仅允许 workflow_dispatch/push）"
        )
    head_sha = source_run.get("head_sha")
    if head_sha != expected_commit:
        raise RuntimeError(
            f"source_run_id {source_run_id} 的 head_sha（{head_sha!r}）与目标提交（{expected_commit}）不一致"
        )


def _parse_release_view(stdout):
    try:
        data = json.loads(stdout)
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"无法解析 gh release view 输出 JSON：{exc}") from exc
    if not isinstance(data, dict):
        raise RuntimeError("gh release view 输出顶层必须是对象")
    return data


def _resolve_prerelease_args(tag, script_path):
    script = regular(script_path)
    proc = _run_cmd(["sh", str(script), tag])
    if proc.returncode != 0:
        raise RuntimeError(f"判定发布预发布标签失败：{proc.stderr.strip() or proc.stdout.strip()}")
    flag = proc.stdout.strip()
    if not flag:
        return []
    if flag != "--prerelease":
        raise RuntimeError(f"release-flags.sh 返回了未预期参数：{flag!r}")
    return [flag]


def _verify_remote_release_for_publish(gh_bin, tag, commit, local_sizes):
    view = _run_cmd([gh_bin, "release", "view", tag, "--json", "isDraft,targetCommitish,assets"])
    if view.returncode != 0:
        raise RuntimeError(
            f"转正前重读远端 Release 失败（exit {view.returncode}）：{view.stderr.strip()}"
        )
    data = _parse_release_view(view.stdout)
    if data.get("isDraft") is not True:
        raise RuntimeError(f"转正前检查失败：Release {tag} 不是草稿状态（isDraft={data.get('isDraft')!r}）")
    remote_commit = data.get("targetCommitish")
    if remote_commit != commit:
        raise RuntimeError(
            f"转正前检查失败：targetCommitish 不匹配（期望 {commit}，实际 {remote_commit!r}）"
        )
    raw_assets = data.get("assets")
    if not isinstance(raw_assets, list):
        raise RuntimeError("转正前检查失败：远端 assets 字段不是数组")
    remote_sizes = {}
    for entry in raw_assets:
        if not isinstance(entry, dict):
            raise RuntimeError("转正前检查失败：远端 assets 条目不是对象")
        name = entry.get("name")
        size = entry.get("size")
        if not isinstance(name, str) or not name:
            raise RuntimeError("转正前检查失败：远端 assets 条目缺少有效 name")
        if isinstance(size, bool) or not isinstance(size, int) or size < 0:
            raise RuntimeError(f"转正前检查失败：远端资产 {name} 的 size 无效（{size!r}）")
        if name in remote_sizes:
            raise RuntimeError(f"转正前检查失败：远端存在重复资产名 {name}")
        remote_sizes[name] = size
    if remote_sizes != local_sizes:
        only_remote = sorted(set(remote_sizes) - set(local_sizes))
        only_local = sorted(set(local_sizes) - set(remote_sizes))
        size_diff = sorted(
            name
            for name in set(remote_sizes) & set(local_sizes)
            if remote_sizes[name] != local_sizes[name]
        )
        raise RuntimeError(
            f"转正前检查失败：远端资产与本地 {len(local_sizes)} 份文件不一致 "
            f"(only_remote={only_remote}, only_local={only_local}, size_diff={size_diff})"
        )


def _probe_remote_release_state(gh_bin, tag, commit):
    """探测远端状态；仅明确的 404/release not found 视作 missing，绝不吞掉 5xx/401。"""
    view = _run_cmd([gh_bin, "release", "view", tag, "--json", "isDraft,targetCommitish,assets"])
    if view.returncode != 0:
        if _is_release_not_found(view.stderr):
            return "missing"
        raise RuntimeError(
            f"探测远端 Release 失败（exit {view.returncode}）：{view.stderr.strip()}"
        )
    data = _parse_release_view(view.stdout)
    is_draft = data.get("isDraft")
    if is_draft is not True:
        raise RuntimeError(f"Release {tag} 已发布或状态非草稿（isDraft={is_draft!r}），拒绝覆盖")
    remote_commit = data.get("targetCommitish")
    if remote_commit != commit:
        raise RuntimeError(
            f"草稿 Release {tag} 的 targetCommitish 不匹配（期望 {commit}，实际 {remote_commit!r}），拒绝续传"
        )
    return "draft"


def publish_release(args):
    tag = args.tag
    if not tag or tag.startswith("-") or _has_control_chars(tag) or any(ch.isspace() for ch in tag):
        raise ValueError(f"发布标签无效：{tag!r}")
    version = label(args.version)
    if version != tag:
        raise ValueError(f"发布版本（{version}）与发布标签（{tag}）不一致，拒绝跨版本发布")
    commit = args.commit
    if not COMMIT40_RE.fullmatch(commit):
        raise ValueError(f"发布提交必须为 40 位小写十六进制 SHA：{commit!r}")
    repo = getattr(args, "repo", None) or DEFAULT_RELEASE_REPO
    if not GH_REPO_RE.fullmatch(repo):
        raise ValueError(f"发布仓库格式无效：{repo!r}")
    require_signature = bool(getattr(args, "require_signature", False))
    gh_bin = args.gh or "gh"
    prerelease_script = Path(args.prerelease_script) if args.prerelease_script else DEFAULT_RELEASE_FLAGS_SCRIPT

    asset_paths, local_sizes, notes_file = _collect_local_release_assets(
        args.release_dir,
        expected_version=version,
        expected_repo=repo,
        expected_commit=commit,
        require_signature=require_signature,
    )
    prerelease_args = _resolve_prerelease_args(tag, prerelease_script)
    state = _probe_remote_release_state(gh_bin, tag, commit)

    # 第二步：missing 创建草稿并显式绑定 --target；同 commit 草稿使用 --clobber 幂等续传。
    asset_args = [str(p) for p in asset_paths]
    if state == "missing":
        create_cmd = [
            gh_bin, "release", "create", tag,
            *asset_args,
            "--verify-tag", "--target", commit, "--draft", *prerelease_args,
            "--title", tag, "--notes-file", str(notes_file),
        ]
        created = _run_cmd(create_cmd)
        if created.returncode != 0:
            raise RuntimeError(f"创建草稿 Release 失败（exit {created.returncode}）：{created.stderr.strip()}")
    else:
        uploaded = _run_cmd([gh_bin, "release", "upload", tag, *asset_args, "--clobber"])
        if uploaded.returncode != 0:
            raise RuntimeError(f"续传草稿 Release 资产失败（exit {uploaded.returncode}）：{uploaded.stderr.strip()}")

    # 第三步：转正前重读远端状态，强验 isDraft、targetCommitish 以及本地 23/24 份资产 {name: size} 1:1 匹配。
    _verify_remote_release_for_publish(gh_bin, tag, commit, local_sizes)

    # 第四步：执行转正发布，并显式同步标题、说明与预发布标志（避免草稿续传遗留旧元数据）。
    edit_cmd = [
        gh_bin, "release", "edit", tag,
        "--draft=false", "--verify-tag", "--title", tag, "--notes-file", str(notes_file),
        f"--prerelease={'true' if prerelease_args else 'false'}",
    ]
    edited = _run_cmd(edit_cmd)
    if edited.returncode != 0:
        raise RuntimeError(f"将草稿 Release 转正失败（exit {edited.returncode}）：{edited.stderr.strip()}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)

    pack = modes.add_parser("pack-linux")
    pack.add_argument("--run-id", required=True)
    pack.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    pack.add_argument("--output", required=True)
    pack.set_defaults(action=pack_linux)

    merge = modes.add_parser("merge-linux")
    merge.add_argument("--run-id", required=True)
    merge.add_argument("--artifacts", required=True)
    merge.set_defaults(action=merge_linux)

    unpack = modes.add_parser("unpack-frontend")
    unpack.add_argument("--archive", required=True)
    unpack.add_argument("--sha256", required=True)
    unpack.add_argument("--dist-out", required=True)
    unpack.add_argument("--licenses-out", required=True)
    unpack.set_defaults(action=unpack_frontend)

    collect = modes.add_parser("collect-release")
    collect.add_argument("--version", required=True)
    collect.add_argument("--expected-toolchain", default=None)
    collect.add_argument("--repo", default=DEFAULT_RELEASE_REPO)
    collect.add_argument("--commit", default=None)
    collect.add_argument("--min-updater-version", default=DEFAULT_MIN_UPDATER_VERSION)
    collect.add_argument("--key-id", default=DEFAULT_KEY_ID)
    collect.add_argument("--notices-bin", default=None)
    collect.add_argument("--require-signature", action="store_true")
    collect.add_argument("--artifacts", required=True)
    collect.add_argument("--output", required=True)
    collect.set_defaults(action=collect_release)

    verify_run = modes.add_parser("verify-source-run")
    verify_run.add_argument("--repo", required=True)
    verify_run.add_argument("--current-run-id", required=True)
    verify_run.add_argument("--source-run-id", required=True)
    verify_run.add_argument("--expected-commit", required=True)
    verify_run.add_argument("--gh", default="gh")
    verify_run.set_defaults(action=verify_source_run)

    publish = modes.add_parser("publish-release")
    publish.add_argument("--tag", required=True)
    publish.add_argument("--version", required=True)
    publish.add_argument("--repo", default=DEFAULT_RELEASE_REPO)
    publish.add_argument("--commit", required=True)
    publish.add_argument("--release-dir", required=True)
    publish.add_argument("--require-signature", action="store_true")
    publish.add_argument("--gh", default="gh")
    publish.add_argument("--prerelease-script", default=None)
    publish.set_defaults(action=publish_release)

    args = parser.parse_args()
    args.action(args)


if __name__ == "__main__":
    main()
