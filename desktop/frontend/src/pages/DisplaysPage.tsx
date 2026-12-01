import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Eye,
  Link2,
  Monitor,
  Play,
  Power,
  Radar,
  Search,
  ShieldAlert,
  Sliders,
  Square,
  Wrench,
} from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  EmptyState,
  Modal,
  SegmentedControl,
  Select,
  SkeletonCard,
  Stepper,
} from '../components/ui';
import type { BadgeTone, StepItem } from '../components/ui';
import { useApp } from '../context/AppContext';
import { api } from '../lib/api';
import { reconcileAfterCommitApply } from '../lib/commitSync';
import type {
  DisplayCandidateView,
  DisplayID,
  DisplayItemView,
  DisplayMatchStatus,
  DisplaysStateResponse,
  InputPreset,
  InputProtocol,
  RequestID,
  TargetID,
} from '../types/api';
import { DisplaysCommitModal } from './core/DisplaysCommitModal';
import {
  extractErrorMessage,
  formatHexByte,
  formatShortTime,
  parseInputValue,
  parseVcpCodeInput,
} from './core/format';

type SelectionKind =
  | { type: 'display'; id: DisplayID }
  | { type: 'candidate'; backendId: string }
  | null;

type DetailTab = 'calibrate' | 'trial';

const NEW_TARGET_VALUE = '__new__';
const NEW_DISPLAY_VALUE = '__new__';
const TRIAL_WINDOW_SECONDS = 5;

function matchStatusTone(status: DisplayMatchStatus): BadgeTone {
  switch (status) {
    case 'matched':
      return 'success';
    case 'ambiguous':
      return 'warning';
    case 'missing':
      return 'danger';
    default:
      return 'neutral';
  }
}

function matchStatusLabel(
  status: DisplayMatchStatus,
  t: (k: string, fb?: string) => string,
): string {
  switch (status) {
    case 'matched':
      return t('displays.status.matched', 'Matched');
    case 'ambiguous':
      return t('displays.status.ambiguous', 'Ambiguous');
    case 'missing':
      return t('displays.status.missing', 'Offline');
    default:
      return t('displays.status.unconfirmed', 'Unchecked');
  }
}

export function DisplaysPage() {
  const { daemon, t, toast, reconnect } = useApp();

  const [state, setState] = useState<DisplaysStateResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [scanning, setScanning] = useState(false);
  const [inspecting, setInspecting] = useState(false);
  const [binding, setBinding] = useState(false);
  const [calibrating, setCalibrating] = useState(false);
  const [preparing, setPreparing] = useState(false);
  const [applyingCommit, setApplyingCommit] = useState(false);
  const [queryingCommit, setQueryingCommit] = useState(false);
  const [trialBusy, setTrialBusy] = useState(false);
  const [stoppingTrial, setStoppingTrial] = useState(false);
  const [confirmingTrialKey, setConfirmingTrialKey] = useState<string | null>(null);

  const [selection, setSelection] = useState<SelectionKind>(null);
  const [detailTab, setDetailTab] = useState<DetailTab>('calibrate');
  const [commitModalOpen, setCommitModalOpen] = useState(false);
  const [rebindOpen, setRebindOpen] = useState(false);

  // 绑定表单状态
  const [bindName, setBindName] = useState('');
  const [bindTargetDisplayId, setBindTargetDisplayId] = useState<string>(NEW_DISPLAY_VALUE);
  const [bindBackendId, setBindBackendId] = useState<string>('');
  const [bindConfirmed, setBindConfirmed] = useState(false);

  // 校准表单状态（支持自定义 VCP 特性码与 LG 原生协议）
  const [calProtocol, setCalProtocol] = useState<InputProtocol>('vcp');
  const [calVcpCode, setCalVcpCode] = useState<string>('0x60');
  const [calValue, setCalValue] = useState<string>('15');
  const [calPortName, setCalPortName] = useState<string>('');
  const [calTargetId, setCalTargetId] = useState<string>(NEW_TARGET_VALUE);
  const [calConfirmSave, setCalConfirmSave] = useState(false);
  const [calFormError, setCalFormError] = useState<string>('');

  // 5 秒试切表单与计时状态
  const [trialTargetId, setTrialTargetId] = useState<string>('');
  const [trialStartConfirmed, setTrialStartConfirmed] = useState(false);
  const [trialStepConfirmed, setTrialStepConfirmed] = useState(true);
  const [trialElapsedMs, setTrialElapsedMs] = useState(0);
  const trialTimerRef = useRef<number | null>(null);
  const unmountAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    unmountAbortRef.current = controller;
    return () => controller.abort();
  }, []);

  const loadDisplays = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await api.getDisplays(signal);
      setState(next);
      setSelection((prev) => {
        if (prev?.type === 'display' && next.displays.some((d) => d.id === prev.id)) {
          return prev;
        }
        if (
          prev?.type === 'candidate' &&
          next.candidates.some((c) => c.backend_id === prev.backendId)
        ) {
          return prev;
        }
        if (next.displays.length > 0) {
          return { type: 'display', id: next.displays[0].id };
        }
        if (next.candidates.length > 0) {
          return { type: 'candidate', backendId: next.candidates[0].backend_id };
        }
        return null;
      });
    } catch (err) {
      if (!signal?.aborted) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      }
    } finally {
      if (!signal?.aborted) {
        setLoading(false);
      }
    }
  }, [toast]);

  useEffect(() => {
    const controller = new AbortController();
    void loadDisplays(controller.signal);
    return () => controller.abort();
  }, [loadDisplays, daemon.connected]);

  // 试切 5 秒可视化安全计时条
  useEffect(() => {
    const trialRunning = Boolean(state?.trial?.running) || trialBusy;
    if (!trialRunning) {
      if (trialTimerRef.current !== null) {
        window.clearInterval(trialTimerRef.current);
        trialTimerRef.current = null;
      }
      return;
    }
    const start = Date.now();
    setTrialElapsedMs(0);
    trialTimerRef.current = window.setInterval(() => {
      setTrialElapsedMs(Math.min(TRIAL_WINDOW_SECONDS * 1000, Date.now() - start));
    }, 100);
    return () => {
      if (trialTimerRef.current !== null) {
        window.clearInterval(trialTimerRef.current);
        trialTimerRef.current = null;
      }
    };
  }, [state?.trial?.running, trialBusy]);

  const selectedDisplay: DisplayItemView | null = useMemo(() => {
    if (!state || selection?.type !== 'display') return null;
    return state.displays.find((d) => d.id === selection.id) ?? null;
  }, [state, selection]);

  const selectedCandidate: DisplayCandidateView | null = useMemo(() => {
    if (!state || selection?.type !== 'candidate') return null;
    return state.candidates.find((c) => c.backend_id === selection.backendId) ?? null;
  }, [state, selection]);

  // 切换选中显示器时同步试切目标与重新绑定草稿
  useEffect(() => {
    if (selectedDisplay) {
      setTrialTargetId((prev) =>
        selectedDisplay.mapped_targets.includes(prev)
          ? prev
          : selectedDisplay.mapped_targets[0] || '',
      );
      setBindName(selectedDisplay.name);
      setBindTargetDisplayId(selectedDisplay.id);
      setBindConfirmed(false);
      setRebindOpen(false);
      setCalFormError('');
    }
  }, [selectedDisplay?.id]);

  useEffect(() => {
    if (selectedCandidate) {
      setBindName(selectedCandidate.name || selectedCandidate.backend_id);
      setBindBackendId(selectedCandidate.backend_id);
      setBindTargetDisplayId(NEW_DISPLAY_VALUE);
      setBindConfirmed(false);
    }
  }, [selectedCandidate?.backend_id]);

  const handleScan = useCallback(async () => {
    setScanning(true);
    try {
      const next = await api.scanDisplays(state?.generation || undefined);
      setState(next);
      toast({
        title: t(
          'devices.notice.scanned',
          { count: next.candidates.length },
          `Found ${next.candidates.length} candidate display(s).`,
        ),
        tone: 'info',
      });
      if (!selection && next.candidates.length > 0) {
        const unclaimed = next.candidates.find((c) => !c.claimed) ?? next.candidates[0];
        setSelection({ type: 'candidate', backendId: unclaimed.backend_id });
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setScanning(false);
    }
  }, [state?.generation, selection, t, toast]);

  const handleInspect = useCallback(
    async (displayId: DisplayID) => {
      setInspecting(true);
      try {
        const resp = await api.inspectDisplay(displayId, {
          generation: state?.generation || undefined,
        });
        setState(resp.state);
        toast({
          title: t('devices.notice.inspected', 'Display identity and capabilities read.'),
          tone: 'success',
          duration: 2400,
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setInspecting(false);
      }
    },
    [state?.generation, t, toast],
  );

  const handleBind = useCallback(
    async (backendId: string, displayId?: DisplayID) => {
      if (!state) return;
      const trimmedName = bindName.trim();
      if (!trimmedName || !backendId || !bindConfirmed) {
        toast({
          title: t('devices.error.bind_fields', 'Provide a display name and confirm the physical device.'),
          tone: 'warning',
        });
        return;
      }
      setBinding(true);
      try {
        const next = await api.bindDisplay({
          generation: state.generation,
          display_id: displayId || undefined,
          name: trimmedName,
          backend_id: backendId,
          confirmed: true,
        });
        setState(next);
        setRebindOpen(false);
        setBindConfirmed(false);
        if (next.commit) {
          setCommitModalOpen(true);
        }
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setBinding(false);
      }
    },
    [state, bindName, bindConfirmed, t, toast],
  );

  const applyPreset = useCallback((preset: InputPreset) => {
    setCalProtocol(preset.protocol);
    if (preset.protocol === 'vcp') {
      setCalVcpCode(formatHexByte(preset.vcp_code));
    }
    setCalValue(String(preset.value));
    setCalPortName((prev) => (prev.trim() ? prev : preset.label));
    setCalFormError('');
  }, []);

  const handleBeginCalibration = useCallback(async () => {
    if (!state || !selectedDisplay) return;
    setCalFormError('');
    const portName = calPortName.trim();
    if (!portName) {
      setCalFormError(t('devices.error.port_name', 'Enter a port / input name.'));
      return;
    }
    const parsedVal = parseInputValue(calValue);
    if (parsedVal === null) {
      setCalFormError(
        t('devices.error.input_value', 'Input value must be 1–65535 (decimal or 0x hex).'),
      );
      return;
    }
    let vcpCode: number | undefined;
    if (calProtocol === 'vcp') {
      const parsedCode = parseVcpCodeInput(calVcpCode);
      if (parsedCode === null) {
        setCalFormError(
          t('displays.error.vcp_code', 'VCP feature code must be 1–255 (decimal or 0x hex).'),
        );
        return;
      }
      vcpCode = parsedCode;
    }

    setCalibrating(true);
    try {
      const next = await api.beginCalibration(selectedDisplay.id, {
        generation: state.generation,
        target_id: calTargetId === NEW_TARGET_VALUE ? undefined : calTargetId,
        port_name: portName,
        protocol: calProtocol,
        vcp_code: vcpCode,
        value: parsedVal,
      });
      setState(next);
      setCalConfirmSave(false);
      toast({
        title: t('devices.notice.calibration_prepared', 'Calibration preview created.'),
        tone: 'info',
      });
    } catch (err) {
      const msg = extractErrorMessage(err);
      setCalFormError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setCalibrating(false);
    }
  }, [state, selectedDisplay, calPortName, calValue, calProtocol, calVcpCode, calTargetId, t, toast]);

  const handleCancelCalibration = useCallback(async () => {
    try {
      const next = await api.cancelCalibration();
      setState(next);
      setCalConfirmSave(false);
      toast({
        title: t('devices.notice.calibration_cancelled', 'Calibration preview cancelled.'),
        tone: 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    }
  }, [t, toast]);

  const handlePrepareCalibration = useCallback(async () => {
    if (!state?.calibration?.session || !calConfirmSave) return;
    setPreparing(true);
    try {
      const next = await api.prepareCalibration({
        generation: state.generation,
        session_id: state.calibration.session.id,
        confirmed: true,
      });
      setState(next);
      if (next.commit) {
        setCommitModalOpen(true);
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setPreparing(false);
    }
  }, [state, calConfirmSave, toast]);

  const handleApplyCommit = useCallback(async () => {
    if (!state?.commit) return;
    setApplyingCommit(true);
    try {
      const next = await api.applyDisplaysCommit({
        generation: state.generation,
        commit_id: state.commit.id,
        confirmed: true,
      });
      setState(next);
      // 常驻热重载模式下 Apply 即返回 applied 且连接保持在线（0 次重连瞬时完成）；
      // 仅当旧版后台或真实断连时才走有界只读重连与状态查询兜底（绝不重放 Apply）。
      const signal = unmountAbortRef.current?.signal;
      const synced = await reconcileAfterCommitApply({
        commit: next.commit,
        alreadyConnected:
          next.connected &&
          (next.commit?.phase === 'applied' || next.commit?.phase === 'failed'),
        reconnect: () => reconnect({ silent: true }),
        queryCommit: (commitId) => api.queryDisplaysCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestState) {
        setState(synced.latestState);
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({
          title: t('devices.commit_applied', 'Configuration applied.'),
          tone: 'success',
        });
        setCommitModalOpen(false);
        await loadDisplays();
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
      toast({ title: extractErrorMessage(err), tone: 'danger' });
      await loadDisplays();
    } finally {
      setApplyingCommit(false);
    }
  }, [state, reconnect, t, toast, loadDisplays]);

  const handleQueryCommit = useCallback(async () => {
    if (!state?.commit) return;
    setQueryingCommit(true);
    try {
      const signal = unmountAbortRef.current?.signal;
      const synced = await reconcileAfterCommitApply({
        commit: state.commit,
        alreadyConnected: daemon.connected && state.connected,
        forceQuery: true,
        reconnect: () => reconnect({ silent: true }),
        queryCommit: (commitId) => api.queryDisplaysCommit(commitId),
        signal,
      });
      if (signal?.aborted) return;
      if (synced.latestState) {
        setState(synced.latestState);
      }
      if (synced.reconnected && synced.commitPhase === 'applied') {
        toast({
          title: t('devices.commit_applied', 'Configuration applied.'),
          tone: 'success',
        });
        setCommitModalOpen(false);
        await loadDisplays();
      } else if (synced.reconnected && synced.commitPhase === 'failed') {
        toast({
          title: synced.latestCommit?.error?.message || t('devices.commit_failed', 'Commit failed'),
          tone: 'danger',
        });
      } else if (synced.latestState) {
        toast({ title: t('devices.notice.queried', 'Commit status refreshed.'), tone: 'info' });
      } else if (synced.error) {
        toast({ title: extractErrorMessage(synced.error), tone: 'danger' });
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setQueryingCommit(false);
    }
  }, [state?.commit, state?.connected, daemon.connected, reconnect, loadDisplays, t, toast]);

  const handleStartTrial = useCallback(async () => {
    if (!state || !selectedDisplay || !trialTargetId || !trialStartConfirmed) return;
    setTrialBusy(true);
    try {
      const next = await api.startDisplayTrial(selectedDisplay.id, {
        generation: state.generation,
        target_id: trialTargetId,
        confirmed: true,
      });
      setState(next);
      setTrialStartConfirmed(false);
      toast({
        title: t('devices.notice.trial_prepared', 'Single-display trial plan prepared.'),
        tone: 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setTrialBusy(false);
    }
  }, [state, selectedDisplay, trialTargetId, trialStartConfirmed, t, toast]);

  const handleStepTrial = useCallback(async () => {
    if (!state?.trial?.session || !trialStepConfirmed) return;
    setTrialBusy(true);
    try {
      const next = await api.stepDisplayTrial({
        generation: state.generation,
        session_id: state.trial.session.id,
        confirmed: true,
      });
      setState(next);
      toast({
        title: t('devices.notice.trial_returned', 'Trial step returned. Verify the screen.'),
        tone: 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setTrialBusy(false);
    }
  }, [state, trialStepConfirmed, t, toast]);

  const handleStopTrial = useCallback(async () => {
    if (!state?.trial?.session) return;
    setStoppingTrial(true);
    try {
      const next = await api.stopDisplayTrial({
        generation: state.generation,
        session_id: state.trial.session.id,
      });
      setState(next);
      toast({
        title: t('devices.notice.trial_stopped', 'Trial stopped.'),
        tone: 'warning',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setStoppingTrial(false);
    }
  }, [state, t, toast]);

  const handleConfirmTrialPicture = useCallback(
    async (requestId: RequestID, displayId: DisplayID) => {
      const key = `${requestId}/${displayId}`;
      setConfirmingTrialKey(key);
      try {
        const next = await api.confirmDisplayTrial({
          request_id: requestId,
          display_id: displayId,
          confirmed: true,
        });
        setState(next);
        toast({
          title: t('devices.notice.picture_recorded', 'Picture confirmation recorded.'),
          tone: 'success',
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setConfirmingTrialKey(null);
      }
    },
    [t, toast],
  );

  // 计算引导步骤条（Scan -> Bind -> Calibrate -> Commit）
  const stepperItems = useMemo<StepItem[]>(() => {
    const hasScanned = (state?.candidates.length ?? 0) > 0;
    const isMatched = selectedDisplay?.match_status === 'matched';
    const isAmbiguous = selectedDisplay?.match_status === 'ambiguous';
    const hasDiagnostic =
      Boolean(selectedDisplay) && state?.diagnostic?.Display.id === selectedDisplay?.id;
    const hasCalibration = Boolean(state?.calibration);
    const hasCommit = Boolean(state?.commit);
    const commitApplied = state?.commit?.phase === 'applied';

    return [
      {
        id: 'scan',
        label: t('displays.step.scan', 'Scan'),
        status: hasScanned || isMatched ? 'completed' : 'current',
      },
      {
        id: 'bind',
        label: t('displays.step.bind', 'Bind'),
        status: isAmbiguous
          ? 'error'
          : isMatched
            ? 'completed'
            : selectedCandidate || selectedDisplay
              ? 'current'
              : 'upcoming',
      },
      {
        id: 'calibrate',
        label: t('displays.step.calibrate', 'Calibrate'),
        status:
          hasCommit && !commitApplied
            ? 'completed'
            : hasCalibration || hasDiagnostic
              ? 'current'
              : isMatched
                ? 'current'
                : 'upcoming',
      },
      {
        id: 'commit',
        label: t('displays.step.commit', 'Commit'),
        status: commitApplied
          ? 'completed'
          : hasCommit
            ? state?.commit?.phase === 'failed'
              ? 'error'
              : 'current'
            : 'upcoming',
      },
    ];
  }, [state, selectedDisplay, selectedCandidate, t]);

  const targetNameMap = useMemo(() => {
    const map = new Map<TargetID, string>();
    for (const item of state?.targets ?? []) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [state?.targets]);

  const targetOptions = useMemo(() => {
    const opts = [
      {
        value: NEW_TARGET_VALUE,
        label: t('displays.new_target', 'New Target Host'),
      },
    ];
    for (const item of state?.targets ?? []) {
      opts.push({ value: item.id, label: item.name || item.id });
    }
    return opts;
  }, [state?.targets, t]);

  const mappedTargetOptions = useMemo(() => {
    if (!selectedDisplay) return [];
    return selectedDisplay.mapped_targets.map((tid) => ({
      value: tid,
      label: targetNameMap.get(tid) || tid,
    }));
  }, [selectedDisplay, targetNameMap]);

  const displayDiagnostic =
    selectedDisplay && state?.diagnostic?.Display.id === selectedDisplay.id
      ? state.diagnostic
      : null;

  const canCalibrateSelected = Boolean(
    displayDiagnostic &&
      displayDiagnostic.CanCalibrate &&
      !displayDiagnostic.IdentityIssue &&
      !displayDiagnostic.BackendIssue,
  );

  const candidateOptions = useMemo(() => {
    return (state?.candidates ?? []).map((c) => ({
      value: c.backend_id,
      label: `${c.name || c.backend_id} (${c.backend_id})`,
      description: [c.identity.manufacturer, c.identity.serial, c.identity.path]
        .filter(Boolean)
        .join(' · '),
    }));
  }, [state?.candidates]);

  const connected = (daemon.connected && (state ? state.connected : true)) || applyingCommit;

  return (
    <section data-page="displays" className="space-y-5">
      <PageHeader
        title={t('displays.title', 'Displays & Calibration')}
        description={t(
          'displays.subtitle',
          'Scan physical monitors, bind stable identities, calibrate input codes, and run safe trials.',
        )}
        actions={
          <div className="flex items-center gap-2">
            {state?.commit && (
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setCommitModalOpen(true)}
              >
                {t('devices.commit_title', 'Commit Status')}
              </Button>
            )}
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
        }
      />

      {loading ? (
        <div className="grid grid-cols-1 lg:grid-cols-[290px_minmax(0,1fr)] gap-4">
          <SkeletonCard lines={4} />
          <SkeletonCard lines={6} />
        </div>
      ) : !connected ? (
        <EmptyState
          icon={<Power className="h-5 w-5" />}
          title={t('workbench.offline_title', 'Service Offline')}
          description={t(
            'workbench.offline_desc',
            'Connect to displaykvmd before scanning or calibrating physical displays.',
          )}
          action={
            <Button variant="primary" onClick={() => void reconnect().catch(() => {})}>
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
          }
        />
      ) : (
        <>
          {/* 顶部引导步骤条 */}
          <Card padding="sm" subtle>
            <Stepper steps={stepperItems} />
          </Card>

          {/* 未闭环提交横幅 */}
          {state?.commit && state.commit.phase !== 'applied' && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-4 py-2.5">
              <div className="flex items-center gap-2 text-[12.5px] font-medium text-[var(--accent)]">
                <ShieldAlert className="h-4 w-4 shrink-0" aria-hidden="true" />
                <span>
                  {state.commit.can_apply
                    ? t('devices.commit_accepted', 'Prepared commit ready for confirmation.')
                    : t('devices.commit_title', 'Pending configuration commit')}
                  {' · '}
                  <code className="font-mono text-[11.5px]">{state.commit.id}</code>
                </span>
              </div>
              <Button variant="primary" size="sm" onClick={() => setCommitModalOpen(true)}>
                {state.commit.can_apply
                  ? t('displays.commit_apply', 'Review & Apply')
                  : t('devices.commit_query', 'Query Status')}
              </Button>
            </div>
          )}

          {/* 主从左右分栏 */}
          <div className="grid grid-cols-1 lg:grid-cols-[290px_minmax(0,1fr)] gap-4 items-start">
            {/* 左侧主列表：已配置显示器 + 扫描候选 */}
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

                {!state || state.displays.length === 0 ? (
                  <p className="px-2 py-3 text-[12px] text-[var(--text-tertiary)]">
                    {t('displays.empty_title', 'No displays configured yet.')}
                  </p>
                ) : (
                  <div className="space-y-1">
                    {state.displays.map((disp) => {
                      const active = selection?.type === 'display' && selection.id === disp.id;
                      return (
                        <button
                          key={disp.id}
                          type="button"
                          onClick={() => setSelection({ type: 'display', id: disp.id })}
                          className={[
                            'w-full text-left rounded-[var(--radius-md)] px-2.5 py-2 border transition-colors cursor-pointer',
                            active
                              ? 'bg-[var(--accent-soft)] border-[var(--accent-border)]'
                              : 'bg-transparent border-transparent hover:bg-[var(--bg-surface-hover)]',
                          ].join(' ')}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-[13px] font-medium text-[var(--text-primary)] truncate">
                              {disp.name}
                            </span>
                            <Badge tone={matchStatusTone(disp.match_status)} dot size="sm">
                              {matchStatusLabel(disp.match_status, t)}
                            </Badge>
                          </div>
                          <div className="mt-1 flex items-center justify-between gap-2 text-[11px] text-[var(--text-tertiary)]">
                            <span className="truncate font-mono">
                              {disp.identity.serial || disp.identity.manufacturer || disp.id}
                            </span>
                            <span className="shrink-0 tabular-nums">
                              {t(
                                'targets.mapped_count',
                                { count: disp.mapped_targets.length },
                                `${disp.mapped_targets.length} mapped`,
                              )}
                            </span>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </Card>

              <Card padding="sm" className="space-y-2">
                <div className="flex items-center justify-between px-1.5 py-1">
                  <span className="text-[12px] font-semibold uppercase tracking-[0.04em] text-[var(--text-tertiary)]">
                    {t('displays.candidates', 'Scanned Candidates')}
                  </span>
                  <Badge tone="neutral" size="sm">
                    {state?.candidates.length ?? 0}
                  </Badge>
                </div>

                {!state || state.candidates.length === 0 ? (
                  <p className="px-2 py-2.5 text-[12px] text-[var(--text-tertiary)] leading-relaxed">
                    {t('devices.empty_scan', 'Run Scan Displays to discover connected hardware.')}
                  </p>
                ) : (
                  <div className="space-y-1">
                    {state.candidates.map((cand) => {
                      const active =
                        selection?.type === 'candidate' && selection.backendId === cand.backend_id;
                      return (
                        <button
                          key={cand.backend_id}
                          type="button"
                          onClick={() =>
                            setSelection({ type: 'candidate', backendId: cand.backend_id })
                          }
                          className={[
                            'w-full text-left rounded-[var(--radius-md)] px-2.5 py-2 border transition-colors cursor-pointer',
                            active
                              ? 'bg-[var(--accent-soft)] border-[var(--accent-border)]'
                              : 'bg-transparent border-transparent hover:bg-[var(--bg-surface-hover)]',
                          ].join(' ')}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-[13px] font-medium text-[var(--text-primary)] truncate">
                              {cand.name || cand.backend_id}
                            </span>
                            <Badge tone={cand.claimed ? 'neutral' : 'accent'} size="sm">
                              {cand.claimed
                                ? t('displays.status.matched', 'Bound')
                                : t('displays.bind', 'Bind')}
                            </Badge>
                          </div>
                          <div className="mt-1 text-[11px] font-mono text-[var(--text-tertiary)] truncate">
                            {[cand.identity.manufacturer, cand.identity.serial, cand.backend_id]
                              .filter(Boolean)
                              .join(' · ')}
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </Card>
            </div>

            {/* 右侧详情工作区 */}
            <div className="min-w-0 space-y-4">
              {selectedCandidate ? (
                /* 候选物理设备手动绑定面板（绝不自动合并歧义设备） */
                <Card padding="lg" data-testid="candidate-bind-panel" className="space-y-4">
                  <CardHeader
                    className="mb-0"
                    title={
                      <span className="inline-flex items-center gap-2">
                        <Link2 className="h-4 w-4 text-[var(--accent)]" aria-hidden="true" />
                        <span>{t('displays.bind', 'Bind Scanned Display')}</span>
                      </span>
                    }
                    description={t(
                      'devices.candidate_identity',
                      'Verify physical identity before binding. Ambiguous devices are never auto-merged.',
                    )}
                  />

                  <div className="grid grid-cols-2 sm:grid-cols-3 gap-2.5 rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] p-3 text-[12px]">
                    <div>
                      <div className="text-[var(--text-tertiary)]">Backend ID</div>
                      <div className="font-mono text-[var(--text-primary)] truncate" data-selectable="true">
                        {selectedCandidate.backend_id}
                      </div>
                    </div>
                    <div>
                      <div className="text-[var(--text-tertiary)]">Manufacturer</div>
                      <div className="font-mono text-[var(--text-primary)] truncate">
                        {selectedCandidate.identity.manufacturer || '—'}
                      </div>
                    </div>
                    <div>
                      <div className="text-[var(--text-tertiary)]">Serial</div>
                      <div className="font-mono text-[var(--text-primary)] truncate">
                        {selectedCandidate.identity.serial || '—'}
                      </div>
                    </div>
                    <div>
                      <div className="text-[var(--text-tertiary)]">Product Code</div>
                      <div className="font-mono text-[var(--text-primary)] truncate">
                        {selectedCandidate.identity.product_code || '—'}
                      </div>
                    </div>
                    <div className="col-span-2">
                      <div className="text-[var(--text-tertiary)]">Path</div>
                      <div className="font-mono text-[var(--text-primary)] truncate" data-selectable="true">
                        {selectedCandidate.identity.path || '—'}
                      </div>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label
                        htmlFor="bind-display-name"
                        className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                      >
                        {t('devices.display_name', 'Display Name')}
                      </label>
                      <input
                        id="bind-display-name"
                        type="text"
                        className="dk-input"
                        value={bindName}
                        onChange={(ev) => setBindName(ev.target.value)}
                        placeholder={t('devices.display_name_placeholder', 'e.g. Left Studio Monitor')}
                      />
                    </div>

                    <Select
                      label={t('displays.rebind', 'Binding Target')}
                      value={bindTargetDisplayId}
                      onChange={setBindTargetDisplayId}
                      options={[
                        {
                          value: NEW_DISPLAY_VALUE,
                          label: t('displays.bind_as_new', 'Bind as new display'),
                        },
                        ...(state?.displays ?? []).map((d) => ({
                          value: d.id,
                          label: `${t('displays.rebind', 'Rebind')}: ${d.name} (${matchStatusLabel(d.match_status, t)})`,
                        })),
                      ]}
                    />
                  </div>

                  <label className="flex items-start gap-2.5 cursor-pointer select-none rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3">
                    <input
                      type="checkbox"
                      checked={bindConfirmed}
                      onChange={(ev) => setBindConfirmed(ev.target.checked)}
                      className="mt-0.5 h-4 w-4 accent-[var(--accent)] cursor-pointer"
                    />
                    <span className="text-[12.5px] text-[var(--text-primary)] leading-relaxed">
                      {t(
                        'devices.bind_confirmation',
                        'I have verified this physical monitor matches the selected hardware candidate.',
                      )}
                    </span>
                  </label>

                  <div className="flex items-center justify-end gap-2">
                    <Button
                      variant="primary"
                      loading={binding}
                      disabled={!state?.can_bind || !bindConfirmed || !bindName.trim()}
                      icon={<Link2 className="h-3.5 w-3.5" />}
                      onClick={() =>
                        void handleBind(
                          selectedCandidate.backend_id,
                          bindTargetDisplayId === NEW_DISPLAY_VALUE ? undefined : bindTargetDisplayId,
                        )
                      }
                    >
                      {t('devices.bind_preview', 'Prepare Binding')}
                    </Button>
                  </div>
                </Card>
              ) : selectedDisplay ? (
                /* 已配置显示器详情：诊断 + 校准 / 5秒分步试切 */
                <>
                  <Card padding="md" className="space-y-4">
                    <div className="flex flex-wrap items-start justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2 flex-wrap">
                          <Monitor className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" aria-hidden="true" />
                          <h2 className="text-[16px] font-semibold tracking-[-0.01em] text-[var(--text-primary)] truncate">
                            {selectedDisplay.name}
                          </h2>
                          <Badge tone={matchStatusTone(selectedDisplay.match_status)} dot>
                            {matchStatusLabel(selectedDisplay.match_status, t)}
                          </Badge>
                        </div>
                        <p className="mt-1 text-[12px] font-mono text-[var(--text-tertiary)]">
                          {selectedDisplay.id}
                          {selectedDisplay.identity.manufacturer
                            ? ` · ${selectedDisplay.identity.manufacturer}`
                            : ''}
                          {selectedDisplay.identity.serial
                            ? ` · SN ${selectedDisplay.identity.serial}`
                            : ''}
                        </p>
                      </div>

                      <div className="flex items-center gap-2 shrink-0">
                        {(state?.candidates.length ?? 0) > 0 && (
                          <Button
                            variant="secondary"
                            size="sm"
                            icon={<Link2 className="h-3.5 w-3.5" />}
                            onClick={() => {
                              setBindName(selectedDisplay.name);
                              setBindBackendId(state?.candidates[0]?.backend_id || '');
                              setBindConfirmed(false);
                              setRebindOpen(true);
                            }}
                          >
                            {t('displays.rebind', 'Rebind')}
                          </Button>
                        )}
                        <Button
                          variant="secondary"
                          size="sm"
                          loading={inspecting}
                          icon={<Search className="h-3.5 w-3.5" />}
                          onClick={() => void handleInspect(selectedDisplay.id)}
                        >
                          {t('displays.inspect', 'Inspect Display')}
                        </Button>
                      </div>
                    </div>

                    {/* 歧义 / 离线告警（严禁自动合并，提示显式重绑） */}
                    {selectedDisplay.match_status === 'ambiguous' && (
                      <div className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3.5 py-2.5 text-[12.5px] text-[var(--warning)]">
                        <div className="flex items-center gap-2">
                          <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
                          <span>
                            {selectedDisplay.diagnostic?.message ||
                              t(
                                'error.identity_ambiguous',
                                'Display identity is ambiguous. Manually bind to a specific scanned candidate.',
                              )}
                          </span>
                        </div>
                        {(state?.candidates.length ?? 0) > 0 && (
                          <Button
                            variant="secondary"
                            size="sm"
                            onClick={() => {
                              setBindName(selectedDisplay.name);
                              setBindBackendId(state?.candidates[0]?.backend_id || '');
                              setBindConfirmed(false);
                              setRebindOpen(true);
                            }}
                          >
                            {t('displays.rebind', 'Manual Rebind')}
                          </Button>
                        )}
                      </div>
                    )}

                    {/* 诊断结果摘要 */}
                    {displayDiagnostic && (
                      <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5 rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] p-3 text-[12px]">
                        <div>
                          <div className="text-[var(--text-tertiary)]">
                            {t('devices.capabilities', 'Capabilities')}
                          </div>
                          <div className="mt-0.5 font-medium text-[var(--text-primary)]">
                            {displayDiagnostic.Capabilities.protocols?.length
                              ? displayDiagnostic.Capabilities.protocols.join(', ')
                              : t('devices.capabilities_empty', 'Not reported')}
                          </div>
                        </div>
                        <div>
                          <div className="text-[var(--text-tertiary)]">
                            {t('devices.current_readback', 'Current Readback')}
                          </div>
                          <div className="mt-0.5 font-mono text-[var(--text-primary)] tabular-nums">
                            {displayDiagnostic.Observation &&
                            typeof displayDiagnostic.Observation.value === 'number'
                              ? `${displayDiagnostic.Observation.value} (${formatShortTime(displayDiagnostic.Observation.observed_at)})`
                              : t('common.unknown', 'Unknown')}
                          </div>
                        </div>
                        <div>
                          <div className="text-[var(--text-tertiary)]">
                            {t('displays.calibrate', 'Calibration')}
                          </div>
                          <div className="mt-0.5">
                            <Badge tone={canCalibrateSelected ? 'success' : 'warning'} size="sm">
                              {canCalibrateSelected
                                ? t('workbench.ready', 'Ready')
                                : t('workbench.blocked', 'Needs Attention')}
                            </Badge>
                          </div>
                        </div>
                      </div>
                    )}

                    {/* 详情子页签切换：输入校准 / 5 秒分步试切 */}
                    <SegmentedControl<DetailTab>
                      value={detailTab}
                      onChange={setDetailTab}
                      ariaLabel={t('devices.steps', 'Display actions')}
                      options={[
                        {
                          value: 'calibrate',
                          label: t('displays.calibrate', 'Calibrate Input'),
                          icon: <Sliders className="h-3.5 w-3.5" />,
                        },
                        {
                          value: 'trial',
                          label: t('displays.trial', 'Safe Trial'),
                          icon: <Play className="h-3.5 w-3.5" />,
                        },
                      ]}
                    />
                  </Card>

                  {detailTab === 'calibrate' ? (
                    <Card padding="lg" data-testid="calibration-panel" className="space-y-4">
                      <CardHeader
                        className="mb-0"
                        title={t('devices.calibration_title', 'Calibrate Input Port')}
                        description={t(
                          'devices.calibration_hint',
                          'Choose a preset or enter a custom standard VCP code / LG native code, preview evidence, then confirm commit.',
                        )}
                      />

                      {!displayDiagnostic ? (
                        <EmptyState
                          compact
                          icon={<Wrench className="h-5 w-5" />}
                          title={t('devices.inspect_current', 'Inspect display before calibrating')}
                          description={t(
                            'devices.diagnostic_empty',
                            'Read hardware identity and capabilities first; inspection does not switch inputs.',
                          )}
                          action={
                            <Button
                              variant="primary"
                              size="sm"
                              loading={inspecting}
                              onClick={() => void handleInspect(selectedDisplay.id)}
                            >
                              {t('displays.inspect', 'Inspect Display')}
                            </Button>
                          }
                        />
                      ) : !canCalibrateSelected ? (
                        <div className="rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] p-3.5 text-[12.5px] text-[var(--warning)]">
                          {displayDiagnostic.IdentityIssue?.message ||
                            displayDiagnostic.BackendIssue?.message ||
                            t(
                              'devices.error.calibration_identity',
                              'Resolve display identity or backend issue before calibrating.',
                            )}
                        </div>
                      ) : (
                        <div className="space-y-4">
                          {/* 快捷输入口预设（DP1 / DP2 / HDMI1 / HDMI2 / USB-C 等） */}
                          {(state?.input_presets.length ?? 0) > 0 && (
                            <div className="space-y-1.5">
                              <div className="text-[12px] font-medium text-[var(--text-secondary)]">
                                {t('displays.presets', 'Quick Input Presets')}
                              </div>
                              <div className="flex flex-wrap gap-1.5">
                                {state!.input_presets.map((preset) => {
                                  const isSelectedPreset =
                                    calProtocol === preset.protocol &&
                                    parseVcpCodeInput(calVcpCode) === preset.vcp_code &&
                                    parseInputValue(calValue) === preset.value;
                                  return (
                                    <button
                                      key={preset.id}
                                      type="button"
                                      onClick={() => applyPreset(preset)}
                                      className={[
                                        'px-2.5 py-1 rounded-[var(--radius-pill)] border text-[12px] font-medium transition-colors cursor-pointer',
                                        isSelectedPreset
                                          ? 'bg-[var(--accent-soft)] border-[var(--accent)] text-[var(--accent)]'
                                          : 'bg-[var(--bg-surface-subtle)] border-[var(--border-default)] text-[var(--text-secondary)] hover:text-[var(--text-primary)] hover:border-[var(--border-strong)]',
                                      ].join(' ')}
                                    >
                                      {preset.label}
                                      <span className="ml-1 font-mono text-[11px] opacity-75">
                                        ({preset.value})
                                      </span>
                                    </button>
                                  );
                                })}
                              </div>
                            </div>
                          )}

                          {/* 输入协议切换（标准 VCP vs LG 原生） */}
                          <div className="space-y-1.5">
                            <div className="text-[12.5px] font-medium text-[var(--text-secondary)]">
                              {t('displays.protocol', 'Input Protocol')}
                            </div>
                            <SegmentedControl<InputProtocol>
                              value={calProtocol}
                              onChange={(nextProto) => {
                                setCalProtocol(nextProto);
                                setCalFormError('');
                              }}
                              ariaLabel={t('displays.protocol', 'Input Protocol')}
                              options={[
                                {
                                  value: 'vcp',
                                  label: t('devices.protocol_vcp', 'Standard DDC/CI (VCP)'),
                                },
                                {
                                  value: 'lg_input_alt',
                                  label: t('devices.protocol_lg', 'LG Native Alt'),
                                },
                              ]}
                            />
                          </div>

                          {/* 自定义 VCP 码 + 输入值 + 端口名 + 目标主机 */}
                          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                            {calProtocol === 'vcp' && (
                              <div>
                                <label
                                  htmlFor="cal-vcp-code"
                                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                                >
                                  {t('displays.custom_vcp', 'VCP Feature Code')}
                                </label>
                                <input
                                  id="cal-vcp-code"
                                  type="text"
                                  className="dk-input font-mono"
                                  value={calVcpCode}
                                  onChange={(ev) => {
                                    setCalVcpCode(ev.target.value);
                                    setCalFormError('');
                                  }}
                                  placeholder="0x60 or 0xF4"
                                />
                              </div>
                            )}

                            <div>
                              <label
                                htmlFor="cal-input-value"
                                className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                              >
                                {t('displays.input_value', 'Input Value')}
                              </label>
                              <input
                                id="cal-input-value"
                                type="text"
                                className="dk-input font-mono"
                                value={calValue}
                                onChange={(ev) => {
                                  setCalValue(ev.target.value);
                                  setCalFormError('');
                                }}
                                placeholder={t('devices.input_value_placeholder', 'Decimal or 0x hex')}
                              />
                            </div>

                            <div>
                              <label
                                htmlFor="cal-port-name"
                                className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                              >
                                {t('displays.port_name', 'Port / Input Name')}
                              </label>
                              <input
                                id="cal-port-name"
                                type="text"
                                className="dk-input"
                                value={calPortName}
                                onChange={(ev) => {
                                  setCalPortName(ev.target.value);
                                  setCalFormError('');
                                }}
                                placeholder={t('devices.port_name_placeholder', 'e.g. Work Laptop · USB-C')}
                              />
                            </div>

                            <Select
                              label={t('displays.target_host', 'Target Host')}
                              value={calTargetId}
                              onChange={setCalTargetId}
                              options={targetOptions}
                            />
                          </div>

                          {calFormError && (
                            <p className="text-[12px] text-[var(--danger)]">{calFormError}</p>
                          )}

                          <div className="flex items-center justify-end gap-2">
                            <Button
                              variant="primary"
                              loading={calibrating}
                              onClick={() => void handleBeginCalibration()}
                            >
                              {t('devices.calibration_preview', 'Preview Calibration')}
                            </Button>
                          </div>
                        </div>
                      )}

                      {/* 活跃的校准预览证据卡片 -> 进入两阶段 Prepare & Commit Modal */}
                      {state?.calibration?.evidence &&
                        state.calibration.evidence.display_id === selectedDisplay.id && (
                          <div
                            data-testid="calibration-preview-card"
                            className="rounded-[var(--radius-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)]/35 p-4 space-y-3"
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="text-[13px] font-semibold text-[var(--text-primary)]">
                                {t('devices.calibration_check', 'Review Calibration Preview')}
                              </span>
                              <Badge tone="accent" size="sm">
                                {state.calibration.evidence.basis}
                              </Badge>
                            </div>

                            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-[12px]">
                              <div>
                                <div className="text-[var(--text-tertiary)]">
                                  {t('displays.port_name', 'Port')}
                                </div>
                                <div className="font-medium text-[var(--text-primary)]">
                                  {state.calibration.evidence.port_name}
                                </div>
                              </div>
                              <div>
                                <div className="text-[var(--text-tertiary)]">
                                  {t('displays.protocol', 'Protocol')}
                                </div>
                                <div className="font-mono text-[var(--text-primary)]">
                                  {state.calibration.evidence.scheme.protocol}
                                </div>
                              </div>
                              <div>
                                <div className="text-[var(--text-tertiary)]">
                                  {t('displays.custom_vcp', 'VCP Code')}
                                </div>
                                <div className="font-mono text-[var(--text-primary)]">
                                  {state.calibration.evidence.scheme.protocol === 'vcp' &&
                                  typeof state.calibration.evidence.scheme.vcp_code === 'number'
                                    ? formatHexByte(state.calibration.evidence.scheme.vcp_code)
                                    : '—'}
                                </div>
                              </div>
                              <div>
                                <div className="text-[var(--text-tertiary)]">
                                  {t('displays.input_value', 'Value')}
                                </div>
                                <div className="font-mono text-[var(--text-primary)] tabular-nums">
                                  {state.calibration.evidence.scheme.value}
                                </div>
                              </div>
                            </div>

                            <label className="flex items-start gap-2.5 cursor-pointer select-none rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-2.5">
                              <input
                                type="checkbox"
                                checked={calConfirmSave}
                                onChange={(ev) => setCalConfirmSave(ev.target.checked)}
                                className="mt-0.5 h-4 w-4 accent-[var(--accent)] cursor-pointer"
                              />
                              <span className="text-[12px] text-[var(--text-primary)]">
                                {t(
                                  'devices.calibration_confirmation',
                                  'I verified this port name, protocol, and value and want to prepare saving.',
                                )}
                              </span>
                            </label>

                            <div className="flex items-center justify-end gap-2">
                              <Button
                                variant="secondary"
                                size="sm"
                                onClick={() => void handleCancelCalibration()}
                              >
                                {t('devices.calibration_cancel', 'Cancel Preview')}
                              </Button>
                              <Button
                                variant="primary"
                                size="sm"
                                loading={preparing}
                                disabled={!state.calibration.can_save || !calConfirmSave}
                                onClick={() => void handlePrepareCalibration()}
                              >
                                {t('devices.save_preview', 'Prepare Commit')}
                              </Button>
                            </div>
                          </div>
                        )}

                      {/* 已保存校准记录 */}
                      {selectedDisplay.calibrations.length > 0 && (
                        <div className="pt-2 border-t border-[var(--border-subtle)] space-y-2">
                          <div className="text-[12px] font-medium text-[var(--text-secondary)]">
                            {t('devices.recorded_names', 'Saved Calibrations')}
                          </div>
                          <div className="flex flex-wrap gap-2">
                            {selectedDisplay.calibrations.map((cal, idx) => (
                              <Badge key={`${cal.target_id}-${idx}`} tone="neutral" size="sm">
                                {cal.port_name} ·{' '}
                                {cal.scheme.protocol === 'vcp' && cal.scheme.vcp_code
                                  ? `${formatHexByte(cal.scheme.vcp_code)}=${cal.scheme.value}`
                                  : `LG=${cal.scheme.value}`}
                              </Badge>
                            ))}
                          </div>
                        </div>
                      )}
                    </Card>
                  ) : (
                    /* 5 秒安全试切与一键停止面板 */
                    <Card padding="lg" data-testid="trial-panel" className="space-y-4">
                      <CardHeader
                        className="mb-0"
                        title={t('devices.trial_title', 'Safe Single-Display Trial')}
                        description={t(
                          'devices.return_note',
                          'Ensure you can return using the monitor physical button. Stop cancels unsent steps immediately.',
                        )}
                      />

                      {mappedTargetOptions.length === 0 ? (
                        <EmptyState
                          compact
                          icon={<Play className="h-5 w-5" />}
                          title={t('devices.error.trial_mapping', 'No saved target mapping for this display')}
                          description={t(
                            'devices.trial_note',
                            'Calibrate and save at least one target input mapping before running a trial.',
                          )}
                        />
                      ) : (
                        <div className="space-y-4">
                          <Select
                            label={t('devices.trial_target', 'Trial Target')}
                            value={trialTargetId}
                            onChange={setTrialTargetId}
                            options={mappedTargetOptions}
                            disabled={Boolean(state?.trial && state.trial.can_stop)}
                          />

                          {!state?.trial || state.trial.progress.Stopped || state.trial.progress.Next >= state.trial.progress.Total ? (
                            <div className="space-y-3">
                              <label className="flex items-start gap-2.5 cursor-pointer select-none rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3">
                                <input
                                  type="checkbox"
                                  checked={trialStartConfirmed}
                                  onChange={(ev) => setTrialStartConfirmed(ev.target.checked)}
                                  className="mt-0.5 h-4 w-4 accent-[var(--accent)] cursor-pointer"
                                />
                                <span className="text-[12.5px] text-[var(--text-primary)]">
                                  {t(
                                    'devices.trial_confirmation',
                                    'I know how to switch back using the monitor buttons and confirm starting this trial.',
                                  )}
                                </span>
                              </label>
                              <div className="flex justify-end">
                                <Button
                                  variant="primary"
                                  loading={trialBusy}
                                  disabled={!trialTargetId || !trialStartConfirmed}
                                  icon={<Play className="h-3.5 w-3.5" />}
                                  onClick={() => void handleStartTrial()}
                                >
                                  {t('displays.trial_start', 'Prepare Trial')}
                                </Button>
                              </div>
                            </div>
                          ) : null}

                          {state?.trial && (
                            <div
                              data-testid="active-trial-card"
                              className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-4 space-y-3"
                            >
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <div className="flex items-center gap-2">
                                  <span className="text-[13px] font-semibold text-[var(--text-primary)]">
                                    {t(
                                      'devices.trial_progress',
                                      {
                                        next: state.trial.progress.Next,
                                        total: state.trial.progress.Total,
                                      },
                                      `Step ${state.trial.progress.Next} / ${state.trial.progress.Total}`,
                                    )}
                                  </span>
                                  {state.trial.running && (
                                    <Badge tone="accent" dot pulse size="sm">
                                      {t('workbench.switching', 'Running…')}
                                    </Badge>
                                  )}
                                  {state.trial.progress.Stopped && (
                                    <Badge tone="warning" size="sm">
                                      {t('displays.trial_stop', 'Stopped')}
                                    </Badge>
                                  )}
                                  {state.trial.uncertain && (
                                    <Badge tone="warning" size="sm">
                                      {t('common.unknown', 'Uncertain')}
                                    </Badge>
                                  )}
                                </div>

                                {state.trial.can_stop && (
                                  <Button
                                    variant="danger"
                                    size="sm"
                                    loading={stoppingTrial}
                                    icon={<Square className="h-3 w-3" />}
                                    onClick={() => void handleStopTrial()}
                                  >
                                    {t('displays.trial_stop', 'Stop Trial')}
                                  </Button>
                                )}
                              </div>

                              {/* 5 秒试切进度条 */}
                              <div className="space-y-1">
                                <div className="h-2 w-full rounded-full bg-[var(--bg-control)] overflow-hidden">
                                  <div
                                    className="h-full bg-[var(--accent)] transition-all duration-150"
                                    style={{
                                      width: `${
                                        state.trial.running || trialBusy
                                          ? Math.min(100, (trialElapsedMs / (TRIAL_WINDOW_SECONDS * 1000)) * 100)
                                          : state.trial.progress.Total > 0
                                            ? Math.min(
                                                100,
                                                (state.trial.progress.Next / state.trial.progress.Total) * 100,
                                              )
                                            : 0
                                      }%`,
                                    }}
                                  />
                                </div>
                                {(state.trial.running || trialBusy) && (
                                  <div className="text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
                                    {Math.max(
                                      0,
                                      Math.ceil((TRIAL_WINDOW_SECONDS * 1000 - trialElapsedMs) / 1000),
                                    )}
                                    s / {TRIAL_WINDOW_SECONDS}s
                                  </div>
                                )}
                              </div>

                              {state.trial.can_step && (
                                <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                                  <label className="inline-flex items-center gap-2 text-[12px] text-[var(--text-secondary)] cursor-pointer select-none">
                                    <input
                                      type="checkbox"
                                      checked={trialStepConfirmed}
                                      onChange={(ev) => setTrialStepConfirmed(ev.target.checked)}
                                      className="h-3.5 w-3.5 accent-[var(--accent)] cursor-pointer"
                                    />
                                    <span>{t('devices.next_confirmation', 'Confirm sending next step')}</span>
                                  </label>
                                  <Button
                                    variant="primary"
                                    size="sm"
                                    loading={trialBusy}
                                    disabled={!trialStepConfirmed}
                                    icon={<Play className="h-3.5 w-3.5" />}
                                    onClick={() => void handleStepTrial()}
                                  >
                                    {t('displays.trial_step', 'Send Next Step')}
                                  </Button>
                                </div>
                              )}

                              {/* 逐屏试切结果与人工画面确认 */}
                              {(state.trial.progress.Results?.length ?? 0) > 0 && (
                                <div className="space-y-2 pt-2 border-t border-[var(--border-subtle)]">
                                  {state.trial.progress.Results!.map((sw) =>
                                    sw.displays.map((dr) => {
                                      const obsKey = `${sw.request_id}/${dr.display_id}`;
                                      const observedByHuman = Boolean(state.trial?.observed?.[obsKey]);
                                      const hasSent = Boolean(dr.sent_at);
                                      return (
                                        <div
                                          key={obsKey}
                                          className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] bg-[var(--bg-surface)] border border-[var(--border-subtle)] px-3 py-2 text-[12px]"
                                        >
                                          <div className="flex flex-wrap items-center gap-2">
                                            <Badge
                                              tone={
                                                dr.state === 'confirmed'
                                                  ? 'success'
                                                  : dr.state === 'failed'
                                                    ? 'danger'
                                                    : 'accent'
                                              }
                                              size="sm"
                                              dot
                                            >
                                              {dr.state}
                                            </Badge>
                                            <span className="font-mono text-[var(--text-secondary)] tabular-nums">
                                              target={dr.desired_value}
                                              {dr.observation &&
                                              typeof dr.observation.value === 'number'
                                                ? ` · read=${dr.observation.value}`
                                                : ''}
                                            </span>
                                          </div>
                                          {observedByHuman ? (
                                            <span className="inline-flex items-center gap-1 text-[var(--success)] font-medium">
                                              <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                                              {t('workbench.picture_confirmed', 'Picture Confirmed')}
                                            </span>
                                          ) : hasSent ? (
                                            <Button
                                              variant="secondary"
                                              size="sm"
                                              loading={confirmingTrialKey === obsKey}
                                              icon={<Eye className="h-3 w-3" />}
                                              onClick={() =>
                                                void handleConfirmTrialPicture(
                                                  sw.request_id,
                                                  dr.display_id,
                                                )
                                              }
                                            >
                                              {t('devices.picture_seen', 'I saw the target picture')}
                                            </Button>
                                          ) : null}
                                        </div>
                                      );
                                    }),
                                  )}
                                </div>
                              )}
                            </div>
                          )}
                        </div>
                      )}
                    </Card>
                  )}
                </>
              ) : (
                <EmptyState
                  icon={<Monitor className="h-5 w-5" />}
                  title={t('displays.empty_title', 'No Display Selected')}
                  description={t(
                    'displays.empty_desc',
                    'Click Scan Displays to discover connected monitors and bind stable hardware identities.',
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

          {/* 显式重新绑定弹窗（针对已有显示器或歧义设备） */}
          <Modal
            open={rebindOpen && Boolean(selectedDisplay)}
            onClose={() => setRebindOpen(false)}
            title={t('displays.rebind', 'Rebind Display Identity')}
            description={t(
              'devices.identity_guide',
              'Select the exact physical candidate to bind. Identical models are never auto-merged.',
            )}
            closeLabel={t('common.close', 'Close')}
            footer={
              <>
                <Button variant="secondary" onClick={() => setRebindOpen(false)}>
                  {t('common.cancel', 'Cancel')}
                </Button>
                <Button
                  variant="primary"
                  loading={binding}
                  disabled={!bindBackendId || !bindName.trim() || !bindConfirmed}
                  onClick={() =>
                    selectedDisplay && void handleBind(bindBackendId, selectedDisplay.id)
                  }
                >
                  {t('devices.bind_preview', 'Prepare Binding')}
                </Button>
              </>
            }
          >
            <div className="space-y-3.5">
              <div>
                <label
                  htmlFor="rebind-display-name"
                  className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('devices.display_name', 'Display Name')}
                </label>
                <input
                  id="rebind-display-name"
                  type="text"
                  className="dk-input"
                  value={bindName}
                  onChange={(ev) => setBindName(ev.target.value)}
                />
              </div>

              <Select
                label={t('displays.candidates', 'Scanned Candidate')}
                value={bindBackendId}
                onChange={setBindBackendId}
                options={candidateOptions}
              />

              <label className="flex items-start gap-2.5 cursor-pointer select-none rounded-[var(--radius-md)] border border-[var(--border-default)] p-3">
                <input
                  type="checkbox"
                  checked={bindConfirmed}
                  onChange={(ev) => setBindConfirmed(ev.target.checked)}
                  className="mt-0.5 h-4 w-4 accent-[var(--accent)] cursor-pointer"
                />
                <span className="text-[12.5px] text-[var(--text-primary)]">
                  {t(
                    'devices.bind_confirmation',
                    'I verified this physical monitor matches the selected candidate.',
                  )}
                </span>
              </label>
            </div>
          </Modal>
        </>
      )}

      {/* 两阶段提交确认弹窗（保持挂载于离线分支外，确保断连重启期间可继续查看状态与手动查询） */}
      <DisplaysCommitModal
        open={commitModalOpen}
        commit={state?.commit}
        applying={applyingCommit}
        querying={queryingCommit}
        onClose={() => setCommitModalOpen(false)}
        onApply={() => void handleApplyCommit()}
        onQuery={() => void handleQueryCommit()}
      />
    </section>
  );
}
