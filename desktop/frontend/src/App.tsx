import { AppShell } from './components/layout/AppShell';
import { AppProvider, useNavigation } from './context/AppContext';
import { AutomationPage } from './pages/AutomationPage';
import { DiagnosticsPage } from './pages/DiagnosticsPage';
import { DisplaysPage } from './pages/DisplaysPage';
import { HotkeysPage } from './pages/HotkeysPage';
import { SettingsPage } from './pages/SettingsPage';
import { TargetsPage } from './pages/TargetsPage';
import { WorkbenchPage } from './pages/WorkbenchPage';
import type { PageId } from './types/api';

function ActivePageView() {
  const { activePage } = useNavigation();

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
