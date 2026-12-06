import { Monitor, Moon, Sun } from 'lucide-react';
import type React from 'react';
import type { SelectOption } from '../../components/ui';
import { Badge, Card, CardHeader, SegmentedControl, Select, Switch } from '../../components/ui';
import type { DaemonStatus, LanguagePreference, ThemePreference } from '../../types/api';

export interface GeneralSettingsCardsProps {
  theme: ThemePreference;
  language: LanguagePreference;
  daemon: DaemonStatus;
  daemonTransitioning: boolean;
  onThemeChange: (next: ThemePreference) => void;
  onLanguageChange: (next: string) => void;
  onToggleDaemon: (nextRunning: boolean) => void;
  t: (k: string, fb?: string) => string;
}

export function GeneralSettingsCards({
  theme,
  language,
  daemon,
  daemonTransitioning,
  onThemeChange,
  onLanguageChange,
  onToggleDaemon,
  t,
}: GeneralSettingsCardsProps) {
  const themeOptions: Array<{ value: ThemePreference; label: string; icon: React.ReactNode }> = [
    {
      value: 'system',
      label: t('theme.system', 'System'),
      icon: <Monitor className="h-3.5 w-3.5" />,
    },
    { value: 'light', label: t('theme.light', 'Light'), icon: <Sun className="h-3.5 w-3.5" /> },
    { value: 'dark', label: t('theme.dark', 'Dark'), icon: <Moon className="h-3.5 w-3.5" /> },
  ];

  const languageOptions: SelectOption[] = [
    { value: 'system', label: t('theme.system', 'System Default') },
    { value: 'zh-CN', label: '简体中文 (zh-CN)' },
    { value: 'en', label: 'English (en)' },
  ];

  return (
    <>
      {/* 1. 外观主题 */}
      <Card>
        <CardHeader
          className="mb-0"
          title={t('theme.label', 'Appearance')}
          description={t(
            'settings.ui.theme_hint',
            'Choose light, dark, or match your operating system.',
          )}
          action={
            <SegmentedControl
              ariaLabel={t('theme.label', 'Appearance')}
              options={themeOptions}
              value={theme}
              onChange={onThemeChange}
            />
          }
        />
      </Card>

      {/* 2. 界面语言 */}
      <Card>
        <CardHeader
          className="mb-0"
          title={t('settings.ui.language_title', 'Language')}
          description={t(
            'settings.ui.language_hint',
            'Applied immediately to the main window and tray menu.',
          )}
          action={
            <div className="w-[210px]">
              <Select
                id="settings-language-select"
                options={languageOptions}
                value={language}
                placeholder={t('common.select_placeholder', 'Select…')}
                onChange={onLanguageChange}
              />
            </div>
          }
        />
      </Card>

      {/* 3. 后台服务运行状态（当前启停，独立于下方开机自启配置） */}
      <Card>
        <CardHeader
          className="mb-0"
          title={
            <span className="inline-flex flex-wrap items-center gap-2">
              <span>{t('settings.daemon.title', '后台服务运行状态')}</span>
              <Badge
                tone={daemonTransitioning ? 'warning' : daemon.connected ? 'success' : 'neutral'}
                dot
                pulse={daemonTransitioning}
                size="sm"
              >
                {daemonTransitioning
                  ? t('settings.daemon.status_transitioning', '切换中')
                  : daemon.connected
                    ? t('settings.daemon.status_running', '运行中')
                    : t('settings.daemon.status_stopped', '已停止')}
              </Badge>
            </span>
          }
          description={t('settings.daemon.short_hint', 'Start or stop the background service')}
          tooltip={t(
            'settings.daemon.hint',
            '关闭后台将暂停切屏控制、全局快捷键与自动规则/日程（不影响开机自启配置；仅关闭桌面窗口或退出桌面程序不会停止后台）。',
          )}
          tooltipLabel={t('common.more_info', 'More information')}
          action={
            <Switch
              id="settings-daemon-toggle"
              data-testid="settings-daemon-toggle"
              aria-label={t('settings.daemon.title', '后台服务运行状态')}
              checked={daemon.connected}
              disabled={daemonTransitioning}
              onChange={onToggleDaemon}
            />
          }
        />
      </Card>
    </>
  );
}
