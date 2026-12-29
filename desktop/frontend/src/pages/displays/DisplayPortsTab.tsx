import { AlertTriangle, CheckCircle2, Play, Plus, Trash2 } from 'lucide-react';
import {
  Badge,
  Button,
  Card,
  CardHeader,
  InfoTooltip,
  SegmentedControl,
} from '../../components/ui';
import type { DisplayItemView, InputProtocol, InputScheme, TargetID } from '../../types/api';
import {
  BUILT_IN_PORT_PRESETS,
  formatHexByte,
  LG_INPUT_PRESETS,
  parseInputValue,
  type QuickPortPreset,
} from '../core/format';
import { type ResolvedDisplayDiag, schemeReadableTitle, type TestInputFeedback } from './helpers';

export interface DisplayPortsTabProps {
  selectedDisplay: DisplayItemView;
  inputSchemes: InputScheme[];
  schemeTargetsMap: Map<string, string[]>;
  targetNameMap: Map<TargetID, string>;
  diag: ResolvedDisplayDiag;
  platform: string;
  testingKey: string | null;
  testResult: TestInputFeedback | null;
  deletingScheme: InputScheme | null;
  savingScheme: boolean;
  portName: string;
  portProtocol: InputProtocol;
  portValue: string;
  portFormError: string;
  onPortNameChange: (val: string) => void;
  onPortValueChange: (val: string) => void;
  onProtocolChange: (next: InputProtocol) => void;
  onApplyPresetChip: (preset: QuickPortPreset) => void;
  onSaveScheme: () => void;
  onTestFormInput: () => void;
  onTestSavedScheme: (scheme: InputScheme) => void;
  onRequestDeleteScheme: (scheme: InputScheme) => void;
  t: (k: string, paramsOrFb?: Record<string, string | number> | string, fb?: string) => string;
}

export function DisplayPortsTab({
  selectedDisplay,
  inputSchemes,
  schemeTargetsMap,
  targetNameMap,
  diag,
  platform,
  testingKey,
  testResult,
  deletingScheme,
  savingScheme,
  portName,
  portProtocol,
  portValue,
  portFormError,
  onPortNameChange,
  onPortValueChange,
  onProtocolChange,
  onApplyPresetChip,
  onSaveScheme,
  onTestFormInput,
  onTestSavedScheme,
  onRequestDeleteScheme,
  t,
}: DisplayPortsTabProps) {
  const listSeparator = t('common.list_separator', ', ');
  const visibleTestResult =
    testResult && testResult.display_id === selectedDisplay.id ? testResult : null;

  return (
    <div className="space-y-4" data-testid="display-ports-tab">
      {/* 1. 已保存输入端口方案列表：一键测试切换 + 删除（带 ConfirmModal） */}
      <Card padding="md" className="space-y-3">
        <CardHeader
          className="mb-0"
          title={t('displays.saved_schemes_title', 'Configured Input Ports')}
          tooltip={t(
            'displays.saved_schemes_desc',
            'Test any port directly, then assign it to computer targets on the Targets page.',
          )}
          tooltipLabel={t('common.more_info', 'More information')}
        />

        {inputSchemes.length === 0 ? (
          <div className="rounded-[var(--radius-md)] border border-dashed border-[var(--border-default)] bg-[var(--bg-surface-subtle)] px-4 py-4 text-[12.5px] text-[var(--text-secondary)]">
            {t(
              'displays.schemes_empty',
              'No input ports configured yet. Pick a preset below to add and save.',
            )}
          </div>
        ) : (
          <div className="space-y-2" data-testid="saved-schemes-list">
            {inputSchemes.map((scheme) => {
              const usedBy = schemeTargetsMap.get(scheme.id) ?? [];
              const isTesting = testingKey === scheme.id;
              return (
                <div
                  key={scheme.id}
                  data-scheme-row={scheme.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/70 px-3.5 py-2.5"
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-[13.5px] font-semibold text-[var(--text-primary)]">
                        {schemeReadableTitle(scheme, t)}
                      </span>
                      <code className="text-[11px] font-mono text-[var(--text-tertiary)]">
                        {scheme.id}
                      </code>
                      {usedBy.length > 0 && (
                        <Badge tone="accent" size="sm">
                          {usedBy.join(listSeparator)}
                        </Badge>
                      )}
                    </div>
                    <div className="text-[11.5px] text-[var(--text-tertiary)] font-mono">
                      {scheme.protocol === 'lg_input_alt'
                        ? `lg_input_alt (0x50 / 0xF4) · value=${scheme.value} (0x${scheme.value.toString(16).toUpperCase()})`
                        : `VCP ${formatHexByte(scheme.vcp_code || 0x60)} · value=${scheme.value}`}
                    </div>
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    <Button
                      variant="secondary"
                      size="sm"
                      loading={isTesting}
                      disabled={testingKey !== null}
                      icon={<Play className="h-3.5 w-3.5" />}
                      onClick={() => onTestSavedScheme(scheme)}
                    >
                      {t('displays.test_switch', 'Test Switch')}
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={deletingScheme !== null}
                      aria-label={`${t('common.delete', 'Delete')} ${scheme.id}`}
                      icon={<Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />}
                      onClick={() => onRequestDeleteScheme(scheme)}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {/* 最近一次端口测试结果条（按 display_id 隔离防切屏串屏） */}
        {visibleTestResult && (
          <div
            role="status"
            aria-live="polite"
            data-testid="test-input-result"
            className={[
              'rounded-[var(--radius-md)] border px-3.5 py-2.5 text-[12.5px] flex flex-wrap items-start justify-between gap-2',
              visibleTestResult.state === 'failed'
                ? 'border-[var(--danger-border)] bg-[var(--danger-soft)] text-[var(--danger)]'
                : visibleTestResult.state === 'confirmed'
                  ? 'border-[var(--success-border)] bg-[var(--success-soft)] text-[var(--success)]'
                  : 'border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent)]',
            ].join(' ')}
          >
            <div className="flex items-start gap-1.5 min-w-0 flex-1">
              {visibleTestResult.state === 'confirmed' ? (
                <CheckCircle2 className="h-4 w-4 shrink-0 mt-0.5" aria-hidden="true" />
              ) : visibleTestResult.state === 'failed' ? (
                <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" aria-hidden="true" />
              ) : (
                <Play className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
              )}
              <div className="space-y-0.5 min-w-0">
                <div>{visibleTestResult.message}</div>
                {visibleTestResult.detail && (
                  <div
                    data-testid="test-input-detail"
                    className="text-[11.5px] opacity-90 break-words"
                  >
                    {visibleTestResult.detail}
                  </div>
                )}
              </div>
            </div>
            {visibleTestResult.current_input_label && (
              <Badge tone="neutral" size="sm">
                {visibleTestResult.current_input_label}
              </Badge>
            )}
          </div>
        )}
      </Card>

      {/* 2. 快捷添加输入端口表单（包 <form onSubmit> 支持 Enter 提交，0 勾选框，0 提交弹窗） */}
      <Card padding="md" className="space-y-4" data-testid="add-port-form">
        <form
          className="space-y-4"
          onSubmit={(ev) => {
            ev.preventDefault();
            onSaveScheme();
          }}
        >
          <CardHeader
            className="mb-0"
            title={t('displays.add_port_title', 'Add Input Port')}
            tooltip={t(
              'displays.add_port_desc',
              'Pick a common port preset to fill parameters, then test or save immediately.',
            )}
            tooltipLabel={t('common.more_info', 'More information')}
          />

          {/* 协议选择与只读特性码 / 平台支持说明 */}
          <div className="space-y-2.5 rounded-[var(--radius-md)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-[12px] font-medium text-[var(--text-secondary)]">
                {t('displays.protocol', 'Protocol')}
              </div>
              <SegmentedControl<InputProtocol>
                ariaLabel={t('displays.protocol', 'Protocol')}
                value={portProtocol}
                onChange={onProtocolChange}
                options={[
                  { value: 'vcp', label: t('devices.protocol_vcp', 'Standard DDC/CI') },
                  {
                    value: 'lg_input_alt',
                    label: t('devices.protocol_lg', 'LG alternative input protocol'),
                  },
                ]}
              />
            </div>

            <div
              data-testid="protocol-guidance"
              className="space-y-1.5 text-[12px] text-[var(--text-secondary)]"
            >
              {portProtocol === 'vcp' ? (
                <div className="flex items-center gap-1.5">
                  <span>{t('displays.protocol_vcp_short', 'Fixed VCP code: VCP 0x60')}</span>
                  <InfoTooltip
                    label={t('common.more_info', 'More information')}
                    content={t(
                      'displays.protocol_vcp_readonly',
                      'Standard DDC/CI always uses VCP 0x60. If an LG monitor does not switch, try LG Native Protocol instead.',
                    )}
                  />
                </div>
              ) : (
                <>
                  <div className="flex items-center gap-1.5">
                    <span>{t('displays.protocol_lg_short', 'Auto protocol: 0x50 / 0xF4')}</span>
                    <InfoTooltip
                      label={t('common.more_info', 'More information')}
                      content={
                        <div className="space-y-1">
                          <p>
                            {t(
                              'displays.protocol_lg_readonly',
                              'LG Native Protocol automatically uses 0x50 / 0xF4 (no custom VCP code needed). Use only when standard VCP 0x60 cannot switch an LG display.',
                            )}
                          </p>
                          <p className="opacity-85">
                            {t(
                              'displays.lg_platform_support',
                              'Platform support: Supported on Apple Silicon macOS and Windows (AMD / NVIDIA); not supported on Linux or Intel Mac.',
                            )}
                          </p>
                        </div>
                      }
                    />
                  </div>
                  {platform === 'linux' && (
                    <p
                      data-testid="lg-platform-warning"
                      className="text-[11.5px] text-[var(--warning)] flex items-start gap-1.5"
                    >
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
                      <span>
                        {t(
                          'displays.lg_platform_linux_warn',
                          'Current platform is Linux, which does not support LG Native Protocol (lg_input_alt).',
                        )}
                      </span>
                    </p>
                  )}
                  {diag.protocols.length > 0 && !diag.protocols.includes('lg_input_alt') && (
                    <p
                      data-testid="lg-display-unsupported-hint"
                      className="text-[11.5px] text-[var(--warning)] flex items-start gap-1.5"
                    >
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" aria-hidden="true" />
                      <span>
                        {t(
                          'displays.lg_display_unsupported_hint',
                          { protocols: diag.protocols.join(', ') },
                          `Detected protocols for this display do not include lg_input_alt (${diag.protocols.join(', ')}). This environment or monitor may not support it, though you can still save or test.`,
                        )}
                      </span>
                    </p>
                  )}
                </>
              )}
            </div>
          </div>

          {/* 按协议动态切换常用输入口预设 Chips */}
          <div className="space-y-1.5">
            <div className="text-[12px] font-medium text-[var(--text-secondary)]">
              {portProtocol === 'lg_input_alt'
                ? t('displays.presets_lg', 'LG Native Input Presets (0x50 / 0xF4)')
                : t('displays.presets', 'Quick Input Presets')}
            </div>
            <div className="flex flex-wrap gap-2" data-testid="port-presets-list">
              {(portProtocol === 'lg_input_alt' ? LG_INPUT_PRESETS : BUILT_IN_PORT_PRESETS).map(
                (preset) => {
                  const parsedCurrentValue = parseInputValue(portValue);
                  const isActive =
                    portProtocol === preset.protocol && parsedCurrentValue === preset.value;
                  return (
                    <button
                      key={preset.id}
                      type="button"
                      onClick={() => onApplyPresetChip(preset)}
                      className={[
                        'px-3 py-1.5 rounded-[var(--radius-pill)] border text-[12px] font-medium transition-colors cursor-pointer',
                        isActive
                          ? 'bg-[var(--accent-soft)] border-[var(--accent)] text-[var(--accent)]'
                          : 'bg-[var(--bg-surface)] border-[var(--border-default)] text-[var(--text-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--text-primary)]',
                      ].join(' ')}
                    >
                      {preset.label}
                    </button>
                  );
                },
              )}
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label
                htmlFor="port-name-input"
                className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
              >
                {t('displays.port_name', 'Port / Input Label')}
              </label>
              <input
                id="port-name-input"
                type="text"
                className="dk-input"
                placeholder={t(
                  'devices.port_name_placeholder',
                  'For example: Work computer · USB-C',
                )}
                value={portName}
                onChange={(ev) => onPortNameChange(ev.target.value)}
              />
            </div>
            <div>
              <label
                htmlFor="port-value-input"
                className="block mb-1.5 text-[12px] font-medium text-[var(--text-secondary)]"
              >
                {t('displays.input_value', 'Input Value')}
              </label>
              <input
                id="port-value-input"
                type="text"
                className="dk-input font-mono"
                aria-invalid={Boolean(portFormError)}
                aria-describedby={portFormError ? 'port-value-error' : undefined}
                placeholder={portProtocol === 'lg_input_alt' ? '208' : '15'}
                value={portValue}
                onChange={(ev) => onPortValueChange(ev.target.value)}
              />
            </div>
          </div>

          {portFormError && (
            <div
              id="port-value-error"
              role="alert"
              className="rounded-[var(--radius-sm)] border border-[var(--danger-border)] bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger)]"
            >
              {portFormError}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="submit"
                variant="primary"
                size="sm"
                loading={savingScheme}
                disabled={testingKey !== null}
                icon={<Plus className="h-3.5 w-3.5" />}
              >
                {t('displays.add_and_save', 'Add & Save')}
              </Button>
              <Button
                type="button"
                variant="secondary"
                size="sm"
                loading={testingKey === 'form'}
                disabled={savingScheme || testingKey !== null}
                icon={<Play className="h-3.5 w-3.5" />}
                onClick={onTestFormInput}
              >
                {t('displays.test_this_input', 'Test Input')}
              </Button>
            </div>
            <span className="text-[12px] text-[var(--text-tertiary)]">
              {t(
                'displays.switch_back_hint',
                "Use your monitor's physical buttons to switch back if the screen switches away.",
              )}
            </span>
          </div>
        </form>
      </Card>

      {selectedDisplay.mapped_targets.length > 0 && (
        <div className="text-[12px] text-[var(--text-tertiary)] px-1">
          {t('displays.mapped_targets_label', 'Mapped computer targets: ')}
          {selectedDisplay.mapped_targets
            .map((tid) => targetNameMap.get(tid) || tid)
            .join(listSeparator)}
        </div>
      )}
    </div>
  );
}
