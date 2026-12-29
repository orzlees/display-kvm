import { CalendarClock, FlaskConical, History, Play, RefreshCw, WifiOff, Zap } from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Button,
  EmptyState,
  ErrorState,
  PageSkeleton,
  RemoteUpdateBanner,
  SegmentedControl,
} from '../components/ui';
import { useDaemon, useI18n, useNavigation } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { ApiError, api } from '../lib/api';
import type { AutomationRecord, RulesStateResponse, SchedulesStateResponse } from '../types/api';
import { RecordsTab } from './ops/RecordsTab';
import { RefreshErrorBanner } from './ops/RefreshErrorBanner';
import { RulesTab } from './ops/RulesTab';
import { SchedulesTab } from './ops/SchedulesTab';
import { SimulatorTab } from './ops/SimulatorTab';

type AutomationTabId = 'rules' | 'schedules' | 'records' | 'simulator';

function rulesConfigSignature(state: RulesStateResponse): string {
  return JSON.stringify({
    generation: state.generation,
    writable: state.writable,
    usb_state_available: state.usb_state_available,
    rules: state.rules,
  });
}

function schedulesConfigSignature(state: SchedulesStateResponse): string {
  return JSON.stringify({
    generation: state.generation,
    writable: state.writable,
    schedules: state.schedules,
  });
}

export function AutomationPage() {
  const {
    daemon,
    loading: appLoading,
    startDaemon,
    startingDaemon,
    reconnect,
    subscribeResync,
  } = useDaemon();
  const { requestGuardedAction, navigate } = useNavigation();
  const { t } = useI18n();

  const [activeTab, setActiveTab] = useState<AutomationTabId>('rules');
  const [initialLoading, setInitialLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);

  const [rulesState, setRulesState] = useState<RulesStateResponse | null>(null);
  const [schedulesState, setSchedulesState] = useState<SchedulesStateResponse | null>(null);
  const [rulesLoadError, setRulesLoadError] = useState('');
  const [schedulesLoadError, setSchedulesLoadError] = useState('');
  const [rulesStaleError, setRulesStaleError] = useState('');
  const [schedulesStaleError, setSchedulesStaleError] = useState('');

  const [rulesRemoteUpdated, setRulesRemoteUpdated] = useState(false);
  const [schedulesRemoteUpdated, setSchedulesRemoteUpdated] = useState(false);
  const [rulesReloadToken, setRulesReloadToken] = useState(0);
  const [schedulesReloadToken, setSchedulesReloadToken] = useState(0);

  const mountedRef = useRef(true);
  const rulesSeqRef = useRef(0);
  const schedulesSeqRef = useRef(0);
  const rulesAbortRef = useRef<AbortController | null>(null);
  const schedulesAbortRef = useRef<AbortController | null>(null);

  const rulesStateRef = useRef<RulesStateResponse | null>(rulesState);
  rulesStateRef.current = rulesState;
  const schedulesStateRef = useRef<SchedulesStateResponse | null>(schedulesState);
  schedulesStateRef.current = schedulesState;

  const rulesDirtyRef = useRef(false);
  const schedulesDirtyRef = useRef(false);
  const ackedRulesGenRef = useRef<string | null>(null);
  const ackedSchedulesGenRef = useRef<string | null>(null);
  const keptRulesSigRef = useRef<string | null>(null);
  const keptSchedulesSigRef = useRef<string | null>(null);
  const pendingRulesRef = useRef<RulesStateResponse | null>(null);
  const pendingSchedulesRef = useRef<SchedulesStateResponse | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      rulesSeqRef.current += 1;
      schedulesSeqRef.current += 1;
      rulesAbortRef.current?.abort();
      schedulesAbortRef.current?.abort();
    };
  }, []);

  const handleRulesDirtyChange = useCallback((dirty: boolean) => {
    rulesDirtyRef.current = dirty;
    if (!dirty && pendingRulesRef.current) {
      const pending = pendingRulesRef.current;
      pendingRulesRef.current = null;
      keptRulesSigRef.current = null;
      setRulesState(pending);
      setRulesRemoteUpdated(false);
      setRulesReloadToken((n) => n + 1);
    }
  }, []);

  const handleSchedulesDirtyChange = useCallback((dirty: boolean) => {
    schedulesDirtyRef.current = dirty;
    if (!dirty && pendingSchedulesRef.current) {
      const pending = pendingSchedulesRef.current;
      pendingSchedulesRef.current = null;
      keptSchedulesSigRef.current = null;
      setSchedulesState(pending);
      setSchedulesRemoteUpdated(false);
      setSchedulesReloadToken((n) => n + 1);
    }
  }, []);

  const loadRules = useCallback(async (opts?: { silent?: boolean; forceApply?: boolean }) => {
    rulesAbortRef.current?.abort();
    const controller = new AbortController();
    rulesAbortRef.current = controller;
    const seq = rulesSeqRef.current + 1;
    rulesSeqRef.current = seq;
    try {
      const data = await api.getRules(controller.signal);
      if (!mountedRef.current || seq !== rulesSeqRef.current) return null;

      setRulesLoadError('');
      setRulesStaleError('');

      const prev = rulesStateRef.current;
      if (opts?.forceApply || !prev || data.connected === false) {
        pendingRulesRef.current = null;
        keptRulesSigRef.current = null;
        setRulesState(data);
        setRulesRemoteUpdated(false);
        return data;
      }

      if (data.generation === ackedRulesGenRef.current) {
        pendingRulesRef.current = null;
        keptRulesSigRef.current = null;
        setRulesState(data);
        setRulesRemoteUpdated(false);
        return data;
      }

      const prevSig = rulesConfigSignature(prev);
      const nextSig = rulesConfigSignature(data);
      if (nextSig === prevSig) {
        pendingRulesRef.current = null;
        keptRulesSigRef.current = null;
        setRulesState(data);
        setRulesRemoteUpdated(false);
        return data;
      }

      if (rulesDirtyRef.current) {
        if (keptRulesSigRef.current && nextSig === keptRulesSigRef.current) {
          pendingRulesRef.current = data;
          return data;
        }
        keptRulesSigRef.current = null;
        pendingRulesRef.current = data;
        setRulesRemoteUpdated(true);
        return data;
      }

      pendingRulesRef.current = null;
      keptRulesSigRef.current = null;
      setRulesState(data);
      setRulesRemoteUpdated(false);
      return data;
    } catch (err) {
      if (controller.signal.aborted || !mountedRef.current || seq !== rulesSeqRef.current) {
        return null;
      }
      const msg = err instanceof ApiError ? err.message : String(err);
      if (rulesStateRef.current) {
        setRulesStaleError(msg);
      } else {
        setRulesLoadError(msg);
      }
      if (!opts?.silent) {
        return null;
      }
      return null;
    }
  }, []);

  const loadSchedules = useCallback(async (opts?: { silent?: boolean; forceApply?: boolean }) => {
    schedulesAbortRef.current?.abort();
    const controller = new AbortController();
    schedulesAbortRef.current = controller;
    const seq = schedulesSeqRef.current + 1;
    schedulesSeqRef.current = seq;
    try {
      const data = await api.getSchedules(controller.signal);
      if (!mountedRef.current || seq !== schedulesSeqRef.current) return null;

      setSchedulesLoadError('');
      setSchedulesStaleError('');

      const prev = schedulesStateRef.current;
      if (opts?.forceApply || !prev || data.connected === false) {
        pendingSchedulesRef.current = null;
        keptSchedulesSigRef.current = null;
        setSchedulesState(data);
        setSchedulesRemoteUpdated(false);
        return data;
      }

      if (data.generation === ackedSchedulesGenRef.current) {
        pendingSchedulesRef.current = null;
        keptSchedulesSigRef.current = null;
        setSchedulesState(data);
        setSchedulesRemoteUpdated(false);
        return data;
      }

      const prevSig = schedulesConfigSignature(prev);
      const nextSig = schedulesConfigSignature(data);
      if (nextSig === prevSig) {
        pendingSchedulesRef.current = null;
        keptSchedulesSigRef.current = null;
        setSchedulesState(data);
        setSchedulesRemoteUpdated(false);
        return data;
      }

      if (schedulesDirtyRef.current) {
        if (keptSchedulesSigRef.current && nextSig === keptSchedulesSigRef.current) {
          pendingSchedulesRef.current = data;
          return data;
        }
        keptSchedulesSigRef.current = null;
        pendingSchedulesRef.current = data;
        setSchedulesRemoteUpdated(true);
        return data;
      }

      pendingSchedulesRef.current = null;
      keptSchedulesSigRef.current = null;
      setSchedulesState(data);
      setSchedulesRemoteUpdated(false);
      return data;
    } catch (err) {
      if (controller.signal.aborted || !mountedRef.current || seq !== schedulesSeqRef.current) {
        return null;
      }
      const msg = err instanceof ApiError ? err.message : String(err);
      if (schedulesStateRef.current) {
        setSchedulesStaleError(msg);
      } else {
        setSchedulesLoadError(msg);
      }
      return null;
    }
  }, []);

  const loadAll = useCallback(
    async (opts?: { initial?: boolean; silent?: boolean }) => {
      const isInitial = opts?.initial === true;
      if (isInitial) {
        setInitialLoading(true);
      } else {
        setRefreshing(true);
      }
      try {
        await Promise.all([
          loadRules({ silent: opts?.silent }),
          loadSchedules({ silent: opts?.silent }),
        ]);
      } finally {
        if (mountedRef.current) {
          if (isInitial) {
            setInitialLoading(false);
          } else {
            setRefreshing(false);
          }
        }
      }
    },
    [loadRules, loadSchedules],
  );

  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      rulesSeqRef.current += 1;
      schedulesSeqRef.current += 1;
      rulesAbortRef.current?.abort();
      schedulesAbortRef.current?.abort();
      pendingRulesRef.current = null;
      pendingSchedulesRef.current = null;
      ackedRulesGenRef.current = null;
      ackedSchedulesGenRef.current = null;
      keptRulesSigRef.current = null;
      keptSchedulesSigRef.current = null;
      setInitialLoading(false);
      setRefreshing(false);
      setRulesState(null);
      setSchedulesState(null);
      setRulesLoadError('');
      setSchedulesLoadError('');
      setRulesStaleError('');
      setSchedulesStaleError('');
      setRulesRemoteUpdated(false);
      setSchedulesRemoteUpdated(false);
      return;
    }
    void loadAll({ initial: !rulesStateRef.current && !schedulesStateRef.current });
  }, [appLoading, daemon.connected, loadAll]);

  useEffect(() => {
    if (!subscribeResync) return;
    return subscribeResync(() => {
      if (appLoading || !daemon.connected) return;
      void loadAll({ silent: true });
    });
  }, [subscribeResync, appLoading, daemon.connected, loadAll]);

  const handleRulesStateChange = useCallback((next: RulesStateResponse) => {
    ackedRulesGenRef.current = next.generation;
    pendingRulesRef.current = null;
    keptRulesSigRef.current = null;
    setRulesState(next);
    setRulesLoadError('');
    setRulesStaleError('');
    setRulesRemoteUpdated(false);
  }, []);

  const handleSchedulesStateChange = useCallback((next: SchedulesStateResponse) => {
    ackedSchedulesGenRef.current = next.generation;
    pendingSchedulesRef.current = null;
    keptSchedulesSigRef.current = null;
    setSchedulesState(next);
    setSchedulesLoadError('');
    setSchedulesStaleError('');
    setSchedulesRemoteUpdated(false);
  }, []);

  const handleRefreshTab = useCallback(async () => {
    if (activeTab === 'schedules') {
      await loadSchedules();
    } else {
      await loadRules();
    }
  }, [activeTab, loadRules, loadSchedules]);

  const handleReloadRulesLatest = useCallback(async () => {
    const pending = pendingRulesRef.current;
    if (pending) {
      pendingRulesRef.current = null;
      keptRulesSigRef.current = null;
      ackedRulesGenRef.current = null;
      setRulesState(pending);
      setRulesRemoteUpdated(false);
      setRulesStaleError('');
      setRulesReloadToken((n) => n + 1);
      return;
    }
    const fresh = await loadRules({ forceApply: true });
    if (fresh && mountedRef.current) {
      setRulesReloadToken((n) => n + 1);
    }
  }, [loadRules]);

  const handleKeepRulesDraft = useCallback(() => {
    if (pendingRulesRef.current) {
      keptRulesSigRef.current = rulesConfigSignature(pendingRulesRef.current);
    }
    setRulesRemoteUpdated(false);
  }, []);

  const handleReloadSchedulesLatest = useCallback(async () => {
    const pending = pendingSchedulesRef.current;
    if (pending) {
      pendingSchedulesRef.current = null;
      keptSchedulesSigRef.current = null;
      ackedSchedulesGenRef.current = null;
      setSchedulesState(pending);
      setSchedulesRemoteUpdated(false);
      setSchedulesStaleError('');
      setSchedulesReloadToken((n) => n + 1);
      return;
    }
    const fresh = await loadSchedules({ forceApply: true });
    if (fresh && mountedRef.current) {
      setSchedulesReloadToken((n) => n + 1);
    }
  }, [loadSchedules]);

  const handleKeepSchedulesDraft = useCallback(() => {
    if (pendingSchedulesRef.current) {
      keptSchedulesSigRef.current = schedulesConfigSignature(pendingSchedulesRef.current);
    }
    setSchedulesRemoteUpdated(false);
  }, []);

  const handleRecordsUpdated = useCallback(
    (records: AutomationRecord[], engineAvailable: boolean) => {
      setRulesState((prev) =>
        prev
          ? { ...prev, records, engine_available: engineAvailable, records_error: undefined }
          : prev,
      );
    },
    [],
  );

  const handleGoToTargets = useCallback(() => {
    navigate('targets');
  }, [navigate]);

  const handleGuardedRefreshAll = useCallback(() => {
    requestGuardedAction(() => {
      void loadAll();
    });
  }, [requestGuardedAction, loadAll]);

  const tabOptions: Array<{
    value: AutomationTabId;
    label: string;
    icon: React.ReactNode;
  }> = [
    {
      value: 'rules',
      label: t('automation.tab.rules', 'Event Rules'),
      icon: <Zap className="h-3.5 w-3.5" aria-hidden="true" />,
    },
    {
      value: 'schedules',
      label: t('automation.tab.schedules', 'Schedules'),
      icon: <CalendarClock className="h-3.5 w-3.5" aria-hidden="true" />,
    },
    {
      value: 'records',
      label: t('automation.tab.records', 'Execution History'),
      icon: <History className="h-3.5 w-3.5" aria-hidden="true" />,
    },
    {
      value: 'simulator',
      label: t('automation.tab.simulator', 'Simulator'),
      icon: <FlaskConical className="h-3.5 w-3.5" aria-hidden="true" />,
    },
  ];

  const isOffline =
    !daemon.connected || rulesState?.connected === false || schedulesState?.connected === false;
  const hasLoadFailure = !isOffline && !initialLoading && !rulesState && !schedulesState;
  const activeStaleError =
    activeTab === 'schedules'
      ? schedulesState
        ? schedulesStaleError
        : ''
      : rulesState
        ? rulesStaleError
        : '';
  const activeRemoteUpdated =
    activeTab === 'schedules'
      ? schedulesRemoteUpdated
      : activeTab === 'rules'
        ? rulesRemoteUpdated
        : false;

  usePageShortcuts({
    onRefresh: daemon.connected && !initialLoading ? handleGuardedRefreshAll : undefined,
  });

  return (
    <section data-page="automation" className="space-y-5">
      <PageHeader
        title={t('automation.title', 'Automation')}
        description={t('automation.short_subtitle', 'Manage event rules, schedules, and dry runs')}
        tooltip={t(
          'automation.subtitle',
          'Automatically switch monitor inputs on USB dock events, wake-from-sleep, or daily schedules.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          <Button
            size="sm"
            variant="secondary"
            loading={refreshing}
            disabled={!daemon.connected || initialLoading}
            icon={<RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={handleGuardedRefreshAll}
          >
            {t('common.refresh', 'Refresh')}
          </Button>
        }
      />

      <SegmentedControl<AutomationTabId>
        className="max-w-full overflow-x-auto"
        ariaLabel={t('automation.title', 'Automation')}
        options={tabOptions}
        value={activeTab}
        onChange={(next) => {
          if (next === activeTab) return;
          requestGuardedAction(() => setActiveTab(next));
        }}
      />

      {appLoading || initialLoading ? (
        <PageSkeleton variant="list" label={t('common.loading_page', 'Loading page content…')} />
      ) : isOffline ? (
        <EmptyState
          icon={<WifiOff className="h-5 w-5" aria-hidden="true" />}
          title={t('rules.disconnected', 'Automation backend unavailable')}
          description={t(
            'automation.offline_desc',
            'Start the displaykvmd background service to configure and manage automation rules and schedules.',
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
      ) : hasLoadFailure ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={
            rulesLoadError ||
            schedulesLoadError ||
            t('rules.disconnected', 'Automation backend unavailable')
          }
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadAll({ initial: true })}
        />
      ) : (
        <>
          {activeStaleError && (
            <RefreshErrorBanner
              testId="automation-stale-banner"
              message={
                <>
                  <span className="font-medium">
                    {t(
                      'automation.stale_refresh_error',
                      'Showing cached automation data because the latest refresh failed.',
                    )}
                  </span>{' '}
                  <span className="text-[var(--text-secondary)]">{activeStaleError}</span>
                </>
              }
              copyText={activeStaleError}
              copyLabel={t('common.copy', 'Copy')}
              copiedLabel={t('common.copied', 'Copied')}
              copyFailedLabel={t('common.copy_failed', 'Copy failed')}
              retryLabel={t('common.retry', 'Retry')}
              retrying={refreshing}
              onRetry={() => void loadAll()}
            />
          )}

          {activeRemoteUpdated && (
            <RemoteUpdateBanner
              message={t(
                'automation.remote_update_message',
                'Automation configuration changed in the background while you have unsaved edits.',
              )}
              reloadLabel={t('common.reload_latest', 'Reload latest')}
              keepLabel={t('common.keep_draft', 'Keep draft')}
              reloading={refreshing}
              onReload={() =>
                void (activeTab === 'schedules'
                  ? handleReloadSchedulesLatest()
                  : handleReloadRulesLatest())
              }
              onKeep={activeTab === 'schedules' ? handleKeepSchedulesDraft : handleKeepRulesDraft}
            />
          )}

          {activeTab === 'rules' &&
            (rulesState ? (
              <RulesTab
                state={rulesState}
                onStateChange={handleRulesStateChange}
                onRefresh={() => handleRefreshTab()}
                reloadToken={rulesReloadToken}
                onDirtyChange={handleRulesDirtyChange}
                onRemoteConflict={() => {
                  // 409 冲突说明本地仍持旧 generation，清空 Keep draft 记录确保重弹 RemoteUpdateBanner
                  keptRulesSigRef.current = null;
                  void loadRules({ silent: true });
                }}
                onGoToTargets={handleGoToTargets}
              />
            ) : (
              <ErrorState
                title={t('automation.error.load_partial', 'Some automation data failed to load.')}
                description={
                  rulesLoadError ||
                  t('automation.refresh_failed', 'Failed to refresh automation data.')
                }
                retryLabel={t('common.retry', 'Retry')}
                onRetry={() => void loadRules()}
              />
            ))}

          {activeTab === 'schedules' &&
            (schedulesState ? (
              <SchedulesTab
                state={schedulesState}
                onStateChange={handleSchedulesStateChange}
                onRefresh={() => handleRefreshTab()}
                reloadToken={schedulesReloadToken}
                onDirtyChange={handleSchedulesDirtyChange}
                onRemoteConflict={() => {
                  // 409 冲突说明本地仍持旧 generation，清空 Keep draft 记录确保重弹 RemoteUpdateBanner
                  keptSchedulesSigRef.current = null;
                  void loadSchedules({ silent: true });
                }}
                onGoToTargets={handleGoToTargets}
              />
            ) : (
              <ErrorState
                title={t('automation.error.load_partial', 'Some automation data failed to load.')}
                description={
                  schedulesLoadError ||
                  t('automation.refresh_failed', 'Failed to refresh automation data.')
                }
                retryLabel={t('common.retry', 'Retry')}
                onRetry={() => void loadSchedules()}
              />
            ))}

          {activeTab === 'records' &&
            (rulesState ? (
              <RecordsTab
                records={rulesState.records ?? []}
                engineAvailable={rulesState.engine_available}
                recordsError={rulesState.records_error}
                targets={rulesState.targets ?? []}
                displays={rulesState.displays ?? []}
                onRecordsUpdated={handleRecordsUpdated}
              />
            ) : (
              <ErrorState
                title={t('automation.error.load_partial', 'Some automation data failed to load.')}
                description={
                  rulesLoadError ||
                  t('automation.refresh_failed', 'Failed to refresh automation data.')
                }
                retryLabel={t('common.retry', 'Retry')}
                onRetry={() => void loadRules()}
              />
            ))}

          {activeTab === 'simulator' && !rulesState && (
            <ErrorState
              title={t('automation.error.load_partial', 'Some automation data failed to load.')}
              description={
                rulesLoadError ||
                t('automation.refresh_failed', 'Failed to refresh automation data.')
              }
              retryLabel={t('common.retry', 'Retry')}
              onRetry={() => void loadRules()}
            />
          )}

          {/* 原生 hidden 保活：切离模拟器时保留表单草稿与结果，同时移出布局与键盘焦点链 */}
          {rulesState && (
            <div hidden={activeTab !== 'simulator'} data-testid="simulator-keepalive">
              <SimulatorTab isActive={activeTab === 'simulator'} state={rulesState} />
            </div>
          )}
        </>
      )}
    </section>
  );
}
