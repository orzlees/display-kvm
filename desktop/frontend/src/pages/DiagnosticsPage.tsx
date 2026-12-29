import { ChevronDown, ChevronRight, Download, Play, RefreshCw, WifiOff } from 'lucide-react';
import { useCallback, useEffect, useId, useRef, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import { Button, Card, EmptyState, ErrorState, PageSkeleton } from '../components/ui';
import { useDaemon, useI18n, useToastActions } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { ApiError, api } from '../lib/api';
import type { DiagnosticsStateResponse, DisplayID } from '../types/api';
import { deriveDiagnosticsHealth } from './diagnostics/health';
import { PerDisplayDiagnosticsCard } from './diagnostics/PerDisplayCard';
import { DiagnosticsSummaryCards } from './diagnostics/SummaryCards';
import { buildTimestampedFilename } from './ops/formatters';
import { RefreshErrorBanner } from './ops/RefreshErrorBanner';

export function DiagnosticsPage() {
  const { daemon, loading: appLoading, startDaemon, startingDaemon, reconnect } = useDaemon();
  const { t, locale } = useI18n();
  const { toast } = useToastActions();

  const [initialLoading, setInitialLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [refreshError, setRefreshError] = useState('');
  const [state, setState] = useState<DiagnosticsStateResponse | null>(null);
  const [runningBackend, setRunningBackend] = useState(false);
  const [runningDisplayId, setRunningDisplayId] = useState<DisplayID | null>(null);
  const [exporting, setExporting] = useState(false);

  const [backendRawOpen, setBackendRawOpen] = useState(false);
  const [expandedDisplays, setExpandedDisplays] = useState<Record<string, boolean>>({});

  const exportHintId = useId();
  const mountedRef = useRef(true);
  const stateRef = useRef<DiagnosticsStateResponse | null>(null);

  // 分离读取 GET（支持 signal）与 POST 探测/导出（无 signal）生命周期，防止后台刷新 abort 误杀导出。
  const loadSeqRef = useRef(0);
  const loadAbortRef = useRef<AbortController | null>(null);
  const reqSeqRef = useRef(0);
  const activeRunSeqRef = useRef<number | null>(null);
  const exportInFlightRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      loadAbortRef.current?.abort();
      loadAbortRef.current = null;
      loadSeqRef.current += 1;
      reqSeqRef.current += 1;
      activeRunSeqRef.current = null;
    };
  }, []);

  const loadDiagnostics = useCallback(async () => {
    loadAbortRef.current?.abort();
    const controller = new AbortController();
    loadAbortRef.current = controller;
    const seq = ++loadSeqRef.current;

    const hasCachedState = stateRef.current !== null;
    if (hasCachedState) {
      setRefreshing(true);
    } else {
      setInitialLoading(true);
      setLoadError('');
    }

    try {
      const resp = await api.getDiagnostics(controller.signal);
      if (controller.signal.aborted || !mountedRef.current || seq !== loadSeqRef.current) {
        return;
      }
      const normalized: DiagnosticsStateResponse = {
        ...resp,
        health: deriveDiagnosticsHealth(resp),
      };
      stateRef.current = normalized;
      setState(normalized);
      setLoadError('');
      setRefreshError('');
    } catch (err) {
      if (controller.signal.aborted || !mountedRef.current || seq !== loadSeqRef.current) {
        return;
      }
      const msg = err instanceof ApiError ? err.message : String(err);
      if (stateRef.current !== null) {
        setRefreshError(msg);
      } else {
        setLoadError(msg);
      }
    } finally {
      if (mountedRef.current && seq === loadSeqRef.current) {
        setInitialLoading(false);
        setRefreshing(false);
        if (loadAbortRef.current === controller) {
          loadAbortRef.current = null;
        }
      }
    }
  }, []);

  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      // 断连清理：除取消 GET 外同步递增探测序号并复位在途状态，防止闪断重连后旧探测覆写。
      loadAbortRef.current?.abort();
      loadAbortRef.current = null;
      loadSeqRef.current += 1;
      reqSeqRef.current += 1;
      activeRunSeqRef.current = null;
      stateRef.current = null;
      setInitialLoading(false);
      setRefreshing(false);
      setLoadError('');
      setRefreshError('');
      setRunningBackend(false);
      setRunningDisplayId(null);
      setState(null);
      return;
    }
    void loadDiagnostics();
  }, [appLoading, daemon.connected, loadDiagnostics]);

  const handleRunBackend = async () => {
    const current = stateRef.current;
    if (
      !daemon.connected ||
      !current?.connected ||
      activeRunSeqRef.current !== null ||
      exportInFlightRef.current
    ) {
      return;
    }
    const seq = ++reqSeqRef.current;
    activeRunSeqRef.current = seq;
    setRunningBackend(true);
    try {
      const resp = await api.runDiagnostics({ generation: current.generation });
      if (!mountedRef.current || seq !== reqSeqRef.current) {
        return;
      }
      if (resp.scope === 'backend') {
        if (!stateRef.current?.connected) {
          return;
        }
        setState((prev) => {
          if (!prev?.connected) {
            return prev;
          }
          const next: DiagnosticsStateResponse = {
            ...prev,
            generation: resp.generation,
            backend: resp.backend,
            capabilities: resp.capabilities ?? prev.capabilities,
            timer: resp.timer,
            last_run_at: resp.ran_at,
          };
          next.health = deriveDiagnosticsHealth(next);
          stateRef.current = next;
          return next;
        });
        toast({
          title: t('diagnostics.toast.backend_done', 'Backend diagnostics completed.'),
          tone: 'success',
        });
      }
    } catch (err) {
      if (!mountedRef.current || seq !== reqSeqRef.current) {
        return;
      }
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      if (activeRunSeqRef.current === seq) {
        activeRunSeqRef.current = null;
      }
      if (mountedRef.current && seq === reqSeqRef.current) {
        setRunningBackend(false);
      }
    }
  };

  const handleRunDisplay = async (displayId: DisplayID) => {
    const current = stateRef.current;
    if (
      !daemon.connected ||
      !current?.connected ||
      activeRunSeqRef.current !== null ||
      exportInFlightRef.current
    ) {
      return;
    }
    const seq = ++reqSeqRef.current;
    activeRunSeqRef.current = seq;
    setRunningDisplayId(displayId);
    try {
      const resp = await api.runDiagnostics({
        generation: current.generation,
        display_id: displayId,
      });
      if (!mountedRef.current || seq !== reqSeqRef.current) {
        return;
      }
      if (resp.scope === 'display') {
        if (!stateRef.current?.connected) {
          return;
        }
        setState((prev) => {
          if (!prev?.connected) {
            return prev;
          }
          const next: DiagnosticsStateResponse = {
            ...prev,
            generation: resp.generation,
            per_display: {
              ...prev.per_display,
              [resp.display_id]: resp.diagnostic,
            },
            last_run_at: resp.ran_at,
          };
          next.health = deriveDiagnosticsHealth(next);
          stateRef.current = next;
          return next;
        });
        toast({
          title: t('diagnostics.toast.display_done', 'Display diagnostics completed.'),
          description: displayId,
          tone: 'success',
        });
      }
    } catch (err) {
      if (!mountedRef.current || seq !== reqSeqRef.current) {
        return;
      }
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      if (activeRunSeqRef.current === seq) {
        activeRunSeqRef.current = null;
      }
      if (mountedRef.current && seq === reqSeqRef.current) {
        setRunningDisplayId(null);
      }
    }
  };

  const handleExport = async () => {
    const current = stateRef.current;
    if (
      exportInFlightRef.current ||
      activeRunSeqRef.current !== null ||
      !daemon.connected ||
      !current ||
      !current.connected ||
      current.can_save_file === false
    ) {
      return;
    }
    exportInFlightRef.current = true;
    setExporting(true);
    try {
      const suggestedFilename = buildTimestampedFilename('displaykvm-diagnostics.json');
      const result = await api.exportDiagnosticsSaveAs({ filename: suggestedFilename });
      if (!mountedRef.current) {
        return;
      }
      if (result.canceled) {
        toast({
          title: t('diagnostics.export_canceled', 'Diagnostics export canceled.'),
          tone: 'info',
        });
        return;
      }
      if (result.saved) {
        toast({
          title: t('diagnostics.exported', 'Redacted diagnostics bundle exported.'),
          description: result.path || result.filename || suggestedFilename,
          tone: 'success',
        });
      }
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      exportInFlightRef.current = false;
      if (mountedRef.current) {
        setExporting(false);
      }
    }
  };

  const toggleDisplayRaw = (id: string) => {
    setExpandedDisplays((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  const anyActionBusy = exporting || runningBackend || runningDisplayId !== null;
  const actionsDisabled =
    initialLoading || refreshing || anyActionBusy || !daemon.connected || !state?.connected;
  const refreshDisabled = initialLoading || refreshing || anyActionBusy || !daemon.connected;
  const exportUnavailable = state?.can_save_file === false;
  const exportUnavailableText = t(
    'diagnostics.export_unavailable',
    'File save dialog is unavailable in this environment.',
  );
  const exportDisabled =
    initialLoading ||
    refreshing ||
    anyActionBusy ||
    !daemon.connected ||
    !state ||
    !state.connected ||
    exportUnavailable;

  usePageShortcuts({
    onRefresh: !refreshDisabled ? () => void loadDiagnostics() : undefined,
  });

  return (
    <section data-page="diagnostics" className="space-y-5">
      <PageHeader
        title={t('diagnostics.title', 'Diagnostics')}
        description={t('diagnostics.short_subtitle', 'Inspect hardware health and export reports')}
        tooltip={t(
          'diagnostics.subtitle',
          'Troubleshoot switching failures, display detection, or events, and export redacted diagnostic bundles.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              loading={refreshing}
              icon={<RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={() => void loadDiagnostics()}
              disabled={refreshDisabled}
            >
              {t('common.refresh', 'Refresh')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              loading={exporting}
              disabled={exportDisabled}
              title={exportUnavailable ? exportUnavailableText : undefined}
              aria-describedby={exportUnavailable ? exportHintId : undefined}
              icon={<Download className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={() => void handleExport()}
            >
              {t('diagnostics.export_bundle', 'Export Redacted JSON')}
            </Button>
            {exportUnavailable && (
              <span id={exportHintId} className="sr-only">
                {exportUnavailableText}
              </span>
            )}
            <Button
              size="sm"
              variant="primary"
              loading={runningBackend}
              disabled={actionsDisabled}
              icon={<Play className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={() => void handleRunBackend()}
            >
              {t('diagnostics.run_backend', 'Run Backend Check')}
            </Button>
          </>
        }
      />

      {appLoading || initialLoading ? (
        <PageSkeleton variant="grid" label={t('common.loading_page', 'Loading page content…')} />
      ) : !daemon.connected || state?.connected === false ? (
        <EmptyState
          icon={<WifiOff className="h-5 w-5" aria-hidden="true" />}
          title={t('diagnostics.offline_title', 'Background service is stopped')}
          description={t(
            'diagnostics.offline_desc',
            'Start the displaykvmd background service to run hardware, event capability, and scheduler diagnostics.',
          )}
          action={
            <Button
              variant="primary"
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={() => void startDaemon().catch(() => {})}
            >
              {t('workbench.start_daemon', 'Start Background Service')}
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
          description={loadError || t('diagnostics.health.disconnected', 'Offline')}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadDiagnostics()}
        />
      ) : (
        <>
          {refreshError && (
            <RefreshErrorBanner
              testId="diagnostics-stale-banner"
              message={t(
                'diagnostics.stale_refresh_error',
                'Showing cached diagnostics because the latest refresh failed.',
              )}
              copyText={refreshError}
              copyLabel={t('common.copy_details', 'Copy details')}
              copiedLabel={t('common.copied', 'Copied')}
              copyFailedLabel={t('common.copy_failed', 'Copy failed')}
              retryLabel={t('common.retry', 'Retry')}
              retrying={refreshing}
              onRetry={() => void loadDiagnostics()}
            />
          )}

          <DiagnosticsSummaryCards state={state} locale={locale} t={t} />

          <PerDisplayDiagnosticsCard
            state={state}
            expandedDisplays={expandedDisplays}
            runningDisplayId={runningDisplayId}
            actionsDisabled={actionsDisabled}
            onToggleRaw={toggleDisplayRaw}
            onRunDisplay={(id) => void handleRunDisplay(id)}
            t={t}
          />

          <Card>
            <button
              type="button"
              aria-expanded={backendRawOpen}
              onClick={() => setBackendRawOpen((prev) => !prev)}
              className="flex w-full cursor-pointer items-center justify-between gap-2 text-left"
            >
              <div className="min-w-0">
                <h3 className="text-[14px] font-semibold text-[var(--text-primary)]">
                  {t('diagnostics.raw_details_backend', 'Backend raw details')}
                </h3>
                <p className="mt-0.5 text-[12px] text-[var(--text-secondary)]">
                  {t('common.original_detail', 'Original diagnostic details')}
                </p>
              </div>
              {backendRawOpen ? (
                <ChevronDown
                  className="h-4 w-4 shrink-0 text-[var(--text-tertiary)]"
                  aria-hidden="true"
                />
              ) : (
                <ChevronRight
                  className="h-4 w-4 shrink-0 text-[var(--text-tertiary)]"
                  aria-hidden="true"
                />
              )}
            </button>

            {backendRawOpen && (
              <pre
                data-selectable="true"
                className="mt-3 overflow-x-auto rounded-[var(--radius-sm)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3 font-mono text-[11.5px] leading-relaxed text-[var(--text-primary)]"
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
