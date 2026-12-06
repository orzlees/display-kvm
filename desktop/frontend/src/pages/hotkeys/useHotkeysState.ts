import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { BadgeTone, SelectOption } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type {
  HotkeyBinding,
  HotkeyStatus,
  HotkeyStatusState,
  HotkeysResponse,
  SwitchRequest,
} from '../../types/api';
import { captureKeyboardEvent } from '../ops/hotkeyFormat';

export type ScopeMode = 'all' | 'group' | 'displays';

export function getScopeMode(action: SwitchRequest): ScopeMode {
  if (action.group_id) return 'group';
  if (action.display_ids && action.display_ids.length > 0) return 'displays';
  return 'all';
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
  const { t, platform, hotkeys: liveStatuses, setHotkeys, toast } = useApp();

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [saving, setSaving] = useState(false);
  const [data, setData] = useState<HotkeysResponse | null>(null);
  const [draft, setDraft] = useState<HotkeyBinding[]>([]);
  const [dirty, setDirty] = useState(false);

  const [recordingId, setRecordingId] = useState<string | null>(null);
  const [recordHint, setRecordHint] = useState<string>('');
  const [deleteTarget, setDeleteTarget] = useState<HotkeyBinding | null>(null);

  // 跟踪是否已向后端发出 pause，确保退出录制与页面卸载时必定调用 resumeHotkeys 且不重复触发
  const pausedRef = useRef(false);

  const loadHotkeys = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const resp = await api.getHotkeys();
      setData(resp);
      setDraft(resp.bindings ?? []);
      setHotkeys(resp.statuses ?? []);
      setDirty(false);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setLoadError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setLoading(false);
    }
  }, [setHotkeys, toast]);

  useEffect(() => {
    void loadHotkeys();
  }, [loadHotkeys]);

  const pauseGlobalHotkeys = useCallback(async () => {
    if (pausedRef.current) return;
    pausedRef.current = true;
    try {
      await api.pauseHotkeys();
    } catch (err) {
      pausedRef.current = false;
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'warning' });
    }
  }, [toast]);

  const resumeGlobalHotkeys = useCallback(async () => {
    if (!pausedRef.current) return;
    pausedRef.current = false;
    try {
      const resp = await api.resumeHotkeys();
      if (resp.statuses) {
        const nextStatuses = resp.statuses;
        setHotkeys(nextStatuses);
        setData((prev) => (prev ? { ...prev, statuses: nextStatuses, paused: false } : prev));
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'warning' });
    }
  }, [setHotkeys, toast]);

  // 页面卸载兜底：若组件在录制中途被切换或销毁，强制恢复全局热键监听
  useEffect(() => {
    return () => {
      if (pausedRef.current) {
        pausedRef.current = false;
        void api.resumeHotkeys().catch(() => {});
      }
    };
  }, []);

  const enterRecording = useCallback(
    (id: string) => {
      setRecordHint('');
      setRecordingId(id);
      void pauseGlobalHotkeys();
    },
    [pauseGlobalHotkeys],
  );

  const exitRecording = useCallback(() => {
    setRecordingId(null);
    setRecordHint('');
    void resumeGlobalHotkeys();
  }, [resumeGlobalHotkeys]);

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
      setDraft((prev) => prev.map((item) => (item.id === id ? updater(item) : item)));
      setDirty(true);
    },
    [],
  );

  const handleAddBinding = useCallback(() => {
    const firstTarget = data?.targets?.[0]?.id ?? '';
    const firstGroup = data?.groups?.[0]?.id;
    const firstDisplay = data?.displays?.[0]?.id;
    const action: SwitchRequest = { target_id: firstTarget };
    if (firstGroup) {
      action.group_id = firstGroup;
    } else if (firstDisplay) {
      action.display_ids = [firstDisplay];
    }
    setDraft((prev) => [
      ...prev,
      {
        id: nextBindingId(prev),
        enabled: true,
        accelerator: '',
        action,
      },
    ]);
    setDirty(true);
  }, [data?.targets, data?.groups, data?.displays]);

  const handleConfirmDelete = useCallback(() => {
    if (!deleteTarget) return;
    if (recordingId === deleteTarget.id) {
      exitRecording();
    }
    setDraft((prev) => prev.filter((item) => item.id !== deleteTarget.id));
    setDeleteTarget(null);
    setDirty(true);
  }, [deleteTarget, recordingId, exitRecording]);

  const handleRecorderKeyDown = useCallback(
    (ev: React.KeyboardEvent<HTMLButtonElement>, bindingId: string) => {
      if (recordingId !== bindingId) return;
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
    [recordingId, platform, exitRecording, t, updateBinding],
  );

  const handleScopeChange = useCallback(
    (bindingId: string, scope: ScopeMode) => {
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

  const handleSave = useCallback(async (): Promise<boolean> => {
    if (recordingId) {
      exitRecording();
    }
    setSaving(true);
    try {
      const resp = await api.saveHotkeys(draft);
      setData(resp);
      setDraft(resp.bindings ?? []);
      setHotkeys(resp.statuses ?? []);
      setDirty(false);
      toast({
        title: t('hotkeys.saved', 'Global hotkeys saved and synced.'),
        tone: 'success',
      });
      return true;
    } catch (err) {
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
      return false;
    } finally {
      setSaving(false);
    }
  }, [recordingId, exitRecording, draft, setHotkeys, toast, t]);

  const handleDiscard = useCallback(() => {
    if (recordingId) {
      exitRecording();
    }
    setDraft(data?.bindings ?? []);
    setDirty(false);
  }, [recordingId, exitRecording, data?.bindings]);

  return {
    t,
    loading,
    loadError,
    saving,
    data,
    draft,
    dirty,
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
