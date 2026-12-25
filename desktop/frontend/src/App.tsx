import React, { lazy, Suspense, useCallback } from 'react';
import { AppShell } from './components/layout/AppShell';
import { ErrorState, PageSkeleton, type PageSkeletonVariant } from './components/ui';
import { AppProvider, useDaemonActions, useI18n, useNavigation } from './context/AppContext';
import { useAppShortcuts } from './hooks/useAppShortcuts';
import { WorkbenchPage } from './pages/WorkbenchPage';
import type { PageId } from './types/api';

/**
 * 可重试的懒加载工厂：成功时缓存同一 lazy 组件引用避免无谓卸载重挂；
 * import() reject 时仅清理当前失败实例的缓存，确保下次渲染重建 lazy 实例发起重试。
 */
export function lazyWithRetry<T extends React.ComponentType<object>>(
  factory: () => Promise<{ default: T }>,
): () => React.LazyExoticComponent<T> {
  let cached: React.LazyExoticComponent<T> | null = null;
  return () => {
    if (!cached) {
      let instance: React.LazyExoticComponent<T> | null = null;
      instance = lazy(() =>
        factory().catch((err) => {
          if (cached === instance) {
            cached = null;
          }
          throw err;
        }),
      );
      cached = instance;
    }
    return cached;
  };
}

// 非首页 6 大页面按需懒加载分包并支持失败后重建重试；首页 Workbench 保持静态直出
const getDisplaysPage = lazyWithRetry(() =>
  import('./pages/DisplaysPage').then((m) => ({ default: m.DisplaysPage })),
);
const getTargetsPage = lazyWithRetry(() =>
  import('./pages/TargetsPage').then((m) => ({ default: m.TargetsPage })),
);
const getAutomationPage = lazyWithRetry(() =>
  import('./pages/AutomationPage').then((m) => ({ default: m.AutomationPage })),
);
const getHotkeysPage = lazyWithRetry(() =>
  import('./pages/HotkeysPage').then((m) => ({ default: m.HotkeysPage })),
);
const getDiagnosticsPage = lazyWithRetry(() =>
  import('./pages/DiagnosticsPage').then((m) => ({ default: m.DiagnosticsPage })),
);
const getSettingsPage = lazyWithRetry(() =>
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
  renderContent: () => React.ReactNode;
}

interface PageErrorBoundaryState {
  error: Error | null;
}

/**
 * 页面级极简错误边界：捕获懒加载分包失败或渲染异常，避免单页故障导致应用白屏；
 * 通过 renderContent 回调在重试时重新求值重建 <Page /> 元素，配合 lazyWithRetry 发起新一次 import()。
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
    return this.props.renderContent();
  }
}

function renderActivePage(activePage: PageId) {
  switch (activePage) {
    case 'workbench':
      return <WorkbenchPage />;
    case 'displays': {
      const DisplaysPage = getDisplaysPage();
      return <DisplaysPage />;
    }
    case 'targets': {
      const TargetsPage = getTargetsPage();
      return <TargetsPage />;
    }
    case 'automation': {
      const AutomationPage = getAutomationPage();
      return <AutomationPage />;
    }
    case 'hotkeys': {
      const HotkeysPage = getHotkeysPage();
      return <HotkeysPage />;
    }
    case 'diagnostics': {
      const DiagnosticsPage = getDiagnosticsPage();
      return <DiagnosticsPage />;
    }
    case 'settings': {
      const SettingsPage = getSettingsPage();
      return <SettingsPage />;
    }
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
      renderContent={() => (
        <Suspense
          fallback={<PageSkeleton variant={getSkeletonVariant(activePage)} label={loadingLabel} />}
        >
          {renderActivePage(activePage)}
        </Suspense>
      )}
    />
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
