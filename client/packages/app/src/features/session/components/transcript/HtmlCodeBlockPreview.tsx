import { Code2, Eye } from 'lucide-react';
import { memo, useMemo, useState, type ReactNode } from 'react';

import { sanitizeStaticHtmlPreview } from './html-preview-sanitize';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface HtmlCodeBlockPreviewProps {
  codeText: string;
  children: ReactNode;
}

/**
 * 气泡内完整 HTML 代码块右上角 `Code | Preview` 零脚本切换容器：
 * 切至 Preview 时经清洗后渲染在 `<iframe sandbox="" referrerPolicy="no-referrer">` 中。
 */
export const HtmlCodeBlockPreview = memo(function HtmlCodeBlockPreview({
  codeText,
  children,
}: HtmlCodeBlockPreviewProps) {
  const { pick } = useI18n();
  const [mode, setMode] = useState<'code' | 'preview'>('code');
  const sanitized = useMemo(
    () => (mode === 'preview' ? sanitizeStaticHtmlPreview(codeText) : ''),
    [codeText, mode],
  );

  return (
    <div
      data-testid="html-code-block-wrapper"
      className="relative my-2 overflow-hidden rounded-lg border border-border bg-card"
    >
      <div className="flex h-8 items-center justify-between border-b border-border bg-muted/50 px-2.5">
        <span className="font-mono text-2xs text-muted-foreground">html</span>
        <div
          role="tablist"
          aria-label={pick({ zh: 'HTML 视图切换', en: 'HTML view toggle' })}
          className="inline-flex h-6 items-center rounded-md border border-border bg-background p-0.5 text-2xs"
        >
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'code'}
            data-testid="html-block-tab-code"
            onClick={() => {
              setMode('code');
            }}
            className={cn(
              'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[4px] px-2 font-medium transition-colors',
              mode === 'code'
                ? 'bg-secondary text-foreground'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            <Code2 aria-hidden className="size-3" />
            <span>{pick({ zh: '源码', en: 'Code' })}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === 'preview'}
            data-testid="html-block-tab-preview"
            onClick={() => {
              setMode('preview');
            }}
            className={cn(
              'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[4px] px-2 font-medium transition-colors',
              mode === 'preview'
                ? 'bg-secondary text-foreground'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            <Eye aria-hidden className="size-3" />
            <span>{pick({ zh: '预览', en: 'Preview' })}</span>
          </button>
        </div>
      </div>

      {mode === 'preview' ? (
        <iframe
          data-testid="html-code-block-preview-iframe"
          title={pick({ zh: 'HTML 代码零脚本预览', en: 'Static HTML preview' })}
          sandbox=""
          referrerPolicy="no-referrer"
          srcDoc={sanitized}
          className="block h-[260px] w-full border-0 bg-background"
        />
      ) : (
        <div className="[&>pre]:m-0 [&>pre]:rounded-none [&>pre]:border-0">
          {children}
        </div>
      )}
    </div>
  );
});
