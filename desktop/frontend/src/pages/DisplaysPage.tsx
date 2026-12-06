import {
  AlertTriangle,
  Cable,
  CheckCircle2,
  Link2,
  Monitor,
  Play,
  Plus,
  Power,
  Radar,
  RefreshCw,
  Sliders,
  Trash2,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import type { BadgeTone } from '../components/ui';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  ConfirmModal,
  EmptyState,
  SegmentedControl,
  SkeletonCard,
} from '../components/ui';
import { useApp } from '../context/AppContext';
import { api } from '../lib/api';
import type {
  DisplayCandidateView,
  DisplayDiagnosticSnapshot,
  DisplayID,
  DisplayItemView,
  DisplaysStateResponse,
  DisplayTestInputResponse,
  InputProtocol,
  InputScheme,
  TargetID,
} from '../types/api';
import { DisplayVcpPanel } from './core/DisplayVcpStrip';
import {
  BUILT_IN_PORT_PRESETS,
  extractDiagnostic,
  extractErrorMessage,
  formatHexByte,
  formatInputPortValue,
  LG_INPUT_PRESETS,
  mapInputValueBetweenProtocols,
  parseInputValue,
  type QuickPortPreset,
} from './core/format';

type SelectionKind =
  | { type: 'display'; id: DisplayID }
  | { type: 'candidate'; backendId: string }
  | null;

type DetailTab = 'ports' | 'vcp';

interface TestInputFeedback extends DisplayTestInputResponse {
  detail?: string;
}

function normalizeTestInputFeedback(
  resp: DisplayTestInputResponse,
  fallbackMessage: string,
): TestInputFeedback {
  const raw = resp as TestInputFeedback;
  const rawMessage = typeof raw.message === 'string' ? raw.message.trim() : '';
  const rawDetail = typeof raw.detail === 'string' ? raw.detail.trim() : '';
  const detail = rawDetail && rawDetail !== rawMessage ? rawDetail : undefined;
  return {
    ...raw,
    message: rawMessage || detail || fallbackMessage,
    detail: rawMessage ? detail : undefined,
  };
}

function resolveDisplayDiag(
  display: DisplayItemView,
  diagnostics?: Record<DisplayID, DisplayDiagnosticSnapshot>,
): {
  ddcStatus?: string;
  ddcMessage?: string;
  currentInputLabel?: string;
  protocols: string[];
  probed: boolean;
} {
  const snap = diagnostics?.[display.id];
  const ddcStatus = display.ddc_status || snap?.ddc_status;
  const ddcMessage = display.ddc_message || snap?.ddc_message;
  const currentInputLabel = display.current_input_label || snap?.current_input_label;
  const protocols = snap?.protocols?.length
    ? snap.protocols
    : (snap?.diagnostic?.Capabilities?.protocols ?? []);
  const probed = Boolean(ddcStatus || display.probed_at || snap?.probed_at);
  return { ddcStatus, ddcMessage, currentInputLabel, protocols, probed };
}

function ddcBadgeInfo(
  display: DisplayItemView,
  diagnostics: Record<DisplayID, DisplayDiagnosticSnapshot> | undefined,
  probing: boolean,
  t: (k: string, fb?: string) => string,
): { tone: BadgeTone; label: string; detail?: string } {
  if (display.match_status === 'missing') {
    return {
      tone: 'neutral',
      label: t('displays.ddc.disconnected', '未连接'),
      detail: display.diagnostic?.message,
    };
  }
  const { ddcStatus, ddcMessage } = resolveDisplayDiag(display, diagnostics);
  if (ddcStatus === 'ok') {
    return {
      tone: 'success',
      label: t('displays.ddc.ok', 'DDC 正常'),
    };
  }
  if (ddcStatus === 'read_unsupported' || ddcStatus === 'error') {
    return {
      tone: 'warning',
      label: t('displays.ddc.read_unsupported', 'DDC 读回不可用'),
      detail: ddcMessage,
    };
  }
  if (probing) {
    return {
      tone: 'neutral',
      label: t('displays.probing', '探测中…'),
    };
  }
  return {
    tone: 'neutral',
    label: t('displays.ddc.unprobed', '未探测'),
  };
}

function schemeReadableTitle(scheme: InputScheme, t: (k: string, fb?: string) => string): string {
  if (scheme.protocol === 'lg_input_alt') {
    return `${t('displays.scheme_lg_prefix', 'LG 专用')} · ${formatInputPortValue(scheme.value, 'lg_input_alt')}`;
  }
  const code = typeof scheme.vcp_code === 'number' && scheme.vcp_code > 0 ? scheme.vcp_code : 0x60;
  if (code === 0x60) {
    return formatInputPortValue(scheme.value, 'vcp');
  }
  return `VCP ${formatHexByte(code)} = ${scheme.value}`;
}

export function DisplaysPage() {
  const { daemon, platform, t, toast, reconnect, startDaemon, startingDaemon, setWorkbench } =
    useApp();

  const [state, setState] = useState<DisplaysStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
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
      try {
        const next = await api.getDisplays(signal);
        if (signal?.aborted || !mountedRef.current) return;
        setState(next);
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
            if (!signal?.aborted && mountedRef.current) {
              setProbing(false);
            }
          }
        }
      } catch (err) {
        if (!signal?.aborted && mountedRef.current) {
          toast({ title: extractErrorMessage(err), tone: 'danger' });
          setLoading(false);
        }
      }
    },
    [syncSelection, toast],
  );

  useEffect(() => {
    if (!daemon.connected) {
      autoProbedRef.current = false;
    }
    const controller = new AbortController();
    void loadDisplaysAndAutoProbe(controller.signal);
    return () => controller.abort();
  }, [loadDisplaysAndAutoProbe, daemon.connected]);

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

  return (
    <section data-page="displays" className="space-y-5">
      <PageHeader
        title={t('displays.title', 'Displays & Calibration')}
        description={t(
          'displays.subtitle',
          '查看每块显示器的 DDC 通信状态与当前输入口，一键纳管新屏幕、添加并测试端口，或调节单屏画质与音量。',
        )}
        actions={
          connected ? (
            <div className="flex items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                loading={probing}
                disabled={!connected}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
                onClick={() => void handleReprobeAll()}
              >
                {t('displays.reprobe', '重新探测')}
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={scanning}
                disabled={!connected || (state !== null && !state.can_scan)}
                icon={<Radar className="h-3.5 w-3.5" />}
                onClick={() => void handleScan()}
              >
                {scanning
                  ? t('displays.scanning', 'Scanning…')
                  : t('displays.scan', 'Scan Displays')}
              </Button>
            </div>
          ) : undefined
        }
      />

      {loading ? (
        <div className="grid grid-cols-1 lg:grid-cols-[300px_minmax(0,1fr)] gap-4">
          <SkeletonCard lines={4} />
          <SkeletonCard lines={6} />
        </div>
      ) : !connected ? (
        <EmptyState
          icon={<Power className="h-5 w-5" />}
          title={t('workbench.offline_title', 'Service Offline')}
          description={t(
            'workbench.offline_desc',
            '启动 displaykvmd 后台服务后，即可自动探测显示器 DDC 状态与输入口。',
          )}
          action={
            <Button
              variant="primary"
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void startDaemon().catch(() => {})}
            >
              {t('workbench.start_daemon', '一键启动后台服务')}
            </Button>
          }
          secondaryAction={
            <Button variant="secondary" onClick={() => void reconnect().catch(() => {})}>
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
          }
        />
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-[300px_minmax(0,1fr)] gap-4 items-start">
          {/* 左侧：已纳管显示器 + 待纳管物理显示器 */}
          <div className="space-y-4">
            <Card padding="sm" className="space-y-2">
              <div className="flex items-center justify-between px-1.5 py-1">
                <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
                  {t('displays.configured', 'Configured Displays')}
                </span>
                <Badge tone="neutral" size="sm">
                  {state?.displays.length ?? 0}
                </Badge>
              </div>

              {(state?.displays.length ?? 0) === 0 ? (
                <div className="px-2 py-4 text-center text-[12.5px] text-[var(--text-tertiary)]">
                  {t('displays.empty_desc', '点击右上角「扫描显示器」发现并一键纳管物理显示器。')}
                </div>
              ) : (
                <div className="space-y-1.5">
                  {(state?.displays ?? []).map((disp) => {
                    const isSelected = selection?.type === 'display' && selection.id === disp.id;
                    const badge = ddcBadgeInfo(disp, state?.diagnostics, probing, t);
                    const diag = resolveDisplayDiag(disp, state?.diagnostics);
                    return (
                      <button
                        key={disp.id}
                        type="button"
                        data-display-item={disp.id}
                        onClick={() => setSelection({ type: 'display', id: disp.id })}
                        className={[
                          'w-full text-left px-3 py-2.5 rounded-[var(--radius-md)] border transition-colors cursor-pointer space-y-1.5',
                          isSelected
                            ? 'bg-[var(--accent-soft)]/50 border-[var(--accent)] shadow-[var(--shadow-xs)]'
                            : 'bg-[var(--bg-surface)] border-transparent hover:bg-[var(--bg-surface-hover)] hover:border-[var(--border-subtle)]',
                        ].join(' ')}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[13px] font-semibold text-[var(--text-primary)] truncate">
                            {disp.name}
                          </span>
                          <Badge tone={badge.tone} dot size="sm">
                            {badge.label}
                          </Badge>
                        </div>
                        <div className="text-[11.5px] text-[var(--text-secondary)] truncate">
                          {diag.currentInputLabel
                            ? `${t('displays.current_input_prefix', '当前输入：')}${diag.currentInputLabel}`
                            : diag.probed
                              ? t(
                                  'displays.current_input_unreadable',
                                  '当前输入：无法读回（仍可尝试切换）',
                                )
                              : t('displays.current_input_pending', '当前输入：待探测')}
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </Card>

            {/* 未纳管物理显示器：直接一键纳管（0 勾选框，0 弹窗） */}
            {unclaimedCandidates.length > 0 && (
              <Card padding="sm" data-testid="unbound-candidates-card" className="space-y-2">
                <div className="flex items-center justify-between px-1.5 py-1">
                  <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
                    {t('displays.candidates', '发现未纳管显示器')}
                  </span>
                  <Badge tone="accent" size="sm">
                    {unclaimedCandidates.length}
                  </Badge>
                </div>

                <div className="space-y-2">
                  {unclaimedCandidates.map((cand) => {
                    const isSelected =
                      selection?.type === 'candidate' && selection.backendId === cand.backend_id;
                    const busy = bindingBackendId === cand.backend_id;
                    return (
                      <div
                        key={cand.backend_id}
                        data-candidate-item={cand.backend_id}
                        className={[
                          'rounded-[var(--radius-md)] border p-2.5 space-y-2 transition-colors',
                          isSelected
                            ? 'bg-[var(--accent-soft)]/40 border-[var(--accent)]'
                            : 'bg-[var(--bg-surface-subtle)] border-[var(--border-subtle)]',
                        ].join(' ')}
                      >
                        <button
                          type="button"
                          onClick={() =>
                            setSelection({ type: 'candidate', backendId: cand.backend_id })
                          }
                          className="w-full text-left cursor-pointer"
                        >
                          <div className="text-[13px] font-medium text-[var(--text-primary)] truncate">
                            {cand.name || cand.backend_id}
                          </div>
                          <div className="text-[11px] font-mono text-[var(--text-tertiary)] truncate mt-0.5">
                            {[cand.identity.manufacturer, cand.identity.serial, cand.backend_id]
                              .filter(Boolean)
                              .join(' · ')}
                          </div>
                        </button>
                        <Button
                          variant="primary"
                          size="sm"
                          fullWidth
                          loading={busy}
                          disabled={bindingBackendId !== null}
                          icon={<Link2 className="h-3.5 w-3.5" />}
                          onClick={() => void handleQuickBind(cand)}
                        >
                          {t('displays.quick_bind', '一键纳管')}
                        </Button>
                      </div>
                    );
                  })}
                </div>
              </Card>
            )}
          </div>

          {/* 右侧详情区 */}
          <div className="min-w-0 space-y-4">
            {selectedDisplay ? (
              (() => {
                const badge = ddcBadgeInfo(selectedDisplay, state?.diagnostics, probing, t);
                const diag = resolveDisplayDiag(selectedDisplay, state?.diagnostics);
                const idChips = [
                  selectedDisplay.identity.manufacturer,
                  selectedDisplay.identity.product_code,
                  selectedDisplay.identity.serial
                    ? `SN ${selectedDisplay.identity.serial}`
                    : undefined,
                  selectedDisplay.binding?.path || selectedDisplay.identity.path,
                ].filter(Boolean);

                return (
                  <>
                    {/* 选中显示器状态头：显式 DDC 状态 + 当前输入口 + 硬件信息 */}
                    <Card padding="md" className="space-y-3" data-testid="display-detail-header">
                      <div className="flex flex-wrap items-start justify-between gap-3">
                        <div className="min-w-0 space-y-1.5">
                          <div className="flex flex-wrap items-center gap-2">
                            <h2 className="text-[16px] font-semibold text-[var(--text-primary)]">
                              {selectedDisplay.name}
                            </h2>
                            <Badge tone={badge.tone} dot size="sm" data-testid="display-ddc-badge">
                              {badge.label}
                            </Badge>
                          </div>

                          <div
                            data-testid="display-current-input"
                            className="flex flex-wrap items-center gap-2 text-[13px]"
                          >
                            {diag.currentInputLabel ? (
                              <span className="font-medium text-[var(--text-primary)]">
                                {t('displays.current_input_prefix', '当前输入：')}
                                <span className="text-[var(--accent)]">
                                  {diag.currentInputLabel}
                                </span>
                              </span>
                            ) : (
                              <span className="text-[var(--text-secondary)]">
                                {diag.probed
                                  ? t(
                                      'displays.current_input_unreadable',
                                      '当前输入：无法读回（仍可尝试切换）',
                                    )
                                  : t('displays.current_input_pending', '当前输入：待探测')}
                              </span>
                            )}
                          </div>

                          {badge.detail && (
                            <p
                              data-testid="display-ddc-message"
                              className="text-[12px] text-[var(--warning)] flex items-start gap-1.5"
                            >
                              <AlertTriangle
                                className="h-3.5 w-3.5 shrink-0 mt-0.5"
                                aria-hidden="true"
                              />
                              <span>{badge.detail}</span>
                            </p>
                          )}

                          {idChips.length > 0 && (
                            <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                              {idChips.map((chip) => (
                                <span
                                  key={chip}
                                  className="px-2 py-0.5 rounded-[var(--radius-sm)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] text-[11px] font-mono text-[var(--text-tertiary)]"
                                >
                                  {chip}
                                </span>
                              ))}
                            </div>
                          )}
                        </div>

                        <Button
                          variant="secondary"
                          size="sm"
                          loading={probing}
                          icon={<RefreshCw className="h-3.5 w-3.5" />}
                          onClick={() => void handleReprobeAll()}
                        >
                          {t('displays.reprobe', '重新探测')}
                        </Button>
                      </div>

                      {selectedDisplay.match_status === 'ambiguous' && (
                        <div className="rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--warning)] flex items-start gap-2">
                          <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" aria-hidden="true" />
                          <span>
                            {selectedDisplay.diagnostic?.message ||
                              t(
                                'displays.ambiguous_hint',
                                '检测到多台相同型号的显示器，请扫描后选择对应的物理设备重新绑定。',
                              )}
                          </span>
                        </div>
                      )}
                    </Card>

                    {/* 二级菜单：输入端口与测试 | 画质与音量 */}
                    <SegmentedControl<DetailTab>
                      ariaLabel={t('displays.detail_tabs', '显示器配置标签页')}
                      value={detailTab}
                      onChange={setDetailTab}
                      options={[
                        {
                          value: 'ports',
                          label: t('displays.tab.ports', '输入端口与测试'),
                          icon: <Cable className="h-3.5 w-3.5" />,
                        },
                        {
                          value: 'vcp',
                          label: t('displays.tab.vcp', '画质与音量'),
                          icon: <Sliders className="h-3.5 w-3.5" />,
                        },
                      ]}
                    />

                    {detailTab === 'ports' ? (
                      <div className="space-y-4" data-testid="display-ports-tab">
                        {/* 1. 已保存输入端口方案列表：一键测试切换 + 删除（带 ConfirmModal） */}
                        <Card padding="md" className="space-y-3">
                          <CardHeader
                            className="mb-0"
                            title={t('displays.saved_schemes_title', '已配置的输入端口')}
                            description={t(
                              'displays.saved_schemes_desc',
                              '点击「测试切换」可直接验证该输入口是否有效；随后到「目标与分组」中关联电脑即可一键切屏。',
                            )}
                          />

                          {(state?.input_schemes.length ?? 0) === 0 ? (
                            <div className="rounded-[var(--radius-md)] border border-dashed border-[var(--border-default)] bg-[var(--bg-surface-subtle)] px-4 py-4 text-[12.5px] text-[var(--text-secondary)]">
                              {t(
                                'displays.schemes_empty',
                                '尚未添加任何输入端口方案，请在下方点击常用端口预设并一键保存。',
                              )}
                            </div>
                          ) : (
                            <div className="space-y-2" data-testid="saved-schemes-list">
                              {(state?.input_schemes ?? []).map((scheme) => {
                                const usedBy = schemeTargetsMap.get(scheme.id) ?? [];
                                const isTesting = testingKey === scheme.id;
                                return (
                                  <div
                                    key={scheme.id}
                                    data-scheme-row={scheme.id}
                                    className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-2.5"
                                  >
                                    <div className="min-w-0 flex-1 space-y-0.5">
                                      <div className="flex flex-wrap items-center gap-2">
                                        <span className="text-[13.5px] font-semibold text-[var(--text-primary)]">
                                          {schemeReadableTitle(scheme, t)}
                                        </span>
                                        <code className="text-[11px] font-mono text-[var(--text-tertiary)]">
                                          {scheme.id}
                                        </code>
                                        {usedBy.length > 0 && (
                                          <Badge tone="accent" size="sm">
                                            {usedBy.join('、')}
                                          </Badge>
                                        )}
                                      </div>
                                      <div className="text-[11.5px] text-[var(--text-tertiary)] font-mono">
                                        {scheme.protocol === 'lg_input_alt'
                                          ? `lg_input_alt (0x50 / 0xF4) · value=${scheme.value} (0x${scheme.value.toString(16).toUpperCase()})`
                                          : `VCP ${formatHexByte(scheme.vcp_code || 0x60)} · value=${scheme.value}`}
                                      </div>
                                    </div>

                                    <div className="flex items-center gap-2 shrink-0">
                                      <Button
                                        variant="secondary"
                                        size="sm"
                                        loading={isTesting}
                                        disabled={testingKey !== null}
                                        icon={<Play className="h-3.5 w-3.5" />}
                                        onClick={() => void handleTestSavedScheme(scheme)}
                                      >
                                        {t('displays.test_switch', '测试切换')}
                                      </Button>
                                      <Button
                                        variant="ghost"
                                        size="sm"
                                        disabled={deletingScheme !== null}
                                        aria-label={`${t('common.delete', 'Delete')} ${scheme.id}`}
                                        icon={
                                          <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
                                        }
                                        onClick={() => setDeletingScheme(scheme)}
                                      />
                                    </div>
                                  </div>
                                );
                              })}
                            </div>
                          )}

                          {/* 最近一次端口测试结果条 */}
                          {testResult && (
                            <div
                              data-testid="test-input-result"
                              className={[
                                'rounded-[var(--radius-md)] border px-3.5 py-2.5 text-[12.5px] flex flex-wrap items-start justify-between gap-2',
                                testResult.state === 'failed'
                                  ? 'border-[var(--danger-border)] bg-[var(--danger-soft)] text-[var(--danger)]'
                                  : testResult.state === 'confirmed'
                                    ? 'border-[var(--success-border)] bg-[var(--success-soft)] text-[var(--success)]'
                                    : 'border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent)]',
                              ].join(' ')}
                            >
                              <div className="flex items-start gap-1.5 min-w-0 flex-1">
                                {testResult.state === 'confirmed' ? (
                                  <CheckCircle2
                                    className="h-4 w-4 shrink-0 mt-0.5"
                                    aria-hidden="true"
                                  />
                                ) : testResult.state === 'failed' ? (
                                  <AlertTriangle
                                    className="h-4 w-4 shrink-0 mt-0.5"
                                    aria-hidden="true"
                                  />
                                ) : (
                                  <Play
                                    className="h-3.5 w-3.5 shrink-0 mt-0.5"
                                    aria-hidden="true"
                                  />
                                )}
                                <div className="space-y-0.5 min-w-0">
                                  <div>{testResult.message}</div>
                                  {testResult.detail && (
                                    <div
                                      data-testid="test-input-detail"
                                      className="text-[11.5px] opacity-90 break-words"
                                    >
                                      {testResult.detail}
                                    </div>
                                  )}
                                </div>
                              </div>
                              {testResult.current_input_label && (
                                <Badge tone="neutral" size="sm">
                                  {testResult.current_input_label}
                                </Badge>
                              )}
                            </div>
                          )}
                        </Card>

                        {/* 2. 快捷添加输入端口表单（0 勾选框，0 提交弹窗） */}
                        <Card padding="md" className="space-y-4" data-testid="add-port-form">
                          <CardHeader
                            className="mb-0"
                            title={t('displays.add_port_title', '添加输入端口')}
                            description={t(
                              'displays.add_port_desc',
                              '点击下方常用接口一键填充参数，可先测试或直接保存生效。',
                            )}
                          />

                          {/* 协议选择与只读特性码 / 平台支持说明 */}
                          <div className="space-y-2.5 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-3">
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <div className="text-[12px] font-medium text-[var(--text-secondary)]">
                                {t('displays.protocol', '输入协议')}
                              </div>
                              <SegmentedControl<InputProtocol>
                                ariaLabel={t('displays.protocol', '输入协议')}
                                value={portProtocol}
                                onChange={handleProtocolChange}
                                options={[
                                  { value: 'vcp', label: t('devices.protocol_vcp', '标准 DDC/CI') },
                                  {
                                    value: 'lg_input_alt',
                                    label: t('devices.protocol_lg', 'LG 专用协议'),
                                  },
                                ]}
                              />
                            </div>

                            <div
                              data-testid="protocol-guidance"
                              className="space-y-1.5 text-[12px] text-[var(--text-secondary)]"
                            >
                              {portProtocol === 'vcp' ? (
                                <p>
                                  {t(
                                    'displays.protocol_vcp_readonly',
                                    '标准 DDC/CI 固定使用 VCP 0x60 切换输入源；若 LG 显示器切不动，可改试「LG 专用协议」。',
                                  )}
                                </p>
                              ) : (
                                <>
                                  <p>
                                    {t(
                                      'displays.protocol_lg_readonly',
                                      'LG 专用协议自动使用 0x50 / 0xF4（无需手动填写 VCP 码），仅在标准 VCP 0x60 切不动 LG 显示器时选用。',
                                    )}
                                  </p>
                                  <p className="text-[11.5px] text-[var(--text-tertiary)]">
                                    {t(
                                      'displays.lg_platform_support',
                                      '平台支持：Apple Silicon macOS 与 Windows（AMD / NVIDIA）支持；Linux 与 Intel Mac 不支持。',
                                    )}
                                  </p>
                                  {platform === 'linux' && (
                                    <p
                                      data-testid="lg-platform-warning"
                                      className="text-[11.5px] text-[var(--warning)] flex items-start gap-1.5"
                                    >
                                      <AlertTriangle
                                        className="h-3.5 w-3.5 shrink-0 mt-0.5"
                                        aria-hidden="true"
                                      />
                                      <span>
                                        {t(
                                          'displays.lg_platform_linux_warn',
                                          '当前运行环境为 Linux，通常不支持 LG 专用协议（lg_input_alt）。',
                                        )}
                                      </span>
                                    </p>
                                  )}
                                  {diag.protocols.length > 0 &&
                                    !diag.protocols.includes('lg_input_alt') && (
                                      <p
                                        data-testid="lg-display-unsupported-hint"
                                        className="text-[11.5px] text-[var(--warning)] flex items-start gap-1.5"
                                      >
                                        <AlertTriangle
                                          className="h-3.5 w-3.5 shrink-0 mt-0.5"
                                          aria-hidden="true"
                                        />
                                        <span>
                                          {t(
                                            'displays.lg_display_unsupported_hint',
                                            { protocols: diag.protocols.join(', ') },
                                            `当前显示器探测到的协议列表未包含 lg_input_alt（已知协议：${diag.protocols.join(', ')}），当前环境或硬件可能不支持该协议，仍可保存或尝试测试。`,
                                          )}
                                        </span>
                                      </p>
                                    )}
                                </>
                              )}
                            </div>
                          </div>

                          {/* 按协议动态切换常用输入口预设 Chips */}
                          <div className="space-y-1.5">
                            <div className="text-[12px] font-medium text-[var(--text-secondary)]">
                              {portProtocol === 'lg_input_alt'
                                ? t('displays.presets_lg', 'LG 专用输入口预设（0x50 / 0xF4）')
                                : t('displays.presets', '常用输入口预设')}
                            </div>
                            <div className="flex flex-wrap gap-2" data-testid="port-presets-list">
                              {(portProtocol === 'lg_input_alt'
                                ? LG_INPUT_PRESETS
                                : BUILT_IN_PORT_PRESETS
                              ).map((preset) => {
                                const parsedCurrentValue = parseInputValue(portValue);
                                const isActive =
                                  portProtocol === preset.protocol &&
                                  parsedCurrentValue === preset.value;
                                return (
                                  <button
                                    key={preset.id}
                                    type="button"
                                    onClick={() => applyPresetChip(preset)}
                                    className={[
                                      'px-3 py-1.5 rounded-[var(--radius-pill)] border text-[12px] font-medium transition-colors cursor-pointer',
                                      isActive
                                        ? 'bg-[var(--accent-soft)] border-[var(--accent)] text-[var(--accent)]'
                                        : 'bg-[var(--bg-surface)] border-[var(--border-default)] text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--text-primary)]',
                                    ].join(' ')}
                                  >
                                    {preset.label}
                                  </button>
                                );
                              })}
                            </div>
                          </div>

                          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                            <div>
                              <label
                                htmlFor="port-name-input"
                                className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                              >
                                {t('displays.port_name', '端口备注名称（可选）')}
                              </label>
                              <input
                                id="port-name-input"
                                type="text"
                                className="dk-input"
                                placeholder={t(
                                  'devices.port_name_placeholder',
                                  '例如：DisplayPort 1 或 MacBook USB-C',
                                )}
                                value={portName}
                                onChange={(ev) => setPortName(ev.target.value)}
                              />
                            </div>
                            <div>
                              <label
                                htmlFor="port-value-input"
                                className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                              >
                                {t('displays.input_value', '输入值（十进制或 0x 十六进制）')}
                              </label>
                              <input
                                id="port-value-input"
                                type="text"
                                className="dk-input font-mono"
                                placeholder={portProtocol === 'lg_input_alt' ? '208' : '15'}
                                value={portValue}
                                onChange={(ev) => setPortValue(ev.target.value)}
                              />
                            </div>
                          </div>

                          {portFormError && (
                            <div
                              role="alert"
                              className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]"
                            >
                              {portFormError}
                            </div>
                          )}

                          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <Button
                                variant="primary"
                                size="sm"
                                loading={savingScheme}
                                disabled={testingKey !== null}
                                icon={<Plus className="h-3.5 w-3.5" />}
                                onClick={() => void handleSaveScheme()}
                              >
                                {t('displays.add_and_save', '添加并保存')}
                              </Button>
                              <Button
                                variant="secondary"
                                size="sm"
                                loading={testingKey === 'form'}
                                disabled={savingScheme || testingKey !== null}
                                icon={<Play className="h-3.5 w-3.5" />}
                                onClick={() => void handleTestFormInput()}
                              >
                                {t('displays.test_this_input', '测试此输入')}
                              </Button>
                            </div>
                            <span className="text-[12px] text-[var(--text-tertiary)]">
                              {t('displays.switch_back_hint', '切走画面后请使用显示器实体按键切回')}
                            </span>
                          </div>
                        </Card>

                        {selectedDisplay.mapped_targets.length > 0 && (
                          <div className="text-[12px] text-[var(--text-tertiary)] px-1">
                            {t('displays.mapped_targets_label', '已关联电脑目标：')}
                            {selectedDisplay.mapped_targets
                              .map((tid) => targetNameMap.get(tid) || tid)
                              .join('、')}
                          </div>
                        )}
                      </div>
                    ) : (
                      /* Tab 2: 画质与音量（仅作用于当前选中显示器，打开时串行读取并客户端缓存） */
                      <DisplayVcpPanel
                        displayId={selectedDisplay.id}
                        displayName={selectedDisplay.name}
                      />
                    )}
                  </>
                );
              })()
            ) : selectedCandidate ? (
              /* 选中未纳管候选显示器：直接改名并一键纳管（0 勾选框，0 弹窗） */
              <Card padding="md" data-testid="candidate-bind-panel" className="space-y-4">
                <CardHeader
                  className="mb-0"
                  title={selectedCandidate.name || selectedCandidate.backend_id}
                  description={t(
                    'displays.quick_bind_desc',
                    '确认显示名称后点击「一键纳管」，即可立即加入管理并自动探测 DDC 状态。',
                  )}
                />

                <div className="flex flex-wrap items-center gap-1.5">
                  {[
                    selectedCandidate.identity.manufacturer,
                    selectedCandidate.identity.product_code,
                    selectedCandidate.identity.serial
                      ? `SN ${selectedCandidate.identity.serial}`
                      : undefined,
                    selectedCandidate.identity.path || selectedCandidate.backend_id,
                  ]
                    .filter((chip): chip is string => Boolean(chip))
                    .map((chip) => (
                      <span
                        key={chip}
                        className="px-2 py-0.5 rounded-[var(--radius-sm)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] text-[11px] font-mono text-[var(--text-tertiary)]"
                      >
                        {chip}
                      </span>
                    ))}
                </div>

                <div>
                  <label
                    htmlFor="candidate-display-name"
                    className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('devices.display_name', '显示器名称')}
                  </label>
                  <input
                    id="candidate-display-name"
                    type="text"
                    className="dk-input max-w-[360px]"
                    value={
                      candidateNameDrafts[selectedCandidate.backend_id] ??
                      selectedCandidate.name ??
                      selectedCandidate.backend_id
                    }
                    onChange={(ev) =>
                      setCandidateNameDrafts((prev) => ({
                        ...prev,
                        [selectedCandidate.backend_id]: ev.target.value,
                      }))
                    }
                  />
                </div>

                <div className="flex items-center gap-2">
                  <Button
                    variant="primary"
                    loading={bindingBackendId === selectedCandidate.backend_id}
                    disabled={bindingBackendId !== null}
                    icon={<Link2 className="h-3.5 w-3.5" />}
                    onClick={() => void handleQuickBind(selectedCandidate)}
                  >
                    {t('displays.quick_bind', '一键纳管')}
                  </Button>
                </div>
              </Card>
            ) : (
              <EmptyState
                icon={<Monitor className="h-5 w-5" />}
                title={t('displays.empty_title', '尚未配置显示器')}
                description={t(
                  'displays.empty_desc',
                  '点击右上角「扫描显示器」发现已连接的物理显示器并一键纳管。',
                )}
                action={
                  <Button
                    variant="primary"
                    loading={scanning}
                    icon={<Radar className="h-3.5 w-3.5" />}
                    onClick={() => void handleScan()}
                  >
                    {t('displays.scan', 'Scan Displays')}
                  </Button>
                }
              />
            )}
          </div>
        </div>
      )}

      {/* 删除输入端口方案保留安全二次确认弹窗 */}
      <ConfirmModal
        open={deletingScheme !== null}
        onClose={() => setDeletingScheme(null)}
        onConfirm={() => void handleConfirmDeleteScheme()}
        title={t('displays.delete_scheme_title', '删除此输入端口方案？')}
        description={
          deletingScheme
            ? `${schemeReadableTitle(deletingScheme, t)} (${deletingScheme.id})`
            : undefined
        }
        confirmLabel={t('common.delete', 'Delete')}
        cancelLabel={t('common.cancel', 'Cancel')}
        danger
        loading={deleteBusy}
      />
    </section>
  );
}
