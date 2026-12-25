import { AlertTriangle, Trash2 } from 'lucide-react';
import type React from 'react';
import type { SelectOption } from '../../components/ui';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  SegmentedControl,
  Select,
  Switch,
} from '../../components/ui';
import type {
  HotkeyBinding,
  HotkeyStatus,
  HotkeyStatusState,
  HotkeysResponse,
} from '../../types/api';
import { HotkeyRecorderControl } from './HotkeyRecorderControl';
import { getScopeMode, type ScopeMode, statusBadgeTone } from './useHotkeysState';

export interface HotkeyBindingCardProps {
  binding: HotkeyBinding;
  status: HotkeyStatus | undefined;
  supported: boolean;
  groups: HotkeysResponse['groups'];
  displays: HotkeysResponse['displays'];
  targetOptions: SelectOption[];
  groupOptions: SelectOption[];
  scopeMode: ScopeMode;
  isRecording: boolean;
  recordHint: string;
  onEnterRecording: (id: string) => void;
  onExitRecording: () => void;
  onRecorderKeyDown: (ev: React.KeyboardEvent<HTMLButtonElement>, bindingId: string) => void;
  onUpdateBinding: (id: string, updater: (binding: HotkeyBinding) => HotkeyBinding) => void;
  onScopeChange: (bindingId: string, scope: ScopeMode) => void;
  onToggleDisplay: (bindingId: string, displayId: string) => void;
  onRequestDelete: (binding: HotkeyBinding) => void;
  t: (k: string, fb?: string) => string;
}

export function HotkeyBindingCard({
  binding,
  status,
  supported,
  groups,
  displays,
  targetOptions,
  groupOptions,
  scopeMode,
  isRecording,
  recordHint,
  onEnterRecording,
  onExitRecording,
  onRecorderKeyDown,
  onUpdateBinding,
  onScopeChange,
  onToggleDisplay,
  onRequestDelete,
  t,
}: HotkeyBindingCardProps) {
  const effectiveState: HotkeyStatusState = !binding.enabled
    ? 'disabled'
    : (status?.state ?? (supported ? 'active' : 'unsupported'));
  const scope = scopeMode ?? getScopeMode(binding.action);

  return (
    <Card data-hotkey-id={binding.id}>
      <CardHeader
        title={
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-[13px]">{binding.id}</span>
            <Badge tone={statusBadgeTone(effectiveState)} dot size="sm">
              {t(`hotkeys.status.${effectiveState}`, effectiveState)}
            </Badge>
          </div>
        }
        action={
          <div className="flex items-center gap-2">
            <Switch
              size="sm"
              checked={binding.enabled}
              aria-label={`${t('common.enabled', 'Enabled')} ${binding.id}`}
              onChange={(enabled) => onUpdateBinding(binding.id, (b) => ({ ...b, enabled }))}
            />
            <Button
              size="sm"
              variant="ghost"
              aria-label={`${t('common.delete', 'Delete')} ${binding.id}`}
              icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
              onClick={() => onRequestDelete(binding)}
            />
          </div>
        }
      />

      {/* 冲突或受限原因提示 */}
      {status?.reason && (effectiveState === 'conflict' || effectiveState === 'unsupported') && (
        <div
          role="alert"
          className={[
            'mb-3 flex items-center gap-2 rounded-[var(--radius-sm)] border px-3 py-2 text-[12px]',
            effectiveState === 'conflict'
              ? 'border-[var(--danger-border)] bg-[var(--danger-soft)] text-[var(--danger)]'
              : 'border-[var(--warning-border)] bg-[var(--warning-soft)] text-[var(--warning)]',
          ].join(' ')}
        >
          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
          <span>{status.reason}</span>
        </div>
      )}

      <div className="grid grid-cols-1 md:grid-cols-3 gap-3.5 items-start">
        {/* 快捷键聚焦录制控件 */}
        <HotkeyRecorderControl
          bindingId={binding.id}
          accelerator={binding.accelerator}
          isRecording={isRecording}
          recordHint={recordHint}
          onToggleRecord={() => {
            if (isRecording) {
              onExitRecording();
            } else {
              onEnterRecording(binding.id);
            }
          }}
          onKeyDown={(ev) => onRecorderKeyDown(ev, binding.id)}
          onBlur={() => {
            if (isRecording) {
              onExitRecording();
            }
          }}
          onClear={() => onUpdateBinding(binding.id, (b) => ({ ...b, accelerator: '' }))}
          t={t}
        />

        {/* 目标主机选择器 */}
        <Select
          id={`hotkey-target-${binding.id}`}
          label={t('hotkeys.target', 'Target Host')}
          options={targetOptions}
          value={binding.action.target_id}
          placeholder={t('rules.choose_target', 'Select target…')}
          onChange={(targetId) =>
            onUpdateBinding(binding.id, (b) => ({
              ...b,
              action: { ...b.action, target_id: targetId },
            }))
          }
        />

        {/* 切换范围 */}
        <div className="space-y-2">
          <div className="block text-[12px] font-medium text-[var(--text-secondary)]">
            {t('hotkeys.scope', 'Scope')}
          </div>
          <SegmentedControl<ScopeMode>
            size="sm"
            fullWidth
            ariaLabel={`${t('hotkeys.scope', 'Scope')} ${binding.id}`}
            value={scope}
            onChange={(nextScope) => onScopeChange(binding.id, nextScope)}
            options={[
              { value: 'all', label: t('common.all', 'All') },
              {
                value: 'group',
                label: t('hotkeys.scope_group', 'Group'),
                disabled: (groups?.length ?? 0) === 0,
              },
              {
                value: 'displays',
                label: t('hotkeys.scope_displays', 'Displays'),
                disabled: (displays?.length ?? 0) === 0,
              },
            ]}
          />

          {scope === 'group' && (
            <div>
              {/* Select 原语未暴露 aria-label prop，通过关联 sr-only label 为 combobox 补齐可访问名称 */}
              <label htmlFor={`hotkey-group-${binding.id}`} className="sr-only">
                {`${t('hotkeys.scope_group', 'Display group')} ${binding.id}`}
              </label>
              <Select
                id={`hotkey-group-${binding.id}`}
                options={groupOptions}
                value={binding.action.group_id ?? ''}
                placeholder={t('rules.choose_group', 'Select group…')}
                onChange={(groupId) =>
                  onUpdateBinding(binding.id, (b) => ({
                    ...b,
                    action: { target_id: b.action.target_id, group_id: groupId },
                  }))
                }
              />
            </div>
          )}

          {scope === 'displays' && (
            <div className="space-y-1.5">
              <div className="flex flex-wrap gap-1.5">
                {(displays ?? []).map((disp) => {
                  const active = (binding.action.display_ids ?? []).includes(disp.id);
                  return (
                    <button
                      key={disp.id}
                      type="button"
                      aria-pressed={active}
                      onClick={() => onToggleDisplay(binding.id, disp.id)}
                      className={[
                        'px-2 py-0.5 rounded-[var(--radius-pill)] text-[11.5px] font-medium border transition-colors cursor-pointer',
                        active
                          ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                          : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)]',
                      ].join(' ')}
                    >
                      {disp.name || disp.id}
                    </button>
                  );
                })}
              </div>
              {(binding.action.display_ids?.length ?? 0) === 0 && (
                <p className="text-[11.5px] text-[var(--danger)]">
                  {t(
                    'hotkeys.error.displays_empty_hint',
                    'Select at least one display before saving.',
                  )}
                </p>
              )}
            </div>
          )}
        </div>
      </div>
    </Card>
  );
}
