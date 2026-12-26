import type React from 'react';
import { memo, useId } from 'react';
import { InfoTooltip } from '../../components/ui';

export interface SettingsSectionProps {
  id: string;
  icon: React.ReactNode;
  title: string;
  tooltip?: string;
  tooltipLabel?: string;
  badge?: React.ReactNode;
  children: React.ReactNode;
}

export const SettingsSection = memo(function SettingsSection({
  id,
  icon,
  title,
  tooltip,
  tooltipLabel,
  badge,
  children,
}: SettingsSectionProps) {
  const headingId = useId();
  return (
    <section
      id={`settings-section-${id}`}
      data-settings-section={id}
      aria-labelledby={headingId}
      className="scroll-mt-16 space-y-3"
    >
      <div className="flex items-center justify-between gap-2 px-0.5 pt-1">
        <div className="flex items-center gap-2 min-w-0">
          <span className="text-[var(--text-tertiary)] shrink-0" aria-hidden="true">
            {icon}
          </span>
          <h2
            id={headingId}
            className="text-[13px] font-semibold tracking-[0.01em] text-[var(--text-secondary)]"
          >
            {title}
          </h2>
          {tooltip && <InfoTooltip content={tooltip} label={tooltipLabel} />}
        </div>
        {badge}
      </div>
      <div className="space-y-3">{children}</div>
    </section>
  );
});
