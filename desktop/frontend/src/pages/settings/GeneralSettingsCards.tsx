import { Monitor, Moon, Sun } from 'lucide-react';
import type React from 'react';
import { memo, useMemo } from 'react';
import type { SelectOption } from '../../components/ui';
import { Card, CardHeader, SegmentedControl, Select } from '../../components/ui';
import type { LanguagePreference, ThemePreference } from '../../types/api';

export interface GeneralSettingsCardsProps {
  theme: ThemePreference;
  language: LanguagePreference;
  onThemeChange: (next: ThemePreference) => void;
  onLanguageChange: (next: string) => void;
  t: (k: string, fb?: string) => string;
}

export const GeneralSettingsCards = memo(function GeneralSettingsCards({
  theme,
  language,
  onThemeChange,
  onLanguageChange,
  t,
}: GeneralSettingsCardsProps) {
  const themeOptions = useMemo<
    Array<{ value: ThemePreference; label: string; icon: React.ReactNode }>
  >(
    () => [
      {
        value: 'system',
        label: t('theme.system', 'System'),
        icon: <Monitor className="h-3.5 w-3.5" aria-hidden="true" />,
      },
      {
        value: 'light',
        label: t('theme.light', 'Light'),
        icon: <Sun className="h-3.5 w-3.5" aria-hidden="true" />,
      },
      {
        value: 'dark',
        label: t('theme.dark', 'Dark'),
        icon: <Moon className="h-3.5 w-3.5" aria-hidden="true" />,
      },
    ],
    [t],
  );

  const languageOptions = useMemo<SelectOption[]>(
    () => [
      { value: 'system', label: t('theme.system', 'System Default') },
      { value: 'zh-CN', label: '简体中文 (zh-CN)' },
      { value: 'en', label: 'English (en)' },
    ],
    [t],
  );

  const languageTitle = t('settings.ui.language_title', 'Language');

  return (
    <>
      {/* 外观主题（即时生效） */}
      <Card>
        <CardHeader
          className="mb-0"
          title={t('theme.label', 'Appearance')}
          description={t(
            'settings.ui.theme_hint',
            'Synchronizes window surface and interface colors.',
          )}
          tooltip={t(
            'settings.ui.theme_tooltip',
            'Theme changes apply immediately to the main window, tray icon, and native dialogs.',
          )}
          tooltipLabel={t('common.more_info', 'More information')}
          action={
            <SegmentedControl
              className="max-w-full overflow-x-auto"
              ariaLabel={t('theme.label', 'Appearance')}
              options={themeOptions}
              value={theme}
              onChange={onThemeChange}
            />
          }
        />
      </Card>

      {/* 界面语言（即时生效） */}
      <Card>
        <CardHeader
          className="mb-0"
          title={languageTitle}
          description={t(
            'settings.ui.language_hint',
            'Applies immediately across window and system tray.',
          )}
          tooltip={t(
            'settings.ui.language_tooltip',
            'Switch between System Default, Simplified Chinese, and English without restarting.',
          )}
          tooltipLabel={t('common.more_info', 'More information')}
          action={
            <div className="w-full sm:w-[210px]">
              <Select
                id="settings-language-select"
                label={languageTitle}
                options={languageOptions}
                value={language}
                placeholder={t('common.select_placeholder', 'Select…')}
                onChange={onLanguageChange}
              />
            </div>
          }
        />
      </Card>
    </>
  );
});
