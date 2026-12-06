import { AlertTriangle, Keyboard, Plus, RefreshCw, Save, Trash2, X } from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import type { BadgeTone, SelectOption } from '../components/ui';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  ConfirmModal,
  EmptyState,
  SegmentedControl,
  Select,
  SkeletonCard,
  Switch,
} from '../components/ui';
import { useApp } from '../context/AppContext';
import { ApiError, api } from '../lib/api';
import type {
  HotkeyBinding,
  HotkeyStatus,
  HotkeyStatusState,
  HotkeysResponse,
  SwitchRequest,
} from '../types/api';
import { captureKeyboardEvent, splitAcceleratorParts } from './ops/hotkeyFormat';

type ScopeMode = 'all' | 'group' | 'displays';

function getScopeMode(action: SwitchRequest): ScopeMode {
  if (action.group_id) return 'group';
  if (action.display_ids && action.display_ids.length > 0) return 'displays';
  return 'all';
}

function statusBadgeTone(state: HotkeyStatusState): BadgeTone {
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

export function HotkeysPage() {
  const { t, platform, hotkeys: liveStatuses, setHotkeys, toast } = useApp();

  const [loading, setLoading] = useState(true);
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
    try {
      const resp = await api.getHotkeys();
      setData(resp);
      setDraft(resp.bindings ?? []);
      setHotkeys(resp.statuses ?? []);
      setDirty(false);
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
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

  const enterRecording = (id: string) => {
    setRecordHint('');
    setRecordingId(id);
    void pauseGlobalHotkeys();
  };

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

  const updateBinding = (id: string, updater: (binding: HotkeyBinding) => HotkeyBinding) => {
    setDraft((prev) => prev.map((item) => (item.id === id ? updater(item) : item)));
    setDirty(true);
  };

  const handleAddBinding = () => {
    const firstTarget = data?.targets?.[0]?.id ?? '';
    const firstGroup = data?.groups?.[0]?.id;
    const firstDisplay = data?.displays?.[0]?.id;
    const action: SwitchRequest = { target_id: firstTarget };
    if (firstGroup) {
      action.group_id = firstGroup;
    } else if (firstDisplay) {
      action.display_ids = [firstDisplay];
    }
    const created: HotkeyBinding = {
      id: nextBindingId(draft),
      enabled: true,
      accelerator: '',
      action,
    };
    setDraft((prev) => [...prev, created]);
    setDirty(true);
  };

  const handleConfirmDelete = () => {
    if (!deleteTarget) return;
    if (recordingId === deleteTarget.id) {
      exitRecording();
    }
    setDraft((prev) => prev.filter((item) => item.id !== deleteTarget.id));
    setDeleteTarget(null);
    setDirty(true);
  };

  const handleRecorderKeyDown = (ev: React.KeyboardEvent<HTMLButtonElement>, bindingId: string) => {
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
  };

  const handleScopeChange = (bindingId: string, scope: ScopeMode) => {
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
  };

  const toggleDisplayForBinding = (bindingId: string, displayId: string) => {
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
  };

  const handleSave = async () => {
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
    } catch (err) {
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    } finally {
      setSaving(false);
    }
  };

  const handleDiscard = () => {
    if (recordingId) {
      exitRecording();
    }
    setDraft(data?.bindings ?? []);
    setDirty(false);
  };

  return (
    <section data-page="hotkeys" className="space-y-5">
      <PageHeader
        title={t('hotkeys.title', 'Global Hotkeys')}
        description={t(
          'hotkeys.subtitle',
          '绑定系统级键盘快捷键，在任意应用前台按下组合键即可立刻切换显示器输入。',
        )}
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void loadHotkeys()}
              disabled={loading || saving}
            >
              {t('common.refresh', 'Refresh')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={handleAddBinding}
              disabled={loading || saving}
            >
              {t('hotkeys.add', 'Add Hotkey')}
            </Button>
            {dirty && (
              <Button size="sm" variant="ghost" onClick={handleDiscard} disabled={saving}>
                {t('common.discard', 'Discard')}
              </Button>
            )}
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              disabled={loading || !dirty}
              icon={<Save className="h-3.5 w-3.5" />}
              onClick={() => void handleSave()}
            >
              {t('common.save_changes', 'Save Changes')}
            </Button>
          </>
        }
      />

      {/* 录制期间已暂停全局热键横幅 */}
      {recordingId && (
        <Card
          subtle
          padding="sm"
          role="status"
          className="border-[var(--accent-border)] bg-[var(--accent-soft)]/50 flex flex-wrap items-center justify-between gap-2"
        >
          <div className="flex items-center gap-2 text-[12.5px] text-[var(--accent)] font-medium">
            <Keyboard className="h-4 w-4 shrink-0" />
            <span>
              {t(
                'hotkeys.paused_notice',
                'Global hotkeys are paused while recording so existing shortcuts will not trigger.',
              )}
            </span>
          </div>
          <Button size="sm" variant="secondary" onClick={exitRecording}>
            {t('common.cancel', 'Cancel')}
          </Button>
        </Card>
      )}

      {/* 平台受限提醒 */}
      {data && !data.supported && (
        <Card
          subtle
          padding="sm"
          className="flex items-center gap-2 text-[12.5px] text-[var(--warning)]"
        >
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>
            {t(
              'hotkeys.unsupported_banner',
              'Global hotkeys are not supported in the current runtime environment.',
            )}
          </span>
        </Card>
      )}

      {loading ? (
        <div className="space-y-3">
          <SkeletonCard lines={3} />
          <SkeletonCard lines={3} />
        </div>
      ) : draft.length === 0 ? (
        <EmptyState
          icon={<Keyboard className="h-5 w-5" />}
          title={t('hotkeys.empty_title', 'No global hotkeys configured')}
          description={t(
            'hotkeys.empty_desc',
            'Add a shortcut binding to switch display inputs from anywhere.',
          )}
          action={
            <Button
              variant="primary"
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={handleAddBinding}
            >
              {t('hotkeys.add', 'Add Hotkey')}
            </Button>
          }
        />
      ) : (
        <div className="space-y-3">
          {draft.map((binding) => {
            const isRecording = recordingId === binding.id;
            const status = statusById.get(binding.id);
            const effectiveState: HotkeyStatusState = !binding.enabled
              ? 'disabled'
              : (status?.state ?? (data?.supported ? 'active' : 'unsupported'));
            const scope = getScopeMode(binding.action);
            const parts = splitAcceleratorParts(binding.accelerator);

            return (
              <Card key={binding.id} data-hotkey-id={binding.id}>
                <CardHeader
                  title={
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-[13px]">{binding.id}</span>
                      <Badge tone={statusBadgeTone(effectiveState)} dot size="sm">
                        {t(`hotkeys.status.${effectiveState}`, effectiveState)}
                      </Badge>
                    </div>
                  }
                  action={
                    <div className="flex items-center gap-2">
                      <Switch
                        size="sm"
                        checked={binding.enabled}
                        onChange={(enabled) =>
                          updateBinding(binding.id, (b) => ({ ...b, enabled }))
                        }
                      />
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label={`${t('common.delete', 'Delete')} ${binding.id}`}
                        icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                        onClick={() => setDeleteTarget(binding)}
                      />
                    </div>
                  }
                />

                {/* 冲突或受限原因提示 */}
                {status?.reason &&
                  (effectiveState === 'conflict' || effectiveState === 'unsupported') && (
                    <div
                      role="alert"
                      className={[
                        'mb-3 flex items-center gap-2 rounded-[var(--radius-sm)] border px-3 py-2 text-[12px]',
                        effectiveState === 'conflict'
                          ? 'border-[var(--danger-border)] bg-[var(--danger-soft)] text-[var(--danger)]'
                          : 'border-[var(--warning-border)] bg-[var(--warning-soft)] text-[var(--warning)]',
                      ].join(' ')}
                    >
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                      <span>{status.reason}</span>
                    </div>
                  )}

                <div className="grid grid-cols-1 md:grid-cols-3 gap-3.5 items-start">
                  {/* 快捷键聚焦录制控件 */}
                  <div>
                    <div className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
                      {t('hotkeys.accelerator', 'Shortcut')}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        data-recorder-id={binding.id}
                        aria-label={
                          isRecording
                            ? t('hotkeys.recording', 'Press shortcut… (Esc to cancel)')
                            : `${t('hotkeys.record', 'Record shortcut')} ${binding.id}`
                        }
                        onClick={() => {
                          if (isRecording) {
                            exitRecording();
                          } else {
                            enterRecording(binding.id);
                          }
                        }}
                        onKeyDown={(ev) => handleRecorderKeyDown(ev, binding.id)}
                        onBlur={() => {
                          if (isRecording) {
                            exitRecording();
                          }
                        }}
                        className={[
                          'flex-1 min-h-[34px] px-3 py-1.5 rounded-[var(--radius-sm)] border text-left',
                          'flex items-center justify-between gap-2 text-[12.5px] cursor-pointer transition-all',
                          isRecording
                            ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)] ring-3 ring-[var(--accent-soft)]'
                            : 'border-[var(--border-default)] bg-[var(--bg-surface-subtle)] hover:border-[var(--border-strong)] text-[var(--text-primary)]',
                        ].join(' ')}
                      >
                        {isRecording ? (
                          <span className="font-medium truncate">
                            {t('hotkeys.recording', 'Press shortcut… (Esc to cancel)')}
                          </span>
                        ) : parts.length > 0 ? (
                          <span className="flex flex-wrap items-center gap-1">
                            {parts.map((part) => (
                              <kbd
                                key={part}
                                className="px-1.5 py-0.5 rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] font-mono text-[11.5px] font-medium text-[var(--text-primary)] shadow-[var(--shadow-xs)]"
                              >
                                {part}
                              </kbd>
                            ))}
                          </span>
                        ) : (
                          <span className="text-[var(--text-tertiary)]">
                            {t('hotkeys.record', 'Click to record shortcut')}
                          </span>
                        )}
                      </button>

                      {binding.accelerator && (
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label={`${t('hotkeys.clear', 'Clear')} ${binding.id}`}
                          icon={<X className="h-3.5 w-3.5" />}
                          onClick={() =>
                            updateBinding(binding.id, (b) => ({ ...b, accelerator: '' }))
                          }
                        />
                      )}
                    </div>
                    {isRecording && recordHint && (
                      <p className="mt-1 text-[11.5px] text-[var(--danger)]">{recordHint}</p>
                    )}
                  </div>

                  {/* 目标主机选择器 */}
                  <Select
                    id={`hotkey-target-${binding.id}`}
                    label={t('hotkeys.target', 'Target Host')}
                    options={targetOptions}
                    value={binding.action.target_id}
                    placeholder={t('rules.choose_target', 'Select target…')}
                    onChange={(targetId) =>
                      updateBinding(binding.id, (b) => ({
                        ...b,
                        action: { ...b.action, target_id: targetId },
                      }))
                    }
                  />

                  {/* 切换范围 */}
                  <div className="space-y-2">
                    <div className="block text-[12px] font-medium text-[var(--text-secondary)]">
                      {t('hotkeys.scope', 'Scope')}
                    </div>
                    <SegmentedControl<ScopeMode>
                      size="sm"
                      fullWidth
                      ariaLabel={`${t('hotkeys.scope', 'Scope')} ${binding.id}`}
                      value={scope}
                      onChange={(nextScope) => handleScopeChange(binding.id, nextScope)}
                      options={[
                        { value: 'all', label: t('common.all', 'All') },
                        {
                          value: 'group',
                          label: t('hotkeys.scope_group', 'Group'),
                          disabled: (data?.groups?.length ?? 0) === 0,
                        },
                        {
                          value: 'displays',
                          label: t('hotkeys.scope_displays', 'Displays'),
                          disabled: (data?.displays?.length ?? 0) === 0,
                        },
                      ]}
                    />

                    {scope === 'group' && (
                      <Select
                        id={`hotkey-group-${binding.id}`}
                        options={groupOptions}
                        value={binding.action.group_id ?? ''}
                        placeholder={t('rules.choose_group', 'Select group…')}
                        onChange={(groupId) =>
                          updateBinding(binding.id, (b) => ({
                            ...b,
                            action: { target_id: b.action.target_id, group_id: groupId },
                          }))
                        }
                      />
                    )}

                    {scope === 'displays' && (
                      <div className="flex flex-wrap gap-1.5">
                        {(data?.displays ?? []).map((disp) => {
                          const active = (binding.action.display_ids ?? []).includes(disp.id);
                          return (
                            <button
                              key={disp.id}
                              type="button"
                              aria-pressed={active}
                              onClick={() => toggleDisplayForBinding(binding.id, disp.id)}
                              className={[
                                'px-2 py-0.5 rounded-[var(--radius-pill)] text-[11.5px] font-medium border transition-colors cursor-pointer',
                                active
                                  ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                                  : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)]',
                              ].join(' ')}
                            >
                              {disp.name || disp.id}
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>
                </div>
              </Card>
            );
          })}
        </div>
      )}

      {/* 删除快捷键确认弹窗 */}
      <ConfirmModal
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        onConfirm={handleConfirmDelete}
        title={t('common.delete', 'Remove Hotkey')}
        description={
          deleteTarget
            ? `${deleteTarget.id}${deleteTarget.accelerator ? ` (${deleteTarget.accelerator})` : ''}`
            : undefined
        }
        confirmLabel={t('common.delete', 'Remove')}
        cancelLabel={t('common.cancel', 'Cancel')}
        danger
      />
    </section>
  );
}
