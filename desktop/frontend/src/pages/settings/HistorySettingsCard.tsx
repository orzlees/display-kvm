import { History, RotateCcw, Save, Undo2 } from 'lucide-react';
import { memo } from 'react';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  ErrorState,
  InfoTooltip,
  Skeleton,
} from '../../components/ui';
import type { HistoryListResponse } from '../../types/api';
import { formatTimestamp } from '../ops/formatters';
import { stopImeComposingKeyEvent } from './validation';

function formatHistorySource(source: string, t: (k: string, fb?: string) => string): string {
  switch (source) {
    case 'desktop':
      return t('settings.history.source.desktop', 'Desktop');
    case 'runtime':
      return t('settings.history.source.runtime', 'Runtime Paths');
    case 'logging':
      return t('settings.history.source.logging', 'Logging');
    case 'hotkeys':
      return t('settings.history.source.hotkeys', 'Hotkeys');
    case 'targets':
      return t('settings.history.source.targets', 'Targets');
    case 'rules':
      return t('settings.history.source.rules', 'Rules');
    case 'schedules':
      return t('settings.history.source.schedules', 'Schedules');
    case 'displays':
      return t('settings.history.source.displays', 'Displays');
    case 'history_restore':
      return t('settings.history.source.history_restore', 'Pre-Restore Backup');
    case 'cli':
      return t('settings.history.source.cli', 'CLI');
    default:
      return source || t('settings.history.source.unknown', 'Config');
  }
}

export interface HistorySettingsCardProps {
  loading: boolean;
  error: string;
  state: HistoryListResponse | null;
  maxStepsInput: string;
  minSteps?: number;
  maxAllowedSteps?: number;
  maxStepsError: string;
  maxStepsDirty: boolean;
  savingMaxSteps: boolean;
  busyAction: 'undo' | 'restore' | null;
  restoringId: string | null;
  locale: string;
  onRetryLoad: () => void;
  onMaxStepsChange: (val: string) => void;
  onDiscardMaxSteps: () => void;
  onSaveMaxSteps: () => void;
  onUndo: () => void;
  onRestore: (snapshotId: string) => void;
  t: (k: string, fb?: string) => string;
}

export const HistorySettingsCard = memo(function HistorySettingsCard({
  loading,
  error,
  state,
  maxStepsInput,
  minSteps,
  maxAllowedSteps,
  maxStepsError,
  maxStepsDirty,
  savingMaxSteps,
  busyAction,
  restoringId,
  locale,
  onRetryLoad,
  onMaxStepsChange,
  onDiscardMaxSteps,
  onSaveMaxSteps,
  onUndo,
  onRestore,
  t,
}: HistorySettingsCardProps) {
  const anyBusy = savingMaxSteps || busyAction !== null;
  const items = Array.isArray(state?.items) ? state.items : [];
  const effectiveMin = minSteps ?? state?.min_steps ?? 0;
  const effectiveMax = maxAllowedSteps ?? state?.max_allowed_steps ?? 50;

  return (
    <Card>
      <CardHeader
        title={t('settings.history.card_title', 'Change History & Rollback')}
        description={t(
          'settings.history.short_hint',
          'Undo the last configuration change or restore any recent snapshot.',
        )}
        tooltip={t(
          'settings.history.tooltip',
          'Before saving configuration changes, DisplayKVM records a snapshot so you can roll back and hot-apply previous settings atomically.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          <Button
            size="sm"
            variant="secondary"
            data-testid="history-undo-last"
            loading={busyAction === 'undo'}
            disabled={!state?.can_undo || anyBusy}
            icon={<Undo2 className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={onUndo}
          >
            {t('settings.history.undo_last', 'Undo Last Change')}
          </Button>
        }
      />

      {loading && !state ? (
        <div
          className="space-y-3"
          role="status"
          aria-busy="true"
          aria-label={t('common.loading', 'Loading…')}
        >
          <Skeleton width="50%" height={14} />
          <Skeleton width="100%" height={40} />
          <Skeleton width="100%" height={40} />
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
          {/* 保存步数配置（动态上下界） */}
          <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 p-3.5 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="min-w-0 flex items-center gap-1.5">
                <label
                  htmlFor="history-max-steps-input"
                  className="text-[12.5px] font-medium text-[var(--text-primary)]"
                >
                  {t('settings.history.max_steps_label', 'History Retention Steps (0–50)')}
                </label>
                <InfoTooltip
                  content={t(
                    'settings.history.max_steps_tooltip',
                    'Keep up to 50 recent configuration snapshots. Set to 0 to disable recording and clear existing snapshots.',
                  )}
                  label={t('common.more_info', 'More information')}
                />
                {maxStepsDirty && (
                  <Badge tone="warning" size="sm">
                    {t('common.unsaved', 'Unsaved changes')}
                  </Badge>
                )}
              </div>

              <div className="flex items-center gap-2">
                <input
                  id="history-max-steps-input"
                  type="number"
                  min={effectiveMin}
                  max={effectiveMax}
                  step={1}
                  aria-invalid={maxStepsError ? true : undefined}
                  aria-describedby={maxStepsError ? 'history-max-steps-error' : undefined}
                  className="dk-input w-24 tabular-nums"
                  value={maxStepsInput}
                  disabled={anyBusy}
                  onKeyDown={stopImeComposingKeyEvent}
                  onChange={(ev) => onMaxStepsChange(ev.target.value)}
                />
                {maxStepsDirty && (
                  <Button
                    size="sm"
                    variant="ghost"
                    data-testid="history-steps-reset"
                    disabled={anyBusy}
                    onClick={onDiscardMaxSteps}
                  >
                    {t('common.reset', 'Reset')}
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="primary"
                  data-testid="history-steps-save"
                  loading={savingMaxSteps}
                  disabled={!maxStepsDirty || Boolean(maxStepsError) || anyBusy}
                  icon={<Save className="h-3.5 w-3.5" aria-hidden="true" />}
                  onClick={onSaveMaxSteps}
                >
                  {t('settings.history.save_steps', 'Save Steps')}
                </Button>
              </div>
            </div>
            {maxStepsError && (
              <p
                id="history-max-steps-error"
                role="alert"
                className="text-[11.5px] text-[var(--danger)]"
              >
                {maxStepsError}
              </p>
            )}
          </div>

          {/* 最近 N 步改动历史列表 */}
          {state && !state.enabled ? (
            <div className="rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3.5 py-3 text-[12.5px] text-[var(--text-secondary)] flex items-center gap-2">
              <History
                className="h-4 w-4 text-[var(--text-tertiary)] shrink-0"
                aria-hidden="true"
              />
              <span>
                {t(
                  'settings.history.disabled_hint',
                  'Change history recording is disabled (0 steps). Increase steps above 0 to record future changes.',
                )}
              </span>
            </div>
          ) : items.length === 0 ? (
            <div className="rounded-[var(--radius-sm)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3.5 py-3 text-[12.5px] text-[var(--text-secondary)] flex items-center gap-2">
              <History
                className="h-4 w-4 text-[var(--text-tertiary)] shrink-0"
                aria-hidden="true"
              />
              <span>
                {t('settings.history.empty_hint', 'No configuration change history recorded yet.')}
              </span>
            </div>
          ) : (
            <div
              className="max-h-[360px] overflow-y-auto space-y-2 pr-1"
              data-testid="history-items-list"
            >
              {items.map((item) => (
                <div
                  key={item.id}
                  data-history-id={item.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-2.5"
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge tone="neutral" size="sm">
                        {formatHistorySource(item.source, t)}
                      </Badge>
                      <span className="text-[11.5px] tabular-nums text-[var(--text-tertiary)]">
                        {formatTimestamp(item.created_at, locale)}
                      </span>
                    </div>
                    <p
                      title={item.summary || formatHistorySource(item.source, t)}
                      className="text-[12.5px] text-[var(--text-primary)] line-clamp-2 break-words"
                    >
                      {item.summary || formatHistorySource(item.source, t)}
                    </p>
                  </div>
                  <Button
                    size="sm"
                    variant="secondary"
                    data-testid={`history-restore-${item.id}`}
                    loading={restoringId === item.id}
                    disabled={anyBusy}
                    icon={<RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />}
                    onClick={() => onRestore(item.id)}
                  >
                    {t('settings.history.restore_item', 'Restore')}
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </Card>
  );
});
