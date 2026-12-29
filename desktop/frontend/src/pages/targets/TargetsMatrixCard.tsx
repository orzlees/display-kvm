import { Layers, Monitor, Play, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import type { SelectOption } from '../../components/ui';
import { Badge, Button, Card, CardHeader, EmptyState, Select } from '../../components/ui';
import { isImeComposingKeyEvent } from '../../lib/keyboard';
import type { DisplayID, TargetID, TargetsStateResponse } from '../../types/api';
import {
  type DraftTarget,
  MAX_TARGET_NAME_LENGTH,
  type PendingConfirmAction,
  resolvePresenceDisplay,
} from './useTargetsState';

export interface TargetsMatrixCardProps {
  displays: TargetsStateResponse['displays'];
  presence: TargetsStateResponse['presence'];
  draftTargets: DraftTarget[];
  schemeOptions: SelectOption[];
  previewBlockedReasons: Map<string, string>;
  saving: boolean;
  startingPreviewId: TargetID | null;
  onAddTarget: (rawName: string) => void;
  onUpdateTargetName: (index: number, nextName: string) => void;
  onTargetInputChange: (targetIndex: number, displayId: DisplayID, schemeId: string) => void;
  onStartPreview: (targetId: TargetID) => void;
  onRequestDeleteTarget: (action: PendingConfirmAction) => void;
  onNavigateDisplays: () => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function TargetsMatrixCard({
  displays,
  presence,
  draftTargets,
  schemeOptions,
  previewBlockedReasons,
  saving,
  startingPreviewId,
  onAddTarget,
  onUpdateTargetName,
  onTargetInputChange,
  onStartPreview,
  onRequestDeleteTarget,
  onNavigateDisplays,
  t,
}: TargetsMatrixCardProps) {
  // 新建电脑名称草稿下沉至卡片局部 state，避免每次按键驱动根 Hook 与全页重渲染
  const [newTargetName, setNewTargetName] = useState('');

  const submitAddTarget = () => {
    onAddTarget(newTargetName);
    setNewTargetName('');
  };

  return (
    <Card padding="md" className="space-y-4">
      <CardHeader
        className="mb-0"
        title={
          <span className="inline-flex items-center gap-2">
            <Monitor className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
            <span>{t('targets.ui.matrix_title', 'Target & Display Input Matrix')}</span>
            <Badge tone="neutral" size="sm">
              {draftTargets.length}
            </Badge>
          </span>
        }
        tooltip={t(
          'targets.matrix_guide',
          "Each row represents a computer; choose each monitor's target input port or leave blank to skip it.",
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      />

      {/* 内联快捷添加电脑目标 */}
      <div className="flex flex-wrap items-center gap-2" data-testid="quick-add-target">
        <input
          type="text"
          maxLength={MAX_TARGET_NAME_LENGTH}
          aria-label={t('targets.new_target_input', 'New computer name')}
          className="dk-input w-full sm:w-auto sm:max-w-[280px]"
          placeholder={t('targets.new_target_placeholder', 'e.g. MacBook / Windows PC')}
          value={newTargetName}
          onChange={(ev) => setNewTargetName(ev.target.value)}
          onKeyDown={(ev) => {
            if (isImeComposingKeyEvent(ev)) return;
            if (ev.key === 'Enter') {
              ev.preventDefault();
              submitAddTarget();
            }
          }}
        />
        <Button
          variant="secondary"
          size="sm"
          disabled={saving}
          icon={<Plus className="h-3.5 w-3.5" />}
          onClick={submitAddTarget}
        >
          {t('targets.ui.add_target', 'Add Target')}
        </Button>
      </div>

      {displays.length === 0 ? (
        <EmptyState
          compact
          icon={<Monitor className="h-5 w-5" />}
          title={t('targets.displays_empty', 'No configured displays')}
          description={t(
            'targets.displays_empty_hint',
            'Register displays on the Devices page before configuring groups and input mappings.',
          )}
          action={
            <Button variant="primary" size="sm" onClick={onNavigateDisplays}>
              {t('workbench.go_displays', 'Configure Displays')}
            </Button>
          }
        />
      ) : draftTargets.length === 0 ? (
        <EmptyState
          compact
          icon={<Layers className="h-5 w-5" />}
          title={t('targets.targets_empty', 'No target computers yet')}
          description={t(
            'targets.target_description',
            'Choose an existing input scheme for each display. Unmapped entries are never filled automatically.',
          )}
        />
      ) : (
        <div className="space-y-3" data-testid="targets-matrix">
          {draftTargets.map((target, targetIdx) => {
            const mappedCount = target.inputs.length;
            const blockedReason = previewBlockedReasons.get(target._localKey);
            const canPreview = Boolean(target.id) && !blockedReason;

            return (
              <div
                key={target._localKey}
                data-target-row={target.id || target._localKey}
                className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-2.5">
                  <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[200px]">
                    <input
                      type="text"
                      maxLength={MAX_TARGET_NAME_LENGTH}
                      aria-label={`${t('targets.target_name', 'Target Name')} ${target.id || target._localKey}`}
                      className="dk-input w-full sm:w-auto sm:max-w-[280px]"
                      value={target.name}
                      onChange={(ev) => onUpdateTargetName(targetIdx, ev.target.value)}
                    />
                    <Badge tone={mappedCount > 0 ? 'accent' : 'neutral'} size="sm">
                      {t(
                        'targets.mapped_count',
                        { count: mappedCount },
                        `${mappedCount} mapped displays`,
                      )}
                    </Badge>
                  </div>

                  <div className="flex flex-wrap items-center gap-2 shrink-0">
                    {target.id && (
                      <Button
                        variant="secondary"
                        size="sm"
                        loading={startingPreviewId === target.id}
                        disabled={!canPreview}
                        title={blockedReason}
                        icon={<Play className="h-3.5 w-3.5" />}
                        onClick={() => onStartPreview(target.id)}
                      >
                        {t('targets.ui.preview_start', 'Preview 5s')}
                      </Button>
                    )}
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={saving}
                      aria-label={`${t('targets.remove_target', 'Remove Target')} ${target.name}`}
                      icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                      onClick={() =>
                        onRequestDeleteTarget({
                          kind: 'delete-target',
                          targetIndex: targetIdx,
                          target,
                        })
                      }
                    />
                  </div>
                </div>

                {target.id && blockedReason && (
                  <p
                    data-testid={`preview-blocked-reason-${target.id}`}
                    className="text-[11.5px] text-[var(--text-tertiary)] leading-relaxed"
                  >
                    {blockedReason}
                  </p>
                )}

                {/* 逐屏输入口下拉选择矩阵（始终包含内置常用接口快速预设） */}
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                  {displays.map((disp) => {
                    const mapping = target.inputs.find((i) => i.display_id === disp.id);
                    const currentSchemeId = mapping?.scheme_id ?? '';
                    const presInfo = resolvePresenceDisplay(presence[disp.id], t);

                    const selectId = `target-${target._localKey}-display-${disp.id}`;
                    return (
                      <div
                        key={disp.id}
                        className="rounded-[var(--radius-sm)] bg-[var(--bg-surface)] border border-[var(--border-subtle)] p-2.5 space-y-1.5"
                      >
                        <div className="flex items-center justify-between gap-2 text-[12px]">
                          <label
                            htmlFor={selectId}
                            className="font-medium text-[var(--text-primary)] truncate"
                          >
                            {disp.name}
                          </label>
                          <span
                            role="img"
                            title={presInfo.label}
                            aria-label={presInfo.label}
                            className={['h-2 w-2 rounded-full shrink-0', presInfo.dotClass].join(
                              ' ',
                            )}
                          />
                        </div>
                        <Select
                          id={selectId}
                          value={currentSchemeId}
                          disabled={saving}
                          placeholder={t('targets.ui.unmapped_full', 'Unmapped (Skip)')}
                          options={schemeOptions}
                          onChange={(val) => onTargetInputChange(targetIdx, disp.id, val)}
                        />
                      </div>
                    );
                  })}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </Card>
  );
}
