import { useCallback, useMemo, useState } from 'react';
import { useApp } from '../../context/AppContext';
import { api } from '../../lib/api';
import type { AppResultView, DisplayID, WorkbenchDisplay, WorkbenchGroup } from '../../types/api';
import { copyToClipboard, extractErrorMessage, fallbackStartCommand } from '../core/format';

export function useWorkbenchState() {
  const {
    loading,
    error,
    platform,
    daemon,
    workbench,
    setWorkbench,
    navigate,
    t,
    refresh,
    reloadBootstrap,
    reconnect,
    startDaemon,
    startingDaemon,
    toast,
  } = useApp();

  const [reconnecting, setReconnecting] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [submittingKey, setSubmittingKey] = useState<string | null>(null);
  const [confirmingDisplayId, setConfirmingDisplayId] = useState<DisplayID | null>(null);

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

  const handleCopyCommand = useCallback(
    async (cmd: string) => {
      const ok = await copyToClipboard(cmd);
      if (ok) {
        setCopiedCmd(true);
        toast({ title: t('common.copied', 'Copied'), tone: 'success', duration: 2200 });
        window.setTimeout(() => setCopiedCmd(false), 2000);
      } else {
        toast({ title: t('common.copy', 'Copy failed'), tone: 'warning' });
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
      if (!view) return;
      setSubmittingKey(key);
      try {
        const next = await api.switchInput({
          ...payload,
          generation: view.generation,
        });
        setWorkbench(next);
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setSubmittingKey(null);
      }
    },
    [view, setWorkbench, toast],
  );

  const handleConfirmPicture = useCallback(
    async (displayId: DisplayID) => {
      if (!view?.requestID) return;
      setConfirmingDisplayId(displayId);
      try {
        const next = await api.confirmSwitch({
          request_id: view.requestID,
          display_id: displayId,
        });
        setWorkbench(next);
        toast({
          title: t('workbench.picture_confirmed', 'Picture Confirmed'),
          tone: 'success',
          duration: 2400,
        });
      } catch (err) {
        toast({ title: extractErrorMessage(err), tone: 'danger' });
      } finally {
        setConfirmingDisplayId(null);
      }
    },
    [view?.requestID, setWorkbench, toast, t],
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
    handleSwitch,
    handleConfirmPicture,
  };
}
