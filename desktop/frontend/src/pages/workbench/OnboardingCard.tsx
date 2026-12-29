import { Layers, Monitor } from 'lucide-react';
import { Badge, Button, Card } from '../../components/ui';

export interface OnboardingCardProps {
  displayCount: number;
  onGoDisplays: () => void;
  onGoTargets: () => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function OnboardingCard({
  displayCount,
  onGoDisplays,
  onGoTargets,
  t,
}: OnboardingCardProps) {
  return (
    <Card padding="lg" data-testid="workbench-onboarding" className="space-y-4">
      <div className="space-y-1">
        <h2 className="text-[15px] font-semibold text-[var(--text-primary)]">
          {t('workbench.empty_title', 'Set up one-click switching in 2 steps')}
        </h2>
        <p className="text-[13px] text-[var(--text-secondary)] leading-relaxed">
          {t(
            'workbench.empty_desc',
            'Bind your monitors and map computer target ports to switch inputs from Workbench.',
          )}
        </p>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
        <div className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-4 flex flex-col justify-between gap-3">
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-2 text-[13.5px] font-semibold text-[var(--text-primary)]">
                <span className="flex h-5 w-5 items-center justify-center rounded-full bg-[var(--accent-soft)] text-[var(--accent)] text-[11.5px] font-bold">
                  1
                </span>
                <span>{t('workbench.onboarding.step1_title', 'Bind Displays & Input Ports')}</span>
              </span>
              {displayCount > 0 && (
                <Badge tone="success" size="sm" dot>
                  {t('devices.display_count', { count: displayCount }, `${displayCount} displays`)}
                </Badge>
              )}
            </div>
            <p className="text-[12.5px] text-[var(--text-secondary)] leading-relaxed">
              {t(
                'workbench.onboarding.step1_desc',
                'Probe connected monitors, bind them in one click, and test DP / HDMI / USB-C inputs.',
              )}
            </p>
          </div>
          <div>
            <Button
              variant={displayCount === 0 ? 'primary' : 'secondary'}
              size="sm"
              icon={<Monitor className="h-3.5 w-3.5" />}
              onClick={onGoDisplays}
            >
              {t('workbench.onboarding.step1_action', 'Go to Displays')}
            </Button>
          </div>
        </div>

        <div className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-4 flex flex-col justify-between gap-3">
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-2 text-[13.5px] font-semibold text-[var(--text-primary)]">
                <span className="flex h-5 w-5 items-center justify-center rounded-full bg-[var(--accent-soft)] text-[var(--accent)] text-[11.5px] font-bold">
                  2
                </span>
                <span>
                  {t('workbench.onboarding.step2_title', 'Add Computer Targets & Map Ports')}
                </span>
              </span>
            </div>
            <p className="text-[12.5px] text-[var(--text-secondary)] leading-relaxed">
              {t(
                'workbench.onboarding.step2_desc',
                "Assign each display's input port per computer target and save in one click.",
              )}
            </p>
          </div>
          <div>
            <Button
              variant={displayCount > 0 ? 'primary' : 'secondary'}
              size="sm"
              icon={<Layers className="h-3.5 w-3.5" />}
              onClick={onGoTargets}
            >
              {t('workbench.onboarding.step2_action', 'Go to Targets')}
            </Button>
          </div>
        </div>
      </div>
    </Card>
  );
}
