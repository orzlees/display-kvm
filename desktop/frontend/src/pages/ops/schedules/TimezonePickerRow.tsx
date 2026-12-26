import { Globe } from 'lucide-react';
import type { SelectOption } from '../../../components/ui';
import { Button, Select } from '../../../components/ui';
import { formatTimestamp } from '../formatters';
import type { TranslateFn } from './formModel';

export interface TimezonePickerRowProps {
  timezone: string;
  timezoneOptions: SelectOption[];
  previewNext: string;
  previewLoading?: boolean;
  error?: string;
  locale: string;
  onTimezoneChange: (timezone: string) => void;
  onUseLocalTimezone: () => void;
  onPreviewNext: () => void;
  t: TranslateFn;
}

export function TimezonePickerRow({
  timezone,
  timezoneOptions,
  previewNext,
  previewLoading = false,
  error,
  locale,
  onTimezoneChange,
  onUseLocalTimezone,
  onPreviewNext,
  t,
}: TimezonePickerRowProps) {
  return (
    <>
      <div className="grid grid-cols-1 md:grid-cols-[1fr_auto] gap-3 items-end">
        <Select
          id="schedule-timezone-select"
          label={t('schedules.timezone', 'IANA time zone')}
          searchable
          searchPlaceholder={t('common.search', 'Search…')}
          options={timezoneOptions}
          value={timezone}
          error={error}
          onChange={onTimezoneChange}
        />
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="secondary"
            icon={<Globe className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={onUseLocalTimezone}
          >
            {t('automation.use_local_tz', 'Use local timezone')}
          </Button>
          <Button
            type="button"
            variant="ghost"
            aria-busy={previewLoading || undefined}
            onClick={onPreviewNext}
          >
            {t('schedules.next_trigger_preview', 'Next trigger preview')}
          </Button>
        </div>
      </div>

      {previewNext && (
        <div
          data-testid="schedule-next-trigger-preview"
          className="text-[12px] text-[var(--text-secondary)] tabular-nums"
        >
          {t('automation.next_trigger', 'Next trigger')}:{' '}
          <span className="font-medium text-[var(--text-primary)]">
            {formatTimestamp(previewNext, locale)}
          </span>
        </div>
      )}
    </>
  );
}
