import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const SCHEMA_VERSION = 1;
const LOCK_SOURCE = 'desktop/frontend/package-lock.json';
const TOP_KEYS = [
  'packages',
  'runtime_dependency_count',
  'schema_version',
  'source',
  'total_locked_packages',
];
const PKG_KEYS = ['dev', 'integrity', 'license', 'license_files', 'name', 'version'];
const FILE_KEYS = ['path', 'sha256'];
const SHA256_HEX_RE = /^[0-9a-f]{64}$/;
const NAME_SEGMENT_RE = /^[A-Za-z0-9._-]+$/;
// 输出相对路径严格收敛到安全 ASCII 子集，100% 满足 Go 侧 linuxPath 校验及跨平台文件系统约束。
const SAFE_LICENSE_REL_RE = /^texts\/[A-Za-z0-9.@_-]+\/[A-Za-z0-9._-]+$/;
const LICENSE_PREFIXES = ['LICENSE', 'LICENCE', 'COPYING', 'NOTICE'];

function isPlainObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function hasControlChars(value) {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) {
      return true;
    }
  }
  return false;
}

function lstatIfExists(targetPath) {
  try {
    return fs.lstatSync(targetPath);
  } catch (err) {
    if (err && err.code === 'ENOENT') {
      return null;
    }
    throw err;
  }
}

function assertNoSymlinkAncestors(targetPath, label) {
  let current = path.resolve(targetPath);
  while (true) {
    const stat = lstatIfExists(current);
    if (stat?.isSymbolicLink()) {
      throw new Error(`${label} 路径包含符号链接：${current}`);
    }
    const parent = path.dirname(current);
    if (parent === current) {
      break;
    }
    current = parent;
  }
}

function assertRelativeInside(baseReal, targetReal, label) {
  const rel = path.relative(baseReal, targetReal);
  if (rel === '' || rel.startsWith('..') || path.isAbsolute(rel)) {
    throw new Error(`${label} 逃逸出允许根目录：${targetReal}`);
  }
  return rel;
}

function assertNoSymlinkUnderBase(baseReal, relPosixPath, label) {
  const parts = relPosixPath.split('/');
  let current = baseReal;
  for (const part of parts) {
    if (!part || part === '.' || part === '..') {
      throw new Error(`${label} 含非法路径段：${relPosixPath}`);
    }
    current = path.join(current, part);
    const stat = lstatIfExists(current);
    if (stat === null) {
      return { exists: false, path: current, stat: null };
    }
    if (stat.isSymbolicLink()) {
      throw new Error(`${label} 路径包含符号链接：${current}`);
    }
  }
  return { exists: true, path: current, stat: fs.lstatSync(current) };
}

function readStrictJson(filePath, label) {
  const stat = lstatIfExists(filePath);
  if (stat === null) {
    throw new Error(`缺少 ${label}：${filePath}`);
  }
  if (stat.isSymbolicLink()) {
    throw new Error(`${label} 不能是符号链接：${filePath}`);
  }
  if (!stat.isFile()) {
    throw new Error(`${label} 不是普通文件：${filePath}`);
  }
  const buf = fs.readFileSync(filePath);
  if (buf.length >= 3 && buf[0] === 0xef && buf[1] === 0xbb && buf[2] === 0xbf) {
    throw new Error(`${label} 包含不允许的 UTF-8 BOM：${filePath}`);
  }
  if (buf.includes(0)) {
    throw new Error(`${label} 包含不允许的 NUL 字节：${filePath}`);
  }
  const text = buf.toString('utf8');
  if (text.startsWith('\uFEFF')) {
    throw new Error(`${label} 包含不允许的 BOM 字符：${filePath}`);
  }
  let parsed;
  try {
    parsed = JSON.parse(text);
  } catch (err) {
    throw new Error(`${label} JSON 解析失败（${filePath}）：${err.message}`);
  }
  if (!isPlainObject(parsed)) {
    throw new Error(`${label} 顶层必须是 JSON 对象：${filePath}`);
  }
  return parsed;
}

function validateLockKey(pkgPath) {
  if (typeof pkgPath !== 'string' || pkgPath.length === 0) {
    throw new Error('锁文件存在非法包键名');
  }
  if (hasControlChars(pkgPath) || pkgPath.includes('\\') || pkgPath.startsWith('/')) {
    throw new Error(`锁文件包路径非法：${pkgPath}`);
  }
  const parts = pkgPath.split('/');
  for (const part of parts) {
    if (!part || part === '.' || part === '..') {
      throw new Error(`锁文件包路径含非法段：${pkgPath}`);
    }
  }
  const marker = 'node_modules/';
  const idx = pkgPath.lastIndexOf(marker);
  if (idx === -1) {
    throw new Error(`锁文件包路径缺少 node_modules/ 段：${pkgPath}`);
  }
  const inferredName = pkgPath.slice(idx + marker.length);
  if (!inferredName) {
    throw new Error(`无法从锁文件包路径推断包名：${pkgPath}`);
  }
  return inferredName;
}

function validatePackageName(name, pkgPath) {
  if (typeof name !== 'string' || name.length === 0 || name !== name.trim()) {
    throw new Error(`包名非法（${pkgPath}）：${String(name)}`);
  }
  if (hasControlChars(name) || name.includes('\\') || name.startsWith('/')) {
    throw new Error(`包名含非法字符（${pkgPath}）：${name}`);
  }
  const parts = name.split('/');
  if (parts.length === 1) {
    const seg = parts[0];
    if (seg === '.' || seg === '..' || !NAME_SEGMENT_RE.test(seg)) {
      throw new Error(`包名格式非法（${pkgPath}）：${name}`);
    }
    return name;
  }
  if (parts.length === 2) {
    const [scope, pkg] = parts;
    if (
      !scope.startsWith('@') ||
      scope.length < 2 ||
      !NAME_SEGMENT_RE.test(scope.slice(1)) ||
      scope.slice(1) === '.' ||
      scope.slice(1) === '..' ||
      pkg === '.' ||
      pkg === '..' ||
      !NAME_SEGMENT_RE.test(pkg)
    ) {
      throw new Error(`scoped 包名格式非法（${pkgPath}）：${name}`);
    }
    return name;
  }
  throw new Error(`包名层级非法（${pkgPath}）：${name}`);
}

function validateVersion(version, pkgKey) {
  if (typeof version !== 'string' || version.length === 0 || version !== version.trim()) {
    throw new Error(`依赖缺少有效版本：${pkgKey}`);
  }
  if (
    hasControlChars(version) ||
    version.includes('/') ||
    version.includes('\\') ||
    version === '.' ||
    version === '..' ||
    version.includes('..')
  ) {
    throw new Error(`依赖版本号非法（${pkgKey}）：${version}`);
  }
  return version;
}

function validateFileName(fileName, pkgKey) {
  if (typeof fileName !== 'string' || fileName.length === 0) {
    throw new Error(`许可文件名非法（${pkgKey}）`);
  }
  if (
    hasControlChars(fileName) ||
    fileName.includes('/') ||
    fileName.includes('\\') ||
    fileName === '.' ||
    fileName === '..'
  ) {
    throw new Error(`许可文件名含非法路径字符（${pkgKey}）：${fileName}`);
  }
  return fileName;
}

// 使用可逆无碰撞编码（仅保留 ASCII [A-Za-z0-9.-]），避免 @scope/pkg 与转义串冲突。
function encodeSegment(raw) {
  let out = '';
  for (let i = 0; i < raw.length; i += 1) {
    const code = raw.charCodeAt(i);
    const isSafe =
      (code >= 0x41 && code <= 0x5a) ||
      (code >= 0x61 && code <= 0x7a) ||
      (code >= 0x30 && code <= 0x39) ||
      code === 0x2e ||
      code === 0x2d;
    if (isSafe) {
      out += raw[i];
    } else {
      out += `_${code.toString(16).padStart(2, '0')}_`;
    }
  }
  if (!out || out === '.' || out === '..' || out.endsWith('.') || out.endsWith(' ')) {
    throw new Error(`编码后的目录名不安全：${raw} -> ${out}`);
  }
  return out;
}

function isLicenseFileName(name) {
  const upper = name.toUpperCase();
  return LICENSE_PREFIXES.some((prefix) => upper.startsWith(prefix));
}

function compareCodeUnits(a, b) {
  if (a < b) return -1;
  if (a > b) return 1;
  return 0;
}

function matchesHostList(list, currentValue) {
  if (!Array.isArray(list) || list.length === 0) {
    return true;
  }
  const positives = [];
  for (const item of list) {
    if (typeof item !== 'string') continue;
    if (item === 'any') return true;
    if (item.startsWith('!')) {
      if (item.slice(1) === currentValue) {
        return false;
      }
    } else {
      positives.push(item);
    }
  }
  if (positives.length === 0) {
    return true;
  }
  return positives.includes(currentValue);
}

function isNonHostOptional(meta) {
  if (!meta.optional) return false;
  if (!matchesHostList(meta.os, process.platform)) return true;
  if (!matchesHostList(meta.cpu, process.arch)) return true;
  return false;
}

function collectPackageLicense(frontendReal, pkgPath, meta, pkgKey) {
  const check = assertNoSymlinkUnderBase(frontendReal, pkgPath, `依赖目录 ${pkgKey}`);
  if (!check.exists) {
    throw new Error(`运行时依赖目录不存在：${pkgPath}（${pkgKey}）`);
  }
  if (!check.stat.isDirectory()) {
    throw new Error(`运行时依赖路径不是目录：${pkgPath}（${pkgKey}）`);
  }
  const pkgReal = fs.realpathSync(check.path);
  assertRelativeInside(frontendReal, pkgReal, `依赖目录 ${pkgKey}`);

  let license = typeof meta.license === 'string' ? meta.license.trim() : '';
  if (!license) {
    const pkgJsonCheck = assertNoSymlinkUnderBase(
      pkgReal,
      'package.json',
      `依赖 package.json ${pkgKey}`,
    );
    if (pkgJsonCheck.exists) {
      const pkgJson = readStrictJson(pkgJsonCheck.path, `${pkgKey} package.json`);
      if (typeof pkgJson.license === 'string') {
        license = pkgJson.license.trim();
      } else if (isPlainObject(pkgJson.license) && typeof pkgJson.license.type === 'string') {
        license = pkgJson.license.type.trim();
      }
    }
  }
  if (!license) {
    throw new Error(`运行时依赖缺少 license 声明：${pkgKey}`);
  }

  const entries = fs.readdirSync(pkgReal, { withFileTypes: false }).sort(compareCodeUnits);
  const files = [];
  for (const name of entries) {
    if (!isLicenseFileName(name)) continue;
    validateFileName(name, pkgKey);
    const fullPath = path.join(pkgReal, name);
    const stat = lstatIfExists(fullPath);
    if (stat === null) continue;
    if (stat.isSymbolicLink()) {
      throw new Error(`许可文件不能是符号链接：${fullPath}`);
    }
    if (!stat.isFile()) {
      continue;
    }
    const fileReal = fs.realpathSync(fullPath);
    assertRelativeInside(pkgReal, fileReal, `许可文件 ${pkgKey}/${name}`);
    const content = fs.readFileSync(fileReal);
    if (content.length === 0) {
      throw new Error(`许可文件为空：${fullPath}`);
    }
    const sha256 = crypto.createHash('sha256').update(content).digest('hex');
    files.push({ fileName: name, content, sha256 });
  }

  if (files.length === 0) {
    throw new Error(`运行时依赖缺少 LICENSE/NOTICE 原文文件：${pkgKey}`);
  }

  return { license, files };
}

function listFilesStrict(rootDir, label) {
  const result = [];
  const walk = (currentDir, relPrefix) => {
    const entries = fs.readdirSync(currentDir).sort(compareCodeUnits);
    for (const entry of entries) {
      const fullPath = path.join(currentDir, entry);
      const relPath = relPrefix ? `${relPrefix}/${entry}` : entry;
      let stat;
      try {
        stat = fs.lstatSync(fullPath);
      } catch (err) {
        throw new Error(`${label} 读取条目失败（${fullPath}）：${err.message}`);
      }
      if (stat.isSymbolicLink()) {
        throw new Error(`${label} 含符号链接：${fullPath}`);
      }
      if (stat.isDirectory()) {
        walk(fullPath, relPath);
      } else if (stat.isFile()) {
        result.push(relPath);
      } else {
        throw new Error(`${label} 含非普通文件：${fullPath}`);
      }
    }
  };
  walk(rootDir, '');
  return result.sort(compareCodeUnits);
}

function verifyOutputSchemaAndTree(outDir, manifest) {
  const topKeys = Object.keys(manifest).sort(compareCodeUnits);
  assert.deepEqual(topKeys, TOP_KEYS, `清单顶层键不匹配：${topKeys.join(',')}`);
  assert.equal(manifest.schema_version, SCHEMA_VERSION);
  assert.equal(manifest.source, LOCK_SOURCE);
  assert.equal(typeof manifest.total_locked_packages, 'number');
  assert.equal(Array.isArray(manifest.packages), true);
  assert.equal(manifest.runtime_dependency_count, manifest.packages.length);

  const expectedFiles = new Set();
  const expectedFilesLower = new Set();
  for (const pkg of manifest.packages) {
    const pkgKeys = Object.keys(pkg).sort(compareCodeUnits);
    assert.deepEqual(pkgKeys, PKG_KEYS, `包条目键不匹配：${pkgKeys.join(',')}`);
    assert.equal(pkg.dev, false, `运行时清单严禁包含 dev 包：${pkg.name}@${pkg.version}`);
    assert.equal(Array.isArray(pkg.license_files), true);
    assert.equal(pkg.license_files.length >= 1, true);
    for (const lf of pkg.license_files) {
      const lfKeys = Object.keys(lf).sort(compareCodeUnits);
      assert.deepEqual(lfKeys, FILE_KEYS, `license_files 键不匹配：${lfKeys.join(',')}`);
      assert.equal(typeof lf.path, 'string');
      assert.equal(lf.path.startsWith('texts/'), true);
      assert.equal(SAFE_LICENSE_REL_RE.test(lf.path), true, `许可原文路径含不安全字符：${lf.path}`);
      assert.equal(SHA256_HEX_RE.test(lf.sha256), true);
      const lower = lf.path.toLowerCase();
      assert.equal(expectedFiles.has(lf.path), false, `重复路径：${lf.path}`);
      assert.equal(expectedFilesLower.has(lower), false, `大小写碰撞路径：${lf.path}`);
      expectedFiles.add(lf.path);
      expectedFilesLower.add(lower);
    }
  }

  const allFiles = listFilesStrict(outDir, 'dist-licenses 输出目录');
  const diskTextFiles = allFiles.filter((f) => f.startsWith('texts/')).sort(compareCodeUnits);
  const expectedSorted = [...expectedFiles].sort(compareCodeUnits);
  assert.deepEqual(diskTextFiles, expectedSorted, 'texts/ 磁盘文件与清单未 1:1 匹配');
  assert.deepEqual(
    allFiles,
    ['frontend-licenses.json', ...expectedSorted].sort(compareCodeUnits),
    'dist-licenses 目录含未声明的额外文件',
  );
}

export function exportFrontendLicenses({ frontendDir, outDir }) {
  const resolvedFrontend = path.resolve(frontendDir);
  const resolvedOut = path.resolve(outDir);

  const frontendStat = lstatIfExists(resolvedFrontend);
  if (frontendStat === null || !frontendStat.isDirectory()) {
    throw new Error(`前端目录不存在或不是目录：${resolvedFrontend}`);
  }
  if (frontendStat.isSymbolicLink()) {
    throw new Error(`前端目录不能是符号链接：${resolvedFrontend}`);
  }
  const frontendReal = fs.realpathSync(resolvedFrontend);

  // 禁止将 dist-licenses 写入 dist/，避免被 //go:embed all:dist 误内嵌。
  const siblingDist = path.resolve(frontendReal, '..', 'uiassets', 'dist');
  const relToDist = path.relative(siblingDist, resolvedOut);
  if (relToDist === '' || (!relToDist.startsWith('..') && !path.isAbsolute(relToDist))) {
    throw new Error(`许可输出目录不得位于 dist/ 内：${resolvedOut}`);
  }

  assertNoSymlinkAncestors(resolvedOut, '许可输出路径');

  const outStat = lstatIfExists(resolvedOut);
  if (outStat?.isSymbolicLink()) {
    throw new Error(`许可输出目录不能是符号链接（含悬空软链）：${resolvedOut}`);
  }
  if (outStat !== null && !outStat.isDirectory()) {
    throw new Error(`许可输出路径已存在且不是目录：${resolvedOut}`);
  }

  const outParent = path.dirname(resolvedOut);
  const parentStat = lstatIfExists(outParent);
  if (parentStat?.isSymbolicLink()) {
    throw new Error(`许可输出父目录不能是符号链接：${outParent}`);
  }
  if (parentStat !== null && !parentStat.isDirectory()) {
    throw new Error(`许可输出父路径不是目录：${outParent}`);
  }

  const lockCheck = assertNoSymlinkUnderBase(frontendReal, 'package-lock.json', '锁文件');
  if (!lockCheck.exists) {
    throw new Error(`缺少前端锁文件：${path.join(frontendReal, 'package-lock.json')}`);
  }
  const lock = readStrictJson(lockCheck.path, 'package-lock.json');
  if (!isPlainObject(lock.packages)) {
    throw new Error('package-lock.json 缺少有效的 packages 对象');
  }

  const groups = new Map();
  let totalLockedPackages = 0;

  for (const [pkgPath, meta] of Object.entries(lock.packages)) {
    if (pkgPath === '') continue;
    if (!isPlainObject(meta)) {
      throw new Error(`锁文件包条目不是对象：${pkgPath}`);
    }
    totalLockedPackages += 1;
    const inferredName = validateLockKey(pkgPath);
    const rawName =
      typeof meta.name === 'string' && meta.name.length > 0 ? meta.name : inferredName;
    const name = validatePackageName(rawName, pkgPath);
    const version = validateVersion(meta.version, `${pkgPath}`);
    const key = `${name}@${version}`;
    let group = groups.get(key);
    if (!group) {
      group = {
        name,
        version,
        key,
        instances: [],
      };
      groups.set(key, group);
    }
    group.instances.push({
      pkgPath,
      meta,
      isDev: Boolean(meta.dev || meta.devOptional),
      isOptional: Boolean(meta.optional),
    });
  }

  const runtimeGroups = [];
  for (const group of groups.values()) {
    // 同一 name@version 在多个路径出现时，只要任一实例非 dev: true 即归运行时依赖。
    const runtimeInstances = group.instances.filter((inst) => !inst.isDev);
    if (runtimeInstances.length === 0) {
      continue;
    }
    runtimeGroups.push({
      ...group,
      runtimeInstances,
    });
  }

  runtimeGroups.sort(
    (a, b) => compareCodeUnits(a.name, b.name) || compareCodeUnits(a.version, b.version),
  );

  const packages = [];
  const filePayloads = [];
  const seenRelPaths = new Set();
  const seenRelPathsLower = new Set();

  for (const group of runtimeGroups) {
    // 优先选择已存在的非 dev 实例；所有路径仍逐级拒软链。
    let chosen = null;
    let allMissingNonHostOptional = true;
    for (const inst of group.runtimeInstances) {
      const check = assertNoSymlinkUnderBase(frontendReal, inst.pkgPath, `依赖目录 ${group.key}`);
      if (check.exists) {
        chosen = inst;
        allMissingNonHostOptional = false;
        break;
      }
      if (!isNonHostOptional(inst.meta)) {
        allMissingNonHostOptional = false;
      }
    }
    if (chosen === null) {
      if (allMissingNonHostOptional) {
        continue;
      }
      const firstPath = group.runtimeInstances[0].pkgPath;
      throw new Error(`运行时依赖未安装或目录缺失：${firstPath}（${group.key}）`);
    }

    const collected = collectPackageLicense(frontendReal, chosen.pkgPath, chosen.meta, group.key);
    const encodedDir = `${encodeSegment(group.name)}@${encodeSegment(group.version)}`;
    const licenseFiles = [];

    for (const f of collected.files) {
      // 对许可文件名同样走可逆无碰撞编码，避免空格、括号、+ 等字符越过 Go linuxPath 或引发跨平台差异。
      const relPath = `texts/${encodedDir}/${encodeSegment(f.fileName)}`;
      const lower = relPath.toLowerCase();
      if (seenRelPaths.has(relPath) || seenRelPathsLower.has(lower)) {
        throw new Error(`许可原文目标路径冲突：${relPath}`);
      }
      seenRelPaths.add(relPath);
      seenRelPathsLower.add(lower);
      licenseFiles.push({
        path: relPath,
        sha256: f.sha256,
      });
      filePayloads.push({
        relPath,
        content: f.content,
      });
    }

    packages.push({
      name: group.name,
      version: group.version,
      license: collected.license,
      integrity: typeof chosen.meta.integrity === 'string' ? chosen.meta.integrity : '',
      dev: false,
      license_files: licenseFiles,
    });
  }

  if (packages.length === 0) {
    throw new Error('未发现运行时前端依赖');
  }

  const manifest = {
    schema_version: SCHEMA_VERSION,
    source: LOCK_SOURCE,
    runtime_dependency_count: packages.length,
    total_locked_packages: totalLockedPackages,
    packages,
  };

  fs.mkdirSync(outParent, { recursive: true });
  const stageDir = path.join(
    outParent,
    `.dist-licenses.tmp.${process.pid}.${crypto.randomBytes(6).toString('hex')}`,
  );
  const backupDir = path.join(
    outParent,
    `.dist-licenses.bak.${process.pid}.${crypto.randomBytes(6).toString('hex')}`,
  );

  let replaced = false;
  try {
    fs.mkdirSync(path.join(stageDir, 'texts'), { recursive: true });
    for (const payload of filePayloads) {
      const target = path.join(stageDir, payload.relPath);
      fs.mkdirSync(path.dirname(target), { recursive: true });
      fs.writeFileSync(target, payload.content, { mode: 0o644 });
    }
    fs.writeFileSync(
      path.join(stageDir, 'frontend-licenses.json'),
      `${JSON.stringify(manifest, null, 2)}\n`,
      { encoding: 'utf8', mode: 0o644 },
    );

    verifyOutputSchemaAndTree(stageDir, manifest);

    const existingOut = lstatIfExists(resolvedOut);
    if (existingOut !== null) {
      if (existingOut.isSymbolicLink() || !existingOut.isDirectory()) {
        throw new Error(`许可输出路径状态异常：${resolvedOut}`);
      }
      fs.renameSync(resolvedOut, backupDir);
    }
    try {
      fs.renameSync(stageDir, resolvedOut);
      replaced = true;
    } catch (err) {
      if (lstatIfExists(backupDir) !== null) {
        fs.renameSync(backupDir, resolvedOut);
      }
      throw err;
    }
    if (lstatIfExists(backupDir) !== null) {
      fs.rmSync(backupDir, { recursive: true, force: true });
    }
  } finally {
    if (!replaced && lstatIfExists(stageDir) !== null) {
      fs.rmSync(stageDir, { recursive: true, force: true });
    }
  }

  return manifest;
}

function runSelftest() {
  const tmpBase = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'dk-lic-selftest-')));

  const makeFixture = (name, lockObj, files = {}) => {
    const root = path.join(tmpBase, name);
    const frontendDir = path.join(root, 'frontend');
    fs.mkdirSync(path.join(frontendDir, 'node_modules'), { recursive: true });
    if (lockObj !== undefined) {
      const content =
        typeof lockObj === 'string' || Buffer.isBuffer(lockObj)
          ? lockObj
          : JSON.stringify(lockObj, null, 2);
      fs.writeFileSync(path.join(frontendDir, 'package-lock.json'), content);
    }
    for (const [relPath, content] of Object.entries(files)) {
      const full = path.join(frontendDir, relPath);
      fs.mkdirSync(path.dirname(full), { recursive: true });
      fs.writeFileSync(full, content);
    }
    return {
      root,
      frontendDir,
      outDir: path.join(root, 'dist-licenses'),
    };
  };

  try {
    // 1. 正向全流程：运行时普通包、scoped 包（无 name 字段从末段提取）、dev 包排除
    {
      const f = makeFixture(
        'positive',
        {
          name: 'app',
          lockfileVersion: 3,
          packages: {
            '': { name: 'app' },
            'node_modules/alpha': {
              version: '1.2.3',
              license: 'MIT',
              integrity: 'sha512-alpha',
            },
            'node_modules/parent/node_modules/@scope/beta': {
              version: '2.0.0',
              integrity: 'sha512-beta',
            },
            'node_modules/dev-only': {
              version: '0.1.0',
              license: 'ISC',
              dev: true,
            },
          },
        },
        {
          'node_modules/alpha/LICENSE': 'MIT Alpha License Text\n',
          'node_modules/parent/node_modules/@scope/beta/package.json': JSON.stringify({
            license: { type: 'Apache-2.0' },
          }),
          'node_modules/parent/node_modules/@scope/beta/LICENSE.md': 'Apache Beta License\n',
          'node_modules/dev-only/LICENSE': 'Dev Only License\n',
        },
      );
      const manifest = exportFrontendLicenses(f);
      verifyOutputSchemaAndTree(f.outDir, manifest);
      assert.equal(manifest.runtime_dependency_count, 2);
      assert.equal(manifest.total_locked_packages, 3);
      assert.equal(manifest.packages[0].name, '@scope/beta');
      assert.equal(manifest.packages[0].license, 'Apache-2.0');
      assert.equal(manifest.packages[1].name, 'alpha');
      const alphaSha = crypto.createHash('sha256').update('MIT Alpha License Text\n').digest('hex');
      assert.equal(manifest.packages[1].license_files[0].sha256, alphaSha);
      assert.equal(
        manifest.packages.some((p) => p.name === 'dev-only'),
        false,
      );
      const textDirEntries = fs.readdirSync(path.join(f.outDir, 'texts'));
      assert.equal(
        textDirEntries.some((d) => d.includes('dev-only')),
        false,
      );
    }

    // 2. 空 packages 与缺 package-lock.json
    {
      const emptyLock = makeFixture('empty', { packages: {} });
      assert.throws(() => exportFrontendLicenses(emptyLock), /未发现运行时前端依赖/);

      const missingLock = makeFixture('missing-lock', undefined);
      assert.throws(() => exportFrontendLicenses(missingLock), /缺少/);
    }

    // 3. 畸形 JSON / UTF-8 BOM / NUL 字节
    {
      const badJson = makeFixture('bad-json', '{broken');
      assert.throws(() => exportFrontendLicenses(badJson), /JSON 解析失败/);

      const bomJson = makeFixture(
        'bom-json',
        Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), Buffer.from('{"packages":{}}')]),
      );
      assert.throws(() => exportFrontendLicenses(bomJson), /BOM/);

      const nulJson = makeFixture('nul-json', Buffer.from('{"packages":{}}\0'));
      assert.throws(() => exportFrontendLicenses(nulJson), /NUL/);
    }

    // 4. 运行时依赖缺 LICENSE 原文或缺少 license 声明
    {
      const noLicenseFile = makeFixture(
        'no-lic-file',
        {
          packages: {
            'node_modules/no-file': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/no-file/package.json': JSON.stringify({ name: 'no-file', license: 'MIT' }),
        },
      );
      assert.throws(() => exportFrontendLicenses(noLicenseFile), /缺少 LICENSE\/NOTICE 原文文件/);

      const noLicenseDecl = makeFixture(
        'no-lic-decl',
        {
          packages: {
            'node_modules/no-decl': { version: '1.0.0' },
          },
        },
        {
          'node_modules/no-decl/LICENSE': 'MIT text\n',
        },
      );
      assert.throws(() => exportFrontendLicenses(noLicenseDecl), /缺少 license 声明/);
    }

    // 5. scoped 包名含 ../ 越界与符号链接原文
    {
      const traversal = makeFixture('traversal', {
        packages: {
          'node_modules/@scope/../evil': { version: '1.0.0', license: 'MIT' },
        },
      });
      assert.throws(() => exportFrontendLicenses(traversal), /非法/);

      const badName = makeFixture('bad-name', {
        packages: {
          'node_modules/pkg': { name: '@scope/../evil', version: '1.0.0', license: 'MIT' },
        },
      });
      assert.throws(() => exportFrontendLicenses(badName), /非法/);

      const symlinkLic = makeFixture(
        'symlink-lic',
        {
          packages: {
            'node_modules/sympkg': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/sympkg/README.txt': 'outside\n',
        },
      );
      const outsideFile = path.join(symlinkLic.root, 'outside-license.txt');
      fs.writeFileSync(outsideFile, 'secret\n');
      fs.symlinkSync(outsideFile, path.join(symlinkLic.frontendDir, 'node_modules/sympkg/LICENSE'));
      assert.throws(() => exportFrontendLicenses(symlinkLic), /符号链接/);
    }

    // 6. 悬空软链输出目录
    {
      const dangling = makeFixture(
        'dangling-out',
        {
          packages: {
            'node_modules/okpkg': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/okpkg/LICENSE': 'OK MIT\n',
        },
      );
      const nonexistentTarget = path.join(dangling.root, 'does-not-exist');
      fs.symlinkSync(nonexistentTarget, dangling.outDir);
      assert.throws(() => exportFrontendLicenses(dangling), /符号链接/);
      assert.equal(fs.existsSync(nonexistentTarget), false);
    }

    // 7. 双路径同版本（一 dev: true 一运行时）合并归为 dev: false
    {
      const dual = makeFixture(
        'dual-path',
        {
          packages: {
            'node_modules/shared': {
              version: '1.0.0',
              license: 'MIT',
              dev: true,
            },
            'node_modules/host/node_modules/shared': {
              version: '1.0.0',
              license: 'MIT',
              dev: false,
            },
          },
        },
        {
          'node_modules/host/node_modules/shared/LICENSE': 'Shared MIT\n',
        },
      );
      const manifest = exportFrontendLicenses(dual);
      verifyOutputSchemaAndTree(dual.outDir, manifest);
      assert.equal(manifest.runtime_dependency_count, 1);
      assert.equal(manifest.total_locked_packages, 2);
      assert.equal(manifest.packages[0].name, 'shared');
      assert.equal(manifest.packages[0].dev, false);
    }

    // 8. 未安装的非宿主 OS dev: true / optional: true 工具包被隔离且零泄漏
    {
      const otherOs = process.platform === 'win32' ? 'linux' : 'win32';
      const opt = makeFixture(
        'optional-non-host',
        {
          packages: {
            'node_modules/real-rt': {
              version: '1.0.0',
              license: 'MIT',
            },
            'node_modules/@tool/native-other-os': {
              version: '9.9.9',
              license: 'MIT',
              dev: true,
              optional: true,
              os: [otherOs],
            },
            'node_modules/@rt/optional-other-os': {
              version: '2.2.2',
              license: 'MIT',
              dev: false,
              optional: true,
              os: [otherOs],
            },
            'node_modules/@tool/dev-optional-only': {
              version: '3.3.3',
              license: 'MIT',
              devOptional: true,
            },
          },
        },
        {
          'node_modules/real-rt/LICENSE': 'Real Runtime License\n',
        },
      );
      const manifest = exportFrontendLicenses(opt);
      verifyOutputSchemaAndTree(opt.outDir, manifest);
      assert.equal(manifest.runtime_dependency_count, 1);
      assert.equal(manifest.total_locked_packages, 4);
      assert.equal(manifest.packages[0].name, 'real-rt');
      const entries = fs.readdirSync(path.join(opt.outDir, 'texts'));
      assert.equal(entries.length, 1);
    }

    // 9. 无碰撞编码检查与额外文件校验
    {
      assert.notEqual(encodeSegment('@a/b'), encodeSegment('_40_a_2f_b'));
      assert.notEqual(encodeSegment('a_b'), encodeSegment('a_5f_b'));

      const extra = makeFixture(
        'extra-file',
        {
          packages: {
            'node_modules/solo': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/solo/LICENSE': 'Solo MIT\n',
        },
      );
      const manifest = exportFrontendLicenses(extra);
      fs.writeFileSync(path.join(extra.outDir, 'texts', 'rogue.txt'), 'rogue\n');
      assert.throws(() => verifyOutputSchemaAndTree(extra.outDir, manifest), /1:1/);
    }

    // 10. 禁止输出到 dist/ 内部
    {
      const intoDist = makeFixture(
        'into-dist',
        {
          packages: {
            'node_modules/solo': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/solo/LICENSE': 'Solo MIT\n',
        },
      );
      const badOut = path.join(intoDist.root, 'uiassets', 'dist', 'licenses');
      assert.throws(
        () => exportFrontendLicenses({ frontendDir: intoDist.frontendDir, outDir: badOut }),
        /dist\//,
      );
    }

    // 11. 含空格/括号/+ 等特殊字符的许可文件名编码后仅含安全字符，且与下划线文件无碰撞
    {
      const specialName = makeFixture(
        'special-license-name',
        {
          packages: {
            'node_modules/special-pkg': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/special-pkg/LICENSE (MIT).txt': 'MIT with parens\n',
          'node_modules/special-pkg/LICENSE+NOTICE.txt': 'MIT plus notice\n',
          'node_modules/special-pkg/LICENSE_RAW.txt': 'MIT underscore\n',
        },
      );
      const manifest = exportFrontendLicenses(specialName);
      verifyOutputSchemaAndTree(specialName.outDir, manifest);
      const relPaths = manifest.packages[0].license_files.map((lf) => lf.path);
      assert.equal(relPaths.length, 3);
      for (const rel of relPaths) {
        assert.equal(SAFE_LICENSE_REL_RE.test(rel), true, `应仅含 linuxPath 安全字符：${rel}`);
        assert.equal(/[\s()+\\]/.test(rel), false, `不应含空格/括号/+：${rel}`);
      }
      assert.equal(
        relPaths.includes(`texts/special-pkg@1.0.0/${encodeSegment('LICENSE (MIT).txt')}`),
        true,
      );
    }

    // 12. 输出路径祖先目录为符号链接（目标尚未创建）必须被拦截
    {
      const ancestor = makeFixture(
        'symlink-ancestor-out',
        {
          packages: {
            'node_modules/okpkg': { version: '1.0.0', license: 'MIT' },
          },
        },
        {
          'node_modules/okpkg/LICENSE': 'OK MIT\n',
        },
      );
      const realBase = path.join(ancestor.root, 'real-base');
      const linkBase = path.join(ancestor.root, 'link-base');
      fs.mkdirSync(realBase, { recursive: true });
      fs.symlinkSync(realBase, linkBase);
      assert.throws(
        () =>
          exportFrontendLicenses({
            frontendDir: ancestor.frontendDir,
            outDir: path.join(linkBase, 'nested', 'dist-licenses'),
          }),
        /符号链接/,
      );
    }

    process.stdout.write('export-frontend-licenses --selftest: 全部断言通过\n');
  } finally {
    fs.rmSync(tmpBase, { recursive: true, force: true });
  }
}

function parseArgs(argv) {
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const defaultFrontendDir = path.resolve(scriptDir, '..');
  const opts = {
    frontendDir: defaultFrontendDir,
    outDir: path.resolve(defaultFrontendDir, '..', 'uiassets', 'dist-licenses'),
    selftest: false,
    help: false,
  };

  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--selftest') {
      opts.selftest = true;
    } else if (arg === '-h' || arg === '--help') {
      opts.help = true;
    } else if (arg === '--frontend-dir') {
      const val = argv[i + 1];
      if (!val) throw new Error('--frontend-dir 缺少参数值');
      opts.frontendDir = val;
      i += 1;
    } else if (arg === '--out-dir') {
      const val = argv[i + 1];
      if (!val) throw new Error('--out-dir 缺少参数值');
      opts.outDir = val;
      i += 1;
    } else {
      throw new Error(`未知参数：${arg}`);
    }
  }
  return opts;
}

function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    process.stdout.write(
      '用法：node scripts/export-frontend-licenses.mjs [--frontend-dir <dir>] [--out-dir <dir>] [--selftest]\n',
    );
    return;
  }
  if (opts.selftest) {
    runSelftest();
    return;
  }
  const manifest = exportFrontendLicenses({
    frontendDir: opts.frontendDir,
    outDir: opts.outDir,
  });
  process.stdout.write(
    `已导出前端运行时许可：${manifest.runtime_dependency_count} 个依赖 -> ${path.resolve(opts.outDir)}\n`,
  );
}

const isEntrypoint =
  process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isEntrypoint) {
  try {
    main();
  } catch (err) {
    process.stderr.write(`export-frontend-licenses 失败：${err.message}\n`);
    process.exit(1);
  }
}
