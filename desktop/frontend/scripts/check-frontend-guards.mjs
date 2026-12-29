import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { runGuardSelftest } from './lib/guard-selftest.mjs';
import {
  auditUnusedI18nKeys,
  extractI18nCalls,
  lineNumberAt,
  scanCodeForMissingI18nKeys,
  scanI18nLiteralKeys,
  scanTreeNoLinks,
  stripCommentsPreservingLayout,
  walkSourceFiles,
} from './lib/i18n-guard.mjs';

export {
  auditUnusedI18nKeys,
  extractI18nCalls,
  scanCodeForMissingI18nKeys,
  scanI18nLiteralKeys,
  scanTreeNoLinks,
  stripCommentsPreservingLayout,
};

const DANGEROUS_PATTERNS = [
  {
    name: 'innerHTML/outerHTML 赋值',
    regex: /\.\s*(?:innerHTML|outerHTML)\s*(?:(?:\+|\|\||&&|\?\?)=|=(?!=))/g,
  },
  {
    name: 'insertAdjacentHTML 调用',
    regex: /\binsertAdjacentHTML\s*\(/g,
  },
  {
    name: 'document.write/writeln 调用',
    regex: /\bdocument\s*\.\s*write(?:ln)?\s*\(/g,
  },
];

export function scanCodeForDangerousHtml(code, fileLabel) {
  const cleaned = stripCommentsPreservingLayout(code);
  const findings = [];
  for (const pattern of DANGEROUS_PATTERNS) {
    pattern.regex.lastIndex = 0;
    for (const match of cleaned.matchAll(pattern.regex)) {
      findings.push({
        file: fileLabel,
        line: lineNumberAt(cleaned, match.index ?? 0),
        rule: pattern.name,
        snippet: match[0].replace(/\s+/g, ' ').trim(),
      });
    }
  }
  return findings;
}

export function scanSrcDangerousHtml(srcDir) {
  scanTreeNoLinks(srcDir, '前端源码目录');
  const findings = [];
  walkSourceFiles(srcDir, { includeTests: false }, (fullPath, relPosix) => {
    const code = fs.readFileSync(fullPath, 'utf8');
    findings.push(...scanCodeForDangerousHtml(code, relPosix));
  });
  if (findings.length > 0) {
    const lines = findings.map((f) => `  - ${f.file}:${f.line} [${f.rule}] ${f.snippet}`);
    throw new Error(`检测到生产代码存在危险 HTML 操作：\n${lines.join('\n')}`);
  }
}

export function verifyArtifactDirs({ distDir, licensesDir }) {
  scanTreeNoLinks(distDir, 'dist 构建产物目录');
  const distIndex = path.join(distDir, 'index.html');
  const indexStat = fs.lstatSync(distIndex);
  if (indexStat.isSymbolicLink() || !indexStat.isFile() || indexStat.size === 0) {
    throw new Error(`dist/index.html 无效或为空：${distIndex}`);
  }
  if (fs.existsSync(path.join(distDir, 'dist-licenses'))) {
    throw new Error('dist/ 目录内严禁存在 dist-licenses/');
  }
  if (fs.existsSync(path.join(distDir, 'frontend-licenses.json'))) {
    throw new Error('dist/ 目录内严禁存在 frontend-licenses.json');
  }

  scanTreeNoLinks(licensesDir, 'dist-licenses 许可目录');
  const licManifest = path.join(licensesDir, 'frontend-licenses.json');
  const licStat = fs.lstatSync(licManifest);
  if (licStat.isSymbolicLink() || !licStat.isFile() || licStat.size === 0) {
    throw new Error(`dist-licenses/frontend-licenses.json 无效或为空：${licManifest}`);
  }
}

const VALUE_FLAGS = {
  '--src-dir': 'srcDir',
  '--dist-dir': 'distDir',
  '--licenses-dir': 'licensesDir',
  '--locales-dir': 'localesDir',
  '--go-dir': 'goDir',
};

const BOOL_FLAGS = {
  '--selftest': 'selftest',
  '--skip-artifacts': 'skipArtifacts',
  '--skip-src': 'skipSrc',
  '--check-unused': 'checkUnused',
  '-h': 'help',
  '--help': 'help',
};

function parseArgs(argv) {
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const frontendDir = path.resolve(scriptDir, '..');
  const repoRoot = path.resolve(frontendDir, '..', '..');
  const opts = {
    srcDir: path.join(frontendDir, 'src'),
    distDir: path.join(repoRoot, 'desktop', 'uiassets', 'dist'),
    licensesDir: path.join(repoRoot, 'desktop', 'uiassets', 'dist-licenses'),
    localesDir: path.join(repoRoot, 'desktop', 'i18n', 'locales'),
    goDir: path.join(repoRoot, 'desktop'),
    skipArtifacts: false,
    skipSrc: false,
    checkUnused: false,
    selftest: false,
    help: false,
  };

  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg in BOOL_FLAGS) {
      opts[BOOL_FLAGS[arg]] = true;
    } else if (arg in VALUE_FLAGS) {
      const val = argv[i + 1];
      if (!val) throw new Error(`${arg} 缺少参数值`);
      opts[VALUE_FLAGS[arg]] = val;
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
      '用法：node scripts/check-frontend-guards.mjs [--src-dir <dir>] [--dist-dir <dir>] [--licenses-dir <dir>] [--locales-dir <dir>] [--go-dir <dir>] [--skip-artifacts] [--skip-src] [--check-unused] [--selftest]\n',
    );
    return;
  }
  if (opts.selftest) {
    runGuardSelftest({
      entrypointScript: fileURLToPath(import.meta.url),
      verifyArtifactDirs,
      scanCodeForDangerousHtml,
      scanSrcDangerousHtml,
    });
    return;
  }
  if (opts.checkUnused) {
    const report = auditUnusedI18nKeys({
      srcDir: path.resolve(opts.srcDir),
      localesDir: path.resolve(opts.localesDir),
      goDir: path.resolve(opts.goDir),
    });
    process.stdout.write(
      `i18n 未使用键只读审计：总计 ${report.totalKeys}，受保护/已引用 ${report.usedCount}，未引用候选 ${report.unusedKeys.length}\n`,
    );
    for (const key of report.unusedKeys) {
      process.stdout.write(`  - ${key}\n`);
    }
    return;
  }
  if (!opts.skipSrc) {
    const resolvedSrc = path.resolve(opts.srcDir);
    scanSrcDangerousHtml(resolvedSrc);
    scanI18nLiteralKeys(resolvedSrc, path.resolve(opts.localesDir));
  }
  if (!opts.skipArtifacts) {
    verifyArtifactDirs({
      distDir: path.resolve(opts.distDir),
      licensesDir: path.resolve(opts.licensesDir),
    });
  }
  process.stdout.write('check-frontend-guards: 全部守卫检查通过\n');
}

const isEntrypoint =
  process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isEntrypoint) {
  process.stdout.on('error', (err) => {
    if (err && err.code === 'EPIPE') {
      process.exit(0);
    }
    throw err;
  });
  try {
    main();
  } catch (err) {
    process.stderr.write(`check-frontend-guards 失败：${err.message}\n`);
    process.exit(1);
  }
}
