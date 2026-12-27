#!/usr/bin/env python3
"""build/ci-artifacts.py、windows-native.ps1 与 unix-go-test.sh 聚焦单元测试。"""
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest import mock
import zipfile

REPO_ROOT = Path(__file__).resolve().parent.parent
CI_ARTIFACTS_PATH = REPO_ROOT / "build" / "ci-artifacts.py"
WINDOWS_PS1_PATH = REPO_ROOT / "build" / "ci" / "windows-native.ps1"
UNIX_GO_TEST_PATH = REPO_ROOT / "build" / "ci" / "unix-go-test.sh"
COMMON_SH_PATH = REPO_ROOT / "build" / "lib" / "common.sh"
VECTORS_PATH = REPO_ROOT / "build" / "testdata" / "go-version-vectors.json"

_SPEC = importlib.util.spec_from_file_location("ci_artifacts", CI_ARTIFACTS_PATH)
ci_artifacts = importlib.util.module_from_spec(_SPEC)
_SPEC.loader.exec_module(ci_artifacts)

VALID_COMMIT = "a" * 40
OTHER_COMMIT = "b" * 40
TOOLCHAIN = "go1.26.10"


def _write_sha256_sidecar(archive_path, digest=None, filename=None, trailing="\n"):
    if digest is None:
        digest = ci_artifacts.sha256_file(archive_path)
    if filename is None:
        filename = archive_path.name
    sidecar = archive_path.with_name(archive_path.name + ".sha256")
    sidecar.write_text(f"{digest}  {filename}{trailing}", encoding="utf-8")
    return sidecar


def _build_tar_gz(path, entries):
    """entries: list of (name, kind, payload_or_link, mode) where kind in ('file','dir','sym','hard','fifo')."""
    with tarfile.open(path, "w:gz") as tf:
        for item in entries:
            name, kind = item[0], item[1]
            payload = item[2] if len(item) > 2 else b""
            mode = item[3] if len(item) > 3 else (0o755 if kind == "dir" else 0o644)
            info = tarfile.TarInfo(name)
            info.mode = mode
            if kind == "dir":
                info.type = tarfile.DIRTYPE
                tf.addfile(info)
            elif kind == "file":
                info.type = tarfile.REGTYPE
                info.size = len(payload)
                tf.addfile(info, io.BytesIO(payload))
            elif kind == "sym":
                info.type = tarfile.SYMTYPE
                info.linkname = payload
                tf.addfile(info)
            elif kind == "hard":
                info.type = tarfile.LNKTYPE
                info.linkname = payload
                tf.addfile(info)
            elif kind == "fifo":
                info.type = tarfile.FIFOTYPE
                tf.addfile(info)
            else:
                raise ValueError(f"unknown kind: {kind}")


def _build_release_archive(path, binaries, extra_manifest=None):
    stem = ci_artifacts._archive_stem(path.name)
    manifest = {"schema_version": 1, "binaries": binaries}
    if extra_manifest:
        manifest.update(extra_manifest)
    manifest_bytes = json.dumps(manifest).encode("utf-8")
    if path.name.endswith(".zip"):
        with zipfile.ZipFile(path, "w") as zf:
            zf.writestr(f"{stem}/manifest.json", manifest_bytes)
    else:
        _build_tar_gz(path, [
            (stem, "dir", b"", 0o755),
            (f"{stem}/manifest.json", "file", manifest_bytes, 0o644),
        ])
    return _write_sha256_sidecar(path)


def _expected_release_names(version="1.2.3", mac_version="0.9.0"):
    names = [
        f"displaykvm-{version}-darwin-amd64.tar.gz",
        f"displaykvm-{version}-darwin-arm64.tar.gz",
        f"displaykvm-{version}-linux-amd64.tar.gz",
        f"displaykvm-{version}-linux-arm64.tar.gz",
        f"displaykvm-{version}-windows-amd64.zip",
        f"displaykvm-{version}-windows-arm64.zip",
        f"displaykvm-desktop-{version}-windows-amd64.zip",
        f"displaykvm-desktop-{version}-windows-arm64.zip",
        f"displaykvm-desktop-{version}-linux-amd64.tar.gz",
        f"displaykvm-desktop-{version}-linux-arm64.tar.gz",
        f"displaykvm-desktop-{mac_version}-darwin-arm64.tar.gz",
    ]
    return names


def _create_fake_gh(script_path, state_path, log_path):
    """创建可编程假 gh CLI 桩；create 漏传 --target 时强制写 targetCommitish='main'。"""
    code = f"""#!/usr/bin/env python3
import json
from pathlib import Path
import sys

state_file = Path({str(state_path)!r})
log_file = Path({str(log_path)!r})
args = sys.argv[1:]

logs = json.loads(log_file.read_text(encoding="utf-8")) if log_file.exists() else []
logs.append(args)
log_file.write_text(json.dumps(logs, ensure_ascii=False, indent=2), encoding="utf-8")

state = json.loads(state_file.read_text(encoding="utf-8"))

if len(args) >= 3 and args[0] == "release" and args[1] == "view":
    view_errors = state.get("view_errors", [])
    if view_errors:
        err = view_errors.pop(0)
        state_file.write_text(json.dumps(state), encoding="utf-8")
        sys.stderr.write(err["stderr"])
        sys.exit(err["code"])
    rel = state.get("release")
    if rel is None:
        sys.stderr.write("release not found\\n")
        sys.exit(1)
    print(json.dumps(rel))
    sys.exit(0)

if len(args) >= 3 and args[0] == "release" and args[1] == "create":
    tag = args[2]
    target = "main"  # 漏传 --target 必返回 'main'，防止花瓶测试。
    is_draft = False
    is_pre = False
    files = []
    i = 3
    while i < len(args):
        tok = args[i]
        if tok == "--target":
            target = args[i + 1]
            i += 2
        elif tok in ("--title", "--notes-file"):
            i += 2
        elif tok == "--draft":
            is_draft = True
            i += 1
        elif tok == "--prerelease":
            is_pre = True
            i += 1
        elif tok == "--verify-tag":
            i += 1
        elif tok.startswith("-"):
            sys.stderr.write(f"unexpected flag: {{tok}}\\n")
            sys.exit(2)
        else:
            files.append(Path(tok))
            i += 1
    assets = [{{"name": p.name, "size": p.stat().st_size}} for p in files]
    if state.get("inject_extra_asset_after_create"):
        assets.append({{"name": "stale-extra.zip", "size": 12}})
    if state.get("corrupt_asset_size_after_create"):
        assets[0]["size"] += 1
    state["release"] = {{
        "tagName": tag,
        "isDraft": is_draft,
        "isPrerelease": is_pre,
        "targetCommitish": target,
        "assets": assets,
    }}
    state_file.write_text(json.dumps(state), encoding="utf-8")
    sys.exit(0)

if len(args) >= 3 and args[0] == "release" and args[1] == "upload":
    tag = args[2]
    if "--clobber" not in args:
        sys.stderr.write("missing --clobber\\n")
        sys.exit(2)
    files = [Path(a) for a in args[3:] if not a.startswith("-")]
    rel = state["release"]
    merged = {{a["name"]: a["size"] for a in rel.get("assets", [])}}
    for p in files:
        merged[p.name] = p.stat().st_size
    if state.get("inject_extra_asset_after_upload"):
        merged["stale-extra.zip"] = 99
    rel["assets"] = [{{"name": k, "size": v}} for k, v in sorted(merged.items())]
    state_file.write_text(json.dumps(state), encoding="utf-8")
    sys.exit(0)

if len(args) >= 3 and args[0] == "release" and args[1] == "edit":
    if "--draft=false" not in args or "--verify-tag" not in args:
        sys.stderr.write("edit requires --draft=false and --verify-tag\\n")
        sys.exit(2)
    rel = state["release"]
    title = None
    notes_file = None
    prerelease = None
    i = 3
    while i < len(args):
        tok = args[i]
        if tok in ("--draft=false", "--verify-tag"):
            i += 1
        elif tok == "--title":
            title = args[i + 1]
            i += 2
        elif tok == "--notes-file":
            notes_file = args[i + 1]
            i += 2
        elif tok == "--prerelease=true":
            prerelease = True
            i += 1
        elif tok == "--prerelease=false":
            prerelease = False
            i += 1
        else:
            sys.stderr.write(f"unexpected edit flag: {{tok}}\\n")
            sys.exit(2)
    if title is None or notes_file is None or prerelease is None:
        sys.stderr.write("edit missing metadata flags\\n")
        sys.exit(2)
    rel["isDraft"] = False
    rel["name"] = title
    rel["notesFile"] = notes_file
    rel["isPrerelease"] = prerelease
    state_file.write_text(json.dumps(state), encoding="utf-8")
    sys.exit(0)

sys.stderr.write(f"unsupported gh invocation: {{args!r}}\\n")
sys.exit(2)
"""
    script_path.write_text(code, encoding="utf-8")
    os.chmod(script_path, 0o755)


class _TmpMixin:
    def _tmp_root(self):
        ctx = tempfile.TemporaryDirectory()
        self.addCleanup(ctx.cleanup)
        return Path(ctx.name).resolve()


class PackAndMergeLinuxTests(_TmpMixin, unittest.TestCase):
    def test_pack_and_merge_roundtrip_preserves_exec_and_strips_setuid(self):
        fake_root = self._tmp_root()
        src_run = fake_root / "build/out/src-run"
        src_run.mkdir(parents=True)
        (src_run / ".displaykvm-run").write_bytes(ci_artifacts.OWNER)
        for arch in ("amd64", "arm64"):
            payload = src_run / "linux" / arch
            (payload / "bin").mkdir(parents=True)
            (payload / "bundled-tools.json").write_text(json.dumps({"arch": arch}), encoding="utf-8")
            tool = payload / "bin" / "ddcutil"
            tool.write_bytes(b"#!/bin/sh\necho ok\n")
            os.chmod(tool, 0o755)

        art_dir = fake_root / "artifacts"
        art_dir.mkdir()
        with mock.patch.object(ci_artifacts, "ROOT", fake_root):
            for arch in ("amd64", "arm64"):
                out_tar = art_dir / f"linux-tools-{arch}.tar"
                ci_artifacts.pack_linux(type("A", (), {"run_id": "src-run", "arch": arch, "output": str(out_tar)})())

            ci_artifacts.merge_linux(type("A", (), {"run_id": "dst-run", "artifacts": str(art_dir)})())

        dst_run = fake_root / "build/out/dst-run"
        self.assertEqual((dst_run / ".displaykvm-run").read_bytes(), ci_artifacts.OWNER)
        for arch in ("amd64", "arm64"):
            tool = dst_run / "linux" / arch / "bin" / "ddcutil"
            self.assertTrue(tool.is_file())
            self.assertEqual(stat.S_IMODE(tool.stat().st_mode), 0o755)

    def test_pack_linux_rejects_wrong_owner_and_symlink(self):
        fake_root = self._tmp_root()
        run_dir = fake_root / "build/out/bad-run"
        (run_dir / "linux/amd64").mkdir(parents=True)
        (run_dir / ".displaykvm-run").write_bytes(b"wrong\n")
        out_tar = fake_root / "out.tar"
        with mock.patch.object(ci_artifacts, "ROOT", fake_root):
            with self.assertRaisesRegex(ValueError, "身份不符"):
                ci_artifacts.pack_linux(type("A", (), {"run_id": "bad-run", "arch": "amd64", "output": str(out_tar)})())

        (run_dir / ".displaykvm-run").write_bytes(ci_artifacts.OWNER)
        (run_dir / "linux/amd64/evil").symlink_to("/etc/passwd")
        with mock.patch.object(ci_artifacts, "ROOT", fake_root):
            with self.assertRaisesRegex(ValueError, "符号链接"):
                ci_artifacts.pack_linux(type("A", (), {"run_id": "bad-run", "arch": "amd64", "output": str(out_tar)})())

    def test_merge_linux_rejects_traversal_duplicate_wrong_arch_and_missing_manifest(self):
        fake_root = self._tmp_root()
        cases = {
            "traversal": [(".displaykvm-run", ci_artifacts.OWNER), ("../escape", b"x")],
            "duplicate": [(".displaykvm-run", ci_artifacts.OWNER), ("linux/amd64/bundled-tools.json", b"{}"), ("linux/amd64/bundled-tools.json", b"{}")],
            "wrong_arch": [(".displaykvm-run", ci_artifacts.OWNER), ("linux/arm64/bundled-tools.json", b"{}")],
            "missing_manifest": [(".displaykvm-run", ci_artifacts.OWNER), ("linux/amd64/other", b"x")],
        }
        for name, items in cases.items():
            with self.subTest(case=name):
                art_dir = fake_root / name
                art_dir.mkdir()
                tar_path = art_dir / "linux-tools-amd64.tar"
                with tarfile.open(tar_path, "w") as tf:
                    for arcname, data in items:
                        info = tarfile.TarInfo(arcname)
                        info.size = len(data)
                        tf.addfile(info, io.BytesIO(data))
                with mock.patch.object(ci_artifacts, "ROOT", fake_root):
                    with self.assertRaises(ValueError):
                        ci_artifacts.merge_linux(type("A", (), {"run_id": f"m-{name}", "artifacts": str(art_dir)})())


class UnpackFrontendTests(_TmpMixin, unittest.TestCase):
    def _valid_entries(self):
        return [
            ("dist", "dir", b"", 0o777),
            ("dist/assets", "dir", b"", 0o700),
            ("dist/index.html", "file", b"<!doctype html><html>ok</html>", 0o777),
            ("dist/assets/app.js", "file", b"console.log(1);", 0o755),
            ("dist-licenses", "dir", b"", 0o700),
            ("dist-licenses/frontend-licenses.json", "file", b'{"schema_version":1}', 0o600),
        ]

    def _run_unpack(self, entries, *, dist_out=None, licenses_out=None, corrupt_sha=False, sidecar_name=None):
        tmp = self._tmp_root()
        archive = tmp / "frontend-dist.tar.gz"
        _build_tar_gz(archive, entries)
        digest = "0" * 64 if corrupt_sha else None
        sidecar = _write_sha256_sidecar(archive, digest=digest, filename=sidecar_name)
        d_out = dist_out if dist_out is not None else tmp / "out" / "dist"
        l_out = licenses_out if licenses_out is not None else tmp / "out" / "dist-licenses"
        args = type("A", (), {
            "archive": str(archive),
            "sha256": str(sidecar),
            "dist_out": str(d_out),
            "licenses_out": str(l_out),
        })()
        ci_artifacts.unpack_frontend(args)
        return d_out, l_out

    def test_unpack_valid_normalizes_permissions_and_allows_bare_top_dirs(self):
        d_out, l_out = self._run_unpack(self._valid_entries())
        self.assertEqual((d_out / "index.html").read_bytes(), b"<!doctype html><html>ok</html>")
        self.assertEqual((l_out / "frontend-licenses.json").read_bytes(), b'{"schema_version":1}')
        self.assertEqual(stat.S_IMODE(d_out.stat().st_mode), 0o755)
        self.assertEqual(stat.S_IMODE((d_out / "assets").stat().st_mode), 0o755)
        self.assertEqual(stat.S_IMODE((d_out / "index.html").stat().st_mode), 0o644)
        self.assertEqual(stat.S_IMODE((d_out / "assets/app.js").stat().st_mode), 0o644)
        self.assertEqual(stat.S_IMODE((l_out / "frontend-licenses.json").stat().st_mode), 0o644)

    def test_unpack_into_existing_empty_dirs_succeeds(self):
        tmp = self._tmp_root()
        d_out = tmp / "existing" / "dist"
        l_out = tmp / "existing" / "dist-licenses"
        d_out.mkdir(parents=True)
        l_out.mkdir(parents=True)
        self._run_unpack(self._valid_entries(), dist_out=d_out, licenses_out=l_out)
        self.assertTrue((d_out / "index.html").is_file())
        self.assertTrue((l_out / "frontend-licenses.json").is_file())

    def test_unpack_rejects_bad_sha256_and_wrong_sidecar_name(self):
        with self.assertRaisesRegex(ValueError, "SHA-256"):
            self._run_unpack(self._valid_entries(), corrupt_sha=True)
        with self.assertRaisesRegex(ValueError, "文件名不匹配"):
            self._run_unpack(self._valid_entries(), sidecar_name="other.tar.gz")

    def test_unpack_rejects_nonempty_target_and_symlink_ancestor(self):
        tmp = self._tmp_root()
        nonempty = tmp / "nonempty"
        nonempty.mkdir()
        (nonempty / "keep.txt").write_text("stay", encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "非空"):
            self._run_unpack(self._valid_entries(), dist_out=nonempty)

        real_parent = tmp / "real_parent"
        real_parent.mkdir()
        link_parent = tmp / "link_parent"
        link_parent.symlink_to(real_parent)
        with self.assertRaisesRegex(ValueError, "符号链接"):
            self._run_unpack(self._valid_entries(), dist_out=link_parent / "dist")

    def test_unpack_rejects_malicious_tar_entries(self):
        base = self._valid_entries()
        bad_cases = {
            "symlink": base + [("dist/link", "sym", "/etc/passwd")],
            "hardlink": base + [("dist/hard", "hard", "dist/index.html")],
            "fifo": base + [("dist/pipe", "fifo", b"")],
            "dotdot": base + [("dist/../escape.txt", "file", b"x")],
            "absolute": base + [("/etc/passwd", "file", b"x")],
            "backslash": base + [("dist\\evil.txt", "file", b"x")],
            "dot_segment": base + [("dist/./index2.html", "file", b"x")],
            "duplicate_norm": base + [("dist/assets/", "dir", b"", 0o755)],
            "extra_top_dir": base + [("other/file.txt", "file", b"x")],
            "top_level_file": [("dist", "file", b"not-a-dir")],
            "file_dir_conflict": base + [("dist/index.html/sub", "file", b"x")],
            "missing_index": [("dist", "dir"), ("dist-licenses/frontend-licenses.json", "file", b"{}")],
            "empty_index": [("dist/index.html", "file", b""), ("dist-licenses/frontend-licenses.json", "file", b"{}")],
            "missing_licenses": [("dist/index.html", "file", b"<h1>ok</h1>"), ("dist-licenses", "dir")],
            "empty_licenses": [("dist/index.html", "file", b"<h1>ok</h1>"), ("dist-licenses/frontend-licenses.json", "file", b"")],
        }
        for name, entries in bad_cases.items():
            with self.subTest(case=name):
                with self.assertRaises(ValueError):
                    self._run_unpack(entries)

    def test_unpack_enforces_entry_and_byte_limits(self):
        with mock.patch.object(ci_artifacts, "UNPACK_MAX_ENTRIES", 4):
            with self.assertRaisesRegex(ValueError, "条目数超过上限"):
                self._run_unpack(self._valid_entries())
        with mock.patch.object(ci_artifacts, "UNPACK_MAX_BYTES", 10):
            with self.assertRaisesRegex(ValueError, "体积超过上限"):
                self._run_unpack(self._valid_entries())
        self.assertEqual(ci_artifacts.UNPACK_MAX_BYTES, 128 * 1024 * 1024)
        self.assertEqual(ci_artifacts.UNPACK_MAX_ENTRIES, 10000)

    def test_unpack_rolls_back_dist_out_when_licenses_install_fails(self):
        real_install = ci_artifacts._install_staged_dir
        for existed in (False, True):
            with self.subTest(dist_existed=existed):
                tmp = self._tmp_root()
                out_dir = tmp / "out"
                d_out = out_dir / "dist"
                l_out = out_dir / "dist-licenses"
                if existed:
                    d_out.mkdir(parents=True)
                    l_out.mkdir(parents=True)
                archive = tmp / "frontend-dist.tar.gz"
                _build_tar_gz(archive, self._valid_entries())
                sidecar = _write_sha256_sidecar(archive)
                args = type("A", (), {
                    "archive": str(archive),
                    "sha256": str(sidecar),
                    "dist_out": str(d_out),
                    "licenses_out": str(l_out),
                })()

                calls = []

                def flaky_install(stage_dir, target_dir, existed_empty):
                    calls.append(target_dir)
                    if len(calls) == 2:
                        raise OSError("模拟 licenses_out 安装失败")
                    return real_install(stage_dir, target_dir, existed_empty)

                with mock.patch.object(ci_artifacts, "_install_staged_dir", side_effect=flaky_install):
                    with self.assertRaisesRegex(OSError, "模拟 licenses_out 安装失败"):
                        ci_artifacts.unpack_frontend(args)

                if existed:
                    self.assertTrue(d_out.is_dir())
                    self.assertEqual(list(d_out.iterdir()), [])
                else:
                    self.assertFalse(d_out.exists())
                self.assertEqual([p.name for p in out_dir.iterdir() if p.name.startswith(".displaykvm-")], [])


class CollectReleaseTests(_TmpMixin, unittest.TestCase):
    def _populate_candidates(self, root, *, version="1.2.3", go_version=TOOLCHAIN, overrides=None):
        overrides = overrides or {}
        for name in _expected_release_names(version=version):
            bins = overrides.get(name, [{"file": "displaykvm", "go_version": go_version}])
            _build_release_archive(root / name, bins)

    def test_collect_release_success_with_expected_toolchain_and_notes(self):
        tmp = self._tmp_root()
        cands = tmp / "candidates"
        cands.mkdir()
        out = tmp / "release"
        self._populate_candidates(cands)
        args = type("A", (), {
            "version": "1.2.3",
            "expected_toolchain": TOOLCHAIN,
            "artifacts": str(cands),
            "output": str(out),
        })()
        ci_artifacts.collect_release(args)
        notes = (out / "RELEASE-NOTES.txt").read_text(encoding="utf-8")
        self.assertIn("displaykvmd.exe -settings <绝对路径>", notes)
        self.assertIn("displaykvmd -settings <绝对路径>", notes)
        self.assertNotIn("displaykvm.exe -settings", notes)
        self.assertNotIn("displaykvm -settings", notes)
        self.assertNotIn("打开设置窗口", notes)
        self.assertIn("自动拉起", notes)
        self.assertIn("~/.config/displaykvm/settings.json", notes)
        self.assertIn("os.UserConfigDir()/DisplayKVM", notes)
        self.assertEqual(len(list(out.glob("*.zip"))) + len(list(out.glob("*.tar.gz"))), 11)
        self.assertEqual(len(list(out.glob("*.sha256"))), 11)

    def test_collect_release_rejects_empty_binaries_array(self):
        tmp = self._tmp_root()
        cands = tmp / "candidates"
        cands.mkdir()
        target = "displaykvm-1.2.3-linux-amd64.tar.gz"
        self._populate_candidates(cands, overrides={target: []})
        args = type("A", (), {
            "version": "1.2.3",
            "expected_toolchain": TOOLCHAIN,
            "artifacts": str(cands),
            "output": str(tmp / "release"),
        })()
        with self.assertRaisesRegex(ValueError, "非空 binaries 数组"):
            ci_artifacts.collect_release(args)

    def test_collect_release_reports_toolchain_mismatch_table(self):
        tmp = self._tmp_root()
        cands = tmp / "candidates"
        cands.mkdir()
        bad_zip = "displaykvm-1.2.3-windows-amd64.zip"
        bad_tar = "displaykvm-desktop-1.2.3-linux-arm64.tar.gz"
        self._populate_candidates(cands, overrides={
            bad_zip: [{"file": "displaykvmd.exe", "go_version": "go1.26.9"}],
            bad_tar: [{"file": "displaykvm", "go_version": "go1.27.0"}],
        })
        args = type("A", (), {
            "version": "1.2.3",
            "expected_toolchain": TOOLCHAIN,
            "artifacts": str(cands),
            "output": str(tmp / "release"),
        })()
        with self.assertRaises(ValueError) as ctx:
            ci_artifacts.collect_release(args)
        msg = str(ctx.exception)
        self.assertIn("归档名 | 二进制名 | 实际版本 | 期望版本", msg)
        self.assertIn(f"{bad_zip} | displaykvmd.exe | go1.26.9 | {TOOLCHAIN}", msg)
        self.assertIn(f"{bad_tar} | displaykvm | go1.27.0 | {TOOLCHAIN}", msg)

    def test_collect_release_rejects_missing_archive_and_bad_digest(self):
        tmp = self._tmp_root()
        cands = tmp / "candidates"
        cands.mkdir()
        self._populate_candidates(cands)
        first = sorted(cands.glob("*.tar.gz"))[0]
        first.with_name(first.name + ".sha256").write_text(f"{'0' * 64}  {first.name}\n", encoding="utf-8")
        args = type("A", (), {
            "version": "1.2.3",
            "expected_toolchain": None,
            "artifacts": str(cands),
            "output": str(tmp / "release1"),
        })()
        with self.assertRaisesRegex(ValueError, "摘要不匹配"):
            ci_artifacts.collect_release(args)

        first.unlink()
        first.with_name(first.name + ".sha256").unlink()
        args2 = type("A", (), {
            "version": "1.2.3",
            "expected_toolchain": None,
            "artifacts": str(cands),
            "output": str(tmp / "release2"),
        })()
        with self.assertRaisesRegex(ValueError, "十一份归档"):
            ci_artifacts.collect_release(args2)


class PublishReleaseStateMachineTests(_TmpMixin, unittest.TestCase):
    def _prepare_release_dir(self, tmp):
        rel_dir = tmp / "ci-release"
        rel_dir.mkdir()
        names = _expected_release_names()
        assets = {}
        for name in names:
            arc = rel_dir / name
            sidecar = _build_release_archive(arc, [{"file": "displaykvm", "go_version": TOOLCHAIN}])
            assets[arc.name] = arc.stat().st_size
            assets[sidecar.name] = sidecar.stat().st_size
        (rel_dir / "RELEASE-NOTES.txt").write_text("notes\n", encoding="utf-8")
        return rel_dir, assets

    def _run_publish(self, tmp, state, *, tag="v1.2.3", commit=VALID_COMMIT, release_dir=None):
        if release_dir is None:
            release_dir, _ = self._prepare_release_dir(tmp)
        state_path = tmp / "gh_state.json"
        log_path = tmp / "gh_calls.json"
        gh_path = tmp / "fake_gh.py"
        state_path.write_text(json.dumps(state), encoding="utf-8")
        _create_fake_gh(gh_path, state_path, log_path)
        args = type("A", (), {
            "tag": tag,
            "commit": commit,
            "release_dir": str(release_dir),
            "gh": str(gh_path),
            "prerelease_script": None,
        })()
        try:
            ci_artifacts.publish_release(args)
            err = None
        except Exception as exc:
            err = exc
        calls = json.loads(log_path.read_text(encoding="utf-8")) if log_path.exists() else []
        final_state = json.loads(state_path.read_text(encoding="utf-8"))
        return err, calls, final_state

    def test_missing_release_creates_draft_with_target_verifies_and_publishes(self):
        tmp = self._tmp_root()
        err, calls, final_state = self._run_publish(tmp, {"release": None}, tag="v1.2.3-rc.1")
        self.assertIsNone(err)
        self.assertEqual([c[1] for c in calls], ["view", "create", "view", "edit"])
        create_cmd = calls[1]
        self.assertIn("--verify-tag", create_cmd)
        self.assertIn("--draft", create_cmd)
        self.assertIn("--prerelease", create_cmd)
        idx = create_cmd.index("--target")
        self.assertEqual(create_cmd[idx + 1], VALID_COMMIT)
        edit_cmd = calls[3]
        self.assertEqual(edit_cmd[edit_cmd.index("--title") + 1], "v1.2.3-rc.1")
        self.assertTrue(edit_cmd[edit_cmd.index("--notes-file") + 1].endswith("RELEASE-NOTES.txt"))
        self.assertIn("--prerelease=true", edit_cmd)
        self.assertFalse(final_state["release"]["isDraft"])
        self.assertTrue(final_state["release"]["isPrerelease"])
        self.assertEqual(final_state["release"]["targetCommitish"], VALID_COMMIT)
        self.assertEqual(len(final_state["release"]["assets"]), 22)

    def test_fake_gh_catches_missing_target_flag(self):
        """确保假 gh 桩在漏传 --target 时返回 targetCommitish='main' 并被校验拦截。"""
        tmp = self._tmp_root()
        rel_dir, _ = self._prepare_release_dir(tmp)
        state_path = tmp / "gh_state.json"
        log_path = tmp / "gh_calls.json"
        gh_path = tmp / "fake_gh.py"
        state_path.write_text(json.dumps({"release": None}), encoding="utf-8")
        _create_fake_gh(gh_path, state_path, log_path)
        asset_args = [str(p) for p in sorted(rel_dir.iterdir()) if p.name != "RELEASE-NOTES.txt"]
        res = subprocess.run(
            [str(gh_path), "release", "create", "v1.2.3", *asset_args, "--verify-tag", "--draft"],
            check=False,
        )
        self.assertEqual(res.returncode, 0)
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["release"]["targetCommitish"], "main")

    def test_existing_same_commit_draft_uploads_with_clobber_and_publishes(self):
        tmp = self._tmp_root()
        rel_dir, local_sizes = self._prepare_release_dir(tmp)
        first_name = sorted(local_sizes)[0]
        state = {
            "release": {
                "tagName": "v1.2.3",
                "isDraft": True,
                "targetCommitish": VALID_COMMIT,
                "assets": [{"name": first_name, "size": 1}],
            }
        }
        err, calls, final_state = self._run_publish(tmp, state, release_dir=rel_dir)
        self.assertIsNone(err)
        self.assertEqual([c[1] for c in calls], ["view", "upload", "view", "edit"])
        self.assertIn("--clobber", calls[1])
        edit_cmd = calls[3]
        self.assertEqual(edit_cmd[edit_cmd.index("--title") + 1], "v1.2.3")
        self.assertTrue(edit_cmd[edit_cmd.index("--notes-file") + 1].endswith("RELEASE-NOTES.txt"))
        self.assertIn("--prerelease=false", edit_cmd)
        self.assertFalse(final_state["release"]["isDraft"])
        self.assertFalse(final_state["release"]["isPrerelease"])
        remote_map = {a["name"]: a["size"] for a in final_state["release"]["assets"]}
        self.assertEqual(remote_map, local_sizes)

    def test_existing_prerelease_draft_syncs_metadata_on_edit(self):
        tmp = self._tmp_root()
        rel_dir, local_sizes = self._prepare_release_dir(tmp)
        state = {
            "release": {
                "tagName": "v1.2.3-rc.1",
                "isDraft": True,
                "isPrerelease": False,
                "targetCommitish": VALID_COMMIT,
                "assets": [],
            }
        }
        err, calls, final_state = self._run_publish(tmp, state, tag="v1.2.3-rc.1", release_dir=rel_dir)
        self.assertIsNone(err)
        self.assertEqual([c[1] for c in calls], ["view", "upload", "view", "edit"])
        edit_cmd = calls[3]
        self.assertEqual(edit_cmd[edit_cmd.index("--title") + 1], "v1.2.3-rc.1")
        self.assertTrue(edit_cmd[edit_cmd.index("--notes-file") + 1].endswith("RELEASE-NOTES.txt"))
        self.assertIn("--prerelease=true", edit_cmd)
        self.assertFalse(final_state["release"]["isDraft"])
        self.assertTrue(final_state["release"]["isPrerelease"])
        self.assertEqual({a["name"]: a["size"] for a in final_state["release"]["assets"]}, local_sizes)

    def test_http_502_fails_without_calling_create(self):
        tmp = self._tmp_root()
        state = {
            "release": None,
            "view_errors": [{"code": 1, "stderr": "HTTP 502: Bad Gateway\n"}],
        }
        err, calls, _ = self._run_publish(tmp, state)
        self.assertIsInstance(err, RuntimeError)
        self.assertIn("502", str(err))
        self.assertEqual([c[1] for c in calls], ["view"])

    def test_published_and_mismatched_commit_draft_are_rejected(self):
        tmp1 = self._tmp_root()
        err1, calls1, _ = self._run_publish(tmp1, {
            "release": {"isDraft": False, "targetCommitish": VALID_COMMIT, "assets": []}
        })
        self.assertIsInstance(err1, RuntimeError)
        self.assertIn("已发布", str(err1))
        self.assertEqual([c[1] for c in calls1], ["view"])

        tmp2 = self._tmp_root()
        err2, calls2, _ = self._run_publish(tmp2, {
            "release": {"isDraft": True, "targetCommitish": OTHER_COMMIT, "assets": []}
        })
        self.assertIsInstance(err2, RuntimeError)
        self.assertIn("targetCommitish", str(err2))
        self.assertEqual([c[1] for c in calls2], ["view"])

    def test_extra_23rd_asset_or_size_mismatch_blocks_publish(self):
        tmp1 = self._tmp_root()
        err1, calls1, final1 = self._run_publish(tmp1, {
            "release": None,
            "inject_extra_asset_after_create": True,
        })
        self.assertIsInstance(err1, RuntimeError)
        self.assertIn("stale-extra.zip", str(err1))
        self.assertEqual([c[1] for c in calls1], ["view", "create", "view"])
        self.assertTrue(final1["release"]["isDraft"])

        tmp2 = self._tmp_root()
        err2, calls2, final2 = self._run_publish(tmp2, {
            "release": None,
            "corrupt_asset_size_after_create": True,
        })
        self.assertIsInstance(err2, RuntimeError)
        self.assertIn("size_diff", str(err2))
        self.assertEqual([c[1] for c in calls2], ["view", "create", "view"])
        self.assertTrue(final2["release"]["isDraft"])

    def test_missing_local_sidecar_fails_before_gh_calls(self):
        tmp = self._tmp_root()
        rel_dir, _ = self._prepare_release_dir(tmp)
        sorted(rel_dir.glob("*.sha256"))[0].unlink()
        err, calls, _ = self._run_publish(tmp, {"release": None}, release_dir=rel_dir)
        self.assertIsInstance(err, ValueError)
        self.assertEqual(calls, [])


class WindowsNativeAndUnixScriptTests(_TmpMixin, unittest.TestCase):
    def test_windows_native_ps1_bom_packaging_and_case_sensitive_operators(self):
        raw = WINDOWS_PS1_PATH.read_bytes()
        self.assertEqual(raw[:3], b"\xef\xbb\xbf", "windows-native.ps1 必须保留 UTF-8 BOM")
        text = raw.decode("utf-8-sig")
        self.assertIn("go test ./cmd/... ./internal/... ./packaging/... -count=1", text)
        self.assertIn("-cmatch $relRe", text)
        self.assertIn("-cmatch $preRe", text)
        self.assertIn("-cnotmatch $relRe -and $actualGo -cnotmatch $preRe", text)
        self.assertIn("-cne $expectedGo", text)
        self.assertIn("StartsWith('go', [System.StringComparison]::Ordinal)", text)
        self.assertIn("-not [string]::IsNullOrEmpty($ExpectedGoVersion)", text)
        self.assertNotIn("$ExpectedGoVersion.Trim()", text)

    def test_windows_native_go_version_vectors(self):
        vectors = json.loads(VECTORS_PATH.read_text(encoding="utf-8"))["cases"]
        self.assertEqual(len(vectors), 55)
        text = WINDOWS_PS1_PATH.read_bytes().decode("utf-8-sig")

        pwsh = shutil.which("pwsh")
        if pwsh:
            start_marker = "$actualGo = (go env GOVERSION).Trim()"
            end_marker = "  # PowerShell 生成 Windows 绝对缓存路径"
            start_idx = text.index(start_marker)
            end_idx = text.index(end_marker)
            snippet = text[start_idx:end_idx].replace("(go env GOVERSION).Trim()", "$env:TEST_ACTUAL_GO.Trim()")
            ps_script = (
                "Set-StrictMode -Version Latest\n"
                "$ErrorActionPreference = 'Stop'\n"
                "$stepReason = ''\n"
                "$ExpectedGoVersion = $env:TEST_OVERRIDE_GO\n"
                + snippet
            )
            for case in vectors:
                with self.subTest(case=case["name"], runner="pwsh"):
                    env = os.environ.copy()
                    env["TEST_ACTUAL_GO"] = case["actual"]
                    env["TEST_OVERRIDE_GO"] = case["override"]
                    proc = subprocess.run([pwsh, "-NoProfile", "-Command", ps_script], env=env, text=True, capture_output=True, check=False)
                    self.assertEqual(proc.returncode == 0, case["expect_ok"], f"pwsh vector failed: {case} stderr={proc.stderr}")
            return

        rel_m = re.search(r"\$relRe\s*=\s*'([^']+)'", text)
        pre_m = re.search(r"\$preRe\s*=\s*'([^']+)'", text)
        self.assertIsNotNone(rel_m)
        self.assertIsNotNone(pre_m)
        rel_re = re.compile(rel_m.group(1))
        pre_re = re.compile(pre_m.group(1))

        def check_single(ver):
            m = rel_re.match(ver)
            if m:
                maj, min_, pat = int(m.group(1)), int(m.group(2)), int(m.group(3) or 0)
                return not (maj < 1 or (maj == 1 and min_ < 26) or (maj == 1 and min_ == 26 and pat < 10))
            m = pre_re.match(ver)
            if m:
                maj, min_ = int(m.group(1)), int(m.group(2))
                return not (maj < 1 or (maj == 1 and min_ < 27))
            return False

        for case in vectors:
            with self.subTest(case=case["name"]):
                actual = case["actual"]
                override = case["override"]
                ok = check_single(actual)
                if ok and override:
                    exp = override
                    if not exp.startswith("go"):
                        exp = "go" + exp
                    ok = check_single(exp) and (actual == exp)
                self.assertEqual(ok, case["expect_ok"], f"vector failed: {case}")

    def test_windows_native_redaction_rules(self):
        text = WINDOWS_PS1_PATH.read_bytes().decode("utf-8-sig")
        matches = re.findall(r"\[regex\]::Replace\(\$excerpt,\s*'((?:''|[^'])*)',\s*'((?:''|[^'])*)'\)", text)
        self.assertGreaterEqual(len(matches), 5)

        def apply_ps_redaction(sample):
            out = sample
            for pat, rep in matches:
                pat_py = pat.replace("''", "'")
                # .NET 替换串 $1/$2 转为 Python \1/\2；大小写敏感标志 (?i) 与 Python 一致。
                rep_py = re.sub(r"\$(\d+)", r"\\\1", rep.replace("''", "'"))
                out = re.sub(pat_py, rep_py, out)
            return out

        samples = [
            (r"open C:\Users\alice\secret\file.go: denied", r"C:\Users\alice"),
            ("open /home/bob/project/config.json: denied", "/home/bob"),
            ("owner S-1-5-21-123456789-987654321-111111-1001 mismatch", "S-1-5-21-"),
            ("Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.secret", "eyJhbGciOiJIUzI1NiJ9"),
            ("header token=my-super-secret-value cookie: session=abc", "my-super-secret-value"),
        ]
        for raw_line, forbidden in samples:
            with self.subTest(forbidden=forbidden):
                redacted = apply_ps_redaction(raw_line)
                self.assertNotIn(forbidden, redacted)

    @unittest.skipIf(os.name == "nt", "unix-go-test.sh 仅在 Unix 运行")
    def test_unix_go_test_rejects_mismatched_displaykvm_go_version(self):
        tmp = self._tmp_root()
        bin_dir = tmp / "bin"
        bin_dir.mkdir()
        fake_go = bin_dir / "go"
        fake_go.write_text("#!/bin/sh\nif [ \"$1\" = env ] && [ \"$2\" = GOVERSION ]; then echo go1.26.10; exit 0; fi\nexit 99\n", encoding="utf-8")
        os.chmod(fake_go, 0o755)
        env = os.environ.copy()
        env["PATH"] = f"{bin_dir}{os.pathsep}{env['PATH']}"
        env["DISPLAYKVM_GO_VERSION"] = "go1.27.0"
        proc = subprocess.run(
            ["bash", str(UNIX_GO_TEST_PATH), "--mode", "macos", "--offline"],
            env=env,
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("DISPLAYKVM_GO_VERSION", proc.stderr)


class CommonSHGuardTests(_TmpMixin, unittest.TestCase):
    def _run_sh(self, body, *args):
        return subprocess.run(
            ["/bin/sh", "-c", f'. "$1" && {body}', "common-sh-test", str(COMMON_SH_PATH), *args],
            text=True,
            capture_output=True,
            check=False,
        )

    @unittest.skipIf(os.name == "nt", "POSIX common.sh 守卫仅在 Unix 运行")
    def test_no_links_handles_trailing_slash_and_dangling_parent(self):
        tmp = self._tmp_root()
        real_dir = tmp / "real"
        real_dir.mkdir()
        link_dir = tmp / "link"
        link_dir.symlink_to(real_dir)

        ok = self._run_sh('no_links "$2"', str(real_dir / "not-created" / "child"))
        self.assertEqual(ok.returncode, 0, ok.stderr)

        for bad in (str(link_dir), f"{link_dir}/", str(link_dir / "missing" / "child")):
            with self.subTest(path=bad):
                res = self._run_sh('no_links "$2"', bad)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("符号链接", res.stderr)

    @unittest.skipIf(os.name == "nt", "POSIX common.sh 守卫仅在 Unix 运行")
    def test_valid_label_boundaries(self):
        for good in ("v1.2.3-rc_1", "a" * 64):
            with self.subTest(label=good):
                res = self._run_sh('valid_label "$2" 版本', good)
                self.assertEqual(res.returncode, 0, res.stderr)
        for bad in ("", ".hidden", "-dash", "v1$bad", "a" * 65):
            with self.subTest(label=bad):
                res = self._run_sh('valid_label "$2" 版本', bad)
                self.assertNotEqual(res.returncode, 0)

    @unittest.skipIf(os.name == "nt", "POSIX common.sh 守卫仅在 Unix 运行")
    def test_verify_dist_tree_rejects_nested_symlink_and_fifo(self):
        tmp = self._tmp_root()
        clean = tmp / "clean"
        (clean / "sub").mkdir(parents=True)
        (clean / "sub" / "ok.txt").write_text("ok", encoding="utf-8")
        res = self._run_sh('verify_dist_tree "$2" 测试树', str(clean))
        self.assertEqual(res.returncode, 0, res.stderr)

        linked = tmp / "linked"
        (linked / "a" / "b").mkdir(parents=True)
        (linked / "a" / "b" / "sym").symlink_to(clean / "sub" / "ok.txt")
        res_link = self._run_sh('verify_dist_tree "$2" 测试树', str(linked))
        self.assertNotEqual(res_link.returncode, 0)
        self.assertIn("符号链接", res_link.stderr)

        fifo_dir = tmp / "fifo"
        fifo_dir.mkdir()
        os.mkfifo(fifo_dir / "pipe")
        res_fifo = self._run_sh('verify_dist_tree "$2" 测试树', str(fifo_dir))
        self.assertNotEqual(res_fifo.returncode, 0)
        self.assertIn("非常规文件", res_fifo.stderr)


if __name__ == "__main__":
    unittest.main()
