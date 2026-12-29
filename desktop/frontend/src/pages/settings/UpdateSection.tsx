import { Download, ExternalLink, RefreshCw, RotateCcw } from 'lucide-react';
import { memo } from 'react';
import { Badge, type BadgeTone, Button, Card, CardHeader } from '../../components/ui';
import { type TranslateFn, useI18n } from '../../context/AppContext';
import { type UpdateInlineNotice, useUpdateState } from '../../hooks/useUpdateState';
import {
  canStageUpdate,
  isUpdateBusyStatus,
  UPDATE_KNOWN_BUSY_REASONS,
  UPDATE_KNOWN_DIAGS,
  UPDATE_KNOWN_REASONS,
  type UpdateStatus,
} from '../../types/update';
import { Callout, MetadataGrid, PreferencesCard, ReleaseNotes, trCode } from './UpdateSectionParts';

type UpdateStateHook = ReturnType<typeof useUpdateState>;

const STATUS_TONE: Record<UpdateStatus, BadgeTone> = {
  idle: 'neutral',
  checking: 'accent',
  up_to_date: 'success',
  available: 'accent',
  available_manual_only: 'warning',
  downloading: 'accent',
  staging: 'accent',
  staged_pending_restart: 'success',
  applying: 'accent',
  applied_relaunching: 'accent',
  failed: 'danger',
};

function StatusAlerts({
  state,
  status,
  t,
}: {
  state: UpdateStateHook;
  status: UpdateStatus;
  t: TranslateFn;
}) {
  const { view, applyingUpdateRestart, restartTargetVersion } = state;
  const rawReason = view?.state?.reason?.trim() || undefined;
  const rawDiag = view?.state?.diagnostic_code?.trim() || undefined;
  const rawErrorCode = view?.state?.last_error_code?.trim() || undefined;
  const hasFailedErrorBox = Boolean(status === 'failed' && view?.state?.last_error_message);

  // failed 态当 last_error_code 与 reason 或 diagnostic_code 同码时跳过重复黄框，避免双框重复告警
  const effectiveReason =
    hasFailedErrorBox && rawErrorCode && rawReason === rawErrorCode ? undefined : rawReason;
  const effectiveDiag =
    hasFailedErrorBox && rawErrorCode && rawDiag === rawErrorCode ? undefined : rawDiag;

  const diagText = trCode(
    UPDATE_KNOWN_DIAGS,
    'settings.update.diag.',
    effectiveDiag,
    t,
    t(
      'settings.update.diag.unknown',
      'Automatic update is unavailable in the current environment; please update manually from the release page.',
    ),
  );
  const reasonText = trCode(
    UPDATE_KNOWN_REASONS,
    'settings.update.reason.',
    effectiveReason,
    t,
    diagText
      ? undefined
      : t(
          'settings.update.reason.unknown',
          'Additional update status details are available; refresh or visit the release page if needed.',
        ),
  );
  const busyText =
    trCode(UPDATE_KNOWN_BUSY_REASONS, 'settings.update.busy_reason.', view?.busy_reason, t) ??
    t('common.unknown', 'Unknown');

  return (
    <>
      {(applyingUpdateRestart || status === 'applied_relaunching') && (
        <Callout tone="info" testId="update-restarting-banner" spinning>
          <div className="font-medium text-[12.5px]">
            {t('settings.update.restarting_title', 'Restarting to Apply Update')}
            {restartTargetVersion ? ` (${restartTargetVersion})` : ''}
          </div>
          <p className="opacity-90">
            {t('settings.update.restarting_desc', 'Relaunching shortly.')}
          </p>
        </Callout>
      )}
      {(reasonText || diagText) && (
        <Callout tone="warning" testId="update-reason-box">
          {reasonText && <p data-testid="update-reason-text">{reasonText}</p>}
          {diagText && (
            <p data-testid="update-diagnostic-text" className="opacity-90">
              {diagText}
            </p>
          )}
        </Callout>
      )}
      {status === 'failed' && view?.state?.last_error_message && (
        <Callout tone="danger" role="alert" testId="update-state-error">
          <p className="break-words">{view.state.last_error_message}</p>
          {view.state.last_error_code && (
            <code className="text-[11px] opacity-80">{view.state.last_error_code}</code>
          )}
        </Callout>
      )}
      {view?.busy_for_restart && (
        <Callout tone="warning" testId="update-busy-restart-notice">
          <span>{t('settings.update.busy_restart_notice', { reason: busyText })}</span>
        </Callout>
      )}
    </>
  );
}

function ActionButtons({
  state,
  status,
  busy,
  t,
}: {
  state: UpdateStateHook;
  status: UpdateStatus;
  busy: boolean;
  t: TranslateFn;
}) {
  const { view } = state;
  const canStage = canStageUpdate(view, status);
  const applyDisabled =
    !view?.can_apply_restart || Boolean(view?.busy_for_restart) || state.applyingRestart || busy;
  const releaseUrl = view?.state?.release_url;

  return (
    <div className="flex flex-wrap items-center gap-2 pt-1">
      <Button
        variant="secondary"
        size="sm"
        data-testid="update-check-btn"
        loading={state.checking}
        disabled={busy || state.staging || state.applyingRestart}
        icon={<RefreshCw className="h-3.5 w-3.5" />}
        onClick={() => void state.checkNow(true)}
      >
        {t('settings.update.action.check', 'Check for Updates')}
      </Button>
      {canStage && (
        <Button
          variant="primary"
          size="sm"
          data-testid="update-stage-btn"
          loading={state.staging}
          disabled={busy || state.checking || state.applyingRestart}
          icon={<Download className="h-3.5 w-3.5" />}
          onClick={() => void state.stageNow(false)}
        >
          {t('settings.update.action.stage', 'Download & Stage')}
        </Button>
      )}
      {status === 'staged_pending_restart' && (
        <Button
          variant="primary"
          size="sm"
          data-testid="update-apply-restart-btn"
          loading={state.applyingRestart}
          disabled={applyDisabled}
          icon={<RotateCcw className="h-3.5 w-3.5" />}
          onClick={() => void state.applyRestart()}
        >
          {t('settings.update.action.apply_restart', 'Restart & Apply Update')}
        </Button>
      )}
      {releaseUrl && (
        <Button
          variant="ghost"
          size="sm"
          data-testid="update-open-release-btn"
          loading={state.openingRelease}
          disabled={state.applyingUpdateRestart}
          icon={<ExternalLink className="h-3.5 w-3.5" />}
          onClick={() => void state.openRelease(releaseUrl)}
        >
          {t('settings.update.action.open_release', 'View Release Page')}
        </Button>
      )}
    </div>
  );
}

function InlineNoticeBar({
  notice,
  onRefresh,
  t,
}: {
  notice: UpdateInlineNotice;
  onRefresh: () => void;
  t: TranslateFn;
}) {
  const isAlert = notice.tone === 'danger' || notice.tone === 'warning';
  return (
    <Callout
      tone={notice.tone}
      role={isAlert ? 'alert' : 'status'}
      testId="update-inline-notice"
      dataTone={notice.tone}
      action={
        notice.retryable && (
          <Button size="sm" variant="ghost" data-testid="update-notice-refresh" onClick={onRefresh}>
            {t('settings.update.action.refresh', 'Refresh Status')}
          </Button>
        )
      }
    >
      <p className="font-medium leading-snug break-words">{notice.message}</p>
      {notice.detail && notice.detail !== notice.message && (
        <p className="opacity-85 break-words">{notice.detail}</p>
      )}
    </Callout>
  );
}

export const UpdateSection = memo(function UpdateSection() {
  const { t, locale } = useI18n();
  const state = useUpdateState();
  const { view, applyingUpdateRestart } = state;
  const status: UpdateStatus = applyingUpdateRestart
    ? 'applied_relaunching'
    : (view?.state?.status ?? 'idle');
  const busy = isUpdateBusyStatus(status) || applyingUpdateRestart;
  const activeNotice: UpdateInlineNotice | null =
    state.notice ??
    (state.loadError && !view
      ? {
          tone: 'danger',
          message: t('settings.update.error.load_failed', 'Failed to load'),
          detail: state.loadError,
          retryable: true,
        }
      : null);

  return (
    <div data-testid="update-section-content" className="space-y-3">
      <Card data-testid="update-status-card">
        <CardHeader
          title={
            <span className="inline-flex flex-wrap items-center gap-2">
              <span>{t('settings.update.card_title', 'Version & Updates')}</span>
              <Badge
                data-testid="update-status-badge"
                data-update-status={status}
                tone={STATUS_TONE[status] ?? 'neutral'}
                dot
                pulse={busy}
                size="sm"
              >
                {t(`settings.update.status.${status}`, status)}
              </Badge>
            </span>
          }
          description={t('settings.update.card_desc', 'Manage version, checks, and restart flow.')}
          action={
            <Button
              size="sm"
              variant="ghost"
              data-testid="update-refresh-btn"
              loading={state.loading}
              disabled={applyingUpdateRestart}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              onClick={() => void state.refreshUpdate()}
            >
              {t('settings.update.action.refresh', 'Refresh Status')}
            </Button>
          }
        />
        <div className="space-y-3">
          {view && <MetadataGrid view={view} locale={locale} t={t} />}
          <StatusAlerts state={state} status={status} t={t} />
          {activeNotice && (
            <InlineNoticeBar
              notice={activeNotice}
              onRefresh={() => void state.refreshUpdate()}
              t={t}
            />
          )}
          <ActionButtons state={state} status={status} busy={busy} t={t} />
          {view?.state?.release_notes && <ReleaseNotes notes={view.state.release_notes} t={t} />}
        </div>
      </Card>
      <PreferencesCard
        view={view}
        disabled={state.savingConfig || applyingUpdateRestart}
        onChangeConfig={(patch) => void state.saveConfig(patch)}
        t={t}
      />
    </div>
  );
});
