import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const SOURCE_EXTS = new Set(['.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs', '.mts', '.cts']);
const TEST_FILE_RE = /\.(?:test|spec)\.(?:[cm]?[jt]sx?)$/;
const REGEX_PRECEDING_KEYWORDS = new Set([
  'return',
  'case',
  'throw',
  'typeof',
  'void',
  'delete',
  'in',
  'instanceof',
  'of',
  'new',
  'yield',
  'await',
  'else',
  'do',
]);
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

function isIdentChar(ch) {
  return /[A-Za-z0-9_$]/.test(ch);
}

function canStartRegex(prevToken) {
  if (!prevToken) return true;
  if (REGEX_PRECEDING_KEYWORDS.has(prevToken)) return true;
  // 排除 < 和 >，避免 JSX 闭合标签 </div> 被误判为正则字面量起点。
  return /^[=(,:;!&|?{}[~^+\-*%]$/u.test(prevToken);
}

function lineNumberAt(text, index) {
  let line = 1;
  for (let i = 0; i < index; i += 1) {
    if (text.charCodeAt(i) === 10) {
      line += 1;
    }
  }
  return line;
}

// 轻量词法状态机：跳过字符串/模板字面量/正则字面量（含转义），并将注释替换为空白符以保持行号一致。
export function stripCommentsPreservingLayout(code) {
  const out = [];
  const templateBraceStack = [];
  let i = 0;
  let prevToken = '';
  let state = 'normal';
  let inRegexClass = false;

  const pushBlank = (ch) => {
    out.push(ch === '\n' || ch === '\r' ? ch : ' ');
  };

  while (i < code.length) {
    const ch = code[i];
    const next = code[i + 1];

    if (state === 'lineComment') {
      if (ch === '\n') {
        out.push('\n');
        state = 'normal';
      } else {
        pushBlank(ch);
      }
      i += 1;
      continue;
    }

    if (state === 'blockComment') {
      if (ch === '*' && next === '/') {
        out.push(' ', ' ');
        i += 2;
        state = 'normal';
      } else {
        pushBlank(ch);
        i += 1;
      }
      continue;
    }

    if (state === 'singleQuote' || state === 'doubleQuote') {
      const quote = state === 'singleQuote' ? "'" : '"';
      if (ch === '\\' && i + 1 < code.length) {
        // 兼容反斜杠转义续行（含 CRLF 步长 3），避免将换行符误判为未闭合字符串行尾。
        const step = next === '\r' && code[i + 2] === '\n' ? 3 : 2;
        for (let k = 0; k < step; k += 1) {
          pushBlank(code[i + k]);
        }
        i += step;
        continue;
      }
      if (ch === '\n' || ch === '\r') {
        // 单双引号字面量不可跨未转义换行；遇行尾回退至 normal，防止 JSX 撇号吞掉后续代码行。
        out.push(ch);
        state = 'normal';
        i += 1;
        continue;
      }
      if (ch === quote) {
        out.push(ch);
        state = 'normal';
        prevToken = 'str';
        i += 1;
        continue;
      }
      pushBlank(ch);
      i += 1;
      continue;
    }

    if (state === 'template') {
      if (ch === '\\' && i + 1 < code.length) {
        pushBlank(ch);
        pushBlank(next);
        i += 2;
        continue;
      }
      if (ch === '$' && next === '{') {
        out.push('$', '{');
        templateBraceStack.push(0);
        state = 'normal';
        prevToken = '{';
        i += 2;
        continue;
      }
      if (ch === '`') {
        out.push('`');
        state = 'normal';
        prevToken = 'str';
        i += 1;
        continue;
      }
      pushBlank(ch);
      i += 1;
      continue;
    }

    if (state === 'regex') {
      if (ch === '\\' && i + 1 < code.length) {
        pushBlank(ch);
        pushBlank(next);
        i += 2;
        continue;
      }
      if (ch === '[') {
        inRegexClass = true;
        pushBlank(ch);
        i += 1;
        continue;
      }
      if (ch === ']') {
        inRegexClass = false;
        pushBlank(ch);
        i += 1;
        continue;
      }
      if (ch === '/' && !inRegexClass) {
        out.push('/');
        state = 'normal';
        prevToken = 'regex';
        i += 1;
        continue;
      }
      if (ch === '\n') {
        // 未闭合的斜杠行尾回退到 normal，避免 JSX/除法误判影响后续行。
        out.push('\n');
        state = 'normal';
        inRegexClass = false;
        i += 1;
        continue;
      }
      pushBlank(ch);
      i += 1;
      continue;
    }

    // normal 状态
    if (ch === '/' && next === '/') {
      out.push(' ', ' ');
      i += 2;
      state = 'lineComment';
      continue;
    }
    if (ch === '/' && next === '*') {
      out.push(' ', ' ');
      i += 2;
      state = 'blockComment';
      continue;
    }
    if (ch === "'") {
      out.push("'");
      i += 1;
      state = 'singleQuote';
      continue;
    }
    if (ch === '"') {
      out.push('"');
      i += 1;
      state = 'doubleQuote';
      continue;
    }
    if (ch === '`') {
      out.push('`');
      i += 1;
      state = 'template';
      continue;
    }
    // 排除 />，避免 JSX 自闭合标签 <Comp a={1}/> 误入正则字面量吞掉同行后续代码。
    if (ch === '/' && next !== '>' && canStartRegex(prevToken)) {
      out.push('/');
      i += 1;
      state = 'regex';
      inRegexClass = false;
      continue;
    }
    if (templateBraceStack.length > 0) {
      if (ch === '{') {
        templateBraceStack[templateBraceStack.length - 1] += 1;
      } else if (ch === '}') {
        const depth = templateBraceStack[templateBraceStack.length - 1];
        if (depth === 0) {
          templateBraceStack.pop();
          out.push('}');
          i += 1;
          state = 'template';
          continue;
        }
        templateBraceStack[templateBraceStack.length - 1] = depth - 1;
      }
    }

    if (isIdentChar(ch)) {
      let end = i + 1;
      while (end < code.length && isIdentChar(code[end])) {
        end += 1;
      }
      const word = code.slice(i, end);
      out.push(word);
      prevToken = word;
      i = end;
      continue;
    }

    out.push(ch);
    if (!/\s/.test(ch)) {
      prevToken = ch;
    }
    i += 1;
  }

  return out.join('');
}

export function scanTreeNoLinks(dirPath, label) {
  let rootStat;
  try {
    rootStat = fs.lstatSync(dirPath);
  } catch (err) {
    throw new Error(`${label} 无法访问（${dirPath}）：${err.code || err.message}`);
  }
  if (rootStat.isSymbolicLink()) {
    throw new Error(`${label} 根目录不能是符号链接：${dirPath}`);
  }
  if (!rootStat.isDirectory()) {
    throw new Error(`${label} 不是目录：${dirPath}`);
  }

  const walk = (currentDir) => {
    let entries;
    try {
      entries = fs.readdirSync(currentDir);
    } catch (err) {
      throw new Error(`${label} 读取目录失败（${currentDir}）：${err.code || err.message}`);
    }
    for (const entry of entries) {
      const fullPath = path.join(currentDir, entry);
      let stat;
      try {
        stat = fs.lstatSync(fullPath);
      } catch (err) {
        throw new Error(`${label} 读取条目失败（${fullPath}）：${err.code || err.message}`);
      }
      if (stat.isSymbolicLink()) {
        throw new Error(`${label} 包含符号链接：${fullPath}`);
      }
      if (stat.isDirectory()) {
        walk(fullPath);
      } else if (!stat.isFile()) {
        throw new Error(`${label} 包含非常规文件：${fullPath}`);
      }
    }
  };
  walk(dirPath);
}

function isExcludedTestPath(relPosixPath) {
  const parts = relPosixPath.split('/');
  if (parts.includes('__tests__')) {
    return true;
  }
  const fileName = parts[parts.length - 1];
  return TEST_FILE_RE.test(fileName);
}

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

  const walk = (currentDir, relPrefix) => {
    const entries = fs.readdirSync(currentDir).sort();
    for (const entry of entries) {
      const fullPath = path.join(currentDir, entry);
      const relPosix = relPrefix ? `${relPrefix}/${entry}` : entry;
      const stat = fs.lstatSync(fullPath);
      if (stat.isDirectory()) {
        walk(fullPath, relPosix);
        continue;
      }
      if (!stat.isFile()) continue;
      if (isExcludedTestPath(relPosix)) continue;
      const ext = path.extname(entry);
      if (!SOURCE_EXTS.has(ext)) continue;
      const code = fs.readFileSync(fullPath, 'utf8');
      findings.push(...scanCodeForDangerousHtml(code, relPosix));
    }
  };
  walk(srcDir, '');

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

function runSelftest() {
  const tmpBase = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'dk-guard-selftest-')));
  try {
    // 1. 干净产物双树通过
    {
      const dist = path.join(tmpBase, 'clean-dist');
      const lic = path.join(tmpBase, 'clean-lic');
      fs.mkdirSync(path.join(dist, 'assets'), { recursive: true });
      fs.writeFileSync(path.join(dist, 'index.html'), '<!doctype html>');
      fs.writeFileSync(path.join(dist, 'assets', 'app.js'), 'console.log(1);');
      fs.mkdirSync(path.join(lic, 'texts', 'pkg@1.0.0'), { recursive: true });
      fs.writeFileSync(path.join(lic, 'frontend-licenses.json'), '{}');
      fs.writeFileSync(path.join(lic, 'texts', 'pkg@1.0.0', 'LICENSE'), 'MIT');
      verifyArtifactDirs({ distDir: dist, licensesDir: lic });
    }

    // 2. 深层嵌套软链（dist 与 dist-licenses 双树）
    {
      const dist = path.join(tmpBase, 'nested-dist');
      const lic = path.join(tmpBase, 'nested-lic');
      fs.mkdirSync(path.join(dist, 'a', 'b'), { recursive: true });
      fs.writeFileSync(path.join(dist, 'index.html'), '<html></html>');
      const target = path.join(tmpBase, 'target.txt');
      fs.writeFileSync(target, 'x');
      fs.symlinkSync(target, path.join(dist, 'a', 'b', 'link'));
      fs.mkdirSync(lic, { recursive: true });
      fs.writeFileSync(path.join(lic, 'frontend-licenses.json'), '{}');
      assert.throws(() => verifyArtifactDirs({ distDir: dist, licensesDir: lic }), /符号链接/);

      fs.rmSync(path.join(dist, 'a', 'b', 'link'));
      fs.mkdirSync(path.join(lic, 'texts', 'sub'), { recursive: true });
      fs.symlinkSync(target, path.join(lic, 'texts', 'sub', 'link'));
      assert.throws(() => verifyArtifactDirs({ distDir: dist, licensesDir: lic }), /符号链接/);
    }

    // 3. 悬空软链与成环软链（ELOOP 不崩溃）
    {
      const dangling = path.join(tmpBase, 'dangling-tree');
      fs.mkdirSync(dangling, { recursive: true });
      fs.symlinkSync(path.join(tmpBase, 'missing'), path.join(dangling, 'bad-link'));
      assert.throws(() => scanTreeNoLinks(dangling, '测试目录'), /符号链接/);

      const loopDir = path.join(tmpBase, 'loop-tree');
      fs.mkdirSync(loopDir, { recursive: true });
      fs.symlinkSync(path.join(loopDir, 'b'), path.join(loopDir, 'a'));
      fs.symlinkSync(path.join(loopDir, 'a'), path.join(loopDir, 'b'));
      assert.throws(() => scanTreeNoLinks(loopDir, '成环目录'), /符号链接/);

      const loopRoot = path.join(tmpBase, 'loop-root');
      fs.symlinkSync(loopRoot, loopRoot);
      assert.throws(() => scanTreeNoLinks(loopRoot, '根成环'), /符号链接/);
    }

    // 4. 非常规文件（FIFO）拦截
    if (process.platform !== 'win32') {
      const fifoDir = path.join(tmpBase, 'fifo-tree');
      fs.mkdirSync(fifoDir, { recursive: true });
      execFileSync('mkfifo', [path.join(fifoDir, 'pipe')]);
      assert.throws(() => scanTreeNoLinks(fifoDir, 'FIFO目录'), /非常规文件/);
    }

    // 5. dist/ 误含 dist-licenses 拦截
    {
      const dist = path.join(tmpBase, 'polluted-dist');
      const lic = path.join(tmpBase, 'ok-lic');
      fs.mkdirSync(path.join(dist, 'dist-licenses'), { recursive: true });
      fs.writeFileSync(path.join(dist, 'index.html'), '<html></html>');
      fs.mkdirSync(lic, { recursive: true });
      fs.writeFileSync(path.join(lic, 'frontend-licenses.json'), '{}');
      assert.throws(() => verifyArtifactDirs({ distDir: dist, licensesDir: lic }), /严禁存在/);
    }

    // 6. 源码危险 HTML 守卫：负向拦截 + 正向不误报
    const mustCatch = [
      ['赋值 =', 'el.innerHTML = userInput;'],
      ['复合 +=', 'el.innerHTML += chunk;'],
      ['逻辑 ||=', 'el.innerHTML ||= fallback;'],
      ['逻辑 &&=', 'el.innerHTML &&= next;'],
      ['逻辑 ??=', 'el.innerHTML ??= empty;'],
      ['跨行赋值', 'el.innerHTML\n  = userInput;'],
      ['跨行 outerHTML +=', 'el\n  .outerHTML\n  += chunk;'],
      ['含 // 字符串同行赋值', 'const u = "https://example.com"; el.innerHTML = x;'],
      ['转义引号含 // 同行赋值', 'const u = "a\\"http://x"; el.innerHTML = y;'],
      ['模板字符串内表达式', 'const s = `$' + '{el.innerHTML = x}`;'],
      ['正则字面量含 // 同行赋值', 'const r = /https?:\\/\\//; el.innerHTML = x;'],
      ['正则字面量含引号同行赋值', 'const r = /"/; el.innerHTML = x;'],
      ['JSX 闭合标签同行赋值', 'const x = <div>hi</div>; el.innerHTML = y;'],
      ['JSX 自闭合标签同行赋值', 'const x = <Comp a={1}/>; el.innerHTML = y;'],
      ['JSX 撇号跨行赋值(LF)', "const x = <div>Don't unplug</div>;\nel.innerHTML = y;"],
      ['JSX 撇号跨行赋值(CRLF)', "const x = <div>Don't unplug</div>;\r\nel.innerHTML = y;"],
      ['JSX 双引号跨行赋值(LF)', 'const x = <div>say "hi</div>;\nel.innerHTML = y;'],
      ['insertAdjacentHTML', "el.insertAdjacentHTML('beforeend', x);"],
      ['document.write', 'document.write(x);'],
      ['document.writeln', 'document.writeln(x);'],
    ];
    for (const [label, code] of mustCatch) {
      const hits = scanCodeForDangerousHtml(code, `${label}.ts`);
      assert.equal(hits.length >= 1, true, `应当拦截用例：${label} (${code})`);
      if (label.startsWith('JSX 撇号跨行赋值')) {
        assert.equal(hits[0].line, 2, `JSX 撇号跨行用例应精准命中第 2 行：${label}`);
      }
    }

    const mustAllow = [
      ['单行注释', '// el.innerHTML = userInput;'],
      ['块注释', '/* el.outerHTML += x; document.write(y); */'],
      ['相等比较 ==', 'if (el.innerHTML == "") return;'],
      ['严格相等 ===', 'if (el.innerHTML === "ok") return;'],
      ['普通字符串字面量', 'const msg = "avoid el.innerHTML = x";'],
      ['反斜杠续行字符串(LF)', "const msg = 'line1 \\\nel.innerHTML = x';"],
      ['反斜杠续行字符串(CRLF)', "const msg = 'line1 \\\r\nel.innerHTML = x';"],
    ];
    for (const [label, code] of mustAllow) {
      const hits = scanCodeForDangerousHtml(code, `${label}.ts`);
      assert.equal(hits.length, 0, `不应误报用例：${label} (${JSON.stringify(hits)})`);
    }

    // 7. 源码目录扫描：测试文件豁免，生产文件拦截，软链拦截
    {
      const srcDir = path.join(tmpBase, 'src');
      fs.mkdirSync(path.join(srcDir, 'pages', '__tests__'), { recursive: true });
      fs.writeFileSync(
        path.join(srcDir, 'pages', '__tests__', 'RefreshErrorBanner.test.tsx'),
        'expect(banner.innerHTML).toContain("x"); banner.innerHTML = "";\n',
      );
      fs.writeFileSync(path.join(srcDir, 'pages', 'Foo.test.ts'), 'el.innerHTML = "ok";\n');
      fs.writeFileSync(path.join(srcDir, 'pages', 'Bar.spec.tsx'), 'el.outerHTML = "ok";\n');
      fs.writeFileSync(
        path.join(srcDir, 'pages', 'Safe.tsx'),
        '// banner.innerHTML = "comment"\nexport const ok = (a: Element) => a.innerHTML === "";\n',
      );
      scanSrcDangerousHtml(srcDir);

      fs.writeFileSync(
        path.join(srcDir, 'pages', 'Bad.tsx'),
        'export const bad = (a: Element, x: string) => { const u = "http://x"; a.innerHTML = x; };\n',
      );
      assert.throws(() => scanSrcDangerousHtml(srcDir), /Bad\.tsx:1/);

      fs.rmSync(path.join(srcDir, 'pages', 'Bad.tsx'));
      fs.symlinkSync(path.join(tmpBase, 'clean-dist', 'index.html'), path.join(srcDir, 'link.ts'));
      assert.throws(() => scanSrcDangerousHtml(srcDir), /符号链接/);
    }

    process.stdout.write('check-frontend-guards --selftest: 全部断言通过\n');
  } finally {
    fs.rmSync(tmpBase, { recursive: true, force: true });
  }
}

function parseArgs(argv) {
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const frontendDir = path.resolve(scriptDir, '..');
  const repoRoot = path.resolve(frontendDir, '..', '..');
  const opts = {
    srcDir: path.join(frontendDir, 'src'),
    distDir: path.join(repoRoot, 'desktop', 'uiassets', 'dist'),
    licensesDir: path.join(repoRoot, 'desktop', 'uiassets', 'dist-licenses'),
    skipArtifacts: false,
    skipSrc: false,
    selftest: false,
    help: false,
  };

  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--selftest') {
      opts.selftest = true;
    } else if (arg === '--skip-artifacts') {
      opts.skipArtifacts = true;
    } else if (arg === '--skip-src') {
      opts.skipSrc = true;
    } else if (arg === '-h' || arg === '--help') {
      opts.help = true;
    } else if (arg === '--src-dir') {
      const val = argv[i + 1];
      if (!val) throw new Error('--src-dir 缺少参数值');
      opts.srcDir = val;
      i += 1;
    } else if (arg === '--dist-dir') {
      const val = argv[i + 1];
      if (!val) throw new Error('--dist-dir 缺少参数值');
      opts.distDir = val;
      i += 1;
    } else if (arg === '--licenses-dir') {
      const val = argv[i + 1];
      if (!val) throw new Error('--licenses-dir 缺少参数值');
      opts.licensesDir = val;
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
      '用法：node scripts/check-frontend-guards.mjs [--src-dir <dir>] [--dist-dir <dir>] [--licenses-dir <dir>] [--skip-artifacts] [--skip-src] [--selftest]\n',
    );
    return;
  }
  if (opts.selftest) {
    runSelftest();
    return;
  }
  if (!opts.skipSrc) {
    scanSrcDangerousHtml(path.resolve(opts.srcDir));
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
  try {
    main();
  } catch (err) {
    process.stderr.write(`check-frontend-guards 失败：${err.message}\n`);
    process.exit(1);
  }
}
