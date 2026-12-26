// 快捷键键盘事件归一化工具，严格与 desktop/app/host/hotkeys.go 的解析契约对齐：
// - 至少包含一个修饰键（禁止裸单键）
// - 统一修饰键输出顺序（Cmd/Ctrl/Alt/Super/Shift）
// - Esc 单独按下视为取消录制

export interface CapturedHotkeyResult {
  kind: 'captured' | 'cancel' | 'modifier_only' | 'missing_modifier' | 'unsupported_key';
  accelerator?: string;
}

const MODIFIER_KEYS = new Set(['Control', 'Shift', 'Alt', 'Meta', 'OS', 'Super', 'AltGraph']);

const CODE_PUNCTUATION_MAP: Record<string, string> = {
  Backquote: '`',
  Minus: '-',
  Equal: '=',
  NumpadAdd: '=',
  BracketLeft: '[',
  BracketRight: ']',
  Backslash: '\\',
  Semicolon: ';',
  Quote: "'",
  Comma: ',',
  Period: '.',
  Slash: '/',
};

const SPECIAL_KEY_MAP: Record<string, string> = {
  ' ': 'Space',
  Spacebar: 'Space',
  Enter: 'Enter',
  Return: 'Enter',
  Tab: 'Tab',
  Backspace: 'Backspace',
  Delete: 'Delete',
  Home: 'Home',
  End: 'End',
  PageUp: 'PageUp',
  PageDown: 'PageDown',
  ArrowUp: 'Up',
  ArrowDown: 'Down',
  ArrowLeft: 'Left',
  ArrowRight: 'Right',
};

export function isImeComposingKey(ev: KeyboardEvent): boolean {
  return ev.isComposing || ev.key === 'Process' || ev.keyCode === 229;
}

export function resolveMainKey(ev: KeyboardEvent): string | null {
  if (isImeComposingKey(ev)) {
    return null;
  }

  if (SPECIAL_KEY_MAP[ev.key]) {
    return SPECIAL_KEY_MAP[ev.key];
  }

  // 优先读取物理键位 code（如 Digit1、KeyA），避免 macOS Option+字符 产生非 ASCII 变音符（如 ¡、å）导致后端拒绝
  if (/^Digit[0-9]$/.test(ev.code)) {
    return ev.code.slice(5);
  }
  if (/^Key[A-Z]$/.test(ev.code)) {
    return ev.code.slice(3);
  }
  if (/^F([1-9]|1[0-9]|20)$/i.test(ev.key)) {
    return ev.key.toUpperCase();
  }
  if (/^F([1-9]|1[0-9]|20)$/i.test(ev.code)) {
    return ev.code.toUpperCase();
  }
  // 覆盖 macOS Option+标点 产生的变音符，并将 Equal/NumpadAdd 统一折叠为 '=' 对齐后端 hotkeys_parse.go
  if (CODE_PUNCTUATION_MAP[ev.code]) {
    return CODE_PUNCTUATION_MAP[ev.code];
  }
  if (ev.key === '+') {
    return '=';
  }
  if (ev.key.length === 1) {
    const code = ev.key.charCodeAt(0);
    if (code >= 0x21 && code <= 0x7e) {
      return ev.key.toUpperCase();
    }
  }
  return null;
}

export function captureKeyboardEvent(ev: KeyboardEvent, platform: string): CapturedHotkeyResult {
  // 兼容 Batch-10 useHotkeysState.ts 直接读取 captured.kind，返回 modifier_only 静默忽略 IME 组合事件
  if (isImeComposingKey(ev)) {
    return { kind: 'modifier_only' };
  }

  const hasModifiers = ev.metaKey || ev.ctrlKey || ev.altKey || ev.shiftKey;

  if (ev.key === 'Escape' && !hasModifiers) {
    return { kind: 'cancel' };
  }

  if (MODIFIER_KEYS.has(ev.key)) {
    return { kind: 'modifier_only' };
  }

  if (!hasModifiers) {
    return { kind: 'missing_modifier' };
  }

  const mainKey = resolveMainKey(ev);
  if (!mainKey) {
    return { kind: 'unsupported_key' };
  }

  const isMac = platform === 'darwin';
  const parts: string[] = [];
  if (ev.metaKey) {
    parts.push(isMac ? 'Cmd' : 'Super');
  }
  if (ev.ctrlKey) {
    parts.push('Ctrl');
  }
  if (ev.altKey) {
    parts.push(isMac ? 'Option' : 'Alt');
  }
  if (ev.shiftKey) {
    parts.push('Shift');
  }
  parts.push(mainKey);

  return {
    kind: 'captured',
    accelerator: parts.join('+'),
  };
}

export function splitAcceleratorParts(accelerator: string): string[] {
  return accelerator
    .split('+')
    .map((part) => part.trim())
    .filter(Boolean);
}
