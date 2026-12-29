import type React from 'react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import type { TranslateFn } from '../../context/I18nContext';
import type { ToastInput } from '../../context/ToastContext';
import { api } from '../../lib/api';
import type {
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
  InputScheme,
  TargetID,
} from '../../types/api';
import { buildErrorCopyText, extractDiagnostic, extractErrorMessage } from '../core/format';
import { normalizeTestInputFeedback, type TestInputFeedback } from './helpers';
import type { ParsedPortInputs } from './useDisplayPortForm';
import type { DisplaysSharedRefs } from './useDisplaysSync';

export interface SchemeTargetRef {
  targetId: TargetID;
  targetName: string;
  displayId: DisplayID;
  displayName: string;
}

export interface UseDisplaysSchemeActionsParams {
  refs: DisplaysSharedRefs;
  state: DisplaysStateResponse | null;
  selectedDisplay: DisplayItemView | null;
  parseFormPortInputs: () => ParsedPortInputs | null;
  markFormSaved: () => void;
  setPortFormError: React.Dispatch<React.SetStateAction<string>>;
  applyLocalMutationState: (next: DisplaysStateResponse) => void;
  syncWorkbenchSilently: () => void;
  notifyActionError: (err: unknown, context: string) => string;
  t: TranslateFn;
  toast: (options: ToastInput) => string;
}

export function useDisplaysSchemeActions({
  refs,
  state,
  selectedDisplay,
  parseFormPortInputs,
  markFormSaved,
  setPortFormError,
  applyLocalMutationState,
  syncWorkbenchSilently,
  notifyActionError,
  t,
  toast,
}: UseDisplaysSchemeActionsParams) {
  const [savingScheme, setSavingScheme] = useState(false);
  const [testingKey, setTestingKey] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<TestInputFeedback | null>(null);
  const [deletingScheme, setDeletingScheme] = useState<InputScheme | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);

  // 切换选中显示器时清空上一次测试结果提示
  const selectedDisplayId = selectedDisplay?.id;
  useEffect(() => {
    if (selectedDisplayId === undefined) return;
    setTestResult(null);
  }, [selectedDisplayId]);

  const handleSaveScheme = useCallback(async (): Promise<boolean> => {
    if (!selectedDisplay) return false;
    const parsed = parseFormPortInputs();
    if (!parsed) return false;
    refs.mutationEpochRef.current += 1;
    const reqSeq = ++refs.reqSeqRef.current;
    setSavingScheme(true);
    try {
      const next = await api.upsertDisplayScheme(selectedDisplay.id, {
        name: parsed.name || undefined,
        protocol: parsed.protocol,
        vcp_code: parsed.vcpCode,
        value: parsed.value,
      });
      syncWorkbenchSilently();
      if (!refs.mountedRef.current || reqSeq !== refs.reqSeqRef.current) return true;
      applyLocalMutationState(next);
      markFormSaved();
      toast({
        title: t('displays.notice.scheme_saved', 'Input port saved and active'),
        tone: 'success',
        duration: 2400,
      });
      return true;
    } catch (err) {
      const msg = notifyActionError(err, 'displays.saveScheme');
      if (refs.mountedRef.current) setPortFormError(msg);
      return false;
    } finally {
      if (refs.mountedRef.current) setSavingScheme(false);
    }
  }, [
    refs,
    selectedDisplay,
    parseFormPortInputs,
    markFormSaved,
    setPortFormError,
    applyLocalMutationState,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  ]);

  const presentTestInputError = useCallback(
    (displayId: DisplayID, err: unknown) => {
      const msg = extractErrorMessage(err);
      const copyText = buildErrorCopyText(err, 'displays.testInput');
      const diag = extractDiagnostic(err);
      const rawDetail = diag?.detail?.trim();
      const detail = rawDetail && rawDetail !== msg.trim() ? rawDetail : undefined;
      if (refs.selectedDisplayIdRef.current === displayId) {
        setTestResult({
          display_id: displayId,
          state: 'failed',
          message: msg,
          detail,
        });
      }
      toast({
        title: msg,
        description: detail,
        tone: 'danger',
        copyText,
        duration: 5000,
      });
    },
    [refs, toast],
  );

  // 合并表单输入测试与已保存方案测试的公共请求流程
  const runTestInput = useCallback(
    async (
      displayId: DisplayID,
      key: string,
      payload: Parameters<typeof api.testDisplayInput>[1],
    ) => {
      setTestingKey(key);
      setTestResult(null);
      try {
        const resp = await api.testDisplayInput(displayId, payload);
        const feedback = normalizeTestInputFeedback(
          { ...resp, display_id: resp.display_id || displayId },
          t('displays.test_done', 'Input test completed'),
        );
        if (feedback.state === 'confirmed') {
          syncWorkbenchSilently();
        }
        if (!refs.mountedRef.current || refs.selectedDisplayIdRef.current !== displayId) return;
        setTestResult(feedback);
        toast({
          title: feedback.message,
          description: feedback.detail,
          tone:
            feedback.state === 'failed'
              ? 'danger'
              : feedback.state === 'confirmed'
                ? 'success'
                : 'info',
          duration: feedback.state === 'failed' ? 5000 : 4000,
        });
      } catch (err) {
        if (refs.mountedRef.current) {
          presentTestInputError(displayId, err);
        }
      } finally {
        if (refs.mountedRef.current) setTestingKey(null);
      }
    },
    [refs, presentTestInputError, syncWorkbenchSilently, t, toast],
  );

  const handleTestFormInput = useCallback(async () => {
    if (!selectedDisplay) return;
    const parsed = parseFormPortInputs();
    if (!parsed) return;
    await runTestInput(selectedDisplay.id, 'form', {
      protocol: parsed.protocol,
      vcp_code: parsed.vcpCode,
      value: parsed.value,
    });
  }, [selectedDisplay, parseFormPortInputs, runTestInput]);

  const handleTestSavedScheme = useCallback(
    async (scheme: InputScheme) => {
      if (!selectedDisplay) return;
      await runTestInput(selectedDisplay.id, scheme.id, { scheme_id: scheme.id });
    },
    [selectedDisplay, runTestInput],
  );

  const handleConfirmDeleteScheme = useCallback(async () => {
    if (!selectedDisplay || !deletingScheme) return;
    refs.mutationEpochRef.current += 1;
    const reqSeq = ++refs.reqSeqRef.current;
    setDeleteBusy(true);
    try {
      const next = await api.deleteDisplayScheme(selectedDisplay.id, deletingScheme.id);
      syncWorkbenchSilently();
      if (!refs.mountedRef.current || reqSeq !== refs.reqSeqRef.current) return;
      applyLocalMutationState(next);
      setDeletingScheme(null);
      toast({
        title: t('displays.notice.scheme_deleted', 'Input port scheme deleted'),
        tone: 'success',
        duration: 2400,
      });
    } catch (err) {
      notifyActionError(err, 'displays.deleteScheme');
    } finally {
      if (refs.mountedRef.current) setDeleteBusy(false);
    }
  }, [
    refs,
    selectedDisplay,
    deletingScheme,
    applyLocalMutationState,
    syncWorkbenchSilently,
    notifyActionError,
    t,
    toast,
  ]);

  // 跨屏汇总方案引用目标（不再过滤他屏），防止删除方案时遗漏跨屏影响
  const schemeTargetsMap = useMemo(() => {
    const map = new Map<string, string[]>();
    if (!state) return map;
    const seenByScheme = new Map<string, Set<string>>();
    for (const target of state.targets) {
      const targetName = target.name || target.id;
      for (const inp of target.inputs) {
        let seen = seenByScheme.get(inp.scheme_id);
        if (!seen) {
          seen = new Set<string>();
          seenByScheme.set(inp.scheme_id, seen);
        }
        if (seen.has(target.id)) continue;
        seen.add(target.id);
        const list = map.get(inp.scheme_id) ?? [];
        list.push(targetName);
        map.set(inp.scheme_id, list);
      }
    }
    return map;
  }, [state]);

  const schemeTargetRefsMap = useMemo(() => {
    const map = new Map<string, SchemeTargetRef[]>();
    if (!state) return map;
    const displayNameMap = new Map(state.displays.map((d) => [d.id, d.name || d.id]));
    for (const target of state.targets) {
      const targetName = target.name || target.id;
      for (const inp of target.inputs) {
        const list = map.get(inp.scheme_id) ?? [];
        list.push({
          targetId: target.id,
          targetName,
          displayId: inp.display_id,
          displayName: displayNameMap.get(inp.display_id) ?? inp.display_id,
        });
        map.set(inp.scheme_id, list);
      }
    }
    return map;
  }, [state]);

  const targetNameMap = useMemo(() => {
    const map = new Map<TargetID, string>();
    for (const item of state?.targets ?? []) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [state?.targets]);

  return {
    savingScheme,
    testingKey,
    testResult,
    setTestResult,
    deletingScheme,
    setDeletingScheme,
    deleteBusy,
    handleSaveScheme,
    handleTestFormInput,
    handleTestSavedScheme,
    handleConfirmDeleteScheme,
    schemeTargetsMap,
    schemeTargetRefsMap,
    targetNameMap,
  };
}
