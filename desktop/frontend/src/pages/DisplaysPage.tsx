import { Cable, Monitor, Play, Power, Radar, RefreshCw, Sliders } from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Button,
  ConfirmModal,
  EmptyState,
  ErrorState,
  PageSkeleton,
  SegmentedControl,
} from '../components/ui';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { DisplayVcpPanel } from './core/DisplayVcpStrip';
import { CandidateBindPanel } from './displays/CandidateBindPanel';
import { DisplayDetailHeader } from './displays/DisplayDetailHeader';
import { DisplayPortsTab } from './displays/DisplayPortsTab';
import { DisplaySidebar } from './displays/DisplaySidebar';
import {
  type DetailTab,
  ddcBadgeInfo,
  resolveDisplayDiag,
  schemeReadableTitle,
} from './displays/helpers';
import { useDisplaysState } from './displays/useDisplaysState';

export function DisplaysPage() {
  const {
    daemon,
    platform,
    t,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    retryLoad,
    probing,
    scanning,
    bindingBackendId,
    savingScheme,
    testingKey,
    testResult,
    deletingScheme,
    setDeletingScheme,
    deleteBusy,
    selection,
    setSelection,
    detailTab,
    setDetailTab,
    candidateNameDrafts,
    setCandidateNameDrafts,
    portName,
    setPortName,
    portProtocol,
    portValue,
    setPortValue,
    portFormError,
    selectedDisplay,
    unclaimedCandidates,
    selectedCandidate,
    schemeTargetsMap,
    targetNameMap,
    connected,
    handleReprobeAll,
    handleScan,
    handleQuickBind,
    applyPresetChip,
    handleProtocolChange,
    handleSaveScheme,
    handleTestFormInput,
    handleTestSavedScheme,
    handleConfirmDeleteScheme,
  } = useDisplaysState();

  usePageShortcuts({
    onRefresh: connected ? () => void handleReprobeAll() : () => void retryLoad(),
    onSave:
      connected && selectedDisplay && detailTab === 'ports'
        ? () => void handleSaveScheme()
        : undefined,
  });

  return (
    <section data-page="displays" className="space-y-5">
      <PageHeader
        title={t('displays.title', 'Displays & Calibration')}
        description={t('displays.short_subtitle', 'Probe DDC status, ports, and picture')}
        tooltip={t(
          'displays.subtitle',
          '查看每块显示器的 DDC 通信状态与当前输入口，一键纳管新屏幕、添加并测试端口，或调节单屏画质与音量。',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        // 首屏加载未完成前不提前暴露操作按钮，避免与初始 GET /api/v1/displays 产生状态竞态
        actions={
          connected && !loading ? (
            <div className="flex items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                loading={probing}
                disabled={!connected}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
                onClick={() => void handleReprobeAll()}
              >
                {t('displays.reprobe', '重新探测')}
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={scanning}
                disabled={!connected || (state !== null && !state.can_scan)}
                icon={<Radar className="h-3.5 w-3.5" />}
                onClick={() => void handleScan()}
              >
                {scanning
                  ? t('displays.scanning', 'Scanning…')
                  : t('displays.scan', 'Scan Displays')}
              </Button>
            </div>
          ) : undefined
        }
      />

      {loading ? (
        <PageSkeleton variant="split" label={t('common.loading_page', 'Loading page content…')} />
      ) : !connected ? (
        <EmptyState
          icon={<Power className="h-5 w-5" />}
          title={t('workbench.offline_title', 'Service Offline')}
          description={t(
            'workbench.offline_desc',
            '启动 displaykvmd 后台服务后，即可自动探测显示器 DDC 状态与输入口。',
          )}
          action={
            <Button
              variant="primary"
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void startDaemon().catch(() => {})}
            >
              {t('workbench.start_daemon', '一键启动后台服务')}
            </Button>
          }
          secondaryAction={
            <Button variant="secondary" onClick={() => void reconnect().catch(() => {})}>
              {t('workbench.reconnect', 'Reconnect')}
            </Button>
          }
        />
      ) : loadError && !state ? (
        <ErrorState
          title={t('common.error_load_failed', 'Failed to load data')}
          description={loadError}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void retryLoad()}
        />
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-[300px_minmax(0,1fr)] gap-4 items-start">
          {/* 左侧：已纳管显示器 + 待纳管物理显示器 */}
          <DisplaySidebar
            displays={state?.displays ?? []}
            unclaimedCandidates={unclaimedCandidates}
            diagnostics={state?.diagnostics}
            probing={probing}
            selection={selection}
            bindingBackendId={bindingBackendId}
            onSelect={setSelection}
            onQuickBind={(cand) => void handleQuickBind(cand)}
            t={t}
          />

          {/* 右侧详情区 */}
          <div className="min-w-0 space-y-4">
            {selectedDisplay ? (
              (() => {
                const badge = ddcBadgeInfo(selectedDisplay, state?.diagnostics, probing, t);
                const diag = resolveDisplayDiag(selectedDisplay, state?.diagnostics);
                return (
                  <>
                    <DisplayDetailHeader
                      display={selectedDisplay}
                      badge={badge}
                      diag={diag}
                      probing={probing}
                      onReprobeAll={() => void handleReprobeAll()}
                      t={t}
                    />

                    {/* 二级菜单：输入端口与测试 | 画质与音量 */}
                    <SegmentedControl<DetailTab>
                      ariaLabel={t('displays.detail_tabs', '显示器配置标签页')}
                      value={detailTab}
                      onChange={setDetailTab}
                      options={[
                        {
                          value: 'ports',
                          label: t('displays.tab.ports', '输入端口与测试'),
                          icon: <Cable className="h-3.5 w-3.5" />,
                        },
                        {
                          value: 'vcp',
                          label: t('displays.tab.vcp', '画质与音量'),
                          icon: <Sliders className="h-3.5 w-3.5" />,
                        },
                      ]}
                    />

                    {detailTab === 'ports' ? (
                      <DisplayPortsTab
                        selectedDisplay={selectedDisplay}
                        inputSchemes={state?.input_schemes ?? []}
                        schemeTargetsMap={schemeTargetsMap}
                        targetNameMap={targetNameMap}
                        diag={diag}
                        platform={platform}
                        testingKey={testingKey}
                        testResult={testResult}
                        deletingScheme={deletingScheme}
                        savingScheme={savingScheme}
                        portName={portName}
                        portProtocol={portProtocol}
                        portValue={portValue}
                        portFormError={portFormError}
                        onPortNameChange={setPortName}
                        onPortValueChange={setPortValue}
                        onProtocolChange={handleProtocolChange}
                        onApplyPresetChip={applyPresetChip}
                        onSaveScheme={() => void handleSaveScheme()}
                        onTestFormInput={() => void handleTestFormInput()}
                        onTestSavedScheme={(scheme) => void handleTestSavedScheme(scheme)}
                        onRequestDeleteScheme={setDeletingScheme}
                        t={t}
                      />
                    ) : (
                      /* Tab 2: 画质与音量（仅作用于当前选中显示器，打开时串行读取并客户端缓存） */
                      <DisplayVcpPanel
                        displayId={selectedDisplay.id}
                        displayName={selectedDisplay.name}
                      />
                    )}
                  </>
                );
              })()
            ) : selectedCandidate ? (
              <CandidateBindPanel
                candidate={selectedCandidate}
                draftName={
                  candidateNameDrafts[selectedCandidate.backend_id] ??
                  selectedCandidate.name ??
                  selectedCandidate.backend_id
                }
                bindingBackendId={bindingBackendId}
                onDraftNameChange={(value) =>
                  setCandidateNameDrafts((prev) => ({
                    ...prev,
                    [selectedCandidate.backend_id]: value,
                  }))
                }
                onQuickBind={(cand) => void handleQuickBind(cand)}
                t={t}
              />
            ) : (
              <EmptyState
                icon={<Monitor className="h-5 w-5" />}
                title={t('displays.empty_title', '尚未配置显示器')}
                description={t(
                  'displays.empty_desc',
                  '点击右上角「扫描显示器」发现已连接的物理显示器并一键纳管。',
                )}
                action={
                  <Button
                    variant="primary"
                    loading={scanning}
                    icon={<Radar className="h-3.5 w-3.5" />}
                    onClick={() => void handleScan()}
                  >
                    {t('displays.scan', 'Scan Displays')}
                  </Button>
                }
              />
            )}
          </div>
        </div>
      )}

      {/* 删除输入端口方案保留安全二次确认弹窗 */}
      <ConfirmModal
        open={deletingScheme !== null}
        onClose={() => setDeletingScheme(null)}
        onConfirm={() => void handleConfirmDeleteScheme()}
        title={t('displays.delete_scheme_title', '删除此输入端口方案？')}
        description={
          deletingScheme
            ? `${schemeReadableTitle(deletingScheme, t)} (${deletingScheme.id})`
            : undefined
        }
        confirmLabel={t('common.delete', 'Delete')}
        cancelLabel={t('common.cancel', 'Cancel')}
        closeLabel={t('common.close', 'Close')}
        danger
        loading={deleteBusy}
      />
    </section>
  );
}
