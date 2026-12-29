#!/usr/bin/env python3
"""build/ci-artifacts.py、windows-native.ps1 与 unix-go-test.sh 聚焦单元测试。"""
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import signal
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
MACOS_BUILD_SH_PATH = REPO_ROOT / "desktop" / "build-macos.sh"
COMMON_SH_PATH = REPO_ROOT / "build" / "lib" / "common.sh"
VECTORS_PATH = REPO_ROOT / "build" / "testdata" / "go-version-vectors.json"

_SPEC = importlib.util.spec_from_file_location("ci_artifacts", CI_ARTIFACTS_PATH)
ci_artifacts = importlib.util.module_from_spec(_SPEC)
_SPEC.loader.exec_module(ci_artifacts)

VALID_COMMIT = "a" * 40
OTHER_COMMIT = "b" * 40
TOOLCHAIN = "go1.27.5"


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


def _expected_release_names(version="v1.2.3"):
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
        f"displaykvm-desktop-{version}-darwin-arm64.tar.gz",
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
                sidecar = out_tar.with_name(out_tar.name + ".sha256")
                self.assertTrue(sidecar.is_file(), "pack_linux 必须生成 .tar.sha256 侧车校验文件")
                expected_digest = ci_artifacts.sha256_file(out_tar)
                self.assertEqual(sidecar.read_text(encoding="utf-8"), f"{expected_digest}  {out_tar.name}\n")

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
        self.assertFalse(out_tar.exists(), "pack_linux 中途失败必须清理半成品 .tar")
        self.assertFalse(out_tar.with_name(out_tar.name + ".sha256").exists())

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
        manifest = json.loads((out / "release-manifest.json").read_text(encoding="utf-8"))
        self.assertEqual(manifest["schema_version"], 1)
        self.assertEqual(manifest["repo"], ci_artifacts.DEFAULT_RELEASE_REPO)
        self.assertEqual(manifest["version"], "1.2.3")
        self.assertEqual(len(manifest["assets"]), 11)
        self.assertEqual([a["name"] for a in manifest["assets"]], sorted(a["name"] for a in manifest["assets"]))
        self.assertFalse((out / "release-manifest.json.sig").exists())

    def test_collect_release_signs_and_self_verifies_with_real_notices_and_enforces_require_signature(self):
        tmp = self._tmp_root()
        cands = tmp / "candidates"
        cands.mkdir()
        self._populate_candidates(cands, version="v1.2.3")

        # 1) --require-signature 且未设置私钥时阻断
        args_req = type("A", (), {
            "version": "v1.2.3",
            "expected_toolchain": TOOLCHAIN,
            "repo": "orzlees/display-kvm",
            "commit": VALID_COMMIT,
            "min_updater_version": "0.0.0",
            "key_id": "prod-2026-01",
            "notices_bin": None,
            "require_signature": True,
            "artifacts": str(cands),
            "output": str(tmp / "rel_req_fail"),
        })()
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop(ci_artifacts.SIGNING_PRIVATE_KEY_ENV, None)
            with self.assertRaisesRegex(RuntimeError, "require-signature"):
                ci_artifacts.collect_release(args_req)

        # 2) 设置 32B seed hex 私钥后使用真实 notices 编译产物签发并自动 verify-manifest 自验
        notices_bin = tmp / ("notices.exe" if os.name == "nt" else "notices")
        built = subprocess.run(
            ["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", str(notices_bin), "./packaging/notices"],
            cwd=str(REPO_ROOT),
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertEqual(built.returncode, 0, built.stderr)

        out_signed = tmp / "rel_signed"
        args_sign = type("A", (), {
            "version": "v1.2.3",
            "expected_toolchain": TOOLCHAIN,
            "repo": "orzlees/display-kvm",
            "commit": VALID_COMMIT,
            "min_updater_version": "v1.0.0",
            "key_id": "prod-2026-01",
            "notices_bin": str(notices_bin),
            "require_signature": True,
            "artifacts": str(cands),
            "output": str(out_signed),
        })()
        seed_hex = "0123456789abcdef" * 4
        with mock.patch.dict(os.environ, {ci_artifacts.SIGNING_PRIVATE_KEY_ENV: seed_hex}, clear=False):
            ci_artifacts.collect_release(args_sign)
        sig_doc = json.loads((out_signed / "release-manifest.json.sig").read_text(encoding="utf-8"))
        self.assertEqual(sig_doc["schema_version"], 1)
        self.assertEqual(sig_doc["key_id"], "prod-2026-01")
        self.assertEqual(sig_doc["algorithm"], "ed25519")
        self.assertTrue(len(sig_doc["signature"]) > 0)

    def test_sign_and_verify_cleans_up_sig_when_verify_fails(self):
        tmp = self._tmp_root()
        manifest_path = tmp / "release-manifest.json"
        manifest_path.write_text('{"schema_version":1}\n', encoding="utf-8")
        sig_path = tmp / "release-manifest.json.sig"
        fake_notices = tmp / "fake_notices.py"
        fake_notices.write_text(
            "#!/usr/bin/env python3\n"
            "import pathlib, sys\n"
            "if sys.argv[1] == 'sign-manifest':\n"
            "    out = pathlib.Path(sys.argv[sys.argv.index('--sig-out') + 1])\n"
            "    out.write_text('{\"bad\":true}\\n', encoding='utf-8')\n"
            "    print('pubkey_hex=' + 'a' * 64)\n"
            "    sys.exit(0)\n"
            "sys.stderr.write('simulated verify failure\\n')\n"
            "sys.exit(1)\n",
            encoding="utf-8",
        )
        os.chmod(fake_notices, 0o755)
        with self.assertRaisesRegex(RuntimeError, "verify-manifest 自验失败"):
            ci_artifacts.release_manifest.sign_and_verify_release_manifest(
                REPO_ROOT, manifest_path, sig_path, "prod-2026-01", str(fake_notices)
            )
        self.assertFalse(sig_path.exists(), "verify-manifest 失败后不得残留不可信 .sig 文件")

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
            bad_zip: [{"file": "displaykvmd.exe", "go_version": "go1.27.4"}],
            bad_tar: [{"file": "displaykvm", "go_version": "go1.28.0"}],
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
        self.assertIn(f"{bad_zip} | displaykvmd.exe | go1.27.4 | {TOOLCHAIN}", msg)
        self.assertIn(f"{bad_tar} | displaykvm | go1.28.0 | {TOOLCHAIN}", msg)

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


    def test_collect_release_and_write_manifest_reject_invalid_versions(self):
        bad_versions = [
            "v26.01",
            "1.2.3-rc_1",
            "18446744073709551616.0.0",
            "1.0.0-rc.18446744073709551616",
            "1.2.3-",
            "1.2.3-rc..1",
            "dev",
        ]
        for bad in bad_versions:
            with self.subTest(bad_version=bad):
                tmp = self._tmp_root()
                cands = tmp / "cands"
                cands.mkdir()
                with self.assertRaisesRegex(ValueError, "不是合法版本号"):
                    ci_artifacts.collect_release(type("A", (), {
                        "version": bad,
                        "expected_toolchain": None,
                        "artifacts": str(cands),
                        "output": str(tmp / "out1"),
                    })())
                with self.assertRaisesRegex(ValueError, "不是合法版本号"):
                    ci_artifacts.collect_release(type("A", (), {
                        "version": "v1.2.3",
                        "min_updater_version": bad,
                        "commit": VALID_COMMIT,
                        "expected_toolchain": None,
                        "artifacts": str(cands),
                        "output": str(tmp / "out2"),
                    })())
                with self.assertRaisesRegex(ValueError, "version 无效"):
                    ci_artifacts.write_and_sign_release_manifest(
                        REPO_ROOT, tmp, repo="orzlees/display-kvm", version=bad,
                        commit=VALID_COMMIT, min_updater_version="0.0.0", key_id="prod-2026-01",
                        notices_bin=None, require_signature=False, manifest_assets=[],
                    )
                with self.assertRaisesRegex(ValueError, "min_updater_version 无效"):
                    ci_artifacts.write_and_sign_release_manifest(
                        REPO_ROOT, tmp, repo="orzlees/display-kvm", version="v1.2.3",
                        commit=VALID_COMMIT, min_updater_version=bad, key_id="prod-2026-01",
                        notices_bin=None, require_signature=False, manifest_assets=[],
                    )

        # 确认合法 CalVer（含前导零）与 SemVer 均被放行，对齐 Go ParseVersion。
        for good in ("v26.01.05", "V26.1.5", "0.0.0", "1.2.3-rc.1", "0.0.1-candidate", "18446744073709551615.0.0", "1.2.3+build.sha"):
            with self.subTest(good_version=good):
                self.assertTrue(ci_artifacts.release_manifest._is_valid_version(good))

    def test_collect_release_rejects_mismatched_macos_001_version(self):
        tmp = self._tmp_root()
        cands = tmp / "candidates"
        cands.mkdir()
        for name in _expected_release_names(version="1.2.3"):
            if name == "displaykvm-desktop-1.2.3-darwin-arm64.tar.gz":
                name = "displaykvm-desktop-0.0.1-darwin-arm64.tar.gz"
            _build_release_archive(cands / name, [{"file": "displaykvm", "go_version": TOOLCHAIN}])
        args = type("A", (), {
            "version": "1.2.3",
            "expected_toolchain": TOOLCHAIN,
            "artifacts": str(cands),
            "output": str(tmp / "release"),
        })()
        with self.assertRaisesRegex(ValueError, "意外归档"):
            ci_artifacts.collect_release(args)


class VerifySourceRunTests(_TmpMixin, unittest.TestCase):
    def _make_fake_gh_api(self, tmp, runs_by_id):
        gh_path = tmp / "fake_gh_api.py"
        code = f"""#!/usr/bin/env python3
import json
import sys

runs = json.loads({json.dumps(runs_by_id)!r})
args = sys.argv[1:]
if len(args) == 2 and args[0] == "api" and args[1].startswith("repos/"):
    run_id = args[1].rsplit("/", 1)[-1]
    if run_id not in runs:
        sys.stderr.write("HTTP 404: Not Found\\n")
        sys.exit(1)
    print(json.dumps(runs[run_id]))
    sys.exit(0)
sys.stderr.write(f"unexpected args: {{args!r}}\\n")
sys.exit(2)
"""
        gh_path.write_text(code, encoding="utf-8")
        os.chmod(gh_path, 0o755)
        return str(gh_path)

    def test_verify_source_run_accepts_valid_candidate_run(self):
        tmp = self._tmp_root()
        gh = self._make_fake_gh_api(tmp, {
            "9002": {"id": 9002, "workflow_id": 42, "status": "in_progress", "conclusion": None, "event": "workflow_dispatch", "head_sha": OTHER_COMMIT},
            "9001": {"id": 9001, "workflow_id": 42, "status": "completed", "conclusion": "success", "event": "workflow_dispatch", "head_sha": VALID_COMMIT},
        })
        args = type("A", (), {
            "repo": "orzlee/displayKvm",
            "current_run_id": "9002",
            "source_run_id": "9001",
            "expected_commit": VALID_COMMIT,
            "gh": gh,
        })()
        ci_artifacts.verify_source_run(args)

    def test_verify_source_run_rejects_cross_commit_non_success_wrong_workflow_and_untrusted_event(self):
        bad_cases = [
            ("cross_commit", {"workflow_id": 42, "status": "completed", "conclusion": "success", "event": "workflow_dispatch", "head_sha": OTHER_COMMIT}, "head_sha"),
            ("conclusion_failure", {"workflow_id": 42, "status": "completed", "conclusion": "failure", "event": "workflow_dispatch", "head_sha": VALID_COMMIT}, "结论非成功"),
            ("status_in_progress", {"workflow_id": 42, "status": "in_progress", "conclusion": None, "event": "workflow_dispatch", "head_sha": VALID_COMMIT}, "状态未完成"),
            ("wrong_workflow_id", {"workflow_id": 99, "status": "completed", "conclusion": "success", "event": "workflow_dispatch", "head_sha": VALID_COMMIT}, "workflow_id"),
            ("untrusted_event_pr", {"workflow_id": 42, "status": "completed", "conclusion": "success", "event": "pull_request", "head_sha": VALID_COMMIT}, "触发事件不受信任"),
        ]
        for case_name, src_payload, expected_err in bad_cases:
            with self.subTest(case=case_name):
                tmp = self._tmp_root()
                gh = self._make_fake_gh_api(tmp, {
                    "9002": {"id": 9002, "workflow_id": 42},
                    "9001": src_payload,
                })
                args = type("A", (), {
                    "repo": "orzlee/displayKvm",
                    "current_run_id": "9002",
                    "source_run_id": "9001",
                    "expected_commit": VALID_COMMIT,
                    "gh": gh,
                })()
                with self.assertRaisesRegex(RuntimeError, expected_err):
                    ci_artifacts.verify_source_run(args)

        # 防止 Python True == 1 绕过 workflow_id 整数校验。
        tmp_bool = self._tmp_root()
        gh_bool = self._make_fake_gh_api(tmp_bool, {
            "9002": {"id": 9002, "workflow_id": 1},
            "9001": {"workflow_id": True, "status": "completed", "conclusion": "success", "event": "workflow_dispatch", "head_sha": VALID_COMMIT},
        })
        with self.assertRaisesRegex(RuntimeError, "workflow_id"):
            ci_artifacts.verify_source_run(type("A", (), {
                "repo": "orzlee/displayKvm",
                "current_run_id": "9002",
                "source_run_id": "9001",
                "expected_commit": VALID_COMMIT,
                "gh": gh_bool,
            })())

        tmp = self._tmp_root()
        with self.assertRaisesRegex(ValueError, "不能指向当前"):
            ci_artifacts.verify_source_run(type("A", (), {
                "repo": "orzlee/displayKvm",
                "current_run_id": "9001",
                "source_run_id": "9001",
                "expected_commit": VALID_COMMIT,
                "gh": "gh",
            })())


class PublishReleaseStateMachineTests(_TmpMixin, unittest.TestCase):
    def _prepare_release_dir(
        self,
        tmp,
        *,
        version="v1.2.3",
        repo="orzlees/display-kvm",
        commit=VALID_COMMIT,
        with_sig=False,
    ):
        rel_dir = tmp / "ci-release"
        rel_dir.mkdir()
        names = _expected_release_names(version=version)
        assets = {}
        manifest_assets = []
        for name in sorted(names):
            arc = rel_dir / name
            sidecar = _build_release_archive(arc, [{"file": "displaykvm", "go_version": TOOLCHAIN}])
            assets[arc.name] = arc.stat().st_size
            assets[sidecar.name] = sidecar.stat().st_size
            manifest_assets.append({
                "name": arc.name,
                "size": arc.stat().st_size,
                "sha256": ci_artifacts.sha256_file(arc),
            })
        manifest_doc = {
            "schema_version": 1,
            "repo": repo,
            "version": version,
            "commit": commit,
            "published_at": "2026-02-01T10:00:00Z",
            "min_updater_version": "0.0.0",
            "assets": manifest_assets,
        }
        manifest_path = rel_dir / "release-manifest.json"
        manifest_path.write_text(json.dumps(manifest_doc, indent=2) + "\n", encoding="utf-8")
        assets[manifest_path.name] = manifest_path.stat().st_size
        if with_sig:
            sig_doc = {
                "schema_version": 1,
                "key_id": "prod-2026-01",
                "algorithm": "ed25519",
                "signature": "A" * 86 + "==",
            }
            sig_path = rel_dir / "release-manifest.json.sig"
            sig_path.write_text(json.dumps(sig_doc, indent=2) + "\n", encoding="utf-8")
            assets[sig_path.name] = sig_path.stat().st_size
        (rel_dir / "RELEASE-NOTES.txt").write_text("notes\n", encoding="utf-8")
        return rel_dir, assets

    def _run_publish(
        self,
        tmp,
        state,
        *,
        tag="v1.2.3",
        version=None,
        repo="orzlees/display-kvm",
        commit=VALID_COMMIT,
        release_dir=None,
        require_signature=False,
    ):
        eff_version = tag if version is None else version
        if release_dir is None:
            release_dir, _ = self._prepare_release_dir(tmp, version=eff_version, repo=repo, commit=commit)
        state_path = tmp / "gh_state.json"
        log_path = tmp / "gh_calls.json"
        gh_path = tmp / "fake_gh.py"
        state_path.write_text(json.dumps(state), encoding="utf-8")
        _create_fake_gh(gh_path, state_path, log_path)
        args = type("A", (), {
            "tag": tag,
            "version": eff_version,
            "repo": repo,
            "commit": commit,
            "release_dir": str(release_dir),
            "require_signature": require_signature,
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
        self.assertEqual(len(final_state["release"]["assets"]), 23)

    def test_publish_with_signature_uploads_24_assets_and_enforces_require_signature(self):
        tmp_ok = self._tmp_root()
        rel_dir, local_sizes = self._prepare_release_dir(tmp_ok, with_sig=True)
        self.assertEqual(len(local_sizes), 24)
        err, calls, final_state = self._run_publish(
            tmp_ok, {"release": None}, release_dir=rel_dir, require_signature=True
        )
        self.assertIsNone(err)
        self.assertEqual([c[1] for c in calls], ["view", "create", "view", "edit"])
        self.assertEqual(len(final_state["release"]["assets"]), 24)

        tmp_missing_sig = self._tmp_root()
        rel_no_sig, _ = self._prepare_release_dir(tmp_missing_sig, with_sig=False)
        err2, calls2, _ = self._run_publish(
            tmp_missing_sig, {"release": None}, release_dir=rel_no_sig, require_signature=True
        )
        self.assertIsInstance(err2, ValueError)
        self.assertIn("release-manifest.json.sig", str(err2))
        self.assertEqual(calls2, [])

    def test_publish_rejects_unknown_file_and_manifest_tamper_or_commit_mismatch(self):
        # 1) 未知文件拒收（目录白名单）
        tmp1 = self._tmp_root()
        rel1, _ = self._prepare_release_dir(tmp1)
        (rel1 / "unexpected.txt").write_text("oops\n", encoding="utf-8")
        err1, calls1, _ = self._run_publish(tmp1, {"release": None}, release_dir=rel1)
        self.assertIsInstance(err1, ValueError)
        self.assertIn("未知文件", str(err1))
        self.assertEqual(calls1, [])

        # 2) manifest commit 与发布目标 commit 不一致拦截
        tmp2 = self._tmp_root()
        rel2, _ = self._prepare_release_dir(tmp2, commit=OTHER_COMMIT)
        err2, calls2, _ = self._run_publish(tmp2, {"release": None}, commit=VALID_COMMIT, release_dir=rel2)
        self.assertIsInstance(err2, ValueError)
        self.assertIn("commit", str(err2))
        self.assertEqual(calls2, [])

        # 3) manifest 资产摘要被篡改拦截
        tmp3 = self._tmp_root()
        rel3, _ = self._prepare_release_dir(tmp3)
        m_path = rel3 / "release-manifest.json"
        m_doc = json.loads(m_path.read_text(encoding="utf-8"))
        m_doc["assets"][0]["sha256"] = "0" * 64
        m_path.write_text(json.dumps(m_doc, indent=2) + "\n", encoding="utf-8")
        err3, calls3, _ = self._run_publish(tmp3, {"release": None}, release_dir=rel3)
        self.assertIsInstance(err3, ValueError)
        self.assertIn("资产元数据", str(err3))
        self.assertEqual(calls3, [])

    def test_publish_rejects_manifest_and_sig_schema_drift_before_gh(self):
        cases = [
            ("manifest_schema_bool_true", False, lambda m, _: m.__setitem__("schema_version", True), "schema_version"),
            ("sig_schema_bool_true", True, lambda _, s: s.__setitem__("schema_version", True), "schema_version"),
            ("sig_invalid_base64", True, lambda _, s: s.__setitem__("signature", "not-valid-base64!!!"), "Base64"),
            ("sig_non_64b_base64", True, lambda _, s: s.__setitem__("signature", "AAAA"), "64 字节"),
            ("sig_non_canonical_padding_bits", True, lambda _, s: s.__setitem__("signature", "A" * 85 + "B=="), "填充位"),
            ("manifest_missing_published_at", False, lambda m, _: m.pop("published_at"), "字段与契约不符"),
            ("manifest_extra_unknown_key", False, lambda m, _: m.__setitem__("evil_extra", 1), "字段与契约不符"),
            ("sig_extra_unknown_key", True, lambda _, s: s.__setitem__("evil_extra", 1), "字段与契约不符"),
            ("manifest_min_ver_two_parts", False, lambda m, _: m.__setitem__("min_updater_version", "v26.01"), "min_updater_version"),
            ("manifest_min_ver_underscore", False, lambda m, _: m.__setitem__("min_updater_version", "1.2.3-rc_1"), "min_updater_version"),
            ("manifest_min_ver_uint64_overflow", False, lambda m, _: m.__setitem__("min_updater_version", "18446744073709551616.0.0"), "min_updater_version"),
            ("manifest_min_ver_pre_uint64_overflow", False, lambda m, _: m.__setitem__("min_updater_version", "1.0.0-rc.18446744073709551616"), "min_updater_version"),
            ("manifest_min_ver_non_ascii_digit", False, lambda m, _: m.__setitem__("min_updater_version", "1.2.٣"), "min_updater_version"),
            ("manifest_version_two_parts", False, lambda m, _: m.__setitem__("version", "v26.01"), "version 无效"),
            ("manifest_version_underscore", False, lambda m, _: m.__setitem__("version", "1.2.3-rc_1"), "version 无效"),
            ("manifest_version_uint64_overflow", False, lambda m, _: m.__setitem__("version", "18446744073709551616.0.0"), "version 无效"),
        ]
        for case_name, with_sig, mutator, expected_msg in cases:
            with self.subTest(case=case_name):
                tmp = self._tmp_root()
                rel_dir, _ = self._prepare_release_dir(tmp, with_sig=with_sig)
                m_path = rel_dir / "release-manifest.json"
                s_path = rel_dir / "release-manifest.json.sig"
                m_doc = json.loads(m_path.read_text(encoding="utf-8"))
                s_doc = json.loads(s_path.read_text(encoding="utf-8")) if with_sig else None
                mutator(m_doc, s_doc)
                m_path.write_text(json.dumps(m_doc, indent=2) + "\n", encoding="utf-8")
                if with_sig:
                    s_path.write_text(json.dumps(s_doc, indent=2) + "\n", encoding="utf-8")
                err, calls, _ = self._run_publish(tmp, {"release": None}, release_dir=rel_dir, require_signature=with_sig)
                self.assertIsInstance(err, ValueError)
                self.assertIn(expected_msg, str(err))
                self.assertEqual(calls, [])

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
        rel_dir, local_sizes = self._prepare_release_dir(tmp, version="v1.2.3-rc.1")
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

    def test_cross_version_forgery_blocks_before_gh_calls(self):
        # 1) --version 与 --tag 不一致
        tmp1 = self._tmp_root()
        rel_dir1, _ = self._prepare_release_dir(tmp1, version="0.0.1-candidate")
        err1, calls1, _ = self._run_publish(
            tmp1, {"release": None}, tag="v1.2.3", version="0.0.1-candidate", release_dir=rel_dir1
        )
        self.assertIsInstance(err1, ValueError)
        self.assertIn("拒绝跨版本发布", str(err1))
        self.assertEqual(calls1, [])

        # 2) --version == --tag 但 ci-release 内实际归档为另一版本（伪造归档目录）
        tmp2 = self._tmp_root()
        rel_dir2, _ = self._prepare_release_dir(tmp2, version="0.0.1-candidate")
        err2, calls2, _ = self._run_publish(
            tmp2, {"release": None}, tag="v1.2.3", version="v1.2.3", release_dir=rel_dir2
        )
        self.assertIsInstance(err2, ValueError)
        self.assertIn("归档与版本 v1.2.3 不匹配", str(err2))
        self.assertEqual(calls2, [])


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
                return not (maj < 1 or (maj == 1 and min_ < 27) or (maj == 1 and min_ == 27 and pat < 5))
            m = pre_re.match(ver)
            if m:
                maj, min_ = int(m.group(1)), int(m.group(2))
                return not (maj < 1 or (maj == 1 and min_ < 28))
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
            ("C:/Users/alice/repo/a.go:42: boom", "C:/Users/alice"),
            (r"\\host\share\repo\a.go:19: denied", r"\\host\share"),
            ("open /home/bob/project/config.json: denied", "/home/bob"),
            ("owner S-1-5-21-123456789-987654321-111111-1001 mismatch", "S-1-5-21-"),
            ("Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.secret", "eyJhbGciOiJIUzI1NiJ9"),
            ("header token=my-super-secret-value cookie: session=abc", "my-super-secret-value"),
        ]
        for raw_line, forbidden in samples:
            with self.subTest(forbidden=forbidden):
                redacted = apply_ps_redaction(raw_line)
                self.assertNotIn(forbidden, redacted)
        self.assertIn(":42:", apply_ps_redaction("C:/Users/alice/repo/a.go:42: boom"))
        self.assertIn(":19:", apply_ps_redaction(r"\\host\share\repo\a.go:19: denied"))
        self.assertEqual(apply_ps_redaction("see https://example.com/a/b"), "see https://example.com/a/b")

    def test_gitattributes_lf_and_binary_rules(self):
        gitattributes_path = REPO_ROOT / ".gitattributes"
        self.assertTrue(gitattributes_path.is_file(), "根目录缺少 .gitattributes")
        lines = [line.strip() for line in gitattributes_path.read_text(encoding="utf-8").splitlines() if line.strip() and not line.strip().startswith("#")]
        self.assertIn("* text=auto eol=lf", lines)
        for ext in ("png", "ico", "icns", "syso", "jpg", "jpeg", "gif", "webp", "woff", "woff2", "ttf", "otf", "pdf", "zip", "gz", "exe", "dll"):
            with self.subTest(ext=ext):
                self.assertIn(f"*.{ext} binary", lines)

    def test_windows_native_vet_logs_isolated(self):
        raw = WINDOWS_PS1_PATH.read_bytes()
        self.assertEqual(raw[:3], b"\xef\xbb\xbf", "windows-native.ps1 必须保留 UTF-8 BOM")
        text = raw.decode("utf-8-sig")
        self.assertIn("$rootVetLog = Join-Path $testLogDirectory 'root-vet.log'", text)
        self.assertIn("$desktopVetLog = Join-Path $testLogDirectory 'desktop-vet.log'", text)
        self.assertIn("go vet ./cmd/... ./internal/... ./packaging/... 2>&1 | Tee-Object -FilePath $rootVetLog", text)
        self.assertIn("go -C desktop vet ./... 2>&1 | Tee-Object -FilePath $desktopVetLog", text)
        self.assertIn("Write-TestFailureAnnotation -Phase 'root-vet' -LogPath $rootVetLog", text)
        self.assertIn("Write-TestFailureAnnotation -Phase 'desktop-vet' -LogPath $desktopVetLog", text)
        self.assertNotIn("Tee-Object -FilePath $rootTestLog -Append", text)
        self.assertNotIn("Tee-Object -FilePath $desktopTestLog -Append", text)

    def test_write_test_failure_annotation_dual_track(self):
        raw = WINDOWS_PS1_PATH.read_bytes()
        self.assertEqual(raw[:3], b"\xef\xbb\xbf", "windows-native.ps1 必须保留 UTF-8 BOM")
        text = raw.decode("utf-8-sig")

        fn_start = text.index("function Write-TestFailureAnnotation {")
        fn_end = text.index("\n$stepPhase = 'toolchain'", fn_start)
        fn_body = text[fn_start:fn_end]

        # 构造共享夹具：40 组双行失败（含 %、中文及多换行特征）+ 状态机边界样本 + 正斜杠路径。
        log_lines = [
            "FAIL\tgithub.com/orzlee/displayKvm/pkg1\t0.10s",
            "ok  \tgithub.com/orzlee/displayKvm/pkg2\t0.05s",
            "127.0.0.1:8080: ok",
            "    --- FAIL: TestOuter/Sub (0.01s)",
            "    sub_test.go:18: C:/Users/alice/repo/a.go:42: boom 100% 中文异常",
            "# github.com/orzlee/displayKvm/pkg3",
            "pkg3/a.go:10:2: undefined: missing",
            "panic: fatal %100 中文崩塌",
            "goroutine 1 [running]:",
            "\ta.go:42 +0x1a",
            "=== RUN   TestIgnored",
            "    --- PASS: TestIgnored (0.00s)",
            "FAIL",
        ]
        for i in range(40):
            log_lines.append(f"    --- FAIL: TestOverflow{i:02d}/中文%25子用例_{i:02d} (0.01s)")
            log_lines.append(f"    overflow_{i:02d}_test.go:{i + 1}: 失败详情%100%中文" + ("测试" * 40))

        tmp = self._tmp_root()
        log_file = tmp / "windows-test.log"
        log_file.write_text("\n".join(log_lines) + "\n", encoding="utf-8")

        # 双轨公共门禁：剥离注释与字面量字符串，确保有/无解释器轨道均拦截 PS7+ 专属语法。
        def strip_ps_strings_and_comments(src):
            out = []
            for line in src.splitlines():
                i = 0
                while i < len(line):
                    ch = line[i]
                    if ch == "#":
                        break
                    if ch == "'":
                        i += 1
                        while i < len(line):
                            if line[i] == "'":
                                if i + 1 < len(line) and line[i + 1] == "'":
                                    i += 2
                                    continue
                                i += 1
                                break
                            i += 1
                        out.append(" '' ")
                        continue
                    if ch == '"':
                        i += 1
                        while i < len(line):
                            if line[i] == "`":
                                i += 2
                                continue
                            if line[i] == '"':
                                i += 1
                                break
                            i += 1
                        out.append(' "" ')
                        continue
                    out.append(ch)
                    i += 1
                out.append("\n")
            return "".join(out)

        code_only = strip_ps_strings_and_comments(fn_body)
        for bad_op in ("??", "?.", "&&", "||"):
            self.assertNotIn(bad_op, code_only, f"Write-TestFailureAnnotation 禁用 PS7+ 运算符 {bad_op}")
        self.assertIsNone(re.search(r"(?<!\$)\?\s+[^:]+\s*:", code_only), "禁用 PS7+ 三元运算符 ?:")

        ps_bin = shutil.which("pwsh") or (shutil.which("powershell") if os.name == "nt" else None)
        if ps_bin:
            runner_script = (
                "Set-StrictMode -Version Latest\n"
                "$ErrorActionPreference = 'Stop'\n"
                "[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n"
                "$OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n"
                + fn_body
                + f"\nWrite-TestFailureAnnotation -Phase 'root' -LogPath '{str(log_file).replace(chr(39), chr(39)*2)}' -TestExitCode 1\n"
            )
            proc = subprocess.run([ps_bin, "-NoProfile", "-Command", runner_script], text=True, encoding="utf-8", capture_output=True, check=False)
            self.assertEqual(proc.returncode, 0, f"ps execution failed: stderr={proc.stderr}")
            annotation = proc.stdout.strip()
            self.assertTrue(annotation.startswith("::error title=Windows root go test::"), annotation[:120])
            self.assertLess(len(annotation.encode("utf-8")), 8192)
            unescaped = annotation.split("::", 2)[2].replace("%0A", "\n").replace("%0D", "\r").replace("%25", "%")
            m = re.search(r"共 (\d+) 行失败摘要，已显示前 (\d+) 行", unescaped)
            self.assertIsNotNone(m, f"超长失败日志必须含截断计数提示: {unescaped[-200:]}")
            total, shown = int(m.group(1)), int(m.group(2))
            self.assertLess(shown, total)
            summary_marker = "\n失败摘要：\n"
            tail_marker = "\n末尾（至多六行）：\n"
            summary_start = unescaped.find(summary_marker)
            tail_start = unescaped.find(tail_marker)
            self.assertNotEqual(summary_start, -1, f"缺少失败摘要段标记: {unescaped[:200]}")
            self.assertNotEqual(tail_start, -1, f"缺少末尾段标记: {unescaped[-200:]}")
            self.assertLess(summary_start + len(summary_marker), tail_start, "失败摘要段与末尾段顺序错误")
            summary_section = unescaped[summary_start + len(summary_marker):tail_start]
            self.assertIn("FAIL\tgithub.com/orzlee/displayKvm/pkg1", summary_section)
            self.assertIn("    --- FAIL: TestOuter/Sub", summary_section)
            self.assertIn("# github.com/orzlee/displayKvm/pkg3", summary_section)
            self.assertIn("\ta.go:42 +0x1a", summary_section)
            self.assertNotIn("127.0.0.1:8080: ok", summary_section)
            self.assertNotIn("C:/Users/alice", unescaped)
            self.assertIn(":42:", summary_section)
            return

        # 无 pwsh 环境：在剥离注释后的 code_only 上核验真实常量/兜底语句 + 提取字面量正则做 Python 等价仿真对拍。
        for marker in ("UTF8.GetByteCount", "8192", "IsHighSurrogate", "Resolve-Path", "0xC0", "EndsWith"):
            self.assertIn(marker, code_only, f"Write-TestFailureAnnotation 代码体缺少关键实现：{marker}")
        m_max = re.search(r"\$maxBytes\s*=\s*(\d+)", code_only)
        self.assertIsNotNone(m_max, "缺少 $maxBytes 常量定义")
        max_bytes = int(m_max.group(1))
        self.assertLessEqual(max_bytes, 8191, f"$maxBytes={max_bytes} 不得超过 8191")
        self.assertRegex(code_only, r"UTF8\.GetByteCount\(\$finalLine\)\s*-ge\s*8192")
        self.assertRegex(code_only, r"\$limit\s*=\s*8191\b")

        # 提取脱敏正则、首错正则与状态机正则。
        redactions = re.findall(r"\[regex\]::Replace\(\$excerpt,\s*'((?:''|[^'])*)',\s*'((?:''|[^'])*)'\)", fn_body)
        self.assertGreaterEqual(len(redactions), 7)

        m_first = re.search(r"\$firstError\.Count -eq 0 -and \$rawLine -match '([^']+)'", fn_body)
        m_fail_pkg = re.search(r"if \(\$rawLine -match '([^']+)'\)", fn_body)
        m_fail_head = re.search(r"\} elseif \(\$rawLine -match '([^']+)'\) \{\s*\$totalSummaryLines\+\+", fn_body)
        m_boundary = re.search(r"\} elseif \(\$rawLine -cmatch '([^']+)'\) \{\s*\$needSummaryDetail = \$false", fn_body)
        m_detail = re.search(r"\} elseif \(\$needSummaryDetail -and \$rawLine -match '([^']+)'\)", fn_body)
        self.assertIsNotNone(m_first)
        self.assertIsNotNone(m_fail_pkg)
        self.assertIsNotNone(m_fail_head)
        self.assertIsNotNone(m_boundary)
        self.assertIsNotNone(m_detail)

        re_first = re.compile(m_first.group(1))
        re_fail_pkg = re.compile(m_fail_pkg.group(1))
        re_fail_head = re.compile(m_fail_head.group(1))
        re_boundary = re.compile(m_boundary.group(1))
        re_detail = re.compile(m_detail.group(1))
        self.assertIsNone(re_boundary.search("OK something"))

        def redact_line(raw_l):
            if len(raw_l) > 16384:
                raw_l = raw_l[:16384]
            ex = raw_l
            for pat, rep in redactions:
                ex = re.sub(pat.replace("''", "'"), re.sub(r"\$(\d+)", r"\\\1", rep.replace("''", "'")), ex)
            if len(ex) > 160:
                ex = ex[:157] + "..."
            return ex

        def esc(s):
            return s.replace("%", "%25").replace("\r", "%0D").replace("\n", "%0A")

        def utf8_len(s):
            return len(s.encode("utf-8"))

        first_error = []
        failed_summary = []
        total_summary = 0
        need_detail = False
        tail = []
        for line in log_lines:
            ex = redact_line(line)
            if len(tail) == 6:
                tail.pop(0)
            tail.append(ex)
            if (0 < len(first_error) < 8) or (len(first_error) == 0 and re_first.search(line)):
                first_error.append(ex)
            if re_fail_pkg.search(line):
                total_summary += 1
                if len(failed_summary) < 256:
                    failed_summary.append(ex)
                need_detail = False
            elif re_fail_head.search(line):
                total_summary += 1
                if len(failed_summary) < 256:
                    failed_summary.append(ex)
                need_detail = True
            elif re_boundary.search(line):
                need_detail = False
            elif need_detail and re_detail.search(line):
                total_summary += 1
                if len(failed_summary) < 256:
                    failed_summary.append(ex)
                need_detail = False

        # 验证状态机精确捕获与排除规则。
        self.assertGreater(len(first_error), 0)
        self.assertIn("FAIL\tgithub.com/orzlee/displayKvm/pkg1\t0.10s", failed_summary)
        self.assertIn("    --- FAIL: TestOuter/Sub (0.01s)", failed_summary)
        self.assertIn("# github.com/orzlee/displayKvm/pkg3", failed_summary)
        self.assertIn("\ta.go:42 +0x1a", failed_summary)
        self.assertFalse(any("127.0.0.1:8080: ok" in item for item in failed_summary))
        self.assertFalse(any("C:/Users/alice" in item for item in failed_summary))
        self.assertTrue(any(":42:" in item and "<redacted-path>" in item for item in failed_summary))
        self.assertEqual(total_summary, 7 + 80)

        # 使用从代码体提取的真实 max_bytes 验证 UTF-8 字节预算与截断计数一致（严格 < 8192 字节）。
        prefix = "::error title=Windows root go test::"
        header_esc = esc("root go test exit code 1")
        first_header_esc = esc("\n首个错误及上下文：\n")
        summary_header_esc = esc("\n失败摘要：\n")
        tail_header_esc = esc("\n末尾（至多六行）：\n")
        nl_esc = "%0A"
        trunc_worst_bytes = 3 + utf8_len(esc(f"...（共 {total_summary} 行失败摘要，已显示前 {total_summary} 行，完整日志见当前步骤日志）"))
        base_bytes = utf8_len(prefix) + utf8_len(header_esc)
        tail_esc = [esc(x) for x in tail]
        tail_bytes = utf8_len(tail_header_esc) + utf8_len(nl_esc.join(tail_esc)) if tail_esc else 0
        first_header_bytes = utf8_len(first_header_esc)
        reserve_summary = utf8_len(summary_header_esc) + trunc_worst_bytes
        first_budget = max_bytes - base_bytes - tail_bytes - reserve_summary
        first_esc = []
        used_first = 0
        for item in first_error:
            ie = esc(item)
            add = (3 if first_esc else 0) + utf8_len(ie)
            if (not first_esc or first_header_bytes + used_first + add <= first_budget) and base_bytes + tail_bytes + first_header_bytes + used_first + add <= max_bytes:
                first_esc.append(ie)
                used_first += add
            else:
                break
        first_bytes = first_header_bytes + used_first if first_esc else 0
        remaining = max_bytes - base_bytes - first_bytes - tail_bytes - utf8_len(summary_header_esc)
        shown = []
        shown_bytes = 0
        for item in failed_summary:
            ie = esc(item)
            add = (3 if shown else 0) + utf8_len(ie)
            need_trunc = trunc_worst_bytes if (len(shown) + 1) < total_summary else 0
            if shown_bytes + add + need_trunc <= remaining:
                shown.append(ie)
                shown_bytes += add
            else:
                break
        self.assertLess(len(shown), total_summary)
        parts = [header_esc]
        if first_esc:
            parts.append(first_header_esc + nl_esc.join(first_esc))
        trunc_note = f"...（共 {total_summary} 行失败摘要，已显示前 {len(shown)} 行，完整日志见当前步骤日志）"
        parts.append(summary_header_esc + nl_esc.join(shown) + nl_esc + esc(trunc_note))
        if tail_esc:
            parts.append(tail_header_esc + nl_esc.join(tail_esc))
        final_line = prefix + "".join(parts)
        self.assertLess(utf8_len(final_line), 8192)
        self.assertIn(f"共 {total_summary} 行失败摘要，已显示前 {len(shown)} 行", final_line)

    @unittest.skipIf(os.name == "nt", "unix-go-test.sh 仅在 Unix 运行")
    def test_unix_go_test_rejects_mismatched_displaykvm_go_version(self):
        tmp = self._tmp_root()
        bin_dir = tmp / "bin"
        bin_dir.mkdir()
        fake_go = bin_dir / "go"
        fake_go.write_text("#!/bin/sh\nif [ \"$1\" = env ] && [ \"$2\" = GOVERSION ]; then echo go1.27.5; exit 0; fi\nexit 99\n", encoding="utf-8")
        os.chmod(fake_go, 0o755)
        env = os.environ.copy()
        env["PATH"] = f"{bin_dir}{os.pathsep}{env['PATH']}"
        env["DISPLAYKVM_GO_VERSION"] = "go1.28.0"
        proc = subprocess.run(
            ["bash", str(UNIX_GO_TEST_PATH), "--mode", "macos", "--offline"],
            env=env,
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("DISPLAYKVM_GO_VERSION", proc.stderr)


_FORBIDDEN_TMP_VAR_RE = re.compile(r"(?:^|[=:])/(?:tmp|var)(?:/|$)")


def _extract_mktemp_commands(line):
    """提取单行 shell 语句中的全部 mktemp 参数列表，区分双引号字面量与命令替换并处理 $(mktemp ...) 粘连。"""
    invocations = []
    n = len(line)
    # 栈元素为 [mode, paren_depth]：
    # mode 取值 "cmd"（顶层）、"subst_paren"（$(...)）、"subst_backtick"（`...`）、"dq"（双引号字面量）、"sq"（单引号字面量）。
    stack = [["cmd", 0]]
    escaped = False
    i = 0

    def _is_word_delim(ch):
        return ch.isspace() or ch in ";|&()`"

    def _in_cmd_context():
        return stack[-1][0] in ("cmd", "subst_paren", "subst_backtick")

    while i < n:
        ch = line[i]
        mode = stack[-1][0]

        if escaped:
            escaped = False
            i += 1
            continue

        if mode == "sq":
            if ch == "'":
                stack.pop()
            i += 1
            continue

        if ch == "\\":
            escaped = True
            i += 1
            continue

        if mode == "dq":
            if ch == '"':
                stack.pop()
                i += 1
                continue
            if ch == "$" and i + 1 < n and line[i + 1] == "(":
                stack.append(["subst_paren", 0])
                i += 2
                continue
            if ch == "`":
                stack.append(["subst_backtick", 0])
                i += 1
                continue
            i += 1
            continue

        # 以下处于命令上下文（"cmd" / "subst_paren" / "subst_backtick"）。
        if ch == "#" and (i == 0 or line[i - 1].isspace()):
            break
        if ch == "'":
            stack.append(["sq", 0])
            i += 1
            continue
        if ch == '"':
            stack.append(["dq", 0])
            i += 1
            continue
        if ch == "$" and i + 1 < n and line[i + 1] == "(":
            stack.append(["subst_paren", 0])
            i += 2
            continue
        if ch == "`":
            if mode == "subst_backtick":
                stack.pop()
            else:
                stack.append(["subst_backtick", 0])
            i += 1
            continue
        if mode == "subst_paren":
            if ch == "(":
                stack[-1][1] += 1
                i += 1
                continue
            if ch == ")":
                if stack[-1][1] == 0:
                    stack.pop()
                else:
                    stack[-1][1] -= 1
                i += 1
                continue

        is_cmd_start = (i == 0 or _is_word_delim(line[i - 1]))
        if _in_cmd_context() and is_cmd_start and line.startswith("mktemp", i):
            after = i + len("mktemp")
            if after == n or _is_word_delim(line[after]):
                # 向后扫描至命令结束边界，保留引号/转义并跟踪 $(...) 嵌套深度。
                j = after
                seg_stack = [["cmd", 0]]
                seg_escaped = False
                while j < n:
                    c = line[j]
                    seg_mode = seg_stack[-1][0]
                    if seg_escaped:
                        seg_escaped = False
                        j += 1
                        continue
                    if seg_mode == "sq":
                        if c == "'":
                            seg_stack.pop()
                        j += 1
                        continue
                    if c == "\\":
                        seg_escaped = True
                        j += 1
                        continue
                    if seg_mode == "dq":
                        if c == '"':
                            seg_stack.pop()
                        elif c == "$" and j + 1 < n and line[j + 1] == "(":
                            seg_stack.append(["subst_paren", 0])
                            j += 2
                            continue
                        elif c == "`":
                            seg_stack.append(["subst_backtick", 0])
                        j += 1
                        continue
                    if c == "'":
                        seg_stack.append(["sq", 0])
                        j += 1
                        continue
                    if c == '"':
                        seg_stack.append(["dq", 0])
                        j += 1
                        continue
                    if c == "$" and j + 1 < n and line[j + 1] == "(":
                        seg_stack.append(["subst_paren", 0])
                        j += 2
                        continue
                    if c == "`":
                        if seg_mode == "subst_backtick":
                            seg_stack.pop()
                            j += 1
                            continue
                        if len(seg_stack) == 1:
                            break
                        seg_stack.append(["subst_backtick", 0])
                        j += 1
                        continue
                    if c == "(":
                        if seg_mode == "subst_paren":
                            seg_stack[-1][1] += 1
                        elif len(seg_stack) == 1:
                            break
                        j += 1
                        continue
                    if c == ")":
                        if seg_mode == "subst_paren":
                            if seg_stack[-1][1] == 0:
                                seg_stack.pop()
                            else:
                                seg_stack[-1][1] -= 1
                            j += 1
                            continue
                        if len(seg_stack) == 1:
                            break
                    if len(seg_stack) == 1:
                        if c in ";|&":
                            break
                        if c == "#" and (j == after or line[j - 1].isspace()):
                            break
                    j += 1
                raw_args = line[after:j].strip()
                invocations.append(shlex.split(raw_args, posix=True))
                i = j
                continue
        i += 1
    return invocations


def _validate_mktemp_args(args):
    """校验单次 mktemp 调用参数：禁 -t/--tmpdir、禁字面量 /tmp 或 /var（含 -- 之后与 -p）、禁无模板且须以 .XXXXXX 结尾。"""
    errors = []
    positionals = []
    after_double_dash = False
    skip_next_as_dir = False
    for tok in args:
        if _FORBIDDEN_TMP_VAR_RE.search(tok):
            errors.append(f"禁止字面量 /tmp 或 /var 路径: {tok!r}")
        if skip_next_as_dir:
            skip_next_as_dir = False
            continue
        if after_double_dash:
            positionals.append(tok)
            continue
        if tok == "--":
            after_double_dash = True
            continue
        if tok == "-t" or (tok.startswith("-") and not tok.startswith("--") and "t" in tok[1:]):
            errors.append(f"禁止使用 -t 参数: {args!r}")
        if tok == "--tmpdir" or tok.startswith("--tmpdir="):
            errors.append(f"禁止使用 --tmpdir 参数: {args!r}")
            continue
        if tok == "-p" or (tok.startswith("-") and not tok.startswith("--") and tok.endswith("p")):
            skip_next_as_dir = True
            continue
        if tok.startswith("-p") and len(tok) > 2:
            if _FORBIDDEN_TMP_VAR_RE.search(tok[2:]):
                errors.append(f"禁止字面量 /tmp 或 /var 路径: {tok!r}")
            continue
        if not tok.startswith("-"):
            positionals.append(tok)
    if not positionals:
        errors.append(f"禁止无模板 mktemp 调用: {args!r}")
    elif not any(re.search(r"\.X{6}$", p) for p in positionals):
        errors.append(f"mktemp 模板必须以 .XXXXXX 结尾: {args!r}")
    return errors


def _extract_macos_notices_snippet():
    """从 desktop/build-macos.sh 真实提取 notices_tmp 清理 trap 与目录创建/校验语句。"""
    text = MACOS_BUILD_SH_PATH.read_text(encoding="utf-8")
    exit_trap_m = re.search(r"^trap '.*notices_tmp.*' 0$", text, re.MULTILINE)
    int_trap_m = re.search(r"^trap 'exit 130' INT$", text, re.MULTILINE)
    term_trap_m = re.search(r"^trap 'exit 143' TERM HUP$", text, re.MULTILINE)
    base_m = re.search(r"^notices_base=\$\(.+$", text, re.MULTILINE)
    tmp_m = re.search(r"^notices_tmp=\$\(.+$", text, re.MULTILINE)
    check_m = re.search(r'^no_links "\$notices_tmp"$', text, re.MULTILINE)
    if not all((exit_trap_m, int_trap_m, term_trap_m, base_m, tmp_m, check_m)):
        raise AssertionError("无法从 desktop/build-macos.sh 提取完整的 notices_tmp / trap 片段")
    return {
        "exit_trap": exit_trap_m.group(0),
        "int_trap": int_trap_m.group(0),
        "term_trap": term_trap_m.group(0),
        "notices_base": base_m.group(0),
        "notices_tmp": tmp_m.group(0),
        "no_links": check_m.group(0),
    }


class CommonSHGuardTests(_TmpMixin, unittest.TestCase):
    def _run_sh(self, body, *args, env=None):
        return subprocess.run(
            ["/bin/sh", "-c", f'. "$1" && {body}', "common-sh-test", str(COMMON_SH_PATH), *args],
            env=env,
            text=True,
            capture_output=True,
            check=False,
        )

    def test_shell_scripts_mktemp_physical_template_guard(self):
        # 变异自检，确保提取器与校验器不会因 $(mktemp ...) 粘连、双引号文本或选项绕过而误报/漏检。
        self.assertEqual(
            _extract_mktemp_commands('notices_tmp=$(mktemp -d "${notices_base%/}/displaykvm-notices.XXXXXX")'),
            [["-d", "${notices_base%/}/displaykvm-notices.XXXXXX"]],
        )
        self.assertEqual(_extract_mktemp_commands('die "call mktemp failed"'), [])
        self.assertEqual(_extract_mktemp_commands('echo "see $(mktemp -d)"'), [["-d"]])
        self.assertEqual(
            _extract_mktemp_commands('notices_tmp="$(mktemp -d "${notices_base%/}/displaykvm-notices.XXXXXX")"'),
            [["-d", "${notices_base%/}/displaykvm-notices.XXXXXX"]],
        )
        self.assertEqual(_extract_mktemp_commands("x=`mktemp -d`"), [["-d"]])
        for bad_line in (
            "x=$(mktemp -d)",
            "x=$(mktemp -t foo.XXXXXX)",
            "x=$(mktemp -d /tmp/foo.XXXXXX)",
            "x=$(mktemp -d /var/tmp/foo.XXXXXX)",
            'x=$(mktemp -d "${base}/foo")',
            "mktemp -d -- /tmp/foo.XXXXXX",
            "mktemp -d -- /var/tmp/foo.XXXXXX",
            "mktemp -d -p /tmp foo.XXXXXX",
            "mktemp -d --tmpdir=/tmp foo.XXXXXX",
            "mktemp -d --tmpdir foo.XXXXXX",
        ):
            with self.subTest(bad_mktemp=bad_line):
                extracted = _extract_mktemp_commands(bad_line)
                self.assertEqual(len(extracted), 1, f"未能提取待检 mktemp 调用: {bad_line}")
                self.assertTrue(_validate_mktemp_args(extracted[0]), f"未能拦截非法 mktemp 调用: {bad_line}")

        found_total = 0
        scanned = set()
        violations = []
        # 跳过本地构建产物、依赖缓存与打包暂存目录（如 build/out 与 desktop/.cache 内的第三方模块源码）。
        skip_dirs = {".cache", "out", "bin", "dist", "dist-licenses", "node_modules", "__pycache__"}
        for root_name in ("build", "desktop", "packaging"):
            root_dir = REPO_ROOT / root_name
            if not root_dir.exists():
                continue
            for dirpath, dirnames, filenames in os.walk(root_dir):
                dirnames[:] = sorted(d for d in dirnames if d not in skip_dirs)
                for fname in sorted(filenames):
                    if not fname.endswith(".sh"):
                        continue
                    sh_path = Path(dirpath) / fname
                    scanned.add(sh_path)
                    for lineno, line in enumerate(sh_path.read_text(encoding="utf-8").splitlines(), 1):
                        if line.lstrip().startswith("#"):
                            continue
                        for args in _extract_mktemp_commands(line):
                            found_total += 1
                            errs = _validate_mktemp_args(args)
                            for err in errs:
                                violations.append(f"{sh_path.relative_to(REPO_ROOT)}:{lineno}: {err}")
        self.assertIn(MACOS_BUILD_SH_PATH, scanned, "静态守卫未扫描 desktop/build-macos.sh")
        self.assertGreaterEqual(found_total, 1, "未扫描到任何 mktemp 调用，静态守卫失效")
        self.assertEqual(violations, [], "\n".join(violations))

    @unittest.skipIf(os.name == "nt", "POSIX notices_tmp 运行时守卫仅在 Unix 运行")
    def test_macos_notices_tmp_ignores_polluted_tmpdir_and_cleans_up(self):
        snippet = _extract_macos_notices_snippet()
        polluted_tmp = self._tmp_root() / "repo-inside-tmpdir"
        polluted_tmp.mkdir()
        env = os.environ.copy()
        env["TMPDIR"] = str(polluted_tmp)
        body = "\n".join([
            "set -eu",
            'app_bundle="/nonexistent/DisplayKvm.app"',
            "notices_tmp=",
            snippet["exit_trap"],
            snippet["int_trap"],
            snippet["term_trap"],
            snippet["notices_base"],
            snippet["notices_tmp"],
            snippet["no_links"],
            'printf "%s\\n" "$notices_tmp"',
        ])
        res = self._run_sh(body, env=env)
        self.assertEqual(res.returncode, 0, res.stderr)
        created = Path(res.stdout.strip())
        self.assertTrue(created.is_absolute(), f"notices_tmp 必须为绝对路径: {created}")
        physical_tmp = Path("/tmp").resolve()
        self.assertTrue(created.is_relative_to(physical_tmp), f"notices_tmp 应位于物理 /tmp 下: {created} (期望前缀 {physical_tmp})")
        self.assertFalse(created.is_relative_to(REPO_ROOT), f"notices_tmp 不得位于仓内: {created}")
        self.assertFalse(created.is_relative_to(polluted_tmp), f"notices_tmp 不得受污染 TMPDIR 影响: {created}")
        self.assertFalse(created.exists(), f"脚本退出后应销毁 notices_tmp: {created}")

    @unittest.skipIf(os.name == "nt", "POSIX 信号清理守卫仅在 Unix 运行")
    def test_macos_notices_tmp_cleaned_on_sigterm(self):
        snippet = _extract_macos_notices_snippet()
        env = os.environ.copy()
        body = "\n".join([
            "set -eu",
            'app_bundle="/nonexistent/DisplayKvm.app"',
            "notices_tmp=",
            snippet["exit_trap"],
            snippet["int_trap"],
            snippet["term_trap"],
            snippet["notices_base"],
            snippet["notices_tmp"],
            snippet["no_links"],
            'printf "%s\\n" "$notices_tmp"',
            "sleep 30 >/dev/null 2>&1 &",
            "wait $!",
        ])
        proc = subprocess.Popen(
            ["/bin/sh", "-c", f'. "$1" && {body}', "common-sh-sigterm-test", str(COMMON_SH_PATH)],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            bufsize=1,
            start_new_session=True,
        )
        try:
            line = proc.stdout.readline().strip()
            if not line:
                self.fail(f"子进程未输出 notices_tmp 路径，stderr={proc.stderr.read()}")
            created = Path(line)
            self.assertTrue(created.is_dir(), f"收到 SIGTERM 前目录应存在: {created}")
            proc.send_signal(signal.SIGTERM)
            exit_code = proc.wait(timeout=5)
            self.assertEqual(exit_code, 143, f"SIGTERM 应返回退出码 143，实际={exit_code}")
            self.assertFalse(created.exists(), f"收到 SIGTERM 后应销毁 notices_tmp: {created}")
        finally:
            try:
                os.killpg(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            if proc.poll() is None:
                proc.kill()
            proc.wait(timeout=5)
            proc.stdout.close()
            proc.stderr.close()

    @unittest.skipIf(os.name == "nt", "POSIX no_links 变异负测仅在 Unix 运行")
    def test_macos_notices_tmp_mutation_pwd_l_rejected_by_no_links(self):
        snippet = _extract_macos_notices_snippet()
        tmp = self._tmp_root()
        real_dir = tmp / "real-tmp"
        real_dir.mkdir()
        sym_tmp = tmp / "sym-tmp"
        sym_tmp.symlink_to(real_dir)

        mutated_base = snippet["notices_base"].replace("/tmp", '"$2"').replace("pwd -P", "pwd -L")
        self.assertNotEqual(mutated_base, snippet["notices_base"], "pwd -P -> pwd -L 变异夹具未生效")
        body = "\n".join([
            "set -eu",
            'app_bundle="/nonexistent/DisplayKvm.app"',
            "notices_tmp=",
            snippet["exit_trap"],
            mutated_base,
            snippet["notices_tmp"],
            snippet["no_links"],
        ])
        res = self._run_sh(body, str(sym_tmp))
        self.assertNotEqual(res.returncode, 0, "变异为 pwd -L 后软链目录必须被 no_links 拦截")
        self.assertIn("符号链接", res.stderr)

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

    @unittest.skipIf(os.name == "nt", "POSIX 构建脚本守卫仅在 Unix 运行")
    def test_build_core_cross_requires_linux_tools_run_id(self):
        proc = subprocess.run(
            ["/bin/sh", str(REPO_ROOT / "build" / "build-core.sh"), "--target", "cross", "--version", "v1.2.3", "--run-id", "test-cross-neg"],
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("--linux-tools-run-id", proc.stderr)

    @unittest.skipIf(os.name == "nt", "POSIX 构建缓存守卫仅在 Unix 运行")
    def test_displaykvm_gocache_override_validation_and_positive_setup(self):
        tmp = self._tmp_root()
        real_dir = tmp / "real-cache"
        real_dir.mkdir()
        sym_dir = tmp / "sym-cache"
        sym_dir.symlink_to(real_dir)
        reg_file = tmp / "not-a-dir"
        reg_file.write_text("x", encoding="utf-8")

        for label_name, bad_val, expected_err in (
            ("relative", "relative/cache", "绝对路径"),
            ("root_slash", "/", "根目录"),
            ("root_slashes", "///", "根目录"),
            ("newline", f"{tmp}/line1\nline2", "换行符"),
            ("dotdot", f"{tmp}/a/../b", "穿越段"),
            ("symlink_self", str(sym_dir), "符号链接"),
            ("symlink_ancestor", str(sym_dir / "child"), "符号链接"),
            ("regular_file", str(reg_file), "不是目录"),
        ):
            with self.subTest(bad_gocache=label_name):
                env = os.environ.copy()
                env["DISPLAYKVM_GOCACHE"] = bad_val
                res = self._run_sh("validate_gocache_override", env=env)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn(expected_err, res.stderr)

        # 直接子进程调用 build-windows.sh 与 build-linux-desktop.sh 校验相对路径 DISPLAYKVM_GOCACHE 被前置拒绝。
        for script_rel, target_arg in (
            ("build/build-windows.sh", "windows-amd64"),
            ("build/build-linux-desktop.sh", "linux-amd64"),
        ):
            with self.subTest(script=script_rel):
                env = os.environ.copy()
                env["DISPLAYKVM_GOCACHE"] = "relative/gocache"
                proc = subprocess.run(
                    ["/bin/sh", str(REPO_ROOT / script_rel), "--target", target_arg, "--version", "v1.2.3", "--run-id", "neg-gocache-test"],
                    env=env,
                    text=True,
                    capture_output=True,
                    check=False,
                )
                self.assertNotEqual(proc.returncode, 0)
                self.assertIn("绝对路径", proc.stderr)

        # 验证受控绝对路径有效时导出 GOCACHE，且不替代默认目录创建。
        valid_cache = tmp / "custom-gocache"
        default_cache = tmp / "run-default-build"
        default_cache.mkdir()
        env = os.environ.copy()
        env["DISPLAYKVM_GOCACHE"] = str(valid_cache)
        ok = self._run_sh('setup_build_gocache "$2" && printf "%s" "$GOCACHE"', str(default_cache), env=env)
        self.assertEqual(ok.returncode, 0, ok.stderr)
        self.assertEqual(ok.stdout, str(valid_cache))
        self.assertTrue(valid_cache.is_dir())

        # 未设置 DISPLAYKVM_GOCACHE 时严格沿用默认隔离目录。
        env_unset = os.environ.copy()
        env_unset.pop("DISPLAYKVM_GOCACHE", None)
        ok_def = self._run_sh('setup_build_gocache "$2" && printf "%s" "$GOCACHE"', str(default_cache), env=env_unset)
        self.assertEqual(ok_def.returncode, 0, ok_def.stderr)
        self.assertEqual(ok_def.stdout, str(default_cache))

    @unittest.skipIf(os.name == "nt", "macOS 构建脚本参数校验仅在 Unix 运行")
    def test_macos_build_version_flag_validation_and_plist_set(self):
        # 1) 重复 --version、空 --version、路径穿越 --version 均在构建前被拒绝。
        for label_name, extra_args in (
            ("duplicate", ["--version", "v1.0.0", "--version", "v1.0.1"]),
            ("empty", ["--version", ""]),
            ("traversal", ["--version", "../evil"]),
        ):
            with self.subTest(version_case=label_name):
                proc = subprocess.run(
                    ["/bin/sh", str(MACOS_BUILD_SH_PATH), *extra_args],
                    text=True,
                    capture_output=True,
                    check=False,
                )
                self.assertNotEqual(proc.returncode, 0)

        # 2) 源码模板 Info.plist 保持 0.0.1，且脚本使用 PlistBuddy Set（而非 Add）写入临时副本。
        build_sh_text = MACOS_BUILD_SH_PATH.read_text(encoding="utf-8")
        self.assertIn('Set :CFBundleShortVersionString $version', build_sh_text)
        self.assertIn('Set :CFBundleVersion $version', build_sh_text)
        plist_src = REPO_ROOT / "desktop" / "build" / "darwin" / "Info.plist"
        plist_before = plist_src.read_text(encoding="utf-8")
        self.assertIn("<string>0.0.1</string>", plist_before)

        plist_buddy = Path("/usr/libexec/PlistBuddy")
        if plist_buddy.is_file():
            tmp = self._tmp_root()
            copy_plist = tmp / "Info.plist"
            shutil.copy2(plist_src, copy_plist)
            ver = "v1.2.3-rc.1"
            for key in ("CFBundleShortVersionString", "CFBundleVersion"):
                r = subprocess.run(
                    [str(plist_buddy), "-c", f"Set :{key} {ver}", str(copy_plist)],
                    text=True,
                    capture_output=True,
                    check=False,
                )
                self.assertEqual(r.returncode, 0, r.stderr)
                g = subprocess.run(
                    [str(plist_buddy), "-c", f"Print :{key}", str(copy_plist)],
                    text=True,
                    capture_output=True,
                    check=False,
                )
                self.assertEqual(g.returncode, 0, g.stderr)
                self.assertEqual(g.stdout.strip(), ver)
            self.assertEqual(plist_src.read_text(encoding="utf-8"), plist_before, "源码 Info.plist 严禁被修改")

    @unittest.skipIf(os.name == "nt", "POSIX buildinfo_ldflags 守卫仅在 Unix 运行")
    def test_buildinfo_ldflags_and_four_build_scripts_contract(self):
        env = os.environ.copy()
        env["DISPLAYKVM_BUILD_COMMIT"] = VALID_COMMIT
        env["DISPLAYKVM_BUILD_DATE"] = "2026-02-01T12:00:00Z"
        res = self._run_sh(f'buildinfo_ldflags "{REPO_ROOT}" "v26.02.01" "-H=windowsgui"', env=env)
        self.assertEqual(res.returncode, 0, res.stderr)
        flags = res.stdout.strip()
        self.assertTrue(flags.startswith("-H=windowsgui "), flags)
        self.assertIn("-X github.com/orzlee/displayKvm/internal/buildinfo.Version=v26.02.01", flags)
        self.assertIn(f"-X github.com/orzlee/displayKvm/internal/buildinfo.Commit={VALID_COMMIT}", flags)
        self.assertIn("-X github.com/orzlee/displayKvm/internal/buildinfo.BuildDate=2026-02-01T12:00:00Z", flags)
        self.assertNotIn("-s", flags.split())
        self.assertNotIn("-w", flags.split())

        # 大写 40 位十六进制提交 SHA 必须规范为小写；非 40 位（短 SHA / 超长 SHA）必须置空。
        env_upper = dict(env, DISPLAYKVM_BUILD_COMMIT="A" * 40)
        res_upper = self._run_sh(f'buildinfo_ldflags "{REPO_ROOT}" "v26.02.01"', env=env_upper)
        self.assertEqual(res_upper.returncode, 0, res_upper.stderr)
        self.assertIn(f"-X github.com/orzlee/displayKvm/internal/buildinfo.Commit={'a' * 40}", res_upper.stdout.strip())

        for bad_commit in ("abcdef1", "a" * 39, "a" * 41, "g" * 40):
            with self.subTest(bad_commit=bad_commit):
                env_bad = dict(env, DISPLAYKVM_BUILD_COMMIT=bad_commit)
                res_bad = self._run_sh(f'buildinfo_ldflags "{REPO_ROOT}" "v26.02.01"', env=env_bad)
                self.assertEqual(res_bad.returncode, 0, res_bad.stderr)
                self.assertIn("-X github.com/orzlee/displayKvm/internal/buildinfo.Commit= -X", res_bad.stdout.strip())

        for rel in (
            "build/build-core.sh",
            "build/build-windows.sh",
            "build/build-linux-desktop.sh",
            "desktop/build-macos.sh",
        ):
            text = (REPO_ROOT / rel).read_text(encoding="utf-8")
            self.assertIn("buildinfo_ldflags", text, f"{rel} 必须注入 buildinfo ldflags")
            for line in text.splitlines():
                stripped = line.lstrip()
                if stripped.startswith("#"):
                    continue
                if "ldflags" in stripped:
                    self.assertNotRegex(stripped, r"""[\s'"=]-[sw](?:[\s'"]|$)""", f"{rel} ldflags 严禁包含 -s/-w: {stripped}")


if __name__ == "__main__":
    unittest.main()
