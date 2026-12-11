import { useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronUp,
  FileCode2,
  FileJson,
  FileText,
  Globe,
  Image as ImageIcon,
} from 'lucide-react';
import { memo, useState } from 'react';

import type { DeliverableCategory, DeliverableItem } from './deliverables';
import { ImageLightbox } from './ImageLightbox';
import {
  collectTreeFilePaths,
  openInternalResource,
} from './transcript-ref-actions';

import { useProjects } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { TreeResponse } from '@/lib/api';

const DEFAULT_VISIBLE_LIMIT = 4;

function DeliverableIcon({ category }: { category: DeliverableCategory }) {
  switch (category) {
    case 'html':
      return <Globe aria-hidden className="size-3.5 shrink-0 text-link" />;
    case 'markdown':
      return (
        <FileText
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      );
    case 'image':
      return <ImageIcon aria-hidden className="size-3.5 shrink-0 text-link" />;
    case 'data':
      return (
        <FileJson
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      );
    case 'code':
    default:
      return (
        <FileCode2
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      );
  }
}

function shortFileName(filePath: string): string {
  const parts = filePath.split('/').filter(Boolean);
  return parts.at(-1) ?? filePath;
}

function readCachedFilePaths(
  queryClient: ReturnType<typeof useQueryClient>,
): string[] {
  const entries = queryClient.getQueriesData<TreeResponse>({
    queryKey: ['worktree'],
  });
  const paths = new Set<string>();
  for (const [, data] of entries) {
    if (data && Array.isArray(data.entries)) {
      for (const filePath of collectTreeFilePaths(data.entries)) {
        paths.add(filePath);
      }
    }
  }
  return Array.from(paths);
}

export interface DeliverablePillsBarProps {
  items: readonly DeliverableItem[];
  /** Storybook / 测试点击拦截回调。 */
  onOpenDeliverable?: (item: DeliverableItem) => void;
  /** 可选覆盖默认最大平铺数量（默认 4）。 */
  maxVisible?: number;
}

/**
 * 消息底部自动产物胶囊栏（Deliverable Pills）：
 * - 克制单色胶囊（类型图标 + 短文件名），默认最多平铺 4 枚，超出折叠为 `+N 个文件 ▾`；
 * - 单击直开 Bot Spaces v2 右分屏富预览（`.html` → 沙箱预览、`.md` → Markdown 富预览、图片 → Lightbox + 右分屏）。
 */
export const DeliverablePillsBar = memo(function DeliverablePillsBar({
  items,
  onOpenDeliverable,
  maxVisible = DEFAULT_VISIBLE_LIMIT,
}: DeliverablePillsBarProps) {
  const { pick } = useI18n();
  const queryClient = useQueryClient();
  const { projects } = useProjects();
  const [expanded, setExpanded] = useState(false);
  const [lightboxPath, setLightboxPath] = useState<string | null>(null);

  if (items.length === 0) return null;

  const limit = Math.max(1, maxVisible);
  const hasOverflow = items.length > limit;
  const visibleItems = expanded || !hasOverflow ? items : items.slice(0, limit);
  const hiddenCount = items.length - limit;

  const handleOpen = (item: DeliverableItem, openExternal: boolean) => {
    if (onOpenDeliverable) {
      onOpenDeliverable(item);
      return;
    }
    openInternalResource(
      { path: item.path, isDir: false, label: item.label },
      { filePaths: readCachedFilePaths(queryClient), projects },
      {
        openExternal,
        onOpenImageLightbox: (resolvedPath) => {
          setLightboxPath(resolvedPath);
        },
      },
    );
  };

  return (
    <>
      <div
        data-testid="deliverable-pills-bar"
        aria-label={pick({ zh: '产出文件', en: 'Deliverables' })}
        className="mt-2.5 flex flex-wrap items-center gap-1.5"
      >
        {visibleItems.map((item) => {
          const name = item.label || shortFileName(item.path);
          return (
            <button
              key={item.path}
              type="button"
              data-testid="deliverable-pill"
              data-deliverable-path={item.path}
              data-deliverable-category={item.category}
              title={item.path}
              onClick={(event) => {
                handleOpen(item, event.metaKey || event.ctrlKey);
              }}
              className="inline-flex h-7 max-w-[220px] cursor-pointer items-center gap-1.5 rounded-md border border-border bg-secondary/60 px-2 text-xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
            >
              <DeliverableIcon category={item.category} />
              <span className="truncate font-mono text-[11.5px]">{name}</span>
            </button>
          );
        })}

        {hasOverflow && (
          <button
            type="button"
            data-testid="deliverable-pills-toggle"
            aria-expanded={expanded}
            onClick={() => {
              setExpanded((prev) => !prev);
            }}
            className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-border bg-background px-2 text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span>
              {expanded
                ? pick({ zh: '收起', en: 'Show less' })
                : pick({
                    zh: `+${hiddenCount} 个文件`,
                    en: `+${hiddenCount} more`,
                  })}
            </span>
            {expanded ? (
              <ChevronUp aria-hidden className="size-3" />
            ) : (
              <ChevronDown aria-hidden className="size-3" />
            )}
          </button>
        )}
      </div>

      {lightboxPath && (
        <ImageLightbox
          open
          filePath={lightboxPath}
          onOpenChange={(open) => {
            if (!open) setLightboxPath(null);
          }}
          onOpenInRightSplit={(targetPath) => {
            openInternalResource(
              { path: targetPath, isDir: false },
              { filePaths: readCachedFilePaths(queryClient), projects },
            );
          }}
        />
      )}
    </>
  );
});
