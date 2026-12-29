import {
  AlertTriangle,
  Cable,
  Copy,
  Monitor,
  Play,
  Power,
  Radar,
  RefreshCw,
  Sliders,
} from 'lucide-react';
import { PageHeader } from '../components/layout/AppShell';
import {
  Button,
  ConfirmModal,
  EmptyState,
  ErrorState,
  PageSkeleton,
  RemoteUpdateBanner,
  SegmentedControl,
} from '../components/ui';
import { usePageShortcuts } from '../hooks/useAppShortcuts';
import { DisplayVcpPanel } from './core/DisplayVcpStrip';
import { copyToClipboard } from './core/format';
import { CandidateBindPanel } from './displays/CandidateBindPanel';
import { DisplayDetailHeader } from './displays/DisplayDetailHeader';
import { DisplayPortsTab } from './displays/DisplayPortsTab';
import { DisplaySidebar } from './displays/DisplaySidebar';
import {
  type DetailTab,
  ddcBadgeInfo,
  defaultCandidateName,
  resolveDisplayDiag,
  schemeReadableTitle,
} from './displays/helpers';
import { useDisplaysState } from './displays/useDisplaysState';

export function DisplaysPage() {
  const {
    daemon,
    platform,
    t,
    toast,
    reconnect,
    startDaemon,
    startingDaemon,
    state,
    loading,
    loadError,
    loadErrorCopyText,
    retryLoad,
    probing,
    scanning,
    bindingBackendId,
    batchBinding,
    rebindingDisplayId,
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
    candidateIdDrafts,
    setCandidateIdDrafts,
    candidateBindError,
    setCandidateBindError,
    batchPanelOpen,
    setBatchPanelOpen,
    batchDrafts,
    setBatchDrafts,
    batchError,
    setBatchError,
    sidebarSwapDisplayId,
    setSidebarSwapDisplayId,
    portName,
    setPortName,
    portProtocol,
    portValue,
    setPortValue,
    portFormError,
    isPortFormDirty,
    remoteUpdated,
    onReloadRemote,
    onKeepDraft,
    selectedDisplay,
    unclaimedCandidates,
    selectedCandidate,
    schemeTargetsMap,
    schemeTargetRefsMap,
    targetNameMap,
    connected,
    handleReprobeAll,
    handleScan,
    handleQuickBind,
    handleBatchOnboard,
    handleRebindExisting,
    applyPresetChip,
    handleProtocolChange,
    handleSaveScheme,
    handleTestFormInput,
    handleTestSavedScheme,
    handleConfirmDeleteScheme,
  } = useDisplaysState();

  const canScan = connected && (state === null || state.can_scan);
  const canBind = connected && Boolean(state?.can_bind);

  // 派生当前选中显示器运行态摘要（避免在 JSX 中嵌套大型 IIFE）
  const selectedBadge = selectedDisplay
    ? ddcBadgeInfo(selectedDisplay, state?.diagnostics, probing, t)
    : null;
  const selectedDiag = selectedDisplay
    ? resolveDisplayDiag(selectedDisplay, state?.diagnostics)
    : null;

  const listSeparator = t('common.list_separator', ', ');
  const deleteTargetRefs = deletingScheme ? (schemeTargetRefsMap.get(deletingScheme.id) ?? []) : [];
  const deleteDescription = deletingScheme
    ? deleteTargetRefs.length > 0
      ? `${schemeReadableTitle(deletingScheme, t)} (${deletingScheme.id}) — ${t(
          'displays.delete_scheme_refs',
          {
            refs: deleteTargetRefs
              .map((ref) => `${ref.targetName} (${ref.displayName})`)
              .join(listSeparator),
          },
          `Referenced by: ${deleteTargetRefs
            .map((ref) => `${ref.targetName} (${ref.displayName})`)
            .join(listSeparator)}`,
        )}`
      : `${schemeReadableTitle(deletingScheme, t)} (${deletingScheme.id})`
    : undefined;

  usePageShortcuts({
    onRefresh: connected ? () => void handleReprobeAll() : () => void retryLoad(),
    onSave:
      connected && selectedDisplay && detailTab === 'ports' && isPortFormDirty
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
          'Check DDC status and current input per monitor, bind displays, test ports, or adjust picture and volume.',
        )}
        tooltipLabel={t('common.more_info', 'More information')}
        actions={
          connected && !loading ? (
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                loading={probing}
                disabled={!connected}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
                onClick={() => void handleReprobeAll()}
              >
                {t('displays.reprobe', 'Re-probe')}
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={scanning}
                disabled={!canScan}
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
            'Start displaykvmd in one click to read display status and switch inputs.',
          )}
          action={
            <Button
              variant="primary"
              loading={startingDaemon || daemon.connecting}
              icon={<Play className="h-3.5 w-3.5" />}
              onClick={() => void startDaemon().catch(() => {})}
            >
              {t('workbench.start_daemon', 'Start Background Service')}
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
          copyText={loadErrorCopyText}
          retryLabel={t('common.retry', 'Retry')}
          onRetry={() => void retryLoad()}
        />
      ) : (
        <div className="space-y-4">
          {/* 旧数据态 Stale 警示条：保留已加载快照同时提醒重试 */}
          {loadError && state && (
            <div
              role="alert"
              data-testid="displays-stale-banner"
              className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-md)] border border-[var(--warning-border)] bg-[var(--warning-soft)] px-3.5 py-2.5 text-[12.5px] text-[var(--text-primary)]"
            >
              <div className="flex items-start gap-2 min-w-0 flex-1">
                <AlertTriangle
                  className="h-4 w-4 shrink-0 mt-0.5 text-[var(--warning)]"
                  aria-hidden="true"
                />
                <span className="min-w-0 break-words">
                  {t(
                    'displays.stale_data_warning',
                    'Showing cached display data because the latest refresh failed:',
                  )}{' '}
                  {loadError}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {loadErrorCopyText && (
                  <Button
                    variant="ghost"
                    size="sm"
                    icon={<Copy className="h-3.5 w-3.5" />}
                    onClick={() => {
                      void copyToClipboard(loadErrorCopyText).then((ok) => {
                        toast({
                          title: ok
                            ? t('common.copied', 'Copied')
                            : t('common.copy_failed', 'Copy failed'),
                          tone: ok ? 'success' : 'warning',
                        });
                      });
                    }}
                  >
                    {t('common.copy_details', 'Copy details')}
                  </Button>
                )}
                <Button variant="secondary" size="sm" onClick={() => void retryLoad()}>
                  {t('common.retry', 'Retry')}
                </Button>
              </div>
            </div>
          )}

          {remoteUpdated && (
            <RemoteUpdateBanner
              message={t(
                'displays.remote_updated',
                'Display configuration changed on the backend while you have unsaved edits.',
              )}
              reloadLabel={t('displays.reload_latest', 'Reload latest')}
              keepLabel={t('displays.keep_draft', 'Keep draft')}
              onReload={onReloadRemote}
              onKeep={onKeepDraft}
            />
          )}

          <div className="grid grid-cols-1 lg:grid-cols-[300px_minmax(0,1fr)] gap-4 items-start">
            {/* 左侧：已纳管显示器 + 待纳管物理显示器 */}
            <DisplaySidebar
              state={state}
              displays={state?.displays ?? []}
              unclaimedCandidates={unclaimedCandidates}
              diagnostics={state?.diagnostics}
              probing={probing}
              selection={selection}
              canBind={canBind}
              bindingBackendId={bindingBackendId}
              batchBinding={batchBinding}
              rebindingDisplayId={rebindingDisplayId}
              sidebarSwapDisplayId={sidebarSwapDisplayId}
              batchPanelOpen={batchPanelOpen}
              batchDrafts={batchDrafts}
              batchError={batchError}
              onSelect={setSelection}
              onQuickBind={(cand) => void handleQuickBind(cand)}
              onToggleSwap={setSidebarSwapDisplayId}
              onRebindExisting={(disp, cand) => void handleRebindExisting(disp, cand)}
              onToggleBatchPanel={(open) => {
                setBatchPanelOpen(open);
                setBatchError('');
              }}
              onBatchDraftChange={(backendId, patch) => {
                setBatchError('');
                setBatchDrafts((prev) => ({
                  ...prev,
                  [backendId]: { ...prev[backendId], ...patch },
                }));
              }}
              onBatchOnboard={(items) => void handleBatchOnboard(items)}
              t={t}
            />

            {/* 右侧详情区 */}
            <div className="min-w-0 space-y-4">
              {selectedDisplay && state && selectedBadge && selectedDiag ? (
                <>
                  <DisplayDetailHeader
                    display={selectedDisplay}
                    state={state}
                    badge={selectedBadge}
                    diag={selectedDiag}
                    probing={probing}
                    canBind={canBind}
                    rebinding={rebindingDisplayId === selectedDisplay.id}
                    onReprobeAll={() => void handleReprobeAll()}
                    onRebindExisting={(disp, cand) => void handleRebindExisting(disp, cand)}
                    t={t}
                  />

                  {/* 二级菜单：输入端口与测试 | 画质与音量 */}
                  <SegmentedControl<DetailTab>
                    ariaLabel={t('displays.detail_tabs', 'Display configuration tabs')}
                    value={detailTab}
                    onChange={setDetailTab}
                    options={[
                      {
                        value: 'ports',
                        label: t('displays.tab.ports', 'Input Ports & Test'),
                        icon: <Cable className="h-3.5 w-3.5" />,
                      },
                      {
                        value: 'vcp',
                        label: t('displays.tab.vcp', 'Picture & Volume'),
                        icon: <Sliders className="h-3.5 w-3.5" />,
                      },
                    ]}
                  />

                  {detailTab === 'ports' ? (
                    <DisplayPortsTab
                      selectedDisplay={selectedDisplay}
                      inputSchemes={state.input_schemes ?? []}
                      schemeTargetsMap={schemeTargetsMap}
                      targetNameMap={targetNameMap}
                      diag={selectedDiag}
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
                    <DisplayVcpPanel
                      displayId={selectedDisplay.id}
                      displayName={selectedDisplay.name}
                    />
                  )}
                </>
              ) : selectedCandidate ? (
                <CandidateBindPanel
                  candidate={selectedCandidate}
                  draftName={
                    candidateNameDrafts[selectedCandidate.backend_id] ??
                    defaultCandidateName(selectedCandidate)
                  }
                  draftDisplayId={candidateIdDrafts[selectedCandidate.backend_id] ?? ''}
                  canBind={canBind}
                  bindError={candidateBindError}
                  bindingBackendId={bindingBackendId}
                  onDraftNameChange={(value) => {
                    setCandidateBindError('');
                    setCandidateNameDrafts((prev) => ({
                      ...prev,
                      [selectedCandidate.backend_id]: value,
                    }));
                  }}
                  onDraftDisplayIdChange={(value) => {
                    setCandidateBindError('');
                    setCandidateIdDrafts((prev) => ({
                      ...prev,
                      [selectedCandidate.backend_id]: value,
                    }));
                  }}
                  onQuickBind={(cand) => void handleQuickBind(cand)}
                  t={t}
                />
              ) : (
                <EmptyState
                  icon={<Monitor className="h-5 w-5" />}
                  title={t('displays.empty_title', 'No displays configured')}
                  description={t(
                    'displays.empty_desc',
                    'Run a hardware scan to discover connected monitors and bind them in one click.',
                  )}
                  action={
                    <Button
                      variant="primary"
                      loading={scanning}
                      disabled={!canScan}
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
        </div>
      )}

      {/* 删除输入端口方案保留安全二次确认弹窗（含跨屏引用提示） */}
      <ConfirmModal
        open={deletingScheme !== null}
        onClose={() => setDeletingScheme(null)}
        onConfirm={() => void handleConfirmDeleteScheme()}
        title={t('displays.delete_scheme_title', 'Delete this input port scheme?')}
        description={deleteDescription}
        confirmLabel={t('common.delete', 'Delete')}
        cancelLabel={t('common.cancel', 'Cancel')}
        closeLabel={t('common.close', 'Close')}
        danger
        loading={deleteBusy}
      />
    </section>
  );
}
