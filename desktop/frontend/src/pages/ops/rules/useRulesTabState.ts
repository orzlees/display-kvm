import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { SelectOption } from '../../../components/ui';
import { useI18n, useNavigation, useToastActions } from '../../../context/AppContext';
import { ApiError, api, isConflictError } from '../../../lib/api';
import type { AutomationRule, EventKind, RulesStateResponse } from '../../../types/api';
import {
  ALL_EVENT_KINDS,
  buildRuleFromForm,
  createEmptyRuleForm,
  getEventKindLabel,
  type RuleFormErrorField,
  type RuleFormState,
  ruleToForm,
  serializeRuleFormSemantics,
  summarizeRuleTrigger,
} from './formModel';

export interface UseRulesTabStateOptions {
  reloadToken?: number;
  onDirtyChange?: (dirty: boolean) => void;
  onRemoteConflict?: () => void;
}

export function useRulesTabState(
  state: RulesStateResponse,
  onStateChange: ((next: RulesStateResponse) => void) | undefined,
  onRefresh: () => Promise<void>,
  options: UseRulesTabStateOptions = {},
) {
  const { reloadToken = 0, onDirtyChange, onRemoteConflict } = options;
  const { t } = useI18n();
  const { toast } = useToastActions();
  const { requestGuardedAction } = useNavigation();

  const [form, setForm] = useState<RuleFormState | null>(null);
  const initialFormSnapshotRef = useRef<string>('');
  const [formError, setFormError] = useState<string>('');
  const [errorField, setErrorField] = useState<RuleFormErrorField | null>(null);
  const [busy, setBusy] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<AutomationRule | null>(null);
  const attrSeqRef = useRef(0);
  const prevReloadTokenRef = useRef(reloadToken);
  const formRef = useRef<RuleFormState | null>(form);
  formRef.current = form;

  const formDirty = useMemo(() => {
    if (!form) return false;
    return serializeRuleFormSemantics(form) !== initialFormSnapshotRef.current;
  }, [form]);

  useEffect(() => {
    onDirtyChange?.(formDirty);
  }, [formDirty, onDirtyChange]);

  useEffect(() => {
    return () => {
      onDirtyChange?.(false);
    };
  }, [onDirtyChange]);

  // 远端变更点击“重新加载最新”时，同步重置在编子表单；若正编辑项已被远端删除则关闭面板
  useEffect(() => {
    if (reloadToken === prevReloadTokenRef.current) return;
    prevReloadTokenRef.current = reloadToken;
    const current = formRef.current;
    if (!current) return;
    setFormError('');
    setErrorField(null);
    if (current.isNew) {
      setForm(null);
      initialFormSnapshotRef.current = '';
      return;
    }
    const latest = state.rules.find((item) => item.id === current.id);
    if (!latest) {
      setForm(null);
      initialFormSnapshotRef.current = '';
      return;
    }
    const resetForm = ruleToForm(latest);
    initialFormSnapshotRef.current = serializeRuleFormSemantics(resetForm);
    setForm(resetForm);
  }, [reloadToken, state.rules]);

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
    (
      draft: RuleFormState,
    ): {
      rules?: AutomationRule[];
      rule?: AutomationRule;
      error?: string;
      errorField?: RuleFormErrorField;
    } => {
      const built = buildRuleFromForm(draft, t, {
        showUsb: showUsbInputs,
        showSession: showSessionInput,
        showName: showNameInput,
      });
      if (built.error || !built.rule) {
        return { error: built.error, errorField: built.errorField };
      }
      const rule = built.rule;
      if (draft.isNew) {
        if (state.rules.some((item) => item.id === rule.id)) {
          return {
            error: t('automation.duplicate_rule_id', 'A rule with this ID already exists.'),
            errorField: 'id',
          };
        }
        return { rules: [...state.rules, rule], rule };
      }
      // 外部删项防 .map 假成功：保存前校验目标 ID 仍存在于当前服务端列表
      if (!state.rules.some((item) => item.id === rule.id)) {
        return {
          error: t(
            'rules.error.not_found_remote',
            'This rule no longer exists on the server. Reload the list before saving.',
          ),
          errorField: 'id',
        };
      }
      return {
        rules: state.rules.map((item) => (item.id === rule.id ? rule : item)),
        rule,
      };
    },
    [state.rules, t, showUsbInputs, showSessionInput, showNameInput],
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
    const open = () => {
      setFormError('');
      setErrorField(null);
      const nextForm = createEmptyRuleForm(state);
      initialFormSnapshotRef.current = serializeRuleFormSemantics(nextForm);
      setForm(nextForm);
    };
    if (formDirty) {
      requestGuardedAction(open);
    } else {
      open();
    }
  }, [state, formDirty, requestGuardedAction]);

  const handleEditRule = useCallback(
    (rule: AutomationRule) => {
      if (form && !form.isNew && form.id === rule.id) return;
      const open = () => {
        setFormError('');
        setErrorField(null);
        const nextForm = ruleToForm(rule);
        initialFormSnapshotRef.current = serializeRuleFormSemantics(nextForm);
        setForm(nextForm);
      };
      if (formDirty) {
        requestGuardedAction(open);
      } else {
        open();
      }
    },
    [form, formDirty, requestGuardedAction],
  );

  const handleDiscardForm = useCallback(() => {
    setForm(null);
    setFormError('');
    setErrorField(null);
    initialFormSnapshotRef.current = '';
  }, []);

  const handleValidate = useCallback(async () => {
    if (!form) return;
    setFormError('');
    setErrorField(null);
    const next = buildNextRules(form);
    if (next.error || !next.rules) {
      setFormError(next.error || 'Invalid rule');
      setErrorField(next.errorField ?? null);
      return;
    }
    setBusy(true);
    try {
      await api.validateRules({ generation: state.generation, rules: next.rules });
      toast({
        title: t(
          'rules.notice.valid',
          "The draft is valid and has not been saved. Rule checks still use the backend's active rules.",
        ),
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
  }, [form, buildNextRules, state.generation, toast, t, onRemoteConflict]);

  const handleSaveOneClick = useCallback(async (): Promise<boolean> => {
    if (!form) return true;
    setFormError('');
    setErrorField(null);
    const next = buildNextRules(form);
    if (next.error || !next.rules || !next.rule) {
      setFormError(next.error || 'Invalid rule');
      setErrorField(next.errorField ?? null);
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
      setErrorField(null);
      initialFormSnapshotRef.current = '';
      toast({
        title: t('rules.notice.saved_applied', 'Rules saved and applied'),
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
  }, [form, buildNextRules, state.generation, applyUpdated, toast, t, onRemoteConflict]);

  const handleToggleRule = useCallback(
    async (rule: AutomationRule, enabled: boolean) => {
      if (!state.writable) return;
      if (!state.rules.some((item) => item.id === rule.id)) {
        toast({
          title: t(
            'rules.error.not_found_remote',
            'This rule no longer exists on the server. Reload the list before saving.',
          ),
          tone: 'danger',
        });
        return;
      }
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
        // 同步打开态编辑器中的 enabled 与基准快照，避免产生假脏状态
        setForm((prev) => {
          if (!prev || prev.isNew || prev.id !== rule.id) return prev;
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
          title: t('rules.notice.saved_applied', 'Rules saved and applied'),
          tone: 'success',
          duration: 2200,
        });
      } catch (err) {
        if (isConflictError(err)) onRemoteConflict?.();
        toast({
          title: err instanceof ApiError ? err.message : String(err),
          tone: 'danger',
        });
      } finally {
        setBusy(false);
      }
    },
    [state.writable, state.rules, state.generation, applyUpdated, toast, t, onRemoteConflict],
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
        setErrorField(null);
        initialFormSnapshotRef.current = '';
      }
      await applyUpdated(updated);
      toast({ title: t('rules.notice.deleted', 'Rule deleted'), tone: 'success' });
    } catch (err) {
      if (isConflictError(err)) onRemoteConflict?.();
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    } finally {
      setBusy(false);
    }
  }, [deleteTarget, state.rules, state.generation, form, applyUpdated, toast, t, onRemoteConflict]);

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

  const addExtraAttribute = useCallback(() => {
    attrSeqRef.current += 1;
    const rowId = `rule-attr-${attrSeqRef.current}`;
    setForm((prev) =>
      prev
        ? { ...prev, extraAttributes: [...prev.extraAttributes, { id: rowId, key: '', value: '' }] }
        : prev,
    );
  }, []);

  const updateExtraAttribute = useCallback(
    (index: number, patch: { key?: string; value?: string }) => {
      setForm((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          extraAttributes: prev.extraAttributes.map((item, idx) =>
            idx === index ? { ...item, ...patch } : item,
          ),
        };
      });
    },
    [],
  );

  const removeExtraAttribute = useCallback((index: number) => {
    setForm((prev) => {
      if (!prev) return prev;
      return {
        ...prev,
        extraAttributes: prev.extraAttributes.filter((_, idx) => idx !== index),
      };
    });
  }, []);

  return {
    t,
    form,
    setForm,
    formDirty,
    formError,
    errorField,
    setErrorField,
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
    addExtraAttribute,
    updateExtraAttribute,
    removeExtraAttribute,
    handleCreateNew,
    handleEditRule,
    handleDiscardForm,
    handleValidate,
    handleSaveOneClick,
    handleToggleRule,
    handleConfirmDelete,
  };
}
