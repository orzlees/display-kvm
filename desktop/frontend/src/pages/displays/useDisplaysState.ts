import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useApp } from '../../context/AppContext';
import { api } from '../../lib/api';
import type {
  DisplayCandidateView,
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
  InputProtocol,
  InputScheme,
  TargetID,
} from '../../types/api';
import {
  extractDiagnostic,
  extractErrorMessage,
  mapInputValueBetweenProtocols,
  parseInputValue,
  type QuickPortPreset,
} from '../core/format';
import {
  type DetailTab,
  normalizeTestInputFeedback,
  type SelectionKind,
  type TestInputFeedback,
} from './helpers';

export function useDisplaysState() {
  const {
    daemon,
    loading: appLoading,
    platform,
    t,
    toast,
    reconnect,
    startDaemon,
    startingDaemon,
    setWorkbench,
  } = useApp();

  const [state, setState] = useState<DisplaysStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [probing, setProbing] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [bindingBackendId, setBindingBackendId] = useState<string | null>(null);
  const [savingScheme, setSavingScheme] = useState(false);
  const [testingKey, setTestingKey] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<TestInputFeedback | null>(null);
  const [deletingScheme, setDeletingScheme] = useState<InputScheme | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);

  const [selection, setSelection] = useState<SelectionKind>(null);
  const [detailTab, setDetailTab] = useState<DetailTab>('ports');

  // 候选设备自定义名称缓冲（支持点击前按需改名）
  const [candidateNameDrafts, setCandidateNameDrafts] = useState<Record<string, string>>({});

  // 快捷添加输入端口表单状态（后端强约束 vcp=0x60、lg_input_alt=0，不提供必被拒绝的自定义 VCP 码输入框）
  const [portName, setPortName] = useState('');
  const [portProtocol, setPortProtocol] = useState<InputProtocol>('vcp');
  const [portValue, setPortValue] = useState('15');
  const [portFormError, setPortFormError] = useState('');

  const autoProbedRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const syncSelection = useCallback((next: DisplaysStateResponse) => {
    setSelection((prev) => {
      if (prev?.type === 'display' && next.displays.some((d) => d.id === prev.id)) {
        return prev;
      }
      if (
        prev?.type === 'candidate' &&
        next.candidates.some((c) => !c.claimed && c.backend_id === prev.backendId)
      ) {
        return prev;
      }
      if (next.displays.length > 0) {
        return { type: 'display', id: next.displays[0].id };
      }
      const firstUnclaimed = next.candidates.find((c) => !c.claimed);
      if (firstUnclaimed) {
        return { type: 'candidate', backendId: firstUnclaimed.backend_id };
      }
      return null;
    });
  }, []);

  const syncWorkbenchSilently = useCallback(() => {
    void api
      .getWorkbench()
      .then((wb) => {
        if (mountedRef.current) setWorkbench(wb);
      })
      .catch(() => {});
  }, [setWorkbench]);

  const loadDisplaysAndAutoProbe = useCallback(
    async (signal?: AbortSignal) => {
      setLoadError('');
      try {
        const next = await api.getDisplays(signal);
        if (signal?.aborted || !mountedRef.current) return;
        setState(next);
        setLoadError('');
        syncSelection(next);
        setLoading(false);

        // 连接正常时打开页面自动触发一次非强制探测（命中后端内存缓存时不会重复读写 DDC）
        if (next.connected && !autoProbedRef.current) {
          autoProbedRef.current = true;
          setProbing(true);
          try {
            const probed = await api.probeAllDisplays(false);
            if (!signal?.aborted && mountedRef.current) {
              setState(probed);
              syncSelection(probed);
            }
          } catch {
            // 探测失败不阻塞页面主流程，状态仍保持可编辑
          } finally {
            // 仅要求组件仍处于挂载态即复位探测态；不能因 signal?.aborted 跳过，
            // 否则 effect 重跑中止旧请求后 probing 会永久卡在 true。
            if (mountedRef.current) {
              setProbing(false);
            }
          }
        }
      } catch (err) {
        if (!signal?.aborted && mountedRef.current) {
          const msg = extractErrorMessage(err);
          setLoadError(msg);
          toast({ title: msg, tone: 'danger' });
          setLoading(false);
        }
      }
    },
    [syncSelection, toast],
  );

  const retryLoad = useCallback(async () => {
    setLoading(true);
    await loadDisplaysAndAutoProbe();
  }, [loadDisplaysAndAutoProbe]);

  // 等待应用 bootstrap 完成且后台在线后再拉取显示器状态，避免初始化阶段
  // daemon.connected 从 false 变为 true 触发双次 GET /api/v1/displays 与自动探测竞态。
  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      autoProbedRef.current = false;
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    void loadDisplaysAndAutoProbe(controller.signal);
    return () => controller.abort();
  }, [appLoading, daemon.connected, loadDisplaysAndAutoProbe]);

  const selectedDisplay: DisplayItemView | null = useMemo(() => {
    if (!state || selection?.type !== 'display') return null;
    return state.displays.find((d) => d.id === selection.id) ?? null;
  }, [state, selection]);

  const unclaimedCandidates = useMemo(
    () => (state?.candidates ?? []).filter((c) => !c.claimed),
    [state?.candidates],
  );

  const selectedCandidate: DisplayCandidateView | null = useMemo(() => {
    if (!state || selection?.type !== 'candidate') return null;
    return state.candidates.find((c) => c.backend_id === selection.backendId) ?? null;
  }, [state, selection]);

  // 切换选中显示器时清空上一次测试结果提示
  const selectedDisplayId = selectedDisplay?.id;
  useEffect(() => {
    if (selectedDisplayId === undefined) return;
    setTestResult(null);
    setPortFormError('');
  }, [selectedDisplayId]);

  const handleReprobeAll = useCallback(async () => {
    setProbing(true);
    try {
      const next = await api.probeAllDisplays(true);
      if (!mountedRef.current) return;
      setState(next);
      syncSelection(next);
      syncWorkbenchSilently();
      toast({
        title: t('displays.notice.probed', '已完成全部显示器 DDC 状态探测'),
        tone: 'success',
        duration: 2400,
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) setProbing(false);
    }
  }, [syncSelection, syncWorkbenchSilently, t, toast]);

  const handleScan = useCallback(async () => {
    setScanning(true);
    try {
      const next = await api.scanDisplays(state?.generation || undefined);
      if (!mountedRef.current) return;
      setState(next);
      const unclaimed = next.candidates.filter((c) => !c.claimed);
      toast({
        title: t(
          'devices.notice.scanned',
          { count: next.candidates.length },
          `扫描到 ${next.candidates.length} 台物理显示器`,
        ),
        tone: 'info',
        duration: 2400,
      });
      if (!selection && unclaimed.length > 0) {
        setSelection({ type: 'candidate', backendId: unclaimed[0].backend_id });
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) setScanning(false);
    }
  }, [state?.generation, selection, t, toast]);

  const handleQuickBind = useCallback(
    async (candidate: DisplayCandidateView, existingDisplayId?: DisplayID) => {
      const customName = (
        candidateNameDrafts[candidate.backend_id] ??
        candidate.name ??
        candidate.backend_id
      ).trim();
      const finalName = customName || candidate.name || candidate.backend_id;
      setBindingBackendId(candidate.backend_id);
      try {
        const prevIds = new Set((state?.displays ?? []).map((d) => d.id));
        const next = await api.quickBindDisplay({
          display_id: existingDisplayId,
          backend_id: candidate.backend_id,
          name: finalName,
          generation: state?.generation || undefined,
        });
        if (!mountedRef.current) return;
        setState(next);
        const newlyAdded = existingDisplayId
          ? next.displays.find((d) => d.id === existingDisplayId)
          : (next.displays.find((d) => !prevIds.has(d.id)) ??
            next.displays[next.displays.length - 1]);
        if (newlyAdded) {
          setSelection({ type: 'display', id: newlyAdded.id });
          setDetailTab('ports');
        }
        syncWorkbenchSilently();
        toast({
          title: t(
            'displays.notice.quick_bound',
            { name: finalName },
            `已纳管显示器「${finalName}」`,
          ),
          tone: 'success',
          duration: 2600,
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) setBindingBackendId(null);
      }
    },
    [candidateNameDrafts, state?.displays, state?.generation, syncWorkbenchSilently, t, toast],
  );

  const applyPresetChip = useCallback((preset: QuickPortPreset) => {
    setPortProtocol(preset.protocol);
    setPortValue(String(preset.value));
    setPortName(preset.label.replace(/\s*\(\d+\)$/, ''));
    setPortFormError('');
  }, []);

  const handleProtocolChange = useCallback(
    (next: InputProtocol) => {
      if (next === portProtocol) return;
      const parsed = parseInputValue(portValue);
      if (parsed !== null) {
        const mapped = mapInputValueBetweenProtocols(parsed, portProtocol, next);
        if (mapped !== null) {
          setPortValue(String(mapped));
        }
      } else if (!portValue.trim()) {
        setPortValue(next === 'lg_input_alt' ? '208' : '15');
      }
      setPortProtocol(next);
      setPortFormError('');
    },
    [portProtocol, portValue],
  );

  const parseFormPortInputs = useCallback((): {
    protocol: InputProtocol;
    vcpCode: number;
    value: number;
    name: string;
  } | null => {
    setPortFormError('');
    const parsedVal = parseInputValue(portValue);
    if (parsedVal === null) {
      setPortFormError(
        t('devices.error.input_value', '输入值必须是 1–65535 的十进制或 0x 十六进制整数'),
      );
      return null;
    }
    return {
      protocol: portProtocol,
      vcpCode: portProtocol === 'lg_input_alt' ? 0 : 0x60,
      value: parsedVal,
      name: portName.trim(),
    };
  }, [portName, portProtocol, portValue, t]);

  const handleSaveScheme = useCallback(async () => {
    if (!selectedDisplay) return;
    const parsed = parseFormPortInputs();
    if (!parsed) return;
    setSavingScheme(true);
    try {
      const next = await api.upsertDisplayScheme(selectedDisplay.id, {
        name: parsed.name || undefined,
        protocol: parsed.protocol,
        vcp_code: parsed.vcpCode,
        value: parsed.value,
      });
      if (!mountedRef.current) return;
      setState(next);
      setPortName('');
      syncWorkbenchSilently();
      toast({
        title: t('displays.notice.scheme_saved', '输入端口已保存并生效'),
        tone: 'success',
        duration: 2400,
      });
    } catch (err) {
      const msg = extractErrorMessage(err);
      setPortFormError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      if (mountedRef.current) setSavingScheme(false);
    }
  }, [selectedDisplay, parseFormPortInputs, syncWorkbenchSilently, t, toast]);

  const presentTestInputError = useCallback(
    (displayId: DisplayID, err: unknown) => {
      const msg = extractErrorMessage(err);
      const diag = extractDiagnostic(err);
      const rawDetail = diag?.detail?.trim();
      const detail = rawDetail && rawDetail !== msg.trim() ? rawDetail : undefined;
      setTestResult({
        display_id: displayId,
        state: 'failed',
        message: msg,
        detail,
      });
      toast({
        title: msg,
        description: detail,
        tone: 'danger',
        duration: 5000,
      });
    },
    [toast],
  );

  const handleTestFormInput = useCallback(async () => {
    if (!selectedDisplay) return;
    const parsed = parseFormPortInputs();
    if (!parsed) return;
    setTestingKey('form');
    setTestResult(null);
    try {
      const resp = await api.testDisplayInput(selectedDisplay.id, {
        protocol: parsed.protocol,
        vcp_code: parsed.vcpCode,
        value: parsed.value,
      });
      if (!mountedRef.current) return;
      const feedback = normalizeTestInputFeedback(resp, t('displays.test_done', '输入测试已完成'));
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
      if (feedback.state === 'confirmed') {
        syncWorkbenchSilently();
      }
    } catch (err) {
      if (mountedRef.current) {
        presentTestInputError(selectedDisplay.id, err);
      }
    } finally {
      if (mountedRef.current) setTestingKey(null);
    }
  }, [
    selectedDisplay,
    parseFormPortInputs,
    presentTestInputError,
    syncWorkbenchSilently,
    t,
    toast,
  ]);

  const handleTestSavedScheme = useCallback(
    async (scheme: InputScheme) => {
      if (!selectedDisplay) return;
      setTestingKey(scheme.id);
      setTestResult(null);
      try {
        const resp = await api.testDisplayInput(selectedDisplay.id, { scheme_id: scheme.id });
        if (!mountedRef.current) return;
        const feedback = normalizeTestInputFeedback(
          resp,
          t('displays.test_done', '输入测试已完成'),
        );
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
        if (feedback.state === 'confirmed') {
          syncWorkbenchSilently();
        }
      } catch (err) {
        if (mountedRef.current) {
          presentTestInputError(selectedDisplay.id, err);
        }
      } finally {
        if (mountedRef.current) setTestingKey(null);
      }
    },
    [selectedDisplay, presentTestInputError, syncWorkbenchSilently, t, toast],
  );

  const handleConfirmDeleteScheme = useCallback(async () => {
    if (!selectedDisplay || !deletingScheme) return;
    setDeleteBusy(true);
    try {
      const next = await api.deleteDisplayScheme(selectedDisplay.id, deletingScheme.id);
      if (!mountedRef.current) return;
      setState(next);
      setDeletingScheme(null);
      syncWorkbenchSilently();
      toast({
        title: t('displays.notice.scheme_deleted', '输入端口方案已删除'),
        tone: 'success',
        duration: 2400,
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) setDeleteBusy(false);
    }
  }, [selectedDisplay, deletingScheme, syncWorkbenchSilently, t, toast]);

  const schemeTargetsMap = useMemo(() => {
    const map = new Map<string, string[]>();
    if (!state) return map;
    for (const target of state.targets) {
      for (const inp of target.inputs) {
        if (selectedDisplay && inp.display_id !== selectedDisplay.id) continue;
        const list = map.get(inp.scheme_id) ?? [];
        list.push(target.name || target.id);
        map.set(inp.scheme_id, list);
      }
    }
    return map;
  }, [state, selectedDisplay]);

  const targetNameMap = useMemo(() => {
    const map = new Map<TargetID, string>();
    for (const item of state?.targets ?? []) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [state?.targets]);

  const connected = daemon.connected && (state ? state.connected : true);

  return {
    daemon,
    platform,
    t,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    retryLoad,
    probing,
    scanning,
    bindingBackendId,
    savingScheme,
    testingKey,
    testResult,
    deletingScheme,
    setDeletingScheme,
    deleteBusy,
    selection,
    setSelection,
    detailTab,
    setDetailTab,
    candidateNameDrafts,
    setCandidateNameDrafts,
    portName,
    setPortName,
    portProtocol,
    portValue,
    setPortValue,
    portFormError,
    selectedDisplay,
    unclaimedCandidates,
    selectedCandidate,
    schemeTargetsMap,
    targetNameMap,
    connected,
    handleReprobeAll,
    handleScan,
    handleQuickBind,
    applyPresetChip,
    handleProtocolChange,
    handleSaveScheme,
    handleTestFormInput,
    handleTestSavedScheme,
    handleConfirmDeleteScheme,
  };
}
