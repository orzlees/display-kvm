import { Clock, RefreshCw, ShieldAlert } from 'lucide-react';
import { memo, useEffect, useState } from 'react';
import type { BadgeTone } from '../../components/ui';
import { Badge, Button, Card, CardHeader } from '../../components/ui';
import { useI18n } from '../../context/AppContext';
import type { DisplayID, TargetID, TargetPreviewView } from '../../types/api';

const PREVIEW_HOLD_SECONDS = 5;

function resolvePreviewDeadlineMs(holdUntil?: string, startedAt?: string): number | null {
  if (holdUntil) {
    const holdUntilMs = new Date(holdUntil).getTime();
    if (!Number.isNaN(holdUntilMs)) return holdUntilMs;
  }
  if (startedAt) {
    const startMs = new Date(startedAt).getTime();
    if (!Number.isNaN(startMs)) return startMs + PREVIEW_HOLD_SECONDS * 1000;
  }
  return null;
}

function previewStateTone(state?: string, unknown?: boolean): BadgeTone {
  if (unknown) return 'warning';
  switch (state) {
    case 'completed':
      return 'success';
    case 'running':
    case 'queued':
      return 'accent';
    case 'failed':
      return 'danger';
    case 'cancelled':
      return 'warning';
    default:
      return 'neutral';
  }
}

function switchStatusTone(status: string): BadgeTone {
  switch (status) {
    case 'verified':
      return 'success';
    case 'failed':
      return 'danger';
    case 'unknown':
      return 'warning';
    default:
      return 'neutral';
  }
}

function restoreStatusTone(status: string): BadgeTone {
  switch (status) {
    case 'restored':
    case 'not_needed':
      return 'success';
    case 'failed':
    case 'conflict':
      return 'danger';
    case 'unknown':
      return 'warning';
    default:
      return 'neutral';
  }
}

interface PreviewCountdownBarProps {
  active: boolean;
  phase?: string;
  holdUntil?: string;
  startedAt?: string;
  phaseLabel: string;
}

// 独立倒计时进度条叶组件：独享 200ms 定时器状态，隔离 5Hz 刷新避免驱动整张预览卡重绘。
const PreviewCountdownBar = memo(function PreviewCountdownBar({
  active,
  phase,
  holdUntil,
  startedAt,
  phaseLabel,
}: PreviewCountdownBarProps) {
  const { t } = useI18n();
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (!active) return;
    const now = Date.now();
    setNowMs(now);
    const deadlineMs = resolvePreviewDeadlineMs(holdUntil, startedAt);
    // 无有效截止时间或已到期时直接跳过/停止 200ms 定时器，避免无效 5Hz 重绘
    if (deadlineMs === null || now >= deadlineMs) {
      return;
    }
    const timer = window.setInterval(() => {
      const tick = Date.now();
      setNowMs(tick);
      if (tick >= deadlineMs) {
        window.clearInterval(timer);
      }
    }, 200);
    return () => window.clearInterval(timer);
  }, [active, holdUntil, startedAt]);

  let remainingSec = 0;
  let progressPct = 0;

  if (active) {
    if (holdUntil) {
      const holdUntilMs = new Date(holdUntil).getTime();
      if (!Number.isNaN(holdUntilMs)) {
        const remMs = Math.max(0, holdUntilMs - nowMs);
        remainingSec = Math.ceil(remMs / 1000);
        progressPct = Math.min(
          100,
          Math.max(
            0,
            ((PREVIEW_HOLD_SECONDS * 1000 - remMs) / (PREVIEW_HOLD_SECONDS * 1000)) * 100,
          ),
        );
      }
    } else if (startedAt) {
      const startMs = new Date(startedAt).getTime();
      if (!Number.isNaN(startMs)) {
        const elapsed = Math.max(0, nowMs - startMs);
        const remMs = Math.max(0, PREVIEW_HOLD_SECONDS * 1000 - elapsed);
        remainingSec = Math.ceil(remMs / 1000);
        progressPct = Math.min(100, (elapsed / (PREVIEW_HOLD_SECONDS * 1000)) * 100);
      }
    }
  } else if (phase === 'finished') {
    progressPct = 100;
  }

  return (
    <div className="space-y-1.5" data-testid="preview-countdown" role="status" aria-live="polite">
      <div className="flex items-center justify-between text-[12px]">
        <span className="text-[var(--text-secondary)]">
          {phaseLabel || t('targets.ui.preview_running', 'Preview in progress…')}
        </span>
        <span
          className="font-mono font-medium text-[var(--accent)] tabular-nums"
          aria-hidden="true"
        >
          {remainingSec > 0
            ? t(
                'targets.ui.preview_remaining',
                { seconds: remainingSec },
                `About ${remainingSec}s remaining`,
              )
            : t('targets.preview.waiting_restore', 'Awaiting restore confirmation…')}
        </span>
      </div>
      <div className="h-2 w-full rounded-full bg-[var(--bg-control)] overflow-hidden">
        <div
          className="h-full bg-[var(--accent)] transition-all duration-200"
          style={{ width: `${progressPct}%` }}
        />
      </div>
    </div>
  );
});

export interface TargetsPreviewCardProps {
  preview: TargetPreviewView;
  displayNames: Map<DisplayID, string>;
  targetNames: Map<TargetID, string>;
  querying: boolean;
  onQuery: () => void;
}

export function TargetsPreviewCard({
  preview,
  displayNames,
  targetNames,
  querying,
  onQuery,
}: TargetsPreviewCardProps) {
  const { t } = useI18n();
  const status = preview.status;

  if (!preview.active && !status && !preview.unknown && !preview.error) {
    return null;
  }

  const stateLabel = preview.unknown
    ? t('targets.preview.state.unknown', 'Preview state unknown')
    : status
      ? t(`targets.preview.state.${status.state}`, status.state)
      : t('targets.preview.idle', 'Idle');

  const phaseLabel = status ? t(`targets.preview.phase.${status.phase}`, status.phase) : '';
  const targetName = status ? targetNames.get(status.target_id) || status.target_id : '';

  return (
    <Card padding="md" data-testid="targets-preview-card" className="space-y-3.5">
      <CardHeader
        className="mb-0"
        title={
          <span className="inline-flex items-center gap-2 flex-wrap">
            <Clock className="h-4 w-4 text-[var(--accent)]" aria-hidden="true" />
            <span>{t('targets.ui.preview_title', '5-Second Safe Preview')}</span>
            {targetName && (
              <Badge tone="neutral" size="sm">
                {targetName}
              </Badge>
            )}
            <Badge
              tone={previewStateTone(status?.state, preview.unknown)}
              dot
              pulse={preview.active}
              size="sm"
            >
              {stateLabel}
            </Badge>
          </span>
        }
        description={
          phaseLabel ||
          t(
            'targets.preview.description',
            'Switches to the saved target for 5 seconds and automatically restores the original input.',
          )
        }
        action={
          <Button
            variant="secondary"
            size="sm"
            loading={querying}
            icon={<RefreshCw className="h-3.5 w-3.5" />}
            onClick={onQuery}
          >
            {t('targets.preview.query', 'Query Preview Status')}
          </Button>
        }
      />

      {/* 可视化倒计时进度条 */}
      {(preview.active || status?.phase === 'holding' || status?.phase === 'restoring') && (
        <PreviewCountdownBar
          active={preview.active}
          phase={status?.phase}
          holdUntil={status?.hold_until}
          startedAt={status?.started_at}
          phaseLabel={phaseLabel}
        />
      )}

      {preview.unknown && (
        <div className="flex items-center gap-2 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--warning)]">
          <ShieldAlert className="h-4 w-4 shrink-0" aria-hidden="true" />
          <span>
            {t(
              'targets.preview.unknown_hint',
              'Preview outcome is unknown. Query the existing session instead of starting a new one.',
            )}
          </span>
        </div>
      )}

      {preview.error && (
        <div className="rounded-[var(--radius-md)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]">
          {preview.error.message}
        </div>
      )}

      {/* 逐屏切出与恢复状态反馈 */}
      {status && status.displays.length > 0 && (
        <div className="space-y-2" role="status" aria-live="polite">
          <div className="text-[12px] font-medium text-[var(--text-secondary)]">
            {t('targets.preview.results', 'Per-Display Switch & Restoration Evidence')}
          </div>
          <div className="space-y-2">
            {status.displays.map((row) => (
              <div
                key={row.display_id}
                className="flex flex-wrap items-center justify-between gap-2.5 rounded-[var(--radius-md)] bg-[var(--bg-surface-subtle)] border border-[var(--border-subtle)] px-3.5 py-2.5 text-[12px]"
              >
                <div className="min-w-0 space-y-0.5">
                  <div className="font-medium text-[var(--text-primary)]">
                    {displayNames.get(row.display_id) || row.display_id}
                  </div>
                  <div className="font-mono text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
                    {typeof row.original_input === 'number'
                      ? `${t('targets.preview.original', 'Original')}: ${row.original_input}`
                      : `${t('targets.preview.original', 'Original')}: —`}
                    {' → '}
                    {`${t('targets.preview.target', 'Target')}: ${row.target_input}`}
                    {typeof row.observed_input === 'number'
                      ? ` · ${t('targets.preview.observed', 'Observed')}: ${row.observed_input}`
                      : ''}
                  </div>
                  {row.detail && (
                    <div className="text-[11.5px] text-[var(--text-secondary)]">{row.detail}</div>
                  )}
                </div>

                <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                  <Badge tone={switchStatusTone(row.switch_status)} size="sm" dot>
                    {t(`targets.preview.switch.${row.switch_status}`, row.switch_status)}
                  </Badge>
                  <Badge tone={restoreStatusTone(row.restore_status)} size="sm" dot>
                    {t(`targets.preview.restore.${row.restore_status}`, row.restore_status)}
                  </Badge>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </Card>
  );
}
