import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api } from '../../lib/api';
import type { LoggingResponse } from '../../types/api';
import type { LoggingDraft, LoggingValidationErrors } from './LoggingSettingsCard';
import type { LoadSectionOptions, SaveSectionOptions, SettingsSyncContext } from './types';
import {
  DEFAULT_LOGGING_DRAFT,
  extractErrorMessage,
  formatFreedBytes,
  isAbortLike,
  isLoggingConfigEqual,
  loggingResponseToDraft,
  normalizeLoggingResponse,
  parseStrictNonNegativeInt,
  VALID_LOG_LEVELS,
  validateOptionalAbsolutePath,
} from './validation';

export function useLoggingSettings(sync: SettingsSyncContext, effectivePlatform: string) {
  const {
    mountedRef,
    latestRevisionRef,
    selfSavedLoggingRevRef,
    advanceRevision,
    recordSelfSavedRevision,
    refreshHistoryCoalesced,
    t,
    toast,
  } = sync;

  const [loggingState, setLoggingState] = useState<LoggingResponse | null>(null);
  const [loggingLoading, setLoggingLoading] = useState(true);
  const [loggingError, setLoggingError] = useState('');
  const [loggingStaleError, setLoggingStaleError] = useState('');
  const [loggingDraft, setLoggingDraft] = useState<LoggingDraft>(DEFAULT_LOGGING_DRAFT);
  const [loggingBaseDraft, setLoggingBaseDraft] = useState<LoggingDraft>(DEFAULT_LOGGING_DRAFT);
  const [loggingRemoteUpdated, setLoggingRemoteUpdated] = useState(false);
  const [loggingSaving, setLoggingSaving] = useState(false);
  const [loggingAction, setLoggingAction] = useState<'pick' | 'open' | 'clean' | 'reset' | null>(
    null,
  );

  const loggingStateRef = useRef<LoggingResponse | null>(null);
  loggingStateRef.current = loggingState;
  const loggingDraftRef = useRef<LoggingDraft>(loggingDraft);
  loggingDraftRef.current = loggingDraft;
  const loggingBaseDraftRef = useRef<LoggingDraft>(loggingBaseDraft);
  loggingBaseDraftRef.current = loggingBaseDraft;

  const seqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
    };
  }, []);

  const applyHydratedLogging = useCallback(
    (resp: LoggingResponse) => {
      const nextDraft = loggingResponseToDraft(resp);
      setLoggingState(resp);
      setLoggingDraft(nextDraft);
      setLoggingBaseDraft(nextDraft);
      loggingBaseDraftRef.current = nextDraft;
      setLoggingRemoteUpdated(false);
      setLoggingError('');
      setLoggingStaleError('');
      advanceRevision(resp.revision);
    },
    [advanceRevision],
  );

  const loadLogging = useCallback(
    async (opts?: LoadSectionOptions) => {
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const seq = ++seqRef.current;

      if (!opts?.silent && !loggingStateRef.current) {
        setLoggingLoading(true);
      }
      if (!opts?.silent) {
        setLoggingError('');
      }
      try {
        const raw = await api.getLogging(controller.signal);
        if (!mountedRef.current || seq !== seqRef.current) return;
        const resp = normalizeLoggingResponse(raw, t);
        const remoteDraft = loggingResponseToDraft(resp);
        const prevState = loggingStateRef.current;
        const currentlyDirty =
          prevState !== null &&
          !isLoggingConfigEqual(loggingDraftRef.current, loggingBaseDraftRef.current);

        setLoggingStaleError('');
        setLoggingError('');
        advanceRevision(resp.revision);

        if (opts?.forceHydrateDrafts || !prevState || !currentlyDirty) {
          applyHydratedLogging(resp);
          return;
        }

        // 双层基线语义比对：他域自写或仅 revision 变化时绝不误弹 RemoteUpdateBanner
        setLoggingState(resp);
        if (
          isLoggingConfigEqual(remoteDraft, loggingBaseDraftRef.current) ||
          selfSavedLoggingRevRef.current === resp.revision
        ) {
          setLoggingRemoteUpdated(false);
          if (selfSavedLoggingRevRef.current === resp.revision) {
            setLoggingBaseDraft(remoteDraft);
            loggingBaseDraftRef.current = remoteDraft;
          }
        } else {
          setLoggingRemoteUpdated(true);
        }
      } catch (err) {
        if (isAbortLike(err, controller.signal) || !mountedRef.current || seq !== seqRef.current) {
          return;
        }
        const msg = extractErrorMessage(err);
        if (loggingStateRef.current) {
          setLoggingStaleError(msg);
        } else {
          setLoggingError(msg);
        }
        if (opts?.notifyOnError) {
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        if (mountedRef.current && seq === seqRef.current) {
          setLoggingLoading(false);
        }
      }
    },
    [mountedRef, advanceRevision, applyHydratedLogging, selfSavedLoggingRevRef, t, toast],
  );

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
    const dirErr = validateOptionalAbsolutePath(loggingDraft.dir, {
      platform: effectivePlatform,
      kind: 'dir',
      t,
    });
    if (dirErr) {
      errors.dir = dirErr;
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
  }, [loggingDraft, effectivePlatform, t]);

  const hasLoggingErrors = useMemo(
    () => Object.values(loggingValidationErrors).some(Boolean),
    [loggingValidationErrors],
  );

  const loggingDirty = useMemo(() => {
    if (!loggingState) return false;
    return !isLoggingConfigEqual(loggingDraft, loggingBaseDraft);
  }, [loggingState, loggingDraft, loggingBaseDraft]);

  const handleDiscardLogDraft = useCallback(() => {
    if (!loggingState) return;
    const latest = loggingResponseToDraft(loggingState);
    setLoggingDraft(latest);
    setLoggingBaseDraft(latest);
    loggingBaseDraftRef.current = latest;
    setLoggingRemoteUpdated(false);
  }, [loggingState]);

  const handleReloadLatestLogging = useCallback(() => {
    if (!loggingStateRef.current) return;
    applyHydratedLogging(loggingStateRef.current);
  }, [applyHydratedLogging]);

  const handleKeepDraftLogging = useCallback(() => {
    if (!loggingStateRef.current) return;
    const nextBase = loggingResponseToDraft(loggingStateRef.current);
    setLoggingBaseDraft(nextBase);
    loggingBaseDraftRef.current = nextBase;
    setLoggingRemoteUpdated(false);
  }, []);

  const handleSaveLogging = useCallback(
    async (opts?: SaveSectionOptions): Promise<boolean> => {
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
        const revision = latestRevisionRef.current ?? loggingStateRef.current?.revision;
        const raw = await api.updateLogging({
          revision,
          dir: loggingDraft.dir.trim(),
          level: loggingDraft.level,
          max_size_mb: maxMB,
          auto_clean: loggingDraft.autoClean,
          retention_days: retention,
        });
        if (!mountedRef.current) return false;
        const resp = normalizeLoggingResponse(raw, t);
        recordSelfSavedRevision('logging', resp.revision);
        applyHydratedLogging(resp);
        toast({
          title: t('settings.logging.saved', 'Logging policy saved and applied.'),
          tone: 'success',
        });
        // 仅去重回拉 1 次历史列表，消除冗余 loadSettings()
        if (!opts?.skipHistoryRefresh) {
          refreshHistoryCoalesced();
        }
        return true;
      } catch (err) {
        if (!mountedRef.current) return false;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
        return false;
      } finally {
        if (mountedRef.current) {
          setLoggingSaving(false);
        }
      }
    },
    [
      hasLoggingErrors,
      loggingDraft,
      latestRevisionRef,
      mountedRef,
      recordSelfSavedRevision,
      applyHydratedLogging,
      refreshHistoryCoalesced,
      t,
      toast,
    ],
  );

  const handlePickLogDir = useCallback(async () => {
    setLoggingAction('pick');
    try {
      const resp = await api.pickLoggingDir({
        dir: loggingDraftRef.current.dir.trim() || loggingStateRef.current?.effective_dir || '',
      });
      if (!mountedRef.current) return;
      if (resp.canceled || !resp.path) {
        toast({
          title: t('settings.notice.cancel_choose', 'File dialog canceled.'),
          tone: 'info',
        });
        return;
      }
      setLoggingDraft((prev) => ({ ...prev, dir: resp.path }));
    } catch (err) {
      if (!mountedRef.current) return;
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) {
        setLoggingAction(null);
      }
    }
  }, [mountedRef, t, toast]);

  const handleOpenLogDir = useCallback(async () => {
    setLoggingAction('open');
    try {
      const currentDir = loggingDraftRef.current.dir.trim();
      const validDir = !validateOptionalAbsolutePath(currentDir, {
        platform: effectivePlatform,
        kind: 'dir',
        t,
      });
      const dirToOpen = currentDir && validDir && !loggingDirty ? currentDir : undefined;
      const resp = await api.openLoggingDir(dirToOpen ? { dir: dirToOpen } : {});
      if (!mountedRef.current) return;
      toast({
        title: t('settings.logging.opened_dir', 'Opened log folder in file manager.'),
        description: resp.dir,
        tone: 'info',
      });
    } catch (err) {
      if (!mountedRef.current) return;
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) {
        setLoggingAction(null);
      }
    }
  }, [effectivePlatform, loggingDirty, mountedRef, t, toast]);

  const executeCleanLogs = useCallback(
    async (retentionDays: number) => {
      setLoggingAction('clean');
      try {
        const resp = await api.cleanLogging({ retention_days: retentionDays });
        if (!mountedRef.current) return;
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
        if (!mountedRef.current) return;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) {
          setLoggingAction(null);
        }
      }
    },
    [mountedRef, t, toast],
  );

  const executeResetLogDefaults = useCallback(async () => {
    setLoggingAction('reset');
    try {
      const raw = await api.resetLogging();
      if (!mountedRef.current) return;
      const resp = normalizeLoggingResponse(raw, t);
      recordSelfSavedRevision('logging', resp.revision);
      applyHydratedLogging(resp);
      toast({
        title: t('settings.logging.reset_done', 'Logging policy restored to defaults.'),
        tone: 'success',
      });
      refreshHistoryCoalesced();
    } catch (err) {
      if (!mountedRef.current) return;
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) {
        setLoggingAction(null);
      }
    }
  }, [
    mountedRef,
    recordSelfSavedRevision,
    applyHydratedLogging,
    refreshHistoryCoalesced,
    t,
    toast,
  ]);

  return {
    loggingState,
    loggingLoading,
    loggingError,
    loggingStaleError,
    loggingDraft,
    loggingValidationErrors,
    hasLoggingErrors,
    loggingDirty,
    loggingRemoteUpdated,
    loggingSaving,
    loggingAction,
    loadLogging,
    updateLoggingDraft,
    handlePickLogDir,
    handleOpenLogDir,
    executeCleanLogs,
    executeResetLogDefaults,
    handleDiscardLogDraft,
    handleReloadLatestLogging,
    handleKeepDraftLogging,
    handleSaveLogging,
  };
}
