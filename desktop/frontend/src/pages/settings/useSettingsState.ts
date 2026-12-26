import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useApp } from '../../context/AppContext';
import { ApiError } from '../../lib/api';
import type { LanguagePreference, ThemePreference } from '../../types/api';
import type {
  LoadSectionOptions,
  SettingsConfirmAction,
  SettingsDomain,
  SettingsSyncContext,
} from './types';
import { useGeneralSettings } from './useGeneralSettings';
import { useHistorySettings } from './useHistorySettings';
import { useLoggingSettings } from './useLoggingSettings';
import { useRuntimeSettings } from './useRuntimeSettings';
import { extractErrorMessage, parseStrictNonNegativeInt } from './validation';

function focusFirstInvalidControl(): void {
  const focusNow = () => {
    const root = document.querySelector('[data-page="settings"]');
    if (!root) return;
    const target = root.querySelector<HTMLElement>('[aria-invalid="true"]:not([disabled])');
    target?.focus();
    target?.scrollIntoView?.({ block: 'nearest' });
  };
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
    window.requestAnimationFrame(focusNow);
  } else {
    setTimeout(focusNow, 0);
  }
}

export function useSettingsState() {
  const {
    loading: appLoading,
    theme,
    setTheme,
    language,
    setLanguage,
    locale,
    platform,
    daemon,
    startDaemon,
    stopDaemon,
    startingDaemon,
    stoppingDaemon,
    reloadBootstrap,
    subscribeResync,
    t,
    toast,
  } = useApp();

  const mountedRef = useRef(true);
  const latestRevisionRef = useRef<number | undefined>(undefined);
  const selfSavedSettingsRevRef = useRef<number | undefined>(undefined);
  const selfSavedLoggingRevRef = useRef<number | undefined>(undefined);
  const selfSavedHistoryRevRef = useRef<number | undefined>(undefined);
  const selfSavedRuntimeRevRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const [refreshing, setRefreshing] = useState(false);
  const [confirmAction, setConfirmAction] = useState<SettingsConfirmAction>(null);

  const advanceRevision = useCallback((rev: number | undefined) => {
    if (typeof rev !== 'number' || !Number.isFinite(rev)) return;
    if (latestRevisionRef.current === undefined || rev > latestRevisionRef.current) {
      latestRevisionRef.current = rev;
    }
  }, []);

  const recordSelfSavedRevision = useCallback((domain: SettingsDomain, rev: number | undefined) => {
    if (typeof rev !== 'number' || !Number.isFinite(rev)) return;
    if (domain === 'settings') selfSavedSettingsRevRef.current = rev;
    else if (domain === 'logging') selfSavedLoggingRevRef.current = rev;
    else if (domain === 'history') selfSavedHistoryRevRef.current = rev;
    else if (domain === 'runtime') selfSavedRuntimeRevRef.current = rev;
  }, []);

  const isSelfSavedRevision = useCallback((rev: number | undefined, domain?: SettingsDomain) => {
    if (typeof rev !== 'number' || !Number.isFinite(rev)) return false;
    if (domain === 'settings') return selfSavedSettingsRevRef.current === rev;
    if (domain === 'logging') return selfSavedLoggingRevRef.current === rev;
    if (domain === 'history') return selfSavedHistoryRevRef.current === rev;
    if (domain === 'runtime') return selfSavedRuntimeRevRef.current === rev;
    return (
      selfSavedSettingsRevRef.current === rev ||
      selfSavedLoggingRevRef.current === rev ||
      selfSavedHistoryRevRef.current === rev ||
      selfSavedRuntimeRevRef.current === rev
    );
  }, []);

  // 合并同一微任务内的多次历史回拉，确保保存 logging/runtime 后仅发 1 次 GET /settings/history
  const loadHistoryRef = useRef<((opts?: LoadSectionOptions) => Promise<void>) | null>(null);
  const historyRefreshQueuedRef = useRef(false);
  const historyRefreshOptsRef = useRef<LoadSectionOptions | undefined>(undefined);
  const refreshHistoryCoalesced = useCallback((opts?: LoadSectionOptions) => {
    historyRefreshOptsRef.current = {
      ...historyRefreshOptsRef.current,
      ...opts,
      forceHydrateDrafts:
        Boolean(historyRefreshOptsRef.current?.forceHydrateDrafts) ||
        Boolean(opts?.forceHydrateDrafts),
    };
    if (historyRefreshQueuedRef.current) return;
    historyRefreshQueuedRef.current = true;
    queueMicrotask(() => {
      historyRefreshQueuedRef.current = false;
      const mergedOpts = historyRefreshOptsRef.current;
      historyRefreshOptsRef.current = undefined;
      if (!mountedRef.current) return;
      void loadHistoryRef.current?.(mergedOpts);
    });
  }, []);

  const sync = useMemo<SettingsSyncContext>(
    () => ({
      mountedRef,
      latestRevisionRef,
      selfSavedSettingsRevRef,
      selfSavedLoggingRevRef,
      selfSavedHistoryRevRef,
      selfSavedRuntimeRevRef,
      advanceRevision,
      recordSelfSavedRevision,
      isSelfSavedRevision,
      refreshHistoryCoalesced,
      t,
      toast,
    }),
    [
      advanceRevision,
      recordSelfSavedRevision,
      isSelfSavedRevision,
      refreshHistoryCoalesced,
      t,
      toast,
    ],
  );

  // 通过 ref 桥接子域互调，避免 hook 声明循环依赖
  const loadLoggingRef = useRef<((opts?: LoadSectionOptions) => Promise<void>) | null>(null);
  const loadSettingsRef = useRef<((opts?: LoadSectionOptions) => Promise<void>) | null>(null);
  const loadRuntimeRef = useRef<((opts?: LoadSectionOptions) => Promise<void>) | null>(null);
  const runtimeLoadedOrOpenRef = useRef<() => boolean>(() => false);

  const handleProfileReloaded = useCallback(
    ({ forceHydrateDrafts }: { forceHydrateDrafts: boolean }) => {
      void loadLoggingRef.current?.({ forceHydrateDrafts });
      refreshHistoryCoalesced({ forceHydrateDrafts });
      if (runtimeLoadedOrOpenRef.current()) {
        void loadRuntimeRef.current?.({ forceHydrateDrafts });
      }
    },
    [refreshHistoryCoalesced],
  );

  const handleAfterRollback = useCallback(async () => {
    const tasks: Array<Promise<unknown>> = [reloadBootstrap()];
    if (loadSettingsRef.current) {
      tasks.push(loadSettingsRef.current({ forceHydrateDrafts: true }));
    }
    if (loadLoggingRef.current) {
      tasks.push(loadLoggingRef.current({ forceHydrateDrafts: true }));
    }
    if (runtimeLoadedOrOpenRef.current() && loadRuntimeRef.current) {
      tasks.push(loadRuntimeRef.current({ forceHydrateDrafts: true, notifyOnError: false }));
    }
    await Promise.all(tasks);
  }, [reloadBootstrap]);

  const general = useGeneralSettings(sync, handleProfileReloaded);
  const runtime = useRuntimeSettings(sync, platform);
  const effectivePlatform = runtime.runtimeState?.platform || platform;
  const logging = useLoggingSettings(sync, effectivePlatform);
  const history = useHistorySettings(sync, handleAfterRollback);

  loadSettingsRef.current = general.loadSettings;
  loadLoggingRef.current = logging.loadLogging;
  loadHistoryRef.current = history.loadHistory;
  loadRuntimeRef.current = runtime.loadRuntimeSettings;
  runtimeLoadedOrOpenRef.current = () =>
    runtime.runtimeOpenRef.current || Boolean(runtime.runtimeStateRef.current);

  const refreshAllSections = useCallback(
    async (opts?: LoadSectionOptions) => {
      if (!opts?.silent) {
        setRefreshing(true);
      }
      try {
        const tasks: Array<Promise<unknown>> = [
          general.loadSettings({ ...opts, notifyOnError: opts?.notifyOnError ?? !opts?.silent }),
          logging.loadLogging({ ...opts, notifyOnError: opts?.notifyOnError ?? !opts?.silent }),
          history.loadHistory({ ...opts, notifyOnError: opts?.notifyOnError ?? !opts?.silent }),
        ];
        if (runtime.runtimeOpenRef.current || runtime.runtimeStateRef.current) {
          tasks.push(
            runtime.loadRuntimeSettings({
              ...opts,
              notifyOnError: opts?.notifyOnError ?? !opts?.silent,
            }),
          );
        }
        await Promise.all(tasks);
      } finally {
        if (mountedRef.current && !opts?.silent) {
          setRefreshing(false);
        }
      }
    },
    [
      general.loadSettings,
      logging.loadLogging,
      history.loadHistory,
      runtime.loadRuntimeSettings,
      runtime.runtimeOpenRef,
      runtime.runtimeStateRef,
    ],
  );

  // 等待 bootstrap 就绪 (!appLoading) 后首拉，并在 daemon.connected 切换时静默同步刷新
  const initialLoadedRef = useRef(false);
  const prevConnectedRef = useRef<boolean | null>(null);
  useEffect(() => {
    if (appLoading) return;
    if (!initialLoadedRef.current) {
      initialLoadedRef.current = true;
      prevConnectedRef.current = daemon.connected;
      void general.loadSettings();
      void logging.loadLogging();
      void history.loadHistory();
      return;
    }
    if (prevConnectedRef.current !== daemon.connected) {
      prevConnectedRef.current = daemon.connected;
      void refreshAllSections({ silent: true });
    }
  }, [
    appLoading,
    daemon.connected,
    general.loadSettings,
    logging.loadLogging,
    history.loadHistory,
    refreshAllSections,
  ]);

  // 订阅 SSE resync / settings:history / overflow / ready / reconnect
  useEffect(() => {
    if (!subscribeResync) return;
    return subscribeResync((reason, revision) => {
      if (!mountedRef.current || appLoading) return;
      if (reason === 'history' && isSelfSavedRevision(revision)) {
        return;
      }
      void refreshAllSections({ silent: true });
    });
  }, [subscribeResync, appLoading, isSelfSavedRevision, refreshAllSections]);

  const daemonTransitioning = startingDaemon || stoppingDaemon || daemon.connecting;

  const handleToggleDaemon = useCallback(
    async (nextRunning: boolean) => {
      try {
        if (nextRunning) {
          await startDaemon();
        } else {
          await stopDaemon();
        }
        void logging.loadLogging({ silent: true });
        refreshHistoryCoalesced({ silent: true });
      } catch (err) {
        if (!(err instanceof ApiError)) {
          toast({ title: extractErrorMessage(err), tone: 'danger' });
        }
      }
    },
    [startDaemon, stopDaemon, logging.loadLogging, refreshHistoryCoalesced, toast],
  );

  const handleThemeChange = useCallback(
    async (next: ThemePreference) => {
      try {
        await setTheme(next);
        await general.loadSettings({ silent: true });
        recordSelfSavedRevision('settings', latestRevisionRef.current);
        refreshHistoryCoalesced({ silent: true });
      } catch (err) {
        const msg = extractErrorMessage(err);
        general.setLoadError(msg);
        if (!(err instanceof ApiError)) {
          toast({ title: msg, tone: 'danger' });
        }
      }
    },
    [
      setTheme,
      general.loadSettings,
      general.setLoadError,
      recordSelfSavedRevision,
      refreshHistoryCoalesced,
      toast,
    ],
  );

  const handleLanguageChange = useCallback(
    async (next: string) => {
      try {
        await setLanguage(next as LanguagePreference);
        await general.loadSettings({ silent: true });
        recordSelfSavedRevision('settings', latestRevisionRef.current);
        refreshHistoryCoalesced({ silent: true });
      } catch (err) {
        const msg = extractErrorMessage(err);
        general.setLoadError(msg);
        if (!(err instanceof ApiError)) {
          toast({ title: msg, tone: 'danger' });
        }
      }
    },
    [
      setLanguage,
      general.loadSettings,
      general.setLoadError,
      recordSelfSavedRevision,
      refreshHistoryCoalesced,
      toast,
    ],
  );

  // 危险操作门禁：Clean Now 严禁消费脏草稿或非法数值；retention_days===0 弹 ConfirmModal
  const handleCleanLogs = useCallback(async () => {
    if (logging.loggingDirty || logging.hasLoggingErrors) {
      toast({
        title: t(
          'settings.logging.clean_save_first',
          'Save or fix unsaved logging changes before cleaning log files.',
        ),
        tone: 'warning',
      });
      return;
    }
    const persistedRetention =
      logging.loggingState?.config?.retention_days !== undefined
        ? logging.loggingState.config.retention_days
        : parseStrictNonNegativeInt(logging.loggingDraft.retentionDays);
    if (persistedRetention === null || persistedRetention < 0) {
      toast({
        title: t(
          'settings.logging.clean_save_first',
          'Save or fix unsaved logging changes before cleaning log files.',
        ),
        tone: 'warning',
      });
      return;
    }
    if (persistedRetention === 0) {
      setConfirmAction({ kind: 'clean-logs-zero', retentionDays: 0 });
      return;
    }
    await logging.executeCleanLogs(persistedRetention);
  }, [
    logging.loggingDirty,
    logging.hasLoggingErrors,
    logging.loggingState,
    logging.loggingDraft.retentionDays,
    logging.executeCleanLogs,
    t,
    toast,
  ]);

  const handleResetLogDefaults = useCallback(() => {
    setConfirmAction({ kind: 'reset-logging' });
  }, []);

  const handleRestoreHistory = useCallback((snapshotId: string) => {
    setConfirmAction({ kind: 'restore-history', snapshotId });
  }, []);

  const handleCloseConfirm = useCallback(() => {
    setConfirmAction(null);
  }, []);

  const handleExecuteConfirm = useCallback(async () => {
    const action = confirmAction;
    if (!action) return;
    setConfirmAction(null);
    if (action.kind === 'clean-logs-zero') {
      await logging.executeCleanLogs(action.retentionDays);
    } else if (action.kind === 'reset-logging') {
      await logging.executeResetLogDefaults();
    } else if (action.kind === 'restore-history') {
      await history.executeRestoreHistory(action.snapshotId);
    }
  }, [
    confirmAction,
    logging.executeCleanLogs,
    logging.executeResetLogDefaults,
    history.executeRestoreHistory,
  ]);

  // 串行保存多脏分区并推进 latestRevisionRef；第 k 步失败立即中止并保留 k..n 脏草稿
  const handleSaveAllDirty = useCallback(async (): Promise<boolean> => {
    if (runtime.runtimeDirty && runtime.hasRuntimeErrors && !runtime.runtimeOpenRef.current) {
      runtime.setRuntimeOpen(true);
      focusFirstInvalidControl();
      return false;
    }
    if (
      (logging.loggingDirty && logging.hasLoggingErrors) ||
      (history.historyStepsDirty && Boolean(history.historyStepsError)) ||
      (runtime.runtimeDirty && runtime.hasRuntimeErrors)
    ) {
      focusFirstInvalidControl();
    }

    let savedAnyHistoryAffecting = false;
    try {
      if (logging.loggingDirty) {
        const ok = await logging.handleSaveLogging({ skipHistoryRefresh: true });
        if (!ok) {
          focusFirstInvalidControl();
          return false;
        }
        savedAnyHistoryAffecting = true;
      }
      if (history.historyStepsDirty) {
        const ok = await history.handleSaveHistorySteps({ skipHistoryRefresh: true });
        if (!ok) {
          focusFirstInvalidControl();
          return false;
        }
      }
      if (runtime.runtimeDirty) {
        const ok = await runtime.handleSaveRuntime({ skipHistoryRefresh: true });
        if (!ok) {
          if (!runtime.runtimeOpenRef.current) {
            runtime.setRuntimeOpen(true);
          }
          focusFirstInvalidControl();
          return false;
        }
        savedAnyHistoryAffecting = true;
      }
      return true;
    } finally {
      if (savedAnyHistoryAffecting) {
        refreshHistoryCoalesced();
      }
    }
  }, [
    logging.loggingDirty,
    logging.hasLoggingErrors,
    logging.handleSaveLogging,
    history.historyStepsDirty,
    history.historyStepsError,
    history.handleSaveHistorySteps,
    runtime.runtimeDirty,
    runtime.hasRuntimeErrors,
    runtime.runtimeOpenRef,
    runtime.setRuntimeOpen,
    runtime.handleSaveRuntime,
    refreshHistoryCoalesced,
  ]);

  const remoteUpdated =
    logging.loggingRemoteUpdated || history.historyRemoteUpdated || runtime.runtimeRemoteUpdated;

  const handleReloadLatestRemote = useCallback(() => {
    if (logging.loggingRemoteUpdated) logging.handleReloadLatestLogging();
    if (history.historyRemoteUpdated) history.handleReloadLatestHistory();
    if (runtime.runtimeRemoteUpdated) runtime.handleReloadLatestRuntime();
  }, [
    logging.loggingRemoteUpdated,
    logging.handleReloadLatestLogging,
    history.historyRemoteUpdated,
    history.handleReloadLatestHistory,
    runtime.runtimeRemoteUpdated,
    runtime.handleReloadLatestRuntime,
  ]);

  const handleKeepDraftRemote = useCallback(() => {
    if (logging.loggingRemoteUpdated) logging.handleKeepDraftLogging();
    if (history.historyRemoteUpdated) history.handleKeepDraftHistory();
    if (runtime.runtimeRemoteUpdated) runtime.handleKeepDraftRuntime();
  }, [
    logging.loggingRemoteUpdated,
    logging.handleKeepDraftLogging,
    history.historyRemoteUpdated,
    history.handleKeepDraftHistory,
    runtime.runtimeRemoteUpdated,
    runtime.handleKeepDraftRuntime,
  ]);

  const staleErrors = useMemo(() => {
    const list: string[] = [];
    if (general.staleError) list.push(general.staleError);
    if (logging.loggingStaleError) list.push(logging.loggingStaleError);
    if (history.historyStaleError) list.push(history.historyStaleError);
    if (runtime.runtimeStaleError) list.push(runtime.runtimeStaleError);
    return Array.from(new Set(list));
  }, [
    general.staleError,
    logging.loggingStaleError,
    history.historyStaleError,
    runtime.runtimeStaleError,
  ]);

  const staleError = staleErrors.join(' · ');

  return {
    theme,
    language,
    locale,
    platform,
    daemon,
    daemonTransitioning,
    t,
    refreshing,
    settings: general.settings,
    loadError: general.loadError,
    staleError,
    remoteUpdated,
    handleReloadLatestRemote,
    handleKeepDraftRemote,
    confirmAction,
    handleCloseConfirm,
    handleExecuteConfirm,
    loadSettings: general.loadSettings,
    refreshAllSections,
    savingStartup: general.savingStartup,
    profileBusy: general.profileBusy,
    // Logging
    loggingState: logging.loggingState,
    loggingLoading: logging.loggingLoading,
    loggingError: logging.loggingError,
    loggingDraft: logging.loggingDraft,
    loggingValidationErrors: logging.loggingValidationErrors,
    hasLoggingErrors: logging.hasLoggingErrors,
    loggingDirty: logging.loggingDirty,
    loggingSaving: logging.loggingSaving,
    loggingAction: logging.loggingAction,
    loadLogging: logging.loadLogging,
    updateLoggingDraft: logging.updateLoggingDraft,
    handlePickLogDir: logging.handlePickLogDir,
    handleOpenLogDir: logging.handleOpenLogDir,
    handleCleanLogs,
    handleResetLogDefaults,
    handleDiscardLogDraft: logging.handleDiscardLogDraft,
    handleSaveLogging: logging.handleSaveLogging,
    // History
    historyState: history.historyState,
    historyLoading: history.historyLoading,
    historyError: history.historyError,
    historyMaxStepsInput: history.historyMaxStepsInput,
    setHistoryMaxStepsInput: history.setHistoryMaxStepsInput,
    historyMinSteps: history.historyMinSteps,
    historyMaxAllowedSteps: history.historyMaxAllowedSteps,
    historyStepsError: history.historyStepsError,
    historyStepsDirty: history.historyStepsDirty,
    historySavingSteps: history.historySavingSteps,
    historyAction: history.historyAction,
    restoringSnapshotId: history.restoringSnapshotId,
    loadHistory: history.loadHistory,
    handleDiscardHistorySteps: history.handleDiscardHistorySteps,
    handleSaveHistorySteps: history.handleSaveHistorySteps,
    handleUndoHistory: history.handleUndoHistory,
    handleRestoreHistory,
    // Runtime
    runtimeOpen: runtime.runtimeOpen,
    runtimeLoading: runtime.runtimeLoading,
    runtimeError: runtime.runtimeError,
    runtimeSaving: runtime.runtimeSaving,
    pickingRuntimeField: runtime.pickingRuntimeField,
    runtimeState: runtime.runtimeState,
    toolPath: runtime.toolPath,
    setToolPath: runtime.setToolPath,
    busctlPath: runtime.busctlPath,
    setBusctlPath: runtime.setBusctlPath,
    udevadmPath: runtime.udevadmPath,
    setUdevadmPath: runtime.setUdevadmPath,
    runtimeValidationErrors: runtime.runtimeValidationErrors,
    hasRuntimeErrors: runtime.hasRuntimeErrors,
    runtimeDirty: runtime.runtimeDirty,
    loadRuntimeSettings: runtime.loadRuntimeSettings,
    handleToggleRuntimeSection: runtime.handleToggleRuntimeSection,
    handlePickRuntimeTool: runtime.handlePickRuntimeTool,
    handleDiscardRuntime: runtime.handleDiscardRuntime,
    handleSaveRuntime: runtime.handleSaveRuntime,
    // General & Profile
    handleToggleDaemon,
    handleThemeChange,
    handleLanguageChange,
    handleToggleAutostart: general.handleToggleAutostart,
    runProfileAction: general.runProfileAction,
    handleConfirmOverwrite: general.handleConfirmOverwrite,
    handleCancelOverwrite: general.handleCancelOverwrite,
    handleSaveAllDirty,
  };
}
