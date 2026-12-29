import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../components/ui';
import { useDaemon, useI18n, useNavigation, useToastActions } from '../../context/AppContext';
import { useDaemonReconnect } from '../../hooks/useDaemonReconnect';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import { api } from '../../lib/api';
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
import {
  BUILT_IN_PORT_PRESETS,
  buildErrorCopyText,
  extractErrorMessage,
  formatInputSchemeTitle,
  formatSchemeLabel,
  isGenerationConflict,
  isWorkbenchViewStale,
} from '../core/format';
import { useTargetPreviewSession } from './useTargetPreviewSession';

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

interface TargetsConfigSnapshot {
  generation: string;
  displays: Array<{ id: DisplayID; name: string }>;
  input_schemes: InputScheme[];
  targets: Target[];
  groups: Group[];
}

interface TargetsDraftSnapshot {
  targets: DraftTarget[];
  groups: DraftGroup[];
}

const EMPTY_CONFIG: TargetsConfigSnapshot = {
  generation: '',
  displays: [],
  input_schemes: [],
  targets: [],
  groups: [],
};

const EMPTY_DRAFT: TargetsDraftSnapshot = {
  targets: [],
  groups: [],
};

function toDraftTargets(targets: Target[]): DraftTarget[] {
  return targets.map((item) => ({
    ...item,
    inputs: item.inputs.map((inp) => ({ ...inp })),
    _localKey: item.id,
  }));
}

function toDraftGroups(groups: Group[]): DraftGroup[] {
  return groups.map((item) => ({
    ...item,
    display_ids: [...item.display_ids],
    _localKey: item.id,
  }));
}

function toDraftSnapshot(targets: Target[], groups: Group[]): TargetsDraftSnapshot {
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
function extractConfig(state: TargetsStateResponse): TargetsConfigSnapshot {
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

function areTargetsEqual(a: Target[], b: Target[]): boolean {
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

function areGroupsEqual(a: Group[], b: Group[]): boolean {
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

function isTargetsConfigEqual(a: TargetsConfigSnapshot, b: TargetsConfigSnapshot): boolean {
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

function isDraftEqualToBase(draft: TargetsDraftSnapshot, base: TargetsConfigSnapshot): boolean {
  return areTargetsEqual(draft.targets, base.targets) && areGroupsEqual(draft.groups, base.groups);
}

function schemeDisplayOptionLabel(
  scheme: InputScheme,
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string,
): string {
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
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string,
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

export function useTargetsState() {
  const {
    daemon,
    loading: appLoading,
    reconnect,
    startDaemon,
    startingDaemon,
    workbench,
    setWorkbench,
    subscribeResync,
  } = useDaemon();
  const { navigate } = useNavigation();
  const { t } = useI18n();
  const { toast } = useToastActions();

  const [state, setState] = useState<TargetsStateResponse | null>(null);
  const [editBase, setEditBase] = useState<TargetsConfigSnapshot>(EMPTY_CONFIG);
  const [localDraft, setLocalDraft] = useState<TargetsDraftSnapshot>(EMPTY_DRAFT);

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [loadErrorCopyText, setLoadErrorCopyText] = useState('');
  const [staleError, setStaleError] = useState('');
  const [staleErrorCopyText, setStaleErrorCopyText] = useState('');
  const [saving, setSaving] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [confirmAction, setConfirmAction] = useState<PendingConfirmAction>(null);

  const mountedRef = useRef(true);
  const localSeqRef = useRef(1);
  const reqSeqRef = useRef(0);
  const mutationEpochRef = useRef(0);
  const offlineEpochRef = useRef(0);
  const daemonConnectedRef = useRef(daemon.connected);
  daemonConnectedRef.current = daemon.connected;
  const lastWbKeyRef = useRef<string | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // 监听守护进程由在线转离线，递增世代号用于丢弃保存后仍未落地的旧在线工作台快照
  useDaemonReconnect(daemon.connected, {
    onDisconnect: () => {
      offlineEpochRef.current += 1;
    },
  });

  const remoteCfg = useMemo<TargetsConfigSnapshot>(
    () => (state ? extractConfig(state) : EMPTY_CONFIG),
    [state],
  );

  // isPageDirty 仅比对 localDraft vs editBase，避免远端 baseline 推进后用户撤销修改被锁死为脏态
  const isPageDirty = useMemo(
    () => state !== null && !isDraftEqualToBase(localDraft, editBase),
    [state, localDraft, editBase],
  );
  const isPageDirtyRef = useRef(isPageDirty);
  isPageDirtyRef.current = isPageDirty;

  const synced = useSyncedBaseline<TargetsConfigSnapshot>({
    remote: remoteCfg,
    dirty: isPageDirty,
    isEqual: isTargetsConfigEqual,
  });

  // 原子同步服务端快照至 state、editBase、localDraft（以及可选清 loading），消除跨帧空态闪烁
  const syncAllFromServer = useCallback(
    (next: TargetsStateResponse, options?: { clearLoading?: boolean }) => {
      const cfg = extractConfig(next);
      setState(next);
      setEditBase(cfg);
      setLocalDraft(toDraftSnapshot(next.targets, next.groups));
      setSaveError('');
      setLoadError('');
      setLoadErrorCopyText('');
      setStaleError('');
      setStaleErrorCopyText('');
      if (options?.clearLoading) {
        setLoading(false);
      }
    },
    [],
  );

  // 统一 Effect：用户撤销本地修改使 isPageDirty 归零时，自动将 editBase/localDraft 追平至最新远端 baseline。
  // 必须确认 synced.baseline 已收敛至 remoteCfg，避免首屏加载或保存/重载原子更新同帧内被旧 baseline 覆写。
  useEffect(() => {
    if (!state) return;
    if (
      !isPageDirty &&
      isTargetsConfigEqual(synced.baseline, remoteCfg) &&
      (!isTargetsConfigEqual(editBase, synced.baseline) ||
        !isTargetsConfigEqual(synced.draft, synced.baseline) ||
        editBase.generation !== remoteCfg.generation)
    ) {
      synced.acceptRemote();
      setEditBase({ ...synced.baseline, generation: remoteCfg.generation });
      setLocalDraft(toDraftSnapshot(synced.baseline.targets, synced.baseline.groups));
    }
  }, [state, isPageDirty, remoteCfg, editBase, synced.baseline, synced.draft, synced.acceptRemote]);

  const loadTargets = useCallback(
    async (options?: { silent?: boolean; signal?: AbortSignal }) => {
      const silent = Boolean(options?.silent);
      const signal = options?.signal;
      const seq = ++reqSeqRef.current;
      const epoch = mutationEpochRef.current;

      if (!silent) {
        setLoadError('');
        setLoadErrorCopyText('');
      }
      try {
        const next = await api.getTargets(signal);
        if (signal?.aborted || !mountedRef.current) return;
        if (seq !== reqSeqRef.current || epoch !== mutationEpochRef.current) return;

        if (!isPageDirtyRef.current) {
          syncAllFromServer(next, { clearLoading: true });
        } else {
          // 脏态被动/静默回拉仅更新 state（实时状态与 remoteCfg），绝不覆盖 editBase/localDraft
          setState(next);
          setStaleError('');
          setStaleErrorCopyText('');
          setLoading(false);
        }
      } catch (err) {
        if (signal?.aborted || !mountedRef.current) return;
        if (seq !== reqSeqRef.current || epoch !== mutationEpochRef.current) return;
        const msg = extractErrorMessage(err);
        const copyText = buildErrorCopyText(err, 'targets.load');
        if (silent) {
          setStaleError(msg);
          setStaleErrorCopyText(copyText);
        } else {
          setLoadError(msg);
          setLoadErrorCopyText(copyText);
          setLoading(false);
          toast({
            title: msg,
            tone: 'danger',
            copyText,
            copyLabel: t('common.copy_details', 'Copy details'),
            copiedLabel: t('common.copied', 'Copied'),
            copyFailedLabel: t('common.copy_failed', 'Copy failed'),
          });
        }
      }
    },
    [syncAllFromServer, t, toast],
  );

  const retryLoad = useCallback(async () => {
    if (state) {
      await loadTargets({ silent: true });
      return;
    }
    setLoading(true);
    await loadTargets();
  }, [state, loadTargets]);

  // 等待应用 bootstrap 完成且后台在线后再拉取目标配置，避免初始化阶段
  // daemon.connected 从 false 变为 true 触发双次 GET /api/v1/targets 竞态。
  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    void loadTargets({ signal: controller.signal });
    return () => controller.abort();
  }, [appLoading, daemon.connected, loadTargets]);

  // 订阅工作台 generation/revision 变化，静默回拉目标配置（不置骨架 loading=true）
  const wbGeneration = workbench?.view?.generation;
  const wbRevision = workbench?.view?.revision;

  useEffect(() => {
    if (appLoading || !daemon.connected) {
      lastWbKeyRef.current = null;
      return;
    }
    if (wbGeneration === undefined || wbRevision === undefined) return;
    const wbKey = `${wbGeneration}:${wbRevision}`;
    if (lastWbKeyRef.current === null) {
      lastWbKeyRef.current = wbKey;
      return;
    }
    if (lastWbKeyRef.current === wbKey) return;
    lastWbKeyRef.current = wbKey;
    const controller = new AbortController();
    void loadTargets({ silent: true, signal: controller.signal });
    return () => controller.abort();
  }, [appLoading, daemon.connected, wbGeneration, wbRevision, loadTargets]);

  // 订阅桌面事件重同步信号，静默回拉最新状态
  useEffect(() => {
    return subscribeResync(() => {
      if (!daemonConnectedRef.current) return;
      void loadTargets({ silent: true });
    });
  }, [subscribeResync, loadTargets]);

  const handlePreviewUpdate = useCallback((pv: TargetPreviewView) => {
    setState((prev) => (prev ? { ...prev, preview: pv } : prev));
  }, []);

  const handlePreviewStartResponse = useCallback((next: TargetsStateResponse) => {
    // 发起预览仅应更新服务端运行态视图；保留独立 editBase/localDraft 不被意外覆盖
    setState(next);
  }, []);

  const {
    startingPreviewId,
    queryingPreview,
    pollHalted,
    pollError,
    pollErrorCopyText,
    handleStartPreview: startPreviewSession,
    handleQueryPreview,
  } = useTargetPreviewSession({
    daemonConnected: daemon.connected,
    preview: state?.preview,
    mountedRef,
    onPreviewUpdate: handlePreviewUpdate,
    onPreviewStartResponse: handlePreviewStartResponse,
    t,
    toast,
  });

  const displayNames = useMemo(() => {
    const map = new Map<DisplayID, string>();
    for (const d of state?.displays ?? []) {
      map.set(d.id, d.name || d.id);
    }
    return map;
  }, [state?.displays]);

  const targetNames = useMemo(() => {
    const map = new Map<TargetID, string>();
    for (const item of state?.targets ?? []) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [state?.targets]);

  const presetBySchemeId = useMemo(() => {
    const map = new Map<string, (typeof BUILT_IN_PORT_PRESETS)[number]>();
    for (const p of BUILT_IN_PORT_PRESETS) {
      map.set(p.schemeId, p);
    }
    return map;
  }, []);

  const schemeById = useMemo(() => {
    const map = new Map<string, InputScheme>();
    for (const sc of state?.input_schemes ?? []) {
      map.set(sc.id, sc);
    }
    return map;
  }, [state?.input_schemes]);

  // 逐目标计算 5 秒安全预览禁用原因（显式英文 fallback，遵循 K05/I02）
  const previewBlockedReasons = useMemo(() => {
    const map = new Map<string, string>();
    const preview = state?.preview;

    for (const target of localDraft.targets) {
      let reason = '';
      if (isPageDirty || !target.id) {
        reason = t('targets.preview_save_first', 'Save draft before previewing');
      } else if (preview?.unknown) {
        reason = t(
          'targets.preview_blocked_unknown',
          'Previous preview status is unknown; query status before starting a new preview',
        );
      } else if (preview?.active || preview?.pending) {
        reason = t('targets.preview_blocked_active', 'A preview session is already in progress');
      } else if (startingPreviewId !== null) {
        reason = t('targets.preview_blocked_starting', 'Starting preview session…');
      } else if (target.inputs.length === 0) {
        reason = t(
          'targets.preview_blocked_no_inputs',
          'Map at least one display input before previewing',
        );
      } else {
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
          reason = t(
            'targets.preview_blocked_lg_alt',
            '5s preview is not available for LG native input schemes',
          );
        } else if (!hasPreviewableVcpScheme) {
          reason = t('targets.preview_blocked_no_vcp', 'No previewable VCP input scheme is mapped');
        }
      }

      if (reason) {
        map.set(target._localKey, reason);
      }
    }

    return map;
  }, [
    localDraft.targets,
    isPageDirty,
    state?.preview,
    startingPreviewId,
    schemeById,
    presetBySchemeId,
    t,
  ]);

  const handleStartPreview = useCallback(
    async (targetId: TargetID) => {
      const target = localDraft.targets.find((item) => item.id === targetId);
      if (!target || previewBlockedReasons.has(target._localKey)) {
        return;
      }
      await startPreviewSession(targetId);
    },
    [localDraft.targets, previewBlockedReasons, startPreviewSession],
  );

  // 每个单元格下拉列表都同时提供：未映射、所有已有输入方案、以及 5 个内置常用输入口快速预设
  const schemeOptions = useMemo<SelectOption[]>(() => {
    const opts: SelectOption[] = [
      {
        value: '',
        label: t('targets.ui.unmapped_full', 'Unmapped (Skip)'),
      },
    ];
    const existingIds = new Set<string>();
    for (const scheme of state?.input_schemes ?? []) {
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
  }, [state?.input_schemes, t]);

  const handleReload = useCallback(async () => {
    setReloading(true);
    const epoch = ++mutationEpochRef.current;
    try {
      const next = await api.reloadTargets();
      if (!mountedRef.current || epoch !== mutationEpochRef.current) return;
      syncAllFromServer(next, { clearLoading: true });
      toast({
        title: t(
          'targets.notice.reloaded',
          'Backend configuration reloaded. Unsaved draft changes were discarded.',
        ),
        tone: 'info',
        duration: 2400,
      });
    } catch (err) {
      if (!mountedRef.current) return;
      toast({
        title: extractErrorMessage(err),
        tone: 'danger',
        copyText: buildErrorCopyText(err, 'targets.reload'),
        copyLabel: t('common.copy_details', 'Copy details'),
        copiedLabel: t('common.copied', 'Copied'),
        copyFailedLabel: t('common.copy_failed', 'Copy failed'),
      });
    } finally {
      if (mountedRef.current) setReloading(false);
    }
  }, [syncAllFromServer, t, toast]);

  const handleAddTarget = useCallback(
    (rawName: string) => {
      setLocalDraft((prev) => {
        const name =
          rawName.trim() ||
          `${t('targets.new_target_prefix', 'Computer')} ${prev.targets.length + 1}`;
        const localKey = `local-target-${localSeqRef.current++}`;
        return {
          ...prev,
          targets: [
            ...prev.targets,
            {
              id: '',
              name: name.slice(0, MAX_TARGET_NAME_LENGTH),
              inputs: [],
              _localKey: localKey,
            },
          ],
        };
      });
      setSaveError('');
    },
    [t],
  );

  const handleUpdateTargetName = useCallback((index: number, nextName: string) => {
    setLocalDraft((prev) => ({
      ...prev,
      targets: prev.targets.map((item, idx) =>
        idx === index ? { ...item, name: nextName } : item,
      ),
    }));
    setSaveError('');
  }, []);

  const handleTargetInputChange = useCallback(
    (targetIndex: number, displayId: DisplayID, schemeId: string) => {
      setLocalDraft((prev) => ({
        ...prev,
        targets: prev.targets.map((item, idx) => {
          if (idx !== targetIndex) return item;
          const filtered: TargetInput[] = item.inputs.filter(
            (inItem) => inItem.display_id !== displayId,
          );
          const nextInputs: TargetInput[] = schemeId
            ? [...filtered, { display_id: displayId, scheme_id: schemeId }]
            : filtered;
          return { ...item, inputs: nextInputs };
        }),
      }));
      setSaveError('');
    },
    [],
  );

  const handleAddGroup = useCallback(
    (rawName: string) => {
      setLocalDraft((prev) => {
        const name =
          rawName.trim() ||
          `${t('targets.new_group', 'New display group')} ${prev.groups.length + 1}`;
        const localKey = `local-group-${localSeqRef.current++}`;
        return {
          ...prev,
          groups: [
            ...prev.groups,
            {
              id: '',
              name: name.slice(0, MAX_TARGET_NAME_LENGTH),
              display_ids: [],
              _localKey: localKey,
            },
          ],
        };
      });
      setSaveError('');
    },
    [t],
  );

  const handleUpdateGroupName = useCallback((index: number, nextName: string) => {
    setLocalDraft((prev) => ({
      ...prev,
      groups: prev.groups.map((item, idx) => (idx === index ? { ...item, name: nextName } : item)),
    }));
    setSaveError('');
  }, []);

  const handleToggleGroupMember = useCallback((groupIndex: number, displayId: DisplayID) => {
    setLocalDraft((prev) => ({
      ...prev,
      groups: prev.groups.map((group, idx) => {
        if (idx !== groupIndex) return group;
        const exists = group.display_ids.includes(displayId);
        const nextIds = exists
          ? group.display_ids.filter((id) => id !== displayId)
          : [...group.display_ids, displayId];
        return { ...group, display_ids: nextIds };
      }),
    }));
    setSaveError('');
  }, []);

  const handleDiscardDraft = useCallback(() => {
    const latest = synced.baseline;
    setEditBase({ ...latest, generation: state?.generation ?? latest.generation });
    setLocalDraft(toDraftSnapshot(latest.targets, latest.groups));
    synced.acceptRemote();
    setSaveError('');
  }, [synced, state?.generation]);

  // 显式点击「保留草稿」后才将 editBase.generation 推进至最新 state.generation，并同步推进 synced.draft
  const handleKeepDraft = useCallback(() => {
    if (state) {
      setEditBase((prev) => ({ ...prev, generation: state.generation }));
    }
    synced.acceptRemote();
  }, [state, synced.acceptRemote]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!state) return false;
    setSaveError('');

    const validDisplayIds = new Set(state.displays.map((d) => d.id));
    const existingSchemeIds = new Set((state.input_schemes ?? []).map((sc) => sc.id));
    const autoSchemesMap = new Map<string, InputScheme>();

    // 提交前按当前有效 displays / schemes / presets 裁剪悬空引用，并对 display_id 去重
    const cleanTargets: Target[] = localDraft.targets.map((item) => {
      const seenDisplayIds = new Set<DisplayID>();
      const validInputs: TargetInput[] = [];
      for (const inp of item.inputs) {
        if (!validDisplayIds.has(inp.display_id)) continue;
        if (seenDisplayIds.has(inp.display_id)) continue;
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
      return {
        id: item.id,
        name: item.name.trim(),
        inputs: validInputs,
      };
    });

    const cleanGroups: Group[] = localDraft.groups.map((item) => {
      const seenIds = new Set<DisplayID>();
      const validIds: DisplayID[] = [];
      for (const dispId of item.display_ids) {
        if (!validDisplayIds.has(dispId) || seenIds.has(dispId)) continue;
        seenIds.add(dispId);
        validIds.push(dispId);
      }
      return {
        id: item.id,
        name: item.name.trim(),
        display_ids: validIds,
      };
    });

    // 前置校验目标名：非空、长度 <= MAX_TARGET_NAME_LENGTH、唯一（忽略大小写）
    const targetNamesSeen = new Set<string>();
    for (const target of cleanTargets) {
      if (!target.name) {
        const msg = t('targets.validation.target_name_empty', 'Computer name cannot be empty');
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
      if (target.name.length > MAX_TARGET_NAME_LENGTH) {
        const msg = t(
          'targets.validation.target_name_too_long',
          { max: MAX_TARGET_NAME_LENGTH },
          'Computer name must be {max} characters or fewer',
        );
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
      const normKey = target.name.toLowerCase();
      if (targetNamesSeen.has(normKey)) {
        const msg = t(
          'targets.validation.target_name_duplicate',
          { name: target.name },
          'Duplicate computer name: {name}',
        );
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
      targetNamesSeen.add(normKey);
    }

    // 前置校验屏组名与成员：非空、长度 <= MAX_TARGET_NAME_LENGTH、唯一、至少 1 台显示器
    const groupNamesSeen = new Set<string>();
    for (const group of cleanGroups) {
      if (!group.name) {
        const msg = t('targets.validation.group_name_empty', 'Group name cannot be empty');
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
      if (group.name.length > MAX_TARGET_NAME_LENGTH) {
        const msg = t(
          'targets.validation.group_name_too_long',
          { max: MAX_TARGET_NAME_LENGTH },
          'Group name must be {max} characters or fewer',
        );
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
      const normKey = group.name.toLowerCase();
      if (groupNamesSeen.has(normKey)) {
        const msg = t(
          'targets.validation.group_name_duplicate',
          { name: group.name },
          'Duplicate group name: {name}',
        );
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
      groupNamesSeen.add(normKey);
      if (group.display_ids.length === 0) {
        const msg = t(
          'targets.validation.group_empty_members',
          { name: group.name },
          'Group "{name}" must include at least one display',
        );
        setSaveError(msg);
        toast({ title: msg, tone: 'danger' });
        return false;
      }
    }

    const autoSchemes = Array.from(autoSchemesMap.values());
    const epoch = ++mutationEpochRef.current;

    setSaving(true);
    try {
      const next = await api.saveTargets({
        generation: editBase.generation || undefined,
        targets: cleanTargets,
        groups: cleanGroups,
        auto_schemes: autoSchemes.length > 0 ? autoSchemes : undefined,
      });
      if (mountedRef.current && epoch === mutationEpochRef.current) {
        syncAllFromServer(next);
        toast({
          title: t('targets.notice.saved_applied', 'Targets and port mappings saved and applied'),
          tone: 'success',
          duration: 2800,
        });
      }
      // 免 mountedRef 刷新工作台快照（覆盖 Save & Leave 卸载后跨页同步），带掉线世代与同代际离线保护
      const capturedOfflineEpoch = offlineEpochRef.current;
      void api
        .getWorkbench()
        .then((wb) => {
          if (!wb?.view) return;
          if (offlineEpochRef.current !== capturedOfflineEpoch) return;
          setWorkbench((prev) => {
            if (
              prev?.view &&
              (isWorkbenchViewStale(wb.view, prev.view) ||
                (!prev.view.connected &&
                  wb.view.connected &&
                  !isWorkbenchViewStale(prev.view, wb.view)))
            ) {
              return prev;
            }
            return wb;
          });
        })
        .catch(() => {});
      return true;
    } catch (err) {
      const isConflict = isGenerationConflict(err);
      const msg = isConflict
        ? t(
            'targets.notice.generation_conflict',
            'Configuration was updated elsewhere. Review the latest changes and save again.',
          )
        : extractErrorMessage(err);
      const copyText = buildErrorCopyText(err, 'targets.save');
      if (mountedRef.current) {
        setSaveError(msg);
      }
      toast({
        title: msg,
        tone: 'danger',
        copyText,
        copyLabel: t('common.copy_details', 'Copy details'),
        copiedLabel: t('common.copied', 'Copied'),
        copyFailedLabel: t('common.copy_failed', 'Copy failed'),
      });
      // 409 代际冲突保留本地草稿并静默拉取最新基线唤起 RemoteUpdateBanner
      if (isConflict && mountedRef.current) {
        void loadTargets({ silent: true });
      }
      return false;
    } finally {
      if (mountedRef.current) setSaving(false);
    }
  }, [
    state,
    editBase.generation,
    localDraft,
    presetBySchemeId,
    syncAllFromServer,
    setWorkbench,
    loadTargets,
    t,
    toast,
  ]);

  const handleConfirmDelete = useCallback(() => {
    if (!confirmAction) return;
    if (confirmAction.kind === 'delete-target') {
      setLocalDraft((prev) => ({
        ...prev,
        targets: prev.targets.filter((_, idx) => idx !== confirmAction.targetIndex),
      }));
    } else if (confirmAction.kind === 'delete-group') {
      setLocalDraft((prev) => ({
        ...prev,
        groups: prev.groups.filter((_, idx) => idx !== confirmAction.groupIndex),
      }));
    }
    setSaveError('');
    setConfirmAction(null);
  }, [confirmAction]);

  const connected = daemon.connected && (state ? state.connected : true);

  return {
    daemon,
    navigate,
    t,
    toast,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    loadErrorCopyText,
    staleError,
    staleErrorCopyText,
    retryLoad,
    saving,
    reloading,
    saveError,
    startingPreviewId,
    queryingPreview,
    pollHalted,
    pollError,
    pollErrorCopyText,
    confirmAction,
    setConfirmAction,
    draftTargets: localDraft.targets,
    draftGroups: localDraft.groups,
    dirty: isPageDirty,
    remoteUpdated: synced.remoteUpdated,
    handleKeepDraft,
    dismissRemoteUpdate: synced.dismissRemoteUpdate,
    displayNames,
    targetNames,
    schemeOptions,
    previewBlockedReasons,
    connected,
    handleReload,
    handleAddTarget,
    handleUpdateTargetName,
    handleTargetInputChange,
    handleAddGroup,
    handleUpdateGroupName,
    handleToggleGroupMember,
    handleDiscardDraft,
    handleSaveOneClick,
    handleStartPreview,
    handleQueryPreview,
    handleConfirmDelete,
  };
}
