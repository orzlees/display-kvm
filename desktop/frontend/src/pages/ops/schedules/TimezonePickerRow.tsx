import { Globe } from 'lucide-react';
import type { SelectOption } from '../../../components/ui';
import { Button, Select } from '../../../components/ui';
import { formatTimestamp } from '../formatters';
import type { TranslateFn } from './formModel';

export interface TimezonePickerRowProps {
  timezone: string;
  timezoneOptions: SelectOption[];
  previewNext: string;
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
          label={t('schedules.timezone', 'IANA Timezone')}
          searchable
          searchPlaceholder={t('common.search', 'Search timezone…')}
          options={timezoneOptions}
          value={timezone}
          onChange={onTimezoneChange}
        />
        <div className="flex items-center gap-2">
          <Button
            variant="secondary"
            icon={<Globe className="h-3.5 w-3.5" />}
            onClick={onUseLocalTimezone}
          >
            {t('automation.use_local_tz', 'Use Local Timezone')}
          </Button>
          <Button variant="ghost" onClick={onPreviewNext}>
            {t('automation.next_trigger', 'Preview Next')}
          </Button>
        </div>
      </div>

      {previewNext && (
        <div className="text-[12px] text-[var(--text-secondary)] tabular-nums">
          {t('automation.next_trigger', 'Next trigger')}:{' '}
          <span className="font-medium text-[var(--text-primary)]">
            {formatTimestamp(previewNext, locale)}
          </span>
        </div>
      )}
    </>
  );
}
