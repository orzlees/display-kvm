// 快捷键键盘事件归一化工具，严格与 desktop/app/host/hotkeys.go 的解析契约对齐：
// - 至少包含一个修饰键（禁止裸单键）
// - 统一修饰键输出顺序（Cmd/Ctrl/Alt/Super/Shift）
// - Esc 单独按下视为取消录制

export interface CapturedHotkeyResult {
  kind: 'captured' | 'cancel' | 'modifier_only' | 'missing_modifier' | 'unsupported_key';
  accelerator?: string;
}

const MODIFIER_KEYS = new Set(['Control', 'Shift', 'Alt', 'Meta', 'OS', 'AltGraph']);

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

function resolveMainKey(ev: KeyboardEvent): string | null {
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
  if (ev.key.length === 1) {
    const code = ev.key.charCodeAt(0);
    if (code >= 0x21 && code <= 0x7e) {
      return ev.key.toUpperCase();
    }
  }
  return null;
}

export function captureKeyboardEvent(ev: KeyboardEvent, platform: string): CapturedHotkeyResult {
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
