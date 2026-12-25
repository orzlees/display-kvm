import type React from 'react';
import { useId } from 'react';

export interface SliderProps {
  value: number;
  min?: number;
  max?: number;
  step?: number;
  onChange: (value: number) => void;
  onCommit?: (value: number) => void;
  label?: string;
  valueLabel?: React.ReactNode;
  icon?: React.ReactNode;
  disabled?: boolean;
  className?: string;
}

export function Slider({
  value,
  min = 0,
  max = 100,
  step = 1,
  onChange,
  onCommit,
  label,
  valueLabel,
  icon,
  disabled = false,
  className = '',
}: SliderProps) {
  const id = useId();
  const clamped = Math.min(max, Math.max(min, value));
  const percent = max > min ? ((clamped - min) / (max - min)) * 100 : 0;

  return (
    <div className={['flex flex-col gap-1.5 w-full', className].filter(Boolean).join(' ')}>
      {(label || valueLabel !== undefined || icon) && (
        <div className="flex items-center justify-between gap-2 text-[12.5px]">
          <label
            htmlFor={id}
            className="inline-flex items-center gap-1.5 font-medium text-[var(--text-secondary)]"
          >
            {icon && <span className="inline-flex text-[var(--text-tertiary)]">{icon}</span>}
            {label}
          </label>
          <span className="tabular-nums text-[12px] font-medium text-[var(--text-primary)]">
            {valueLabel !== undefined ? valueLabel : clamped}
          </span>
        </div>
      )}
      <input
        id={id}
        type="range"
        min={min}
        max={max}
        step={step}
        value={clamped}
        disabled={disabled}
        onChange={(ev) => onChange(Number(ev.target.value))}
        onPointerUp={(ev) => onCommit?.(Number((ev.target as HTMLInputElement).value))}
        onPointerCancel={(ev) => onCommit?.(Number((ev.target as HTMLInputElement).value))}
        onKeyUp={(ev) => {
          if (
            ev.key === 'ArrowLeft' ||
            ev.key === 'ArrowRight' ||
            ev.key === 'ArrowUp' ||
            ev.key === 'ArrowDown' ||
            ev.key === 'Home' ||
            ev.key === 'End' ||
            ev.key === 'PageUp' ||
            ev.key === 'PageDown'
          ) {
            onCommit?.(Number((ev.target as HTMLInputElement).value));
          }
        }}
        className="dk-range"
        style={{
          background: `linear-gradient(to right, var(--accent) 0%, var(--accent) ${percent}%, var(--bg-control) ${percent}%, var(--bg-control) 100%)`,
        }}
      />
    </div>
  );
}
