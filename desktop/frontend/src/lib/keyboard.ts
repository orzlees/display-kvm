/**
 * 键盘输入与 IME 组合态守卫工具：
 * 在中文/日文/韩文等输入法候选词组合期间（isComposing === true 或 keyCode === 229），
 * 阻止 Enter 确认候选词误触发表单提交或快捷添加动作。
 */
export function isImeComposingKeyEvent(ev: {
  nativeEvent?: { isComposing?: boolean };
  keyCode?: number;
}): boolean {
  return Boolean(ev.nativeEvent?.isComposing) || ev.keyCode === 229;
}

export function stopImeComposingKeyEvent(ev: {
  stopPropagation: () => void;
  nativeEvent?: { isComposing?: boolean; stopPropagation?: () => void };
  keyCode?: number;
}): void {
  if (!isImeComposingKeyEvent(ev)) return;
  ev.stopPropagation();
  ev.nativeEvent?.stopPropagation?.();
}
