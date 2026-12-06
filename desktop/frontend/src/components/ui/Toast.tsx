import { AlertCircle, AlertTriangle, CheckCircle2, Info, X } from 'lucide-react';
import type React from 'react';
import type { ToastItem, ToastTone } from '../../context/ToastContext';

export interface ToastViewportProps {
  toasts: ToastItem[];
  onDismiss: (id: string) => void;
}

const ICON_MAP: Record<ToastTone, React.ReactNode> = {
  info: <Info className="h-4 w-4 text-[var(--accent)] shrink-0" aria-hidden="true" />,
  success: (
    <CheckCircle2 className="h-4 w-4 text-[var(--success-dot)] shrink-0" aria-hidden="true" />
  ),
  warning: (
    <AlertTriangle className="h-4 w-4 text-[var(--warning-dot)] shrink-0" aria-hidden="true" />
  ),
  danger: <AlertCircle className="h-4 w-4 text-[var(--danger-dot)] shrink-0" aria-hidden="true" />,
};

const BORDER_MAP: Record<ToastTone, string> = {
  info: 'border-[var(--border-default)]',
  success: 'border-[var(--success-border)]',
  warning: 'border-[var(--warning-border)]',
  danger: 'border-[var(--danger-border)]',
};

export function ToastViewport({ toasts, onDismiss }: ToastViewportProps) {
  if (toasts.length === 0) return null;

  return (
    <div
      aria-live="polite"
      aria-atomic="false"
      className="fixed bottom-4 right-4 z-50 flex flex-col gap-2 w-[340px] max-w-[calc(100vw-2rem)] pointer-events-none"
    >
      {toasts.map((item) => (
        <div
          key={item.id}
          role={item.tone === 'danger' ? 'alert' : 'status'}
          className={[
            'pointer-events-auto flex items-start gap-2.5 px-3.5 py-2.5 rounded-[var(--radius-md)]',
            'bg-[var(--bg-surface)] border shadow-[var(--shadow-md)]',
            BORDER_MAP[item.tone],
          ].join(' ')}
        >
          <div className="mt-0.5">{ICON_MAP[item.tone]}</div>
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium text-[var(--text-primary)] leading-snug">
              {item.title}
            </div>
            {item.description && (
              <div className="mt-0.5 text-[12px] text-[var(--text-secondary)] leading-relaxed">
                {item.description}
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={() => onDismiss(item.id)}
            aria-label="Dismiss"
            className="p-0.5 rounded-[var(--radius-sm)] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] cursor-pointer"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      ))}
    </div>
  );
}
