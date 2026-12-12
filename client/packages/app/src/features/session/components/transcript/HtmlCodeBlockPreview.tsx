import { Check, Code2, Copy, Eye } from 'lucide-react';
import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';

import { extractElloThemeVars } from './ello-visual-security';
import {
  sanitizeStaticHtmlPreview,
  wrapStaticHtmlPreviewWithTheme,
} from './html-preview-sanitize';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface HtmlCodeBlockPreviewProps {
  codeText: string;
  children: ReactNode;
  /** 可选初始视图覆盖（生产默认严格为 `'preview'`）。 */
  defaultMode?: 'preview' | 'code';
}

/**
 * 气泡内完整 HTML 代码块双态卡片（冻结规范 §1.2）：
 * - 默认 `mode = 'preview'` 直接呈现静态零脚本预览（`<iframe sandbox="" referrerPolicy="no-referrer">`），并随宿主亮暗主题热同步防白闪；
 * - 顶栏左置 `html` 静默标签，右置 `预览 | 源码` `0ms` 双态分段切换器与一键复制源码按钮；
 * - 源码态零逐行深灰胶囊底色，支持横向滚动。
 */
export const HtmlCodeBlockPreview = memo(function HtmlCodeBlockPreview({
  codeText,
  children,
  defaultMode = 'preview',
}: HtmlCodeBlockPreviewProps) {
  const { pick } = useI18n();
  const [mode, setMode] = useState<'preview' | 'code'>(defaultMode);
  const [copied, setCopied] = useState(false);
  const [themeSnapshot, setThemeSnapshot] = useState(() =>
    extractElloThemeVars(),
  );
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (typeof document === 'undefined') return;
    // 在 ThemeRoot/ThemeEffect 的 useLayoutEffect 切换 .dark 后主动重算一次主题变量，避免暗黑首帧白闪
    setThemeSnapshot(extractElloThemeVars());
    const observer = new MutationObserver(() => {
      setThemeSnapshot(extractElloThemeVars());
    });
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class', 'data-theme'],
    });
    return () => {
      observer.disconnect();
    };
  }, []);

  useEffect(
    () => () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    },
    [],
  );

  const sanitizedDoc = useMemo(() => {
    if (mode !== 'preview') return '';
    return wrapStaticHtmlPreviewWithTheme(
      sanitizeStaticHtmlPreview(codeText),
      themeSnapshot.dark,
      themeSnapshot.vars,
    );
  }, [codeText, mode, themeSnapshot]);

  const handleCopy = useCallback(() => {
    if (
      typeof navigator !== 'undefined' &&
      typeof navigator.clipboard.writeText === 'function'
    ) {
      void navigator.clipboard.writeText(codeText).catch(() => undefined);
    }
    setCopied(true);
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      setCopied(false);
    }, 1500);
  }, [codeText]);

  return (
    <div
      data-testid="html-code-block-wrapper"
      data-mode={mode}
      className="my-2.5 w-full overflow-hidden rounded-[10px] border border-border bg-card"
    >
      <div className="flex h-8 items-center justify-between border-b border-border/70 bg-muted/35 px-2.5 select-none">
        <span className="font-mono text-2xs leading-[16px] text-muted-foreground lowercase">
          html
        </span>
        <div className="flex items-center gap-1.5">
          <div
            role="tablist"
            aria-label={pick({ zh: 'HTML 视图切换', en: 'HTML view toggle' })}
            className="inline-flex h-6 items-center gap-0.5 rounded-[7px] border border-border/60 bg-muted/80 p-0.5 text-2xs"
          >
            <button
              type="button"
              role="tab"
              aria-selected={mode === 'preview'}
              data-testid="html-block-tab-preview"
              onClick={() => {
                setMode('preview');
              }}
              className={cn(
                'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[5px] px-2 font-medium focus-visible:outline-2 focus-visible:outline-ring',
                mode === 'preview'
                  ? 'bg-background text-foreground shadow-sm dark:border dark:border-border/60 dark:bg-popover'
                  : 'pointer-hover:hover:text-foreground text-muted-foreground',
              )}
            >
              <Eye aria-hidden className="size-3" />
              <span>{pick({ zh: '预览', en: 'Preview' })}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={mode === 'code'}
              data-testid="html-block-tab-code"
              onClick={() => {
                setMode('code');
              }}
              className={cn(
                'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[5px] px-2 font-medium focus-visible:outline-2 focus-visible:outline-ring',
                mode === 'code'
                  ? 'bg-background text-foreground shadow-sm dark:border dark:border-border/60 dark:bg-popover'
                  : 'pointer-hover:hover:text-foreground text-muted-foreground',
              )}
            >
              <Code2 aria-hidden className="size-3" />
              <span>{pick({ zh: '源码', en: 'Source' })}</span>
            </button>
          </div>

          <button
            type="button"
            data-testid="html-block-copy"
            aria-label={
              copied
                ? pick({ zh: '已复制', en: 'Copied' })
                : pick({ zh: '复制代码', en: 'Copy code' })
            }
            title={
              copied
                ? pick({ zh: '已复制', en: 'Copied' })
                : pick({ zh: '复制代码', en: 'Copy code' })
            }
            onClick={handleCopy}
            className={cn(
              'inline-flex size-6 cursor-pointer items-center justify-center rounded-[6px] transition-[transform,color,background-color] duration-[120ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]',
              copied
                ? 'text-success'
                : 'pointer-hover:hover:bg-accent pointer-hover:hover:text-foreground text-muted-foreground',
            )}
          >
            {copied ? (
              <Check aria-hidden className="size-[13px]" />
            ) : (
              <Copy aria-hidden className="size-[13px]" />
            )}
          </button>
        </div>
      </div>

      {mode === 'preview' ? (
        <iframe
          data-testid="html-code-block-preview-iframe"
          title={pick({ zh: 'HTML 预览', en: 'HTML preview' })}
          sandbox=""
          referrerPolicy="no-referrer"
          srcDoc={sanitizedDoc}
          className="block h-[260px] max-h-[420px] min-h-[120px] w-full border-0 bg-background"
        />
      ) : (
        <div className="bg-card px-3.5 py-3 font-mono text-[12.5px] leading-[1.6] text-foreground [&>pre]:m-0 [&>pre]:overflow-x-auto [&>pre]:rounded-none [&>pre]:border-0 [&>pre]:bg-transparent [&>pre]:p-0">
          {children}
        </div>
      )}
    </div>
  );
});
