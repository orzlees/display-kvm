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

// 允许直接紧接单引号字符串字面量的关键字（如 `return'x'`）；
// 其余标识符后紧邻 `'`（如 JSX 文本 `Don't`）一律视为撇号，不切入 singleQuote 状态。
const STRING_PREFIX_KEYWORDS = new Set([
  'return',
  'case',
  'typeof',
  'in',
  'of',
  'throw',
  'yield',
  'await',
  'else',
  'do',
  'delete',
  'void',
]);

function isIdentChar(ch) {
  return /[A-Za-z0-9_$]/.test(ch);
}

function canStartRegex(prevToken) {
  if (!prevToken) return true;
  if (REGEX_PRECEDING_KEYWORDS.has(prevToken)) return true;
  // 排除 < 和 >，避免 JSX 闭合标签 </div> 被误判为正则字面量起点。
  return /^[=(,:;!&|?{}[~^+\-*%]$/u.test(prevToken);
}

function isJsxApostrophe(code, index, prevToken) {
  if (index <= 0 || !isIdentChar(code[index - 1])) {
    return false;
  }
  return !STRING_PREFIX_KEYWORDS.has(prevToken);
}

export function lineNumberAt(text, index) {
  let line = 1;
  for (let i = 0; i < index; i += 1) {
    if (text.charCodeAt(i) === 10) {
      line += 1;
    }
  }
  return line;
}

function emitBlankChar(emit, ch) {
  if (!emit) return;
  emit(ch === '\n' || ch === '\r' ? ch : ' ');
}

function pushLexerToken(ctx, tok) {
  ctx.prevPrevToken = ctx.prevToken;
  ctx.prevToken = tok;
}

function stepQuotedState(ctx, code, emit) {
  const ch = code[ctx.i];
  const next = code[ctx.i + 1];
  const quote = ctx.state === 'singleQuote' ? "'" : '"';
  if (ch === '\\' && ctx.i + 1 < code.length) {
    // 兼容反斜杠转义续行（含 CRLF 步长 3），避免将换行符误判为未闭合字符串行尾。
    const step = next === '\r' && code[ctx.i + 2] === '\n' ? 3 : 2;
    for (let k = 0; k < step; k += 1) {
      emitBlankChar(emit, code[ctx.i + k]);
    }
    ctx.i += step;
    return;
  }
  if (ch === '\n' || ch === '\r') {
    emit?.(ch);
    ctx.state = 'normal';
    ctx.i += 1;
    return;
  }
  if (ch === quote) {
    emit?.(ch);
    ctx.state = 'normal';
    pushLexerToken(ctx, 'str');
    ctx.i += 1;
    return;
  }
  emitBlankChar(emit, ch);
  ctx.i += 1;
}

function stepTemplateState(ctx, code, emit) {
  const ch = code[ctx.i];
  const next = code[ctx.i + 1];
  if (ch === '\\' && ctx.i + 1 < code.length) {
    emitBlankChar(emit, ch);
    emitBlankChar(emit, next);
    ctx.i += 2;
    return;
  }
  if (ch === '$' && next === '{') {
    emit?.('${');
    ctx.templateBraceStack.push(0);
    ctx.state = 'normal';
    pushLexerToken(ctx, '{');
    ctx.i += 2;
    return;
  }
  if (ch === '`') {
    emit?.('`');
    ctx.state = 'normal';
    pushLexerToken(ctx, 'str');
    ctx.i += 1;
    return;
  }
  emitBlankChar(emit, ch);
  ctx.i += 1;
}

function stepRegexState(ctx, code, emit) {
  const ch = code[ctx.i];
  const next = code[ctx.i + 1];
  if (ch === '\\' && ctx.i + 1 < code.length) {
    emitBlankChar(emit, ch);
    emitBlankChar(emit, next);
    ctx.i += 2;
    return;
  }
  if (ch === '[') {
    ctx.inRegexClass = true;
    emitBlankChar(emit, ch);
    ctx.i += 1;
    return;
  }
  if (ch === ']') {
    ctx.inRegexClass = false;
    emitBlankChar(emit, ch);
    ctx.i += 1;
    return;
  }
  if (ch === '/' && !ctx.inRegexClass) {
    emit?.('/');
    ctx.state = 'normal';
    pushLexerToken(ctx, 'regex');
    ctx.i += 1;
    return;
  }
  if (ch === '\n') {
    emit?.('\n');
    ctx.state = 'normal';
    ctx.inRegexClass = false;
    ctx.i += 1;
    return;
  }
  emitBlankChar(emit, ch);
  ctx.i += 1;
}

function handleTemplateBrace(ctx, ch, emit) {
  const top = ctx.templateBraceStack.length - 1;
  if (ch === '{') {
    ctx.templateBraceStack[top] += 1;
    return false;
  }
  if (ch !== '}') return false;
  if (ctx.templateBraceStack[top] === 0) {
    ctx.templateBraceStack.pop();
    emit?.('}');
    ctx.i += 1;
    ctx.state = 'template';
    return true;
  }
  ctx.templateBraceStack[top] -= 1;
  return false;
}

function stepNormalState(ctx, code, emit, onIdent) {
  const ch = code[ctx.i];
  const next = code[ctx.i + 1];
  if (ch === '/' && next === '/') {
    emit?.('  ');
    ctx.i += 2;
    ctx.state = 'lineComment';
    return;
  }
  if (ch === '/' && next === '*') {
    emit?.('  ');
    ctx.i += 2;
    ctx.state = 'blockComment';
    return;
  }
  if (ch === "'" && !isJsxApostrophe(code, ctx.i, ctx.prevToken)) {
    emit?.("'");
    ctx.i += 1;
    ctx.state = 'singleQuote';
    return;
  }
  if (ch === '"') {
    emit?.('"');
    ctx.i += 1;
    ctx.state = 'doubleQuote';
    return;
  }
  if (ch === '`') {
    emit?.('`');
    ctx.i += 1;
    ctx.state = 'template';
    return;
  }
  // 排除 />，避免 JSX 自闭合标签 <Comp a={1}/> 误入正则字面量吞掉同行后续代码。
  if (ch === '/' && next !== '>' && canStartRegex(ctx.prevToken)) {
    emit?.('/');
    ctx.i += 1;
    ctx.state = 'regex';
    ctx.inRegexClass = false;
    return;
  }
  if (ctx.templateBraceStack.length > 0 && handleTemplateBrace(ctx, ch, emit)) {
    return;
  }
  if (isIdentChar(ch)) {
    let end = ctx.i + 1;
    while (end < code.length && isIdentChar(code[end])) {
      end += 1;
    }
    const word = code.slice(ctx.i, end);
    onIdent?.({
      word,
      start: ctx.i,
      end,
      prevToken: ctx.prevToken,
      prevPrevToken: ctx.prevPrevToken,
    });
    emit?.(word);
    pushLexerToken(ctx, word);
    ctx.i = end;
    return;
  }
  emit?.(ch);
  if (!/\s/.test(ch)) {
    pushLexerToken(ctx, ch);
  }
  ctx.i += 1;
}

// 共享单遍轻量词法驱动：供去注释与 i18n 调用扫描共同复用，保持注释/字符串/模板/正则/JSX 撇号规则唯一真源。
export function walkJsTokens(code, { emit, onIdent } = {}) {
  const ctx = {
    i: 0,
    state: 'normal',
    prevToken: '',
    prevPrevToken: '',
    inRegexClass: false,
    templateBraceStack: [],
  };
  while (ctx.i < code.length) {
    const ch = code[ctx.i];
    if (ctx.state === 'lineComment') {
      if (ch === '\n') {
        emit?.('\n');
        ctx.state = 'normal';
      } else {
        emitBlankChar(emit, ch);
      }
      ctx.i += 1;
    } else if (ctx.state === 'blockComment') {
      if (ch === '*' && code[ctx.i + 1] === '/') {
        emit?.('  ');
        ctx.i += 2;
        ctx.state = 'normal';
      } else {
        emitBlankChar(emit, ch);
        ctx.i += 1;
      }
    } else if (ctx.state === 'singleQuote' || ctx.state === 'doubleQuote') {
      stepQuotedState(ctx, code, emit);
    } else if (ctx.state === 'template') {
      stepTemplateState(ctx, code, emit);
    } else if (ctx.state === 'regex') {
      stepRegexState(ctx, code, emit);
    } else {
      stepNormalState(ctx, code, emit, onIdent);
    }
  }
}

// 轻量词法状态机：跳过字符串/模板字面量/正则字面量（含转义）与 JSX 撇号，将注释替换为空白符以保持行号一致。
export function stripCommentsPreservingLayout(code) {
  const out = [];
  walkJsTokens(code, { emit: (chunk) => out.push(chunk) });
  return out.join('');
}
