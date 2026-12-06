import { useCallback, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../../components/ui';
import { useApp } from '../../../context/AppContext';
import { ApiError, api } from '../../../lib/api';
import type { AutomationRule, EventKind, RulesStateResponse } from '../../../types/api';
import {
  ALL_EVENT_KINDS,
  buildRuleFromForm,
  createEmptyRuleForm,
  getEventKindLabel,
  type RuleFormState,
  ruleToForm,
  summarizeRuleTrigger,
} from './formModel';

export function useRulesTabState(
  state: RulesStateResponse,
  onStateChange: ((next: RulesStateResponse) => void) | undefined,
  onRefresh: () => Promise<void>,
) {
  const { t, toast } = useApp();

  const [form, setForm] = useState<RuleFormState | null>(null);
  const initialFormSnapshotRef = useRef<string>('');
  const [formError, setFormError] = useState<string>('');
  const [busy, setBusy] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<AutomationRule | null>(null);

  const formDirty = useMemo(() => {
    if (!form) return false;
    return form.isNew || JSON.stringify(form) !== initialFormSnapshotRef.current;
  }, [form]);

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

  const eventOptions: SelectOption[] = useMemo(() => {
    return ALL_EVENT_KINDS.map((kind) => {
      const cap = capabilityMap.get(kind);
      const unavailable = cap ? !cap.available : false;
      const label = getEventKindLabel(kind, t);
      return {
        value: kind,
        label: unavailable
          ? t('rules.event_unavailable', { event: label }, `${label} (Unavailable)`)
          : label,
        description:
          cap?.reason || (cap?.filter_fields?.length ? cap.filter_fields.join(', ') : undefined),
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

  const summarizeTrigger = useCallback(
    (when: AutomationRule['when']) => summarizeRuleTrigger(when, t),
    [t],
  );

  const buildNextRules = useCallback(
    (draft: RuleFormState): { rules?: AutomationRule[]; rule?: AutomationRule; error?: string } => {
      const built = buildRuleFromForm(draft, t);
      if (built.error || !built.rule) {
        return { error: built.error };
      }
      const rule = built.rule;
      if (draft.isNew) {
        if (state.rules.some((item) => item.id === rule.id)) {
          return {
            error: t('automation.duplicate_rule_id', 'A rule with this ID already exists.'),
          };
        }
        return { rules: [...state.rules, rule], rule };
      }
      return {
        rules: state.rules.map((item) => (item.id === rule.id ? rule : item)),
        rule,
      };
    },
    [state.rules, t],
  );

  const applyUpdated = useCallback(
    async (updated: RulesStateResponse) => {
      if (onStateChange) {
        onStateChange(updated);
      } else {
        await onRefresh();
      }
    },
    [onStateChange, onRefresh],
  );

  const handleCreateNew = useCallback(() => {
    setFormError('');
    const nextForm = createEmptyRuleForm(state);
    initialFormSnapshotRef.current = JSON.stringify(nextForm);
    setForm(nextForm);
  }, [state]);

  const handleEditRule = useCallback((rule: AutomationRule) => {
    setFormError('');
    const nextForm = ruleToForm(rule);
    initialFormSnapshotRef.current = JSON.stringify(nextForm);
    setForm(nextForm);
  }, []);

  const handleDiscardForm = useCallback(() => {
    setForm(null);
    setFormError('');
    initialFormSnapshotRef.current = '';
  }, []);

  const handleValidate = useCallback(async () => {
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
  }, [form, buildNextRules, state.generation, toast, t]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!form) return true;
    setFormError('');
    const next = buildNextRules(form);
    if (next.error || !next.rules || !next.rule) {
      setFormError(next.error || 'Invalid rule');
      return false;
    }
    setBusy(true);
    try {
      const updated = await api.saveRules({
        generation: state.generation,
        rules: next.rules,
      });
      await applyUpdated(updated);
      setForm(null);
      initialFormSnapshotRef.current = '';
      toast({
        title: t('rules.notice.saved_applied', '规则已保存并生效'),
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
  }, [form, buildNextRules, state.generation, applyUpdated, toast, t]);

  const handleToggleRule = useCallback(
    async (rule: AutomationRule, enabled: boolean) => {
      if (!state.writable) return;
      setBusy(true);
      try {
        const nextRules = state.rules.map((item) =>
          item.id === rule.id ? { ...item, enabled } : item,
        );
        const updated = await api.saveRules({
          generation: state.generation,
          rules: nextRules,
        });
        await applyUpdated(updated);
        toast({
          title: t('rules.notice.saved_applied', '规则状态已更新并生效'),
          tone: 'success',
          duration: 2200,
        });
      } catch (err) {
        toast({
          title: err instanceof ApiError ? err.message : String(err),
          tone: 'danger',
        });
      } finally {
        setBusy(false);
      }
    },
    [state.writable, state.rules, state.generation, applyUpdated, toast, t],
  );

  const handleConfirmDelete = useCallback(async () => {
    if (!deleteTarget) return;
    setBusy(true);
    try {
      const deletedId = deleteTarget.id;
      const remaining = state.rules.filter((item) => item.id !== deletedId);
      const updated = await api.saveRules({
        generation: state.generation,
        rules: remaining,
      });
      setDeleteTarget(null);
      if (form && !form.isNew && form.id === deletedId) {
        setForm(null);
      }
      await applyUpdated(updated);
      toast({ title: t('rules.notice.deleted', '规则已删除'), tone: 'success' });
    } catch (err) {
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    } finally {
      setBusy(false);
    }
  }, [deleteTarget, state.rules, state.generation, form, applyUpdated, toast, t]);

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

  const toggleDisplaySelection = useCallback((displayId: string) => {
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
    form,
    setForm,
    formDirty,
    formError,
    busy,
    deleteTarget,
    setDeleteTarget,
    eventOptions,
    targetOptions,
    groupOptions,
    showUsbInputs,
    showSessionInput,
    showNameInput,
    summarizeTrigger,
    toggleDisplaySelection,
    handleCreateNew,
    handleEditRule,
    handleDiscardForm,
    handleValidate,
    handleSaveOneClick,
    handleToggleRule,
    handleConfirmDelete,
  };
}
