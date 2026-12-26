import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api } from '../../lib/api';
import type { HistoryListResponse } from '../../types/api';
import type { LoadSectionOptions, SaveSectionOptions, SettingsSyncContext } from './types';
import {
  extractErrorMessage,
  isAbortLike,
  normalizeHistoryResponse,
  parseStrictNonNegativeInt,
} from './validation';

export function useHistorySettings(
  sync: SettingsSyncContext,
  onAfterRollback: () => Promise<void>,
) {
  const {
    mountedRef,
    latestRevisionRef,
    selfSavedHistoryRevRef,
    advanceRevision,
    recordSelfSavedRevision,
    t,
    toast,
  } = sync;

  const [historyState, setHistoryState] = useState<HistoryListResponse | null>(null);
  const [historyLoading, setHistoryLoading] = useState(true);
  const [historyError, setHistoryError] = useState('');
  const [historyStaleError, setHistoryStaleError] = useState('');
  const [historyMaxStepsInput, setHistoryMaxStepsInput] = useState('10');
  const [historyBaseMaxSteps, setHistoryBaseMaxSteps] = useState('10');
  const [historyRemoteUpdated, setHistoryRemoteUpdated] = useState(false);
  const [historySavingSteps, setHistorySavingSteps] = useState(false);
  const [historyAction, setHistoryAction] = useState<'undo' | 'restore' | null>(null);
  const [restoringSnapshotId, setRestoringSnapshotId] = useState<string | null>(null);

  const historyStateRef = useRef<HistoryListResponse | null>(null);
  historyStateRef.current = historyState;
  const maxStepsInputRef = useRef(historyMaxStepsInput);
  maxStepsInputRef.current = historyMaxStepsInput;
  const baseMaxStepsRef = useRef(historyBaseMaxSteps);
  baseMaxStepsRef.current = historyBaseMaxSteps;

  const seqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
    };
  }, []);

  const applyHydratedHistory = useCallback(
    (resp: HistoryListResponse) => {
      const nextSteps = String(resp.max_steps ?? 10);
      setHistoryState(resp);
      setHistoryMaxStepsInput(nextSteps);
      setHistoryBaseMaxSteps(nextSteps);
      baseMaxStepsRef.current = nextSteps;
      setHistoryRemoteUpdated(false);
      setHistoryError('');
      setHistoryStaleError('');
      advanceRevision(resp.revision);
    },
    [advanceRevision],
  );

  const loadHistory = useCallback(
    async (opts?: LoadSectionOptions) => {
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const seq = ++seqRef.current;

      if (!opts?.silent && !historyStateRef.current) {
        setHistoryLoading(true);
      }
      if (!opts?.silent) {
        setHistoryError('');
      }
      try {
        const raw = await api.getSettingsHistory(controller.signal);
        if (!mountedRef.current || seq !== seqRef.current) return;
        const resp = normalizeHistoryResponse(raw, t);
        const remoteSteps = String(resp.max_steps ?? 10);
        const prevState = historyStateRef.current;
        const currentlyDirty =
          prevState !== null && maxStepsInputRef.current.trim() !== baseMaxStepsRef.current.trim();

        setHistoryStaleError('');
        setHistoryError('');
        advanceRevision(resp.revision);

        if (opts?.forceHydrateDrafts || !prevState || !currentlyDirty) {
          applyHydratedHistory(resp);
          return;
        }

        // 列表与元数据总是同步更新（保证历史项即时刷新），仅在 max_steps 语义变化且非自写时提示远端变更
        setHistoryState(resp);
        if (
          remoteSteps === baseMaxStepsRef.current.trim() ||
          selfSavedHistoryRevRef.current === resp.revision
        ) {
          setHistoryRemoteUpdated(false);
          if (selfSavedHistoryRevRef.current === resp.revision) {
            setHistoryBaseMaxSteps(remoteSteps);
            baseMaxStepsRef.current = remoteSteps;
          }
        } else {
          setHistoryRemoteUpdated(true);
        }
      } catch (err) {
        if (isAbortLike(err, controller.signal) || !mountedRef.current || seq !== seqRef.current) {
          return;
        }
        const msg = extractErrorMessage(err);
        if (historyStateRef.current) {
          setHistoryStaleError(msg);
        } else {
          setHistoryError(msg);
        }
        if (opts?.notifyOnError) {
          toast({ title: msg, tone: 'danger' });
        }
      } finally {
        if (mountedRef.current && seq === seqRef.current) {
          setHistoryLoading(false);
        }
      }
    },
    [mountedRef, advanceRevision, applyHydratedHistory, selfSavedHistoryRevRef, t, toast],
  );

  const historyMinSteps = historyState?.min_steps ?? 0;
  const historyMaxAllowedSteps = historyState?.max_allowed_steps ?? 50;

  const historyStepsError = useMemo(() => {
    const parsed = parseStrictNonNegativeInt(historyMaxStepsInput);
    if (parsed === null || parsed < historyMinSteps || parsed > historyMaxAllowedSteps) {
      return t(
        'settings.history.invalid_max_steps_range',
        { min: historyMinSteps, max: historyMaxAllowedSteps },
        `History retention steps must be an integer between ${historyMinSteps} and ${historyMaxAllowedSteps}.`,
      );
    }
    return '';
  }, [historyMaxStepsInput, historyMinSteps, historyMaxAllowedSteps, t]);

  const historyStepsDirty = useMemo(() => {
    if (!historyState) return false;
    return historyMaxStepsInput.trim() !== historyBaseMaxSteps.trim();
  }, [historyState, historyMaxStepsInput, historyBaseMaxSteps]);

  const handleDiscardHistorySteps = useCallback(() => {
    if (!historyState) return;
    const latest = String(historyState.max_steps);
    setHistoryMaxStepsInput(latest);
    setHistoryBaseMaxSteps(latest);
    baseMaxStepsRef.current = latest;
    setHistoryRemoteUpdated(false);
  }, [historyState]);

  const handleReloadLatestHistory = useCallback(() => {
    if (!historyStateRef.current) return;
    applyHydratedHistory(historyStateRef.current);
  }, [applyHydratedHistory]);

  const handleKeepDraftHistory = useCallback(() => {
    if (!historyStateRef.current) return;
    const nextBase = String(historyStateRef.current.max_steps);
    setHistoryBaseMaxSteps(nextBase);
    baseMaxStepsRef.current = nextBase;
    setHistoryRemoteUpdated(false);
  }, []);

  const handleSaveHistorySteps = useCallback(
    async (_opts?: SaveSectionOptions): Promise<boolean> => {
      if (historyStepsError) {
        toast({ title: historyStepsError, tone: 'danger' });
        return false;
      }
      const maxSteps = parseStrictNonNegativeInt(historyMaxStepsInput);
      if (maxSteps === null) return false;

      setHistorySavingSteps(true);
      try {
        const revision = latestRevisionRef.current ?? historyStateRef.current?.revision;
        const raw = await api.updateSettingsHistoryConfig({
          revision,
          max_steps: maxSteps,
        });
        if (!mountedRef.current) return false;
        const resp = normalizeHistoryResponse(raw, t);
        recordSelfSavedRevision('history', resp.revision);
        applyHydratedHistory(resp);
        toast({
          title: t('settings.history.steps_saved', 'History retention steps saved.'),
          tone: 'success',
        });
        return true;
      } catch (err) {
        if (!mountedRef.current) return false;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
        return false;
      } finally {
        if (mountedRef.current) {
          setHistorySavingSteps(false);
        }
      }
    },
    [
      historyStepsError,
      historyMaxStepsInput,
      latestRevisionRef,
      mountedRef,
      recordSelfSavedRevision,
      applyHydratedHistory,
      t,
      toast,
    ],
  );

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
      const prev = historyStateRef.current;
      const normalized = normalizeHistoryResponse(
        {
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
        },
        t,
      );
      recordSelfSavedRevision('history', normalized.revision);
      applyHydratedHistory(normalized);
      await onAfterRollback();
    },
    [recordSelfSavedRevision, applyHydratedHistory, onAfterRollback, t],
  );

  const handleUndoHistory = useCallback(async () => {
    setHistoryAction('undo');
    try {
      const revision = latestRevisionRef.current ?? historyStateRef.current?.revision;
      const resp = await api.undoSettingsHistory({ revision });
      if (!mountedRef.current) return;
      await syncAfterRollback(resp);
      if (!mountedRef.current) return;
      toast({
        title: resp.changed
          ? t('settings.history.undone', 'Undid last configuration change and hot-applied.')
          : t('settings.history.no_change', 'Configuration already matches the target snapshot.'),
        description: resp.restored_snapshot?.summary,
        tone: resp.changed ? 'success' : 'info',
      });
    } catch (err) {
      if (!mountedRef.current) return;
      toast({ title: extractErrorMessage(err), tone: 'danger' });
    } finally {
      if (mountedRef.current) {
        setHistoryAction(null);
      }
    }
  }, [latestRevisionRef, mountedRef, syncAfterRollback, t, toast]);

  const executeRestoreHistory = useCallback(
    async (snapshotId: string) => {
      setHistoryAction('restore');
      setRestoringSnapshotId(snapshotId);
      try {
        const revision = latestRevisionRef.current ?? historyStateRef.current?.revision;
        const resp = await api.restoreSettingsHistory({
          snapshot_id: snapshotId,
          revision,
        });
        if (!mountedRef.current) return;
        await syncAfterRollback(resp);
        if (!mountedRef.current) return;
        toast({
          title: resp.changed
            ? t('settings.history.restored', 'Configuration restored and hot-applied.')
            : t('settings.history.no_change', 'Configuration already matches the target snapshot.'),
          description: resp.restored_snapshot?.summary,
          tone: resp.changed ? 'success' : 'info',
        });
      } catch (err) {
        if (!mountedRef.current) return;
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        if (mountedRef.current) {
          setHistoryAction(null);
          setRestoringSnapshotId(null);
        }
      }
    },
    [latestRevisionRef, mountedRef, syncAfterRollback, t, toast],
  );

  return {
    historyState,
    historyLoading,
    historyError,
    historyStaleError,
    historyMaxStepsInput,
    setHistoryMaxStepsInput,
    historyMinSteps,
    historyMaxAllowedSteps,
    historyStepsError,
    historyStepsDirty,
    historyRemoteUpdated,
    historySavingSteps,
    historyAction,
    restoringSnapshotId,
    loadHistory,
    handleDiscardHistorySteps,
    handleReloadLatestHistory,
    handleKeepDraftHistory,
    handleSaveHistorySteps,
    handleUndoHistory,
    executeRestoreHistory,
  };
}
