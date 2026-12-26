#!/usr/bin/env python3
"""只生成原生Linux受控工具载荷，不安装软件包，不构建项目Go入口。"""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import platform
import re
import shlex
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request

ROOT = Path(__file__).resolve().parents[2]
BASELINE = {"libc.so.6", "libm.so.6", "libdl.so.2", "libpthread.so.0",
            "librt.so.1", "libresolv.so.2", "libutil.so.1",
            "ld-linux-x86-64.so.2", "ld-linux-aarch64.so.1"}
LOADERS = {"amd64": "/lib64/ld-linux-x86-64.so.2", "arm64": "/lib/ld-linux-aarch64.so.1"}
ENV = {"PATH": "/usr/bin:/bin", "LANG": "C", "LC_ALL": "C", "TZ": "UTC",
       "SOURCE_DATE_EPOCH": "1758585600", "PYTHONHASHSEED": "0"}
COMPILER_FLAGS_TEMPLATE = (
    "-O2 -fstack-protector-strong -U_FORTIFY_SOURCE -D_FORTIFY_SOURCE=2 "
    "-ftrivial-auto-var-init=zero -ffile-prefix-map=<work>=/usr/src/displaykvm-linux-tools"
)
FETCH_MAX_BYTES = 512 * 1024 * 1024
FETCH_CHUNK_SIZE = 64 * 1024
FETCH_TIMEOUT = 45
FETCH_TOTAL_TIMEOUT = 300


def fail(message, *, log=None, log_start=0):
    error = ValueError(message)
    error.bundle_message = message
    error.bundle_log = log
    error.bundle_log_start = log_start
    raise error


def report_ci_failure(error):
    if os.environ.get("GITHUB_ACTIONS") != "true":
        return
    stages = []
    trace = error.__traceback__
    while trace is not None:
        if trace.tb_frame.f_code.co_filename == __file__ and trace.tb_frame.f_code.co_name not in {"<module>", "fail"}:
            stages.append("%s:%d" % (trace.tb_frame.f_code.co_name, trace.tb_lineno))
        trace = trace.tb_next
    details = []
    current = error
    # 下载重试会把最后一个HTTPError包装为受控ValueError；保留异常链的类型和数值状态，
    # 不读取异常原文、reason、headers或响应体，以免诊断暴露下载地址及认证信息。
    for _ in range(4):
        values = []
        for name in ("code", "status", "errno"):
            value = getattr(current, name, None)
            if isinstance(value, int) and not isinstance(value, bool):
                values.append("%s=%d" % (name, value))
        details.append(type(current).__name__ + ("(" + ", ".join(values) + ")" if values else ""))
        current = current.__cause__ or current.__context__
        if current is None:
            break
    message = "异常类型：%s；阶段：%s\n%s" % (
        " ← ".join(details), " → ".join(stages) or "入口或未知阶段",
        getattr(error, "bundle_message", "输入、文件系统或归档异常；原始诊断保留在stderr"))
    log = getattr(error, "bundle_log", None)
    if log is None:
        message += "\n本次异常没有失败子进程日志。"
    else:
        try:
            info = regular(log)
            # 只读本次失败命令的尾部，不能回带先前成功命令的输出；完整日志仍留在独占目录。
            with log.open("rb") as stream:
                stream.seek(max(error.bundle_log_start, info.stat().st_size - 6144))
                tail = stream.read(6144).decode("utf-8", errors="replace")
            tail = "\n".join(tail.splitlines()[-40:])
            message += "\n失败子进程日志末尾（最多40行/6KiB，完整日志见work/build.log）：\n" + (tail or "日志为空。")
        except (ValueError, OSError) as log_error:
            message += "\n失败子进程日志不可读（%s）；完整日志仍留在独占目录。" % type(log_error).__name__
    # 外部工具输出不可信：不回显任何URL、认证/请求头或环境赋值行，也不输出异常对象中的URL。
    # 注释必须是单条工作流命令，先转义百分号再转义换行，避免日志伪造第二条命令或二次解码。
    message = re.sub(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]", "", message)
    message = re.sub(r"(?i)(?:https?|ftp)://[^\s'\"<>]+", "<source-url-redacted>", message)
    lines = []
    for line in message.splitlines(keepends=True):
        if (re.search(r"(?i)authorization|cookie|password|passwd|credential|secret|token|api[-_ ]?key|access[-_ ]?key|headers?\s*[:=]|\b(?:environment|env)\b", line)
                or re.match(r"\s*(?:export\s+)?[A-Za-z_][A-Za-z0-9_]*\s*=", line)):
            line = "<sensitive-diagnostic-redacted>" + line[len(line.rstrip("\r\n")):]
        lines.append(line)
    message = "".join(lines).encode("utf-8")[:8192].decode("utf-8", errors="ignore")
    escaped = message.replace("%", "%25").replace("\r", "%0D").replace("\n", "%0A")
    print("::error title=Linux工具载荷生成失败::" + escaped, file=sys.stderr)


def regular(path):
    path = Path(path).absolute()
    for parent in (path, *path.parents):
        if parent.is_symlink():
            fail("受控输入或输出路径含符号链接")
    if not path.is_file() or not stat.S_ISREG(path.stat().st_mode):
        fail("受控输入不是普通文件")
    return path


def sha(path):
    with regular(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def _remove_quietly(path):
    try:
        Path(path).unlink(missing_ok=True)
    except OSError:
        pass


def write(path, data, mode=0o644):
    path.parent.mkdir(parents=True, exist_ok=True)
    for parent in (path.parent, *path.parent.parents):
        if parent.is_symlink():
            fail("受控输出目录含符号链接")
    with path.open("xb") as stream:
        stream.write(data)
    path.chmod(mode)


def write_stream(path, src_stream, mode=0o644, chunk_size=FETCH_CHUNK_SIZE):
    path.parent.mkdir(parents=True, exist_ok=True)
    for parent in (path.parent, *path.parent.parents):
        if parent.is_symlink():
            fail("受控输出目录含符号链接")
    try:
        with path.open("xb") as stream:
            shutil.copyfileobj(src_stream, stream, length=chunk_size)
        path.chmod(mode)
    except BaseException:
        _remove_quietly(path)
        raise


def json_write(path, data):
    write(path, (json.dumps(data, ensure_ascii=False, indent=2) + "\n").encode())


def record(path, payload):
    return {"file": path.relative_to(payload).as_posix(), "sha256": sha(path)}


def command(args, cwd, log, capture=True, extra=None):
    env = dict(ENV)
    if extra:
        env.update(extra)
    result = subprocess.run([str(item) for item in args], cwd=cwd, env=env,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    with log.open("ab") as stream:
        log_start = stream.tell()
        stream.write(("\n$ " + shlex.join(str(item) for item in args) + "\n").encode())
        # APT配置可能来自runner；即使随后拒绝非官方来源，也不能先把私人镜像URL写入日志。
        stream.write(re.sub(rb"(?:https?|ftp)://[^\s'\"<>]+", b"<source-url-redacted>", result.stdout))
    if result.returncode:
        # 完整错误仍留在本次独占目录；CI仅额外发布经脱敏、限长和工作流转义的失败末尾。
        fail("命令失败：%s；退出码%d，详见本次work/build.log" % (Path(args[0]).name, result.returncode),
             log=log, log_start=log_start)
    return result.stdout.decode("utf-8", errors="strict") if capture else result.stdout


def official_url(value):
    url = urllib.parse.urlsplit(value)
    if (url.hostname not in {"codeload.github.com", "deb.debian.org", "security.debian.org"}
            or url.scheme not in {"https", "http"} or url.username or url.password
            or url.query or url.fragment or url.netloc != url.hostname):
        fail("下载只接受无凭据的固定官方来源")
    return urllib.parse.urlunsplit(("https", url.netloc, url.path, "", ""))


class _OfficialRedirectHandler(urllib.request.HTTPRedirectHandler):
    """逐跳复核重定向目标，拦截非官方域名及从 HTTPS 降级为明文 HTTP 的中间跳。"""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        resolved = urllib.parse.urljoin(req.full_url, newurl)
        parsed = urllib.parse.urlsplit(resolved)
        if parsed.scheme != "https":
            fail("重定向目标禁止非HTTPS协议")
        checked = official_url(resolved)
        return super().redirect_request(req, fp, code, msg, headers, checked)


def _build_fetch_opener():
    return urllib.request.build_opener(_OfficialRedirectHandler())


def fetch(url, expected, dest, *, max_bytes=FETCH_MAX_BYTES,
          chunk_size=FETCH_CHUNK_SIZE, request_timeout=FETCH_TIMEOUT,
          total_timeout=FETCH_TOTAL_TIMEOUT, opener=None,
          retry_sleep=time.sleep, clock=time.monotonic):
    url = official_url(url)
    if not re.fullmatch(r"[0-9a-f]{64}", expected):
        fail("下载缺少精确SHA-256")
    dest = Path(dest)
    dest.parent.mkdir(parents=True, exist_ok=True)
    for parent in (dest.parent, *dest.parent.parents):
        if parent.is_symlink():
            fail("受控输出目录含符号链接")
    if dest.is_symlink():
        fail("受控输出路径含符号链接")
    if opener is None:
        opener = _build_fetch_opener()
    deadline = clock() + total_timeout
    for attempt in range(3):
        remaining = deadline - clock()
        if remaining <= 0:
            fail("来源下载超过整包总超时上限")
        per_request_timeout = min(request_timeout, remaining)
        tmp_path = None
        try:
            with opener.open(url, timeout=per_request_timeout) as response:
                final_parsed = urllib.parse.urlsplit(response.url)
                if final_parsed.scheme != "https":
                    fail("下载最终目标禁止非HTTPS协议")
                official_url(response.url)
                fd, raw_tmp = tempfile.mkstemp(prefix=f".{dest.name}.", suffix=".tmp", dir=dest.parent)
                tmp_path = Path(raw_tmp)
                digest = hashlib.sha256()
                written = 0
                with os.fdopen(fd, "wb") as stream:
                    while True:
                        if clock() >= deadline:
                            fail("来源下载超过整包总超时上限")
                        chunk = response.read(chunk_size)
                        if not chunk:
                            break
                        written += len(chunk)
                        if written > max_bytes:
                            fail("来源归档超过512MiB上限")
                        digest.update(chunk)
                        stream.write(chunk)
                    stream.flush()
                    os.fsync(stream.fileno())
                if digest.hexdigest() != expected:
                    fail("来源归档SHA-256不符，停止而不接受新摘要")
            # mkstemp 默认权限为 0600，原子替换前显式设为 0644。
            os.chmod(tmp_path, 0o644)
            os.replace(tmp_path, dest)
            return url
        except (OSError, TimeoutError):
            if tmp_path is not None:
                _remove_quietly(tmp_path)
            if attempt == 2:
                fail("来源下载失败，已达到三次有限重试上限")
            remaining_after = deadline - clock()
            if remaining_after <= 0:
                fail("来源下载超过整包总超时上限")
            retry_sleep(min(attempt + 1, remaining_after))
        except BaseException:
            if tmp_path is not None:
                _remove_quietly(tmp_path)
            raise


def extract_source(archive, destination, prefix):
    destination.mkdir()
    links = []
    with tarfile.open(archive, "r:gz") as source:
        for member in source.getmembers():
            parts = PurePosixPath(member.name).parts
            if not parts or parts[0] != prefix or ".." in parts or member.name.startswith("/"):
                fail("上游归档路径越界")
            target = destination.joinpath(*parts[1:])
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
            elif member.isfile():
                extracted = source.extractfile(member)
                if extracted is None:
                    fail("无法读取上游归档普通文件")
                with extracted:
                    write_stream(target, extracted, 0o755 if member.mode & 0o111 else 0o644)
            elif member.issym():
                links.append((target, member.linkname))
            else:
                fail("上游归档包含不支持的特殊文件或硬链接")
    # 先写完普通文件再创建链接，防止归档通过先放链接、后写子路径逃逸暂存目录。
    for target, value in links:
        if not target.parent.resolve().is_relative_to(destination) or not (target.parent / value).resolve().is_relative_to(destination):
            fail("上游归档链接越界")
        target.parent.mkdir(parents=True, exist_ok=True)
        target.symlink_to(value)


def control_records(text):
    records = []
    current, key = {}, None
    for line in text.splitlines() + [""]:
        if not line:
            if current:
                records.append(current)
            current, key = {}, None
        elif line[0].isspace() and key:
            current[key] += "\n" + line.strip()
        else:
            key, sep, value = line.partition(":")
            if not sep:
                fail("Debian来源索引格式错误")
            current[key] = value.strip()
    return records


def archive_uris(text):
    values = {}
    for line in text.splitlines():
        if not line.startswith("'"):
            continue
        fields = shlex.split(line)
        if len(fields) < 3 or Path(fields[1]).name != fields[1]:
            fail("Debian下载元数据格式错误")
        values[fields[1]] = official_url(fields[0])
    return values


def upstream(pin, work, payload):
    archive = payload / "sources" / (pin["name"] + "-" + pin["version"] + ".tar.gz")
    url = fetch(pin["url"], pin["sha256"], archive)
    source = work / pin["name"]
    extract_source(archive, source, pin["name"] + "-" + pin["commit"])
    licenses = []
    for path in sorted(source.rglob("*")):
        rel = path.relative_to(source)
        upper = path.name.upper()
        if path.is_file() and (upper.startswith(("LICENSE", "LICENCE", "COPYING", "NOTICE")) or "LICENSES" in rel.parts):
            actual = path.resolve()
            if not actual.is_relative_to(source):
                fail("上游许可路径越界")
            dest = payload / "licenses" / pin["name"] / rel
            write(dest, actual.read_bytes())
            licenses.append(record(dest, payload))
    if not licenses:
        fail("上游缺少完整许可")
    return source, {"id": pin["name"], "name": pin["name"], "version": pin["version"],
                    "archives": [dict(record(archive, payload), url=url)],
                    "binary_archives": [], "licenses": licenses}


class DebianCollector:
    def __init__(self, work, payload, arch, log):
        self.work, self.payload, self.arch, self.log = work, payload, arch, log
        self.sources, self.packages, self.deb_indexes = {}, {}, {}

    def run(self, *args):
        return command(args, self.work, self.log)

    def deb_index(self, archive):
        archive_key = str(archive)
        if archive_key in self.deb_indexes:
            return self.deb_indexes[archive_key]
        # 每份 .deb 仅运行一次 dpkg-deb --fsys-tarfile，流式单遍计算普通文件 SHA-256 缓存，
        # 避免多库同包反复解压或将整包字节读入内存。
        index = {}
        tar_error = None
        with tempfile.TemporaryFile() as stderr_file:
            proc = subprocess.Popen(
                ["dpkg-deb", "--fsys-tarfile", archive_key],
                cwd=self.work,
                env=dict(ENV),
                stdout=subprocess.PIPE,
                stderr=stderr_file,
            )
            try:
                with tarfile.open(fileobj=proc.stdout, mode="r|") as contents:
                    for member in contents:
                        if not member.isfile():
                            continue
                        extracted = contents.extractfile(member)
                        if extracted is None:
                            continue
                        with extracted:
                            digest = hashlib.file_digest(extracted, "sha256").hexdigest()
                        name = PurePosixPath(member.name).name
                        index.setdefault(name, set()).add(digest)
            except (tarfile.TarError, OSError, ValueError) as exc:
                tar_error = exc
                if proc.poll() is None:
                    proc.kill()
            finally:
                if proc.stdout is not None:
                    proc.stdout.close()
                returncode = proc.wait()
            stderr_file.seek(0)
            stderr_bytes = stderr_file.read()
        with self.log.open("ab") as stream:
            log_start = stream.tell()
            stream.write(("\n$ " + shlex.join(["dpkg-deb", "--fsys-tarfile", archive_key]) + "\n").encode())
            if tar_error is not None:
                stream.write((f"tar_error: {type(tar_error).__name__}: {tar_error}\n").encode())
            stream.write(re.sub(rb"(?:https?|ftp)://[^\s'\"<>]+", b"<source-url-redacted>", stderr_bytes))
        if tar_error is not None or returncode != 0:
            if tar_error is not None:
                summary = f"{type(tar_error).__name__}: {tar_error}"
                fail(
                    f"命令失败：dpkg-deb；退出码{returncode}（流式解析异常：{summary}），详见本次work/build.log",
                    log=self.log,
                    log_start=log_start,
                )
            fail("命令失败：dpkg-deb；退出码%d，详见本次work/build.log" % returncode,
                 log=self.log, log_start=log_start)
        self.deb_indexes[archive_key] = index
        return index

    def package(self, library):
        owners = None
        # Debian12合并/usr后真实路径与dpkg文件表可能分别使用/usr/lib和/lib。
        for candidate in (str(library), str(library).removeprefix("/usr")):
            result = subprocess.run(["dpkg-query", "-S", candidate], env=ENV,
                                    stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
            if result.returncode == 0:
                owners = result.stdout.decode().strip().splitlines()
                break
        if not owners or len(owners) != 1:
            fail("运行库无法唯一对应已安装Debian软件包：" + re.sub(r"[^A-Za-z0-9_+@.-]", "_", library.name)[:160])
        owner = owners[0].split(": ", 1)[0]
        fields = self.run("dpkg-query", "-W", "-f=${binary:Package}\t${Version}\t${Architecture}\t${source:Package}\t${source:Version}", owner).split("\t")
        if len(fields) != 5 or fields[2] != self.arch:
            fail("运行库包架构或来源信息不符")
        package, version, arch, source, source_version = fields
        package = package.split(":")[0]
        key = package + "=" + version
        if key not in self.packages:
            source_id = "debian-" + hashlib.sha256((source + "=" + source_version).encode()).hexdigest()[:16]
            if source_id not in self.sources:
                records = control_records(self.run("apt-cache", "showsrc", "--only-source", source))
                matches = [item for item in records if item.get("Package") == source and item.get("Version") == source_version]
                if not matches or not matches[0].get("Checksums-Sha256"):
                    fail("缺少运行库对应精确版本的Debian源码索引；须预置官方deb-src索引")
                meta = matches[0]
                uris = archive_uris(self.run("apt-get", "--print-uris", "--download-only", "--only-source", "source", source + "=" + source_version))
                archives = []
                for line in meta["Checksums-Sha256"].strip().splitlines():
                    checksum, size, name = line.split()
                    if name not in uris or Path(name).name != name:
                        fail("源码下载清单与已验证索引不符")
                    dest = self.payload / "sources" / source_id / name
                    url = fetch(uris[name], checksum, dest)
                    if dest.stat().st_size != int(size):
                        fail("Debian源码归档长度不符")
                    archives.append(dict(record(dest, self.payload), url=url))
                if not any(item["file"].endswith(".dsc") for item in archives):
                    fail("Debian源码缺少精确.dsc及上游/补丁归档")
                self.sources[source_id] = {"id": source_id, "name": source, "version": source_version,
                                           "archives": archives, "binary_archives": [], "licenses": []}
            records = control_records(self.run("apt-cache", "show", package + ":" + arch + "=" + version))
            matches = [item for item in records if item.get("Package") == package and item.get("Version") == version and item.get("Architecture") == arch and item.get("SHA256")]
            if not matches:
                fail("运行库缺少精确二进制包的SHA-256索引")
            meta = matches[0]
            uris = archive_uris(self.run("apt-get", "--print-uris", "download", package + ":" + arch + "=" + version))
            if len(uris) != 1:
                fail("运行库原始二进制包来源不唯一")
            name, url = next(iter(uris.items()))
            archive = self.payload / "sources" / source_id / "binaries" / name
            url = fetch(url, meta["SHA256"], archive)
            self.sources[source_id]["binary_archives"].append(dict(record(archive, self.payload), url=url))
            copyright_path = Path("/usr/share/doc") / package / "copyright"
            copyright_path = copyright_path.resolve(strict=True)
            if not copyright_path.is_relative_to(Path("/usr/share/doc")):
                fail("Debian版权文件越界")
            dest = self.payload / "licenses" / source_id / (package + "-copyright")
            write(dest, regular(copyright_path).read_bytes())
            self.sources[source_id]["licenses"].append(record(dest, self.payload))
            self.packages[key] = (source_id, archive)
        source_id, archive = self.packages[key]
        # 原始.deb一同保留。只有实际库字节在同一精确包中出现，才允许打补丁设置相对RUNPATH。
        original_hash = sha(library)
        deb_files = self.deb_index(archive)
        if original_hash not in deb_files.get(library.name, ()):
            fail("运行库字节不属于下载的精确Debian二进制包")
        return {"package": package, "version": version, "architecture": arch,
                "source": source_id, "package_archive": archive.relative_to(self.payload).as_posix(),
                "original_sha256": original_hash}


def resolved_dependencies(binary, work, log, arch, systemd_build=None):
    output = command(["ldd", binary], work, log)
    dependencies = {}
    for line in output.splitlines():
        line = line.strip()
        if "=> not found" in line:
            fail("ELF运行库无法解析")
        if "=>" in line:
            name, location = line.split("=>", 1)
            name, location = name.strip(), location.strip().split()[0]
            if name in {LOADERS[arch], Path(LOADERS[arch]).name} and Path(location).resolve() == Path(LOADERS[arch]).resolve():
                continue
            if (not location.startswith("/") or not re.fullmatch(r"[A-Za-z0-9_+@.-]+", name)
                    or name in {".", ".."}):
                fail("ELF依赖解析不是受控绝对位置")
            candidate = Path(location)
            actual = candidate.resolve(strict=True)
            # ldd会解析构建树内的SONAME链接；链接入口和真实文件都必须留在本次systemd构建目录。
            # 不接受其他work子树，也不允许链接把构建私库变成runner上的未知文件。
            if candidate.is_relative_to(work) or actual.is_relative_to(work):
                if (systemd_build is None or not candidate.is_relative_to(systemd_build)
                        or not actual.is_relative_to(systemd_build)):
                    fail("运行库越出受控systemd构建目录：" + name[:160])
            if name in dependencies and dependencies[name] != actual:
                fail("同一SONAME解析到不同运行库：" + name[:160])
            dependencies[name] = actual
        elif line.startswith("/"):
            location = line.split()[0]
            if Path(location).resolve() != Path(LOADERS[arch]).resolve():
                fail("ELF使用未知加载器")
        elif not line.startswith("linux-vdso.so."):
            fail("ldd返回无法识别的依赖行")
    # ldd包含传递依赖，但仍需核对当前对象的DT_NEEDED，不能把遗漏或异常别名当成完整闭包。
    dynamic = command(["readelf", "-dW", binary], work, log)
    for name in re.findall(r"\(NEEDED\).*?\[(.*?)\]", dynamic):
        if not re.fullmatch(r"[A-Za-z0-9_+@.-]+", name) or name in {".", ".."}:
            fail("ELF依赖含目录或不安全名称")
        if name not in BASELINE and name not in dependencies:
            fail("ldd未覆盖ELF直接依赖：" + name[:160])
    return dependencies


def systemd_library(name, library, systemd_build, version, arch, work, log):
    root = systemd_build.resolve(strict=True)
    actual = regular(library.resolve(strict=True))
    if root != systemd_build or not actual.is_relative_to(root):
        fail("构建库真实位置不在固定systemd构建目录：" + name[:160])
    relative = actual.relative_to(root).as_posix()
    if not re.fullmatch(r"[A-Za-z0-9_+./@-]+", relative):
        fail("systemd构建库的相对路径含不安全字符：" + name[:160])
    with actual.open("rb") as stream:
        header = stream.read(20)
    if (header[:6] != b"\x7fELF\x02\x01" or int.from_bytes(header[16:18], "little") != 3
            or int.from_bytes(header[18:20], "little") != {"amd64": 62, "arm64": 183}[arch]):
        fail("systemd构建库不是目标架构的ELF共享库：" + name[:160])
    dynamic = command(["readelf", "-dW", actual], work, log)
    sonames = re.findall(r"\(SONAME\).*?\[(.*?)\]", dynamic)
    if sonames != [name]:
        fail("systemd构建库SONAME与依赖映射不符：" + name[:160])
    # 固定上游归档和完整许可已随systemd工具收集；私库复用该来源，而非伪造Debian包信息。
    # 记录真实相对构建路径及修改前摘要，便于追溯同次构建，不能把绝对work路径带入载荷。
    return {"package": "", "version": version, "architecture": arch, "source": "systemd",
            "package_archive": "", "build_path": relative, "original_sha256": sha(actual)}


def check_elf(binary, arch, program, work, log, context=None):
    with binary.open("rb") as stream:
        header = stream.read(20)
    machine = {"amd64": 62, "arm64": 183}[arch]
    if (header[:6] != b"\x7fELF\x02\x01" or int.from_bytes(header[18:20], "little") != machine
            or not program and int.from_bytes(header[16:18], "little") != 3):
        fail("ELF架构不符")
    dynamic = command(["readelf", "-dW", binary], work, log)
    paths = re.findall(r"\((RUNPATH|RPATH)\).*?\[(.*?)\]", dynamic)
    if paths != [("RUNPATH", "$ORIGIN/lib" if program else "$ORIGIN")]:
        fail("ELF必须只保留相对RUNPATH")
    if not program and re.findall(r"\(SONAME\).*?\[(.*?)\]", dynamic) != [binary.name]:
        fail("共享库SONAME必须与随包文件名唯一匹配")
    for needed in re.findall(r"\(NEEDED\).*?\[(.*?)\]", dynamic):
        if "/" in needed:
            fail("ELF依赖含构建机目录")
        if needed.startswith("ld-linux-") and needed != Path(LOADERS[arch]).name:
            fail("ELF依赖含错误架构的加载器")
    versions = command(["readelf", "-VW", binary], work, log)
    if "GLIBC_PRIVATE" in versions or any(tuple(map(int, value.split("."))) > (2, 36) for value in re.findall(r"GLIBC_([0-9]+\.[0-9]+(?:\.[0-9]+)?)", versions)):
        fail("ELF需要超过glibc2.36的符号")
    headers = command(["readelf", "-lW", binary], work, log)
    interpreters = re.findall(r"Requesting program interpreter: ([^\]]*)", headers)
    # 库的来源与原始字节先由收集器核验，目标架构及ET_DYN仍受上方约束；
    # 共享库可通过PT_INTERP提供直接执行入口，不能仅因含此段就当作误收的程序。
    # 只允许无解释器或唯一的本架构加载器；程序仍必须恰有一个，多段、空段及未知路径均拒绝。
    expected_interpreters = [[LOADERS[arch]]] if program else [[], [LOADERS[arch]]]
    if interpreters not in expected_interpreters:
        # 此处是readelf成功后的策略校验，没有失败子进程日志；诊断须保留对象及来源，
        # 才能区分具体共享库的PT_INTERP内容，不能据此推断它必然是误收的可执行程序。
        context = context or {}
        source = context.get("source", {"ddcutil": "ddcutil", "busctl": "systemd", "udevadm": "systemd"}.get(binary.name, "<unknown-source>"))
        if not isinstance(source, str) or not re.fullmatch(r"systemd|ddcutil|debian-[0-9a-f]{16}", source):
            source = "<unknown-source>"
        details = {"kind": "program" if program else "shared",
                   "file": context.get("file", binary.name if program else "lib/" + binary.name),
                   "source": source}
        if source == "systemd" and not program:
            details["build_path"] = context.get("build_path", "")
        # 只输出受限相对名；异常上下文不能把宿主绝对路径、URL或认证信息带入stderr。
        for key in ("file", "build_path"):
            if key in details:
                value = details[key]
                if (not isinstance(value, str) or len(value) > 256
                        or not re.fullmatch(r"[A-Za-z0-9_+./@-]+", value)
                        or PurePosixPath(value).is_absolute() or ".." in PurePosixPath(value).parts
                        or value == "." or PurePosixPath(value).as_posix() != value):
                    details[key] = "<invalid-relative-path>"
        actual = []
        # PT_INTERP是ELF内容，允许显示绝对加载器路径，但不回显URL或userinfo；最多四项，
        # 每项256字符并逐字段JSON转义，保留总数以识别截断，防止换行和工作流命令注入。
        for value in interpreters[:4]:
            value = re.sub(r"(?i)(?:[a-z][a-z0-9+.-]*://|//)[^\s'\"<>]+", "<source-url-redacted>", value)
            value = re.sub(r"[^\s/'\"<>]*@[^\s'\"<>]+", "<userinfo-redacted>", value)
            actual.append(value[:256])
        details.update(arch=arch, elf_type=int.from_bytes(header[16:18], "little"),
                       actual_interpreters=actual, interpreter_count=len(interpreters),
                       expected_interpreters=expected_interpreters)
        fail("ELF加载器不符\n" + "\n".join(key + ": " + json.dumps(value, ensure_ascii=False)
                                          for key, value in details.items()))


def generate(args):
    if sys.version_info < (3, 11) or platform.system() != "Linux":
        fail("须在原生Debian12/Python3.11执行；不接受macOS交叉编译产物")
    native = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    if native != args.arch:
        fail("目标架构与原生runner不符")
    release = dict(line.split("=", 1) for line in Path("/etc/os-release").read_text().splitlines() if "=" in line)
    if release.get("ID", "").strip('"') != "debian" or release.get("VERSION_ID", "").strip('"') != "12":
        fail("构建边界固定为Debian12，禁止在更高glibc环境生成后改清单")
    required = ["gcc", "make", "autoconf", "automake", "autoreconf", "aclocal", "libtoolize",
                "pkg-config", "meson", "ninja", "gperf", "patchelf", "readelf", "ldd", "getconf",
                "dpkg-query", "dpkg-deb", "apt-cache", "apt-get", "m4", "gzip", "xz", "tar"]
    missing = [name for name in required if not shutil.which(name, path=ENV["PATH"])]
    if missing:
        fail("runner须预置工具（脚本不会安装）：" + ", ".join(missing))
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}", args.run_id):
        fail("run-id格式无效")
    # 每次生成独占编号；失败产物保留供诊断，不能覆盖旧产物或把半成品登记成可打包载荷。
    output = ROOT / "build" / "out"
    for parent in (output, *output.parents):
        if parent.is_symlink():
            fail("输出目录含链接")
    output.mkdir(exist_ok=True)
    run = output / args.run_id
    run.mkdir()
    write(run / ".displaykvm-run", b"displaykvm-linux-tools-v1\n")
    work = run / "work"
    work.mkdir()
    log = work / "build.log"
    log.touch(exist_ok=False)
    payload = run / "linux" / args.arch
    payload.mkdir(parents=True)
    lock_path = regular(ROOT / "build" / "linux" / "source-lock.json")
    lock = json.loads(lock_path.read_text())
    if lock["schema_version"] != 1 or lock["baseline"] != "debian-12-glibc-2.36" or {item["name"] for item in lock["sources"]} != {"ddcutil", "systemd"}:
        fail("来源锁定文件无效")
    libc = command(["getconf", "GNU_LIBC_VERSION"], work, log).strip()
    if libc != "glibc 2.36":
        fail("runner的glibc不是2.36")
    command(["pkg-config", "--exists", "glib-2.0", "libdrm >= 2.4.67", "mount", "libcap", "libxcrypt", "jansson"], work, log)
    command([sys.executable, "-c", "import jinja2"], work, log)
    tools = {}
    for name in required:
        # 全部工具版本和已安装包版本写入配方，供后续按相同原生镜像重建；不改变宿主包状态。
        if name not in {"ldd", "dpkg-query", "dpkg-deb", "apt-cache", "apt-get", "getconf", "m4", "gzip", "xz", "tar", "gperf"}:
            tools[name] = command([name, "--version"], work, log).splitlines()[0]
    installed = command(["dpkg-query", "-W", "-f=${binary:Package}\t${Version}\t${Architecture}\n"], work, log)
    environment = {"distribution": "debian-12", "glibc": libc, "architecture": args.arch,
                   "tools": tools, "installed_packages": installed.splitlines(), "environment": ENV,
                   "compiler_flags": COMPILER_FLAGS_TEMPLATE}
    sources, trees = [], {}
    for pin in lock["sources"]:
        tree, source = upstream(pin, work, payload)
        trees[pin["name"]] = tree
        sources.append(source)
    flags = COMPILER_FLAGS_TEMPLATE.replace("<work>", str(work))
    build_env = {"CFLAGS": flags, "CXXFLAGS": flags, "LDFLAGS": "-Wl,--as-needed"}
    pins = {item["name"]: item for item in lock["sources"]}
    ddc = trees["ddcutil"]
    # 上游autogen默认会立即以默认能力配置；先跳过该次configure，避免未裁剪功能隐式增加依赖。
    command(["sh", "autogen.sh"], ddc, log, extra=dict(build_env, NOCONFIGURE="1"))
    command(["sh", "configure", *pins["ddcutil"]["configure"]], ddc, log, extra=build_env)
    # ddcutil缺少DRM开发头时会静默关闭该功能；本配方必须拒绝功能缩水的成功构建。
    if not re.search(r"^#define\s+USE_LIBDRM\s+1\s*$", (ddc / "config.h").read_text(), re.MULTILINE):
        fail("ddcutil未启用固定配方的DRM能力")
    command(["make", "-j" + str(args.jobs)], ddc, log, extra=build_env)
    systemd_build = work / "systemd-build"
    command(["meson", "setup", systemd_build, trees["systemd"], *pins["systemd"]["meson"]], work, log, extra=build_env)
    # 固定systemd v258的standalone选项只筛选现有目标，不添加.standalone后缀；
    # 构建和取件必须沿用上游名称，否则Meson找不到目标或后续无法读取产物。
    command(["meson", "compile", "-C", systemd_build, "-j", str(args.jobs), "busctl", "udevadm"], work, log, extra=build_env)
    binaries = {"ddcutil": ddc / "src" / "ddcutil", "busctl": systemd_build / "busctl",
                "udevadm": systemd_build / "udevadm"}
    libraries = {}
    for binary in binaries.values():
        for name, location in resolved_dependencies(regular(binary), work, log, args.arch, systemd_build).items():
            if name not in BASELINE:
                if name in libraries and libraries[name] != location:
                    fail("不同工具解析到同名但不同来源的运行库：" + name[:160])
                libraries[name] = location
    collector = DebianCollector(work, payload, args.arch, log)
    library_records = []
    for name, source in sorted(libraries.items()):
        if source.is_relative_to(systemd_build):
            metadata = systemd_library(name, source, systemd_build, pins["systemd"]["version"], args.arch, work, log)
        else:
            metadata = collector.package(source)
        dest = payload / "lib" / name
        write(dest, regular(source).read_bytes(), 0o755)
        command(["patchelf", "--set-rpath", "$ORIGIN", dest], work, log)
        check_elf(dest, args.arch, False, work, log,
                  context=dict(metadata, file=dest.relative_to(payload).as_posix()))
        library_records.append(dict(record(dest, payload), **metadata))
    tool_records = []
    for name, source in binaries.items():
        dest = payload / name
        write(dest, regular(source).read_bytes(), 0o755)
        command(["patchelf", "--set-rpath", "$ORIGIN/lib", dest], work, log)
        check_elf(dest, args.arch, True, work, log)
        version = command([dest, "--version"], work, log)
        expected = "3.0.2" if name == "ddcutil" else "258"
        if not re.search(r"(?<![0-9.])" + re.escape(expected) + r"(?![0-9.])", version):
            fail("工具实际版本与固定源码版本不符")
        tool_records.append(dict(record(dest, payload), name=name, version=expected,
                                  source="ddcutil" if name == "ddcutil" else "systemd"))
    # 以打包后的RUNPATH再次解析全部传递依赖，非glibc依赖必须落在随包lib中。
    # 私库也单独检查，避免工具可启动却仍有传递依赖回退到构建树或runner系统目录。
    for binary in [payload / name for name in binaries] + [payload / "lib" / name for name in sorted(libraries)]:
        for soname, location in resolved_dependencies(binary, work, log, args.arch).items():
            if soname not in BASELINE and location != payload / "lib" / soname:
                fail("运行库闭包仍依赖runner系统目录：" + soname[:160])
    common = Path("/usr/share/common-licenses")
    common_licenses = []
    for source in sorted(common.iterdir()):
        actual = source.resolve(strict=True)
        if not actual.is_relative_to(common):
            fail("Debian公共许可链接越界")
        dest = payload / "licenses" / "debian-common" / source.name
        write(dest, regular(actual).read_bytes())
        common_licenses.append(record(dest, payload))
    for source in collector.sources.values():
        source["licenses"].extend(common_licenses)
        sources.append(source)
    for source in (Path(__file__).resolve(), lock_path):
        write(payload / "recipe" / source.name, regular(source).read_bytes())
    json_write(payload / "recipe" / "environment.json", environment)
    inventory = [record(path, payload) for path in sorted(payload.rglob("*")) if path.is_file()]
    manifest = {"schema_version": 1, "goos": "linux", "goarch": args.arch,
                "baseline": lock["baseline"], "tools": tool_records, "libraries": library_records,
                "sources": sources, "files": inventory}
    # manifest最后以独占写入，缺少此文件的中断目录绝不能进入核心包。
    json_write(payload / "bundled-tools.json", manifest)
    print("Linux工具载荷已生成：build/out/" + args.run_id + "/linux/" + args.arch)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    build = commands.add_parser("generate", help="在原生Debian12生成一个架构的工具和依赖闭包")
    build.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    build.add_argument("--run-id", required=True)
    build.add_argument("--jobs", type=int, default=2)
    args = parser.parse_args()
    if not 1 <= args.jobs <= 64:
        fail("jobs须在1至64之间")
    generate(args)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, KeyError, tarfile.TarError) as error:
        # 仅记录明确的受控错误，不把urllib异常中的原始URL回显到调用方日志。
        if isinstance(error, ValueError):
            print("Linux载荷生成失败：" + str(error), file=sys.stderr)
        else:
            print("Linux载荷生成失败：输入、文件系统或归档错误；请检查本次独占目录", file=sys.stderr)
        report_ci_failure(error)
        sys.exit(1)
