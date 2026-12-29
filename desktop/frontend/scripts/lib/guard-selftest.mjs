import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
  auditUnusedI18nKeys,
  extractI18nCalls,
  scanCodeForMissingI18nKeys,
  scanI18nLiteralKeys,
  scanTreeNoLinks,
} from './i18n-guard.mjs';

function testArtifactTreeGuards(tmpBase, verifyArtifactDirs) {
  // 1. 干净产物双树通过
  const dist = path.join(tmpBase, 'clean-dist');
  const lic = path.join(tmpBase, 'clean-lic');
  fs.mkdirSync(path.join(dist, 'assets'), { recursive: true });
  fs.writeFileSync(path.join(dist, 'index.html'), '<!doctype html>');
  fs.writeFileSync(path.join(dist, 'assets', 'app.js'), 'console.log(1);');
  fs.mkdirSync(path.join(lic, 'texts', 'pkg@1.0.0'), { recursive: true });
  fs.writeFileSync(path.join(lic, 'frontend-licenses.json'), '{}');
  fs.writeFileSync(path.join(lic, 'texts', 'pkg@1.0.0', 'LICENSE'), 'MIT');
  verifyArtifactDirs({ distDir: dist, licensesDir: lic });

  // 2. 深层嵌套软链（dist 与 dist-licenses 双树）
  const nestedDist = path.join(tmpBase, 'nested-dist');
  const nestedLic = path.join(tmpBase, 'nested-lic');
  fs.mkdirSync(path.join(nestedDist, 'a', 'b'), { recursive: true });
  fs.writeFileSync(path.join(nestedDist, 'index.html'), '<html></html>');
  const target = path.join(tmpBase, 'target.txt');
  fs.writeFileSync(target, 'x');
  fs.symlinkSync(target, path.join(nestedDist, 'a', 'b', 'link'));
  fs.mkdirSync(nestedLic, { recursive: true });
  fs.writeFileSync(path.join(nestedLic, 'frontend-licenses.json'), '{}');
  assert.throws(
    () => verifyArtifactDirs({ distDir: nestedDist, licensesDir: nestedLic }),
    /符号链接/,
  );

  fs.rmSync(path.join(nestedDist, 'a', 'b', 'link'));
  fs.mkdirSync(path.join(nestedLic, 'texts', 'sub'), { recursive: true });
  fs.symlinkSync(target, path.join(nestedLic, 'texts', 'sub', 'link'));
  assert.throws(
    () => verifyArtifactDirs({ distDir: nestedDist, licensesDir: nestedLic }),
    /符号链接/,
  );

  // 3. 悬空软链、成环软链（ELOOP 不崩溃）、FIFO 与 dist/ 污染拦截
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

  if (process.platform !== 'win32') {
    const fifoDir = path.join(tmpBase, 'fifo-tree');
    fs.mkdirSync(fifoDir, { recursive: true });
    execFileSync('mkfifo', [path.join(fifoDir, 'pipe')]);
    assert.throws(() => scanTreeNoLinks(fifoDir, 'FIFO目录'), /非常规文件/);
  }

  const pollutedDist = path.join(tmpBase, 'polluted-dist');
  const okLic = path.join(tmpBase, 'ok-lic');
  fs.mkdirSync(path.join(pollutedDist, 'dist-licenses'), { recursive: true });
  fs.writeFileSync(path.join(pollutedDist, 'index.html'), '<html></html>');
  fs.mkdirSync(okLic, { recursive: true });
  fs.writeFileSync(path.join(okLic, 'frontend-licenses.json'), '{}');
  assert.throws(
    () => verifyArtifactDirs({ distDir: pollutedDist, licensesDir: okLic }),
    /严禁存在/,
  );
}

function testDangerousHtmlPatterns(scanCodeForDangerousHtml) {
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
    ['JSX 撇号同行赋值', "const x = <p>Don't unplug</p>; el.innerHTML = y;"],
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
    if (label === 'JSX 撇号同行赋值') {
      assert.equal(hits[0].line, 1, `JSX 撇号同行用例应精准命中第 1 行：${label}`);
    }
  }

  const mustAllow = [
    ['单行注释', '// el.innerHTML = userInput;'],
    ['块注释', '/* el.outerHTML += x; document.write(y); */'],
    ['相等比较 ==', 'if (el.innerHTML == "") return;'],
    ['严格相等 ===', 'if (el.innerHTML === "ok") return;'],
    ['普通字符串字面量', 'const msg = "avoid el.innerHTML = x";'],
    ['关键字紧贴单引号字符串', "function f() { return'el.innerHTML = x'; }"],
    ['反斜杠续行字符串(LF)', "const msg = 'line1 \\\nel.innerHTML = x';"],
    ['反斜杠续行字符串(CRLF)', "const msg = 'line1 \\\r\nel.innerHTML = x';"],
  ];
  for (const [label, code] of mustAllow) {
    const hits = scanCodeForDangerousHtml(code, `${label}.ts`);
    assert.equal(hits.length, 0, `不应误报用例：${label} (${JSON.stringify(hits)})`);
  }
}

function testDangerousHtmlDirectory(tmpBase, scanSrcDangerousHtml) {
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

function testI18nLexerEdges() {
  // 同行 JSX 撇号后紧跟 t('missing.same_line', 'x') 必须精准命中第 1 行，严禁被误吞入单引号字符串
  const sameLineCode = "<p>Don't worry, {t('missing.same_line', 'x')}</p>\n";
  const sameLineFindings = scanCodeForMissingI18nKeys(sameLineCode, 'JsxSameLine.tsx', {
    en: { 'app.ok': 'OK' },
    zh: { 'app.ok': '确定' },
  });
  assert.equal(sameLineFindings.length, 1);
  assert.equal(sameLineFindings[0].line, 1);
  assert.equal(sameLineFindings[0].key, 'missing.same_line');

  // 普通双引号字符串与 return'...' 关键字前缀单引号字符串内伪调用不得误报
  const fakeCalls = extractI18nCalls(
    [
      'const x = "t(\'string.fake\')";',
      "function f() { return'not_apostrophe'; }",
      "function g() { return't(\\'kw_fake\\')'; }",
    ].join('\n'),
  );
  assert.deepEqual(fakeCalls.literals, []);
}

function writeI18nFixture(tmpBase) {
  const i18nSrc = path.join(tmpBase, 'i18n-src');
  const i18nLocales = path.join(tmpBase, 'i18n-locales');
  const i18nGo = path.join(tmpBase, 'i18n-go');
  fs.mkdirSync(path.join(i18nSrc, 'pages', '__tests__'), { recursive: true });
  fs.mkdirSync(i18nLocales, { recursive: true });
  fs.mkdirSync(i18nGo, { recursive: true });

  const enCatalog = {
    'app.reserved': 'Reserved',
    'error.internal': 'Internal',
    'go.exact': 'Go Exact',
    'go.test_only': 'Go Test Only',
    'host.dialog.open.config.title': 'Open config',
    'ui.dynamic.a': 'Dyn A',
    'ui.nested': 'Nested',
    'ui.obj_key': 'Obj',
    'ui.ok': 'OK',
    'ui.test_only': 'UI Test Only',
    'dead.unused': 'Unused',
  };
  const zhCatalog = {
    'app.reserved': '预留',
    'error.internal': '内部错误',
    'go.exact': 'Go 精确',
    'go.test_only': 'Go 测试专用',
    'host.dialog.open.config.title': '打开配置',
    'ui.dynamic.a': '动态 A',
    'ui.nested': '嵌套',
    'ui.obj_key': '对象',
    'ui.ok': '确定',
    'ui.test_only': '前端测试专用',
    'dead.unused': '未引用',
  };
  fs.writeFileSync(path.join(i18nLocales, 'en.json'), JSON.stringify(enCatalog, null, 2));
  fs.writeFileSync(path.join(i18nLocales, 'zh-CN.json'), JSON.stringify(zhCatalog, null, 2));
  fs.writeFileSync(path.join(i18nGo, 'sample.go'), 'package sample\nconst K = "go.exact"\n');
  fs.writeFileSync(
    path.join(i18nGo, 'sample_test.go'),
    'package sample\nconst TestKey = "go.test_only"\n',
  );
  fs.writeFileSync(
    path.join(i18nSrc, 'pages', '__tests__', 'Sample.test.tsx'),
    "export const tested = ['ui.test_only'];\n",
  );
  fs.writeFileSync(
    path.join(i18nSrc, 'pages', 'Ok.tsx'),
    [
      "// t('comment.fake')",
      "/* t('block.fake') */",
      'const x = "t(\'string.fake\')";',
      "function kwStr() { return'not_apostrophe'; }",
      `const tmplFake = \`prefix t('tmpl.fake') $` + `{t('ui.nested', 'Nested')}\`;`,
      "const jsx = <p>Don't break, {t('ui.ok', 'OK')}</p>;",
      "const obj = { labelKey: 'ui.obj_key' };",
      `export const render = (t: any, k: string) => [t('ui.ok', 'OK'), t(\`ui.dynamic.$` +
        '{k}`)];',
    ].join('\r\n'),
  );
  return { i18nSrc, i18nLocales, i18nGo };
}

function testI18nGuardsEndToEnd(tmpBase, entrypointScript) {
  const { i18nSrc, i18nLocales, i18nGo } = writeI18nFixture(tmpBase);

  scanI18nLiteralKeys(i18nSrc, i18nLocales);

  const audit = auditUnusedI18nKeys({ srcDir: i18nSrc, localesDir: i18nLocales, goDir: i18nGo });
  assert.deepEqual(audit.unusedKeys, ['dead.unused']);
  assert.deepEqual(audit.dynamicPrefixes, ['app.', 'error.', 'host.dialog.open.', 'ui.dynamic.']);

  const cliOut = execFileSync(
    process.execPath,
    [entrypointScript, '--src-dir', i18nSrc, '--locales-dir', i18nLocales, '--skip-artifacts'],
    { encoding: 'utf8' },
  );
  assert.match(cliOut, /全部守卫检查通过/);

  const unusedOut = execFileSync(
    process.execPath,
    [
      entrypointScript,
      '--src-dir',
      i18nSrc,
      '--locales-dir',
      i18nLocales,
      '--go-dir',
      i18nGo,
      '--check-unused',
    ],
    { encoding: 'utf8' },
  );
  assert.match(unusedOut, /dead\.unused/);
  assert.doesNotMatch(unusedOut, /go\.exact/);

  // 负向：同行 JSX 撇号后漏键、tRef.current 缺失键、单语种空值拦截
  fs.writeFileSync(
    path.join(i18nSrc, 'pages', 'Missing.tsx'),
    "<p>Don't worry, {t('missing.same_line', 'x')}</p>\n",
  );
  assert.throws(
    () => scanI18nLiteralKeys(i18nSrc, i18nLocales),
    /Missing\.tsx:1.*"missing\.same_line"/,
  );

  fs.writeFileSync(
    path.join(i18nSrc, 'pages', 'Missing.tsx'),
    "export const bad = (tRef: any) => tRef.current('missing.ref_key', 'Missing');\n",
  );
  assert.throws(
    () => scanI18nLiteralKeys(i18nSrc, i18nLocales),
    /Missing\.tsx:1.*"missing\.ref_key"/,
  );

  fs.rmSync(path.join(i18nSrc, 'pages', 'Missing.tsx'));
  fs.writeFileSync(
    path.join(i18nLocales, 'zh-CN.json'),
    JSON.stringify({ 'ui.ok': '   ', 'ui.nested': '嵌套' }, null, 2),
  );
  assert.throws(() => scanI18nLiteralKeys(i18nSrc, i18nLocales), /"ui\.ok".*zh-CN\.json/);
}

export function runGuardSelftest({
  entrypointScript,
  verifyArtifactDirs,
  scanCodeForDangerousHtml,
  scanSrcDangerousHtml,
}) {
  const tmpBase = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'dk-guard-selftest-')));
  try {
    testArtifactTreeGuards(tmpBase, verifyArtifactDirs);
    testDangerousHtmlPatterns(scanCodeForDangerousHtml);
    testDangerousHtmlDirectory(tmpBase, scanSrcDangerousHtml);
    testI18nLexerEdges();
    testI18nGuardsEndToEnd(tmpBase, entrypointScript);
    process.stdout.write('check-frontend-guards --selftest: 全部断言通过\n');
  } finally {
    fs.rmSync(tmpBase, { recursive: true, force: true });
  }
}
