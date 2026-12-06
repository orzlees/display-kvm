import type { SelectOption } from '../../../components/ui';
import { SegmentedControl, Select } from '../../../components/ui';
import type { EventKind } from '../../../types/api';
import type { RuleFormState, TranslateFn } from './formModel';

export interface RuleConditionEditorProps {
  form: RuleFormState;
  eventOptions: SelectOption[];
  showUsbInputs: boolean;
  showSessionInput: boolean;
  showNameInput: boolean;
  onPatchForm: (patch: Partial<RuleFormState>) => void;
  t: TranslateFn;
}

export function RuleConditionEditor({
  form,
  eventOptions,
  showUsbInputs,
  showSessionInput,
  showNameInput,
  onPatchForm,
  t,
}: RuleConditionEditorProps) {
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
    </div>
  );
}
