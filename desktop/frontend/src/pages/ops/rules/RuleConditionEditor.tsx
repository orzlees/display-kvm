import { AlertTriangle, Plus, Trash2 } from 'lucide-react';
import type { SelectOption } from '../../../components/ui';
import { Button, SegmentedControl, Select } from '../../../components/ui';
import type { EventKind } from '../../../types/api';
import type { RuleFormErrorField, RuleFormState, TranslateFn } from './formModel';

export interface RuleConditionEditorProps {
  form: RuleFormState;
  eventOptions: SelectOption[];
  showUsbInputs: boolean;
  showSessionInput: boolean;
  showNameInput: boolean;
  errorField: RuleFormErrorField | null;
  errorId: string;
  onPatchForm: (patch: Partial<RuleFormState>) => void;
  onAddExtraAttribute: () => void;
  onUpdateExtraAttribute: (index: number, patch: { key?: string; value?: string }) => void;
  onRemoveExtraAttribute: (index: number) => void;
  t: TranslateFn;
}

export function RuleConditionEditor({
  form,
  eventOptions,
  showUsbInputs,
  showSessionInput,
  showNameInput,
  errorField,
  errorId,
  onPatchForm,
  onAddExtraAttribute,
  onUpdateExtraAttribute,
  onRemoveExtraAttribute,
  t,
}: RuleConditionEditorProps) {
  const showExtraAttributes = form.triggerMode === 'event' || form.extraAttributes.length > 0;

  return (
    <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-3.5">
      <div className="text-[12.5px] font-semibold text-[var(--text-primary)]">
        {t('rules.which_conditions', 'Match Conditions')}
      </div>

      {form.triggerMode === 'event' ? (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <Select
            id="rule-event-kind"
            label={t('rules.when', 'Event Kind')}
            options={eventOptions}
            value={form.eventKind}
            onChange={(val) => onPatchForm({ eventKind: val as EventKind })}
          />
          <div>
            <label
              htmlFor="rule-source-input"
              className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
            >
              {t('rules.source', 'Event Source')}
            </label>
            <input
              id="rule-source-input"
              type="text"
              className="dk-input"
              placeholder={t('rules.source_placeholder', 'Leave empty to match any source')}
              value={form.source}
              onChange={(ev) => onPatchForm({ source: ev.target.value })}
            />
          </div>
          {showNameInput && (
            <div>
              <label
                htmlFor="rule-name-input"
                className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
              >
                {t('rules.event_name', 'Event Name')}
              </label>
              <input
                id="rule-name-input"
                type="text"
                className="dk-input"
                placeholder={t('rules.name_placeholder', 'Optional event or schedule ID')}
                value={form.name}
                onChange={(ev) => onPatchForm({ name: ev.target.value })}
              />
            </div>
          )}
          {showSessionInput && (
            <div>
              <label
                htmlFor="rule-session-id-input"
                className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]"
              >
                {t('automation.session_id', 'Session ID')}
              </label>
              <input
                id="rule-session-id-input"
                type="text"
                className="dk-input"
                placeholder={t('automation.session_placeholder', 'e.g. session-1')}
                value={form.sessionId}
                onChange={(ev) => onPatchForm({ sessionId: ev.target.value })}
              />
            </div>
          )}
        </div>
      ) : (
        <div>
          <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
            {t('automation.usb_state_condition', 'Desired USB Presence')}
          </div>
          <SegmentedControl<'present' | 'absent'>
            ariaLabel={t('automation.usb_state_condition', 'Desired USB Presence')}
            value={form.usbPresent}
            onChange={(usbPresent) => onPatchForm({ usbPresent })}
            options={[
              {
                value: 'present',
                label: t('automation.usb_present', 'USB Device Present'),
              },
              { value: 'absent', label: t('automation.usb_absent', 'USB Device Absent') },
            ]}
          />
        </div>
      )}

      {showUsbInputs && (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
          <div>
            <label
              htmlFor="rule-usb-vid"
              className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
            >
              {t('automation.usb_vendor_id', 'Vendor ID (VID)')}
            </label>
            <input
              id="rule-usb-vid"
              type="text"
              className="dk-input font-mono"
              placeholder="0x1234"
              aria-invalid={errorField === 'vid' || undefined}
              aria-describedby={errorField === 'vid' ? errorId : undefined}
              value={form.vid}
              onChange={(ev) => onPatchForm({ vid: ev.target.value })}
            />
          </div>
          <div>
            <label
              htmlFor="rule-usb-pid"
              className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
            >
              {t('automation.usb_product_id', 'Product ID (PID)')}
            </label>
            <input
              id="rule-usb-pid"
              type="text"
              className="dk-input font-mono"
              placeholder="0x5678"
              aria-invalid={errorField === 'pid' || undefined}
              aria-describedby={errorField === 'pid' ? errorId : undefined}
              value={form.pid}
              onChange={(ev) => onPatchForm({ pid: ev.target.value })}
            />
          </div>
          <div>
            <label
              htmlFor="rule-usb-serial"
              className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
            >
              {t('automation.usb_serial', 'Serial')}
            </label>
            <input
              id="rule-usb-serial"
              type="text"
              className="dk-input font-mono"
              placeholder={t('rules.usb_serial_placeholder', 'Optional')}
              value={form.serial}
              onChange={(ev) => onPatchForm({ serial: ev.target.value })}
            />
          </div>
          <div>
            <label
              htmlFor="rule-usb-path"
              className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
            >
              {t('automation.usb_path', 'USB Path')}
            </label>
            <input
              id="rule-usb-path"
              type="text"
              className="dk-input font-mono"
              placeholder={t('rules.usb_path_placeholder', 'Optional')}
              value={form.path}
              onChange={(ev) => onPatchForm({ path: ev.target.value })}
            />
          </div>
        </div>
      )}

      {showExtraAttributes && (
        <div className="space-y-2 border-t border-[var(--border-subtle)] pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[12px] font-medium text-[var(--text-secondary)]">
              {t('rules.extra_attributes_label', 'Extra Attributes')} (
              {t('common.optional', 'Optional')})
            </span>
            {form.triggerMode === 'event' && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                icon={<Plus className="h-3.5 w-3.5" aria-hidden="true" />}
                onClick={onAddExtraAttribute}
              >
                {t('common.add', 'Add')}
              </Button>
            )}
          </div>

          {form.triggerMode === 'usb_state' && form.extraAttributes.length > 0 && (
            <div
              role="status"
              data-testid="rules-extra-attrs-usb-warning"
              className="flex items-start gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--text-primary)]"
            >
              <AlertTriangle
                className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--warning)]"
                aria-hidden="true"
              />
              <span>
                {t(
                  'rules.extra_attributes_usb_warning',
                  'Additional attributes are not used in USB presence state mode and will be omitted on save.',
                )}
              </span>
            </div>
          )}

          {form.extraAttributes.map((row, idx) => (
            <div key={row.id ?? `extra-attr-${idx}`} className="flex items-center gap-2">
              <input
                type="text"
                data-rule-extra-attr-input={idx === 0 ? 'first' : undefined}
                className="dk-input min-w-0"
                placeholder={t('automation.attr_key', 'Key')}
                aria-label={t(
                  'simulator.attr_key_aria',
                  { index: idx + 1 },
                  `Attribute key ${idx + 1}`,
                )}
                aria-invalid={errorField === 'extraAttributes' || undefined}
                aria-describedby={errorField === 'extraAttributes' ? errorId : undefined}
                value={row.key}
                onChange={(ev) => onUpdateExtraAttribute(idx, { key: ev.target.value })}
              />
              <input
                type="text"
                className="dk-input min-w-0"
                placeholder={t('automation.attr_value', 'Value')}
                aria-label={t(
                  'simulator.attr_value_aria',
                  { index: idx + 1 },
                  `Attribute value ${idx + 1}`,
                )}
                aria-invalid={errorField === 'extraAttributes' || undefined}
                aria-describedby={errorField === 'extraAttributes' ? errorId : undefined}
                value={row.value}
                onChange={(ev) => onUpdateExtraAttribute(idx, { value: ev.target.value })}
              />
              <Button
                type="button"
                size="sm"
                variant="ghost"
                aria-label={t('common.remove', 'Remove')}
                icon={<Trash2 className="h-3.5 w-3.5" aria-hidden="true" />}
                onClick={() => onRemoveExtraAttribute(idx)}
              />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
