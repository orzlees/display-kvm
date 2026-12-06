import { Layers, Monitor, Play, Plus, Trash2 } from 'lucide-react';
import type { SelectOption } from '../../components/ui';
import { Badge, Button, Card, CardHeader, EmptyState, Select } from '../../components/ui';
import type { DisplayID, TargetID, TargetsStateResponse } from '../../types/api';
import type { DraftTarget, PendingConfirmAction } from './useTargetsState';

export interface TargetsMatrixCardProps {
  displays: TargetsStateResponse['displays'];
  presence: TargetsStateResponse['presence'];
  preview: TargetsStateResponse['preview'];
  draftTargets: DraftTarget[];
  newTargetName: string;
  schemeOptions: SelectOption[];
  dirty: boolean;
  saving: boolean;
  startingPreviewId: TargetID | null;
  onNewTargetNameChange: (val: string) => void;
  onAddTarget: () => void;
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
  preview,
  draftTargets,
  newTargetName,
  schemeOptions,
  dirty,
  saving,
  startingPreviewId,
  onNewTargetNameChange,
  onAddTarget,
  onUpdateTargetName,
  onTargetInputChange,
  onStartPreview,
  onRequestDeleteTarget,
  onNavigateDisplays,
  t,
}: TargetsMatrixCardProps) {
  return (
    <Card padding="md" className="space-y-4">
      <CardHeader
        className="mb-0"
        title={
          <span className="inline-flex items-center gap-2">
            <Monitor className="h-4 w-4 text-[var(--text-tertiary)]" aria-hidden="true" />
            <span>{t('targets.ui.matrix_title', '电脑目标与输入口映射')}</span>
            <Badge tone="neutral" size="sm">
              {draftTargets.length}
            </Badge>
          </span>
        }
        tooltip={t(
          'targets.matrix_guide',
          '每一行代表一台电脑，选择切换到该电脑时每块显示器要切换到的输入口；留空表示不改动该屏',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
      />

      {/* 内联快捷添加电脑目标 */}
      <div className="flex flex-wrap items-center gap-2" data-testid="quick-add-target">
        <input
          type="text"
          aria-label={t('targets.new_target_input', '新电脑名称')}
          className="dk-input max-w-[280px]"
          placeholder={t(
            'targets.new_target_placeholder',
            '输入电脑名称，如：MacBook / Windows PC',
          )}
          value={newTargetName}
          onChange={(ev) => onNewTargetNameChange(ev.target.value)}
          onKeyDown={(ev) => {
            if (ev.key === 'Enter') {
              ev.preventDefault();
              onAddTarget();
            }
          }}
        />
        <Button
          variant="secondary"
          size="sm"
          disabled={saving}
          icon={<Plus className="h-3.5 w-3.5" />}
          onClick={onAddTarget}
        >
          {t('targets.ui.add_target', '添加电脑目标')}
        </Button>
      </div>

      {displays.length === 0 ? (
        <EmptyState
          compact
          icon={<Monitor className="h-5 w-5" />}
          title={t('targets.displays_empty', '尚未绑定任何显示器')}
          description={t(
            'targets.displays_empty_hint',
            '请先前往「显示器」页一键纳管物理显示器，再回到这里设置每台电脑对应的输入口。',
          )}
          action={
            <Button variant="primary" size="sm" onClick={onNavigateDisplays}>
              {t('workbench.go_displays', '前往绑定显示器')}
            </Button>
          }
        />
      ) : draftTargets.length === 0 ? (
        <EmptyState
          compact
          icon={<Layers className="h-5 w-5" />}
          title={t('targets.targets_empty', '尚未添加电脑目标')}
          description={t(
            'targets.target_description',
            '在上方输入电脑名称（如 MacBook 或台式机）并点击「添加电脑目标」，然后为每块显示器选择输入口。',
          )}
        />
      ) : (
        <div className="space-y-3" data-testid="targets-matrix">
          {draftTargets.map((target, targetIdx) => {
            const mappedCount = target.inputs.length;
            const canPreview =
              !dirty &&
              Boolean(target.id) &&
              mappedCount > 0 &&
              !preview.active &&
              !preview.pending;

            return (
              <div
                key={target._localKey}
                data-target-row={target.id || target._localKey}
                className="rounded-[var(--radius-md)] border border-[var(--border-default)] bg-[var(--bg-surface-subtle)] p-3.5 space-y-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-2.5">
                  <div className="flex items-center gap-2 flex-1 min-w-[200px]">
                    <input
                      type="text"
                      aria-label={`${t('targets.target_name', 'Target Name')} ${target.id || target._localKey}`}
                      className="dk-input max-w-[280px]"
                      value={target.name}
                      onChange={(ev) => onUpdateTargetName(targetIdx, ev.target.value)}
                    />
                    <Badge tone={mappedCount > 0 ? 'accent' : 'neutral'} size="sm">
                      {t('targets.mapped_count', { count: mappedCount }, `${mappedCount} 台已映射`)}
                    </Badge>
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    {target.id && (
                      <Button
                        variant="secondary"
                        size="sm"
                        loading={startingPreviewId === target.id}
                        disabled={!canPreview}
                        title={
                          dirty
                            ? t('targets.ui.preview_save_first', '请先保存生效后再发起预览')
                            : undefined
                        }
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

                {/* 逐屏输入口下拉选择矩阵（始终包含内置常用接口快速预设） */}
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                  {displays.map((disp) => {
                    const mapping = target.inputs.find((i) => i.display_id === disp.id);
                    const currentSchemeId = mapping?.scheme_id ?? '';
                    const pres = presence[disp.id];
                    const isOnline = pres?.available ?? false;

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
                            aria-label={isOnline ? 'online' : 'offline'}
                            className={[
                              'h-2 w-2 rounded-full shrink-0',
                              isOnline
                                ? 'bg-[var(--success-dot)]'
                                : pres?.stale
                                  ? 'bg-[var(--warning-dot)]'
                                  : 'bg-[var(--text-tertiary)]',
                            ].join(' ')}
                          />
                        </div>
                        <Select
                          id={selectId}
                          value={currentSchemeId}
                          disabled={saving}
                          placeholder={t('targets.ui.unmapped_full', '未映射（不切换）')}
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
