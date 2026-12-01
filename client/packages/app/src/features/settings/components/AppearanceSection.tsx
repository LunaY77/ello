import { Button } from '@/components/ui/button';
import { useI18n, type MessageKey } from '@/hooks/use-i18n';
import { isDesktop } from '@/lib/platform';
import {
  ACCENTS,
  FONT_SIZE,
  usePrefsStore,
  type Accent,
  type Theme,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

const THEME_CARDS: readonly { value: Theme; key: MessageKey }[] = [
  { value: 'light', key: 'settings.light' },
  { value: 'dark', key: 'settings.dark' },
  { value: 'system', key: 'settings.system' },
];

const ACCENT_META: Record<Accent, { label: string; dotClass: string }> = {
  indigo: { label: 'Indigo', dotClass: 'bg-bot-indigo' },
  cerulean: { label: 'Cerulean', dotClass: 'bg-bot-cerulean' },
  jade: { label: 'Jade', dotClass: 'bg-bot-jade' },
  iris: { label: 'Iris', dotClass: 'bg-bot-iris' },
};

function ThemeWireframe({ kind }: { kind: Theme }) {
  if (kind === 'system') {
    return (
      <span
        aria-hidden="true"
        className="relative flex h-14 w-full overflow-hidden rounded-md border border-border"
      >
        <span className="flex w-1/2 flex-col gap-1 bg-background p-1.5">
          <span className="h-1.5 w-3/4 rounded-full bg-muted-foreground/30" />
          <span className="h-1.5 w-1/2 rounded-full bg-muted-foreground/20" />
          <span className="mt-auto h-2 w-2/3 rounded-sm bg-primary/70" />
        </span>
        <span className="flex w-1/2 flex-col gap-1 border-l border-border bg-foreground/90 p-1.5">
          <span className="h-1.5 w-3/4 rounded-full bg-background/30" />
          <span className="h-1.5 w-1/2 rounded-full bg-background/20" />
          <span className="mt-auto h-2 w-2/3 rounded-sm bg-primary" />
        </span>
      </span>
    );
  }

  const isDarkPreview = kind === 'dark';
  return (
    <span
      aria-hidden="true"
      className={cn(
        'flex h-14 w-full overflow-hidden rounded-md border border-border',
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
        <span className="h-2 w-1/2 rounded-sm bg-primary/80" />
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

/** 设置 · 外观与语言：浅色/深色/系统线框卡片、4 个强调色圆点、中/EN 语言切换与桌面字号。 */
export function AppearanceSection() {
  const { locale, setLocale, t, pick } = useI18n();
  const desktop = isDesktop();
  const theme = usePrefsStore((state) => state.theme);
  const setTheme = usePrefsStore((state) => state.setTheme);
  const accent = usePrefsStore((state) => state.accent);
  const setAccent = usePrefsStore((state) => state.setAccent);
  const fontSize = usePrefsStore((state) => state.fontSize);
  const setFontSize = usePrefsStore((state) => state.setFontSize);

  return (
    <div className="flex flex-col gap-6 text-sm">
      <h2 className="text-base font-medium text-foreground">
        {t('settings.appearance')}
      </h2>

      {/* Theme wireframe cards */}
      <section className="flex flex-col gap-2.5">
        <h3 className="text-xs font-medium text-muted-foreground">
          {t('settings.theme')}
        </h3>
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
                  'flex flex-col items-center gap-2 rounded-xl border p-2.5 text-xs font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  active
                    ? 'border-primary bg-primary/5 text-foreground'
                    : 'border-border bg-card text-muted-foreground hover:bg-accent/50 hover:text-foreground',
                )}
              >
                <ThemeWireframe kind={item.value} />
                <span>{t(item.key)}</span>
              </button>
            );
          })}
        </div>
      </section>

      {/* 4 Accent color orbs */}
      <section className="flex flex-col gap-2.5">
        <h3 className="text-xs font-medium text-muted-foreground">
          {t('settings.accent')}
        </h3>
        <div
          role="group"
          aria-label={t('settings.accent')}
          className="flex flex-wrap gap-2"
        >
          {ACCENTS.map((item) => {
            const meta = ACCENT_META[item];
            const active = accent === item;
            return (
              <button
                key={item}
                type="button"
                aria-pressed={active}
                onClick={() => {
                  setAccent(item);
                }}
                className={cn(
                  'inline-flex items-center gap-2 rounded-full border px-3 py-1.5 text-xs font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  active
                    ? 'border-primary bg-primary/10 text-foreground'
                    : 'border-border bg-card text-muted-foreground hover:bg-accent hover:text-foreground',
                )}
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    'size-3.5 rounded-full ring-1 ring-border',
                    meta.dotClass,
                  )}
                />
                <span>{meta.label}</span>
              </button>
            );
          })}
        </div>
      </section>

      {/* Language toggle */}
      <section className="flex flex-col gap-2.5">
        <h3 className="text-xs font-medium text-muted-foreground">
          {t('settings.language')}
        </h3>
        <div
          role="group"
          aria-label={t('settings.language')}
          className="inline-flex w-fit rounded-md border border-border bg-muted/50 p-0.5"
        >
          <button
            type="button"
            aria-pressed={locale === 'zh-CN'}
            onClick={() => {
              setLocale('zh-CN');
            }}
            className={cn(
              'rounded-sm px-3 py-1 text-xs font-medium transition-colors',
              locale === 'zh-CN'
                ? 'bg-background text-foreground shadow-sm'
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
              'rounded-sm px-3 py-1 text-xs font-medium transition-colors',
              locale === 'en'
                ? 'bg-background text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            English
          </button>
        </div>
      </section>

      {/* Desktop font size controls */}
      {desktop && (
        <section className="flex flex-col gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">
            {pick({ zh: '界面字号', en: 'Interface font size' })}
          </h3>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              aria-label={pick({ zh: '缩小字号', en: 'Decrease font size' })}
              disabled={fontSize <= FONT_SIZE.min}
              onClick={() => {
                setFontSize(fontSize - 1);
              }}
            >
              A−
            </Button>
            <span className="w-12 text-center tabular-nums" aria-live="polite">
              {fontSize}px
            </span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              aria-label={pick({ zh: '放大字号', en: 'Increase font size' })}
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
        </section>
      )}
    </div>
  );
}
