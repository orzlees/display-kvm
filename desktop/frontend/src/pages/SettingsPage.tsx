import { FileText, FolderCog, Power, SlidersHorizontal, Wrench } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import { ConfirmModal, ErrorState } from '../components/ui';
import { useUnsavedDraftGuard } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { AutostartCard } from './settings/AutostartCard';
import { DaemonStatusCard } from './settings/DaemonStatusCard';
import { GeneralSettingsCards } from './settings/GeneralSettingsCards';
import { HistorySettingsCard } from './settings/HistorySettingsCard';
import { LoggingSettingsCard } from './settings/LoggingSettingsCard';
import { ProfileSettingsCard } from './settings/ProfileSettingsCard';
import { RuntimePathsCard } from './settings/RuntimePathsCard';
import { SettingsSection } from './settings/SettingsSection';
import { useSettingsState } from './settings/useSettingsState';

export function SettingsPage() {
  const {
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
    handleToggleDaemon,
    handleThemeChange,
    handleLanguageChange,
    handleToggleAutostart,
    runProfileAction,
    handleConfirmOverwrite,
    handleCancelOverwrite,
    handleSaveAllDirty,
  } = useSettingsState();

  const overwritePath = settings?.pending_overwrite?.path;
  const showOverwriteModal = Boolean(settings?.overwrite_required || overwritePath);

  useUnsavedDraftGuard({
    id: 'settings-logging-draft',
    dirty: loggingDirty,
    label: t('settings.section.logging', 'Logging'),
    canSave: !hasLoggingErrors && !loggingSaving,
    onSave: handleSaveLogging,
    onDiscard: handleDiscardLogDraft,
  });

  useUnsavedDraftGuard({
    id: 'settings-history-steps-draft',
    dirty: historyStepsDirty,
    label: t('settings.section.profile_history', 'Configuration & Change History'),
    canSave: !historyStepsError && !historySavingSteps,
    onSave: handleSaveHistorySteps,
    onDiscard: handleDiscardHistorySteps,
  });

  useUnsavedDraftGuard({
    id: 'settings-runtime-draft',
    dirty: runtimeDirty,
    label: t('settings.section.advanced', 'Advanced'),
    canSave: !hasRuntimeErrors && !runtimeSaving,
    onSave: handleSaveRuntime,
    onDiscard: handleDiscardRuntime,
  });

  const anyDraftDirty = loggingDirty || historyStepsDirty || runtimeDirty;
  const anyDraftSaving = loggingSaving || historySavingSteps || runtimeSaving;

  usePageShortcuts({
    onSave: anyDraftDirty && !anyDraftSaving ? () => void handleSaveAllDirty() : undefined,
    onRefresh: () => void refreshAllSections(),
  });

  return (
    <section data-page="settings" className="space-y-6">
      <PageHeader
        title={t('settings.ui.title', 'Settings')}
        description={t(
          'settings.ui.short_subtitle',
          'Appearance, logging, autostart, configuration history, and advanced tools',
        )}
        tooltip={t(
          'settings.ui.subtitle',
          '调整界面外观与语言、配置文件日志策略、控制后台与开机自启、管理配置与改动历史回退，以及按需指定底层工具路径。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      />

      {loadError && (
        <ErrorState
          compact
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void loadSettings({ notifyOnError: true })}
        />
      )}

      {/* 分区 1：常规（外观主题与语言即时生效） */}
      <SettingsSection
        id="general"
        icon={<SlidersHorizontal className="h-4 w-4" />}
        title={t('settings.section.general', 'General')}
        tooltip={t(
          'settings.section.general_tooltip',
          'Appearance and language changes take effect immediately.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      >
        <GeneralSettingsCards
          theme={theme}
          language={language}
          onThemeChange={(next) => void handleThemeChange(next)}
          onLanguageChange={(next) => void handleLanguageChange(next)}
          t={t}
        />
      </SettingsSection>

      {/* 分区 2：日志（纯本地轮转落盘策略与目录工具，不含应用内实时日志查看器） */}
      <SettingsSection
        id="logging"
        icon={<FileText className="h-4 w-4" />}
        title={t('settings.section.logging', 'Logging')}
        tooltip={t(
          'settings.section.logging_tooltip',
          'Manage local log files, rotation size, and archive retention.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      >
        <LoggingSettingsCard
          loading={loggingLoading}
          error={loggingError}
          state={loggingState}
          draft={loggingDraft}
          validationErrors={loggingValidationErrors}
          dirty={loggingDirty}
          saving={loggingSaving}
          busyAction={loggingAction}
          onRetryLoad={() => void loadLogging({ notifyOnError: true })}
          onUpdateDraft={updateLoggingDraft}
          onPickDir={() => void handlePickLogDir()}
          onOpenDir={() => void handleOpenLogDir()}
          onCleanNow={() => void handleCleanLogs()}
          onResetDefaults={() => void handleResetLogDefaults()}
          onDiscardDraft={handleDiscardLogDraft}
          onSave={() => void handleSaveLogging()}
          t={t}
        />
      </SettingsSection>

      {/* 分区 3：后台与自启 */}
      <SettingsSection
        id="daemon-autostart"
        icon={<Power className="h-4 w-4" />}
        title={t('settings.section.daemon_autostart', 'Background Service & Autostart')}
        tooltip={t(
          'settings.section.daemon_autostart_tooltip',
          'Control whether displaykvmd is running now and configure login autostart independently.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      >
        <DaemonStatusCard
          daemon={daemon}
          daemonTransitioning={daemonTransitioning}
          onToggleDaemon={(checked) => void handleToggleDaemon(checked)}
          t={t}
        />
        <AutostartCard
          settings={settings}
          savingStartup={savingStartup}
          onToggleAutostart={(kind, checked) => void handleToggleAutostart(kind, checked)}
          t={t}
        />
      </SettingsSection>

      {/* 分区 4：配置与改动历史 */}
      <SettingsSection
        id="profile-history"
        icon={<FolderCog className="h-4 w-4" />}
        title={t('settings.section.profile_history', 'Configuration & Change History')}
        tooltip={t(
          'settings.section.profile_history_tooltip',
          'Manage the unified settings file and roll back recent configuration snapshots.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      >
        <ProfileSettingsCard
          settings={settings}
          profileBusy={profileBusy}
          onRunProfileAction={(action, msg) => void runProfileAction(action, msg)}
          t={t}
        />
        <HistorySettingsCard
          loading={historyLoading}
          error={historyError}
          state={historyState}
          maxStepsInput={historyMaxStepsInput}
          maxStepsError={historyStepsError}
          maxStepsDirty={historyStepsDirty}
          savingMaxSteps={historySavingSteps}
          busyAction={historyAction}
          restoringId={restoringSnapshotId}
          locale={locale}
          onRetryLoad={() => void loadHistory({ notifyOnError: true })}
          onMaxStepsChange={setHistoryMaxStepsInput}
          onDiscardMaxSteps={handleDiscardHistorySteps}
          onSaveMaxSteps={() => void handleSaveHistorySteps()}
          onUndo={() => void handleUndoHistory()}
          onRestore={(snapshotId) => void handleRestoreHistory(snapshotId)}
          t={t}
        />
      </SettingsSection>

      {/* 分区 5：高级（默认折叠的运行时工具路径，按 OS 显隐并配原生浏览） */}
      <SettingsSection
        id="advanced"
        icon={<Wrench className="h-4 w-4" />}
        title={t('settings.section.advanced', 'Advanced')}
        tooltip={t(
          'settings.section.advanced_tooltip',
          'Platform-specific executable path overrides for display control and system helpers.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      >
        <RuntimePathsCard
          open={runtimeOpen}
          loading={runtimeLoading}
          error={runtimeError}
          saving={runtimeSaving}
          pickingField={pickingRuntimeField}
          platform={platform}
          runtimeState={runtimeState}
          toolPath={toolPath}
          busctlPath={busctlPath}
          udevadmPath={udevadmPath}
          validationErrors={runtimeValidationErrors}
          dirty={runtimeDirty}
          onToggleOpen={handleToggleRuntimeSection}
          onRetryLoad={() => void loadRuntimeSettings({ notifyOnError: true })}
          onToolPathChange={setToolPath}
          onBusctlPathChange={setBusctlPath}
          onUdevadmPathChange={setUdevadmPath}
          onPickTool={(field) => void handlePickRuntimeTool(field)}
          onDiscard={handleDiscardRuntime}
          onSave={() => void handleSaveRuntime()}
          t={t}
        />
      </SettingsSection>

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
