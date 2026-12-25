import type React from 'react';
import { useMemo } from 'react';
import { ShortcutStackProvider } from '../hooks/useAppShortcuts';
import type { PageId } from '../types/api';
import { type DaemonContextValue, DaemonProvider, useDaemon } from './DaemonContext';
import { type I18nContextValue, I18nProvider, useI18n } from './I18nContext';
import {
  type NavigationContextValue,
  NavigationProvider,
  useNavigation,
} from './NavigationContext';
import { type ThemeContextValue, ThemeProvider, useTheme } from './ThemeContext';
import { type ToastContextValue, ToastProvider, useToast } from './ToastContext';
import { UnsavedDraftGuardModal } from './UnsavedDraftGuardModal';

export {
  type DaemonActionsContextValue,
  type DaemonContextValue,
  DaemonProvider,
  useDaemon,
  useDaemonActions,
} from './DaemonContext';
export {
  type I18nContextValue,
  I18nProvider,
  type TranslateFn,
  useI18n,
} from './I18nContext';
export {
  type DraftGuardRegistration,
  type NavigationContextValue,
  type NavigationGuardUIContextValue,
  NavigationProvider,
  type PendingNavigationGuard,
  resolvePageFromPath,
  useNavigation,
  useNavigationGuardUI,
  useUnsavedDraftGuard,
} from './NavigationContext';
export { type ThemeContextValue, ThemeProvider, useTheme } from './ThemeContext';
export {
  type ToastActionsContextValue,
  type ToastContextValue,
  type ToastInput,
  type ToastItem,
  ToastProvider,
  type ToastStateContextValue,
  type ToastTone,
  useToast,
  useToastActions,
  useToastState,
} from './ToastContext';

export interface AppContextValue
  extends DaemonContextValue,
    I18nContextValue,
    ThemeContextValue,
    NavigationContextValue,
    ToastContextValue {}

export interface AppProviderProps {
  children: React.ReactNode;
  initialPage?: PageId;
}

/**
 * 组合式根 Provider：将 Toast、导航、主题、国际化与守护进程/工作台状态解耦到独立 Context。
 * 消费者应优先使用 useToastActions / useI18n / useTheme / useNavigation / useDaemon 等细粒度 Hook，
 * 以避免高频 Toast 变更触发无关组件重渲染；useApp 保留为向后兼容聚合入口。
 */
export function AppProvider({ children, initialPage }: AppProviderProps) {
  return (
    <ToastProvider>
      <NavigationProvider initialPage={initialPage}>
        <ThemeProvider>
          <I18nProvider>
            <DaemonProvider>
              <ShortcutStackProvider>
                {children}
                <UnsavedDraftGuardModal />
              </ShortcutStackProvider>
            </DaemonProvider>
          </I18nProvider>
        </ThemeProvider>
      </NavigationProvider>
    </ToastProvider>
  );
}

export function useApp(): AppContextValue {
  const daemon = useDaemon();
  const i18n = useI18n();
  const theme = useTheme();
  const navigation = useNavigation();
  const toast = useToast();

  return useMemo<AppContextValue>(
    () => ({
      ...daemon,
      ...i18n,
      ...theme,
      ...navigation,
      ...toast,
    }),
    [daemon, i18n, theme, navigation, toast],
  );
}
