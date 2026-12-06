import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Cpu,
  Download,
  Monitor,
  Play,
  RefreshCw,
  WifiOff,
} from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import type { BadgeTone } from '../components/ui';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  EmptyState,
  ErrorState,
  PageSkeleton,
} from '../components/ui';
import { useApp } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { ApiError, api } from '../lib/api';
import type {
  DiagnosticsHealth,
  DiagnosticsStateResponse,
  DisplayID,
  HardwareDiagnostic,
} from '../types/api';
import { buildTimestampedFilename, formatTimestamp } from './ops/formatters';

function healthBadgeTone(health: DiagnosticsHealth): BadgeTone {
  switch (health) {
    case 'healthy':
      return 'success';
    case 'degraded':
      return 'warning';
    default:
      return 'danger';
  }
}

function platformStackLabel(platform: string, unknownLabel: string): string {
  switch (platform) {
    case 'darwin':
      return 'macOS · m1ddc / IOKit';
    case 'windows':
      return 'Windows · DXVA2 + ADL / NVAPI';
    case 'linux':
      return 'Linux · ddcutil + i2c + udev + logind';
    default:
      return platform || unknownLabel;
  }
}

function triggerFileDownload(filename: string, content: string): void {
  const blob = new Blob([content], { type: 'application/json;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  try {
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = filename;
    anchor.style.display = 'none';
    document.body.appendChild(anchor);
    anchor.click();
    document.body.removeChild(anchor);
  } finally {
    URL.revokeObjectURL(url);
  }
}

function hasDisplayIssues(diag: HardwareDiagnostic): boolean {
  return Boolean(diag.BackendIssue || diag.IdentityIssue || diag.CapabilityIssue);
}

export function DiagnosticsPage() {
  const {
    daemon,
    loading: appLoading,
    startDaemon,
    startingDaemon,
    reconnect,
    t,
    locale,
    toast,
  } = useApp();

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string>('');
  const [state, setState] = useState<DiagnosticsStateResponse | null>(null);
  const [runningBackend, setRunningBackend] = useState(false);
  const [runningDisplayId, setRunningDisplayId] = useState<DisplayID | null>(null);
  const [exporting, setExporting] = useState(false);

  const [backendRawOpen, setBackendRawOpen] = useState(false);
  const [expandedDisplays, setExpandedDisplays] = useState<Record<string, boolean>>({});

  const loadDiagnostics = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const resp = await api.getDiagnostics();
      setState(resp);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setLoadError(msg);
      toast({ title: msg, tone: 'danger' });
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      setLoading(false);
      setState(null);
      return;
    }
    void loadDiagnostics();
  }, [appLoading, daemon.connected, loadDiagnostics]);

  const handleRunBackend = async () => {
    setRunningBackend(true);
    try {
      const resp = await api.runDiagnostics({ generation: state?.generation });
      if (resp.scope === 'backend') {
        setState((prev) => {
          const degraded = !resp.backend.Available || Boolean(resp.backend.Issue);
          const base: DiagnosticsStateResponse = prev ?? {
            platform: 'unknown',
            connected: true,
            health: degraded ? 'degraded' : 'healthy',
            capabilities: [],
            timer: resp.timer,
            displays: [],
            per_display: {},
          };
          return {
            ...base,
            connected: true,
            generation: resp.generation,
            backend: resp.backend,
            capabilities: resp.capabilities ?? base.capabilities,
            timer: resp.timer,
            last_run_at: resp.ran_at,
            health: degraded ? 'degraded' : 'healthy',
          };
        });
        toast({
          title: t('diagnostics.run_backend', 'Backend diagnostics completed.'),
          tone: 'success',
        });
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setRunningBackend(false);
    }
  };

  const handleRunDisplay = async (displayId: DisplayID) => {
    setRunningDisplayId(displayId);
    try {
      const resp = await api.runDiagnostics({
        generation: state?.generation,
        display_id: displayId,
      });
      if (resp.scope === 'display') {
        setState((prev) => {
          if (!prev) return prev;
          const nextPerDisplay = {
            ...prev.per_display,
            [resp.display_id]: resp.diagnostic,
          };
          const anyDegraded =
            (prev.backend && (!prev.backend.Available || Boolean(prev.backend.Issue))) ||
            Object.values(nextPerDisplay).some(hasDisplayIssues);
          return {
            ...prev,
            generation: resp.generation,
            per_display: nextPerDisplay,
            last_run_at: resp.ran_at,
            health: prev.connected ? (anyDegraded ? 'degraded' : 'healthy') : 'disconnected',
          };
        });
        toast({
          title: `${t('diagnostics.run_display', 'Display diagnostic completed')}: ${displayId}`,
          tone: 'success',
        });
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setRunningDisplayId(null);
    }
  };

  const handleExport = async () => {
    setExporting(true);
    try {
      const { filename, text } = await api.exportDiagnostics();
      const timestamped = buildTimestampedFilename(filename);
      triggerFileDownload(timestamped, text);
      toast({
        title: t('diagnostics.exported', 'Sanitized diagnostics report exported.'),
        description: timestamped,
        tone: 'success',
      });
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setExporting(false);
    }
  };

  const toggleDisplayRaw = (id: string) => {
    setExpandedDisplays((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  usePageShortcuts({
    onRefresh: daemon.connected && !loading ? () => void loadDiagnostics() : undefined,
  });

  return (
    <section data-page="diagnostics" className="space-y-5">
      <PageHeader
        title={t('diagnostics.title', 'Diagnostics')}
        description={t('diagnostics.short_subtitle', 'Inspect hardware health and export reports')}
        tooltip={t(
          'diagnostics.subtitle',
          '遇到切屏失败、找不到显示器或事件未触发时，可在此排查硬件与后台状态并导出脱敏报告。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void loadDiagnostics()}
              disabled={loading || !daemon.connected}
            >
              {t('common.refresh', 'Refresh')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              loading={exporting}
              icon={<Download className="h-3.5 w-3.5" />}
              onClick={() => void handleExport()}
            >
              {t('diagnostics.export_bundle', 'Export Sanitized Report')}
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={runningBackend}
              disabled={!daemon.connected || !state?.connected}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void handleRunBackend()}
            >
              {t('diagnostics.run_backend', 'Run Backend Diagnostics')}
            </Button>
          </>
        }
      />

      {appLoading || loading ? (
        <PageSkeleton variant="grid" label={t('common.loading_page', 'Loading page content…')} />
      ) : !daemon.connected || state?.connected === false ? (
        <EmptyState
          icon={<WifiOff className="h-5 w-5" />}
          title={t('diagnostics.offline_title', '后台服务已停止')}
          description={t(
            'diagnostics.offline_desc',
            '启动 displaykvmd 后台服务后，即可检测显示器硬件连接、平台事件能力与定时引擎状态。',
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
      ) : !state ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError || t('diagnostics.health.disconnected', 'Diagnostics unavailable')}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadDiagnostics()}
        />
      ) : (
        <>
          {/* 顶部健康与平台能力汇总卡片 */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <Card>
              <CardHeader
                title={t('devices.backend', 'Backend Health')}
                description={platformStackLabel(
                  state.platform,
                  t('diagnostics.platform_unknown', 'Unknown'),
                )}
                action={
                  <Badge tone={healthBadgeTone(state.health)} dot>
                    {t(`diagnostics.health.${state.health}`, state.health)}
                  </Badge>
                }
              />

              <dl className="space-y-2 text-[12.5px]">
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-[var(--text-secondary)]">
                    {t('diagnostics.platform', 'Platform')}
                  </dt>
                  <dd className="font-mono text-[var(--text-primary)]">{state.platform}</dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-[var(--text-secondary)]">
                    {t('diagnostics.last_run', 'Last Run')}
                  </dt>
                  <dd className="tabular-nums text-[var(--text-primary)]">
                    {state.last_run_at ? formatTimestamp(state.last_run_at, locale) : '—'}
                  </dd>
                </div>
                {state.backend && (
                  <>
                    <div className="flex items-center justify-between gap-2">
                      <dt className="text-[var(--text-secondary)]">
                        {t('devices.backend', 'Control Backend')}
                      </dt>
                      <dd>
                        <Badge tone={state.backend.Available ? 'success' : 'danger'} size="sm">
                          {state.backend.Available
                            ? t('diagnostics.available', 'Available')
                            : t('diagnostics.unavailable', 'Unavailable')}
                        </Badge>
                      </dd>
                    </div>
                    <div className="flex items-center justify-between gap-2">
                      <dt className="text-[var(--text-secondary)]">
                        {t('displays.configured', 'Detected Devices')}
                      </dt>
                      <dd className="tabular-nums font-medium text-[var(--text-primary)]">
                        {state.backend.Devices?.length ?? 0}
                      </dd>
                    </div>
                  </>
                )}
              </dl>

              {(state.backend?.Note || state.backend?.Issue || state.error) && (
                <div className="mt-3 space-y-2 text-[12px]">
                  {state.backend?.Note && (
                    <p className="text-[var(--text-secondary)]">{state.backend.Note}</p>
                  )}
                  {(state.backend?.Issue || state.error) && (
                    <div
                      role="alert"
                      className="flex items-start gap-2 rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[var(--danger)]"
                    >
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                      <span>{state.backend?.Issue?.message || state.error?.message}</span>
                    </div>
                  )}
                </div>
              )}
            </Card>

            <Card>
              <CardHeader
                title={t('diagnostics.capabilities', 'Platform Capabilities')}
                description={t(
                  'diagnostics.timer_state',
                  'OS event sources and timer runtime health.',
                )}
                action={
                  <Badge tone={state.timer.running ? 'success' : 'neutral'} dot size="sm">
                    <Cpu className="h-3 w-3" />
                    {state.timer.running
                      ? t('common.active', 'Timer Active')
                      : t('common.inactive', 'Timer Idle')}
                  </Badge>
                }
              />

              {state.capabilities.length === 0 ? (
                <p className="text-[12.5px] text-[var(--text-tertiary)]">
                  {t('devices.capabilities_empty', 'No platform event capabilities reported.')}
                </p>
              ) : (
                <div className="space-y-2">
                  {state.capabilities.map((cap) => (
                    <div
                      key={cap.kind}
                      className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-2.5 py-2 text-[12px]"
                    >
                      <div className="min-w-0">
                        <div className="font-medium text-[var(--text-primary)]">
                          {t(`rules.event.${cap.kind}`, cap.kind)}
                        </div>
                        {cap.reason && (
                          <div className="text-[11.5px] text-[var(--text-secondary)]">
                            {cap.reason}
                          </div>
                        )}
                      </div>
                      <Badge tone={cap.available ? 'success' : 'warning'} size="sm">
                        {cap.available
                          ? t('diagnostics.available', 'Available')
                          : t('diagnostics.unavailable', 'Unavailable')}
                      </Badge>
                    </div>
                  ))}
                </div>
              )}
            </Card>
          </div>

          {/* 逐屏诊断 */}
          <Card>
            <CardHeader
              title={t('diagnostics.per_display', 'Per-Display Diagnostics')}
              description={t(
                'devices.advanced_description',
                'Run targeted identity, capability, and readback checks per display.',
              )}
            />

            {state.displays.length === 0 ? (
              <EmptyState
                compact
                icon={<Monitor className="h-5 w-5" />}
                title={t('displays.empty_title', 'No configured displays')}
              />
            ) : (
              <div className="space-y-3">
                {state.displays.map((disp) => {
                  const diag = state.per_display?.[disp.id];
                  const isExpanded = Boolean(expandedDisplays[disp.id]);
                  const runningThis = runningDisplayId === disp.id;

                  return (
                    <div
                      key={disp.id}
                      data-diag-display-id={disp.id}
                      className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 p-3.5 space-y-2.5"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <Monitor className="h-4 w-4 text-[var(--text-secondary)]" />
                          <span className="text-[13.5px] font-semibold text-[var(--text-primary)]">
                            {disp.name || disp.id}
                          </span>
                          <span className="font-mono text-[11.5px] text-[var(--text-tertiary)]">
                            {disp.id}
                          </span>
                          {diag && (
                            <Badge
                              tone={hasDisplayIssues(diag) ? 'warning' : 'success'}
                              dot
                              size="sm"
                            >
                              {hasDisplayIssues(diag)
                                ? t('diagnostics.health.degraded', 'Issue Detected')
                                : t('diagnostics.health.healthy', 'OK')}
                            </Badge>
                          )}
                        </div>

                        <div className="flex items-center gap-2">
                          {diag && (
                            <Button
                              size="sm"
                              variant="ghost"
                              aria-expanded={isExpanded}
                              icon={
                                isExpanded ? (
                                  <ChevronDown className="h-3.5 w-3.5" />
                                ) : (
                                  <ChevronRight className="h-3.5 w-3.5" />
                                )
                              }
                              onClick={() => toggleDisplayRaw(disp.id)}
                            >
                              {t('diagnostics.raw_details', 'Raw Details')}
                            </Button>
                          )}
                          <Button
                            size="sm"
                            variant="secondary"
                            loading={runningThis}
                            disabled={!state.connected || runningDisplayId !== null}
                            icon={<Play className="h-3.5 w-3.5" />}
                            onClick={() => void handleRunDisplay(disp.id)}
                          >
                            {t('diagnostics.run_display', 'Diagnose Display')}
                          </Button>
                        </div>
                      </div>

                      {diag && (
                        <div className="space-y-2 text-[12px]">
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge tone={diag.CanCalibrate ? 'success' : 'neutral'} size="sm">
                              {diag.CanCalibrate ? (
                                <CheckCircle2 className="h-3 w-3" />
                              ) : (
                                <AlertTriangle className="h-3 w-3" />
                              )}
                              {t('diagnostics.can_calibrate', 'Calibratable')}:{' '}
                              {diag.CanCalibrate ? t('common.yes', 'Yes') : t('common.no', 'No')}
                            </Badge>
                            <Badge tone="neutral" size="sm">
                              {t('diagnostics.confidence', 'Confidence')}: {diag.InputConfidence}
                            </Badge>
                            {diag.Capabilities?.protocols?.length > 0 && (
                              <Badge tone="accent" size="sm">
                                {diag.Capabilities.protocols.join(' / ')}
                              </Badge>
                            )}
                            {diag.Observation?.value !== undefined && (
                              <Badge tone="neutral" size="sm">
                                {t('diagnostics.readback', 'Readback')}: {diag.Observation.value}
                              </Badge>
                            )}
                          </div>

                          {diag.Note && <p className="text-[var(--text-secondary)]">{diag.Note}</p>}

                          {(diag.BackendIssue ||
                            diag.IdentityIssue ||
                            diag.CapabilityIssue ||
                            diag.ObservationIssue) && (
                            <div className="space-y-1 text-[var(--danger)]">
                              {diag.BackendIssue && (
                                <div>
                                  {t('diagnostics.issue_backend', 'Backend')}:{' '}
                                  {diag.BackendIssue.message}
                                </div>
                              )}
                              {diag.IdentityIssue && (
                                <div>
                                  {t('diagnostics.issue_identity', 'Identity')}:{' '}
                                  {diag.IdentityIssue.message}
                                </div>
                              )}
                              {diag.CapabilityIssue && (
                                <div>
                                  {t('diagnostics.issue_capability', 'Capability')}:{' '}
                                  {diag.CapabilityIssue.message}
                                </div>
                              )}
                              {diag.ObservationIssue && (
                                <div className="text-[var(--warning)]">
                                  {t('diagnostics.readback', 'Readback')}:{' '}
                                  {diag.ObservationIssue.message}
                                </div>
                              )}
                            </div>
                          )}

                          {isExpanded && (
                            <pre
                              data-selectable="true"
                              className="mt-2 overflow-x-auto rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3 font-mono text-[11.5px] text-[var(--text-primary)] leading-relaxed"
                            >
                              {JSON.stringify(diag, null, 2)}
                            </pre>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </Card>

          {/* 后台与平台结构化原始诊断详情（默认折叠） */}
          <Card>
            <button
              type="button"
              aria-expanded={backendRawOpen}
              onClick={() => setBackendRawOpen((prev) => !prev)}
              className="w-full flex items-center justify-between gap-2 text-left cursor-pointer"
            >
              <div>
                <h3 className="text-[14px] font-semibold text-[var(--text-primary)]">
                  {t('diagnostics.raw_details', 'Structured Raw Diagnostics')}
                </h3>
                <p className="mt-0.5 text-[12px] text-[var(--text-secondary)]">
                  {t(
                    'common.original_detail',
                    'Inspect raw backend, capabilities, and timer fields.',
                  )}
                </p>
              </div>
              {backendRawOpen ? (
                <ChevronDown className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
              ) : (
                <ChevronRight className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
              )}
            </button>

            {backendRawOpen && (
              <pre
                data-selectable="true"
                className="mt-3 overflow-x-auto rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3 font-mono text-[11.5px] text-[var(--text-primary)] leading-relaxed"
              >
                {JSON.stringify(
                  {
                    platform: state.platform,
                    generation: state.generation,
                    health: state.health,
                    backend: state.backend ?? null,
                    timer: state.timer,
                    capabilities: state.capabilities,
                  },
                  null,
                  2,
                )}
              </pre>
            )}
          </Card>
        </>
      )}
    </section>
  );
}
