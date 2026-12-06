import { useCallback, useEffect, useMemo, useState } from 'react';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type {
  HistoryListResponse,
  LanguagePreference,
  LoggingResponse,
  LogLevel,
  RuntimeSettingsResponse,
  RuntimeToolField,
  SettingsResponse,
  ThemePreference,
} from '../../types/api';
import type { LoggingDraft, LoggingValidationErrors } from './LoggingSettingsCard';
import type { RuntimeValidationErrors } from './RuntimePathsCard';

const VALID_LOG_LEVELS = new Set(['debug', 'info', 'warn', 'error']);

const DEFAULT_LOGGING_DRAFT: LoggingDraft = {
  dir: '',
  level: 'info',
  maxSizeMB: '20',
  autoClean: true,
  retentionDays: '14',
};

function isValidOptionalAbsolutePath(raw: string): boolean {
  const trimmed = raw.trim();
  if (trimmed === '') return true;
  if (/[\0\r\n]/.test(trimmed)) return false;
  if (trimmed.startsWith('/')) return true;
  if (/^[A-Za-z]:[\\/]/.test(trimmed)) return true;
  if (/^\\\\[^\\]+\\[^\\]+/.test(trimmed)) return true;
  return false;
}

function parseStrictNonNegativeInt(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  if (!Number.isSafeInteger(parsed)) return null;
  return parsed;
}

function loggingResponseToDraft(resp: LoggingResponse): LoggingDraft {
  return {
    dir: resp.config?.dir ?? '',
    level: (resp.config?.level || 'info') as LogLevel,
    maxSizeMB: String(resp.config?.max_size_mb ?? 20),
    autoClean: Boolean(resp.config?.auto_clean ?? true),
    retentionDays: String(resp.config?.retention_days ?? 14),
  };
}

function formatFreedBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function extractErrorMessage(err: unknown): string {
  return err instanceof ApiError ? err.message : String(err);
}

export function useSettingsState() {
  const {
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
    t,
    toast,
  } = useApp();

  // 1. 核心设置、自启与配置文件状态
  const [settings, setSettings] = useState<SettingsResponse | null>(null);
  const [loadError, setLoadError] = useState<string>('');
  const [savingStartup, setSavingStartup] = useState<'service' | 'desktop' | null>(null);
  const [profileBusy, setProfileBusy] = useState(false);

  // 2. 日志策略状态与草稿
  const [loggingState, setLoggingState] = useState<LoggingResponse | null>(null);
  const [loggingLoading, setLoggingLoading] = useState(true);
  const [loggingError, setLoggingError] = useState('');
  const [loggingDraft, setLoggingDraft] = useState<LoggingDraft>(DEFAULT_LOGGING_DRAFT);
  const [loggingSaving, setLoggingSaving] = useState(false);
  const [loggingAction, setLoggingAction] = useState<'pick' | 'open' | 'clean' | 'reset' | null>(
    null,
  );

  // 3. 配置改动历史状态与步数草稿
  const [historyState, setHistoryState] = useState<HistoryListResponse | null>(null);
  const [historyLoading, setHistoryLoading] = useState(true);
  const [historyError, setHistoryError] = useState('');
  const [historyMaxStepsInput, setHistoryMaxStepsInput] = useState('10');
  const [historySavingSteps, setHistorySavingSteps] = useState(false);
  const [historyAction, setHistoryAction] = useState<'undo' | 'restore' | null>(null);
  const [restoringSnapshotId, setRestoringSnapshotId] = useState<string | null>(null);

  // 4. 高级运行时工具路径（默认折叠，仅展开时经由独立 /api/v1/settings/runtime 端点读写）
  const [runtimeOpen, setRuntimeOpen] = useState(false);
  const [runtimeLoading, setRuntimeLoading] = useState(false);
  const [runtimeError, setRuntimeError] = useState('');
  const [runtimeSaving, setRuntimeSaving] = useState(false);
  const [pickingRuntimeField, setPickingRuntimeField] = useState<RuntimeToolField | null>(null);
  const [runtimeState, setRuntimeState] = useState<RuntimeSettingsResponse | null>(null);
  const [toolPath, setToolPath] = useState('');
  const [busctlPath, setBusctlPath] = useState('');
  const [udevadmPath, setUdevadmPath] = useState('');

  const loadSettings = useCallback(
    async (opts?: { notifyOnError?: boolean }) => {
      setLoadError('');
      try {
        const resp = await api.getSettings();
        if (resp && typeof resp === 'object' && 'revision' in resp) {
          setSettings(resp);
        }
      } catch (err) {
        const msg = extractErrorMessage(err);
        setLoadError(msg);
        if (opts?.notifyOnError) {
          toast({ title: msg, tone: 'danger' });
        }
      }
    },
    [toast],
  );

  const loadLogging = useCallback(
    async (opts?: { notifyOnError?: boolean }) => {
      setLoggingLoading(true);
      setLoggingError('');
      try {
        const resp = await api.getLogging();
        if (resp && typeof resp === 'object' && 'config' in resp && resp.config) {
          setLoggingState(resp);
          setLoggingDraft(loggingResponseToDraft(resp));
        }
      } catch (err) {
        const msg = extractErrorMessage(err);
        setLoggingError(msg);
        if (opts?.notifyOnError) {
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        setLoggingLoading(false);
      }
    },
    [toast],
  );

  const loadHistory = useCallback(
    async (opts?: { notifyOnError?: boolean }) => {
      setHistoryLoading(true);
      setHistoryError('');
      try {
        const resp = await api.getSettingsHistory();
        if (resp && typeof resp === 'object' && Array.isArray(resp.items)) {
          setHistoryState(resp);
          setHistoryMaxStepsInput(String(resp.max_steps ?? 10));
        }
      } catch (err) {
        const msg = extractErrorMessage(err);
        setHistoryError(msg);
        if (opts?.notifyOnError) {
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        setHistoryLoading(false);
      }
    },
    [toast],
  );

  const loadRuntimeSettings = useCallback(
    async (opts?: { notifyOnError?: boolean }) => {
      setRuntimeLoading(true);
      setRuntimeError('');
      try {
        const resp = await api.getRuntimeSettings();
        setRuntimeState(resp);
        setToolPath(resp.runtime?.tool_path ?? '');
        setBusctlPath(resp.runtime?.busctl_path ?? '');
        setUdevadmPath(resp.runtime?.udevadm_path ?? '');
      } catch (err) {
        const msg = extractErrorMessage(err);
        setRuntimeError(msg);
        if (opts?.notifyOnError !== false) {
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        setRuntimeLoading(false);
      }
    },
    [toast],
  );

  const refreshAllSections = useCallback(async () => {
    const tasks: Array<Promise<unknown>> = [
      loadSettings({ notifyOnError: true }),
      loadLogging({ notifyOnError: true }),
      loadHistory({ notifyOnError: true }),
    ];
    if (runtimeOpen || runtimeState) {
      tasks.push(loadRuntimeSettings({ notifyOnError: true }));
    }
    await Promise.all(tasks);
  }, [loadSettings, loadLogging, loadHistory, loadRuntimeSettings, runtimeOpen, runtimeState]);

  useEffect(() => {
    void loadSettings();
    void loadLogging();
    void loadHistory();
  }, [loadSettings, loadLogging, loadHistory]);

  const handleToggleRuntimeSection = useCallback(() => {
    setRuntimeOpen((prev) => {
      const nextOpen = !prev;
      if (nextOpen && !runtimeState && !runtimeLoading) {
        void loadRuntimeSettings();
      }
      return nextOpen;
    });
  }, [runtimeState, runtimeLoading, loadRuntimeSettings]);

  const daemonTransitioning = startingDaemon || stoppingDaemon || daemon.connecting;

  const handleToggleDaemon = useCallback(
    async (nextRunning: boolean) => {
      try {
        if (nextRunning) {
          await startDaemon();
          // 后台启动后刷新日志与历史，确保双端协同状态及时反映
          void loadLogging();
          void loadHistory();
        } else {
          await stopDaemon();
          void loadLogging();
          void loadHistory();
        }
      } catch (err) {
        // startDaemon / stopDaemon 在非静默模式下已触发 Toast，此处补充非 ApiError 兜底并避免静默吞错
        if (!(err instanceof ApiError)) {
          toast({ title: extractErrorMessage(err), tone: 'danger' });
        }
      }
    },
    [startDaemon, stopDaemon, loadLogging, loadHistory, toast],
  );

  const handleThemeChange = useCallback(
    async (next: ThemePreference) => {
      try {
        await setTheme(next);
        await loadSettings();
        void loadHistory();
      } catch (err) {
        const msg = extractErrorMessage(err);
        setLoadError(msg);
        if (!(err instanceof ApiError)) {
          toast({ title: msg, tone: 'danger' });
        }
      }
    },
    [setTheme, loadSettings, loadHistory, toast],
  );

  const handleLanguageChange = useCallback(
    async (next: string) => {
      try {
        await setLanguage(next as LanguagePreference);
        await loadSettings();
        void loadHistory();
      } catch (err) {
        const msg = extractErrorMessage(err);
        setLoadError(msg);
        if (!(err instanceof ApiError)) {
          toast({ title: msg, tone: 'danger' });
        }
      }
    },
    [setLanguage, loadSettings, loadHistory, toast],
  );

  const handleToggleAutostart = useCallback(
    async (kind: 'service' | 'desktop', nextEnabled: boolean) => {
      setSavingStartup(kind);
      try {
        // 普通设置保存严禁附带 tool_path / busctl_path / udevadm_path
        const payload =
          kind === 'service'
            ? { revision: settings?.revision, service_enabled: nextEnabled }
            : { revision: settings?.revision, desktop_enabled: nextEnabled };
        const resp = await api.updateSettings(payload);
        setSettings(resp);

        const problems = resp.result?.problems ?? [];
        const failedOutcome =
          (kind === 'service' &&
            resp.result?.service?.attempted &&
            !resp.result.service.succeeded) ||
          (kind === 'desktop' && resp.result?.desktop?.attempted && !resp.result.desktop.succeeded);

        if (problems.length > 0 || failedOutcome) {
          toast({
            title: t(
              'settings.notice.partial_save',
              'Startup setting update did not fully complete.',
            ),
            description: problems[0]?.message,
            tone: 'warning',
          });
        } else {
          toast({
            title: t('settings.notice.saved_login', 'Login startup setting saved.'),
            tone: 'success',
          });
        }
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setSavingStartup(null);
      }
    },
    [settings?.revision, t, toast],
  );

  const runProfileAction = useCallback(
    async (action: () => Promise<SettingsResponse>, successMsg: string) => {
      setProfileBusy(true);
      try {
        const resp = await action();
        setSettings(resp);
        if (resp.canceled) {
          toast({
            title: t('settings.notice.cancel_choose', 'File dialog canceled.'),
            tone: 'info',
          });
        } else if (resp.overwrite_required || resp.pending_overwrite?.path) {
          toast({
            title: t(
              'settings.notice.overwrite',
              'Target file already exists. Please confirm overwrite.',
            ),
            tone: 'warning',
          });
        } else {
          toast({ title: successMsg, tone: 'success' });
          void loadLogging();
          void loadHistory();
          if (runtimeOpen) {
            void loadRuntimeSettings();
          }
        }
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setProfileBusy(false);
      }
    },
    [t, toast, runtimeOpen, loadLogging, loadHistory, loadRuntimeSettings],
  );

  const handleConfirmOverwrite = useCallback(async () => {
    setProfileBusy(true);
    try {
      const resp = await api.confirmSettingsOverwrite();
      setSettings(resp);
      toast({
        title: t('settings.notice.file_saved', 'Configuration profile overwritten and saved.'),
        tone: 'success',
      });
      void loadLogging();
      void loadHistory();
      if (runtimeOpen) {
        void loadRuntimeSettings();
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setProfileBusy(false);
    }
  }, [t, toast, runtimeOpen, loadLogging, loadHistory, loadRuntimeSettings]);

  const handleCancelOverwrite = useCallback(async () => {
    setProfileBusy(true);
    try {
      const resp = await api.cancelSettingsOverwrite();
      setSettings(resp);
      toast({
        title: t('settings.notice.cancel_overwrite', 'Overwrite canceled.'),
        tone: 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setProfileBusy(false);
    }
  }, [t, toast]);

  // === 日志分区：即时校验、脏状态、保存/重置与原生目录/清理动作 ===
  const updateLoggingDraft = useCallback((patch: Partial<LoggingDraft>) => {
    setLoggingDraft((prev) => ({ ...prev, ...patch }));
  }, []);

  const loggingValidationErrors = useMemo<LoggingValidationErrors>(() => {
    const errors: LoggingValidationErrors = {};
    if (!VALID_LOG_LEVELS.has(loggingDraft.level)) {
      errors.level = t(
        'settings.logging.error.invalid_level',
        'Log level must be debug, info, warn, or error.',
      );
    }
    if (!isValidOptionalAbsolutePath(loggingDraft.dir)) {
      errors.dir = t(
        'settings.logging.error.invalid_dir',
        'Log directory must be empty (default) or a valid absolute path.',
      );
    }
    const maxMB = parseStrictNonNegativeInt(loggingDraft.maxSizeMB);
    if (maxMB === null || maxMB < 1 || maxMB > 500) {
      errors.maxSizeMB = t(
        'settings.logging.error.invalid_max_size',
        'Max single file size must be an integer between 1 and 500 MB.',
      );
    }
    const retention = parseStrictNonNegativeInt(loggingDraft.retentionDays);
    if (retention === null || retention < 0 || retention > 3650) {
      errors.retentionDays = t(
        'settings.logging.error.invalid_retention',
        'Retention days must be an integer between 0 and 3650.',
      );
    }
    return errors;
  }, [loggingDraft, t]);

  const hasLoggingErrors = useMemo(
    () => Object.values(loggingValidationErrors).some(Boolean),
    [loggingValidationErrors],
  );

  const loggingDirty = useMemo(() => {
    if (!loggingState) return false;
    const base = loggingResponseToDraft(loggingState);
    return (
      loggingDraft.dir.trim() !== base.dir.trim() ||
      loggingDraft.level !== base.level ||
      loggingDraft.maxSizeMB.trim() !== base.maxSizeMB.trim() ||
      loggingDraft.autoClean !== base.autoClean ||
      loggingDraft.retentionDays.trim() !== base.retentionDays.trim()
    );
  }, [loggingState, loggingDraft]);

  const handleDiscardLogDraft = useCallback(() => {
    if (!loggingState) return;
    setLoggingDraft(loggingResponseToDraft(loggingState));
  }, [loggingState]);

  const handleSaveLogging = useCallback(async (): Promise<boolean> => {
    if (hasLoggingErrors) {
      toast({
        title: t(
          'settings.logging.error.validation_failed',
          'Please fix invalid logging settings before saving.',
        ),
        tone: 'danger',
      });
      return false;
    }
    const maxMB = parseStrictNonNegativeInt(loggingDraft.maxSizeMB);
    const retention = parseStrictNonNegativeInt(loggingDraft.retentionDays);
    if (maxMB === null || retention === null) return false;

    setLoggingSaving(true);
    try {
      const resp = await api.updateLogging({
        revision: loggingState?.revision,
        dir: loggingDraft.dir.trim(),
        level: loggingDraft.level,
        max_size_mb: maxMB,
        auto_clean: loggingDraft.autoClean,
        retention_days: retention,
      });
      setLoggingState(resp);
      setLoggingDraft(loggingResponseToDraft(resp));
      toast({
        title: t('settings.logging.saved', 'Logging policy saved and applied.'),
        tone: 'success',
      });
      void loadSettings();
      void loadHistory();
      return true;
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
      return false;
    } finally {
      setLoggingSaving(false);
    }
  }, [hasLoggingErrors, loggingDraft, loggingState?.revision, t, toast, loadSettings, loadHistory]);

  const handlePickLogDir = useCallback(async () => {
    setLoggingAction('pick');
    try {
      const resp = await api.pickLoggingDir({
        dir: loggingDraft.dir.trim() || loggingState?.effective_dir || '',
      });
      if (resp.canceled || !resp.path) {
        toast({
          title: t('settings.notice.cancel_choose', 'File dialog canceled.'),
          tone: 'info',
        });
        return;
      }
      setLoggingDraft((prev) => ({ ...prev, dir: resp.path }));
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setLoggingAction(null);
    }
  }, [loggingDraft.dir, loggingState?.effective_dir, t, toast]);

  const handleOpenLogDir = useCallback(async () => {
    setLoggingAction('open');
    try {
      const dirToOpen =
        loggingDraft.dir.trim() && isValidOptionalAbsolutePath(loggingDraft.dir) && !loggingDirty
          ? loggingDraft.dir.trim()
          : undefined;
      const resp = await api.openLoggingDir(dirToOpen ? { dir: dirToOpen } : {});
      toast({
        title: t('settings.logging.opened_dir', 'Opened log folder in file manager.'),
        description: resp.dir,
        tone: 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setLoggingAction(null);
    }
  }, [loggingDraft.dir, loggingDirty, t, toast]);

  const handleCleanLogs = useCallback(async () => {
    setLoggingAction('clean');
    try {
      const retention = parseStrictNonNegativeInt(loggingDraft.retentionDays);
      const resp = await api.cleanLogging(
        retention !== null && retention >= 0 ? { retention_days: retention } : {},
      );
      if (resp.removed_files > 0) {
        toast({
          title: t(
            'settings.logging.cleaned',
            { count: resp.removed_files, size: formatFreedBytes(resp.freed_bytes) },
            `Removed ${resp.removed_files} archived log file(s), freed ${formatFreedBytes(resp.freed_bytes)}.`,
          ),
          description: resp.dir,
          tone: 'success',
        });
      } else {
        toast({
          title: t('settings.logging.clean_empty', 'No expired log archives to remove.'),
          description: resp.dir,
          tone: 'info',
        });
      }
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setLoggingAction(null);
    }
  }, [loggingDraft.retentionDays, t, toast]);

  const handleResetLogDefaults = useCallback(async () => {
    setLoggingAction('reset');
    try {
      const resp = await api.resetLogging();
      setLoggingState(resp);
      setLoggingDraft(loggingResponseToDraft(resp));
      toast({
        title: t('settings.logging.reset_done', 'Logging policy restored to defaults.'),
        tone: 'success',
      });
      void loadSettings();
      void loadHistory();
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setLoggingAction(null);
    }
  }, [t, toast, loadSettings, loadHistory]);

  // === 配置与改动历史：步数配置（0–50）、一键撤销与按项回退 ===
  const historyStepsError = useMemo(() => {
    const parsed = parseStrictNonNegativeInt(historyMaxStepsInput);
    if (parsed === null || parsed < 0 || parsed > 50) {
      return t(
        'settings.history.error.invalid_steps',
        'History retention steps must be an integer between 0 and 50.',
      );
    }
    return '';
  }, [historyMaxStepsInput, t]);

  const historyStepsDirty = useMemo(() => {
    if (!historyState) return false;
    return historyMaxStepsInput.trim() !== String(historyState.max_steps);
  }, [historyState, historyMaxStepsInput]);

  const handleDiscardHistorySteps = useCallback(() => {
    if (!historyState) return;
    setHistoryMaxStepsInput(String(historyState.max_steps));
  }, [historyState]);

  const handleSaveHistorySteps = useCallback(async (): Promise<boolean> => {
    if (historyStepsError) {
      toast({ title: historyStepsError, tone: 'danger' });
      return false;
    }
    const maxSteps = parseStrictNonNegativeInt(historyMaxStepsInput);
    if (maxSteps === null) return false;

    setHistorySavingSteps(true);
    try {
      const resp = await api.updateSettingsHistoryConfig({
        revision: historyState?.revision,
        max_steps: maxSteps,
      });
      setHistoryState(resp);
      setHistoryMaxStepsInput(String(resp.max_steps));
      toast({
        title: t('settings.history.steps_saved', 'History retention steps saved.'),
        tone: 'success',
      });
      void loadSettings();
      return true;
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
      return false;
    } finally {
      setHistorySavingSteps(false);
    }
  }, [historyStepsError, historyMaxStepsInput, historyState?.revision, t, toast, loadSettings]);

  const syncAfterRollback = useCallback(
    async (resp: {
      revision: number;
      max_steps: number;
      min_steps: number;
      max_allowed_steps: number;
      enabled: boolean;
      can_undo: boolean;
      daemon_connected: boolean;
      items: HistoryListResponse['items'];
    }) => {
      setHistoryState((prev) => ({
        revision: resp.revision,
        max_steps: resp.max_steps,
        min_steps: resp.min_steps,
        max_allowed_steps: resp.max_allowed_steps,
        enabled: resp.enabled,
        can_undo: resp.can_undo,
        daemon_connected: resp.daemon_connected,
        config_path: prev?.config_path,
        file_unknown: prev?.file_unknown ?? false,
        source: prev?.source ?? (resp.daemon_connected ? 'daemon' : 'local'),
        items: resp.items,
      }));
      setHistoryMaxStepsInput(String(resp.max_steps));
      const refreshes: Array<Promise<unknown>> = [loadSettings(), loadLogging(), reloadBootstrap()];
      if (runtimeOpen || runtimeState) {
        refreshes.push(loadRuntimeSettings({ notifyOnError: false }));
      }
      await Promise.all(refreshes);
    },
    [loadSettings, loadLogging, reloadBootstrap, runtimeOpen, runtimeState, loadRuntimeSettings],
  );

  const handleUndoHistory = useCallback(async () => {
    setHistoryAction('undo');
    try {
      const resp = await api.undoSettingsHistory({ revision: historyState?.revision });
      await syncAfterRollback(resp);
      toast({
        title: resp.changed
          ? t('settings.history.undone', 'Undid last configuration change and hot-applied.')
          : t('settings.history.no_change', 'Configuration already matches the target snapshot.'),
        description: resp.restored_snapshot?.summary,
        tone: resp.changed ? 'success' : 'info',
      });
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      setHistoryAction(null);
    }
  }, [historyState?.revision, syncAfterRollback, t, toast]);

  const handleRestoreHistory = useCallback(
    async (snapshotId: string) => {
      setHistoryAction('restore');
      setRestoringSnapshotId(snapshotId);
      try {
        const resp = await api.restoreSettingsHistory({
          snapshot_id: snapshotId,
          revision: historyState?.revision,
        });
        await syncAfterRollback(resp);
        toast({
          title: resp.changed
            ? t('settings.history.restored', 'Configuration restored and hot-applied.')
            : t('settings.history.no_change', 'Configuration already matches the target snapshot.'),
          description: resp.restored_snapshot?.summary,
          tone: resp.changed ? 'success' : 'info',
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setHistoryAction(null);
        setRestoringSnapshotId(null);
      }
    },
    [historyState?.revision, syncAfterRollback, t, toast],
  );

  // === 高级运行时工具路径：按平台校验、脏状态、原生浏览与保存/重置 ===
  const effectivePlatform = runtimeState?.platform || platform;
  const isLinux = effectivePlatform === 'linux';

  const runtimeValidationErrors = useMemo<RuntimeValidationErrors>(() => {
    const errors: RuntimeValidationErrors = {};
    const absMsg = t(
      'settings.error.absolute_path',
      'Path must be empty (auto-detect) or a valid absolute path.',
    );
    if (!isValidOptionalAbsolutePath(toolPath)) {
      errors.toolPath = absMsg;
    }
    if (isLinux && !isValidOptionalAbsolutePath(busctlPath)) {
      errors.busctlPath = absMsg;
    }
    if (isLinux && !isValidOptionalAbsolutePath(udevadmPath)) {
      errors.udevadmPath = absMsg;
    }
    return errors;
  }, [toolPath, busctlPath, udevadmPath, isLinux, t]);

  const hasRuntimeErrors = useMemo(
    () => Object.values(runtimeValidationErrors).some(Boolean),
    [runtimeValidationErrors],
  );

  const runtimeDirty = useMemo(() => {
    if (!runtimeState) return false;
    const baseTool = (runtimeState.runtime?.tool_path ?? '').trim();
    const baseBusctl = (runtimeState.runtime?.busctl_path ?? '').trim();
    const baseUdevadm = (runtimeState.runtime?.udevadm_path ?? '').trim();
    if (toolPath.trim() !== baseTool) return true;
    if (isLinux && busctlPath.trim() !== baseBusctl) return true;
    if (isLinux && udevadmPath.trim() !== baseUdevadm) return true;
    return false;
  }, [runtimeState, toolPath, busctlPath, udevadmPath, isLinux]);

  const handleDiscardRuntime = useCallback(() => {
    if (!runtimeState) return;
    setToolPath(runtimeState.runtime?.tool_path ?? '');
    setBusctlPath(runtimeState.runtime?.busctl_path ?? '');
    setUdevadmPath(runtimeState.runtime?.udevadm_path ?? '');
  }, [runtimeState]);

  const handlePickRuntimeTool = useCallback(
    async (field: RuntimeToolField) => {
      setPickingRuntimeField(field);
      try {
        const resp = await api.pickRuntimeTool(field);
        if (resp.canceled || !resp.path) {
          toast({
            title: t('settings.notice.cancel_choose', 'File dialog canceled.'),
            tone: 'info',
          });
          return;
        }
        if (field === 'tool_path') {
          setToolPath(resp.path);
        } else if (field === 'busctl_path') {
          setBusctlPath(resp.path);
        } else if (field === 'udevadm_path') {
          setUdevadmPath(resp.path);
        }
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setPickingRuntimeField(null);
      }
    },
    [t, toast],
  );

  const handleSaveRuntime = useCallback(async (): Promise<boolean> => {
    if (hasRuntimeErrors) {
      toast({
        title: t(
          'settings.error.absolute_path',
          'Path must be empty (auto-detect) or a valid absolute path.',
        ),
        tone: 'danger',
      });
      return false;
    }
    setRuntimeSaving(true);
    try {
      const resp = await api.updateRuntimeSettings({
        revision: runtimeState?.revision,
        tool_path: toolPath.trim(),
        busctl_path: isLinux ? busctlPath.trim() : (runtimeState?.runtime?.busctl_path ?? ''),
        udevadm_path: isLinux ? udevadmPath.trim() : (runtimeState?.runtime?.udevadm_path ?? ''),
      });
      setRuntimeState(resp);
      setToolPath(resp.runtime?.tool_path ?? '');
      setBusctlPath(resp.runtime?.busctl_path ?? '');
      setUdevadmPath(resp.runtime?.udevadm_path ?? '');
      toast({
        title: t('settings.ui.runtime_saved', 'Runtime tool paths saved.'),
        tone: 'success',
      });
      // 同步外部 SettingsResponse revision 与改动历史，避免后续写入发生版本冲突
      void loadSettings();
      void loadHistory();
      return true;
    } catch (err) {
      toast({ title: extractErrorMessage(err), tone: 'danger' });
      return false;
    } finally {
      setRuntimeSaving(false);
    }
  }, [
    hasRuntimeErrors,
    runtimeState,
    toolPath,
    busctlPath,
    udevadmPath,
    isLinux,
    t,
    toast,
    loadSettings,
    loadHistory,
  ]);

  const handleSaveAllDirty = useCallback(async (): Promise<boolean> => {
    if (loggingDirty) {
      const ok = await handleSaveLogging();
      if (!ok) return false;
    }
    if (historyStepsDirty) {
      const ok = await handleSaveHistorySteps();
      if (!ok) return false;
    }
    if (runtimeDirty) {
      const ok = await handleSaveRuntime();
      if (!ok) return false;
    }
    return true;
  }, [
    loggingDirty,
    historyStepsDirty,
    runtimeDirty,
    handleSaveLogging,
    handleSaveHistorySteps,
    handleSaveRuntime,
  ]);

  return {
    theme,
    language,
    locale,
    platform,
    daemon,
    daemonTransitioning,
    t,
    settings,
    loadError,
    loadSettings,
    refreshAllSections,
    savingStartup,
    profileBusy,
    // Logging
    loggingState,
    loggingLoading,
    loggingError,
    loggingDraft,
    loggingValidationErrors,
    hasLoggingErrors,
    loggingDirty,
    loggingSaving,
    loggingAction,
    loadLogging,
    updateLoggingDraft,
    handlePickLogDir,
    handleOpenLogDir,
    handleCleanLogs,
    handleResetLogDefaults,
    handleDiscardLogDraft,
    handleSaveLogging,
    // History
    historyState,
    historyLoading,
    historyError,
    historyMaxStepsInput,
    setHistoryMaxStepsInput,
    historyStepsError,
    historyStepsDirty,
    historySavingSteps,
    historyAction,
    restoringSnapshotId,
    loadHistory,
    handleDiscardHistorySteps,
    handleSaveHistorySteps,
    handleUndoHistory,
    handleRestoreHistory,
    // Runtime
    runtimeOpen,
    runtimeLoading,
    runtimeError,
    runtimeSaving,
    pickingRuntimeField,
    runtimeState,
    toolPath,
    setToolPath,
    busctlPath,
    setBusctlPath,
    udevadmPath,
    setUdevadmPath,
    runtimeValidationErrors,
    hasRuntimeErrors,
    runtimeDirty,
    loadRuntimeSettings,
    handleToggleRuntimeSection,
    handlePickRuntimeTool,
    handleDiscardRuntime,
    handleSaveRuntime,
    // General & Profile
    handleToggleDaemon,
    handleThemeChange,
    handleLanguageChange,
    handleToggleAutostart,
    runProfileAction,
    handleConfirmOverwrite,
    handleCancelOverwrite,
    handleSaveAllDirty,
  };
}
