import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { BadgeTone, SelectOption } from '../../components/ui';
import { useDaemon, useI18n, useToastActions } from '../../context/AppContext';
import { useSyncedBaseline } from '../../hooks/useSyncedBaseline';
import { ApiError, api } from '../../lib/api';
import type {
  HotkeyBinding,
  HotkeyStatus,
  HotkeyStatusState,
  HotkeysResponse,
  SwitchRequest,
} from '../../types/api';
import { extractErrorPresentation } from '../core/format';
import { captureKeyboardEvent } from '../ops/hotkeyFormat';

export type ScopeMode = 'all' | 'group' | 'displays';

// 常量化空数组引用，避免 useSyncedBaseline 在无数据时因新数组引用重复触发比较
const EMPTY_BINDINGS: HotkeyBinding[] = [];

export function getScopeMode(action: SwitchRequest): ScopeMode {
  if (action.group_id) return 'group';
  if (action.display_ids && action.display_ids.length > 0) return 'displays';
  return 'all';
}

function deriveScopeMap(bindings: HotkeyBinding[]): Record<string, ScopeMode> {
  const map: Record<string, ScopeMode> = {};
  for (const binding of bindings) {
    map[binding.id] = getScopeMode(binding.action);
  }
  return map;
}

function isScopeEqual(a: Record<string, ScopeMode>, b: Record<string, ScopeMode>): boolean {
  const aKeys = Object.keys(a);
  const bKeys = Object.keys(b);
  if (aKeys.length !== bKeys.length) return false;
  for (const key of aKeys) {
    if (a[key] !== b[key]) return false;
  }
  return true;
}

function isBindingEqual(a: HotkeyBinding, b: HotkeyBinding): boolean {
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

function isBindingsEqual(a: HotkeyBinding[], b: HotkeyBinding[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (!isBindingEqual(a[i], b[i])) return false;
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

function nextBindingId(bindings: HotkeyBinding[]): string {
  const used = new Set(bindings.map((b) => b.id));
  for (let i = 1; i < 1000; i++) {
    const candidate = `hotkey-${i}`;
    if (!used.has(candidate)) return candidate;
  }
  return `hotkey-${Date.now()}`;
}

export function useHotkeysState() {
  const {
    loading: daemonLoading,
    platform,
    daemon,
    workbench,
    hotkeys: liveStatuses,
    setHotkeys,
    subscribeResync,
  } = useDaemon();
  const { t } = useI18n();
  const { toast } = useToastActions();

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [loadErrorCopy, setLoadErrorCopy] = useState<string>('');
  const [saving, setSaving] = useState(false);
  const [data, setData] = useState<HotkeysResponse | null>(null);

  // 独立维护编辑基准 editBase 与 localDraft，消除远端 baseline 推进后撤销修改锁死脏态问题
  const [editBase, setEditBase] = useState<HotkeyBinding[]>(EMPTY_BINDINGS);
  const [localDraft, setLocalDraft] = useState<HotkeyBinding[]>(EMPTY_BINDINGS);
  // 显式维护作用域模式，避免 'displays' 模式下取消最后 1 屏时静默坍缩回 'all'
  const [scopeById, setScopeById] = useState<Record<string, ScopeMode>>({});

  const [recordingId, setRecordingId] = useState<string | null>(null);
  const [recordHint, setRecordHint] = useState<string>('');
  const [deleteTarget, setDeleteTarget] = useState<HotkeyBinding | null>(null);

  const isPageDirty = useMemo(() => {
    if (!isBindingsEqual(localDraft, editBase)) return true;
    if (!isScopeEqual(scopeById, deriveScopeMap(localDraft))) return true;
    return false;
  }, [localDraft, editBase, scopeById]);

  const remoteBindings = data?.bindings ?? EMPTY_BINDINGS;
  const synced = useSyncedBaseline({
    remote: remoteBindings,
    dirty: isPageDirty,
    isEqual: isBindingsEqual,
  });

  // 同步最新引用供异步回调、微任务排空器与卸载清理读取
  const mountedRef = useRef(true);
  const isPageDirtyRef = useRef(isPageDirty);
  isPageDirtyRef.current = isPageDirty;
  const dataRef = useRef(data);
  dataRef.current = data;
  const localDraftRef = useRef(localDraft);
  localDraftRef.current = localDraft;
  const recordingIdRef = useRef<string | null>(recordingId);
  recordingIdRef.current = recordingId;
  const daemonConnectedRef = useRef(daemon.connected);
  daemonConnectedRef.current = daemon.connected;
  const toastRef = useRef(toast);
  toastRef.current = toast;
  const tRef = useRef(t);
  tRef.current = t;
  const setHotkeysRef = useRef(setHotkeys);
  setHotkeysRef.current = setHotkeys;

  // pause/resume 微任务合并与脱离挂载排空状态机
  const desiredPausedRef = useRef(false);
  const pausedRef = useRef(false);
  const drainingRef = useRef(false);
  const convergeQueuedRef = useRef(false);

  // 请求序号与中止控制，防并发回拉乱序覆盖
  const reqSeqRef = useRef(0);
  const loadAbortRef = useRef<AbortController | null>(null);
  const hasLoadedRef = useRef(false);
  // 记录本页最近写入 DaemonContext.hotkeys 的引用，避免自身操作引发冗余回拉
  const lastAppliedStatusesRef = useRef<HotkeyStatus[] | null>(null);

  const applyBindingsSnapshot = useCallback((bindings: HotkeyBinding[]) => {
    localDraftRef.current = bindings;
    isPageDirtyRef.current = false;
    setEditBase(bindings);
    setLocalDraft(bindings);
    setScopeById(deriveScopeMap(bindings));
  }, []);

  const onConvergeError = useCallback((err: unknown, want: boolean) => {
    if (!mountedRef.current) return;
    const pres = extractErrorPresentation(
      err,
      want
        ? tRef.current('hotkeys.error.pause_failed', 'Failed to pause global hotkeys')
        : tRef.current('hotkeys.error.resume_failed', 'Failed to resume global hotkeys'),
      want ? 'hotkeys.pause' : 'hotkeys.resume',
    );
    toastRef.current({
      title: pres.message,
      tone: 'warning',
      copyText: pres.copyText,
    });
  }, []);

  const schedulePauseConverge = useCallback(() => {
    if (convergeQueuedRef.current || drainingRef.current) return;
    convergeQueuedRef.current = true;
    // 同帧 A 卡 onBlur + B 卡 onClick 经微任务合并，避免无意义的 resume/pause 往返
    queueMicrotask(() => {
      convergeQueuedRef.current = false;
      if (drainingRef.current) return;
      if (pausedRef.current === desiredPausedRef.current) return;

      drainingRef.current = true;
      void (async () => {
        try {
          while (pausedRef.current !== desiredPausedRef.current) {
            if (!daemonConnectedRef.current) {
              // 守护进程离线时直接本地复位并退出循环，避免发出必败的离线 resume 请求
              pausedRef.current = false;
              desiredPausedRef.current = false;
              if (mountedRef.current) {
                recordingIdRef.current = null;
                setRecordingId(null);
                setRecordHint('');
              }
              break;
            }

            const want = desiredPausedRef.current;
            try {
              if (want) {
                const resp = await api.pauseHotkeys();
                pausedRef.current = true;
                if (resp?.statuses) {
                  lastAppliedStatusesRef.current = resp.statuses;
                }
              } else {
                const resp = await api.resumeHotkeys();
                pausedRef.current = false;
                if (resp?.statuses) {
                  const nextStatuses = resp.statuses;
                  lastAppliedStatusesRef.current = nextStatuses;
                  setHotkeysRef.current(nextStatuses);
                  if (mountedRef.current) {
                    setData((prev) =>
                      prev ? { ...prev, statuses: nextStatuses, paused: false } : prev,
                    );
                  }
                }
              }
            } catch (err) {
              if (want) {
                desiredPausedRef.current = false;
                if (mountedRef.current) {
                  recordingIdRef.current = null;
                  setRecordingId(null);
                  setRecordHint('');
                }
              } else if (!daemonConnectedRef.current) {
                pausedRef.current = false;
              }
              onConvergeError(err, want);
              // 单轮失败即跳出，防止零延迟请求风暴
              break;
            }
          }
        } finally {
          drainingRef.current = false;
        }
      })();
    });
  }, [onConvergeError]);

  const loadHotkeys = useCallback(
    async (opts?: { silent?: boolean }) => {
      const silent = Boolean(opts?.silent);
      loadAbortRef.current?.abort();
      const controller = new AbortController();
      loadAbortRef.current = controller;
      const reqSeq = ++reqSeqRef.current;

      if (!silent) {
        setLoading(true);
        setLoadError('');
        setLoadErrorCopy('');
      }
      try {
        const resp = await api.getHotkeys(controller.signal);
        if (controller.signal.aborted || reqSeq !== reqSeqRef.current || !mountedRef.current) {
          return;
        }
        const nextBindings = resp.bindings ?? EMPTY_BINDINGS;
        const nextStatuses = resp.statuses ?? [];
        hasLoadedRef.current = true;
        lastAppliedStatusesRef.current = nextStatuses;
        setHotkeysRef.current(nextStatuses);
        setLoadError('');
        setLoadErrorCopy('');
        if (!isPageDirtyRef.current) {
          // 同一次批更新原子写入 data/editBase/localDraft/scopeById，消除首屏 1 帧空态闪烁
          setData(resp);
          applyBindingsSnapshot(nextBindings);
        } else {
          // 脏态仅刷新远端快照供 useSyncedBaseline 检测远端变更，不覆盖本地草稿
          setData(resp);
        }
      } catch (err) {
        if (controller.signal.aborted || reqSeq !== reqSeqRef.current || !mountedRef.current) {
          return;
        }
        if (err instanceof ApiError && err.code === 'canceled') {
          return;
        }
        const pres = extractErrorPresentation(
          err,
          tRef.current('common.error_load_failed', 'Failed to load data'),
          'hotkeys.load',
        );
        setLoadError(pres.message);
        setLoadErrorCopy(pres.copyText);
        toastRef.current({
          title: pres.message,
          tone: 'danger',
          copyText: pres.copyText,
        });
      } finally {
        if (loadAbortRef.current === controller) {
          loadAbortRef.current = null;
        }
        if (!silent && reqSeq === reqSeqRef.current && mountedRef.current) {
          setLoading(false);
        }
      }
    },
    [applyBindingsSnapshot],
  );

  // 首屏挂载加载
  useEffect(() => {
    void loadHotkeys();
  }, [loadHotkeys]);

  // 统一被动同步效应：待 useSyncedBaseline 将 baseline 追平至 remoteBindings 后，
  // 再处理干净态静默追平与脏态撤销归零自动追平最新远端及 scopeById，避免首帧旧 baseline 误清空快照
  useEffect(() => {
    if (
      !isPageDirty &&
      isBindingsEqual(synced.baseline, remoteBindings) &&
      (!isBindingsEqual(editBase, synced.baseline) ||
        !isBindingsEqual(synced.draft, synced.baseline))
    ) {
      synced.acceptRemote();
      applyBindingsSnapshot(synced.baseline);
    }
  }, [
    isPageDirty,
    remoteBindings,
    editBase,
    synced.baseline,
    synced.draft,
    synced.acceptRemote,
    applyBindingsSnapshot,
  ]);

  // 监听 daemon.connected：断连自动退出录制并复位状态机；重连后静默回拉
  const wasBootLoadingRef = useRef(daemonLoading);
  const prevDaemonConnectedRef = useRef(daemon.connected);
  useEffect(() => {
    const wasBootLoading = wasBootLoadingRef.current;
    wasBootLoadingRef.current = daemonLoading;
    const prevConnected = prevDaemonConnectedRef.current;
    prevDaemonConnectedRef.current = daemon.connected;
    daemonConnectedRef.current = daemon.connected;

    if (prevConnected && !daemon.connected) {
      recordingIdRef.current = null;
      setRecordingId(null);
      setRecordHint('');
      desiredPausedRef.current = false;
      schedulePauseConverge();
      return;
    }

    // 跳过首屏 bootstrap 落地时的 false -> true 翻转，避免启动重复拉取
    if (!wasBootLoading && !prevConnected && daemon.connected && hasLoadedRef.current) {
      void loadHotkeys({ silent: dataRef.current !== null });
    }
  }, [daemon.connected, daemonLoading, loadHotkeys, schedulePauseConverge]);

  // 订阅 workbench 代际/修订号变化执行静默回拉
  const wbGen = workbench?.view?.generation;
  const wbRev = workbench?.view?.revision;
  const prevWbKeyRef = useRef<string | null>(null);
  useEffect(() => {
    if (wbGen === undefined && wbRev === undefined) return;
    const nextKey = `${wbGen ?? ''}:${wbRev ?? ''}`;
    if (prevWbKeyRef.current === null) {
      prevWbKeyRef.current = nextKey;
      return;
    }
    if (nextKey === prevWbKeyRef.current) return;
    prevWbKeyRef.current = nextKey;
    if (!hasLoadedRef.current || !daemonConnectedRef.current) return;
    void loadHotkeys({ silent: true });
  }, [wbGen, wbRev, loadHotkeys]);

  // 订阅桌面端 resync 广播执行静默回拉
  useEffect(() => {
    return subscribeResync(() => {
      if (!daemonConnectedRef.current) return;
      void loadHotkeys({ silent: true });
    });
  }, [subscribeResync, loadHotkeys]);

  // 订阅外部 DaemonContext.hotkeys 引用变化，跳过自身写入及录制/排空期
  const prevDaemonHotkeysRef = useRef(liveStatuses);
  const prevHotkeysBootLoadingRef = useRef(daemonLoading);
  useEffect(() => {
    const prev = prevDaemonHotkeysRef.current;
    prevDaemonHotkeysRef.current = liveStatuses;
    const wasBootLoading = prevHotkeysBootLoadingRef.current;
    prevHotkeysBootLoadingRef.current = daemonLoading;
    if (wasBootLoading) return;
    if (!hasLoadedRef.current) return;
    if (liveStatuses === prev) return;
    if (liveStatuses === lastAppliedStatusesRef.current) return;
    if (drainingRef.current || recordingIdRef.current !== null) return;
    if (!daemonConnectedRef.current) return;
    void loadHotkeys({ silent: true });
  }, [liveStatuses, daemonLoading, loadHotkeys]);

  // 页面卸载兜底：无条件置 desiredPausedRef=false 并排空（在线态不看 mountedRef，确保在途 pause 落地后跟发 1 次 resume）
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      loadAbortRef.current?.abort();
      loadAbortRef.current = null;
      desiredPausedRef.current = false;
      schedulePauseConverge();
    };
  }, [schedulePauseConverge]);

  const enterRecording = useCallback(
    (id: string) => {
      setRecordHint('');
      recordingIdRef.current = id;
      setRecordingId(id);
      desiredPausedRef.current = true;
      schedulePauseConverge();
    },
    [schedulePauseConverge],
  );

  const exitRecording = useCallback(() => {
    recordingIdRef.current = null;
    setRecordingId(null);
    setRecordHint('');
    desiredPausedRef.current = false;
    schedulePauseConverge();
  }, [schedulePauseConverge]);

  const statusById = useMemo(() => {
    const map = new Map<string, HotkeyStatus>();
    for (const st of data?.statuses ?? []) {
      map.set(st.id, st);
    }
    for (const st of liveStatuses) {
      map.set(st.id, st);
    }
    return map;
  }, [data?.statuses, liveStatuses]);

  const targetOptions: SelectOption[] = useMemo(
    () => (data?.targets ?? []).map((item) => ({ value: item.id, label: item.name || item.id })),
    [data?.targets],
  );

  const groupOptions: SelectOption[] = useMemo(
    () => (data?.groups ?? []).map((item) => ({ value: item.id, label: item.name || item.id })),
    [data?.groups],
  );

  const updateBinding = useCallback(
    (id: string, updater: (binding: HotkeyBinding) => HotkeyBinding) => {
      isPageDirtyRef.current = true;
      setLocalDraft((prev) => prev.map((item) => (item.id === id ? updater(item) : item)));
    },
    [],
  );

  const handleAddBinding = useCallback(() => {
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
    const id = nextBindingId(localDraftRef.current);
    isPageDirtyRef.current = true;
    const nextBinding: HotkeyBinding = {
      id,
      enabled: true,
      accelerator: '',
      action,
    };
    localDraftRef.current = [...localDraftRef.current, nextBinding];
    setScopeById((prev) => ({ ...prev, [id]: initialScope }));
    setLocalDraft((prev) => [...prev, nextBinding]);
  }, [data?.targets, data?.groups, data?.displays]);

  const handleConfirmDelete = useCallback(() => {
    if (!deleteTarget) return;
    const targetId = deleteTarget.id;
    if (recordingIdRef.current === targetId) {
      exitRecording();
    }
    isPageDirtyRef.current = true;
    setLocalDraft((prev) => prev.filter((item) => item.id !== targetId));
    setScopeById((prev) => {
      if (!(targetId in prev)) return prev;
      const next = { ...prev };
      delete next[targetId];
      return next;
    });
    setDeleteTarget(null);
  }, [deleteTarget, exitRecording]);

  const handleRecorderKeyDown = useCallback(
    (ev: React.KeyboardEvent<HTMLButtonElement>, bindingId: string) => {
      if (recordingIdRef.current !== bindingId) return;
      ev.preventDefault();
      ev.stopPropagation();

      const captured = captureKeyboardEvent(ev.nativeEvent, platform);
      if (captured.kind === 'cancel') {
        exitRecording();
        return;
      }
      if (captured.kind === 'modifier_only') {
        return;
      }
      if (captured.kind === 'missing_modifier') {
        setRecordHint(
          t(
            'hotkeys.error.modifier_required',
            'Please include at least one modifier key (Cmd / Ctrl / Alt / Shift).',
          ),
        );
        return;
      }
      if (captured.kind === 'unsupported_key' || !captured.accelerator) {
        setRecordHint(
          t('hotkeys.error.unsupported_key', 'This key is not supported as a global shortcut.'),
        );
        return;
      }

      const accelerator = captured.accelerator;
      updateBinding(bindingId, (b) => ({ ...b, accelerator }));
      exitRecording();
    },
    [platform, exitRecording, t, updateBinding],
  );

  const handleScopeChange = useCallback(
    (bindingId: string, scope: ScopeMode) => {
      isPageDirtyRef.current = true;
      setScopeById((prev) => ({ ...prev, [bindingId]: scope }));
      updateBinding(bindingId, (b) => {
        const nextAction: SwitchRequest = { target_id: b.action.target_id };
        if (scope === 'group') {
          nextAction.group_id = data?.groups?.[0]?.id ?? '';
        } else if (scope === 'displays') {
          const first = data?.displays?.[0]?.id;
          nextAction.display_ids = first ? [first] : [];
        }
        return { ...b, action: nextAction };
      });
    },
    [updateBinding, data?.groups, data?.displays],
  );

  const toggleDisplayForBinding = useCallback(
    (bindingId: string, displayId: string) => {
      isPageDirtyRef.current = true;
      // 取消最后 1 屏时显式保持 'displays'，防止静默坍缩回 'all'
      setScopeById((prev) => ({ ...prev, [bindingId]: 'displays' }));
      updateBinding(bindingId, (b) => {
        const current = b.action.display_ids ?? [];
        const exists = current.includes(displayId);
        const nextIds = exists ? current.filter((id) => id !== displayId) : [...current, displayId];
        return {
          ...b,
          action: {
            target_id: b.action.target_id,
            display_ids: nextIds,
          },
        };
      });
    },
    [updateBinding],
  );

  const validateBindings = useCallback(
    (bindings: HotkeyBinding[], scopes: Record<string, ScopeMode>): string | null => {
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
    },
    [t],
  );

  const handleSave = useCallback(async (): Promise<boolean> => {
    const validationError = validateBindings(localDraft, scopeById);
    if (validationError) {
      toast({
        title: validationError,
        tone: 'danger',
      });
      return false;
    }

    if (recordingIdRef.current !== null) {
      exitRecording();
    }
    setSaving(true);
    try {
      const resp = await api.saveHotkeys(localDraft);
      const nextBindings = resp.bindings ?? EMPTY_BINDINGS;
      const nextStatuses = resp.statuses ?? [];
      lastAppliedStatusesRef.current = nextStatuses;
      setHotkeysRef.current(nextStatuses);
      setData(resp);
      applyBindingsSnapshot(nextBindings);
      synced.dismissRemoteUpdate();
      toast({
        title: t('hotkeys.saved', 'Global hotkeys saved and synced.'),
        tone: 'success',
      });
      return true;
    } catch (err) {
      const pres = extractErrorPresentation(
        err,
        t('hotkeys.error.save_failed', 'Failed to save hotkeys'),
        'hotkeys.save',
      );
      toast({
        title: pres.message,
        tone: 'danger',
        copyText: pres.copyText,
      });
      return false;
    } finally {
      setSaving(false);
    }
  }, [
    validateBindings,
    localDraft,
    scopeById,
    toast,
    exitRecording,
    applyBindingsSnapshot,
    synced,
    t,
  ]);

  const handleReloadRemote = useCallback(() => {
    if (recordingIdRef.current !== null || pausedRef.current || desiredPausedRef.current) {
      exitRecording();
    }
    const latest = synced.baseline;
    synced.acceptRemote();
    applyBindingsSnapshot(latest);
  }, [exitRecording, synced, applyBindingsSnapshot]);

  const handleKeepDraft = useCallback(() => {
    // HotkeysPage 实际渲染独立 localDraft：保留草稿时推进 synced 基线但不覆写 localDraft，避免远端回退 v2->v1 被吞掉
    synced.acceptRemote();
  }, [synced]);

  const handleDiscard = useCallback(() => {
    handleReloadRemote();
  }, [handleReloadRemote]);

  return {
    t,
    toast,
    loading,
    loadError,
    loadErrorCopy,
    saving,
    data,
    draft: localDraft,
    dirty: isPageDirty,
    scopeById,
    remoteUpdated: synced.remoteUpdated,
    handleReloadRemote,
    handleKeepDraft,
    handleDismissRemoteUpdate: synced.dismissRemoteUpdate,
    recordingId,
    recordHint,
    deleteTarget,
    setDeleteTarget,
    statusById,
    targetOptions,
    groupOptions,
    loadHotkeys,
    enterRecording,
    exitRecording,
    updateBinding,
    handleAddBinding,
    handleConfirmDelete,
    handleRecorderKeyDown,
    handleScopeChange,
    toggleDisplayForBinding,
    handleSave,
    handleDiscard,
  };
}
