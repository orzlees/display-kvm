import React, { lazy, Suspense, useCallback } from 'react';
import { AppShell } from './components/layout/AppShell';
import { ErrorState, PageSkeleton, type PageSkeletonVariant } from './components/ui';
import { AppProvider, useDaemonActions, useI18n, useNavigation } from './context/AppContext';
import { useAppShortcuts } from './hooks/useAppShortcuts';
import { WorkbenchPage } from './pages/WorkbenchPage';
import type { PageId } from './types/api';

// 非首页 6 大页面按需懒加载分包，减小首屏 JS 体积；首页 Workbench 保持静态直出
const DisplaysPage = lazy(() =>
  import('./pages/DisplaysPage').then((m) => ({ default: m.DisplaysPage })),
);
const TargetsPage = lazy(() =>
  import('./pages/TargetsPage').then((m) => ({ default: m.TargetsPage })),
);
const AutomationPage = lazy(() =>
  import('./pages/AutomationPage').then((m) => ({ default: m.AutomationPage })),
);
const HotkeysPage = lazy(() =>
  import('./pages/HotkeysPage').then((m) => ({ default: m.HotkeysPage })),
);
const DiagnosticsPage = lazy(() =>
  import('./pages/DiagnosticsPage').then((m) => ({ default: m.DiagnosticsPage })),
);
const SettingsPage = lazy(() =>
  import('./pages/SettingsPage').then((m) => ({ default: m.SettingsPage })),
);

function getSkeletonVariant(page: PageId): PageSkeletonVariant {
  switch (page) {
    case 'workbench':
      return 'workbench';
    case 'displays':
      return 'split';
    case 'diagnostics':
      return 'grid';
    case 'settings':
      return 'settings';
    default:
      return 'list';
  }
}

interface PageErrorBoundaryProps {
  resetKey: PageId;
  title: string;
  retryLabel: string;
  copyLabel: string;
  copiedLabel: string;
  copyFailedLabel: string;
  children: React.ReactNode;
}

interface PageErrorBoundaryState {
  error: Error | null;
}

/**
 * 页面级极简错误边界：捕获懒加载分包失败或渲染异常，避免单页故障导致应用白屏；
 * 通过 key={activePage} / resetKey 保证切页与点击重试均可清空错误状态自愈。
 */
export class PageErrorBoundary extends React.Component<
  PageErrorBoundaryProps,
  PageErrorBoundaryState
> {
  state: PageErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): PageErrorBoundaryState {
    return { error };
  }

  componentDidUpdate(prevProps: PageErrorBoundaryProps) {
    if (prevProps.resetKey !== this.props.resetKey && this.state.error) {
      this.setState({ error: null });
    }
  }

  private handleRetry = () => {
    this.setState({ error: null });
  };

  render() {
    if (this.state.error) {
      const detail = this.state.error.message || String(this.state.error);
      return (
        <ErrorState
          title={this.props.title}
          description={detail}
          retryLabel={this.props.retryLabel}
          copyText={detail}
          copyLabel={this.props.copyLabel}
          copiedLabel={this.props.copiedLabel}
          copyFailedLabel={this.props.copyFailedLabel}
          onRetry={this.handleRetry}
        />
      );
    }
    return this.props.children;
  }
}

function renderActivePage(activePage: PageId) {
  switch (activePage) {
    case 'workbench':
      return <WorkbenchPage />;
    case 'displays':
      return <DisplaysPage />;
    case 'targets':
      return <TargetsPage />;
    case 'automation':
      return <AutomationPage />;
    case 'hotkeys':
      return <HotkeysPage />;
    case 'diagnostics':
      return <DiagnosticsPage />;
    case 'settings':
      return <SettingsPage />;
    default:
      return <WorkbenchPage />;
  }
}

function ActivePageView() {
  const { activePage, navigate } = useNavigation();
  const { reloadBootstrap } = useDaemonActions();
  const { t } = useI18n();

  const onFallbackRefresh = useCallback(() => {
    void reloadBootstrap({ notifyOnError: true });
  }, [reloadBootstrap]);

  // 仅依赖稳定 Actions 与 dataset.platform，解除对高频 workbench 状态的订阅
  useAppShortcuts({
    navigate,
    onFallbackRefresh,
  });

  const loadingLabel = t('common.loading_page', 'Loading page content…');

  return (
    <PageErrorBoundary
      key={activePage}
      resetKey={activePage}
      title={t('common.error_load_failed', 'Failed to load data')}
      retryLabel={t('common.retry', 'Retry')}
      copyLabel={t('common.copy_details', 'Copy details')}
      copiedLabel={t('common.copied', 'Copied')}
      copyFailedLabel={t('common.copy_failed', 'Copy failed')}
    >
      <Suspense
        fallback={<PageSkeleton variant={getSkeletonVariant(activePage)} label={loadingLabel} />}
      >
        {renderActivePage(activePage)}
      </Suspense>
    </PageErrorBoundary>
  );
}

export interface AppProps {
  initialPage?: PageId;
}

export function App({ initialPage }: AppProps) {
  return (
    <AppProvider initialPage={initialPage}>
      <AppShell>
        <ActivePageView />
      </AppShell>
    </AppProvider>
  );
}

export default App;
