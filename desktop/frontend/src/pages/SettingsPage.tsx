import { Download, FileText, FolderCog, Power, SlidersHorizontal, Wrench } from 'lucide-react';
import { useCallback, useMemo } from 'react';
import { PageHeader } from '../components/layout/AppShell';
import { ConfirmModal, ErrorState, RemoteUpdateBanner } from '../components/ui';
import { useDaemon, useNavigation, useUnsavedDraftGuard } from '../context/AppContext';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import type { SettingsResponse } from '../types/api';
import { RefreshErrorBanner } from './ops/RefreshErrorBanner';
import { AutostartCard } from './settings/AutostartCard';
import { DaemonStatusCard } from './settings/DaemonStatusCard';
import { GeneralSettingsCards } from './settings/GeneralSettingsCards';
import { HistorySettingsCard } from './settings/HistorySettingsCard';
import { LoggingSettingsCard } from './settings/LoggingSettingsCard';
import { type ProfileActionMeta, ProfileSettingsCard } from './settings/ProfileSettingsCard';
import { RuntimePathsCard } from './settings/RuntimePathsCard';
import { SettingsSection } from './settings/SettingsSection';
import type { SettingsSectionId } from './settings/types';
import { UpdateSection } from './settings/UpdateSection';
import { useSettingsState } from './settings/useSettingsState';

const SECTION_ICONS = {
  general: <SlidersHorizontal className="h-4 w-4" />,
  logging: <FileText className="h-4 w-4" />,
  daemonAutostart: <Power className="h-4 w-4" />,
  profileHistory: <FolderCog className="h-4 w-4" />,
  update: <Download className="h-4 w-4" />,
  advanced: <Wrench className="h-4 w-4" />,
} as const;

interface QuickJumpItem {
  id: SettingsSectionId;
  label: string;
  dirty: boolean;
  hasError: boolean;
}

export function SettingsPage() {
  const { requestGuardedAction } = useNavigation();
  const { applyingUpdateRestart } = useDaemon();
  const {
    theme,
    language,
    locale,
    platform,
    daemon,
    daemonTransitioning,
    t,
    refreshing,
    settings,
    loadError,
    staleError,
    remoteUpdated,
    handleReloadLatestRemote,
    handleKeepDraftRemote,
    confirmAction,
    handleCloseConfirm,
    handleExecuteConfirm,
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
    historyMinSteps,
    historyMaxAllowedSteps,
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

  const handleRetrySettings = useCallback(() => {
    void loadSettings({ notifyOnError: true });
  }, [loadSettings]);
  const handleRetryLogging = useCallback(() => {
    void loadLogging({ notifyOnError: true });
  }, [loadLogging]);
  const handleRetryHistory = useCallback(() => {
    void loadHistory({ notifyOnError: true });
  }, [loadHistory]);
  const handleRetryRuntime = useCallback(() => {
    void loadRuntimeSettings({ notifyOnError: true });
  }, [loadRuntimeSettings]);
  const handleRetryAll = useCallback(() => {
    void refreshAllSections({ notifyOnError: true });
  }, [refreshAllSections]);
  const handleThemeChangeCb = useCallback(
    (next: Parameters<typeof handleThemeChange>[0]) => {
      void handleThemeChange(next);
    },
    [handleThemeChange],
  );
  const handleLanguageChangeCb = useCallback(
    (next: string) => {
      void handleLanguageChange(next);
    },
    [handleLanguageChange],
  );
  const handlePickLogDirCb = useCallback(() => {
    void handlePickLogDir();
  }, [handlePickLogDir]);
  const handleOpenLogDirCb = useCallback(() => {
    void handleOpenLogDir();
  }, [handleOpenLogDir]);
  const handleCleanLogsCb = useCallback(() => {
    void handleCleanLogs();
  }, [handleCleanLogs]);
  const handleSaveLoggingCb = useCallback(() => {
    void handleSaveLogging();
  }, [handleSaveLogging]);
  const handleToggleDaemonCb = useCallback(
    (checked: boolean) => {
      void handleToggleDaemon(checked);
    },
    [handleToggleDaemon],
  );
  const handleToggleAutostartCb = useCallback(
    (kind: 'service' | 'desktop', checked: boolean) => {
      void handleToggleAutostart(kind, checked);
    },
    [handleToggleAutostart],
  );
  const handleSaveHistoryStepsCb = useCallback(() => {
    void handleSaveHistorySteps();
  }, [handleSaveHistorySteps]);
  const handleUndoHistoryCb = useCallback(() => {
    void handleUndoHistory();
  }, [handleUndoHistory]);
  const handlePickRuntimeToolCb = useCallback(
    (field: Parameters<typeof handlePickRuntimeTool>[0]) => {
      void handlePickRuntimeTool(field);
    },
    [handlePickRuntimeTool],
  );
  const handleSaveRuntimeCb = useCallback(() => {
    void handleSaveRuntime();
  }, [handleSaveRuntime]);
  const handleCancelOverwriteCb = useCallback(() => {
    void handleCancelOverwrite();
  }, [handleCancelOverwrite]);
  const handleConfirmOverwriteCb = useCallback(() => {
    void handleConfirmOverwrite();
  }, [handleConfirmOverwrite]);
  const handleExecuteConfirmCb = useCallback(() => {
    void handleExecuteConfirm();
  }, [handleExecuteConfirm]);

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

  // Cmd+R 刷新统一走脏草稿守卫，防止静默覆写或丢弃未保存编辑
  const handleGuardedRefresh = useCallback(() => {
    requestGuardedAction(() => {
      void refreshAllSections({ forceHydrateDrafts: true });
    });
  }, [requestGuardedAction, refreshAllSections]);

  usePageShortcuts({
    onSave: anyDraftDirty && !anyDraftSaving ? () => void handleSaveAllDirty() : undefined,
    onRefresh: handleGuardedRefresh,
  });

  const handleProfileAction = useCallback(
    (action: () => Promise<SettingsResponse>, successMsg: string, meta?: ProfileActionMeta) => {
      const execute = () => {
        void runProfileAction(action, successMsg, {
          forceHydrateDrafts: meta?.forceHydrateDrafts,
        });
      };
      if (meta?.guard) {
        requestGuardedAction(execute);
        return;
      }
      execute();
    },
    [requestGuardedAction, runProfileAction],
  );

  const quickJumpItems = useMemo<QuickJumpItem[]>(
    () => [
      {
        id: 'general',
        label: t('settings.section.general', 'General'),
        dirty: false,
        hasError: false,
      },
      {
        id: 'logging',
        label: t('settings.section.logging', 'Logging'),
        dirty: loggingDirty,
        hasError: hasLoggingErrors,
      },
      {
        id: 'daemon-autostart',
        label: t('settings.section.daemon_autostart', 'Background Service & Autostart'),
        dirty: false,
        hasError: false,
      },
      {
        id: 'profile-history',
        label: t('settings.section.profile_history', 'Configuration & Change History'),
        dirty: historyStepsDirty,
        hasError: Boolean(historyStepsError),
      },
      {
        id: 'update',
        label: t('settings.section.update', 'Software Update'),
        dirty: false,
        hasError: false,
      },
      {
        id: 'advanced',
        label: t('settings.section.advanced', 'Advanced'),
        dirty: runtimeDirty,
        hasError: hasRuntimeErrors,
      },
    ],
    [
      t,
      loggingDirty,
      hasLoggingErrors,
      historyStepsDirty,
      historyStepsError,
      runtimeDirty,
      hasRuntimeErrors,
    ],
  );

  const handleJumpToSection = useCallback((sectionId: SettingsSectionId) => {
    const target = document.getElementById(`settings-section-${sectionId}`);
    const prefersReduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    target?.scrollIntoView?.({
      behavior: prefersReduced ? 'auto' : 'smooth',
      block: 'start',
    });
  }, []);

  const confirmModalCopy = useMemo(() => {
    if (!confirmAction) return null;
    if (confirmAction.kind === 'clean-logs-zero') {
      return {
        title: t('settings.logging.clean_confirm_title', 'Clean Log Files'),
        description: t(
          'settings.logging.clean_confirm_desc',
          'Retention days is set to 0, which will remove all eligible rotated log files. Continue?',
        ),
        confirmLabel: t('settings.logging.clean_now', 'Clean Now'),
        loading: loggingAction === 'clean',
      };
    }
    if (confirmAction.kind === 'reset-logging') {
      return {
        title: t('settings.logging.reset_confirm_title', 'Restore Default Logging Settings'),
        description: t(
          'settings.logging.reset_confirm_desc',
          'This will reset logging level, directory, file size, and retention settings to defaults.',
        ),
        confirmLabel: t('settings.logging.reset_defaults', 'Restore Defaults'),
        loading: loggingAction === 'reset',
      };
    }
    return {
      title: t('settings.history.restore_confirm_title', 'Restore Configuration Snapshot'),
      description: t(
        'settings.history.restore_confirm_desc',
        'This will overwrite the current configuration with the selected snapshot and apply it immediately.',
      ),
      confirmLabel: t('settings.history.restore_item', 'Restore'),
      loading: historyAction === 'restore',
    };
  }, [confirmAction, loggingAction, historyAction, t]);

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
          'Configure appearance, language, file logging policy, background service & login autostart, unified settings & change history rollback, and optional control tool paths.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      />

      {/* 5 分区吸顶速跳胶囊（目标带 scroll-mt-16，脏点遇校验错升级为 --danger） */}
      <nav
        aria-label={t('settings.nav.quick_jump', 'Quick jump')}
        data-testid="settings-quick-jump"
        className="sticky top-0 z-10 -mx-1 px-1 py-2 bg-[var(--bg-app)]/90 backdrop-blur-sm border-b border-[var(--border-subtle)]/70 flex items-center gap-1.5 overflow-x-auto"
      >
        {quickJumpItems.map((item) => (
          <button
            key={item.id}
            type="button"
            data-testid={`settings-nav-${item.id}`}
            onClick={() => handleJumpToSection(item.id)}
            className="shrink-0 inline-flex items-center gap-1.5 rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-1 text-[12px] font-medium text-[var(--text-secondary)] hover:text-[var(--text-primary)] hover:border-[var(--border-default)] transition-colors cursor-pointer"
          >
            <span>{item.label}</span>
            {(item.dirty || item.hasError) && (
              <>
                <span
                  data-testid={`settings-nav-dot-${item.id}`}
                  data-dot-tone={item.hasError ? 'danger' : 'warning'}
                  aria-hidden="true"
                  title={t('settings.nav.dirty_dot', 'Unsaved changes')}
                  className={[
                    'h-1.5 w-1.5 rounded-full shrink-0',
                    item.hasError ? 'bg-[var(--danger)]' : 'bg-[var(--warning-dot)]',
                  ].join(' ')}
                />
                <span className="sr-only">{t('settings.nav.dirty_dot', 'Unsaved changes')}</span>
              </>
            )}
          </button>
        ))}
      </nav>

      {staleError && !applyingUpdateRestart && (
        <RefreshErrorBanner
          testId="settings-stale-banner"
          message={`${t('settings.stale_refresh_error', 'Showing cached settings because the latest refresh failed.')} (${staleError})`}
          copyText={staleError}
          copyLabel={t('common.copy', 'Copy')}
          copiedLabel={t('common.copied', 'Copied')}
          copyFailedLabel={t('common.copy_failed', 'Copy failed')}
          retryLabel={t('common.retry', 'Retry')}
          retrying={refreshing}
          onRetry={handleRetryAll}
        />
      )}

      {remoteUpdated && (
        <RemoteUpdateBanner
          message={t(
            'settings.remote_update_message',
            'Settings changed in the background while you have unsaved edits.',
          )}
          reloadLabel={t('common.reload_latest', 'Reload latest')}
          keepLabel={t('common.keep_draft', 'Keep draft')}
          onReload={handleReloadLatestRemote}
          onKeep={handleKeepDraftRemote}
        />
      )}

      {loadError && !settings && (
        <ErrorState
          compact
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={handleRetrySettings}
        />
      )}

      {/* 分区 1：常规（外观主题与语言即时生效） */}
      <SettingsSection
        id="general"
        icon={SECTION_ICONS.general}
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
          onThemeChange={handleThemeChangeCb}
          onLanguageChange={handleLanguageChangeCb}
          t={t}
        />
      </SettingsSection>

      {/* 分区 2：日志（纯本地轮转落盘策略与目录工具，不含应用内实时日志查看器） */}
      <SettingsSection
        id="logging"
        icon={SECTION_ICONS.logging}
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
          onRetryLoad={handleRetryLogging}
          onUpdateDraft={updateLoggingDraft}
          onPickDir={handlePickLogDirCb}
          onOpenDir={handleOpenLogDirCb}
          onCleanNow={handleCleanLogsCb}
          onResetDefaults={handleResetLogDefaults}
          onDiscardDraft={handleDiscardLogDraft}
          onSave={handleSaveLoggingCb}
          t={t}
        />
      </SettingsSection>

      {/* 分区 3：后台与自启 */}
      <SettingsSection
        id="daemon-autostart"
        icon={SECTION_ICONS.daemonAutostart}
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
          onToggleDaemon={handleToggleDaemonCb}
          t={t}
        />
        <AutostartCard
          settings={settings}
          savingStartup={savingStartup}
          onToggleAutostart={handleToggleAutostartCb}
          t={t}
        />
      </SettingsSection>

      {/* 分区 4：配置与改动历史 */}
      <SettingsSection
        id="profile-history"
        icon={SECTION_ICONS.profileHistory}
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
          onRunProfileAction={handleProfileAction}
          t={t}
        />
        <HistorySettingsCard
          loading={historyLoading}
          error={historyError}
          state={historyState}
          maxStepsInput={historyMaxStepsInput}
          minSteps={historyMinSteps}
          maxAllowedSteps={historyMaxAllowedSteps}
          maxStepsError={historyStepsError}
          maxStepsDirty={historyStepsDirty}
          savingMaxSteps={historySavingSteps}
          busyAction={historyAction}
          restoringId={restoringSnapshotId}
          locale={locale}
          onRetryLoad={handleRetryHistory}
          onMaxStepsChange={setHistoryMaxStepsInput}
          onDiscardMaxSteps={handleDiscardHistorySteps}
          onSaveMaxSteps={handleSaveHistoryStepsCb}
          onUndo={handleUndoHistoryCb}
          onRestore={handleRestoreHistory}
          t={t}
        />
      </SettingsSection>

      {/* 分区 5：软件更新（零弹窗内联状态、偏好策略与安全发布页） */}
      <SettingsSection
        id="update"
        icon={SECTION_ICONS.update}
        title={t('settings.section.update', 'Software Update')}
        tooltip={t(
          'settings.section.update_tooltip',
          'Check the current version, configure automatic update preferences, and stage or restart to apply updates.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      >
        <UpdateSection />
      </SettingsSection>

      {/* 分区 6：高级（默认折叠的运行时工具路径，按 OS 显隐并配原生浏览） */}
      <SettingsSection
        id="advanced"
        icon={SECTION_ICONS.advanced}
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
          onRetryLoad={handleRetryRuntime}
          onToolPathChange={setToolPath}
          onBusctlPathChange={setBusctlPath}
          onUdevadmPathChange={setUdevadmPath}
          onPickTool={handlePickRuntimeToolCb}
          onDiscard={handleDiscardRuntime}
          onSave={handleSaveRuntimeCb}
          t={t}
        />
      </SettingsSection>

      {/* 配置文件覆盖确认弹窗 */}
      <ConfirmModal
        open={showOverwriteModal}
        onClose={handleCancelOverwriteCb}
        onConfirm={handleConfirmOverwriteCb}
        title={t('settings.ui.overwrite_title', 'Overwrite existing file?')}
        description={t(
          'settings.ui.overwrite_desc',
          'The target file already exists. Confirm replacing it with the current configuration.',
        )}
        confirmLabel={t('common.confirm', 'Confirm')}
        cancelLabel={t('common.cancel', 'Cancel changes')}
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

      {/* 危险操作确认弹窗（retention_days===0 清理 / 日志恢复默认 / 历史快照恢复） */}
      <ConfirmModal
        open={Boolean(confirmModalCopy)}
        onClose={handleCloseConfirm}
        onConfirm={handleExecuteConfirmCb}
        title={confirmModalCopy?.title ?? ''}
        description={confirmModalCopy?.description}
        confirmLabel={confirmModalCopy?.confirmLabel ?? t('common.confirm', 'Confirm')}
        cancelLabel={t('common.cancel', 'Cancel changes')}
        closeLabel={t('common.close', 'Close')}
        danger
        loading={confirmModalCopy?.loading ?? false}
      />
    </section>
  );
}
