import type { SelectOption } from '../../components/ui';
import type {
  DisplayID,
  Group,
  InputScheme,
  Target,
  TargetID,
  TargetInput,
  TargetPresenceView,
  TargetPreviewView,
  TargetsStateResponse,
} from '../../types/api';
import { BUILT_IN_PORT_PRESETS, formatInputSchemeTitle, formatSchemeLabel } from '../core/format';

export type TargetsTranslateFn = (
  k: string,
  paramsOrFb?: Record<string, string | number> | string,
  fb?: string,
) => string;

export type PendingConfirmAction =
  | { kind: 'delete-group'; groupIndex: number; group: Group }
  | { kind: 'delete-target'; targetIndex: number; target: Target }
  | null;

export interface DraftTarget extends Target {
  _localKey: string;
}

export interface DraftGroup extends Group {
  _localKey: string;
}

export const MAX_TARGET_NAME_LENGTH = 64;

export interface TargetsConfigSnapshot {
  generation: string;
  displays: Array<{ id: DisplayID; name: string }>;
  input_schemes: InputScheme[];
  targets: Target[];
  groups: Group[];
}

export interface TargetsDraftSnapshot {
  targets: DraftTarget[];
  groups: DraftGroup[];
}

export interface SanitizedTargetsDraft {
  cleanTargets: Target[];
  cleanGroups: Group[];
  autoSchemes: InputScheme[];
}

export type BuiltInPortPreset = (typeof BUILT_IN_PORT_PRESETS)[number];

export const EMPTY_CONFIG: TargetsConfigSnapshot = {
  generation: '',
  displays: [],
  input_schemes: [],
  targets: [],
  groups: [],
};

export const EMPTY_DRAFT: TargetsDraftSnapshot = {
  targets: [],
  groups: [],
};

export function toDraftTargets(targets: Target[]): DraftTarget[] {
  return targets.map((item) => ({
    ...item,
    inputs: item.inputs.map((inp) => ({ ...inp })),
    _localKey: item.id,
  }));
}

export function toDraftGroups(groups: Group[]): DraftGroup[] {
  return groups.map((item) => ({
    ...item,
    display_ids: [...item.display_ids],
    _localKey: item.id,
  }));
}

export function toDraftSnapshot(targets: Target[], groups: Group[]): TargetsDraftSnapshot {
  return {
    targets: toDraftTargets(targets),
    groups: toDraftGroups(groups),
  };
}

/**
 * 投影纯配置快照，剔除 revision、preview、presence、commit 等运行态易变字段；
 * generation 参与 isTargetsConfigEqual 比较以感知后台仅推进代际导致的 409 冲突，
 * 而 isDraftEqualToBase 仍仅比对 targets 与 groups。
 */
export function extractConfig(state: TargetsStateResponse): TargetsConfigSnapshot {
  return {
    generation: state.generation,
    displays: state.displays.map((d) => ({ id: d.id, name: d.name })),
    input_schemes: state.input_schemes.map((sc) => ({
      id: sc.id,
      protocol: sc.protocol,
      vcp_code: sc.vcp_code,
      value: sc.value,
    })),
    targets: state.targets.map((item) => ({
      id: item.id,
      name: item.name,
      inputs: item.inputs.map((inp) => ({
        display_id: inp.display_id,
        scheme_id: inp.scheme_id,
      })),
    })),
    groups: state.groups.map((item) => ({
      id: item.id,
      name: item.name,
      display_ids: [...item.display_ids],
    })),
  };
}

export function areTargetsEqual(a: Target[], b: Target[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    const left = a[i];
    const right = b[i];
    if (left.id !== right.id || left.name !== right.name) return false;
    if (left.inputs.length !== right.inputs.length) return false;
    for (let j = 0; j < left.inputs.length; j += 1) {
      if (
        left.inputs[j].display_id !== right.inputs[j].display_id ||
        left.inputs[j].scheme_id !== right.inputs[j].scheme_id
      ) {
        return false;
      }
    }
  }
  return true;
}

export function areGroupsEqual(a: Group[], b: Group[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    const left = a[i];
    const right = b[i];
    if (left.id !== right.id || left.name !== right.name) return false;
    if (left.display_ids.length !== right.display_ids.length) return false;
    for (let j = 0; j < left.display_ids.length; j += 1) {
      if (left.display_ids[j] !== right.display_ids[j]) return false;
    }
  }
  return true;
}

export function isTargetsConfigEqual(a: TargetsConfigSnapshot, b: TargetsConfigSnapshot): boolean {
  if (a.generation !== b.generation) return false;
  if (a.displays.length !== b.displays.length) return false;
  for (let i = 0; i < a.displays.length; i += 1) {
    if (a.displays[i].id !== b.displays[i].id || a.displays[i].name !== b.displays[i].name) {
      return false;
    }
  }
  if (a.input_schemes.length !== b.input_schemes.length) return false;
  for (let i = 0; i < a.input_schemes.length; i += 1) {
    const left = a.input_schemes[i];
    const right = b.input_schemes[i];
    if (
      left.id !== right.id ||
      left.protocol !== right.protocol ||
      left.vcp_code !== right.vcp_code ||
      left.value !== right.value
    ) {
      return false;
    }
  }
  return areTargetsEqual(a.targets, b.targets) && areGroupsEqual(a.groups, b.groups);
}

export function isDraftEqualToBase(
  draft: TargetsDraftSnapshot,
  base: TargetsConfigSnapshot,
): boolean {
  return areTargetsEqual(draft.targets, base.targets) && areGroupsEqual(draft.groups, base.groups);
}

export function schemeDisplayOptionLabel(scheme: InputScheme, t: TargetsTranslateFn): string {
  if (scheme.protocol === 'vcp' && (!scheme.vcp_code || scheme.vcp_code === 0x60)) {
    return `${formatInputSchemeTitle(scheme, t)} · ${scheme.id}`;
  }
  return formatSchemeLabel(scheme, t);
}

export interface PresenceDisplayInfo {
  status: 'online' | 'stale' | 'offline';
  label: string;
  dotClass: string;
}

/**
 * 统一解析显示器在线/陈旧/离线状态，供 TargetsMatrixCard 与 GroupsCard 复用视觉与读屏语义。
 */
export function resolvePresenceDisplay(
  pres: TargetPresenceView | undefined,
  t: TargetsTranslateFn,
): PresenceDisplayInfo {
  if (pres?.available) {
    return {
      status: 'online',
      label: t('targets.presence.online', 'Online'),
      dotClass: 'bg-[var(--success-dot)]',
    };
  }
  if (pres?.stale) {
    return {
      status: 'stale',
      label: t('targets.presence.stale', 'Stale'),
      dotClass: 'bg-[var(--warning-dot)]',
    };
  }
  return {
    status: 'offline',
    label: t('targets.presence.offline', 'Offline'),
    dotClass: 'bg-[var(--text-tertiary)]',
  };
}

/**
 * 提交前按当前有效 displays / schemes / presets 裁剪悬空引用，并对 display_id 去重，
 * 同时收集首次被草稿引用、尚未持久化的内置快速预设方案。
 */
export function sanitizeTargetsDraft(
  draft: TargetsDraftSnapshot,
  validDisplayIds: Set<DisplayID>,
  existingSchemeIds: Set<string>,
  presetBySchemeId: Map<string, BuiltInPortPreset>,
): SanitizedTargetsDraft {
  const autoSchemesMap = new Map<string, InputScheme>();

  const cleanTargets: Target[] = draft.targets.map((item) => {
    const seenDisplayIds = new Set<DisplayID>();
    const validInputs: TargetInput[] = [];
    for (const inp of item.inputs) {
      if (!validDisplayIds.has(inp.display_id) || seenDisplayIds.has(inp.display_id)) continue;
      const isExistingScheme = existingSchemeIds.has(inp.scheme_id);
      const preset = presetBySchemeId.get(inp.scheme_id);
      if (!isExistingScheme && !preset) continue;
      seenDisplayIds.add(inp.display_id);
      validInputs.push({ display_id: inp.display_id, scheme_id: inp.scheme_id });
      if (!isExistingScheme && preset && !autoSchemesMap.has(preset.schemeId)) {
        autoSchemesMap.set(preset.schemeId, {
          id: preset.schemeId,
          protocol: preset.protocol,
          vcp_code: preset.vcp_code,
          value: preset.value,
        });
      }
    }
    return { id: item.id, name: item.name.trim(), inputs: validInputs };
  });

  const cleanGroups: Group[] = draft.groups.map((item) => {
    const seenIds = new Set<DisplayID>();
    const validIds: DisplayID[] = [];
    for (const dispId of item.display_ids) {
      if (!validDisplayIds.has(dispId) || seenIds.has(dispId)) continue;
      seenIds.add(dispId);
      validIds.push(dispId);
    }
    return { id: item.id, name: item.name.trim(), display_ids: validIds };
  });

  return { cleanTargets, cleanGroups, autoSchemes: Array.from(autoSchemesMap.values()) };
}

function validateTargetNames(targets: Target[], t: TargetsTranslateFn): string | null {
  const seen = new Set<string>();
  for (const target of targets) {
    if (!target.name) {
      return t('targets.validation.target_name_empty', 'Computer name cannot be empty');
    }
    if (target.name.length > MAX_TARGET_NAME_LENGTH) {
      return t(
        'targets.validation.target_name_too_long',
        { max: MAX_TARGET_NAME_LENGTH },
        'Computer name must be {max} characters or fewer',
      );
    }
    const normKey = target.name.toLowerCase();
    if (seen.has(normKey)) {
      return t(
        'targets.validation.target_name_duplicate',
        { name: target.name },
        'Duplicate computer name: {name}',
      );
    }
    seen.add(normKey);
  }
  return null;
}

function validateGroups(groups: Group[], t: TargetsTranslateFn): string | null {
  const seen = new Set<string>();
  for (const group of groups) {
    if (!group.name) {
      return t('targets.validation.group_name_empty', 'Group name cannot be empty');
    }
    if (group.name.length > MAX_TARGET_NAME_LENGTH) {
      return t(
        'targets.validation.group_name_too_long',
        { max: MAX_TARGET_NAME_LENGTH },
        'Group name must be {max} characters or fewer',
      );
    }
    const normKey = group.name.toLowerCase();
    if (seen.has(normKey)) {
      return t(
        'targets.validation.group_name_duplicate',
        { name: group.name },
        'Duplicate group name: {name}',
      );
    }
    seen.add(normKey);
    if (group.display_ids.length === 0) {
      return t(
        'targets.validation.group_empty_members',
        { name: group.name },
        'Group "{name}" must include at least one display',
      );
    }
  }
  return null;
}

export function validateTargetsDraft(
  targets: Target[],
  groups: Group[],
  t: TargetsTranslateFn,
): string | null {
  return validateTargetNames(targets, t) ?? validateGroups(groups, t);
}

export interface ComputePreviewBlockedReasonsParams {
  targets: DraftTarget[];
  isPageDirty: boolean;
  preview: TargetPreviewView | undefined;
  startingPreviewId: TargetID | null;
  schemeById: Map<string, InputScheme>;
  presetBySchemeId: Map<string, BuiltInPortPreset>;
  t: TargetsTranslateFn;
}

function resolveTargetPreviewBlockedReason(
  target: DraftTarget,
  params: Omit<ComputePreviewBlockedReasonsParams, 'targets'>,
): string {
  const { isPageDirty, preview, startingPreviewId, schemeById, presetBySchemeId, t } = params;
  if (isPageDirty || !target.id) {
    return t('targets.preview_save_first', 'Save draft before previewing');
  }
  if (preview?.unknown) {
    return t(
      'targets.preview_blocked_unknown',
      'Previous preview status is unknown; query status before starting a new preview',
    );
  }
  if (preview?.active || preview?.pending) {
    return t('targets.preview_blocked_active', 'A preview session is already in progress');
  }
  if (startingPreviewId !== null) {
    return t('targets.preview_blocked_starting', 'Starting preview session…');
  }
  if (target.inputs.length === 0) {
    return t(
      'targets.preview_blocked_no_inputs',
      'Map at least one display input before previewing',
    );
  }
  let hasLgInputAlt = false;
  let hasPreviewableVcpScheme = false;
  for (const inp of target.inputs) {
    const scheme = schemeById.get(inp.scheme_id);
    if (scheme?.protocol === 'lg_input_alt') {
      hasLgInputAlt = true;
    } else if (scheme?.protocol === 'vcp' || presetBySchemeId.has(inp.scheme_id)) {
      hasPreviewableVcpScheme = true;
    }
  }
  if (hasLgInputAlt) {
    return t(
      'targets.preview_blocked_lg_alt',
      '5s preview is not available for LG native input schemes',
    );
  }
  if (!hasPreviewableVcpScheme) {
    return t('targets.preview_blocked_no_vcp', 'No previewable VCP input scheme is mapped');
  }
  return '';
}

// 逐目标计算 5 秒安全预览禁用原因（显式英文 fallback，遵循 K05/I02）
export function computePreviewBlockedReasons(
  params: ComputePreviewBlockedReasonsParams,
): Map<string, string> {
  const map = new Map<string, string>();
  for (const target of params.targets) {
    const reason = resolveTargetPreviewBlockedReason(target, params);
    if (reason) {
      map.set(target._localKey, reason);
    }
  }
  return map;
}

// 每个单元格下拉列表都同时提供：未映射、所有已有输入方案、以及 5 个内置常用输入口快速预设
export function buildSchemeOptions(
  inputSchemes: InputScheme[] | undefined,
  t: TargetsTranslateFn,
): SelectOption[] {
  const opts: SelectOption[] = [
    {
      value: '',
      label: t('targets.ui.unmapped_full', 'Unmapped (Skip)'),
    },
  ];
  const existingIds = new Set<string>();
  for (const scheme of inputSchemes ?? []) {
    existingIds.add(scheme.id);
    opts.push({
      value: scheme.id,
      label: schemeDisplayOptionLabel(scheme, t),
    });
  }
  for (const preset of BUILT_IN_PORT_PRESETS) {
    if (existingIds.has(preset.schemeId)) continue;
    opts.push({
      value: preset.schemeId,
      label: t(
        'targets.quick_preset_option',
        { label: preset.label },
        `Quick Pick: ${preset.label}`,
      ),
    });
  }
  return opts;
}
