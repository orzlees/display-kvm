import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CalendarClock,
  CheckCircle2,
  Clock,
  Edit3,
  Globe,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import {
  Badge,
  Button,
  Card,
  CardFooter,
  CardHeader,
  ConfirmModal,
  EmptyState,
  Modal,
  SegmentedControl,
  Select,
  Switch,
} from '../../components/ui';
import type { BadgeTone, SelectOption } from '../../components/ui';
import { useApp } from '../../context/AppContext';
import { api, ApiError } from '../../lib/api';
import { reconcileAfterCommitApply } from '../../lib/commitSync';
import type {
  CommitStatus,
  ScheduleItem,
  SchedulesStateResponse,
  SwitchRequest,
} from '../../types/api';
import { formatOptionName, formatTimestamp, summarizeSwitchScope } from './formatters';
import { detectLocalTimezone, listTimezones } from './timezones';

type ActionMode = 'direct' | 'timer_only';
type ScopeMode = 'all' | 'group' | 'displays';

const WEEKDAY_KEYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const;
type WeekdayKey = (typeof WEEKDAY_KEYS)[number];

interface ScheduleFormState {
  isNew: boolean;
  id: string;
  enabled: boolean;
  time: string;
  timezone: string;
  weekdays: WeekdayKey[];
  actionMode: ActionMode;
  targetId: string;
  scope: ScopeMode;
  groupId: string;
  displayIds: string[];
}

function createEmptyScheduleForm(state: SchedulesStateResponse): ScheduleFormState {
  const defaultTz = state.local_timezone || detectLocalTimezone('UTC');
  return {
    isNew: true,
    id: '',
    enabled: true,
    time: '09:00',
    timezone: defaultTz,
    weekdays: [...WEEKDAY_KEYS],
    actionMode: state.targets.length > 0 ? 'direct' : 'timer_only',
    targetId: state.targets[0]?.id ?? '',
    scope: 'all',
    groupId: state.groups[0]?.id ?? '',
    displayIds: [],
  };
}

function scheduleToForm(item: ScheduleItem, state: SchedulesStateResponse): ScheduleFormState {
  const hasAction = Boolean(item.action && item.action.target_id);
  let scope: ScopeMode = 'all';
  if (item.action?.group_id) {
    scope = 'group';
  } else if (item.action?.display_ids && item.action.display_ids.length > 0) {
    scope = 'displays';
  }
  return {
    isNew: false,
    id: item.id,
    enabled: item.enabled,
    time: item.time,
    timezone: item.timezone,
    weekdays: [...WEEKDAY_KEYS],
    actionMode: hasAction ? 'direct' : 'timer_only',
    targetId: item.action?.target_id ?? state.targets[0]?.id ?? '',
    scope,
    groupId: item.action?.group_id ?? state.groups[0]?.id ?? '',
    displayIds: item.action?.display_ids ? [...item.action.display_ids] : [],
  };
}

function commitPhaseTone(phase?: string): BadgeTone {
  switch (phase) {
    case 'applied':
    case 'saved':
      return 'success';
    case 'failed':
      return 'danger';
    default:
      return 'warning';
  }
}

export interface SchedulesTabProps {
  state: SchedulesStateResponse;
  onRefresh: () => Promise<void>;
}

export function SchedulesTab({ state, onRefresh }: SchedulesTabProps) {
  const { daemon, t, locale, toast, reconnect } = useApp();

  const [form, setForm] = useState<ScheduleFormState | null>(null);
  const [formError, setFormError] = useState('');
  const [previewNext, setPreviewNext] = useState<string>('');
  const [busy, setBusy] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<ScheduleItem | null>(null);
  const [pendingCommit, setPendingCommit] = useState<{
    commit: CommitStatus;
    generation: string;
    summary: string;
  } | null>(null);
  const [commitBusy, setCommitBusy] = useState(false);
  const unmountAbortRef = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    unmountAbortRef.current = controller;
    return () => controller.abort();
  }, []);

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

  const weekdayLabels: Record<WeekdayKey, string> = {
    mon: t('automation.weekday.mon', 'Mon'),
    tue: t('automation.weekday.tue', 'Tue'),
    wed: t('automation.weekday.wed', 'Wed'),
    thu: t('automation.weekday.thu', 'Thu'),
    fri: t('automation.weekday.fri', 'Fri'),
    sat: t('automation.weekday.sat', 'Sat'),
    sun: t('automation.weekday.sun', 'Sun'),
  };

  const buildScheduleFromForm = (draft: ScheduleFormState): { item?: ScheduleItem; error?: string } => {
    const id = draft.id.trim();
    if (!id) {
      return { error: t('schedules.id', 'Schedule ID is required.') };
    }
    if (!/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(draft.time)) {
      return { error: t('schedules.time_hint', 'Time must be in 24-hour HH:MM format.') };
    }
    const timezone = draft.timezone.trim();
    if (!timezone || timezone === 'Local') {
      return { error: t('schedules.zone_hint', 'Please choose an explicit IANA timezone or UTC.') };
    }

    let action: SwitchRequest | undefined;
    if (draft.actionMode === 'direct') {
      if (!draft.targetId) {
        return { error: t('rules.choose_target', 'Please choose a switch target.') };
      }
      action = { target_id: draft.targetId };
      if (draft.scope === 'group') {
        if (!draft.groupId) {
          return { error: t('rules.error.choose_group', 'Please select a display group.') };
        }
        action.group_id = draft.groupId;
      } else if (draft.scope === 'displays') {
        if (draft.displayIds.length === 0) {
          return { error: t('rules.error.choose_display', 'Please select at least one display.') };
        }
        action.display_ids = [...draft.displayIds];
      }
    }

    // 后端 scheduler.Schedule 严格执行 DisallowUnknownFields，仅发送协议定义的 5 个字段
    return {
      item: {
        id,
        enabled: draft.enabled,
        time: draft.time,
        timezone,
        ...(action ? { action } : {}),
      },
    };
  };

  const buildNextSchedules = (
    draft: ScheduleFormState,
  ): { schedules?: ScheduleItem[]; item?: ScheduleItem; error?: string } => {
    const built = buildScheduleFromForm(draft);
    if (built.error || !built.item) {
      return { error: built.error };
    }
    const item = built.item;
    if (draft.isNew) {
      if (state.schedules.some((existing) => existing.id === item.id)) {
        return { error: t('automation.duplicate_schedule_id', 'A schedule with this ID already exists.') };
      }
      return { schedules: [...state.schedules, item], item };
    }
    return {
      schedules: state.schedules.map((existing) => (existing.id === item.id ? item : existing)),
      item,
    };
  };

  const handleUseLocalTimezone = () => {
    const localTz = detectLocalTimezone(state.local_timezone || 'UTC');
    setForm((prev) => (prev ? { ...prev, timezone: localTz } : prev));
  };

  const handlePreviewNext = async () => {
    if (!form) return;
    setFormError('');
    try {
      const resp = await api.previewSchedule({ time: form.time, timezone: form.timezone });
      setPreviewNext(resp.next_trigger);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
    }
  };

  const handleValidate = async () => {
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
  };

  const handlePrepareSave = async () => {
    if (!form) return;
    setFormError('');
    const next = buildNextSchedules(form);
    if (next.error || !next.schedules || !next.item) {
      setFormError(next.error || 'Invalid schedule');
      return;
    }
    setBusy(true);
    try {
      const resp = await api.prepareSchedules({
        generation: state.generation,
        schedules: next.schedules,
      });
      if (resp.commit) {
        setPendingCommit({
          commit: resp.commit,
          generation: resp.generation || state.generation,
          summary: `${form.isNew ? t('common.add', 'Add') : t('common.edit', 'Update')} ${next.item.id}`,
        });
      }
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setFormError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setBusy(false);
    }
  };

  const handleToggleSchedule = async (item: ScheduleItem, enabled: boolean) => {
    if (!state.writable) return;
    setBusy(true);
    try {
      const resp = await api.toggleSchedule(item.id, {
        generation: state.generation,
        enabled,
      });
      if (resp.commit && resp.commit.phase !== 'applied') {
        setPendingCommit({
          commit: resp.commit,
          generation: resp.generation || state.generation,
          summary: `${enabled ? t('common.enabled', 'Enable') : t('common.disabled', 'Disable')} ${item.id}`,
        });
      } else {
        await onRefresh();
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      const resp = await api.deleteSchedule(deleteTarget.id, { generation: state.generation });
      const deletedId = deleteTarget.id;
      setDeleteTarget(null);
      if (form && !form.isNew && form.id === deletedId) {
        setForm(null);
      }
      if (resp.commit && resp.commit.phase !== 'applied') {
        setPendingCommit({
          commit: resp.commit,
          generation: resp.generation || state.generation,
          summary: `${t('common.delete', 'Delete')} ${deletedId}`,
        });
      } else {
        toast({ title: t('schedules.notice.sent', 'Schedule deleted.'), tone: 'success' });
        await onRefresh();
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setBusy(false);
    }
  };

  const handleApplyCommit = async () => {
    if (!pendingCommit) return;
    setCommitBusy(true);
    try {
      const resp = await api.applySchedules({
        generation: pendingCommit.generation,
        commit_id: pendingCommit.commit.id,
        confirmed: true,
      });
      if (resp.commit) {
        setPendingCommit((prev) => (prev ? { ...prev, commit: resp.commit! } : null));
      }
      // 常驻热重载模式下 Apply 即返回 applied 且连接保持在线（0 次重连瞬时完成）；
      // 仅当旧版后台或真实断连时才走有界只读重连与状态查询兜底（绝不重放 Apply）。
      const signal = unmountAbortRef.current?.signal;
      const synced = await reconcileAfterCommitApply({
        commit: resp.commit ?? pendingCommit.commit,
        alreadyConnected:
          daemon.connected &&
          (resp.commit?.phase === 'applied' || resp.commit?.phase === 'failed'),
        reconnect: () => reconnect({ silent: true }),
        queryCommit: (commitId) => api.querySchedulesCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestCommit) {
        setPendingCommit((prev) => (prev ? { ...prev, commit: synced.latestCommit! } : null));
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({ title: t('schedules.notice.sent', 'Schedule changes applied.'), tone: 'success' });
        setForm(null);
        setPendingCommit(null);
        await onRefresh();
      } else if (synced.reconnected && synced.commitPhase === 'failed') {
        toast({
          title: synced.latestCommit?.error?.message || t('devices.commit_failed', 'Commit failed'),
          tone: 'danger',
        });
      } else if (!synced.reconnected) {
        toast({
          title: t(
            'devices.notice.reconnecting_pending',
            'Commit submitted; daemon is still restarting. Query status or reconnect shortly.',
          ),
          tone: 'warning',
        });
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setCommitBusy(false);
    }
  };

  const handleQueryCommit = async () => {
    if (!pendingCommit) return;
    setCommitBusy(true);
    try {
      const signal = unmountAbortRef.current?.signal;
      const synced = await reconcileAfterCommitApply({
        commit: pendingCommit.commit,
        alreadyConnected: daemon.connected,
        forceQuery: true,
        reconnect: () => reconnect({ silent: true }),
        queryCommit: (commitId) => api.querySchedulesCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestCommit) {
        setPendingCommit((prev) => (prev ? { ...prev, commit: synced.latestCommit! } : null));
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({ title: t('schedules.notice.queried', 'Schedule commit applied.'), tone: 'success' });
        setForm(null);
        setPendingCommit(null);
        await onRefresh();
      } else if (synced.reconnected && synced.commitPhase === 'failed') {
        toast({
          title: synced.latestCommit?.error?.message || t('devices.commit_failed', 'Commit failed'),
          tone: 'danger',
        });
      } else if (synced.latestState) {
        toast({ title: t('devices.notice.queried', 'Commit status refreshed.'), tone: 'info' });
      } else if (synced.error) {
        toast({
          title: synced.error instanceof ApiError ? synced.error.message : String(synced.error),
          tone: 'danger',
        });
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setCommitBusy(false);
    }
  };

  const toggleWeekday = (day: WeekdayKey) => {
    setForm((prev) => {
      if (!prev) return prev;
      const exists = prev.weekdays.includes(day);
      const next = exists ? prev.weekdays.filter((d) => d !== day) : [...prev.weekdays, day];
      if (next.length === 0) return prev;
      return { ...prev, weekdays: next };
    });
  };

  const toggleDisplay = (displayId: string) => {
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
  };

  return (
    <div className="space-y-4">
      {/* 定时引擎状态胶囊 */}
      <Card subtle padding="sm">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[12.5px]">
          <div className="flex flex-wrap items-center gap-2">
            <Clock className="h-4 w-4 text-[var(--accent)] shrink-0" />
            <span className="font-medium text-[var(--text-primary)]">
              {t('diagnostics.timer_state', 'Scheduler Runtime')}
            </span>
            <Badge tone={state.timer.running ? 'success' : 'neutral'} dot size="sm">
              {state.timer.running ? t('common.active', 'Running') : t('common.inactive', 'Idle')}
            </Badge>
            {!state.timer.skip_guaranteed && (
              <Badge tone="warning" size="sm">
                {t('schedules.limited_skip', 'Limited missed-trigger skip')}
              </Badge>
            )}
            {state.timer.reason && (
              <span className="text-[12px] text-[var(--text-secondary)]">{state.timer.reason}</span>
            )}
          </div>
          <Button size="sm" variant="ghost" icon={<RefreshCw className="h-3.5 w-3.5" />} onClick={() => void onRefresh()}>
            {t('common.refresh', 'Refresh')}
          </Button>
        </div>
      </Card>

      {!state.writable && (
        <Card subtle padding="sm" className="flex items-center gap-2 text-[12.5px] text-[var(--warning)]">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>{t('schedules.readonly_path', 'Schedules are read-only because no writable schedules file is configured.')}</span>
        </Card>
      )}

      {/* 已保存日程列表 */}
      <Card>
        <CardHeader
          title={t('schedules.your_schedules', 'Schedules')}
          description={t('schedules.description', 'Schedule daily input switches with explicit IANA timezones.')}
          action={
            <Button
              variant="primary"
              size="sm"
              disabled={!state.writable || busy}
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={() => {
                setFormError('');
                setPreviewNext('');
                setForm(createEmptyScheduleForm(state));
              }}
            >
              {t('schedules.add', 'Add Schedule')}
            </Button>
          }
        />

        {state.schedules.length === 0 ? (
          <EmptyState
            compact
            icon={<CalendarClock className="h-5 w-5" />}
            title={t('automation.empty_schedules', 'No schedules configured')}
            description={t('schedules.empty_hint', 'Create a daily schedule to switch to a target automatically.')}
          />
        ) : (
          <div className="space-y-2.5">
            {state.schedules.map((item) => {
              const status = statusById.get(item.id);
              const nextTriggerText = status?.next_trigger
                ? formatTimestamp(status.next_trigger, locale)
                : t('automation.no_next_trigger', 'Not scheduled');
              const directActionLabel = item.action
                ? `${formatOptionName(item.action.target_id, state.targets)} · ${summarizeSwitchScope(
                    item.action,
                    state.groups,
                    state.displays,
                    t('rules.all_displays', 'All mapped displays'),
                  )}`
                : null;

              return (
                <div
                  key={item.id}
                  data-schedule-id={item.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-[14px] font-semibold text-[var(--text-primary)] tabular-nums">
                        {item.time}
                      </span>
                      <span className="text-[13px] font-semibold text-[var(--text-primary)]">{item.id}</span>
                      <Badge tone="neutral" size="sm">
                        {item.timezone}
                      </Badge>
                      <Badge tone={item.enabled ? 'success' : 'neutral'} dot size="sm">
                        {item.enabled ? t('common.enabled', 'Enabled') : t('common.disabled', 'Disabled')}
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-[12px] text-[var(--text-secondary)]">
                      {directActionLabel ? (
                        <Badge tone="accent" size="sm">
                          {t('automation.schedule_direct', 'Direct Switch')}: {directActionLabel}
                        </Badge>
                      ) : (
                        <Badge tone="neutral" size="sm">
                          {t('automation.schedule_timer_only', 'Emit timer event only')}
                        </Badge>
                      )}
                      <span className="tabular-nums">
                        {t('automation.next_trigger', 'Next trigger')}: {nextTriggerText}
                      </span>
                    </div>
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    <Switch
                      size="sm"
                      checked={item.enabled}
                      disabled={!state.writable || busy}
                      onChange={(enabled) => void handleToggleSchedule(item, enabled)}
                    />
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={!state.writable || busy}
                      icon={<Edit3 className="h-3.5 w-3.5" />}
                      onClick={() => {
                        setFormError('');
                        setPreviewNext(status?.next_trigger ?? '');
                        setForm(scheduleToForm(item, state));
                      }}
                    >
                      {t('common.edit', 'Edit')}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={!state.writable || busy}
                      aria-label={`${t('common.delete', 'Delete')} ${item.id}`}
                      icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                      onClick={() => setDeleteTarget(item)}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>

      {/* 定时任务编辑器 */}
      {form && (
        <Card>
          <CardHeader
            title={form.isNew ? t('schedules.add', 'Add Schedule') : `${t('schedules.edit', 'Edit Schedule')}: ${form.id}`}
            description={t('schedules.start_hint', 'Configure time, IANA timezone, and direct switch target.')}
            action={
              <Switch
                checked={form.enabled}
                onChange={(enabled) => setForm((prev) => (prev ? { ...prev, enabled } : prev))}
                label={t('schedules.enable', 'Enabled')}
              />
            }
          />

          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
              <div>
                <label
                  htmlFor="schedule-id-input"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('schedules.id', 'Schedule ID')}
                </label>
                <input
                  id="schedule-id-input"
                  type="text"
                  className="dk-input"
                  disabled={!form.isNew}
                  placeholder="e.g. morning-work"
                  value={form.id}
                  onChange={(ev) => setForm((prev) => (prev ? { ...prev, id: ev.target.value } : prev))}
                />
              </div>

              <div>
                <label
                  htmlFor="schedule-time-input"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('schedules.time', 'Time (24h)')}
                </label>
                <input
                  id="schedule-time-input"
                  type="time"
                  className="dk-input tabular-nums font-mono"
                  value={form.time}
                  onChange={(ev) => setForm((prev) => (prev ? { ...prev, time: ev.target.value } : prev))}
                />
              </div>
            </div>

            {/* 星期选择器 */}
            <div>
              <div className="flex items-center justify-between gap-2 mb-1.5">
                <span className="text-[12.5px] font-medium text-[var(--text-secondary)]">
                  {t('schedules.daily', 'Repeat Days')}
                </span>
                <span className="text-[11.5px] text-[var(--text-tertiary)]">
                  {t('automation.daily_schedule_note', 'Daemon schedules run daily at the configured wall-clock time.')}
                </span>
              </div>
              <div className="flex flex-wrap gap-1.5" role="group" aria-label={t('schedules.daily', 'Repeat Days')}>
                {WEEKDAY_KEYS.map((day) => {
                  const selected = form.weekdays.includes(day);
                  return (
                    <button
                      key={day}
                      type="button"
                      aria-pressed={selected}
                      onClick={() => toggleWeekday(day)}
                      className={[
                        'h-[30px] min-w-[44px] px-2.5 rounded-[var(--radius-sm)] border text-[12px] font-medium transition-colors cursor-pointer',
                        selected
                          ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                          : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)] hover:border-[var(--border-strong)]',
                      ].join(' ')}
                    >
                      {weekdayLabels[day]}
                    </button>
                  );
                })}
              </div>
            </div>

            {/* IANA 时区搜索下拉 + 一键使用本机时区 + 下次触发预览 */}
            <div className="grid grid-cols-1 md:grid-cols-[1fr_auto] gap-3 items-end">
              <Select
                id="schedule-timezone-select"
                label={t('schedules.timezone', 'IANA Timezone')}
                searchable
                searchPlaceholder={t('common.search', 'Search timezone…')}
                options={timezoneOptions}
                value={form.timezone}
                onChange={(timezone) => setForm((prev) => (prev ? { ...prev, timezone } : prev))}
              />
              <div className="flex items-center gap-2">
                <Button
                  variant="secondary"
                  icon={<Globe className="h-3.5 w-3.5" />}
                  onClick={handleUseLocalTimezone}
                >
                  {t('automation.use_local_tz', 'Use Local Timezone')}
                </Button>
                <Button variant="ghost" onClick={() => void handlePreviewNext()}>
                  {t('automation.next_trigger', 'Preview Next')}
                </Button>
              </div>
            </div>

            {previewNext && (
              <div className="text-[12px] text-[var(--text-secondary)] tabular-nums">
                {t('automation.next_trigger', 'Next trigger')}:{' '}
                <span className="font-medium text-[var(--text-primary)]">{formatTimestamp(previewNext, locale)}</span>
              </div>
            )}

            {/* 执行动作模式：直连切屏目标 vs 高级仅发射 timer 事件 */}
            <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-3">
              <div>
                <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
                  {t('automation.schedule_mode', 'Execution Action')}
                </div>
                <SegmentedControl<ActionMode>
                  ariaLabel={t('automation.schedule_mode', 'Execution Action')}
                  value={form.actionMode}
                  onChange={(actionMode) => setForm((prev) => (prev ? { ...prev, actionMode } : prev))}
                  options={[
                    { value: 'direct', label: t('automation.schedule_direct', 'Direct Switch Target') },
                    { value: 'timer_only', label: t('automation.schedule_timer_only', 'Emit timer event only (Advanced)') },
                  ]}
                />
              </div>

              {form.actionMode === 'direct' ? (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                    <Select
                      id="schedule-target-select"
                      label={t('rules.target', 'Target Host')}
                      options={targetOptions}
                      value={form.targetId}
                      placeholder={t('rules.choose_target', 'Select target…')}
                      onChange={(targetId) => setForm((prev) => (prev ? { ...prev, targetId } : prev))}
                    />
                    <div>
                      <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
                        {t('rules.scope', 'Scope')}
                      </div>
                      <SegmentedControl<ScopeMode>
                        fullWidth
                        ariaLabel={t('rules.scope', 'Scope')}
                        value={form.scope}
                        onChange={(scope) => setForm((prev) => (prev ? { ...prev, scope } : prev))}
                        options={[
                          { value: 'all', label: t('rules.scope_target', 'All Mapped') },
                          { value: 'group', label: t('rules.scope_group', 'Group'), disabled: state.groups.length === 0 },
                          {
                            value: 'displays',
                            label: t('rules.scope_displays', 'Displays'),
                            disabled: state.displays.length === 0,
                          },
                        ]}
                      />
                    </div>
                  </div>

                  {form.scope === 'group' && (
                    <Select
                      id="schedule-group-select"
                      label={t('rules.scope_group', 'Display Group')}
                      options={groupOptions}
                      value={form.groupId}
                      placeholder={t('rules.choose_group', 'Select group…')}
                      onChange={(groupId) => setForm((prev) => (prev ? { ...prev, groupId } : prev))}
                    />
                  )}

                  {form.scope === 'displays' && (
                    <div className="flex flex-wrap gap-2">
                      {state.displays.map((disp) => {
                        const active = form.displayIds.includes(disp.id);
                        return (
                          <button
                            key={disp.id}
                            type="button"
                            aria-pressed={active}
                            onClick={() => toggleDisplay(disp.id)}
                            className={[
                              'px-2.5 py-1 rounded-[var(--radius-pill)] text-[12px] font-medium border transition-colors cursor-pointer',
                              active
                                ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                                : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)] hover:border-[var(--border-strong)]',
                            ].join(' ')}
                          >
                            {disp.name || disp.id}
                          </button>
                        );
                      })}
                    </div>
                  )}
                </div>
              ) : (
                <p className="text-[12px] text-[var(--text-secondary)]">
                  {t('schedules.footer_rules', 'Emits a timer event matched by event rules without binding a direct switch target.')}
                </p>
              )}
            </div>

            {formError && (
              <div
                role="alert"
                className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12.5px] text-[var(--danger)]"
              >
                {formError}
              </div>
            )}
          </div>

          <CardFooter>
            <Button variant="ghost" onClick={() => setForm(null)} disabled={busy}>
              {t('common.cancel', 'Cancel')}
            </Button>
            <div className="flex items-center gap-2">
              <Button variant="secondary" loading={busy} onClick={() => void handleValidate()}>
                {t('common.validate', 'Validate')}
              </Button>
              <Button
                variant="primary"
                loading={busy}
                icon={<ShieldCheck className="h-3.5 w-3.5" />}
                onClick={() => void handlePrepareSave()}
              >
                {t('schedules.validate_save', 'Prepare & Save')}
              </Button>
            </div>
          </CardFooter>
        </Card>
      )}

      {/* 删除确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => void handleConfirmDelete()}
        title={t('common.delete', 'Delete Schedule')}
        description={
          deleteTarget ? `${deleteTarget.id} · ${deleteTarget.time} (${deleteTarget.timezone})` : undefined
        }
        confirmLabel={t('common.delete', 'Delete')}
        cancelLabel={t('common.cancel', 'Cancel')}
        danger
        loading={busy}
      />

      {/* 两阶段提交确认弹窗 */}
      <Modal
        open={pendingCommit !== null}
        onClose={() => {
          if (!commitBusy) setPendingCommit(null);
        }}
        title={t('schedules.confirm_title', 'Confirm Schedule Changes')}
        description={pendingCommit?.summary}
        size="sm"
        footer={
          pendingCommit ? (
            <>
              <Button variant="ghost" onClick={() => setPendingCommit(null)} disabled={commitBusy}>
                {t('schedules.cancel_save', 'Dismiss')}
              </Button>
              {pendingCommit.commit.phase !== 'accepted' && (
                <Button variant="secondary" loading={commitBusy} onClick={() => void handleQueryCommit()}>
                  {t('schedules.query', 'Query Status')}
                </Button>
              )}
              {pendingCommit.commit.phase === 'accepted' && (
                <Button
                  variant="primary"
                  loading={commitBusy}
                  icon={<CheckCircle2 className="h-3.5 w-3.5" />}
                  onClick={() => void handleApplyCommit()}
                >
                  {t('schedules.confirm_save', 'Confirm & Apply')}
                </Button>
              )}
            </>
          ) : undefined
        }
      >
        {pendingCommit && (
          <div className="space-y-3 text-[12.5px]">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--text-secondary)]">{t('common.status', 'Status')}</span>
              <Badge tone={commitPhaseTone(pendingCommit.commit.phase)} dot>
                {t(`rules.phase.${pendingCommit.commit.phase}`, pendingCommit.commit.phase)}
              </Badge>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--text-secondary)]">Commit ID</span>
              <code className="font-mono text-[11.5px] text-[var(--text-primary)]">{pendingCommit.commit.id}</code>
            </div>
            <p className="text-[12px] text-[var(--text-secondary)] leading-relaxed">
              {t('schedules.notice.prepared', 'Schedule changes prepared. Confirm to persist and apply live.')}
            </p>
            {pendingCommit.commit.error && (
              <div className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[var(--danger)]">
                {pendingCommit.commit.error.message}
              </div>
            )}
          </div>
        )}
      </Modal>
    </div>
  );
}
