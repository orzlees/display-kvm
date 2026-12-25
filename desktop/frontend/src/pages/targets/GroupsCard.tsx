import { Check, Layers, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Card, CardHeader } from '../../components/ui';
import type { DisplayID, TargetsStateResponse } from '../../types/api';
import {
  type DraftGroup,
  MAX_TARGET_NAME_LENGTH,
  type PendingConfirmAction,
  resolvePresenceDisplay,
} from './useTargetsState';

export interface GroupsCardProps {
  displays: TargetsStateResponse['displays'];
  presence: TargetsStateResponse['presence'];
  draftGroups: DraftGroup[];
  saving: boolean;
  onAddGroup: (rawName: string) => void;
  onUpdateGroupName: (index: number, nextName: string) => void;
  onToggleGroupMember: (groupIndex: number, displayId: DisplayID) => void;
  onRequestDeleteGroup: (action: PendingConfirmAction) => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function GroupsCard({
  displays,
  presence,
  draftGroups,
  saving,
  onAddGroup,
  onUpdateGroupName,
  onToggleGroupMember,
  onRequestDeleteGroup,
  t,
}: GroupsCardProps) {
  // 新建屏组名称草稿下沉至卡片局部 state，避免每次按键驱动根 Hook 与全页重渲染
  const [newGroupName, setNewGroupName] = useState('');

  const submitAddGroup = () => {
    onAddGroup(newGroupName);
    setNewGroupName('');
  };

  return (
    <Card padding="md" className="space-y-4">
      <CardHeader
        className="mb-0"
        title={
          <span className="inline-flex items-center gap-2">
            <Layers className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
            <span>{t('targets.ui.groups', '屏组（可选）')}</span>
            <Badge tone="neutral" size="sm">
              {draftGroups.length}
            </Badge>
          </span>
        }
        tooltip={t(
          'targets.group_optional_guide',
          '有多块显示器需要一键同步切换时使用；单屏可忽略',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        action={
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              maxLength={MAX_TARGET_NAME_LENGTH}
              aria-label={t('targets.new_group_input', '新屏组名称')}
              className="dk-input w-full sm:w-[180px]"
              placeholder={t('targets.new_group_placeholder', '屏组名，如：双屏桌面')}
              value={newGroupName}
              onChange={(ev) => setNewGroupName(ev.target.value)}
              onKeyDown={(ev) => {
                if (ev.key === 'Enter') {
                  ev.preventDefault();
                  submitAddGroup();
                }
              }}
            />
            <Button
              variant="secondary"
              size="sm"
              disabled={saving}
              icon={<Plus className="h-3.5 w-3.5" />}
              onClick={submitAddGroup}
            >
              {t('targets.ui.add_group', '新建屏组')}
            </Button>
          </div>
        }
      />

      {draftGroups.length > 0 && (
        <div className="space-y-3">
          {draftGroups.map((group, groupIdx) => (
            <div
              key={group._localKey}
              data-group-card={group.id || group._localKey}
              className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
            >
              <div className="flex flex-wrap items-center justify-between gap-2.5">
                <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[200px]">
                  <input
                    type="text"
                    maxLength={MAX_TARGET_NAME_LENGTH}
                    aria-label={`${t('targets.group_name', 'Group Name')} ${group.id || group._localKey}`}
                    className="dk-input w-full sm:w-auto sm:max-w-[280px]"
                    value={group.name}
                    onChange={(ev) => onUpdateGroupName(groupIdx, ev.target.value)}
                  />
                  <Badge tone="neutral" size="sm">
                    {t(
                      'targets.group_count',
                      { count: group.display_ids.length },
                      `${group.display_ids.length} 台显示器`,
                    )}
                  </Badge>
                </div>

                <Button
                  variant="ghost"
                  size="sm"
                  disabled={saving}
                  aria-label={`${t('targets.remove_group', 'Remove Group')} ${group.name}`}
                  icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                  onClick={() =>
                    onRequestDeleteGroup({
                      kind: 'delete-group',
                      groupIndex: groupIdx,
                      group,
                    })
                  }
                />
              </div>

              {/* 多选显示器成员胶囊 */}
              <div className="flex flex-wrap items-center gap-2">
                {displays.length === 0 ? (
                  <span className="text-[12px] text-[var(--text-tertiary)]">
                    {t('targets.displays_empty', '尚未配置显示器')}
                  </span>
                ) : (
                  displays.map((disp) => {
                    const included = group.display_ids.includes(disp.id);
                    const presInfo = resolvePresenceDisplay(presence[disp.id], t);
                    return (
                      <button
                        key={disp.id}
                        type="button"
                        aria-pressed={included}
                        disabled={saving}
                        onClick={() => onToggleGroupMember(groupIdx, disp.id)}
                        className={[
                          'inline-flex items-center gap-1.5 px-3 py-1.5 rounded-[var(--radius-pill)] border text-[12px] font-medium transition-colors cursor-pointer',
                          'disabled:opacity-50 disabled:cursor-not-allowed',
                          included
                            ? 'bg-[var(--accent-soft)] border-[var(--accent)] text-[var(--accent)]'
                            : 'bg-[var(--bg-surface)] border-[var(--border-default)] text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--text-primary)]',
                        ].join(' ')}
                      >
                        {included ? (
                          <Check className="h-3 w-3 shrink-0" aria-hidden="true" />
                        ) : (
                          <span
                            role="img"
                            title={presInfo.label}
                            aria-label={presInfo.label}
                            className={[
                              'h-1.5 w-1.5 rounded-full shrink-0',
                              presInfo.dotClass,
                            ].join(' ')}
                          />
                        )}
                        <span>{disp.name}</span>
                      </button>
                    );
                  })
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </Card>
  );
}
