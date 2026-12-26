#!/usr/bin/env python3
"""build/linux/bundle.py 聚焦单元测试（无外网依赖，无需 Debian 12 环境）。"""
import hashlib
import http.client
import io
import os
from pathlib import Path
import stat
import subprocess
import sys
import tarfile
import tempfile
import tracemalloc
import unittest
from unittest import mock
import urllib.error
import urllib.request
import urllib.response

sys.path.insert(0, str(Path(__file__).resolve().parent))
import bundle  # noqa: E402


class _StreamResponse:
    """按分块流式提供响应体的桩对象，避免在测试桩侧整块驻留额外缓冲。"""

    def __init__(self, url, total_bytes, chunk_pattern=b"A", *, on_read=None):
        self.url = url
        self._remaining = total_bytes
        self._pattern = chunk_pattern
        self._on_read = on_read
        self.closed = False

    def read(self, size=-1):
        if self._on_read is not None:
            self._on_read()
        if self._remaining <= 0:
            return b""
        n = self._remaining if size is None or size < 0 else min(size, self._remaining)
        self._remaining -= n
        if len(self._pattern) == 1:
            return self._pattern * n
        repeats = (n + len(self._pattern) - 1) // len(self._pattern)
        return (self._pattern * repeats)[:n]

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        self.closed = True
        return False


class _BytesResponse(_StreamResponse):
    def __init__(self, url, payload, *, on_read=None):
        self.url = url
        self.status = 200
        self.code = 200
        self.msg = "OK"
        self.headers = {}
        self._buf = io.BytesIO(payload)
        self._on_read = on_read
        self.closed = False

    def info(self):
        return self.headers

    def geturl(self):
        return self.url

    def getcode(self):
        return self.code

    def read(self, size=-1):
        if self._on_read is not None:
            self._on_read()
        return self._buf.read(size)


class _FakeOpener:
    def __init__(self, outcomes):
        self._outcomes = list(outcomes)
        self.calls = []

    def open(self, url, timeout=None):
        self.calls.append((url, timeout))
        item = self._outcomes.pop(0)
        if isinstance(item, BaseException):
            raise item
        return item


class _ScriptedRedirectHTTPHandler(urllib.request.BaseHandler):
    """配合真实 _OfficialRedirectHandler 验证 urllib 重定向逐跳回调链。"""

    # 必须小于内置 HTTPHandler/HTTPSHandler 默认优先级 500，确保不触发真实外网请求。
    handler_order = 100

    def __init__(self, routes):
        self._routes = routes
        self.seen_urls = []

    def https_open(self, req):
        return self._dispatch(req)

    def http_open(self, req):
        return self._dispatch(req)

    def _dispatch(self, req):
        self.seen_urls.append(req.full_url)
        status, body_or_location = self._routes[req.full_url]
        if status in (301, 302, 303, 307, 308):
            headers = http.client.HTTPMessage()
            headers["Location"] = body_or_location
            resp = urllib.response.addinfourl(
                io.BytesIO(b""),
                headers,
                req.full_url,
                code=status,
            )
            resp.msg = "Redirect"
            return resp
        return _BytesResponse(req.full_url, body_or_location)


def _sha256_repeat(byte_val, total_bytes):
    digest = hashlib.sha256()
    block = byte_val * (64 * 1024)
    remaining = total_bytes
    while remaining > 0:
        step = min(len(block), remaining)
        digest.update(block if step == len(block) else block[:step])
        remaining -= step
    return digest.hexdigest()


class _FakeDebProc:
    def __init__(self, tar_bytes, returncode=0, stderr_bytes=b""):
        self.stdout = io.BytesIO(tar_bytes)
        self._returncode = returncode
        self._stderr_bytes = stderr_bytes
        self._killed = False

    def poll(self):
        return self._returncode if self._killed else None

    def kill(self):
        self._killed = True

    def wait(self):
        return self._returncode


class BundleHardeningTests(unittest.TestCase):
    def _tmp_root(self):
        # macOS 上 /var -> /private/var 为系统软链；测试目录解析到真实物理路径以满足逐级防软链校验。
        ctx = tempfile.TemporaryDirectory()
        self.addCleanup(ctx.cleanup)
        return Path(ctx.name).resolve()

    def _assert_no_tmp(self, directory):
        leftovers = [p.name for p in Path(directory).iterdir() if p.name.endswith(".tmp")]
        self.assertEqual(leftovers, [], f"不应残留临时文件：{leftovers}")

    def test_compiler_hardening_flags(self):
        required = (
            "-fstack-protector-strong",
            "-U_FORTIFY_SOURCE",
            "-D_FORTIFY_SOURCE=2",
            "-ftrivial-auto-var-init=zero",
        )
        for flag in required:
            self.assertIn(flag, bundle.COMPILER_FLAGS_TEMPLATE)
        src = Path(bundle.__file__).read_text(encoding="utf-8")
        self.assertIn('"compiler_flags": COMPILER_FLAGS_TEMPLATE', src)
        self.assertIn('flags = COMPILER_FLAGS_TEMPLATE.replace("<work>", str(work))', src)
        self.assertIn('build_env = {"CFLAGS": flags, "CXXFLAGS": flags', src)

    def test_official_url_validation(self):
        self.assertEqual(
            bundle.official_url("https://codeload.github.com/waydabber/m1ddc/tar.gz/v1"),
            "https://codeload.github.com/waydabber/m1ddc/tar.gz/v1",
        )
        self.assertEqual(
            bundle.official_url("http://deb.debian.org/debian/pool/main/a.deb"),
            "https://deb.debian.org/debian/pool/main/a.deb",
        )
        bad_urls = [
            "https://evil.example.com/pkg.tar.gz",
            "https://user:pass@deb.debian.org/debian/a.deb",
            "https://deb.debian.org/debian/a.deb?token=1",
            "https://deb.debian.org/debian/a.deb#frag",
            "https://deb.debian.org:8443/debian/a.deb",
            "ftp://deb.debian.org/debian/a.deb",
        ]
        for bad in bad_urls:
            with self.subTest(url=bad):
                with self.assertRaises(ValueError):
                    bundle.official_url(bad)

    def test_fetch_retries_twice_then_succeeds_without_tmp_or_file_exists_error(self):
        payload = b"hello-debian-payload"
        expected = hashlib.sha256(payload).hexdigest()
        url = "https://deb.debian.org/debian/pool/main/test.tar.gz"
        sleeps = []
        opener = _FakeOpener([
            OSError("transient 1"),
            TimeoutError("transient 2"),
            _BytesResponse(url, payload),
        ])
        tmp = self._tmp_root()
        dest = tmp / "test.tar.gz"
        old_umask = os.umask(0o077)
        try:
            got_url = bundle.fetch(url, expected, dest, opener=opener, retry_sleep=sleeps.append)
        finally:
            os.umask(old_umask)
        self.assertEqual(got_url, url)
        self.assertEqual(len(opener.calls), 3)
        self.assertEqual(sleeps, [1, 2])
        self.assertEqual(dest.read_bytes(), payload)
        self.assertEqual(stat.S_IMODE(dest.stat().st_mode), 0o644)
        self._assert_no_tmp(tmp)

    def test_fetch_fails_after_three_attempts_and_cleans_tmp(self):
        url = "https://deb.debian.org/debian/pool/main/fail.tar.gz"
        expected = "0" * 64
        opener = _FakeOpener([
            OSError("err1"),
            OSError("err2"),
            OSError("err3"),
        ])
        tmp = self._tmp_root()
        dest = tmp / "fail.tar.gz"
        with self.assertRaisesRegex(ValueError, "三次有限重试上限"):
            bundle.fetch(url, expected, dest, opener=opener, retry_sleep=lambda _: None)
        self.assertFalse(dest.exists())
        self._assert_no_tmp(tmp)

    def test_fetch_total_timeout_aborts_early(self):
        url = "https://deb.debian.org/debian/pool/main/slow.tar.gz"
        expected = hashlib.sha256(b"abcd").hexdigest()
        now = [0.0]

        def fake_clock():
            return now[0]

        def slow_read():
            now[0] += 5.0

        opener = _FakeOpener([_BytesResponse(url, b"abcd", on_read=slow_read)])
        tmp = self._tmp_root()
        dest = tmp / "slow.tar.gz"
        with self.assertRaisesRegex(ValueError, "整包总超时"):
            bundle.fetch(
                url,
                expected,
                dest,
                total_timeout=3.0,
                opener=opener,
                retry_sleep=lambda _: None,
                clock=fake_clock,
            )
        self.assertEqual(len(opener.calls), 1)
        self.assertFalse(dest.exists())
        self._assert_no_tmp(tmp)

    def test_fetch_rejects_oversize_stream_and_cleans_tmp(self):
        url = "https://deb.debian.org/debian/pool/main/big.tar.gz"
        max_bytes = 200 * 1024
        expected = _sha256_repeat(b"X", max_bytes + 1)
        opener = _FakeOpener([_StreamResponse(url, max_bytes + 1024, b"X")])
        tmp = self._tmp_root()
        dest = tmp / "big.tar.gz"
        with self.assertRaisesRegex(ValueError, "512MiB上限"):
            bundle.fetch(url, expected, dest, max_bytes=max_bytes, chunk_size=64 * 1024, opener=opener)
        self.assertFalse(dest.exists())
        self._assert_no_tmp(tmp)

    def test_fetch_rejects_hash_mismatch_and_preserves_clean_dir(self):
        url = "https://deb.debian.org/debian/pool/main/corrupt.tar.gz"
        expected = "a" * 64
        opener = _FakeOpener([_BytesResponse(url, b"wrong-bytes")])
        tmp = self._tmp_root()
        dest = tmp / "corrupt.tar.gz"
        with self.assertRaisesRegex(ValueError, "SHA-256不符"):
            bundle.fetch(url, expected, dest, opener=opener)
        self.assertFalse(dest.exists())
        self._assert_no_tmp(tmp)

    def test_fetch_sync_chmod_replace_order_and_mode_0644(self):
        payload = b"atomic-order-check"
        expected = hashlib.sha256(payload).hexdigest()
        url = "https://deb.debian.org/debian/pool/main/order.tar.gz"
        events = []
        real_fsync = os.fsync
        real_chmod = os.chmod
        real_replace = os.replace

        def spy_fsync(fd):
            events.append("fsync")
            return real_fsync(fd)

        def spy_chmod(path, mode):
            events.append(("chmod", mode))
            return real_chmod(path, mode)

        def spy_replace(src, dst):
            events.append("replace")
            return real_replace(src, dst)

        opener = _FakeOpener([_BytesResponse(url, payload)])
        tmp = self._tmp_root()
        dest = tmp / "order.tar.gz"
        old_umask = os.umask(0o077)
        try:
            with mock.patch("bundle.os.fsync", side_effect=spy_fsync), \
                 mock.patch("bundle.os.chmod", side_effect=spy_chmod), \
                 mock.patch("bundle.os.replace", side_effect=spy_replace):
                bundle.fetch(url, expected, dest, opener=opener)
        finally:
            os.umask(old_umask)
        self.assertEqual(events, ["fsync", ("chmod", 0o644), "replace"])
        self.assertEqual(stat.S_IMODE(dest.stat().st_mode), 0o644)
        self._assert_no_tmp(tmp)

    def test_redirect_handler_checks_every_hop(self):
        payload = b"ok-after-official-redirect"
        expected = hashlib.sha256(payload).hexdigest()

        # 合法多跳：https official -> https official
        ok_routes = {
            "https://codeload.github.com/start": (302, "https://deb.debian.org/mid"),
            "https://deb.debian.org/mid": (302, "/final.tar.gz"),
            "https://deb.debian.org/final.tar.gz": (200, payload),
        }
        ok_handler = _ScriptedRedirectHTTPHandler(ok_routes)
        ok_opener = urllib.request.build_opener(bundle._OfficialRedirectHandler(), ok_handler)
        tmp = self._tmp_root()
        dest = tmp / "ok.tar.gz"
        bundle.fetch("https://codeload.github.com/start", expected, dest, opener=ok_opener)
        self.assertEqual(dest.read_bytes(), payload)
        self.assertEqual(
            ok_handler.seen_urls,
            [
                "https://codeload.github.com/start",
                "https://deb.debian.org/mid",
                "https://deb.debian.org/final.tar.gz",
            ],
        )

        # 中间跳指向非官方域：必须被拦截，不得请求恶意目标或后续合法终点
        bad_host_routes = {
            "https://codeload.github.com/start": (302, "https://evil.example.com/bounce"),
            "https://evil.example.com/bounce": (302, "https://deb.debian.org/final.tar.gz"),
            "https://deb.debian.org/final.tar.gz": (200, payload),
        }
        bad_host_handler = _ScriptedRedirectHTTPHandler(bad_host_routes)
        bad_host_opener = urllib.request.build_opener(bundle._OfficialRedirectHandler(), bad_host_handler)
        tmp2 = self._tmp_root()
        dest2 = tmp2 / "bad_host.tar.gz"
        with self.assertRaisesRegex(ValueError, "固定官方来源"):
            bundle.fetch("https://codeload.github.com/start", expected, dest2, opener=bad_host_opener)
        self.assertEqual(bad_host_handler.seen_urls, ["https://codeload.github.com/start"])
        self._assert_no_tmp(tmp2)

        # 中间跳降级为明文 http://（即使域名在白名单内）：必须被拦截
        downgrade_routes = {
            "https://codeload.github.com/start": (302, "http://deb.debian.org/final.tar.gz"),
            "http://deb.debian.org/final.tar.gz": (200, payload),
        }
        downgrade_handler = _ScriptedRedirectHTTPHandler(downgrade_routes)
        downgrade_opener = urllib.request.build_opener(bundle._OfficialRedirectHandler(), downgrade_handler)
        tmp3 = self._tmp_root()
        dest3 = tmp3 / "downgrade.tar.gz"
        with self.assertRaisesRegex(ValueError, "禁止非HTTPS"):
            bundle.fetch("https://codeload.github.com/start", expected, dest3, opener=downgrade_opener)
        self.assertEqual(downgrade_handler.seen_urls, ["https://codeload.github.com/start"])
        self._assert_no_tmp(tmp3)

        # 相对协议跳转到非官方域以及带 query 重定向：必须被拦截
        for bad_loc in ("//evil.example.com/pkg.tar.gz", "https://deb.debian.org/final.tar.gz?token=1"):
            with self.subTest(location=bad_loc):
                h = _ScriptedRedirectHTTPHandler({"https://codeload.github.com/start": (302, bad_loc)})
                op = urllib.request.build_opener(bundle._OfficialRedirectHandler(), h)
                tmp_bad = self._tmp_root()
                dest_bad = tmp_bad / "bad.tar.gz"
                with self.assertRaisesRegex(ValueError, "固定官方来源"):
                    bundle.fetch("https://codeload.github.com/start", expected, dest_bad, opener=op)
                self.assertEqual(h.seen_urls, ["https://codeload.github.com/start"])
                self._assert_no_tmp(tmp_bad)

    def test_fetch_streaming_memory_is_constant_1mib_vs_8mib(self):
        size_1m = 1 * 1024 * 1024
        size_8m = 8 * 1024 * 1024
        sha_1m = _sha256_repeat(b"Z", size_1m)
        sha_8m = _sha256_repeat(b"Z", size_8m)
        url = "https://deb.debian.org/debian/pool/main/stream.bin"

        def measure_peak(size, expected):
            tmp = self._tmp_root()
            dest = tmp / "stream.bin"
            opener = _FakeOpener([_StreamResponse(url, size, b"Z")])
            tracemalloc.start()
            try:
                bundle.fetch(url, expected, dest, chunk_size=64 * 1024, opener=opener)
                _, peak = tracemalloc.get_traced_memory()
            finally:
                tracemalloc.stop()
            self.assertEqual(dest.stat().st_size, size)
            return peak

        peak_1m = measure_peak(size_1m, sha_1m)
        peak_8m = measure_peak(size_8m, sha_8m)
        ratio = peak_8m / max(peak_1m, 1)
        print(f"tracemalloc peak: 1MiB={peak_1m}B 8MiB={peak_8m}B ratio={ratio:.2f}x")
        self.assertLessEqual(ratio, 2.0, f"流式下载峰值内存未保持 O(1)：1MiB={peak_1m}, 8MiB={peak_8m}")

    def test_extract_source_streams_and_preserves_exec_bit(self):
        root = self._tmp_root()
        archive = root / "src.tar.gz"
        with tarfile.open(archive, "w:gz") as tar:
            regular_data = b"plain-data" * 100
            info = tarfile.TarInfo("pkg-abc/README.md")
            info.size = len(regular_data)
            info.mode = 0o644
            tar.addfile(info, io.BytesIO(regular_data))

            exec_data = b"#!/bin/sh\necho ok\n"
            exec_info = tarfile.TarInfo("pkg-abc/bin/tool")
            exec_info.size = len(exec_data)
            exec_info.mode = 0o755
            tar.addfile(exec_info, io.BytesIO(exec_data))

        dest = root / "extracted"
        bundle.extract_source(archive, dest, "pkg-abc")
        self.assertEqual((dest / "README.md").read_bytes(), regular_data)
        self.assertEqual(stat.S_IMODE((dest / "README.md").stat().st_mode), 0o644)
        self.assertEqual((dest / "bin" / "tool").read_bytes(), exec_data)
        self.assertEqual(stat.S_IMODE((dest / "bin" / "tool").stat().st_mode), 0o755)

    def test_debian_collector_deb_index_caches_single_extraction(self):
        root = self._tmp_root()
        work = root / "work"
        payload = root / "payload"
        work.mkdir()
        payload.mkdir()
        log = work / "build.log"
        log.touch()

        lib1_bytes = b"\x7fELF-libone-contents" * 500
        lib2_bytes = b"\x7fELF-libtwo-contents" * 500
        tar_buf = io.BytesIO()
        with tarfile.open(fileobj=tar_buf, mode="w") as tar:
            for rel, data in (
                ("./usr/lib/x86_64-linux-gnu/libone.so.1", lib1_bytes),
                ("./usr/lib/x86_64-linux-gnu/libtwo.so.2", lib2_bytes),
            ):
                info = tarfile.TarInfo(rel)
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))
        tar_bytes = tar_buf.getvalue()

        deb_path = payload / "sources" / "debian-test" / "binaries" / "libmulti.deb"
        deb_path.parent.mkdir(parents=True)
        deb_path.write_bytes(b"fake-deb")

        collector = bundle.DebianCollector(work, payload, "amd64", log)
        with mock.patch("bundle.subprocess.Popen", side_effect=lambda *a, **kw: _FakeDebProc(tar_bytes)) as popen_mock:
            idx1 = collector.deb_index(deb_path)
            idx2 = collector.deb_index(deb_path)
        self.assertEqual(popen_mock.call_count, 1)
        self.assertIs(idx1, idx2)
        self.assertEqual(idx1["libone.so.1"], {hashlib.sha256(lib1_bytes).hexdigest()})
        self.assertEqual(idx1["libtwo.so.2"], {hashlib.sha256(lib2_bytes).hexdigest()})

        # 进一步验证 package() 命中缓存时同样只调用 1 次 dpkg-deb --fsys-tarfile
        lib1_file = root / "libone.so.1"
        lib2_file = root / "libtwo.so.2"
        lib1_file.write_bytes(lib1_bytes)
        lib2_file.write_bytes(lib2_bytes)
        collector2 = bundle.DebianCollector(work, payload, "amd64", log)
        collector2.packages["libmulti=1.0"] = ("debian-test", deb_path)

        def fake_run(cmd, **kwargs):
            return subprocess.CompletedProcess(cmd, 0, stdout=b"libmulti: /usr/lib/x86_64-linux-gnu/lib.so\n", stderr=b"")

        with mock.patch("bundle.subprocess.run", side_effect=fake_run), \
             mock.patch.object(collector2, "run", return_value="libmulti\t1.0\tamd64\tlibmulti-src\t1.0"), \
             mock.patch("bundle.subprocess.Popen", side_effect=lambda *a, **kw: _FakeDebProc(tar_bytes)) as popen_mock2:
            rec1 = collector2.package(lib1_file)
            rec2 = collector2.package(lib2_file)
        self.assertEqual(popen_mock2.call_count, 1)
        self.assertEqual(rec1["original_sha256"], hashlib.sha256(lib1_bytes).hexdigest())
        self.assertEqual(rec2["original_sha256"], hashlib.sha256(lib2_bytes).hexdigest())

    def test_debian_collector_deb_index_logs_tar_error_when_returncode_zero(self):
        root = self._tmp_root()
        work = root / "work"
        payload = root / "payload"
        work.mkdir()
        payload.mkdir()
        log = work / "build.log"
        log.touch()
        deb_path = payload / "corrupt.deb"
        deb_path.write_bytes(b"fake-deb")

        collector = bundle.DebianCollector(work, payload, "amd64", log)
        with mock.patch(
            "bundle.subprocess.Popen",
            side_effect=lambda *a, **kw: _FakeDebProc(b"not-a-valid-tar-stream" * 50, returncode=0),
        ):
            with self.assertRaises(ValueError) as ctx:
                collector.deb_index(deb_path)
        self.assertIn("退出码0", str(ctx.exception))
        self.assertIn("流式解析异常", str(ctx.exception))
        log_text = log.read_text(encoding="utf-8")
        self.assertIn("tar_error:", log_text)


if __name__ == "__main__":
    unittest.main()
