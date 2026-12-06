import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  FilePlus2,
  FolderOpen,
  Globe,
  Monitor,
  Moon,
  RefreshCw,
  Save,
  Sun,
  Wrench,
} from 'lucide-react';
import type React from 'react';
import { useCallback, useEffect, useState } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import type { SelectOption } from '../components/ui';
import {
  Badge,
  Button,
  Card,
  CardFooter,
  CardHeader,
  ConfirmModal,
  SegmentedControl,
  Select,
  Switch,
} from '../components/ui';
import { useApp } from '../context/AppContext';
import { ApiError, api } from '../lib/api';
import type {
  LanguagePreference,
  LoginState,
  RuntimeSettingsResponse,
  SettingsResponse,
  ThemePreference,
} from '../types/api';

function loginStateSummary(
  state: LoginState | undefined,
  t: (key: string, fb?: string) => string,
): { available: boolean; reason?: string } {
  if (!state) {
    return { available: false, reason: t('common.loading', 'Loading…') };
  }
  if (!state.supported) {
    return {
      available: false,
      reason: state.error || t('diagnostics.unavailable', 'Unavailable on this platform'),
    };
  }
  if (!state.known) {
    return {
      available: false,
      reason: state.error || t('common.unknown', 'Current state unknown'),
    };
  }
  return { available: true, reason: state.error };
}

export function SettingsPage() {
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
    try {
      const resp = await api.getSettings();
      if (resp && typeof resp === 'object' && 'revision' in resp) {
        setSettings(resp);
      }
    } catch {
      // 保持页面基础外观与语言控制可用，避免阻塞最小设置交互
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

  const handleToggleRuntimeSection = () => {
    const nextOpen = !runtimeOpen;
    setRuntimeOpen(nextOpen);
    if (nextOpen && !runtimeState && !runtimeLoading) {
      void loadRuntimeSettings();
    }
  };

  const daemonTransitioning = startingDaemon || stoppingDaemon || daemon.connecting;

  const handleToggleDaemon = async (nextRunning: boolean) => {
    if (nextRunning) {
      await startDaemon().catch(() => {});
    } else {
      await stopDaemon();
    }
  };

  const handleThemeChange = async (next: ThemePreference) => {
    try {
      await setTheme(next);
      void loadSettings();
    } catch {
      // AppContext.setTheme 已弹出错误提示并回滚主题
    }
  };

  const handleLanguageChange = async (next: string) => {
    try {
      await setLanguage(next as LanguagePreference);
      void loadSettings();
    } catch {
      // AppContext.setLanguage 已弹出错误提示
    }
  };

  const handleToggleAutostart = async (kind: 'service' | 'desktop', nextEnabled: boolean) => {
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
        (kind === 'service' && resp.result?.service?.attempted && !resp.result.service.succeeded) ||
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
  };

  const runProfileAction = async (action: () => Promise<SettingsResponse>, successMsg: string) => {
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
  };

  const handleConfirmOverwrite = async () => {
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
  };

  const handleCancelOverwrite = async () => {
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
  };

  const handleSaveRuntime = async () => {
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
  };

  const themeOptions: Array<{ value: ThemePreference; label: string; icon: React.ReactNode }> = [
    {
      value: 'system',
      label: t('theme.system', 'System'),
      icon: <Monitor className="h-3.5 w-3.5" />,
    },
    { value: 'light', label: t('theme.light', 'Light'), icon: <Sun className="h-3.5 w-3.5" /> },
    { value: 'dark', label: t('theme.dark', 'Dark'), icon: <Moon className="h-3.5 w-3.5" /> },
  ];

  const languageOptions: SelectOption[] = [
    { value: 'system', label: t('theme.system', 'System Default') },
    { value: 'zh-CN', label: '简体中文 (zh-CN)' },
    { value: 'en', label: 'English (en)' },
  ];

  const serviceStatus = loginStateSummary(settings?.service, t);
  const desktopStatus = loginStateSummary(settings?.desktop, t);
  const overwritePath = settings?.pending_overwrite?.path;
  const showOverwriteModal = Boolean(settings?.overwrite_required || overwritePath);

  return (
    <section data-page="settings" className="space-y-4">
      <PageHeader
        title={t('settings.ui.title', 'Settings')}
        description={t(
          'settings.ui.subtitle',
          '调整界面外观与语言、设置开机自动启动、管理配置文件，以及按需指定底层控制工具路径。',
        )}
      />

      {/* 1. 外观主题 */}
      <Card>
        <CardHeader
          className="mb-0"
          title={t('theme.label', 'Appearance')}
          description={t(
            'settings.ui.theme_hint',
            'Choose light, dark, or match your operating system.',
          )}
          action={
            <SegmentedControl
              ariaLabel={t('theme.label', 'Appearance')}
              options={themeOptions}
              value={theme}
              onChange={(next) => void handleThemeChange(next)}
            />
          }
        />
      </Card>

      {/* 2. 界面语言 */}
      <Card>
        <CardHeader
          className="mb-0"
          title={t('settings.ui.language_title', 'Language')}
          description={t(
            'settings.ui.language_hint',
            'Applied immediately to the main window and tray menu.',
          )}
          action={
            <div className="w-[210px]">
              <Select
                id="settings-language-select"
                options={languageOptions}
                value={language}
                onChange={(next) => void handleLanguageChange(next)}
              />
            </div>
          }
        />
      </Card>

      {/* 3. 后台服务运行状态（当前启停，独立于下方开机自启配置） */}
      <Card>
        <CardHeader
          className="mb-0"
          title={
            <span className="inline-flex flex-wrap items-center gap-2">
              <span>{t('settings.daemon.title', '后台服务运行状态')}</span>
              <Badge
                tone={daemonTransitioning ? 'warning' : daemon.connected ? 'success' : 'neutral'}
                dot
                pulse={daemonTransitioning}
                size="sm"
              >
                {daemonTransitioning
                  ? t('settings.daemon.status_transitioning', '切换中')
                  : daemon.connected
                    ? t('settings.daemon.status_running', '运行中')
                    : t('settings.daemon.status_stopped', '已停止')}
              </Badge>
            </span>
          }
          description={t(
            'settings.daemon.hint',
            '关闭后台将暂停切屏控制、全局快捷键与自动规则/日程（不影响开机自启配置；仅关闭桌面窗口或退出桌面程序不会停止后台）。',
          )}
          action={
            <Switch
              id="settings-daemon-toggle"
              data-testid="settings-daemon-toggle"
              aria-label={t('settings.daemon.title', '后台服务运行状态')}
              checked={daemon.connected}
              disabled={daemonTransitioning}
              onChange={(checked) => void handleToggleDaemon(checked)}
            />
          }
        />
      </Card>

      {/* 4. 开机自启（后台服务与桌面客户端独立开关） */}
      <Card>
        <CardHeader
          title={t('settings.ui.autostart_title', 'Login Autostart')}
          description={t(
            'settings.ui.autostart_hint',
            'Control login startup independently for the background daemon and desktop app.',
          )}
        />

        <div className="space-y-3.5">
          <div className="flex items-start justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-[13px] font-medium text-[var(--text-primary)]">
                  {t('settings.autostart.service', 'Background Service (displaykvmd)')}
                </span>
                {!serviceStatus.available && (
                  <Badge tone="warning" size="sm">
                    {t('diagnostics.unavailable', 'Unavailable')}
                  </Badge>
                )}
              </div>
              {serviceStatus.reason && (
                <p className="text-[12px] text-[var(--text-secondary)]">{serviceStatus.reason}</p>
              )}
            </div>
            <Switch
              id="settings-service-autostart"
              checked={Boolean(settings?.service?.enabled)}
              disabled={!serviceStatus.available || savingStartup !== null}
              onChange={(checked) => void handleToggleAutostart('service', checked)}
            />
          </div>

          <div className="flex items-start justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-[13px] font-medium text-[var(--text-primary)]">
                  {t('settings.autostart.desktop', 'Desktop App')}
                </span>
                {!desktopStatus.available && (
                  <Badge tone="warning" size="sm">
                    {t('diagnostics.unavailable', 'Unavailable')}
                  </Badge>
                )}
              </div>
              {desktopStatus.reason && (
                <p className="text-[12px] text-[var(--text-secondary)]">{desktopStatus.reason}</p>
              )}
            </div>
            <Switch
              id="settings-desktop-autostart"
              checked={Boolean(settings?.desktop?.enabled)}
              disabled={!desktopStatus.available || savingStartup !== null}
              onChange={(checked) => void handleToggleAutostart('desktop', checked)}
            />
          </div>

          {settings?.result?.problems && settings.result.problems.length > 0 && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--warning)]"
            >
              <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
              <div className="space-y-0.5">
                {settings.result.problems.map((p) => (
                  <div key={`${p.field ?? 'problem'}-${p.message}`}>{p.message}</div>
                ))}
              </div>
            </div>
          )}
        </div>
      </Card>

      {/* 4. 配置档案管理（原生文件对话框） */}
      <Card>
        <CardHeader
          title={t('settings.ui.profile_title', 'Configuration Profile')}
          description={t(
            'settings.ui.profile_hint',
            'Create, open, save as, or reload the complete configuration file.',
          )}
          action={
            settings?.unsaved_document ? (
              <Badge tone="warning" size="sm">
                {t('common.unsaved', 'Unsaved')}
              </Badge>
            ) : settings?.config_path ? (
              <Badge tone="success" size="sm">
                {t('common.active', 'Loaded')}
              </Badge>
            ) : undefined
          }
        />

        <div className="space-y-3">
          <div className="rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 flex items-center justify-between gap-2 text-[12px]">
            <span className="text-[var(--text-secondary)] shrink-0">
              <Globe className="inline h-3.5 w-3.5 mr-1.5 align-text-bottom" />
              Path
            </span>
            <code data-selectable="true" className="font-mono text-[var(--text-primary)] truncate">
              {settings?.config_path ||
                settings?.active_config_path ||
                t('common.none', 'None (unsaved draft)')}
            </code>
          </div>

          {settings?.document_error && (
            <div className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]">
              {settings.document_error}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              loading={profileBusy}
              icon={<FilePlus2 className="h-3.5 w-3.5" />}
              onClick={() =>
                void runProfileAction(
                  () => api.newSettingsProfile(),
                  t('settings.notice.file_saved', 'New configuration profile created.'),
                )
              }
            >
              {t('settings.ui.profile_new', 'New')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              loading={profileBusy}
              icon={<FolderOpen className="h-3.5 w-3.5" />}
              onClick={() =>
                void runProfileAction(
                  () => api.openSettingsProfile(),
                  t('settings.notice.loaded', 'Configuration profile loaded.'),
                )
              }
            >
              {t('settings.ui.profile_open', 'Open…')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              loading={profileBusy}
              icon={<Save className="h-3.5 w-3.5" />}
              onClick={() =>
                void runProfileAction(
                  () => api.saveAsSettingsProfile(),
                  t('settings.notice.file_saved', 'Configuration profile saved.'),
                )
              }
            >
              {t('settings.ui.profile_save_as', 'Save As…')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              loading={profileBusy}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() =>
                void runProfileAction(
                  () => api.reloadSettingsProfile(),
                  t('settings.notice.read', 'Configuration reloaded from disk.'),
                )
              }
            >
              {t('settings.ui.profile_reload', 'Reload')}
            </Button>
          </div>
        </div>
      </Card>

      {/* 5. 默认折叠的高级运行时工具路径（严格经由独立 /api/v1/settings/runtime 端点读写） */}
      <Card>
        <button
          type="button"
          aria-expanded={runtimeOpen}
          onClick={handleToggleRuntimeSection}
          className="w-full flex items-center justify-between gap-3 text-left cursor-pointer"
        >
          <div className="flex items-center gap-2.5 min-w-0">
            <Wrench className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
            <div className="min-w-0">
              <h3 className="text-[14px] font-semibold text-[var(--text-primary)]">
                {t('settings.ui.runtime_title', 'Advanced: Runtime Tool Paths')}
              </h3>
              <p className="mt-0.5 text-[12px] text-[var(--text-secondary)]">
                {t(
                  'settings.ui.runtime_hint',
                  'Optional absolute paths for display control and OS helper tools.',
                )}
              </p>
            </div>
          </div>
          {runtimeOpen ? (
            <ChevronDown className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
          ) : (
            <ChevronRight className="h-4 w-4 text-[var(--text-tertiary)] shrink-0" />
          )}
        </button>

        {runtimeOpen && (
          <div className="mt-4 pt-4 border-t border-[var(--border-subtle)] space-y-3.5">
            {runtimeLoading ? (
              <p className="text-[12.5px] text-[var(--text-secondary)]">
                {t('common.loading', 'Loading…')}
              </p>
            ) : (
              <>
                <div>
                  <label
                    htmlFor="runtime-tool-path"
                    className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('settings.ui.tool_path', 'Display Control Tool Path')}
                  </label>
                  <input
                    id="runtime-tool-path"
                    type="text"
                    className="dk-input font-mono text-[12px]"
                    placeholder="/opt/homebrew/bin/m1ddc"
                    value={toolPath}
                    onChange={(ev) => setToolPath(ev.target.value)}
                  />
                </div>

                <div>
                  <label
                    htmlFor="runtime-busctl-path"
                    className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('settings.ui.busctl_path', 'busctl Path (Linux)')}
                  </label>
                  <input
                    id="runtime-busctl-path"
                    type="text"
                    className="dk-input font-mono text-[12px]"
                    placeholder="/usr/bin/busctl"
                    value={busctlPath}
                    onChange={(ev) => setBusctlPath(ev.target.value)}
                  />
                </div>

                <div>
                  <label
                    htmlFor="runtime-udevadm-path"
                    className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
                  >
                    {t('settings.ui.udevadm_path', 'udevadm Path (Linux)')}
                  </label>
                  <input
                    id="runtime-udevadm-path"
                    type="text"
                    className="dk-input font-mono text-[12px]"
                    placeholder="/usr/bin/udevadm"
                    value={udevadmPath}
                    onChange={(ev) => setUdevadmPath(ev.target.value)}
                  />
                </div>

                <CardFooter>
                  <span className="text-[11.5px] text-[var(--text-tertiary)]">
                    {runtimeState?.path ||
                      t('common.optional', 'Saved via dedicated runtime endpoint')}
                  </span>
                  <Button
                    size="sm"
                    variant="primary"
                    loading={runtimeSaving}
                    icon={<Save className="h-3.5 w-3.5" />}
                    onClick={() => void handleSaveRuntime()}
                  >
                    {t('common.save', 'Save Runtime Paths')}
                  </Button>
                </CardFooter>
              </>
            )}
          </div>
        )}
      </Card>

      {/* 配置文件覆盖确认弹窗 */}
      <ConfirmModal
        open={showOverwriteModal}
        onClose={() => void handleCancelOverwrite()}
        onConfirm={() => void handleConfirmOverwrite()}
        title={t('settings.ui.overwrite_title', 'Overwrite existing configuration file?')}
        description={t(
          'settings.ui.overwrite_desc',
          'The selected file already exists. Confirm to overwrite it with your current configuration.',
        )}
        confirmLabel={t('common.confirm', 'Overwrite')}
        cancelLabel={t('common.cancel', 'Cancel')}
        danger
        loading={profileBusy}
      >
        {overwritePath && (
          <code
            data-selectable="true"
            className="block rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 font-mono text-[12px] text-[var(--text-primary)] break-all"
          >
            {overwritePath}
          </code>
        )}
      </ConfirmModal>
    </section>
  );
}
