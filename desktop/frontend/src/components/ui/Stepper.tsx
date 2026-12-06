import { AlertCircle, Check } from 'lucide-react';
import type React from 'react';

export type StepStatus = 'upcoming' | 'current' | 'completed' | 'error';

export interface StepItem {
  id: string;
  label: React.ReactNode;
  description?: React.ReactNode;
  status: StepStatus;
}

export interface StepperProps {
  steps: StepItem[];
  onStepClick?: (stepId: string, index: number) => void;
  ariaLabel?: string;
  className?: string;
}

export function Stepper({
  steps,
  onStepClick,
  ariaLabel = 'Progress',
  className = '',
}: StepperProps) {
  return (
    <ol
      className={['flex items-start gap-2 w-full', className].filter(Boolean).join(' ')}
      aria-label={ariaLabel}
    >
      {steps.map((step, idx) => {
        const isLast = idx === steps.length - 1;
        const clickable = Boolean(onStepClick) && step.status !== 'upcoming';

        const indicatorClass =
          step.status === 'completed'
            ? 'bg-[var(--accent)] text-[var(--text-inverse)] border-[var(--accent)]'
            : step.status === 'current'
              ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent)]'
              : step.status === 'error'
                ? 'bg-[var(--danger-soft)] text-[var(--danger)] border-[var(--danger)]'
                : 'bg-[var(--bg-surface)] text-[var(--text-tertiary)] border-[var(--border-default)]';

        const content = (
          <div className="flex items-center gap-2 min-w-0">
            <span
              className={[
                'h-6 w-6 rounded-full border flex items-center justify-center shrink-0 text-[11.5px] font-semibold tabular-nums',
                'transition-colors duration-[var(--duration-fast)]',
                indicatorClass,
              ].join(' ')}
            >
              {step.status === 'completed' ? (
                <Check className="h-3.5 w-3.5" aria-hidden="true" />
              ) : step.status === 'error' ? (
                <AlertCircle className="h-3.5 w-3.5" aria-hidden="true" />
              ) : (
                idx + 1
              )}
            </span>
            <div className="min-w-0 text-left">
              <div
                className={[
                  'text-[12.5px] font-medium truncate',
                  step.status === 'upcoming'
                    ? 'text-[var(--text-tertiary)]'
                    : 'text-[var(--text-primary)]',
                ].join(' ')}
              >
                {step.label}
              </div>
              {step.description && (
                <div className="text-[11px] text-[var(--text-tertiary)] truncate">
                  {step.description}
                </div>
              )}
            </div>
          </div>
        );

        return (
          <li
            key={step.id}
            className={['flex items-center gap-2', isLast ? 'shrink-0' : 'flex-1 min-w-0'].join(
              ' ',
            )}
          >
            {clickable ? (
              <button
                type="button"
                onClick={() => onStepClick?.(step.id, idx)}
                className="min-w-0 rounded-[var(--radius-sm)] px-1 py-0.5 -mx-1 hover:bg-[var(--bg-surface-hover)] cursor-pointer transition-colors"
              >
                {content}
              </button>
            ) : (
              <div className="min-w-0 py-0.5">{content}</div>
            )}
            {!isLast && (
              <div
                aria-hidden="true"
                className={[
                  'h-[1px] flex-1 min-w-[16px]',
                  step.status === 'completed'
                    ? 'bg-[var(--accent-border)]'
                    : 'bg-[var(--border-default)]',
                ].join(' ')}
              />
            )}
          </li>
        );
      })}
    </ol>
  );
}
