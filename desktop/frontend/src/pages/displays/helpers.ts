import type { BadgeTone } from '../../components/ui';
import type {
  DisplayCandidateView,
  DisplayDiagnosticSnapshot,
  DisplayID,
  DisplayItemView,
  DisplaysBindBatchItem,
  DisplaysStateResponse,
  DisplayTestInputResponse,
  InputScheme,
} from '../../types/api';
import { formatInputSchemeTitle } from '../core/format';

export type SelectionKind =
  | { type: 'display'; id: DisplayID }
  | { type: 'candidate'; backendId: string }
  | null;

export type DetailTab = 'ports' | 'vcp';

export interface TestInputFeedback extends DisplayTestInputResponse {
  detail?: string;
}

export interface ResolvedDisplayDiag {
  ddcStatus?: string;
  ddcMessage?: string;
  currentInputLabel?: string;
  protocols: string[];
  probed: boolean;
}

export interface RebindPlan {
  kind: 'rebind' | 'swap';
  swapWithDisplayId?: DisplayID;
  bindings: DisplaysBindBatchItem[];
}

export interface DisplayCandidatePlan {
  candidate: DisplayCandidateView;
  ownerId?: DisplayID;
  plan: RebindPlan | null;
}

export interface OnboardDraftItem {
  backend_id: string;
  display_id: string;
  name: string;
}

export interface OnboardValidationResult {
  ok: boolean;
  bindings: DisplaysBindBatchItem[];
  errorKey?: string;
  errorFallback?: string;
  errorValues?: Record<string, string | number>;
}

const VALID_DISPLAY_ID_RE = /^[a-zA-Z0-9._:-]{1,128}$/;

export function isValidDisplayId(value: string): boolean {
  return VALID_DISPLAY_ID_RE.test(value);
}

/**
 * 统一解析候选显示器的默认显示名，兼容后端返回空串 name: "" 时回退至 backend_id。
 */
export function defaultCandidateName(
  candidate: Pick<DisplayCandidateView, 'name' | 'backend_id'>,
): string {
  return candidate.name.trim() || candidate.backend_id;
}

export function normalizeTestInputFeedback(
  resp: DisplayTestInputResponse,
  fallbackMessage: string,
): TestInputFeedback {
  const raw = resp as TestInputFeedback;
  const rawMessage = typeof raw.message === 'string' ? raw.message.trim() : '';
  const rawDetail = typeof raw.detail === 'string' ? raw.detail.trim() : '';
  const detail = rawDetail && rawDetail !== rawMessage ? rawDetail : undefined;
  return {
    ...raw,
    message: rawMessage || detail || fallbackMessage,
    detail: rawMessage ? detail : undefined,
  };
}

export function resolveDisplayDiag(
  display: DisplayItemView,
  diagnostics?: Record<DisplayID, DisplayDiagnosticSnapshot>,
): ResolvedDisplayDiag {
  const snap = diagnostics?.[display.id];
  const ddcStatus = display.ddc_status || snap?.ddc_status;
  const ddcMessage = display.ddc_message || snap?.ddc_message;
  const currentInputLabel = display.current_input_label || snap?.current_input_label;
  const protocols = snap?.protocols?.length
    ? snap.protocols
    : (snap?.diagnostic?.Capabilities?.protocols ?? []);
  const probed = Boolean(ddcStatus || display.probed_at || snap?.probed_at);
  return { ddcStatus, ddcMessage, currentInputLabel, protocols, probed };
}

export function ddcBadgeInfo(
  display: DisplayItemView,
  diagnostics: Record<DisplayID, DisplayDiagnosticSnapshot> | undefined,
  probing: boolean,
  t: (k: string, fb?: string) => string,
): { tone: BadgeTone; label: string; detail?: string } {
  if (display.match_status === 'missing') {
    return {
      tone: 'neutral',
      label: t('displays.ddc.disconnected', 'Disconnected'),
      detail: display.diagnostic?.message,
    };
  }
  const { ddcStatus, ddcMessage } = resolveDisplayDiag(display, diagnostics);
  if (ddcStatus === 'ok') {
    return {
      tone: 'success',
      label: t('displays.ddc.ok', 'DDC Ready'),
    };
  }
  if (ddcStatus === 'error') {
    return {
      tone: 'danger',
      label: t('displays.ddc.error', 'DDC Error'),
      detail: ddcMessage,
    };
  }
  if (ddcStatus === 'read_unsupported') {
    return {
      tone: 'warning',
      label: t('displays.ddc.read_unsupported', 'DDC Readback Unavailable'),
      detail: ddcMessage,
    };
  }
  if (probing) {
    return {
      tone: 'neutral',
      label: t('displays.probing', 'Probing…'),
    };
  }
  return {
    tone: 'neutral',
    label: t('displays.ddc.unprobed', 'Not Probed'),
  };
}

export function schemeReadableTitle(
  scheme: InputScheme,
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string,
): string {
  return formatInputSchemeTitle(scheme, t);
}

/**
 * 纯配置等值比较：剔除 probed_at / current_input_* / ddc_* / diagnostic(s) / busy 等易变运行态字段，
 * 避免后台探测在用户脏草稿期间误触发 RemoteUpdateBanner。
 */
export function isDisplaysConfigEqual(
  a: DisplaysStateResponse | null,
  b: DisplaysStateResponse | null,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  if (
    a.connected !== b.connected ||
    a.generation !== b.generation ||
    a.can_scan !== b.can_scan ||
    a.can_bind !== b.can_bind
  ) {
    return false;
  }
  const stripDisplayRuntime = (d: DisplayItemView) => ({
    id: d.id,
    name: d.name,
    identity: d.identity,
    binding: d.binding,
    match_status: d.match_status,
    mapped_targets: d.mapped_targets,
    calibrations: d.calibrations,
  });
  const cfgA = {
    displays: a.displays.map(stripDisplayRuntime),
    candidates: a.candidates,
    targets: a.targets,
    input_schemes: a.input_schemes,
  };
  const cfgB = {
    displays: b.displays.map(stripDisplayRuntime),
    candidates: b.candidates,
    targets: b.targets,
    input_schemes: b.input_schemes,
  };
  return JSON.stringify(cfgA) === JSON.stringify(cfgB);
}

/**
 * 以 synced.draft 为配置骨架，按 display.id 叠加 liveState 的实时运行态字段（DDC 徽标、当前输入、探测时间、诊断）。
 */
export function overlayDisplaysRuntimeState(
  draft: DisplaysStateResponse | null,
  live: DisplaysStateResponse | null,
): DisplaysStateResponse | null {
  if (!draft) return null;
  if (!live) return draft;
  const liveById = new Map<DisplayID, DisplayItemView>();
  for (const d of live.displays) {
    liveById.set(d.id, d);
  }
  return {
    ...draft,
    busy: live.busy,
    diagnostics: live.diagnostics,
    diagnostic: live.diagnostic,
    displays: draft.displays.map((d) => {
      const liveDisp = liveById.get(d.id);
      if (!liveDisp) return d;
      return {
        ...d,
        ddc_status: liveDisp.ddc_status,
        ddc_message: liveDisp.ddc_message,
        current_input_value: liveDisp.current_input_value,
        current_input_label: liveDisp.current_input_label,
        probed_at: liveDisp.probed_at,
        diagnostic: liveDisp.diagnostic,
      };
    }),
  };
}

function getDisplayPath(display: DisplayItemView): string {
  return (display.binding?.path || display.identity.path || '').trim();
}

function getCandidatePath(candidate: DisplayCandidateView): string {
  return (candidate.identity.path || '').trim();
}

/**
 * 构建候选设备的唯一 path -> candidate 映射（忽略缺失路径或同路径多设备碰撞项）。
 */
function buildUniqueCandidateByPath(
  candidates: DisplayCandidateView[],
): Map<string, DisplayCandidateView> {
  const counts = new Map<string, number>();
  for (const cand of candidates) {
    const p = getCandidatePath(cand);
    if (!p) continue;
    counts.set(p, (counts.get(p) ?? 0) + 1);
  }
  const map = new Map<string, DisplayCandidateView>();
  for (const cand of candidates) {
    const p = getCandidatePath(cand);
    if (p && counts.get(p) === 1) {
      map.set(p, cand);
    }
  }
  return map;
}

/**
 * 解析已纳管显示器当前唯一对应的在线候选 backend_id（真实契约通过 binding.path/identity.path 关联）。
 */
export function getDisplayCurrentBackendId(
  display: DisplayItemView,
  state: DisplaysStateResponse,
  uniqueCandidateByPath?: Map<string, DisplayCandidateView>,
): string | undefined {
  const p = getDisplayPath(display);
  if (!p) return undefined;
  const byPath = uniqueCandidateByPath ?? buildUniqueCandidateByPath(state.candidates);
  return byPath.get(p)?.backend_id;
}

/**
 * 基于已纳管显示器列表与当前候选列表构建 backend_id -> 唯一 owner display_id 归属映射。
 * 多台显示器共享同一路径时不写入歧义映射，交由调用方安全拒绝。
 */
export function buildOwnerByBackend(
  displays: DisplayItemView[],
  candidates: DisplayCandidateView[],
  uniqueCandidateByPath?: Map<string, DisplayCandidateView>,
): Map<string, DisplayID> {
  const candidateByPath = uniqueCandidateByPath ?? buildUniqueCandidateByPath(candidates);
  const ownersByBackend = new Map<string, DisplayID[]>();
  for (const disp of displays) {
    const p = getDisplayPath(disp);
    if (!p) continue;
    const cand = candidateByPath.get(p);
    if (!cand) continue;
    const list = ownersByBackend.get(cand.backend_id) ?? [];
    list.push(disp.id);
    ownersByBackend.set(cand.backend_id, list);
  }
  const result = new Map<string, DisplayID>();
  for (const [backendId, owners] of ownersByBackend.entries()) {
    if (owners.length === 1) {
      result.set(backendId, owners[0]);
    }
  }
  return result;
}

export interface RebindLookupContext {
  uniqueCandidateByPath: Map<string, DisplayCandidateView>;
  ownerByBackend: Map<string, DisplayID>;
}

/**
 * 计算既有显示器绑定/互换指定候选设备的原子 payload（严格遵循 K03）：
 * ① !cand.claimed || ownerId === display.id -> 单屏 1 项确认/重绑
 * ② ownerId && ownerId !== display.id && curOnline && cur && cur !== cand.backend_id -> 2 项原子互换
 * ③ 其余（离线原路径或归属不明的已占用候选）-> null（拒绝）
 */
export function buildRebindOrSwapBindings(
  display: DisplayItemView,
  candidate: DisplayCandidateView,
  state: DisplaysStateResponse,
  ctx?: RebindLookupContext,
): RebindPlan | null {
  if (!state.can_bind) return null;
  const uniqueCandidateByPath =
    ctx?.uniqueCandidateByPath ?? buildUniqueCandidateByPath(state.candidates);
  const ownerByBackend =
    ctx?.ownerByBackend ??
    buildOwnerByBackend(state.displays, state.candidates, uniqueCandidateByPath);
  const ownerId = ownerByBackend.get(candidate.backend_id);

  if (!candidate.claimed || ownerId === display.id) {
    return {
      kind: 'rebind',
      bindings: [{ display_id: display.id, backend_id: candidate.backend_id }],
    };
  }

  const cur = getDisplayCurrentBackendId(display, state, uniqueCandidateByPath);
  const curOnline = Boolean(cur);
  // 若自身当前在线路径同时被多台其他显示器占用，不贸然组装 2 项互换，避免后端 nonParticipatingPaths 冲突
  const curOwner = cur ? ownerByBackend.get(cur) : undefined;
  if (
    ownerId &&
    ownerId !== display.id &&
    curOnline &&
    cur &&
    cur !== candidate.backend_id &&
    curOwner === display.id
  ) {
    return {
      kind: 'swap',
      swapWithDisplayId: ownerId,
      bindings: [
        { display_id: display.id, backend_id: candidate.backend_id },
        { display_id: ownerId, backend_id: cur },
      ],
    };
  }

  return null;
}

export function buildRebindLookupContext(state: DisplaysStateResponse): RebindLookupContext {
  const uniqueCandidateByPath = buildUniqueCandidateByPath(state.candidates);
  const ownerByBackend = buildOwnerByBackend(
    state.displays,
    state.candidates,
    uniqueCandidateByPath,
  );
  return { uniqueCandidateByPath, ownerByBackend };
}

export function getDisplayCandidatePlans(
  display: DisplayItemView,
  state: DisplaysStateResponse,
  ctx?: RebindLookupContext,
): DisplayCandidatePlan[] {
  // 入口预构建或复用唯一路径与归属映射，避免多屏多候选循环内重复 O(N) 建表
  const resolvedCtx = ctx ?? buildRebindLookupContext(state);
  return state.candidates.map((candidate) => ({
    candidate,
    ownerId: resolvedCtx.ownerByBackend.get(candidate.backend_id),
    plan: buildRebindOrSwapBindings(display, candidate, state, resolvedCtx),
  }));
}

export function isDisplayOnline(display: DisplayItemView, state: DisplaysStateResponse): boolean {
  return Boolean(getDisplayCurrentBackendId(display, state));
}

/**
 * 校验新候选批量纳管请求（K03）：强制 !existingById.has(id)、合法 display_id、批内唯一且非空 name。
 */
export function validateOnboardBatch(
  items: OnboardDraftItem[],
  existingDisplays: DisplayItemView[],
): OnboardValidationResult {
  if (items.length === 0) {
    return {
      ok: false,
      bindings: [],
      errorKey: 'displays.error.batch_empty',
      errorFallback: 'Select at least one unbound display to bind.',
    };
  }
  if (items.length > 64) {
    return {
      ok: false,
      bindings: [],
      errorKey: 'displays.error.batch_limit',
      errorFallback: 'Cannot bind more than 64 displays at once.',
    };
  }
  const existingById = new Set(existingDisplays.map((d) => d.id));
  const seenIds = new Set<string>();
  const seenBackends = new Set<string>();
  const bindings: DisplaysBindBatchItem[] = [];

  for (const raw of items) {
    const backendId = raw.backend_id.trim();
    const displayId = raw.display_id.trim();
    const name = raw.name.trim();
    if (!backendId) {
      return {
        ok: false,
        bindings: [],
        errorKey: 'displays.error.backend_required',
        errorFallback: 'Candidate backend ID is required.',
      };
    }
    if (seenBackends.has(backendId)) {
      return {
        ok: false,
        bindings: [],
        errorKey: 'displays.error.batch_duplicate_backend',
        errorFallback: 'Duplicate candidate selected: {id}',
        errorValues: { id: backendId },
      };
    }
    if (!isValidDisplayId(displayId)) {
      return {
        ok: false,
        bindings: [],
        errorKey: 'displays.error.invalid_display_id',
        errorFallback: 'Display ID "{id}" is invalid (use letters, digits, ., _, :, -).',
        errorValues: { id: displayId || '(empty)' },
      };
    }
    if (existingById.has(displayId)) {
      return {
        ok: false,
        bindings: [],
        errorKey: 'displays.error.display_id_exists',
        errorFallback: 'Display ID "{id}" is already in use. Choose a new ID to onboard.',
        errorValues: { id: displayId },
      };
    }
    if (seenIds.has(displayId)) {
      return {
        ok: false,
        bindings: [],
        errorKey: 'displays.error.batch_duplicate_id',
        errorFallback: 'Duplicate display ID in batch: {id}',
        errorValues: { id: displayId },
      };
    }
    if (!name) {
      return {
        ok: false,
        bindings: [],
        errorKey: 'displays.error.display_name_required',
        errorFallback: 'Display name is required for {id}.',
        errorValues: { id: displayId },
      };
    }
    seenBackends.add(backendId);
    seenIds.add(displayId);
    bindings.push({ display_id: displayId, name, backend_id: backendId });
  }

  return { ok: true, bindings };
}

export function buildIdentityChips(
  identity: DisplayItemView['identity'],
  fallbackPath?: string,
): Array<{ key: string; label: string }> {
  const chips: Array<{ key: string; label: string }> = [];
  if (identity.manufacturer) chips.push({ key: 'manufacturer', label: identity.manufacturer });
  if (identity.product_code) chips.push({ key: 'product_code', label: identity.product_code });
  if (identity.serial) chips.push({ key: 'serial', label: `SN ${identity.serial}` });
  const pathLabel = fallbackPath || identity.path;
  if (pathLabel) chips.push({ key: 'path', label: pathLabel });
  return chips;
}
