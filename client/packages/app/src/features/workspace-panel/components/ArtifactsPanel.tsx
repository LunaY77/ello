import { Check, Copy, FileText, ListTree } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  extractMarkdownHeadings,
  type ArtifactHeading,
} from './artifacts-helpers';

import { Button } from '@/components/ui/button';
import { useWorktreeFile } from '@/features/connection';
import { Markdown } from '@/features/session';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface ArtifactsPanelProps {
  title?: string;
  filePath?: string | null;
  worktreeId?: string | null;
  contentOverride?: string;
}

/**
 * C26 · 独立 Artifacts Markdown 预览视图（对接 PanelTabKind: 'artifacts'）：
 * - 顶部单行标题 + 复制路径 + 目录锚点轻切
 * - 正文复用 C18 Markdown 组件（支持代码块横向滚动与文件/Bot 引用联动）
 */
export function ArtifactsPanel({
  title,
  filePath = null,
  worktreeId = null,
  contentOverride,
}: ArtifactsPanelProps) {
  const { pick } = useI18n();
  const fileQuery = useWorktreeFile(
    !contentOverride ? worktreeId : null,
    !contentOverride ? (filePath ?? '') : '',
  );

  const [tocOpen, setTocOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const [activeHeadingId, setActiveHeadingId] = useState<string | null>(null);
  const bodyRef = useRef<HTMLDivElement>(null);

  const content = contentOverride ?? fileQuery.data?.content ?? '';
  const displayTitle =
    title ||
    (filePath ? filePath.split('/').pop() || filePath : null) ||
    pick({ zh: '文档预览', en: 'Artifact' });

  const headings = useMemo(() => extractMarkdownHeadings(content), [content]);

  useEffect(() => {
    const container = bodyRef.current;
    if (!container) return;
    const patchTabIndex = () => {
      const scrollables = container.querySelectorAll<HTMLElement>(
        'pre, [data-streamdown="code-block-body"], [class*="overflow-x-auto"]',
      );
      for (const el of scrollables) {
        if (!el.hasAttribute('tabindex')) {
          el.setAttribute('tabindex', '0');
        }
      }
    };
    patchTabIndex();
    const observer = new MutationObserver(patchTabIndex);
    observer.observe(container, { childList: true, subtree: true });
    return () => {
      observer.disconnect();
    };
  }, [content]);

  const handleCopyPath = async () => {
    const valueToCopy = filePath ?? displayTitle;
    try {
      await navigator.clipboard.writeText(valueToCopy);
      setCopied(true);
      toast.success(pick({ zh: '已复制路径', en: 'Path copied' }));
      setTimeout(() => {
        setCopied(false);
      }, 1500);
    } catch {
      toast.error(pick({ zh: '复制失败', en: 'Failed to copy' }));
    }
  };

  const handleJumpToHeading = (heading: ArtifactHeading) => {
    setActiveHeadingId(heading.id);
    const container = bodyRef.current;
    if (!container) return;
    const nodes = container.querySelectorAll<HTMLElement>('h1, h2, h3');
    const target =
      Array.from(nodes).find(
        (node) => node.textContent.trim() === heading.text,
      ) ?? nodes[heading.index];
    if (target && typeof target.scrollIntoView === 'function') {
      target.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  };

  return (
    <div
      data-testid="artifacts-panel"
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {/* Top single-line title + copy path + TOC toggle */}
      <div className="flex h-9 shrink-0 items-center gap-1.5 border-b border-border px-3">
        <FileText
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span
          title={filePath ?? displayTitle}
          className="min-w-0 flex-1 truncate text-xs font-medium text-foreground"
        >
          {displayTitle}
        </span>

        {filePath ? (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            aria-label={pick({ zh: '复制路径', en: 'Copy path' })}
            onClick={() => {
              void handleCopyPath();
            }}
            className="h-6 gap-1 px-1.5 text-[11px]"
          >
            {copied ? (
              <Check aria-hidden className="size-3 text-success" />
            ) : (
              <Copy aria-hidden className="size-3" />
            )}
            <span>{pick({ zh: '复制路径', en: 'Copy path' })}</span>
          </Button>
        ) : null}

        {headings.length > 0 ? (
          <Button
            type="button"
            variant={tocOpen ? 'secondary' : 'ghost'}
            size="xs"
            aria-pressed={tocOpen}
            title={pick({ zh: '目录锚点', en: 'Table of contents' })}
            onClick={() => {
              setTocOpen((prev) => !prev);
            }}
            className="h-6 gap-1 px-1.5 text-[11px]"
          >
            <ListTree aria-hidden className="size-3" />
            <span>{pick({ zh: '目录', en: 'TOC' })}</span>
            <span className="font-mono text-[10px] tabular-nums opacity-75">
              {headings.length}
            </span>
          </Button>
        ) : null}
      </div>

      {/* Collapsible compact TOC bar */}
      {tocOpen && headings.length > 0 ? (
        <nav
          aria-label={pick({ zh: '目录锚点', en: 'Table of contents' })}
          data-testid="artifacts-toc"
          className="flex max-h-40 shrink-0 flex-col gap-0.5 overflow-y-auto border-b border-border bg-muted/30 px-2.5 py-2"
        >
          {headings.map((h) => (
            <button
              key={h.id}
              type="button"
              onClick={() => {
                handleJumpToHeading(h);
              }}
              className={cn(
                'truncate rounded-[5px] px-2 py-1 text-left text-xs transition-colors hover:bg-accent/60 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring',
                h.level === 2 && 'pl-4',
                h.level === 3 && 'pl-6 text-[11px]',
                activeHeadingId === h.id
                  ? 'bg-accent font-medium text-accent-foreground'
                  : 'text-muted-foreground',
              )}
            >
              {h.text}
            </button>
          ))}
        </nav>
      ) : null}

      {/* Markdown body with horizontal code scrolling */}
      <div
        ref={bodyRef}
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-4"
      >
        {content.trim() ? (
          <div className="mx-auto max-w-[72ch] text-sm leading-relaxed text-foreground [&_pre]:overflow-x-auto">
            <Markdown text={content} streaming={false} />
          </div>
        ) : (
          <div className="flex h-full items-center justify-center py-12 text-xs text-muted-foreground">
            {pick({ zh: '暂无文档内容', en: 'No artifact content' })}
          </div>
        )}
      </div>
    </div>
  );
}
