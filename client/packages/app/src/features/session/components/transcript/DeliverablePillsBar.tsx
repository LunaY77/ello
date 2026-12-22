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
import { memo, useMemo, useState } from 'react';

import {
  isChatScratchPath,
  type DeliverableCategory,
  type DeliverableItem,
} from './deliverables';
import { ImageLightbox } from './ImageLightbox';
import {
  extractSessionTouchedPaths,
  openInternalResource,
  readScopedWorktreeTreePaths,
  type WorkspaceRefContext,
} from './transcript-ref-actions';

import {
  queryKeys,
  useBootstrapWorktrees,
  useBots,
  useProjects,
  useSession,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { RecordsPage } from '@/lib/api';
import {
  extractBotIdFromSpaceKey,
  useActiveSpaceKey,
  useLastBotSpaceKey,
  useSpacesByKey,
} from '@/store/workbench';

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

export interface DeliverablePillsBarProps {
  items: readonly DeliverableItem[];
  /** 当前会话 ID（从对话流直传，确保准确解析当前会话绑定的 Worktree）。 */
  sessionId?: string | null;
  /** Storybook / 测试点击拦截回调。 */
  onOpenDeliverable?: (item: DeliverableItem) => void;
  /** 可选覆盖默认最大平铺数量（默认 4）。 */
  maxVisible?: number;
}

/**
 * 在当前页面定位并平滑滚动至已渲染的 `::ello-visual` 卡片，避免对 `chat-scratch` 误发 `file://` 导航。
 */
function focusInlineVisualCard(filename: string): boolean {
  if (typeof document === 'undefined' || !filename) return false;
  const cards = document.querySelectorAll<HTMLElement>(
    '[data-testid="ello-visual-card"]',
  );
  for (const card of cards) {
    if (card.dataset.visualFile === filename) {
      if (typeof card.scrollIntoView === 'function') {
        card.scrollIntoView({ behavior: 'smooth', block: 'center' });
      }
      return true;
    }
  }
  return false;
}

/**
 * 消息底部自动产物胶囊栏（Deliverable Pills）：
 * - 克制单色胶囊（类型图标 + 短文件名），默认最多平铺 4 枚，超出折叠为 `+N 个文件 ▾`；
 * - 单击直开 Bot Spaces v2 右分屏（工作区 `.html` → 内置浏览器 `file://`、`.md` → Markdown 富预览、图片 → Lightbox + 右分屏）；
 * - 对已内嵌渲染的 `chat-scratch` `::ello-visual` 视觉卡改为平滑定位聚焦内嵌卡片，绝不向 Electron 发送非法 `file://` 导航。
 */
export const DeliverablePillsBar = memo(function DeliverablePillsBar({
  items,
  sessionId: sessionIdProp,
  onOpenDeliverable,
  maxVisible = DEFAULT_VISIBLE_LIMIT,
}: DeliverablePillsBarProps) {
  const { pick } = useI18n();
  const queryClient = useQueryClient();
  const { projects } = useProjects();
  const { bots } = useBots({ include_paused: true });
  const bootstrapWorktrees = useBootstrapWorktrees();
  const activeSpaceKey = useActiveSpaceKey();
  const lastBotSpaceKey = useLastBotSpaceKey();
  const spacesByKey = useSpacesByKey();

  const effectiveBotId = useMemo(
    () =>
      extractBotIdFromSpaceKey(activeSpaceKey) ??
      extractBotIdFromSpaceKey(lastBotSpaceKey),
    [activeSpaceKey, lastBotSpaceKey],
  );

  const effectiveSessionId = useMemo(() => {
    if (sessionIdProp) return sessionIdProp;
    const spaceKey = activeSpaceKey ?? lastBotSpaceKey;
    const layout = spaceKey ? spacesByKey[spaceKey] : undefined;
    const primaryActive =
      layout?.primary.tabs.find((t) => t.id === layout.primary.activeTabId) ??
      layout?.primary.tabs[0];
    if (primaryActive?.kind === 'session' && primaryActive.sessionId) {
      return primaryActive.sessionId;
    }
    if (effectiveBotId) {
      const bot = bots.find((b) => b.id === effectiveBotId);
      if (bot?.home_session_id) return bot.home_session_id;
    }
    return null;
  }, [
    activeSpaceKey,
    bots,
    effectiveBotId,
    lastBotSpaceKey,
    sessionIdProp,
    spacesByKey,
  ]);

  const { data: activeSession } = useSession(effectiveSessionId);
  const activeSessionWorktreeId = activeSession?.worktree_id;
  const activeSessionProjectId = activeSession?.project_id;

  const effectiveWorktreeId = useMemo(() => {
    if (activeSessionWorktreeId) return activeSessionWorktreeId;
    const findPrimaryForProject = (projectId: string | null | undefined) => {
      if (!projectId) return null;
      const list = bootstrapWorktrees.filter((w) => w.project_id === projectId);
      return (list.find((w) => w.is_primary) ?? list[0])?.id ?? null;
    };
    const fromSessionProject = findPrimaryForProject(activeSessionProjectId);
    if (fromSessionProject) return fromSessionProject;
    const bot = effectiveBotId
      ? bots.find((b) => b.id === effectiveBotId)
      : undefined;
    return findPrimaryForProject(bot?.project_ids[0]);
  }, [
    activeSessionProjectId,
    activeSessionWorktreeId,
    bootstrapWorktrees,
    bots,
    effectiveBotId,
  ]);

  const scopedWorktrees = useMemo(() => {
    if (effectiveWorktreeId) {
      const matched = bootstrapWorktrees.find(
        (w) => w.id === effectiveWorktreeId,
      );
      if (matched) return [matched];
    }
    return bootstrapWorktrees;
  }, [bootstrapWorktrees, effectiveWorktreeId]);

  const effectiveWorktreePath = useMemo(() => {
    if (!effectiveWorktreeId) return null;
    return (
      bootstrapWorktrees.find((w) => w.id === effectiveWorktreeId)?.path ?? null
    );
  }, [bootstrapWorktrees, effectiveWorktreeId]);

  const buildContext = (): WorkspaceRefContext => {
    const { filePaths, isStale } = readScopedWorktreeTreePaths(
      queryClient,
      effectiveWorktreeId,
    );
    const transcriptPage = effectiveSessionId
      ? queryClient.getQueryData<RecordsPage>(
          queryKeys.transcript(effectiveSessionId),
        )
      : undefined;
    const touched = extractSessionTouchedPaths(transcriptPage, scopedWorktrees);
    return {
      filePaths,
      treeStale: isStale,
      projects,
      worktrees: scopedWorktrees,
      activeWorktreeId: effectiveWorktreeId,
      activeSessionId: effectiveSessionId,
      activeWorktreePath: effectiveWorktreePath,
      recentTurnTouchedPaths: touched.recentTurnTouchedPaths,
      recentTurnReadPaths: touched.recentTurnReadPaths,
      sessionTouchedPaths: touched.sessionTouchedPaths,
    };
  };

  const [expanded, setExpanded] = useState(false);
  const [lightboxPath, setLightboxPath] = useState<string | null>(null);

  const safeItems = useMemo(() => {
    if (onOpenDeliverable) return items;
    // 防御层：未内嵌为 ::ello-visual 的 chat-scratch 临时文件无法在 Electron 走 file://，不展示为死链胶囊。
    return items.filter((item) => {
      const isScratch =
        item.source === 'scratch' || isChatScratchPath(item.path);
      return !isScratch || Boolean(item.embeddedVisual);
    });
  }, [items, onOpenDeliverable]);

  if (safeItems.length === 0) return null;

  const limit = Math.max(1, maxVisible);
  const hasOverflow = safeItems.length > limit;
  const visibleItems =
    expanded || !hasOverflow ? safeItems : safeItems.slice(0, limit);
  const hiddenCount = safeItems.length - limit;

  const handleOpen = (item: DeliverableItem, openExternal: boolean) => {
    if (onOpenDeliverable) {
      onOpenDeliverable(item);
      return;
    }
    const isScratch = item.source === 'scratch' || isChatScratchPath(item.path);
    if (item.embeddedVisual || isScratch) {
      const visualFile = item.label || shortFileName(item.path);
      focusInlineVisualCard(visualFile);
      return;
    }
    openInternalResource(
      { path: item.path, isDir: false, label: item.label },
      buildContext(),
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
          const isScratchVisual =
            Boolean(item.embeddedVisual) ||
            item.source === 'scratch' ||
            isChatScratchPath(item.path);
          const tooltip = isScratchVisual
            ? pick({
                zh: `定位内嵌视觉卡：${name}`,
                en: `Focus inline visual: ${name}`,
              })
            : item.path;
          return (
            <button
              key={item.path}
              type="button"
              data-testid="deliverable-pill"
              data-deliverable-path={item.path}
              data-deliverable-category={item.category}
              title={tooltip}
              onClick={(event) => {
                handleOpen(item, event.metaKey || event.ctrlKey);
              }}
              className="ello-enter-chip ello-press-subtle inline-flex h-7 max-w-[220px] cursor-pointer items-center gap-1.5 rounded-md border border-border bg-secondary/60 px-2 text-xs font-medium text-foreground hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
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
            className="ello-press-subtle inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-border bg-background px-2 text-2xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
              buildContext(),
            );
          }}
        />
      )}
    </>
  );
});
