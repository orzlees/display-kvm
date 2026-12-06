import { useCallback, useEffect, useState } from 'react';
import { useApp } from '../../context/AppContext';
import { ApiError, api } from '../../lib/api';
import type {
  LanguagePreference,
  RuntimeSettingsResponse,
  SettingsResponse,
  ThemePreference,
} from '../../types/api';

export function useSettingsState() {
  const {
    theme,
    setTheme,
    language,
    setLanguage,
    daemon,
    startDaemon,
    stopDaemon,
    startingDaemon,
    stoppingDaemon,
    t,
    toast,
  } = useApp();

  const [settings, setSettings] = useState<SettingsResponse | null>(null);
  const [loadError, setLoadError] = useState<string>('');
  const [savingStartup, setSavingStartup] = useState<'service' | 'desktop' | null>(null);
  const [profileBusy, setProfileBusy] = useState(false);

  // 高级运行时工具路径：默认折叠，仅展开时经由独立 /api/v1/settings/runtime 端点读写
  const [runtimeOpen, setRuntimeOpen] = useState(false);
  const [runtimeLoading, setRuntimeLoading] = useState(false);
  const [runtimeSaving, setRuntimeSaving] = useState(false);
  const [runtimeState, setRuntimeState] = useState<RuntimeSettingsResponse | null>(null);
  const [toolPath, setToolPath] = useState('');
  const [busctlPath, setBusctlPath] = useState('');
  const [udevadmPath, setUdevadmPath] = useState('');

  const loadSettings = useCallback(async () => {
    setLoadError('');
    try {
      const resp = await api.getSettings();
      if (resp && typeof resp === 'object' && 'revision' in resp) {
        setSettings(resp);
      }
    } catch (err) {
      // 保持页面基础外观与语言控制可用，同时透出可一键重试的错误状态
      setLoadError(err instanceof ApiError ? err.message : String(err));
    }
  }, []);

  useEffect(() => {
    void loadSettings();
  }, [loadSettings]);

  const loadRuntimeSettings = useCallback(async () => {
    setRuntimeLoading(true);
    try {
      const resp = await api.getRuntimeSettings();
      setRuntimeState(resp);
      setToolPath(resp.runtime?.tool_path ?? '');
      setBusctlPath(resp.runtime?.busctl_path ?? '');
      setUdevadmPath(resp.runtime?.udevadm_path ?? '');
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setRuntimeLoading(false);
    }
  }, [toast]);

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
      if (nextRunning) {
        await startDaemon().catch(() => {});
      } else {
        await stopDaemon();
      }
    },
    [startDaemon, stopDaemon],
  );

  const handleThemeChange = useCallback(
    async (next: ThemePreference) => {
      try {
        await setTheme(next);
        void loadSettings();
      } catch {
        // AppContext.setTheme 已弹出错误提示并回滚主题
      }
    },
    [setTheme, loadSettings],
  );

  const handleLanguageChange = useCallback(
    async (next: string) => {
      try {
        await setLanguage(next as LanguagePreference);
        void loadSettings();
      } catch {
        // AppContext.setLanguage 已弹出错误提示
      }
    },
    [setLanguage, loadSettings],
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
        toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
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
          if (runtimeOpen) {
            void loadRuntimeSettings();
          }
        }
      } catch (err) {
        toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
      } finally {
        setProfileBusy(false);
      }
    },
    [t, toast, runtimeOpen, loadRuntimeSettings],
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
      if (runtimeOpen) {
        void loadRuntimeSettings();
      }
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setProfileBusy(false);
    }
  }, [t, toast, runtimeOpen, loadRuntimeSettings]);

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
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setProfileBusy(false);
    }
  }, [t, toast]);

  const handleSaveRuntime = useCallback(async () => {
    setRuntimeSaving(true);
    try {
      const resp = await api.updateRuntimeSettings({
        revision: runtimeState?.revision,
        tool_path: toolPath,
        busctl_path: busctlPath,
        udevadm_path: udevadmPath,
      });
      setRuntimeState(resp);
      setToolPath(resp.runtime?.tool_path ?? '');
      setBusctlPath(resp.runtime?.busctl_path ?? '');
      setUdevadmPath(resp.runtime?.udevadm_path ?? '');
      toast({
        title: t('settings.ui.runtime_saved', 'Runtime tool paths saved.'),
        tone: 'success',
      });
      // 同步外部 SettingsResponse revision，避免后续普通设置写入发生版本冲突
      void loadSettings();
    } catch (err) {
      toast({ title: err instanceof ApiError ? err.message : String(err), tone: 'danger' });
    } finally {
      setRuntimeSaving(false);
    }
  }, [runtimeState?.revision, toolPath, busctlPath, udevadmPath, t, toast, loadSettings]);

  return {
    theme,
    language,
    daemon,
    daemonTransitioning,
    t,
    settings,
    loadError,
    loadSettings,
    savingStartup,
    profileBusy,
    runtimeOpen,
    runtimeLoading,
    runtimeSaving,
    runtimeState,
    toolPath,
    setToolPath,
    busctlPath,
    setBusctlPath,
    udevadmPath,
    setUdevadmPath,
    handleToggleRuntimeSection,
    handleToggleDaemon,
    handleThemeChange,
    handleLanguageChange,
    handleToggleAutostart,
    runProfileAction,
    handleConfirmOverwrite,
    handleCancelOverwrite,
    handleSaveRuntime,
  };
}
