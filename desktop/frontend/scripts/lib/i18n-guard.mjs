import fs from 'node:fs';
import path from 'node:path';
import { lineNumberAt, stripCommentsPreservingLayout, walkJsTokens } from './js-lexer.mjs';

export { lineNumberAt, stripCommentsPreservingLayout };

export const SOURCE_EXTS = new Set(['.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs', '.mts', '.cts']);
const TEST_FILE_RE = /\.(?:test|spec)\.(?:[cm]?[jt]sx?)$/;
const GO_DYNAMIC_PREFIXES = ['app.', 'error.', 'host.dialog.open.'];

const NON_CALL_T_PREV_TOKENS = new Set([
  '.',
  'function',
  'const',
  'let',
  'var',
  'type',
  'interface',
]);

export function isExcludedTestPath(relPosixPath) {
  const parts = relPosixPath.split('/');
  if (parts.includes('__tests__')) {
    return true;
  }
  const fileName = parts[parts.length - 1];
  return TEST_FILE_RE.test(fileName);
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
  walkNoLinks(dirPath, label);
}

function walkNoLinks(currentDir, label) {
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
      walkNoLinks(fullPath, label);
    } else if (!stat.isFile()) {
      throw new Error(`${label} 包含非常规文件：${fullPath}`);
    }
  }
}

function skipWhitespaceAndComments(code, start) {
  let i = start;
  while (i < code.length) {
    const ch = code[i];
    const next = code[i + 1];
    if (/\s/.test(ch)) {
      i += 1;
      continue;
    }
    if (ch === '/' && next === '/') {
      i += 2;
      while (i < code.length && code[i] !== '\n') i += 1;
      continue;
    }
    if (ch === '/' && next === '*') {
      i += 2;
      while (i < code.length && !(code[i] === '*' && code[i + 1] === '/')) i += 1;
      i = Math.min(code.length, i + 2);
      continue;
    }
    break;
  }
  return i;
}

function readQuotedString(code, start) {
  const quote = code[start];
  let i = start + 1;
  let value = '';
  while (i < code.length) {
    const ch = code[i];
    if (ch === '\\' && i + 1 < code.length) {
      const next = code[i + 1];
      if (next === 'n') value += '\n';
      else if (next === 'r') value += '\r';
      else if (next === 't') value += '\t';
      else value += next;
      i += 2;
      continue;
    }
    if (ch === '\n' || ch === '\r') return null;
    if (ch === quote) return { value, end: i + 1 };
    value += ch;
    i += 1;
  }
  return null;
}

function readTemplateHead(code, start) {
  let i = start + 1;
  let value = '';
  while (i < code.length) {
    const ch = code[i];
    const next = code[i + 1];
    if (ch === '\\' && i + 1 < code.length) {
      value += next;
      i += 2;
      continue;
    }
    if (ch === '$' && next === '{') return { dynamic: true, prefix: value, end: i + 2 };
    if (ch === '`') return { dynamic: false, value, end: i + 1 };
    value += ch;
    i += 1;
  }
  return null;
}

function recordI18nCallArg(code, end, literals, dynamicPrefixes) {
  const afterIdent = skipWhitespaceAndComments(code, end);
  if (code[afterIdent] !== '(') return;
  const argStart = skipWhitespaceAndComments(code, afterIdent + 1);
  const argCh = code[argStart];
  if (argCh === "'" || argCh === '"') {
    const parsed = readQuotedString(code, argStart);
    if (!parsed) return;
    const afterStr = skipWhitespaceAndComments(code, parsed.end);
    if (code[afterStr] === ',' || code[afterStr] === ')') {
      literals.push({ key: parsed.value, line: lineNumberAt(code, argStart) });
    } else if (code[afterStr] === '+' && parsed.value.length > 0) {
      dynamicPrefixes.add(parsed.value);
    }
    return;
  }
  if (argCh === '`') {
    const parsed = readTemplateHead(code, argStart);
    if (!parsed) return;
    if (!parsed.dynamic) {
      const afterTmpl = skipWhitespaceAndComments(code, parsed.end);
      if (code[afterTmpl] === ',' || code[afterTmpl] === ')') {
        literals.push({ key: parsed.value, line: lineNumberAt(code, argStart) });
      }
    } else if (parsed.prefix.length > 0) {
      dynamicPrefixes.add(parsed.prefix);
    }
  }
}

// 词法级提取 t('literal.key'...) 与 tRef.current('literal.key'...) 调用；
// 自动跳过注释、普通字符串/模板文本内伪调用、正则字面量与 JSX 撇号，并豁免动态模板键（同时收集动态前缀供审计）。
export function extractI18nCalls(code) {
  const literals = [];
  const dynamicPrefixes = new Set();
  walkJsTokens(code, {
    onIdent({ word, end, prevToken, prevPrevToken }) {
      const isDirectT = word === 't' && !NON_CALL_T_PREV_TOKENS.has(prevToken);
      const isTRefCurrent = word === 'current' && prevToken === '.' && prevPrevToken === 'tRef';
      if (isDirectT || isTRefCurrent) {
        recordI18nCallArg(code, end, literals, dynamicPrefixes);
      }
    },
  });
  return { literals, dynamicPrefixes: [...dynamicPrefixes] };
}

function readLocaleJson(filePath, label) {
  let parsed;
  try {
    parsed = JSON.parse(fs.readFileSync(filePath, 'utf8'));
  } catch (err) {
    throw new Error(`读取 ${label} 失败（${filePath}）：${err.message}`);
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error(`${label} 格式无效：${filePath}`);
  }
  return parsed;
}

function loadLocaleCatalogs(localesDir) {
  scanTreeNoLinks(localesDir, 'i18n 词典目录');
  return {
    en: readLocaleJson(path.join(localesDir, 'en.json'), 'en.json'),
    zh: readLocaleJson(path.join(localesDir, 'zh-CN.json'), 'zh-CN.json'),
  };
}

export function scanCodeForMissingI18nKeys(code, fileLabel, catalogs) {
  const { literals } = extractI18nCalls(code);
  const findings = [];
  for (const item of literals) {
    const key = item.key;
    const missingEn = typeof catalogs.en[key] !== 'string' || catalogs.en[key].trim().length === 0;
    const missingZh = typeof catalogs.zh[key] !== 'string' || catalogs.zh[key].trim().length === 0;
    if (missingEn || missingZh) {
      const missingIn = [missingEn ? 'en.json' : null, missingZh ? 'zh-CN.json' : null]
        .filter(Boolean)
        .join(', ');
      findings.push({ file: fileLabel, line: item.line, key, missingIn });
    }
  }
  return findings;
}

export function walkSourceFiles(srcDir, { includeTests = false }, visitor) {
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
      if (!includeTests && isExcludedTestPath(relPosix)) continue;
      if (!SOURCE_EXTS.has(path.extname(entry))) continue;
      visitor(fullPath, relPosix);
    }
  };
  walk(srcDir, '');
}

export function scanI18nLiteralKeys(srcDir, localesDir) {
  scanTreeNoLinks(srcDir, '前端源码目录');
  const catalogs = loadLocaleCatalogs(localesDir);
  const findings = [];
  walkSourceFiles(srcDir, { includeTests: false }, (fullPath, relPosix) => {
    const code = fs.readFileSync(fullPath, 'utf8');
    findings.push(...scanCodeForMissingI18nKeys(code, relPosix, catalogs));
  });
  if (findings.length > 0) {
    const lines = findings.map(
      (f) => `  - ${f.file}:${f.line} [i18n 缺失键] "${f.key}" 缺失于 ${f.missingIn}`,
    );
    throw new Error(`检测到生产代码引用了不存在或为空的 i18n 键：\n${lines.join('\n')}`);
  }
}

function collectQuotedStringsMatchingCatalog(code, catalogKeys, matched) {
  const re = /(['"`])([A-Za-z0-9_.-]+)\1/g;
  for (const m of code.matchAll(re)) {
    const candidate = m[2];
    if (catalogKeys.has(candidate)) {
      matched.add(candidate);
    }
  }
}

function collectGoCatalogKeys(goDir, allKeys, usedExact) {
  if (!goDir || !fs.existsSync(goDir)) return;
  const skipDirs = new Set(['node_modules', '.git', 'uiassets', 'frontend']);
  const walkGo = (currentDir) => {
    const entries = fs.readdirSync(currentDir).sort();
    for (const entry of entries) {
      if (skipDirs.has(entry)) continue;
      const fullPath = path.join(currentDir, entry);
      const stat = fs.lstatSync(fullPath);
      if (stat.isDirectory()) {
        walkGo(fullPath);
        continue;
      }
      if (!stat.isFile() || !entry.endsWith('.go')) continue;
      collectQuotedStringsMatchingCatalog(fs.readFileSync(fullPath, 'utf8'), allKeys, usedExact);
    }
  };
  walkGo(goDir);
}

export function auditUnusedI18nKeys({ srcDir, localesDir, goDir }) {
  const catalogs = loadLocaleCatalogs(localesDir);
  const allKeys = new Set([...Object.keys(catalogs.en), ...Object.keys(catalogs.zh)]);
  const usedExact = new Set();
  const dynamicPrefixes = new Set(GO_DYNAMIC_PREFIXES);

  walkSourceFiles(srcDir, { includeTests: true }, (fullPath) => {
    const code = fs.readFileSync(fullPath, 'utf8');
    const { literals, dynamicPrefixes: prefixes } = extractI18nCalls(code);
    for (const item of literals) usedExact.add(item.key);
    for (const prefix of prefixes) dynamicPrefixes.add(prefix);
    // 同步保护前端对象字面量键及单测直接引用的词条键
    collectQuotedStringsMatchingCatalog(code, allKeys, usedExact);
  });
  collectGoCatalogKeys(goDir, allKeys, usedExact);

  const prefixList = [...dynamicPrefixes];
  const unusedKeys = [...allKeys]
    .sort()
    .filter((key) => !usedExact.has(key) && !prefixList.some((p) => key.startsWith(p)));

  return {
    totalKeys: allKeys.size,
    usedCount: allKeys.size - unusedKeys.length,
    unusedKeys,
    dynamicPrefixes: prefixList.sort(),
  };
}
