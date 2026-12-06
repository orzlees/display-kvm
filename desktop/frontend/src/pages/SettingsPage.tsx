import { PageHeader } from '../components/layout/AppShell';
import { ConfirmModal, ErrorState } from '../components/ui';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { AutostartCard } from './settings/AutostartCard';
import { GeneralSettingsCards } from './settings/GeneralSettingsCards';
import { ProfileSettingsCard } from './settings/ProfileSettingsCard';
import { RuntimePathsCard } from './settings/RuntimePathsCard';
import { useSettingsState } from './settings/useSettingsState';

export function SettingsPage() {
  const {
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
  } = useSettingsState();

  const overwritePath = settings?.pending_overwrite?.path;
  const showOverwriteModal = Boolean(settings?.overwrite_required || overwritePath);

  usePageShortcuts({
    onSave: runtimeOpen && !runtimeSaving ? () => void handleSaveRuntime() : undefined,
    onRefresh: () => void loadSettings(),
  });

  return (
    <section data-page="settings" className="space-y-4">
      <PageHeader
        title={t('settings.ui.title', 'Settings')}
        description={t(
          'settings.ui.short_subtitle',
          'Appearance, language, autostart, and profiles',
        )}
        tooltip={t(
          'settings.ui.subtitle',
          '调整界面外观与语言、设置开机自动启动、管理配置文件，以及按需指定底层控制工具路径。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      />

      {loadError && !settings && (
        <ErrorState
          compact
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadSettings()}
        />
      )}

      <GeneralSettingsCards
        theme={theme}
        language={language}
        daemon={daemon}
        daemonTransitioning={daemonTransitioning}
        onThemeChange={(next) => void handleThemeChange(next)}
        onLanguageChange={(next) => void handleLanguageChange(next)}
        onToggleDaemon={(checked) => void handleToggleDaemon(checked)}
        t={t}
      />

      <AutostartCard
        settings={settings}
        savingStartup={savingStartup}
        onToggleAutostart={(kind, checked) => void handleToggleAutostart(kind, checked)}
        t={t}
      />

      <ProfileSettingsCard
        settings={settings}
        profileBusy={profileBusy}
        onRunProfileAction={(action, msg) => void runProfileAction(action, msg)}
        t={t}
      />

      {/* 默认折叠的高级运行时工具路径（严格经由独立 /api/v1/settings/runtime 端点读写） */}
      <RuntimePathsCard
        open={runtimeOpen}
        loading={runtimeLoading}
        saving={runtimeSaving}
        runtimeState={runtimeState}
        toolPath={toolPath}
        busctlPath={busctlPath}
        udevadmPath={udevadmPath}
        onToggleOpen={handleToggleRuntimeSection}
        onToolPathChange={setToolPath}
        onBusctlPathChange={setBusctlPath}
        onUdevadmPathChange={setUdevadmPath}
        onSave={() => void handleSaveRuntime()}
        t={t}
      />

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
        closeLabel={t('common.close', 'Close')}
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
