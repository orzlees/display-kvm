import type { BadgeTone } from '../../components/ui';
import type { TranslateFn } from '../../context/I18nContext';
import type {
  HotkeyBinding,
  HotkeyStatus,
  HotkeyStatusState,
  HotkeysResponse,
  SwitchRequest,
} from '../../types/api';
import { captureKeyboardEvent } from '../ops/hotkeyFormat';

export type ScopeMode = 'all' | 'group' | 'displays';

// 常量化空数组引用，避免 useSyncedBaseline 在无数据时因新数组引用重复触发比较
export const EMPTY_BINDINGS: HotkeyBinding[] = [];
// 前端录制态本地兜底超时（略早于后端 120s Pause TTL），确保前端与宿主暂挂态双保险收敛
export const RECORDING_FALLBACK_TIMEOUT_MS = 115_000;

export function getScopeMode(action: SwitchRequest): ScopeMode {
  if (action.group_id) return 'group';
  if (action.display_ids && action.display_ids.length > 0) return 'displays';
  return 'all';
}

export function deriveScopeMap(bindings: HotkeyBinding[]): Record<string, ScopeMode> {
  const map: Record<string, ScopeMode> = {};
  for (const binding of bindings) {
    map[binding.id] = getScopeMode(binding.action);
  }
  return map;
}

export function isScopeEqual(a: Record<string, ScopeMode>, b: Record<string, ScopeMode>): boolean {
  const aKeys = Object.keys(a);
  const bKeys = Object.keys(b);
  if (aKeys.length !== bKeys.length) return false;
  for (const key of aKeys) {
    if (a[key] !== b[key]) return false;
  }
  return true;
}

export function isBindingEqual(a: HotkeyBinding, b: HotkeyBinding): boolean {
  if (a.id !== b.id || a.enabled !== b.enabled || a.accelerator !== b.accelerator) {
    return false;
  }
  if ((a.action.target_id ?? '') !== (b.action.target_id ?? '')) return false;
  if ((a.action.group_id ?? '') !== (b.action.group_id ?? '')) return false;
  const aIds = a.action.display_ids ?? [];
  const bIds = b.action.display_ids ?? [];
  if (aIds.length !== bIds.length) return false;
  for (let i = 0; i < aIds.length; i++) {
    if (aIds[i] !== bIds[i]) return false;
  }
  return true;
}

export function isBindingsEqual(a: HotkeyBinding[], b: HotkeyBinding[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (!isBindingEqual(a[i], b[i])) return false;
  }
  return true;
}

export function sameHotkeyStatuses(a: HotkeyStatus[] | null, b: HotkeyStatus[] | null): boolean {
  if (a === b) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const x = a[i];
    const y = b[i];
    if (
      x.id !== y.id ||
      x.accelerator !== y.accelerator ||
      x.enabled !== y.enabled ||
      x.state !== y.state ||
      (x.reason ?? '') !== (y.reason ?? '')
    ) {
      return false;
    }
  }
  return true;
}

export function statusBadgeTone(state: HotkeyStatusState): BadgeTone {
  switch (state) {
    case 'active':
      return 'success';
    case 'conflict':
      return 'danger';
    case 'unsupported':
      return 'warning';
    default:
      return 'neutral';
  }
}

export function nextBindingId(bindings: HotkeyBinding[]): string {
  const used = new Set(bindings.map((b) => b.id));
  for (let i = 1; i < 1000; i++) {
    const candidate = `hotkey-${i}`;
    if (!used.has(candidate)) return candidate;
  }
  return `hotkey-${Date.now()}`;
}

export function validateBindings(
  bindings: HotkeyBinding[],
  scopes: Record<string, ScopeMode>,
  t: TranslateFn,
): string | null {
  const seenEnabledAccelerators = new Map<string, string>();
  for (const binding of bindings) {
    const accel = binding.accelerator.trim();
    if (!accel) {
      return t(
        'hotkeys.error.accelerator_required',
        { id: binding.id },
        `Shortcut is required for ${binding.id}.`,
      );
    }
    if (!binding.action.target_id?.trim()) {
      return t(
        'hotkeys.error.target_required',
        { id: binding.id },
        `Target is required for ${binding.id}.`,
      );
    }
    const scope = scopes[binding.id] ?? getScopeMode(binding.action);
    if (scope === 'group' && !binding.action.group_id?.trim()) {
      return t(
        'hotkeys.error.group_required',
        { id: binding.id },
        `Display group is required for ${binding.id}.`,
      );
    }
    if (scope === 'displays' && (binding.action.display_ids?.length ?? 0) === 0) {
      return t(
        'hotkeys.error.displays_required',
        { id: binding.id },
        `Select at least one display for ${binding.id}.`,
      );
    }
    if (binding.enabled) {
      const normalized = accel.toLowerCase();
      const existingId = seenEnabledAccelerators.get(normalized);
      if (existingId) {
        return t(
          'hotkeys.error.duplicate_accelerator',
          { accelerator: accel, first: existingId, second: binding.id },
          `Duplicate shortcut ${accel} used by ${existingId} and ${binding.id}.`,
        );
      }
      seenEnabledAccelerators.set(normalized, binding.id);
    }
  }
  return null;
}

/**
 * 判断保存期间暂存的 settings:history 修订号列表中是否包含非本次自保存的外部变更。
 */
export function hasExternalPendingHistory(
  pendingRevs: Array<number | undefined>,
  savedRevision: number | undefined,
): boolean {
  return pendingRevs.some(
    (rev) => savedRevision === undefined || rev === undefined || rev !== savedRevision,
  );
}

export function trackBoundedRevision(
  set: Set<number>,
  rev: number | undefined,
  maxSize = 16,
): void {
  if (typeof rev !== 'number' || !Number.isFinite(rev)) return;
  set.add(rev);
  if (set.size > maxSize) {
    const oldest = set.values().next().value;
    if (oldest !== undefined) set.delete(oldest);
  }
}

export function consumeTrackedRevision(set: Set<number>, rev: number | undefined): boolean {
  if (typeof rev !== 'number' || !Number.isFinite(rev)) return false;
  if (!set.has(rev)) return false;
  set.delete(rev);
  return true;
}

export function createInitialBinding(
  data: Pick<HotkeysResponse, 'targets' | 'groups' | 'displays'> | null,
  existingBindings: HotkeyBinding[],
): { binding: HotkeyBinding; initialScope: ScopeMode } {
  const firstTarget = data?.targets?.[0]?.id ?? '';
  const firstGroup = data?.groups?.[0]?.id;
  const firstDisplay = data?.displays?.[0]?.id;
  const action: SwitchRequest = { target_id: firstTarget };
  let initialScope: ScopeMode = 'all';
  if (firstGroup) {
    action.group_id = firstGroup;
    initialScope = 'group';
  } else if (firstDisplay) {
    action.display_ids = [firstDisplay];
    initialScope = 'displays';
  }
  return {
    binding: {
      id: nextBindingId(existingBindings),
      enabled: true,
      accelerator: '',
      action,
    },
    initialScope,
  };
}

export function applyScopeToAction(
  currentTargetId: string,
  scope: ScopeMode,
  data: Pick<HotkeysResponse, 'groups' | 'displays'> | null,
): SwitchRequest {
  const nextAction: SwitchRequest = { target_id: currentTargetId };
  if (scope === 'group') {
    nextAction.group_id = data?.groups?.[0]?.id ?? '';
  } else if (scope === 'displays') {
    const first = data?.displays?.[0]?.id;
    nextAction.display_ids = first ? [first] : [];
  }
  return nextAction;
}

export function toggleDisplayInAction(action: SwitchRequest, displayId: string): SwitchRequest {
  const current = action.display_ids ?? [];
  const exists = current.includes(displayId);
  const nextIds = exists ? current.filter((id) => id !== displayId) : [...current, displayId];
  return {
    target_id: action.target_id,
    display_ids: nextIds,
  };
}

export type RecordedKeyOutcome =
  | { kind: 'cancel' }
  | { kind: 'ignore' }
  | { kind: 'hint'; message: string }
  | { kind: 'captured'; accelerator: string };

export function resolveRecordedKeyEvent(
  nativeEvent: KeyboardEvent,
  platform: string,
  t: TranslateFn,
): RecordedKeyOutcome {
  const captured = captureKeyboardEvent(nativeEvent, platform);
  if (captured.kind === 'cancel') return { kind: 'cancel' };
  if (captured.kind === 'modifier_only') return { kind: 'ignore' };
  if (captured.kind === 'missing_modifier') {
    return {
      kind: 'hint',
      message: t(
        'hotkeys.error.modifier_required',
        'Please include at least one modifier key (Cmd / Ctrl / Alt / Shift).',
      ),
    };
  }
  if (captured.kind === 'unsupported_key' || !captured.accelerator) {
    return {
      kind: 'hint',
      message: t(
        'hotkeys.error.unsupported_key',
        'This key is not supported as a global shortcut.',
      ),
    };
  }
  return { kind: 'captured', accelerator: captured.accelerator };
}
