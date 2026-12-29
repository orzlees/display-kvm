import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../../components/ui';
import { useI18n, useNavigation, useToastActions } from '../../../context/AppContext';
import { ApiError, api, isConflictError } from '../../../lib/api';
import type { ScheduleItem, SchedulesStateResponse } from '../../../types/api';
import { detectLocalTimezone, listTimezones } from '../timezones';
import {
  buildScheduleFromForm,
  createEmptyScheduleForm,
  type ScheduleFormErrorField,
  type ScheduleFormState,
  scheduleToForm,
  serializeScheduleFormSemantics,
} from './formModel';

export interface UseSchedulesTabStateOptions {
  reloadToken?: number;
  onDirtyChange?: (dirty: boolean) => void;
  onRemoteConflict?: () => void;
}

export function useSchedulesTabState(
  state: SchedulesStateResponse,
  onStateChange: ((next: SchedulesStateResponse) => void) | undefined,
  onRefresh: () => Promise<void>,
  options: UseSchedulesTabStateOptions = {},
) {
  const { reloadToken = 0, onDirtyChange, onRemoteConflict } = options;
  const { t, locale } = useI18n();
  const { toast } = useToastActions();
  const { requestGuardedAction } = useNavigation();

  const [form, setForm] = useState<ScheduleFormState | null>(null);
  const initialFormSnapshotRef = useRef<string>('');
  const [formError, setFormError] = useState('');
  const [errorField, setErrorField] = useState<ScheduleFormErrorField | null>(null);
  const [previewNext, setPreviewNext] = useState<string>('');
  const [previewLoading, setPreviewLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<ScheduleItem | null>(null);

  const mountedRef = useRef(true);
  const previewSeqRef = useRef(0);
  const prevReloadTokenRef = useRef(reloadToken);
  const formRef = useRef<ScheduleFormState | null>(form);
  formRef.current = form;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      previewSeqRef.current += 1;
    };
  }, []);

  const formDirty = useMemo(() => {
    if (!form) return false;
    return serializeScheduleFormSemantics(form) !== initialFormSnapshotRef.current;
  }, [form]);

  useEffect(() => {
    onDirtyChange?.(formDirty);
  }, [formDirty, onDirtyChange]);

  useEffect(() => {
    return () => {
      onDirtyChange?.(false);
    };
  }, [onDirtyChange]);

  // 远端变更点击“重新加载最新”时，同步重置子表单；若正编辑项已被远端删除则关闭面板
  useEffect(() => {
    if (reloadToken === prevReloadTokenRef.current) return;
    prevReloadTokenRef.current = reloadToken;
    const current = formRef.current;
    if (!current) return;
    previewSeqRef.current += 1;
    setPreviewLoading(false);
    setFormError('');
    setErrorField(null);
    if (current.isNew) {
      setForm(null);
      setPreviewNext('');
      initialFormSnapshotRef.current = '';
      return;
    }
    const latest = state.schedules.find((item) => item.id === current.id);
    if (!latest) {
      setForm(null);
      setPreviewNext('');
      initialFormSnapshotRef.current = '';
      return;
    }
    const status = state.statuses.find((s) => s.schedule.id === latest.id);
    const resetForm = scheduleToForm(latest, state);
    initialFormSnapshotRef.current = serializeScheduleFormSemantics(resetForm);
    setPreviewNext(status?.next_trigger ?? '');
    setForm(resetForm);
  }, [reloadToken, state]);

  const statusById = useMemo(() => {
    const map = new Map<string, (typeof state.statuses)[number]>();
    for (const st of state.statuses) {
      map.set(st.schedule.id, st);
    }
    return map;
  }, [state.statuses]);

  const timezoneOptions: SelectOption[] = useMemo(() => {
    const zones = listTimezones([form?.timezone, state.local_timezone, detectLocalTimezone('UTC')]);
    return zones.map((tz) => ({ value: tz, label: tz }));
  }, [form?.timezone, state.local_timezone]);

  const targetOptions: SelectOption[] = useMemo(
    () => state.targets.map((item) => ({ value: item.id, label: item.name || item.id })),
    [state.targets],
  );

  const groupOptions: SelectOption[] = useMemo(
    () => state.groups.map((item) => ({ value: item.id, label: item.name || item.id })),
    [state.groups],
  );

  const applyUpdated = useCallback(
    async (updated: SchedulesStateResponse) => {
      if (onStateChange) {
        onStateChange(updated);
      } else {
        await onRefresh();
      }
    },
    [onStateChange, onRefresh],
  );

  const buildNextSchedules = useCallback(
    (
      draft: ScheduleFormState,
    ): {
      schedules?: ScheduleItem[];
      item?: ScheduleItem;
      error?: string;
      errorField?: ScheduleFormErrorField;
    } => {
      const built = buildScheduleFromForm(draft, t);
      if (built.error || !built.item) {
        return { error: built.error, errorField: built.errorField };
      }
      const item = built.item;
      if (draft.isNew) {
        if (state.schedules.some((existing) => existing.id === item.id)) {
          return {
            error: t('automation.duplicate_schedule_id', 'A schedule with this ID already exists.'),
            errorField: 'id',
          };
        }
        return { schedules: [...state.schedules, item], item };
      }
      // 外部删项防 .map 假成功：保存前校验目标 ID 仍存在于当前服务端列表
      if (!state.schedules.some((existing) => existing.id === item.id)) {
        return {
          error: t(
            'schedules.error.not_found_remote',
            'This schedule no longer exists on the server. Reload the list before saving.',
          ),
          errorField: 'id',
        };
      }
      return {
        schedules: state.schedules.map((existing) => (existing.id === item.id ? item : existing)),
        item,
      };
    },
    [state.schedules, t],
  );

  const handleCreateNew = useCallback(() => {
    const open = () => {
      previewSeqRef.current += 1;
      setPreviewLoading(false);
      setFormError('');
      setErrorField(null);
      setPreviewNext('');
      const nextForm = createEmptyScheduleForm(state);
      initialFormSnapshotRef.current = serializeScheduleFormSemantics(nextForm);
      setForm(nextForm);
    };
    if (formDirty) {
      requestGuardedAction(open);
    } else {
      open();
    }
  }, [state, formDirty, requestGuardedAction]);

  const handleEditSchedule = useCallback(
    (item: ScheduleItem) => {
      if (form && !form.isNew && form.id === item.id) return;
      const open = () => {
        previewSeqRef.current += 1;
        setPreviewLoading(false);
        const status = statusById.get(item.id);
        setFormError('');
        setErrorField(null);
        setPreviewNext(status?.next_trigger ?? '');
        const nextForm = scheduleToForm(item, state);
        initialFormSnapshotRef.current = serializeScheduleFormSemantics(nextForm);
        setForm(nextForm);
      };
      if (formDirty) {
        requestGuardedAction(open);
      } else {
        open();
      }
    },
    [form, formDirty, requestGuardedAction, statusById, state],
  );

  const handleDiscardForm = useCallback(() => {
    previewSeqRef.current += 1;
    setPreviewLoading(false);
    setForm(null);
    setFormError('');
    setErrorField(null);
    setPreviewNext('');
    initialFormSnapshotRef.current = '';
  }, []);

  const handleUseLocalTimezone = useCallback(() => {
    const localTz = detectLocalTimezone(state.local_timezone || 'UTC');
    setForm((prev) => (prev ? { ...prev, timezone: localTz } : prev));
  }, [state.local_timezone]);

  // previewSchedule 为无 signal POST，仅使用单调 reqSeqRef + mountedRef 丢弃乱序与卸载后响应
  const handlePreviewNext = useCallback(async () => {
    const current = formRef.current;
    if (!current) return;
    setFormError('');
    setErrorField(null);
    const seq = previewSeqRef.current + 1;
    previewSeqRef.current = seq;
    setPreviewLoading(true);
    try {
      const resp = await api.previewSchedule({ time: current.time, timezone: current.timezone });
      if (!mountedRef.current || seq !== previewSeqRef.current) return;
      setPreviewNext(resp.next_trigger);
    } catch (err) {
      if (!mountedRef.current || seq !== previewSeqRef.current) return;
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
    } finally {
      if (mountedRef.current && seq === previewSeqRef.current) {
        setPreviewLoading(false);
      }
    }
  }, []);

  const handleValidate = useCallback(async () => {
    if (!form) return;
    setFormError('');
    setErrorField(null);
    const next = buildNextSchedules(form);
    if (next.error || !next.schedules) {
      setFormError(next.error || 'Invalid schedule');
      setErrorField(next.errorField ?? null);
      return;
    }
    setBusy(true);
    try {
      await api.validateSchedules({ generation: state.generation, schedules: next.schedules });
      toast({
        title: t('targets.notice.valid', 'Configuration is valid and has not been saved.'),
        tone: 'success',
      });
    } catch (err) {
      if (isConflictError(err)) onRemoteConflict?.();
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setBusy(false);
    }
  }, [form, buildNextSchedules, state.generation, toast, t, onRemoteConflict]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!form) return true;
    setFormError('');
    setErrorField(null);
    const next = buildNextSchedules(form);
    if (next.error || !next.schedules || !next.item) {
      setFormError(next.error || 'Invalid schedule');
      setErrorField(next.errorField ?? null);
      return false;
    }
    setBusy(true);
    try {
      const updated = await api.saveSchedules({
        generation: state.generation,
        schedules: next.schedules,
      });
      await applyUpdated(updated);
      previewSeqRef.current += 1;
      setPreviewLoading(false);
      setForm(null);
      setErrorField(null);
      initialFormSnapshotRef.current = '';
      toast({
        title: t('schedules.notice.saved_applied', 'Schedules saved and applied'),
        tone: 'success',
      });
      return true;
    } catch (err) {
      if (isConflictError(err)) onRemoteConflict?.();
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
      toast({ title: msg, tone: 'danger' });
      return false;
    } finally {
      setBusy(false);
    }
  }, [form, buildNextSchedules, state.generation, applyUpdated, toast, t, onRemoteConflict]);

  const handleToggleSchedule = useCallback(
    async (item: ScheduleItem, enabled: boolean) => {
      if (!state.writable) return;
      if (!state.schedules.some((existing) => existing.id === item.id)) {
        toast({
          title: t(
            'schedules.error.not_found_remote',
            'This schedule no longer exists on the server. Reload the list before saving.',
          ),
          tone: 'danger',
        });
        return;
      }
      setBusy(true);
      try {
        const nextSchedules = state.schedules.map((existing) =>
          existing.id === item.id ? { ...existing, enabled } : existing,
        );
        const updated = await api.saveSchedules({
          generation: state.generation,
          schedules: nextSchedules,
        });
        await applyUpdated(updated);
        // 同步打开态编辑器中的 enabled 与基准快照，避免产生假脏状态
        setForm((prev) => {
          if (!prev || prev.isNew || prev.id !== item.id) return prev;
          try {
            const parsed = JSON.parse(initialFormSnapshotRef.current) as Record<string, unknown>;
            parsed.enabled = enabled;
            initialFormSnapshotRef.current = JSON.stringify(parsed);
          } catch {
            // ignore snapshot parse fallback
          }
          return { ...prev, enabled };
        });
        toast({
          title: t('schedules.notice.saved_applied', 'Schedules saved and applied'),
          tone: 'success',
          duration: 2200,
        });
      } catch (err) {
        if (isConflictError(err)) onRemoteConflict?.();
        toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
      } finally {
        setBusy(false);
      }
    },
    [state.writable, state.schedules, state.generation, applyUpdated, toast, t, onRemoteConflict],
  );

  const handleConfirmDelete = useCallback(async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      const deletedId = deleteTarget.id;
      const remaining = state.schedules.filter((existing) => existing.id !== deletedId);
      const updated = await api.saveSchedules({
        generation: state.generation,
        schedules: remaining,
      });
      setDeleteTarget(null);
      if (form && !form.isNew && form.id === deletedId) {
        previewSeqRef.current += 1;
        setPreviewLoading(false);
        setForm(null);
        setErrorField(null);
        setPreviewNext('');
        initialFormSnapshotRef.current = '';
      }
      await applyUpdated(updated);
      toast({ title: t('schedules.notice.deleted', 'Schedule deleted'), tone: 'success' });
    } catch (err) {
      if (isConflictError(err)) onRemoteConflict?.();
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setBusy(false);
    }
  }, [
    deleteTarget,
    state.schedules,
    state.generation,
    form,
    applyUpdated,
    toast,
    t,
    onRemoteConflict,
  ]);

  const toggleDisplay = useCallback((displayId: string) => {
    setForm((prev) => {
      if (!prev) return prev;
      const exists = prev.displayIds.includes(displayId);
      return {
        ...prev,
        displayIds: exists
          ? prev.displayIds.filter((id) => id !== displayId)
          : [...prev.displayIds, displayId],
      };
    });
  }, []);

  return {
    t,
    locale,
    form,
    setForm,
    formDirty,
    formError,
    errorField,
    setErrorField,
    previewNext,
    previewLoading,
    busy,
    deleteTarget,
    setDeleteTarget,
    statusById,
    timezoneOptions,
    targetOptions,
    groupOptions,
    handleCreateNew,
    handleEditSchedule,
    handleDiscardForm,
    handleUseLocalTimezone,
    handlePreviewNext,
    handleValidate,
    handleSaveOneClick,
    handleToggleSchedule,
    handleConfirmDelete,
    toggleDisplay,
  };
}
