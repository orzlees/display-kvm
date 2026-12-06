import { CalendarClock, FlaskConical, History, Play, RefreshCw, WifiOff, Zap } from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import { Button, EmptyState, ErrorState, PageSkeleton, SegmentedControl } from '../components/ui';
import { useApp } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { ApiError, api } from '../lib/api';
import type { AutomationRecord, RulesStateResponse, SchedulesStateResponse } from '../types/api';
import { RecordsTab } from './ops/RecordsTab';
import { RulesTab } from './ops/RulesTab';
import { SchedulesTab } from './ops/SchedulesTab';
import { SimulatorTab } from './ops/SimulatorTab';

type AutomationTabId = 'rules' | 'schedules' | 'records' | 'simulator';

export function AutomationPage() {
  const {
    daemon,
    loading: appLoading,
    startDaemon,
    startingDaemon,
    reconnect,
    requestGuardedAction,
    t,
    toast,
  } = useApp();

  const [activeTab, setActiveTab] = useState<AutomationTabId>('rules');
  const [loading, setLoading] = useState(true);
  const [rulesState, setRulesState] = useState<RulesStateResponse | null>(null);
  const [schedulesState, setSchedulesState] = useState<SchedulesStateResponse | null>(null);
  const [errorText, setErrorText] = useState<string>('');

  const loadRules = useCallback(async () => {
    const data = await api.getRules();
    setRulesState(data);
    return data;
  }, []);

  const loadSchedules = useCallback(async () => {
    const data = await api.getSchedules();
    setSchedulesState(data);
    return data;
  }, []);

  const loadAll = useCallback(async () => {
    setLoading(true);
    setErrorText('');
    try {
      const [rulesRes, schedRes] = await Promise.allSettled([api.getRules(), api.getSchedules()]);
      if (rulesRes.status === 'fulfilled') {
        setRulesState(rulesRes.value);
      }
      if (schedRes.status === 'fulfilled') {
        setSchedulesState(schedRes.value);
      }
      if (rulesRes.status === 'rejected' && schedRes.status === 'rejected') {
        const err = rulesRes.reason;
        const msg = err instanceof ApiError ? err.message : String(err);
        setErrorText(msg);
      }
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (appLoading) return;
    if (!daemon.connected) {
      setLoading(false);
      setRulesState(null);
      setSchedulesState(null);
      setErrorText('');
      return;
    }
    void loadAll();
  }, [appLoading, daemon.connected, loadAll]);

  const handleRefreshTab = async () => {
    try {
      if (activeTab === 'schedules') {
        await loadSchedules();
      } else {
        await loadRules();
      }
    } catch (err) {
      toast({
        title: err instanceof ApiError ? err.message : String(err),
        tone: 'danger',
      });
    }
  };

  const handleRecordsUpdated = (records: AutomationRecord[], engineAvailable: boolean) => {
    setRulesState((prev) =>
      prev
        ? { ...prev, records, engine_available: engineAvailable, records_error: undefined }
        : prev,
    );
  };

  const tabOptions: Array<{
    value: AutomationTabId;
    label: string;
    icon: React.ReactNode;
  }> = [
    {
      value: 'rules',
      label: t('automation.tab.rules', 'Event Rules'),
      icon: <Zap className="h-3.5 w-3.5" />,
    },
    {
      value: 'schedules',
      label: t('automation.tab.schedules', 'Schedules'),
      icon: <CalendarClock className="h-3.5 w-3.5" />,
    },
    {
      value: 'records',
      label: t('automation.tab.records', 'Execution Records'),
      icon: <History className="h-3.5 w-3.5" />,
    },
    {
      value: 'simulator',
      label: t('automation.tab.simulator', 'Event Simulator'),
      icon: <FlaskConical className="h-3.5 w-3.5" />,
    },
  ];

  const isOffline = !daemon.connected;
  const hasLoadFailure = !isOffline && !loading && !rulesState && !schedulesState;

  usePageShortcuts({
    onRefresh: daemon.connected && !loading ? () => void loadAll() : undefined,
  });

  return (
    <section data-page="automation" className="space-y-5">
      <PageHeader
        title={t('automation.title', 'Automation')}
        description={t('automation.short_subtitle', 'Manage event rules, schedules, and dry runs')}
        tooltip={t(
          'automation.subtitle',
          '设置插拔 USB 扩展坞、系统唤醒或每天固定时间时自动切换显示器输入，无需手动操作。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          <Button
            size="sm"
            variant="secondary"
            disabled={!daemon.connected || loading}
            icon={<RefreshCw className="h-3.5 w-3.5" />}
            onClick={() => void loadAll()}
          >
            {t('common.refresh', 'Refresh')}
          </Button>
        }
      />

      <SegmentedControl<AutomationTabId>
        ariaLabel={t('automation.title', 'Automation Sections')}
        options={tabOptions}
        value={activeTab}
        onChange={(next) => {
          if (next === activeTab) return;
          requestGuardedAction(() => setActiveTab(next));
        }}
      />

      {appLoading || loading ? (
        <PageSkeleton variant="list" label={t('common.loading_page', 'Loading page content…')} />
      ) : isOffline ? (
        <EmptyState
          icon={<WifiOff className="h-5 w-5" />}
          title={t('rules.disconnected', 'Automation backend unavailable')}
          description={t(
            'automation.offline_desc',
            '启动 displaykvmd 后台服务后，即可配置和管理自动化事件规则与定时任务。',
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
      ) : hasLoadFailure ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={errorText || t('rules.disconnected', 'Automation backend unavailable')}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadAll()}
        />
      ) : (
        <>
          {activeTab === 'rules' && rulesState && (
            <RulesTab
              state={rulesState}
              onStateChange={setRulesState}
              onRefresh={handleRefreshTab}
            />
          )}
          {activeTab === 'schedules' && schedulesState && (
            <SchedulesTab
              state={schedulesState}
              onStateChange={setSchedulesState}
              onRefresh={handleRefreshTab}
            />
          )}
          {activeTab === 'records' && rulesState && (
            <RecordsTab
              records={rulesState.records ?? []}
              engineAvailable={rulesState.engine_available}
              recordsError={rulesState.records_error}
              targets={rulesState.targets ?? []}
              displays={rulesState.displays ?? []}
              onRecordsUpdated={handleRecordsUpdated}
            />
          )}
          {activeTab === 'simulator' && rulesState && <SimulatorTab state={rulesState} />}
        </>
      )}
    </section>
  );
}
