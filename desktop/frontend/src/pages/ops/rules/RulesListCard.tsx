import { ArrowRight, Edit3, Plus, Trash2, Zap } from 'lucide-react';
import { Badge, Button, Card, CardHeader, EmptyState, Switch } from '../../../components/ui';
import type { AutomationRule, RuleCondition, RulesStateResponse } from '../../../types/api';
import { formatOptionName, summarizeSwitchScope } from '../formatters';
import type { TranslateFn } from './formModel';

export interface RulesListCardProps {
  state: RulesStateResponse;
  busy: boolean;
  summarizeTrigger: (when: RuleCondition) => string;
  onCreateNew: () => void;
  onToggleRule: (rule: AutomationRule, enabled: boolean) => void;
  onEditRule: (rule: AutomationRule) => void;
  onRequestDelete: (rule: AutomationRule) => void;
  onGoToTargets?: () => void;
  t: TranslateFn;
}

export function RulesListCard({
  state,
  busy,
  summarizeTrigger,
  onCreateNew,
  onToggleRule,
  onEditRule,
  onRequestDelete,
  onGoToTargets,
  t,
}: RulesListCardProps) {
  return (
    <Card>
      <CardHeader
        title={t('rules.library', 'Automation Rules')}
        description={t(
          'rules.description',
          'Switch inputs automatically when matching events or USB states occur.',
        )}
        action={
          <Button
            variant="primary"
            size="sm"
            disabled={!state.writable || busy}
            icon={<Plus className="h-3.5 w-3.5" aria-hidden="true" />}
            onClick={onCreateNew}
          >
            {t('rules.new', 'New rule')}
          </Button>
        }
      />

      {state.targets.length === 0 && (
        <div
          data-testid="rules-list-empty-targets-hint"
          className="mb-3 flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3 py-2 text-[12px] text-[var(--text-primary)]"
        >
          <span>
            {t(
              'automation.empty_targets_hint',
              'No switch targets are configured yet. Create a target before enabling rules or schedules.',
            )}
          </span>
          {onGoToTargets && (
            <Button
              size="sm"
              variant="secondary"
              icon={<ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />}
              onClick={onGoToTargets}
            >
              {t('automation.go_to_targets', 'Go to Targets')}
            </Button>
          )}
        </div>
      )}

      {state.rules.length === 0 ? (
        <EmptyState
          compact
          icon={<Zap className="h-5 w-5" aria-hidden="true" />}
          title={t('automation.empty_rules', 'No automation rules yet')}
          description={t('rules.empty_hint', 'Start a rule with an event and a target.')}
        />
      ) : (
        <div className="space-y-2.5">
          {state.rules.map((rule) => {
            const isStateRule = rule.when.usb_present !== undefined;
            const targetLabel = formatOptionName(rule.action.target_id, state.targets);
            const scopeLabel = summarizeSwitchScope(
              rule.action,
              state.groups,
              state.displays,
              t('rules.all_displays', 'All displays in target'),
            );
            return (
              <div
                key={rule.id}
                data-rule-id={rule.id}
                className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-3"
              >
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="min-w-0 break-all text-[13.5px] font-semibold text-[var(--text-primary)]">
                      {rule.id}
                    </span>
                    <Badge tone={isStateRule ? 'accent' : 'neutral'} size="sm">
                      {isStateRule
                        ? t('automation.mode.usb_state', 'USB Presence State')
                        : t('automation.mode.event', 'Instant Event')}
                    </Badge>
                    <Badge tone={rule.enabled ? 'success' : 'neutral'} dot size="sm">
                      {rule.enabled
                        ? t('common.enabled', 'Enabled')
                        : t('common.disabled', 'Disabled')}
                    </Badge>
                  </div>
                  <div className="min-w-0 break-words text-[12.5px] text-[var(--text-secondary)]">
                    <span>{summarizeTrigger(rule.when)}</span>
                    <span className="mx-1.5 text-[var(--text-tertiary)]">→</span>
                    <span className="font-medium text-[var(--text-primary)]">{targetLabel}</span>
                    <span className="mx-1 text-[var(--text-tertiary)]">·</span>
                    <span>{scopeLabel}</span>
                  </div>
                  {(rule.priority !== undefined ||
                    rule.debounce_ms !== undefined ||
                    rule.cooldown_ms !== undefined) && (
                    <div className="flex flex-wrap items-center gap-2 text-[11.5px] text-[var(--text-tertiary)] tabular-nums">
                      {rule.priority !== undefined && (
                        <span>
                          {t('rules.priority', 'Priority')}: {rule.priority}
                        </span>
                      )}
                      {rule.debounce_ms !== undefined && (
                        <span>
                          {t('rules.debounce', 'Debounce')}: {rule.debounce_ms}ms
                        </span>
                      )}
                      {rule.cooldown_ms !== undefined && (
                        <span>
                          {t('rules.cooldown', 'Cooldown')}: {rule.cooldown_ms}ms
                        </span>
                      )}
                    </div>
                  )}
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  <Switch
                    size="sm"
                    checked={rule.enabled}
                    disabled={!state.writable || busy}
                    aria-label={t('rules.toggle_aria', { id: rule.id }, `Toggle rule ${rule.id}`)}
                    onChange={(next) => onToggleRule(rule, next)}
                  />
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={!state.writable || busy}
                    icon={<Edit3 className="h-3.5 w-3.5" aria-hidden="true" />}
                    onClick={() => onEditRule(rule)}
                  >
                    {t('common.edit', 'Edit')}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={!state.writable || busy}
                    aria-label={`${t('common.delete', 'Delete')} ${rule.id}`}
                    icon={
                      <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" aria-hidden="true" />
                    }
                    onClick={() => onRequestDelete(rule)}
                  />
                </div>
              </div>
            );
          })}
        </div>
      )}
    </Card>
  );
}
