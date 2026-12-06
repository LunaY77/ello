import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import { isDesktop } from '@/lib/platform';
import { FONT_SIZE, usePrefsStore, type Theme } from '@/store/prefs';
import { cn } from '@/utils/cn';

const THEME_CARDS: readonly { value: Theme; key: MessageKey }[] = [
  { value: 'light', key: 'settings.light' },
  { value: 'dark', key: 'settings.dark' },
  { value: 'system', key: 'settings.system' },
];

function ThemeWireframe({ kind }: { kind: Theme }) {
  if (kind === 'system') {
    return (
      <span
        aria-hidden="true"
        className="relative flex h-14 w-full overflow-hidden rounded-[6px] border border-border"
      >
        <span className="flex w-1/2 flex-col gap-1 bg-background p-1.5">
          <span className="h-1.5 w-3/4 rounded-full bg-muted-foreground/30" />
          <span className="h-1.5 w-1/2 rounded-full bg-muted-foreground/20" />
          <span className="mt-auto h-2 w-2/3 rounded-sm bg-foreground/70" />
        </span>
        <span className="flex w-1/2 flex-col gap-1 border-l border-border bg-foreground/90 p-1.5">
          <span className="h-1.5 w-3/4 rounded-full bg-background/30" />
          <span className="h-1.5 w-1/2 rounded-full bg-background/20" />
          <span className="mt-auto h-2 w-2/3 rounded-sm bg-background/80" />
        </span>
      </span>
    );
  }

  const isDarkPreview = kind === 'dark';
  return (
    <span
      aria-hidden="true"
      className={cn(
        'flex h-14 w-full overflow-hidden rounded-[6px] border border-border',
        isDarkPreview ? 'bg-foreground/90' : 'bg-background',
      )}
    >
      <span
        className={cn(
          'flex w-1/3 flex-col gap-1 border-r p-1.5',
          isDarkPreview
            ? 'border-background/15 bg-foreground'
            : 'border-border bg-sidebar',
        )}
      >
        <span
          className={cn(
            'h-1.5 w-4/5 rounded-full',
            isDarkPreview ? 'bg-background/30' : 'bg-muted-foreground/30',
          )}
        />
        <span
          className={cn(
            'h-1.5 w-3/5 rounded-full',
            isDarkPreview ? 'bg-background/20' : 'bg-muted-foreground/20',
          )}
        />
        <span
          className={cn(
            'h-1.5 w-4/5 rounded-full',
            isDarkPreview ? 'bg-background/20' : 'bg-muted-foreground/20',
          )}
        />
      </span>
      <span className="flex flex-1 flex-col gap-1.5 p-1.5">
        <span
          className={cn(
            'h-2 w-1/2 rounded-sm',
            isDarkPreview ? 'bg-background/75' : 'bg-foreground/75',
          )}
        />
        <span
          className={cn(
            'h-1.5 w-full rounded-full',
            isDarkPreview ? 'bg-background/25' : 'bg-muted-foreground/25',
          )}
        />
        <span
          className={cn(
            'h-1.5 w-2/3 rounded-full',
            isDarkPreview ? 'bg-background/20' : 'bg-muted-foreground/20',
          )}
        />
      </span>
    </span>
  );
}

/** C30 · 外观与语言：纯中性亮/暗/系统线框预览卡、中/EN 语言切换与桌面字号调节。 */
export function AppearanceSection() {
  const { locale, setLocale, t, pick } = useI18n();
  const desktop = isDesktop();
  const theme = usePrefsStore((state) => state.theme);
  const setTheme = usePrefsStore((state) => state.setTheme);
  const fontSize = usePrefsStore((state) => state.fontSize);
  const setFontSize = usePrefsStore((state) => state.setFontSize);
  const { query, sectionMatched } = useSettingsSearch();

  const showThemeCards =
    query.trim().length === 0 ||
    sectionMatched ||
    matchesSettingsQuery(
      query,
      t('settings.theme'),
      t('settings.light'),
      t('settings.dark'),
      t('settings.system'),
      'theme appearance light dark system 主题 浅色 深色 跟随系统',
    );

  return (
    <div className="flex flex-col gap-5 text-sm">
      <SettingsSectionHeader
        title={t('settings.appearance')}
        description={pick({
          zh: '选择界面明暗主题、显示语言与桌面端字体比例。',
          en: 'Choose interface theme, display language, and desktop font scale.',
        })}
      />

      <SettingsGroup title={t('settings.theme')}>
        {showThemeCards && (
          <div className="p-4">
            <div
              role="group"
              aria-label={t('settings.theme')}
              className="grid grid-cols-3 gap-2.5"
            >
              {THEME_CARDS.map((item) => {
                const active = theme === item.value;
                return (
                  <button
                    key={item.value}
                    type="button"
                    aria-pressed={active}
                    onClick={() => {
                      setTheme(item.value);
                    }}
                    className={cn(
                      'flex flex-col items-center gap-2 rounded-[8px] border p-2.5 text-[12px] font-medium transition-colors outline-none focus-visible:ring-1 focus-visible:ring-ring',
                      active
                        ? 'border-foreground bg-accent/40 text-foreground'
                        : 'border-border bg-background text-muted-foreground hover:bg-accent/30 hover:text-foreground',
                    )}
                  >
                    <ThemeWireframe kind={item.value} />
                    <span>{t(item.key)}</span>
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </SettingsGroup>

      <SettingsGroup
        title={pick({ zh: '语言与排版', en: 'Language & typography' })}
      >
        <SettingsRow
          title={t('settings.language')}
          description={pick({
            zh: '立即切换界面文案与日期格式',
            en: 'Switch UI copy and date formatting immediately',
          })}
          searchText="language locale zh en 简体中文 English 语言"
          control={
            <div
              role="group"
              aria-label={t('settings.language')}
              className="inline-flex rounded-[6px] border border-border bg-muted/50 p-0.5"
            >
              <button
                type="button"
                aria-pressed={locale === 'zh-CN'}
                onClick={() => {
                  setLocale('zh-CN');
                }}
                className={cn(
                  'h-6 rounded-[4px] px-3 text-[12px] font-medium transition-colors',
                  locale === 'zh-CN'
                    ? 'bg-background text-foreground shadow-xs'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                简体中文
              </button>
              <button
                type="button"
                aria-pressed={locale === 'en'}
                onClick={() => {
                  setLocale('en');
                }}
                className={cn(
                  'h-6 rounded-[4px] px-3 text-[12px] font-medium transition-colors',
                  locale === 'en'
                    ? 'bg-background text-foreground shadow-xs'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                English
              </button>
            </div>
          }
        />

        {desktop && (
          <SettingsRow
            title={pick({ zh: '界面字号', en: 'Interface font size' })}
            description={pick({
              zh: `调整桌面端全局基准字号（${FONT_SIZE.min}–${FONT_SIZE.max}px）`,
              en: `Adjust desktop base font size (${FONT_SIZE.min}–${FONT_SIZE.max}px)`,
            })}
            searchText="font size zoom 字号 缩放"
            control={
              <div className="flex items-center gap-1.5">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  aria-label={pick({
                    zh: '缩小字号',
                    en: 'Decrease font size',
                  })}
                  disabled={fontSize <= FONT_SIZE.min}
                  onClick={() => {
                    setFontSize(fontSize - 1);
                  }}
                >
                  A−
                </Button>
                <span
                  className="w-11 text-center text-[12px] font-medium tabular-nums"
                  aria-live="polite"
                >
                  {fontSize}px
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  aria-label={pick({
                    zh: '放大字号',
                    en: 'Increase font size',
                  })}
                  disabled={fontSize >= FONT_SIZE.max}
                  onClick={() => {
                    setFontSize(fontSize + 1);
                  }}
                >
                  A+
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={fontSize === FONT_SIZE.default}
                  onClick={() => {
                    setFontSize(FONT_SIZE.default);
                  }}
                >
                  {pick({ zh: '恢复默认', en: 'Reset' })}
                </Button>
              </div>
            }
          />
        )}
      </SettingsGroup>
    </div>
  );
}
