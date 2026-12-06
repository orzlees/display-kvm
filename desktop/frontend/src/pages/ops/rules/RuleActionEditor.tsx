import type { SelectOption } from '../../../components/ui';
import { SegmentedControl, Select } from '../../../components/ui';
import type { RulesStateResponse } from '../../../types/api';
import type { RuleFormState, ScopeMode, TranslateFn } from './formModel';

export interface RuleActionEditorProps {
  form: RuleFormState;
  groupsCount: number;
  displays: RulesStateResponse['displays'];
  targetOptions: SelectOption[];
  groupOptions: SelectOption[];
  onPatchForm: (patch: Partial<RuleFormState>) => void;
  onToggleDisplay: (displayId: string) => void;
  t: TranslateFn;
}

export function RuleActionEditor({
  form,
  groupsCount,
  displays,
  targetOptions,
  groupOptions,
  onPatchForm,
  onToggleDisplay,
  t,
}: RuleActionEditorProps) {
  return (
    <>
      {/* 切换动作区 */}
      <div className="rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/60 p-3.5 space-y-3">
        <div className="text-[12.5px] font-semibold text-[var(--text-primary)]">
          {t('rules.which_action', 'Switch Action')}
        </div>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <Select
            id="rule-target-select"
            label={t('rules.target', 'Target Host')}
            options={targetOptions}
            value={form.targetId}
            placeholder={t('rules.choose_target', 'Select target…')}
            onChange={(targetId) => onPatchForm({ targetId })}
          />
          <div>
            <div className="block mb-1.5 text-[12.5px] font-medium text-[var(--text-secondary)]">
              {t('rules.scope', 'Scope')}
            </div>
            <SegmentedControl<ScopeMode>
              fullWidth
              ariaLabel={t('rules.scope', 'Scope')}
              value={form.scope}
              onChange={(scope) => onPatchForm({ scope })}
              options={[
                { value: 'all', label: t('rules.scope_target', 'All Mapped') },
                {
                  value: 'group',
                  label: t('rules.scope_group', 'Group'),
                  disabled: groupsCount === 0,
                },
                {
                  value: 'displays',
                  label: t('rules.scope_displays', 'Displays'),
                  disabled: displays.length === 0,
                },
              ]}
            />
          </div>
        </div>

        {form.scope === 'group' && (
          <Select
            id="rule-group-select"
            label={t('rules.scope_group', 'Display Group')}
            options={groupOptions}
            value={form.groupId}
            placeholder={t('rules.choose_group', 'Select group…')}
            onChange={(groupId) => onPatchForm({ groupId })}
          />
        )}

        {form.scope === 'displays' && (
          <div>
            <div className="mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
              {t('rules.displays', 'Displays')}
            </div>
            <div className="flex flex-wrap gap-2">
              {displays.map((disp) => {
                const active = form.displayIds.includes(disp.id);
                return (
                  <button
                    key={disp.id}
                    type="button"
                    onClick={() => onToggleDisplay(disp.id)}
                    aria-pressed={active}
                    className={[
                      'px-2.5 py-1 rounded-[var(--radius-pill)] text-[12px] font-medium border transition-colors cursor-pointer',
                      active
                        ? 'bg-[var(--accent-soft)] text-[var(--accent)] border-[var(--accent-border)]'
                        : 'bg-[var(--bg-surface)] text-[var(--text-secondary)] border-[var(--border-default)] hover:border-[var(--border-strong)]',
                    ].join(' ')}
                  >
                    {disp.name || disp.id}
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </div>

      {/* 优先级、防抖、冷却 */}
      <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
        <div>
          <label
            htmlFor="rule-priority"
            className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
          >
            {t('rules.priority', 'Priority')}
          </label>
          <input
            id="rule-priority"
            type="number"
            className="dk-input tabular-nums"
            placeholder="0"
            value={form.priority}
            onChange={(ev) => onPatchForm({ priority: ev.target.value })}
          />
        </div>
        <div>
          <label
            htmlFor="rule-debounce"
            className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
          >
            {t('rules.debounce', 'Debounce (ms)')}
          </label>
          <input
            id="rule-debounce"
            type="number"
            min={0}
            className="dk-input tabular-nums"
            placeholder="0"
            value={form.debounceMs}
            onChange={(ev) => onPatchForm({ debounceMs: ev.target.value })}
          />
        </div>
        <div>
          <label
            htmlFor="rule-cooldown"
            className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
          >
            {t('rules.cooldown', 'Cooldown (ms)')}
          </label>
          <input
            id="rule-cooldown"
            type="number"
            min={0}
            className="dk-input tabular-nums"
            placeholder="0"
            value={form.cooldownMs}
            onChange={(ev) => onPatchForm({ cooldownMs: ev.target.value })}
          />
        </div>
      </div>
    </>
  );
}
