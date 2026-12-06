import { useCallback, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../../components/ui';
import { useApp } from '../../../context/AppContext';
import { ApiError, api } from '../../../lib/api';
import type { ScheduleItem, SchedulesStateResponse } from '../../../types/api';
import { detectLocalTimezone, listTimezones } from '../timezones';
import {
  buildScheduleFromForm,
  createEmptyScheduleForm,
  type ScheduleFormState,
  scheduleToForm,
  type WeekdayKey,
} from './formModel';

export function useSchedulesTabState(
  state: SchedulesStateResponse,
  onStateChange: ((next: SchedulesStateResponse) => void) | undefined,
  onRefresh: () => Promise<void>,
) {
  const { t, locale, toast } = useApp();

  const [form, setForm] = useState<ScheduleFormState | null>(null);
  const initialFormSnapshotRef = useRef<string>('');
  const [formError, setFormError] = useState('');
  const [previewNext, setPreviewNext] = useState<string>('');
  const [busy, setBusy] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<ScheduleItem | null>(null);

  const formDirty = useMemo(() => {
    if (!form) return false;
    return form.isNew || JSON.stringify(form) !== initialFormSnapshotRef.current;
  }, [form]);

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
    ): { schedules?: ScheduleItem[]; item?: ScheduleItem; error?: string } => {
      const built = buildScheduleFromForm(draft, t);
      if (built.error || !built.item) {
        return { error: built.error };
      }
      const item = built.item;
      if (draft.isNew) {
        if (state.schedules.some((existing) => existing.id === item.id)) {
          return {
            error: t('automation.duplicate_schedule_id', 'A schedule with this ID already exists.'),
          };
        }
        return { schedules: [...state.schedules, item], item };
      }
      return {
        schedules: state.schedules.map((existing) => (existing.id === item.id ? item : existing)),
        item,
      };
    },
    [state.schedules, t],
  );

  const handleCreateNew = useCallback(() => {
    setFormError('');
    setPreviewNext('');
    const nextForm = createEmptyScheduleForm(state);
    initialFormSnapshotRef.current = JSON.stringify(nextForm);
    setForm(nextForm);
  }, [state]);

  const handleEditSchedule = useCallback(
    (item: ScheduleItem) => {
      const status = statusById.get(item.id);
      setFormError('');
      setPreviewNext(status?.next_trigger ?? '');
      const nextForm = scheduleToForm(item, state);
      initialFormSnapshotRef.current = JSON.stringify(nextForm);
      setForm(nextForm);
    },
    [statusById, state],
  );

  const handleDiscardForm = useCallback(() => {
    setForm(null);
    setFormError('');
    setPreviewNext('');
    initialFormSnapshotRef.current = '';
  }, []);

  const handleUseLocalTimezone = useCallback(() => {
    const localTz = detectLocalTimezone(state.local_timezone || 'UTC');
    setForm((prev) => (prev ? { ...prev, timezone: localTz } : prev));
  }, [state.local_timezone]);

  const handlePreviewNext = useCallback(async () => {
    if (!form) return;
    setFormError('');
    try {
      const resp = await api.previewSchedule({ time: form.time, timezone: form.timezone });
      setPreviewNext(resp.next_trigger);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
    }
  }, [form]);

  const handleValidate = useCallback(async () => {
    if (!form) return;
    setFormError('');
    const next = buildNextSchedules(form);
    if (next.error || !next.schedules) {
      setFormError(next.error || 'Invalid schedule');
      return;
    }
    setBusy(true);
    try {
      await api.validateSchedules({ generation: state.generation, schedules: next.schedules });
      toast({ title: t('targets.notice.valid', 'Schedule draft is valid.'), tone: 'success' });
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setBusy(false);
    }
  }, [form, buildNextSchedules, state.generation, toast, t]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!form) return true;
    setFormError('');
    const next = buildNextSchedules(form);
    if (next.error || !next.schedules || !next.item) {
      setFormError(next.error || 'Invalid schedule');
      return false;
    }
    setBusy(true);
    try {
      const updated = await api.saveSchedules({
        generation: state.generation,
        schedules: next.schedules,
      });
      await applyUpdated(updated);
      setForm(null);
      initialFormSnapshotRef.current = '';
      toast({
        title: t('schedules.notice.saved_applied', '定时任务已保存并生效'),
        tone: 'success',
      });
      return true;
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
      toast({ title: msg, tone: 'danger' });
      return false;
    } finally {
      setBusy(false);
    }
  }, [form, buildNextSchedules, state.generation, applyUpdated, toast, t]);

  const handleToggleSchedule = useCallback(
    async (item: ScheduleItem, enabled: boolean) => {
      if (!state.writable) return;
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
        toast({
          title: t('schedules.notice.saved_applied', '定时任务状态已更新并生效'),
          tone: 'success',
          duration: 2200,
        });
      } catch (err) {
        toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
      } finally {
        setBusy(false);
      }
    },
    [state.writable, state.schedules, state.generation, applyUpdated, toast, t],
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
        setForm(null);
      }
      await applyUpdated(updated);
      toast({ title: t('schedules.notice.deleted', '定时任务已删除'), tone: 'success' });
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setBusy(false);
    }
  }, [deleteTarget, state.schedules, state.generation, form, applyUpdated, toast, t]);

  const toggleWeekday = useCallback((day: WeekdayKey) => {
    setForm((prev) => {
      if (!prev) return prev;
      const exists = prev.weekdays.includes(day);
      const next = exists ? prev.weekdays.filter((d) => d !== day) : [...prev.weekdays, day];
      if (next.length === 0) return prev;
      return { ...prev, weekdays: next };
    });
  }, []);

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
    previewNext,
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
    toggleWeekday,
    toggleDisplay,
  };
}
