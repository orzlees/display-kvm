import { ExternalLink, FolderOpen, RotateCcw, Save, Trash2, Undo2 } from 'lucide-react';
import { memo, useMemo } from 'react';
import type { SelectOption } from '../../components/ui';
import {
  Badge,
  Button,
  Card,
  CardFooter,
  CardHeader,
  ErrorState,
  InfoTooltip,
  Select,
  Skeleton,
  Switch,
} from '../../components/ui';
import type { LoggingResponse, LogLevel } from '../../types/api';
import { stopImeComposingKeyEvent } from './validation';

export interface LoggingDraft {
  dir: string;
  level: LogLevel;
  maxSizeMB: string;
  autoClean: boolean;
  retentionDays: string;
}

export interface LoggingValidationErrors {
  dir?: string;
  level?: string;
  maxSizeMB?: string;
  retentionDays?: string;
}

export interface LoggingSettingsCardProps {
  loading: boolean;
  error: string;
  state: LoggingResponse | null;
  draft: LoggingDraft;
  validationErrors: LoggingValidationErrors;
  dirty: boolean;
  saving: boolean;
  busyAction: 'pick' | 'open' | 'clean' | 'reset' | null;
  onRetryLoad: () => void;
  onUpdateDraft: (patch: Partial<LoggingDraft>) => void;
  onPickDir: () => void;
  onOpenDir: () => void;
  onCleanNow: () => void;
  onResetDefaults: () => void;
  onDiscardDraft: () => void;
  onSave: () => void;
  t: (k: string, fb?: string) => string;
}

export const LoggingSettingsCard = memo(function LoggingSettingsCard({
  loading,
  error,
  state,
  draft,
  validationErrors,
  dirty,
  saving,
  busyAction,
  onRetryLoad,
  onUpdateDraft,
  onPickDir,
  onOpenDir,
  onCleanNow,
  onResetDefaults,
  onDiscardDraft,
  onSave,
  t,
}: LoggingSettingsCardProps) {
  const levelOptions = useMemo<SelectOption[]>(
    () => [
      { value: 'debug', label: t('settings.logging.level.debug', 'Debug (Verbose)') },
      { value: 'info', label: t('settings.logging.level.info', 'Info (Standard)') },
      {
        value: 'warn',
        label: t('settings.logging.level.warn', 'Warn (Default, Warnings & Errors)'),
      },
      { value: 'error', label: t('settings.logging.level.error', 'Error (Errors Only)') },
    ],
    [t],
  );

  const hasValidationErrors = Object.values(validationErrors).some(Boolean);
  const anyBusy = saving || busyAction !== null;
  const effectiveDir = state ? state.effective_dir || state.default_dir : '';
  const autoCleanLabel = t('settings.logging.auto_clean_label', 'Auto-clean Expired Logs');

  return (
    <Card>
      <CardHeader
        title={t('settings.logging.card_title', 'File Logging Policy')}
        description={t(
          'settings.logging.short_hint',
          'Configure log level, directory, rotation size, and archive retention.',
        )}
        tooltip={t(
          'settings.logging.tooltip',
          'Logs are written directly to rotating local files for both the desktop app and background daemon. Changes apply live after saving.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          dirty ? (
            <Badge tone="warning" size="sm">
              {t('common.unsaved', 'Unsaved changes')}
            </Badge>
          ) : state?.daemon_connected ? (
            <Badge tone="success" size="sm">
              {t('settings.logging.synced_daemon', 'Dual-process synced')}
            </Badge>
          ) : undefined
        }
      />

      {loading && !state ? (
        <div
          className="space-y-3"
          role="status"
          aria-busy="true"
          aria-label={t('common.loading', 'Loading…')}
        >
          <Skeleton width="45%" height={14} />
          <Skeleton width="100%" height={34} />
          <Skeleton width="60%" height={14} />
          <Skeleton width="100%" height={34} />
        </div>
      ) : error && !state ? (
        <ErrorState
          compact
          title={t('common.error_load_failed', 'Failed to load data')}
          description={error}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={onRetryLoad}
        />
      ) : (
        <div className="space-y-4">
          {/* 生效目录与活动日志文件元信息（纯本地文件路径，不内嵌实时日志流） */}
          {state && (
            <div className="rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2.5 space-y-1.5 text-[12px]">
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-0.5 sm:gap-2">
                <span className="text-[var(--text-secondary)] shrink-0">
                  {t('settings.logging.effective_dir', 'Effective Directory')}
                </span>
                <code
                  data-selectable="true"
                  title={effectiveDir}
                  className="min-w-0 font-mono text-[var(--text-primary)] break-all sm:truncate"
                >
                  {effectiveDir}
                </code>
              </div>
              {state.desktop_active_path && (
                <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-0.5 sm:gap-2">
                  <span className="text-[var(--text-secondary)] shrink-0">
                    {t('settings.logging.desktop_file', 'Desktop Log File')}
                  </span>
                  <code
                    data-selectable="true"
                    title={state.desktop_active_path}
                    className="min-w-0 font-mono text-[11.5px] text-[var(--text-secondary)] break-all sm:truncate"
                  >
                    {state.desktop_active_path}
                  </code>
                </div>
              )}
              {state.daemon_active_path && (
                <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-0.5 sm:gap-2">
                  <span className="text-[var(--text-secondary)] shrink-0">
                    {t('settings.logging.daemon_file', 'Daemon Log File')}
                  </span>
                  <code
                    data-selectable="true"
                    title={state.daemon_active_path}
                    className="min-w-0 font-mono text-[11.5px] text-[var(--text-secondary)] break-all sm:truncate"
                  >
                    {state.daemon_active_path}
                  </code>
                </div>
              )}
            </div>
          )}

          {/* 日志级别与单文件大小上限 */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
            <div>
              <div className="flex items-center gap-1.5 mb-1.5">
                <label
                  htmlFor="logging-level-select"
                  className="text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('settings.logging.level_label', 'Log Level')}
                </label>
                <InfoTooltip
                  content={t(
                    'settings.logging.level_tooltip',
                    'Defaults to Warn; choose Info for routine details or Debug temporarily for hardware/IPC diagnostics.',
                  )}
                  label={t('common.more_info', 'More information')}
                />
              </div>
              <Select
                id="logging-level-select"
                options={levelOptions}
                value={draft.level}
                error={validationErrors.level}
                placeholder={t('common.select_placeholder', 'Select…')}
                onChange={(val) => onUpdateDraft({ level: val as LogLevel })}
                disabled={anyBusy}
              />
            </div>

            <div>
              <div className="flex items-center gap-1.5 mb-1.5">
                <label
                  htmlFor="logging-max-size"
                  className="text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('settings.logging.max_size_label', 'Max Single File Size (MB)')}
                </label>
                <InfoTooltip
                  content={t(
                    'settings.logging.max_size_tooltip',
                    'Valid range: 1–500 MB. Log files rotate automatically into timestamped archives once full.',
                  )}
                  label={t('common.more_info', 'More information')}
                />
              </div>
              <input
                id="logging-max-size"
                type="number"
                min={1}
                max={500}
                step={1}
                aria-invalid={validationErrors.maxSizeMB ? true : undefined}
                aria-describedby={validationErrors.maxSizeMB ? 'logging-max-size-error' : undefined}
                className="dk-input tabular-nums"
                value={draft.maxSizeMB}
                disabled={anyBusy}
                onKeyDown={stopImeComposingKeyEvent}
                onChange={(ev) => onUpdateDraft({ maxSizeMB: ev.target.value })}
              />
              {validationErrors.maxSizeMB && (
                <p
                  id="logging-max-size-error"
                  role="alert"
                  className="mt-1 text-[11.5px] text-[var(--danger)]"
                >
                  {validationErrors.maxSizeMB}
                </p>
              )}
            </div>
          </div>

          {/* 日志目录 + 原生目录选择 */}
          <div>
            <div className="flex items-center gap-1.5 mb-1.5">
              <label
                htmlFor="logging-dir-input"
                className="text-[12.5px] font-medium text-[var(--text-secondary)]"
              >
                {t('settings.logging.dir_label', 'Log Directory')}
              </label>
              <InfoTooltip
                content={t(
                  'settings.logging.dir_tooltip',
                  'Leave blank to use the platform default log directory, or choose an absolute path.',
                )}
                label={t('common.more_info', 'More information')}
              />
            </div>
            <div className="flex items-center gap-2">
              <input
                id="logging-dir-input"
                type="text"
                aria-invalid={validationErrors.dir ? true : undefined}
                aria-describedby={validationErrors.dir ? 'logging-dir-error' : undefined}
                className="dk-input font-mono text-[12px] flex-1 min-w-0"
                placeholder={
                  state?.default_dir ||
                  t('settings.logging.dir_placeholder', 'Default log directory')
                }
                value={draft.dir}
                disabled={anyBusy}
                onKeyDown={stopImeComposingKeyEvent}
                onChange={(ev) => onUpdateDraft({ dir: ev.target.value })}
              />
              <Button
                size="sm"
                variant="secondary"
                data-testid="logging-pick-dir"
                loading={busyAction === 'pick'}
                disabled={anyBusy || state?.can_pick_dir === false}
                icon={<FolderOpen className="h-3.5 w-3.5" aria-hidden="true" />}
                onClick={onPickDir}
              >
                {t('settings.logging.choose_dir', 'Browse…')}
              </Button>
            </div>
            {validationErrors.dir && (
              <p
                id="logging-dir-error"
                role="alert"
                className="mt-1 text-[11.5px] text-[var(--danger)]"
              >
                {validationErrors.dir}
              </p>
            )}
          </div>

          {/* 自动清理开关 + 保留天数 */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5 items-start">
            <div className="flex items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-2.5">
              <div className="min-w-0 flex items-center gap-1.5">
                <span className="text-[12.5px] font-medium text-[var(--text-primary)]">
                  {autoCleanLabel}
                </span>
                <InfoTooltip
                  content={t(
                    'settings.logging.auto_clean_tooltip',
                    'Automatically removes rotated log archives older than the retention window.',
                  )}
                  label={t('common.more_info', 'More information')}
                />
              </div>
              <Switch
                id="logging-auto-clean-switch"
                aria-label={autoCleanLabel}
                checked={draft.autoClean}
                disabled={anyBusy}
                onChange={(checked) => onUpdateDraft({ autoClean: checked })}
              />
            </div>

            <div>
              <div className="flex items-center gap-1.5 mb-1.5">
                <label
                  htmlFor="logging-retention-days"
                  className="text-[12.5px] font-medium text-[var(--text-secondary)]"
                >
                  {t('settings.logging.retention_days_label', 'Retention Days')}
                </label>
                <InfoTooltip
                  content={t(
                    'settings.logging.retention_days_tooltip',
                    'Number of days to keep rotated archives (0 cleans all rotated archives immediately).',
                  )}
                  label={t('common.more_info', 'More information')}
                />
              </div>
              <input
                id="logging-retention-days"
                type="number"
                min={0}
                max={3650}
                step={1}
                aria-invalid={validationErrors.retentionDays ? true : undefined}
                aria-describedby={
                  validationErrors.retentionDays ? 'logging-retention-days-error' : undefined
                }
                className="dk-input tabular-nums"
                value={draft.retentionDays}
                disabled={anyBusy}
                onKeyDown={stopImeComposingKeyEvent}
                onChange={(ev) => onUpdateDraft({ retentionDays: ev.target.value })}
              />
              {validationErrors.retentionDays && (
                <p
                  id="logging-retention-days-error"
                  role="alert"
                  className="mt-1 text-[11.5px] text-[var(--danger)]"
                >
                  {validationErrors.retentionDays}
                </p>
              )}
            </div>
          </div>

          {/* 快捷工具栏：打开日志目录、立即清理、恢复默认 */}
          <div className="flex flex-wrap items-center gap-2 pt-1">
            <Button
              size="sm"
              variant="secondary"
              data-testid="logging-open-dir"
              loading={busyAction === 'open'}
              disabled={anyBusy || state?.can_open_dir === false}
              icon={<ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={onOpenDir}
            >
              {t('settings.logging.open_dir', 'Open Log Folder')}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              data-testid="logging-clean-now"
              loading={busyAction === 'clean'}
              disabled={anyBusy}
              icon={<Trash2 className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={onCleanNow}
            >
              {t('settings.logging.clean_now', 'Clean Now')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              data-testid="logging-reset-defaults"
              loading={busyAction === 'reset'}
              disabled={anyBusy}
              icon={<RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={onResetDefaults}
            >
              {t('settings.logging.reset_defaults', 'Restore Defaults')}
            </Button>
          </div>

          <CardFooter className="flex-wrap">
            <span className="text-[11.5px] text-[var(--text-tertiary)]">
              {dirty
                ? t('settings.logging.dirty_hint', 'Unsaved logging changes — save to apply live.')
                : t('settings.logging.saved_hint', 'Logging policy is up to date.')}
            </span>
            <div className="flex items-center gap-2">
              {dirty && (
                <Button
                  size="sm"
                  variant="ghost"
                  data-testid="logging-discard"
                  disabled={anyBusy}
                  icon={<Undo2 className="h-3.5 w-3.5" aria-hidden="true" />}
                  onClick={onDiscardDraft}
                >
                  {t('common.reset', 'Reset')}
                </Button>
              )}
              <Button
                size="sm"
                variant="primary"
                data-testid="logging-save"
                loading={saving}
                disabled={!dirty || hasValidationErrors || anyBusy}
                icon={<Save className="h-3.5 w-3.5" aria-hidden="true" />}
                onClick={onSave}
              >
                {t('settings.logging.save', 'Save Logging Settings')}
              </Button>
            </div>
          </CardFooter>
        </div>
      )}
    </Card>
  );
});
