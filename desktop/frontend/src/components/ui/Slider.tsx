import type React from 'react';
import { useEffect, useId, useRef } from 'react';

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
  // 仅记录自上次提交以来是否发生过真实值变化，防止 Tab 空失焦或禁用态误触发硬件写操作。
  const dirtySinceCommitRef = useRef(false);
  // 同步追踪最新输入值，避免同帧 onChange 后立即 onBlur 时读到渲染期旧 clamped 值。
  const latestValueRef = useRef(clamped);

  useEffect(() => {
    if (disabled) {
      dirtySinceCommitRef.current = false;
    }
    if (!dirtySinceCommitRef.current) {
      latestValueRef.current = clamped;
    }
  }, [disabled, clamped]);

  const commitIfAllowed = (nextVal: number) => {
    dirtySinceCommitRef.current = false;
    latestValueRef.current = Math.min(max, Math.max(min, nextVal));
    if (!disabled) {
      onCommit?.(nextVal);
    }
  };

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
        onChange={(ev) => {
          const rawVal = Number(ev.target.value);
          dirtySinceCommitRef.current = true;
          latestValueRef.current = Math.min(max, Math.max(min, rawVal));
          onChange(rawVal);
        }}
        onPointerUp={(ev) => commitIfAllowed(Number((ev.target as HTMLInputElement).value))}
        onPointerCancel={() => {
          // 指针被系统手势或弹窗中断取消时仅复位脏标记，绝不向硬件提交半途值。
          dirtySinceCommitRef.current = false;
          latestValueRef.current = clamped;
        }}
        onBlur={() => {
          if (dirtySinceCommitRef.current && !disabled) {
            dirtySinceCommitRef.current = false;
            onCommit?.(latestValueRef.current);
          }
        }}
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
            commitIfAllowed(Number((ev.target as HTMLInputElement).value));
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
