import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useDaemon, useI18n, useNavigation, useToastActions } from '../../context/AppContext';
import { api } from '../../lib/api';
import type { AppResultView, DisplayID, WorkbenchDisplay, WorkbenchGroup } from '../../types/api';
import {
  buildErrorCopyText,
  copyToClipboard,
  extractErrorMessage,
  fallbackStartCommand,
  isGenerationConflict,
  isWorkbenchViewStale,
} from '../core/format';

export function useWorkbenchState() {
  const {
    loading,
    error,
    platform,
    daemon,
    workbench,
    setWorkbench,
    refresh,
    reloadBootstrap,
    reconnect,
    startDaemon,
    startingDaemon,
  } = useDaemon();
  const { navigate } = useNavigation();
  const { t } = useI18n();
  const { toast } = useToastActions();

  const [reconnecting, setReconnecting] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [copiedDiagnostic, setCopiedDiagnostic] = useState(false);
  const [submittingKey, setSubmittingKey] = useState<string | null>(null);
  const [confirmingDisplayId, setConfirmingDisplayId] = useState<DisplayID | null>(null);

  const mountedRef = useRef(true);
  const copyTimerRef = useRef<number | null>(null);
  const diagnosticCopyTimerRef = useRef<number | null>(null);
  const switchLockRef = useRef(false);
  const confirmLockRef = useRef(false);
  const actionSeqRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
      if (diagnosticCopyTimerRef.current !== null) {
        window.clearTimeout(diagnosticCopyTimerRef.current);
        diagnosticCopyTimerRef.current = null;
      }
    };
  }, []);

  const view = workbench?.view;
  const groups = workbench?.groups ?? [];
  const displays = workbench?.displays ?? [];

  const startCommands = useMemo(() => {
    if (workbench?.start_commands && workbench.start_commands.length > 0) {
      return workbench.start_commands;
    }
    return [fallbackStartCommand(platform)];
  }, [workbench?.start_commands, platform]);

  const handleStartDaemon = useCallback(async () => {
    try {
      await startDaemon();
    } catch {
      // AppContext 已通过 toast 提示失败详情
    }
  }, [startDaemon]);

  const handleReconnect = useCallback(async () => {
    setReconnecting(true);
    try {
      await reconnect();
    } catch {
      // AppContext 已通过 toast 提示失败详情
    } finally {
      setReconnecting(false);
    }
  }, [reconnect]);

  const handleRefresh = useCallback(async () => {
    setRefreshing(true);
    try {
      await refresh();
    } catch {
      // AppContext 已通过 toast 提示失败详情
    } finally {
      setRefreshing(false);
    }
  }, [refresh]);

  const diagnosticCopyText = useMemo(() => {
    if (!daemon.diagnostic) return '';
    const lines: string[] = [];
    if (daemon.message) lines.push(`Message: ${daemon.message}`);
    lines.push(`Code: ${daemon.diagnostic.code}`);
    if (daemon.diagnostic.field) lines.push(`Field: ${daemon.diagnostic.field}`);
    lines.push(`Retryable: ${String(Boolean(daemon.diagnostic.retryable))}`);
    if (daemon.diagnostic.detail) lines.push(`Detail: ${daemon.diagnostic.detail}`);
    return lines.join('\n');
  }, [daemon.diagnostic, daemon.message]);

  const handleCopyCommand = useCallback(
    async (cmd: string) => {
      if (!cmd) return;
      const ok = await copyToClipboard(cmd);
      if (!mountedRef.current) return;
      if (ok) {
        if (copyTimerRef.current !== null) {
          window.clearTimeout(copyTimerRef.current);
          copyTimerRef.current = null;
        }
        setCopiedCmd(true);
        toast({ title: t('common.copied', 'Copied'), tone: 'success', duration: 2200 });
        copyTimerRef.current = window.setTimeout(() => {
          copyTimerRef.current = null;
          if (mountedRef.current) {
            setCopiedCmd(false);
          }
        }, 2000);
      } else {
        toast({ title: t('common.copy_failed', 'Copy failed'), tone: 'warning' });
      }
    },
    [t, toast],
  );

  const handleCopyDiagnostic = useCallback(
    async (text: string) => {
      if (!text) return;
      const ok = await copyToClipboard(text);
      if (!mountedRef.current) return;
      if (ok) {
        if (diagnosticCopyTimerRef.current !== null) {
          window.clearTimeout(diagnosticCopyTimerRef.current);
          diagnosticCopyTimerRef.current = null;
        }
        setCopiedDiagnostic(true);
        toast({ title: t('common.copied', 'Copied'), tone: 'success', duration: 2200 });
        diagnosticCopyTimerRef.current = window.setTimeout(() => {
          diagnosticCopyTimerRef.current = null;
          if (mountedRef.current) {
            setCopiedDiagnostic(false);
          }
        }, 2000);
      } else {
        toast({ title: t('common.copy_failed', 'Copy failed'), tone: 'warning' });
      }
    },
    [t, toast],
  );

  const handleSwitch = useCallback(
    async (
      key: string,
      payload: {
        kind: 'group' | 'display';
        group_id?: string;
        display_id?: string;
        target_id: string;
      },
    ) => {
      if (!view || switchLockRef.current) return;
      switchLockRef.current = true;
      const reqSeq = ++actionSeqRef.current;
      setSubmittingKey(key);
      try {
        const next = await api.switchInput({
          ...payload,
          generation: view.generation,
        });
        if (reqSeq === actionSeqRef.current) {
          setWorkbench((prev) =>
            prev && isWorkbenchViewStale(next.view, prev.view) ? prev : next,
          );
        }
      } catch (err) {
        toast({
          title: extractErrorMessage(err),
          tone: 'danger',
          copyText: buildErrorCopyText(err, 'workbench.switch'),
        });
        if (isGenerationConflict(err)) {
          void refresh().catch(() => {});
        }
      } finally {
        switchLockRef.current = false;
        if (mountedRef.current) {
          setSubmittingKey(null);
        }
      }
    },
    [view, setWorkbench, toast, refresh],
  );

  const handleConfirmPicture = useCallback(
    async (displayId: DisplayID) => {
      if (!view?.requestID || confirmLockRef.current) return;
      confirmLockRef.current = true;
      const reqSeq = ++actionSeqRef.current;
      setConfirmingDisplayId(displayId);
      try {
        const next = await api.confirmSwitch({
          request_id: view.requestID,
          display_id: displayId,
        });
        if (reqSeq === actionSeqRef.current) {
          setWorkbench((prev) =>
            prev && isWorkbenchViewStale(next.view, prev.view) ? prev : next,
          );
        }
        toast({
          title: t('workbench.picture_confirmed', 'Picture Confirmed'),
          tone: 'success',
          duration: 2400,
        });
      } catch (err) {
        toast({
          title: extractErrorMessage(err),
          tone: 'danger',
          copyText: buildErrorCopyText(err, 'workbench.confirm'),
        });
        if (isGenerationConflict(err)) {
          void refresh().catch(() => {});
        }
      } finally {
        confirmLockRef.current = false;
        if (mountedRef.current) {
          setConfirmingDisplayId(null);
        }
      }
    },
    [view?.requestID, setWorkbench, toast, t, refresh],
  );

  const displayNameMap = useMemo(() => {
    const map = new Map<DisplayID, WorkbenchDisplay>();
    for (const d of displays) {
      map.set(d.id, d);
    }
    return map;
  }, [displays]);

  const groupsWithTargets = useMemo(() => groups.filter((g) => g.targets.length > 0), [groups]);
  const hasAnyTargets = groupsWithTargets.length > 0 || displays.some((d) => d.targets.length > 0);

  // 判定最新切换结果是否已内联展示于某张激活卡片上，未命中时兜底展示独立结果条（如热键/CLI 触发的切换）
  const activeSelectionMatchesCard = useMemo(() => {
    if (!view || view.results.length === 0) return false;
    const sel = view.selection;
    if (sel.kind === 'group') {
      return groupsWithTargets.some(
        (g) => g.id === sel.groupID && g.targets.some((c) => c.target_id === sel.targetID),
      );
    }
    if (sel.kind === 'display') {
      return displays.some(
        (d) => d.id === sel.displayID && d.targets.some((c) => c.target_id === sel.targetID),
      );
    }
    return false;
  }, [view, groupsWithTargets, displays]);

  const resultsForGroup = useCallback(
    (group: WorkbenchGroup): AppResultView[] => {
      if (!view?.results?.length) return [];
      const memberSet = new Set(group.display_ids);
      return view.results.filter((r) => memberSet.has(r.displayID));
    },
    [view?.results],
  );

  const resultsForDisplay = useCallback(
    (displayId: DisplayID): AppResultView[] => {
      if (!view?.results?.length) return [];
      return view.results.filter((r) => r.displayID === displayId);
    },
    [view?.results],
  );

  return {
    loading,
    error,
    daemon,
    workbench,
    view,
    displays,
    startCommands,
    navigate,
    t,
    reloadBootstrap,
    startingDaemon,
    reconnecting,
    refreshing,
    copiedCmd,
    copiedDiagnostic,
    diagnosticCopyText,
    submittingKey,
    confirmingDisplayId,
    displayNameMap,
    groupsWithTargets,
    hasAnyTargets,
    activeSelectionMatchesCard,
    resultsForGroup,
    resultsForDisplay,
    handleStartDaemon,
    handleReconnect,
    handleRefresh,
    handleCopyCommand,
    handleCopyDiagnostic,
    handleSwitch,
    handleConfirmPicture,
  };
}
