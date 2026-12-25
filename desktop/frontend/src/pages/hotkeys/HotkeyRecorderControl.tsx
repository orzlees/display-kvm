import { X } from 'lucide-react';
import type React from 'react';
import { useEffect, useRef } from 'react';
import { Button } from '../../components/ui';
import { splitAcceleratorParts } from '../ops/hotkeyFormat';

export interface HotkeyRecorderControlProps {
  bindingId: string;
  accelerator: string;
  isRecording: boolean;
  recordHint: string;
  onToggleRecord: () => void;
  onKeyDown: (ev: React.KeyboardEvent<HTMLButtonElement>) => void;
  onBlur: () => void;
  onClear: () => void;
  t: (k: string, fb?: string) => string;
}

export function HotkeyRecorderControl({
  bindingId,
  accelerator,
  isRecording,
  recordHint,
  onToggleRecord,
  onKeyDown,
  onBlur,
  onClear,
  t,
}: HotkeyRecorderControlProps) {
  const buttonRef = useRef<HTMLButtonElement>(null);
  const parts = splitAcceleratorParts(accelerator);

  // 进入录制态时程序化聚焦按钮，确保点击或快捷键切换后按键能直接被控件捕获
  useEffect(() => {
    if (isRecording) {
      buttonRef.current?.focus();
    }
  }, [isRecording]);

  return (
    <div>
      <div className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
        {t('hotkeys.accelerator', 'Shortcut')}
      </div>
      <div className="flex items-center gap-1.5">
        <button
          ref={buttonRef}
          type="button"
          data-recorder-id={bindingId}
          data-hotkey-recording={isRecording ? 'true' : undefined}
          aria-label={
            isRecording
              ? t('hotkeys.recording', 'Press shortcut… (Esc to cancel)')
              : `${t('hotkeys.record', 'Record shortcut')} ${bindingId}`
          }
          onClick={onToggleRecord}
          onKeyDown={onKeyDown}
          onBlur={onBlur}
          className={[
            'flex-1 min-h-[34px] px-3 py-1.5 rounded-[var(--radius-sm)] border text-left',
            'flex items-center justify-between gap-2 text-[12.5px] cursor-pointer transition-all',
            isRecording
              ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)] ring-3 ring-[var(--accent-soft)]'
              : 'border-[var(--border-default)] bg-[var(--bg-surface-subtle)] hover:border-[var(--border-strong)] text-[var(--text-primary)]',
          ].join(' ')}
        >
          {isRecording ? (
            <span className="font-medium truncate">
              {t('hotkeys.recording', 'Press shortcut… (Esc to cancel)')}
            </span>
          ) : parts.length > 0 ? (
            <span className="flex flex-wrap items-center gap-1">
              {parts.map((part) => (
                <kbd
                  key={part}
                  className="px-1.5 py-0.5 rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] font-mono text-[11.5px] font-medium text-[var(--text-primary)] shadow-[var(--shadow-xs)]"
                >
                  {part}
                </kbd>
              ))}
            </span>
          ) : (
            <span className="text-[var(--text-tertiary)]">
              {t('hotkeys.record', 'Click to record shortcut')}
            </span>
          )}
        </button>

        {accelerator && (
          <Button
            size="sm"
            variant="ghost"
            aria-label={`${t('hotkeys.clear', 'Clear')} ${bindingId}`}
            icon={<X className="h-3.5 w-3.5" />}
            onClick={onClear}
          />
        )}
      </div>
      {isRecording && recordHint && (
        <p className="mt-1 text-[11.5px] text-[var(--danger)]">{recordHint}</p>
      )}
    </div>
  );
}
