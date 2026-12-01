import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Edit3,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  Usb,
  Zap,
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
  AutomationRule,
  CommitStatus,
  EventKind,
  RuleCondition,
  RulesStateResponse,
  SwitchRequest,
} from '../../types/api';
import {
  formatHexUint16,
  formatOptionName,
  parseUint16Input,
  summarizeSwitchScope,
} from './formatters';

type TriggerMode = 'event' | 'usb_state';
type ScopeMode = 'all' | 'group' | 'displays';

interface AttrPair {
  key: string;
  value: string;
}

interface RuleFormState {
  isNew: boolean;
  id: string;
  enabled: boolean;
  triggerMode: TriggerMode;
  eventKind: EventKind;
  usbPresent: 'present' | 'absent';
  source: string;
  name: string;
  vid: string;
  pid: string;
  serial: string;
  path: string;
  sessionId: string;
  extraAttributes: AttrPair[];
  targetId: string;
  scope: ScopeMode;
  groupId: string;
  displayIds: string[];
  priority: string;
  debounceMs: string;
  cooldownMs: string;
}

const ALL_EVENT_KINDS: EventKind[] = [
  'usb_added',
  'usb_removed',
  'resume',
  'session_started',
  'timer',
  'custom',
];

function createEmptyForm(state: RulesStateResponse): RuleFormState {
  const firstAvailable = state.capabilities.find((c) => c.available)?.kind ?? 'usb_added';
  return {
    isNew: true,
    id: '',
    enabled: true,
    triggerMode: 'event',
    eventKind: firstAvailable,
    usbPresent: 'present',
    source: '',
    name: '',
    vid: '',
    pid: '',
    serial: '',
    path: '',
    sessionId: '',
    extraAttributes: [],
    targetId: state.targets[0]?.id ?? '',
    scope: 'all',
    groupId: state.groups[0]?.id ?? '',
    displayIds: [],
    priority: '',
    debounceMs: '',
    cooldownMs: '',
  };
}

function ruleToForm(rule: AutomationRule): RuleFormState {
  const isStateRule = rule.when.usb_present !== undefined;
  const attrs = rule.when.attributes ?? {};
  const sessionId = attrs.session_id ?? '';
  const extraAttributes: AttrPair[] = Object.entries(attrs)
    .filter(([k]) => k !== 'session_id')
    .map(([key, value]) => ({ key, value }));

  let scope: ScopeMode = 'all';
  if (rule.action.group_id) {
    scope = 'group';
  } else if (rule.action.display_ids && rule.action.display_ids.length > 0) {
    scope = 'displays';
  }

  return {
    isNew: false,
    id: rule.id,
    enabled: rule.enabled,
    triggerMode: isStateRule ? 'usb_state' : 'event',
    eventKind: rule.when.kind ?? 'usb_added',
    usbPresent: rule.when.usb_present === false ? 'absent' : 'present',
    source: rule.when.source ?? '',
    name: rule.when.name ?? '',
    vid: rule.when.usb?.vendor_id !== undefined ? formatHexUint16(rule.when.usb.vendor_id) : '',
    pid: rule.when.usb?.product_id !== undefined ? formatHexUint16(rule.when.usb.product_id) : '',
    serial: rule.when.usb?.serial ?? '',
    path: rule.when.usb?.path ?? '',
    sessionId,
    extraAttributes,
    targetId: rule.action.target_id,
    scope,
    groupId: rule.action.group_id ?? '',
    displayIds: rule.action.display_ids ? [...rule.action.display_ids] : [],
    priority: rule.priority !== undefined ? String(rule.priority) : '',
    debounceMs: rule.debounce_ms !== undefined ? String(rule.debounce_ms) : '',
    cooldownMs: rule.cooldown_ms !== undefined ? String(rule.cooldown_ms) : '',
  };
}

function commitPhaseTone(phase?: string): BadgeTone {
  switch (phase) {
    case 'applied':
    case 'saved':
      return 'success';
    case 'failed':
      return 'danger';
    case 'accepted':
    case 'saving':
    case 'applying':
    case 'unknown':
      return 'warning';
    default:
      return 'neutral';
  }
}

export interface RulesTabProps {
  state: RulesStateResponse;
  onRefresh: () => Promise<void>;
}

export function RulesTab({ state, onRefresh }: RulesTabProps) {
  const { daemon, t, toast, reconnect } = useApp();

  const [form, setForm] = useState<RuleFormState | null>(null);
  const [formError, setFormError] = useState<string>('');
  const [busy, setBusy] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<AutomationRule | null>(null);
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

  const capabilityMap = useMemo(() => {
    const map = new Map<EventKind, (typeof state.capabilities)[number]>();
    for (const cap of state.capabilities) {
      map.set(cap.kind, cap);
    }
    return map;
  }, [state.capabilities]);

  const activeCapability = form ? capabilityMap.get(form.eventKind) : undefined;
  const activeFilterFields = useMemo(() => {
    if (!form) return new Set<string>();
    if (form.triggerMode === 'usb_state') {
      return new Set(
        state.usb_state_filter_fields.length > 0
          ? state.usb_state_filter_fields
          : ['usb.vendor_id', 'usb.product_id', 'usb.serial', 'usb.path'],
      );
    }
    return new Set(activeCapability?.filter_fields ?? []);
  }, [form, state.usb_state_filter_fields, activeCapability]);

  const eventKindLabel = (kind: EventKind): string => {
    const fallbacks: Record<EventKind, string> = {
      usb_added: 'USB Device Added',
      usb_removed: 'USB Device Removed',
      session_started: 'Session Started',
      resume: 'System Wake / Resume',
      timer: 'Timer Event',
      custom: 'Custom Event',
    };
    return t(`rules.event.${kind}`, fallbacks[kind]);
  };

  const eventOptions: SelectOption[] = useMemo(() => {
    return ALL_EVENT_KINDS.map((kind) => {
      const cap = capabilityMap.get(kind);
      const unavailable = cap ? !cap.available : false;
      return {
        value: kind,
        label: unavailable
          ? t('rules.event_unavailable', { event: eventKindLabel(kind) }, `${eventKindLabel(kind)} (Unavailable)`)
          : eventKindLabel(kind),
        description: cap?.reason || (cap?.filter_fields?.length ? cap.filter_fields.join(', ') : undefined),
      };
    });
  }, [capabilityMap, t]);

  const targetOptions: SelectOption[] = useMemo(
    () => state.targets.map((item) => ({ value: item.id, label: item.name || item.id })),
    [state.targets],
  );

  const groupOptions: SelectOption[] = useMemo(
    () => state.groups.map((item) => ({ value: item.id, label: item.name || item.id })),
    [state.groups],
  );

  const summarizeTrigger = (when: RuleCondition): string => {
    if (when.usb_present !== undefined) {
      const base = when.usb_present
        ? t('automation.usb_present', 'USB Present')
        : t('automation.usb_absent', 'USB Absent');
      const details: string[] = [];
      if (when.usb?.vendor_id !== undefined) details.push(`VID ${formatHexUint16(when.usb.vendor_id)}`);
      if (when.usb?.product_id !== undefined) details.push(`PID ${formatHexUint16(when.usb.product_id)}`);
      if (when.usb?.serial) details.push(`SN ${when.usb.serial}`);
      return details.length > 0 ? `${base} (${details.join(' · ')})` : base;
    }
    const kindText = when.kind ? eventKindLabel(when.kind) : t('common.unknown', 'Unknown');
    const extras: string[] = [];
    if (when.name) extras.push(when.name);
    if (when.usb?.vendor_id !== undefined) extras.push(`VID ${formatHexUint16(when.usb.vendor_id)}`);
    if (when.usb?.product_id !== undefined) extras.push(`PID ${formatHexUint16(when.usb.product_id)}`);
    if (when.attributes?.session_id) extras.push(`session=${when.attributes.session_id}`);
    return extras.length > 0 ? `${kindText} (${extras.join(' · ')})` : kindText;
  };

  const buildRuleFromForm = (draft: RuleFormState): { rule?: AutomationRule; error?: string } => {
    const id = draft.id.trim();
    if (!id) {
      return { error: t('rules.id', 'Rule ID is required.') };
    }
    if (!draft.targetId) {
      return { error: t('rules.choose_target', 'Please choose a switch target.') };
    }

    const vidParsed = parseUint16Input(draft.vid);
    if (vidParsed.error) {
      return { error: t('automation.invalid_vid', 'Invalid VID: enter decimal or 0x hex (0–65535).') };
    }
    const pidParsed = parseUint16Input(draft.pid);
    if (pidParsed.error) {
      return { error: t('automation.invalid_pid', 'Invalid PID: enter decimal or 0x hex (0–65535).') };
    }

    const usb: RuleCondition['usb'] = {};
    if (vidParsed.value !== undefined) usb.vendor_id = vidParsed.value;
    if (pidParsed.value !== undefined) usb.product_id = pidParsed.value;
    if (draft.serial.trim()) usb.serial = draft.serial.trim();
    if (draft.path.trim()) usb.path = draft.path.trim();
    const hasUsb = Object.keys(usb).length > 0;

    let when: RuleCondition;
    if (draft.triggerMode === 'usb_state') {
      // 持续状态模式与瞬时事件互斥，绝不混带 kind/source/name/attributes 字段
      when = {
        usb_present: draft.usbPresent === 'present',
        ...(hasUsb ? { usb } : {}),
      };
    } else {
      const attributes: Record<string, string> = {};
      if (draft.sessionId.trim()) {
        attributes.session_id = draft.sessionId.trim();
      }
      for (const pair of draft.extraAttributes) {
        const k = pair.key.trim();
        const v = pair.value.trim();
        if (k && v) {
          attributes[k] = v;
        }
      }
      when = {
        kind: draft.eventKind,
        ...(draft.source.trim() ? { source: draft.source.trim() } : {}),
        ...(draft.name.trim() ? { name: draft.name.trim() } : {}),
        ...(hasUsb ? { usb } : {}),
        ...(Object.keys(attributes).length > 0 ? { attributes } : {}),
      };
    }

    const action: SwitchRequest = { target_id: draft.targetId };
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

    const parseOptionalInt = (raw: string, allowNegative: boolean): number | undefined | null => {
      const trimmed = raw.trim();
      if (!trimmed) return undefined;
      const num = Number.parseInt(trimmed, 10);
      if (!Number.isFinite(num) || String(num) !== trimmed) return null;
      if (!allowNegative && num < 0) return null;
      return num;
    };

    const priority = parseOptionalInt(draft.priority, true);
    if (priority === null) {
      return { error: t('automation.invalid_priority', 'Priority must be an integer.') };
    }
    const debounceMs = parseOptionalInt(draft.debounceMs, false);
    if (debounceMs === null) {
      return { error: t('automation.invalid_debounce', 'Debounce must be a non-negative integer (ms).') };
    }
    const cooldownMs = parseOptionalInt(draft.cooldownMs, false);
    if (cooldownMs === null) {
      return { error: t('automation.invalid_cooldown', 'Cooldown must be a non-negative integer (ms).') };
    }

    const rule: AutomationRule = {
      id,
      enabled: draft.enabled,
      ...(priority !== undefined ? { priority } : {}),
      ...(debounceMs !== undefined ? { debounce_ms: debounceMs } : {}),
      ...(cooldownMs !== undefined ? { cooldown_ms: cooldownMs } : {}),
      when,
      action,
    };
    return { rule };
  };

  const buildNextRules = (draft: RuleFormState): { rules?: AutomationRule[]; rule?: AutomationRule; error?: string } => {
    const built = buildRuleFromForm(draft);
    if (built.error || !built.rule) {
      return { error: built.error };
    }
    const rule = built.rule;
    if (draft.isNew) {
      if (state.rules.some((item) => item.id === rule.id)) {
        return { error: t('automation.duplicate_rule_id', 'A rule with this ID already exists.') };
      }
      return { rules: [...state.rules, rule], rule };
    }
    return {
      rules: state.rules.map((item) => (item.id === rule.id ? rule : item)),
      rule,
    };
  };

  const handleValidate = async () => {
    if (!form) return;
    setFormError('');
    const next = buildNextRules(form);
    if (next.error || !next.rules) {
      setFormError(next.error || 'Invalid rule');
      return;
    }
    setBusy(true);
    try {
      await api.validateRules({ generation: state.generation, rules: next.rules });
      toast({
        title: t('rules.notice.valid', 'Rule draft validated cleanly.'),
        tone: 'success',
      });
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
    const next = buildNextRules(form);
    if (next.error || !next.rules || !next.rule) {
      setFormError(next.error || 'Invalid rule');
      return;
    }
    setBusy(true);
    try {
      const resp = await api.prepareRules({
        generation: state.generation,
        rules: next.rules,
      });
      if (resp.commit) {
        setPendingCommit({
          commit: resp.commit,
          generation: resp.generation || state.generation,
          summary: `${form.isNew ? t('common.add', 'Add') : t('common.edit', 'Update')} ${next.rule.id}`,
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

  const handleToggleRule = async (rule: AutomationRule, enabled: boolean) => {
    if (!state.writable) return;
    setBusy(true);
    try {
      const resp = await api.toggleRule(rule.id, {
        generation: state.generation,
        enabled,
      });
      if (resp.commit && resp.commit.phase !== 'applied') {
        setPendingCommit({
          commit: resp.commit,
          generation: resp.generation || state.generation,
          summary: `${enabled ? t('common.enabled', 'Enable') : t('common.disabled', 'Disable')} ${rule.id}`,
        });
      } else {
        await onRefresh();
      }
    } catch (err) {
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      const resp = await api.deleteRule(deleteTarget.id, { generation: state.generation });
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
        toast({ title: t('rules.notice.applied', 'Rule deleted.'), tone: 'success' });
        await onRefresh();
      }
    } catch (err) {
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    } finally {
      setBusy(false);
    }
  };

  const handleApplyCommit = async () => {
    if (!pendingCommit) return;
    setCommitBusy(true);
    try {
      const resp = await api.applyRules({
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
        queryCommit: (commitId) => api.queryRulesCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestCommit) {
        setPendingCommit((prev) => (prev ? { ...prev, commit: synced.latestCommit! } : null));
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({
          title: t('rules.notice.applied', 'Rule changes saved and applied.'),
          tone: 'success',
        });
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
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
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
        queryCommit: (commitId) => api.queryRulesCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestCommit) {
        setPendingCommit((prev) => (prev ? { ...prev, commit: synced.latestCommit! } : null));
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({ title: t('rules.notice.queried', 'Commit confirmed applied.'), tone: 'success' });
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
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    } finally {
      setCommitBusy(false);
    }
  };

  const showUsbInputs =
    form !== null &&
    (form.triggerMode === 'usb_state' ||
      form.eventKind === 'usb_added' ||
      form.eventKind === 'usb_removed' ||
      Array.from(activeFilterFields).some((f) => f.startsWith('usb.')));

  const showSessionInput =
    form !== null &&
    form.triggerMode === 'event' &&
    (form.eventKind === 'session_started' || activeFilterFields.has('attributes.session_id'));

  const showNameInput =
    form !== null &&
    form.triggerMode === 'event' &&
    (form.eventKind === 'timer' || form.eventKind === 'custom' || activeFilterFields.has('name'));

  const toggleDisplaySelection = (displayId: string) => {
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
      {/* 只读或引擎未运行提示 */}
      {(!state.writable || !state.engine_available) && (
        <Card subtle padding="sm" className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2 text-[12.5px] text-[var(--text-secondary)]">
            <AlertTriangle className="h-4 w-4 text-[var(--warning)] shrink-0" />
            <span>
              {!state.writable
                ? t('rules.readonly_hint', 'Rules are currently read-only because no writable rules file is configured.')
                : t('rules.connected_stopped', 'Daemon connected, but the automation rule engine is currently stopped.')}
            </span>
          </div>
          <Button size="sm" variant="ghost" icon={<RefreshCw className="h-3.5 w-3.5" />} onClick={() => void onRefresh()}>
            {t('common.refresh', 'Refresh')}
          </Button>
        </Card>
      )}

      {/* 规则列表卡片 */}
      <Card>
        <CardHeader
          title={t('rules.library', 'Automation Rules')}
          description={t('rules.description', 'Switch inputs automatically when matching events or USB states occur.')}
          action={
            <Button
              variant="primary"
              size="sm"
              disabled={!state.writable || busy}
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={() => {
                setFormError('');
                setForm(createEmptyForm(state));
              }}
            >
              {t('rules.new', 'New Rule')}
            </Button>
          }
        />

        {state.rules.length === 0 ? (
          <EmptyState
            compact
            icon={<Zap className="h-5 w-5" />}
            title={t('automation.empty_rules', 'No automation rules')}
            description={t('rules.empty_hint', 'Create a rule triggered by a USB event, wake event, or persistent USB state.')}
          />
        ) : (
          <div className="space-y-2.5">
            {state.rules.map((rule) => {
              const isStateRule = rule.when.usb_present !== undefined;
              const targetLabel = formatOptionName(rule.action.target_id, state.targets);
              const scopeLabel = summarizeSwitchScope(
                rule.action,
                state.groups,
                state.displays,
                t('rules.all_displays', 'All mapped displays'),
              );
              return (
                <div
                  key={rule.id}
                  data-rule-id={rule.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-[13.5px] font-semibold text-[var(--text-primary)]">{rule.id}</span>
                      <Badge tone={isStateRule ? 'accent' : 'neutral'} size="sm">
                        {isStateRule ? t('automation.mode.usb_state', 'USB State') : t('automation.mode.event', 'Event')}
                      </Badge>
                      <Badge tone={rule.enabled ? 'success' : 'neutral'} dot size="sm">
                        {rule.enabled ? t('common.enabled', 'Enabled') : t('common.disabled', 'Disabled')}
                      </Badge>
                    </div>
                    <div className="text-[12.5px] text-[var(--text-secondary)]">
                      <span>{summarizeTrigger(rule.when)}</span>
                      <span className="mx-1.5 text-[var(--text-tertiary)]">→</span>
                      <span className="font-medium text-[var(--text-primary)]">{targetLabel}</span>
                      <span className="mx-1 text-[var(--text-tertiary)]">·</span>
                      <span>{scopeLabel}</span>
                    </div>
                    {(rule.priority !== undefined || rule.debounce_ms !== undefined || rule.cooldown_ms !== undefined) && (
                      <div className="flex flex-wrap items-center gap-2 text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
                        {rule.priority !== undefined && (
                          <span>
                            {t('rules.priority', 'Priority')}: {rule.priority}
                          </span>
                        )}
                        {rule.debounce_ms !== undefined && (
                          <span>
                            {t('rules.debounce', 'Debounce')}: {rule.debounce_ms}ms
                          </span>
                        )}
                        {rule.cooldown_ms !== undefined && (
                          <span>
                            {t('rules.cooldown', 'Cooldown')}: {rule.cooldown_ms}ms
                          </span>
                        )}
                      </div>
                    )}
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    <Switch
                      size="sm"
                      checked={rule.enabled}
                      disabled={!state.writable || busy}
                      onChange={(next) => void handleToggleRule(rule, next)}
                    />
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={!state.writable || busy}
                      icon={<Edit3 className="h-3.5 w-3.5" />}
                      onClick={() => {
                        setFormError('');
                        setForm(ruleToForm(rule));
                      }}
                    >
                      {t('common.edit', 'Edit')}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={!state.writable || busy}
                      aria-label={`${t('common.delete', 'Delete')} ${rule.id}`}
                      icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                      onClick={() => setDeleteTarget(rule)}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>

      {/* 可视化规则编辑器（无手写 JSON） */}
      {form && (
        <Card>
          <CardHeader
            title={form.isNew ? t('rules.new', 'New Rule') : `${t('rules.edit', 'Edit Rule')}: ${form.id}`}
            description={t('rules.draft_review_hint', 'Changes stay local until prepared and confirmed in the two-phase commit dialog.')}
            action={
              <Switch
                checked={form.enabled}
                onChange={(enabled) => setForm((prev) => (prev ? { ...prev, enabled } : prev))}
                label={t('rules.enable_after_save', 'Enable after save')}
              />
            }
          />

          <div className="space-y-4">
            {/* 基本标识与触发模式互斥切换 */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
              <div>
                <label
                  htmlFor="rule-id-input"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.id', 'Rule ID')}
                </label>
                <input
                  id="rule-id-input"
                  type="text"
                  className="dk-input"
                  disabled={!form.isNew}
                  placeholder={t('rules.id_placeholder', 'e.g. work-usb-dock')}
                  value={form.id}
                  onChange={(ev) => setForm((prev) => (prev ? { ...prev, id: ev.target.value } : prev))}
                />
              </div>

              <div>
                <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
                  {t('automation.trigger_mode', 'Trigger Mode')}
                </div>
                <SegmentedControl<TriggerMode>
                  fullWidth
                  ariaLabel={t('automation.trigger_mode', 'Trigger Mode')}
                  value={form.triggerMode}
                  onChange={(triggerMode) => setForm((prev) => (prev ? { ...prev, triggerMode } : prev))}
                  options={[
                    {
                      value: 'event',
                      label: t('automation.mode.event', 'Transient Event'),
                      icon: <Zap className="h-3.5 w-3.5" />,
                    },
                    {
                      value: 'usb_state',
                      label: t('automation.mode.usb_state', 'USB Persistent State'),
                      icon: <Usb className="h-3.5 w-3.5" />,
                      disabled: !state.usb_state_available && form.isNew,
                    },
                  ]}
                />
                {!state.usb_state_available && state.usb_state_reason && (
                  <p className="mt-1 text-[11.5px] text-[var(--warning)]">{state.usb_state_reason}</p>
                )}
              </div>
            </div>

            {/* 条件配置区 */}
            <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-3.5">
              <div className="text-[12.5px] font-semibold text-[var(--text-primary)]">
                {t('rules.which_conditions', 'Match Conditions')}
              </div>

              {form.triggerMode === 'event' ? (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                  <Select
                    id="rule-event-kind"
                    label={t('rules.when', 'Event Kind')}
                    options={eventOptions}
                    value={form.eventKind}
                    onChange={(val) => setForm((prev) => (prev ? { ...prev, eventKind: val as EventKind } : prev))}
                  />
                  <div>
                    <label
                      htmlFor="rule-source-input"
                      className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                    >
                      {t('rules.source', 'Event Source')}
                    </label>
                    <input
                      id="rule-source-input"
                      type="text"
                      className="dk-input"
                      placeholder={t('rules.source_placeholder', 'Leave empty to match any source')}
                      value={form.source}
                      onChange={(ev) => setForm((prev) => (prev ? { ...prev, source: ev.target.value } : prev))}
                    />
                  </div>
                  {showNameInput && (
                    <div>
                      <label
                        htmlFor="rule-name-input"
                        className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                      >
                        {t('rules.event_name', 'Event Name')}
                      </label>
                      <input
                        id="rule-name-input"
                        type="text"
                        className="dk-input"
                        placeholder={t('rules.name_placeholder', 'Optional event or schedule ID')}
                        value={form.name}
                        onChange={(ev) => setForm((prev) => (prev ? { ...prev, name: ev.target.value } : prev))}
                      />
                    </div>
                  )}
                  {showSessionInput && (
                    <div>
                      <label
                        htmlFor="rule-session-id-input"
                        className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                      >
                        {t('automation.session_id', 'Session ID')}
                      </label>
                      <input
                        id="rule-session-id-input"
                        type="text"
                        className="dk-input"
                        placeholder="e.g. session-1"
                        value={form.sessionId}
                        onChange={(ev) => setForm((prev) => (prev ? { ...prev, sessionId: ev.target.value } : prev))}
                      />
                    </div>
                  )}
                </div>
              ) : (
                <div>
                  <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
                    {t('automation.usb_state_condition', 'Desired USB Presence')}
                  </div>
                  <SegmentedControl<'present' | 'absent'>
                    ariaLabel={t('automation.usb_state_condition', 'Desired USB Presence')}
                    value={form.usbPresent}
                    onChange={(usbPresent) => setForm((prev) => (prev ? { ...prev, usbPresent } : prev))}
                    options={[
                      { value: 'present', label: t('automation.usb_present', 'USB Device Present') },
                      { value: 'absent', label: t('automation.usb_absent', 'USB Device Absent') },
                    ]}
                  />
                </div>
              )}

              {showUsbInputs && (
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
                  <div>
                    <label
                      htmlFor="rule-usb-vid"
                      className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                    >
                      {t('automation.usb_vendor_id', 'Vendor ID (VID)')}
                    </label>
                    <input
                      id="rule-usb-vid"
                      type="text"
                      className="dk-input font-mono"
                      placeholder="0x1234"
                      value={form.vid}
                      onChange={(ev) => setForm((prev) => (prev ? { ...prev, vid: ev.target.value } : prev))}
                    />
                  </div>
                  <div>
                    <label
                      htmlFor="rule-usb-pid"
                      className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                    >
                      {t('automation.usb_product_id', 'Product ID (PID)')}
                    </label>
                    <input
                      id="rule-usb-pid"
                      type="text"
                      className="dk-input font-mono"
                      placeholder="0x5678"
                      value={form.pid}
                      onChange={(ev) => setForm((prev) => (prev ? { ...prev, pid: ev.target.value } : prev))}
                    />
                  </div>
                  <div>
                    <label
                      htmlFor="rule-usb-serial"
                      className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                    >
                      {t('automation.usb_serial', 'Serial')}
                    </label>
                    <input
                      id="rule-usb-serial"
                      type="text"
                      className="dk-input font-mono"
                      placeholder={t('rules.usb_serial_placeholder', 'Optional')}
                      value={form.serial}
                      onChange={(ev) => setForm((prev) => (prev ? { ...prev, serial: ev.target.value } : prev))}
                    />
                  </div>
                  <div>
                    <label
                      htmlFor="rule-usb-path"
                      className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                    >
                      {t('automation.usb_path', 'USB Path')}
                    </label>
                    <input
                      id="rule-usb-path"
                      type="text"
                      className="dk-input font-mono"
                      placeholder={t('rules.usb_path_placeholder', 'Optional')}
                      value={form.path}
                      onChange={(ev) => setForm((prev) => (prev ? { ...prev, path: ev.target.value } : prev))}
                    />
                  </div>
                </div>
              )}
            </div>

            {/* 切换动作区 */}
            <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-3">
              <div className="text-[12.5px] font-semibold text-[var(--text-primary)]">
                {t('rules.which_action', 'Switch Action')}
              </div>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                <Select
                  id="rule-target-select"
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
                  id="rule-group-select"
                  label={t('rules.scope_group', 'Display Group')}
                  options={groupOptions}
                  value={form.groupId}
                  placeholder={t('rules.choose_group', 'Select group…')}
                  onChange={(groupId) => setForm((prev) => (prev ? { ...prev, groupId } : prev))}
                />
              )}

              {form.scope === 'displays' && (
                <div>
                  <div className="mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
                    {t('rules.displays', 'Displays')}
                  </div>
                  <div className="flex flex-wrap gap-2">
                    {state.displays.map((disp) => {
                      const active = form.displayIds.includes(disp.id);
                      return (
                        <button
                          key={disp.id}
                          type="button"
                          onClick={() => toggleDisplaySelection(disp.id)}
                          aria-pressed={active}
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
                </div>
              )}
            </div>

            {/* 优先级、防抖、冷却 */}
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div>
                <label
                  htmlFor="rule-priority"
                  className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.priority', 'Priority')}
                </label>
                <input
                  id="rule-priority"
                  type="number"
                  className="dk-input tabular-nums"
                  placeholder="0"
                  value={form.priority}
                  onChange={(ev) => setForm((prev) => (prev ? { ...prev, priority: ev.target.value } : prev))}
                />
              </div>
              <div>
                <label
                  htmlFor="rule-debounce"
                  className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.debounce', 'Debounce (ms)')}
                </label>
                <input
                  id="rule-debounce"
                  type="number"
                  min={0}
                  className="dk-input tabular-nums"
                  placeholder="0"
                  value={form.debounceMs}
                  onChange={(ev) => setForm((prev) => (prev ? { ...prev, debounceMs: ev.target.value } : prev))}
                />
              </div>
              <div>
                <label
                  htmlFor="rule-cooldown"
                  className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                >
                  {t('rules.cooldown', 'Cooldown (ms)')}
                </label>
                <input
                  id="rule-cooldown"
                  type="number"
                  min={0}
                  className="dk-input tabular-nums"
                  placeholder="0"
                  value={form.cooldownMs}
                  onChange={(ev) => setForm((prev) => (prev ? { ...prev, cooldownMs: ev.target.value } : prev))}
                />
              </div>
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
                {t('rules.validate', 'Validate')}
              </Button>
              <Button
                variant="primary"
                loading={busy}
                icon={<ShieldCheck className="h-3.5 w-3.5" />}
                onClick={() => void handlePrepareSave()}
              >
                {t('rules.review_save', 'Prepare & Save')}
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
        title={t('common.delete', 'Delete Rule')}
        description={
          deleteTarget
            ? `${deleteTarget.id} — ${summarizeTrigger(deleteTarget.when)}`
            : undefined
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
        title={t('rules.confirm_changes', 'Confirm Rule Changes')}
        description={pendingCommit?.summary}
        size="sm"
        footer={
          pendingCommit ? (
            <>
              <Button variant="ghost" onClick={() => setPendingCommit(null)} disabled={commitBusy}>
                {t('rules.dismiss_save', 'Dismiss')}
              </Button>
              {pendingCommit.commit.phase !== 'accepted' && (
                <Button variant="secondary" loading={commitBusy} onClick={() => void handleQueryCommit()}>
                  {t('rules.query_save', 'Query Status')}
                </Button>
              )}
              {pendingCommit.commit.phase === 'accepted' && (
                <Button
                  variant="primary"
                  loading={commitBusy}
                  icon={<CheckCircle2 className="h-3.5 w-3.5" />}
                  onClick={() => void handleApplyCommit()}
                >
                  {t('rules.confirm_save', 'Confirm & Apply')}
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
              {t('rules.commit_accepted', 'The daemon prepared this change. Confirm to persist and apply it live.')}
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
