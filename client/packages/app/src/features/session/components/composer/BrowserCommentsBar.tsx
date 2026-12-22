import { MessageSquareText } from 'lucide-react';
import { useMemo } from 'react';

import {
  BrowserCommentsPopover,
  type BrowserCommentCardItem,
} from '@/components/browser-comments/BrowserCommentsPopover';
import { useI18n } from '@/hooks/use-i18n';
import type { BrowserElementComment } from '@/store/composer-drafts';
import { getOverlaysActions } from '@/store/overlays';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';

export interface BrowserCommentsBarProps {
  comments: readonly BrowserElementComment[];
  onRemove: (id: string) => void;
  onClearAll: () => void;
  onJumpToSite?: (url: string) => void;
  onEditComment?: (comment: BrowserElementComment) => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultExpanded?: boolean;
}

/**
 * 左侧 Composer 容器最顶部的网页元素批注触发条（1:1 对齐 Antigravity `💬 N Comments`）。
 * 点击向上弹出按网站隔离分组的悬浮 Popover，不再撑高输入框；支持站点跳转、hover Edit/Delete 与图片 Lightbox。
 */
export function BrowserCommentsBar({
  comments,
  onRemove,
  onClearAll,
  onJumpToSite,
  onEditComment,
  defaultExpanded = false,
}: BrowserCommentsBarProps) {
  const { t } = useI18n();

  const cardItems = useMemo<readonly BrowserCommentCardItem[]>(
    () =>
      comments.map((item) => ({
        id: item.id,
        url: item.url,
        pageTitle: item.pageTitle,
        faviconUrl: item.faviconUrl,
        cssSelector: item.cssSelector,
        textSnippet: item.textSnippet,
        comment: item.comment,
        screenshotUrl: item.screenshotDataUrl ?? null,
      })),
    [comments],
  );

  if (comments.length === 0) return null;

  const countLabel =
    comments.length === 1
      ? t('browser.commentsSingle')
      : t('browser.commentsPlural', { count: comments.length });

  const openBrowserInSpace = (url: string) => {
    const wbState = getWorkbenchState();
    const wbActions = getWorkbenchActions();
    const targetBotId =
      extractBotIdFromSpaceKey(wbState.activeSpaceKey) ??
      extractBotIdFromSpaceKey(wbState.lastBotSpaceKey);
    if (targetBotId) {
      wbActions.openToolTab(
        targetBotId,
        {
          kind: 'browser',
          title: url,
          url,
          reuseOrigin: true,
        },
        'secondary',
      );
    } else {
      wbActions.openPanelTab({ id: 'browser', kind: 'browser' });
    }
  };

  const handleJumpToSite = (url: string) => {
    if (onJumpToSite) {
      onJumpToSite(url);
      return;
    }
    openBrowserInSpace(url);
    getOverlaysActions().requestBrowserNavigate(url);
  };

  const handleEdit = (card: BrowserCommentCardItem) => {
    const matched = comments.find((c) => c.id === card.id);
    if (!matched) return;
    if (onEditComment) {
      onEditComment(matched);
      return;
    }
    openBrowserInSpace(matched.url);
    getOverlaysActions().requestBrowserCommentEdit(matched.url, matched.id);
  };

  return (
    <div
      data-testid="composer-browser-comments-bar"
      className="flex min-h-8 items-center rounded-t-[11px] border-b border-border bg-primary/10 px-3 py-1"
    >
      <BrowserCommentsPopover
        items={cardItems}
        defaultOpen={defaultExpanded}
        onJumpToSite={handleJumpToSite}
        onEdit={handleEdit}
        onDelete={onRemove}
        onClearAll={onClearAll}
        trigger={
          <button
            type="button"
            data-testid="composer-browser-comments-toggle"
            className="inline-flex min-w-0 items-center gap-1.5 rounded-sm py-0.5 text-left text-xs font-medium text-foreground transition-colors duration-[120ms] hover:text-primary focus-visible:outline-2 focus-visible:outline-ring"
          >
            <MessageSquareText
              aria-hidden
              className="size-3.5 shrink-0 text-primary"
            />
            <span className="truncate tabular-nums">{countLabel}</span>
          </button>
        }
      />
    </div>
  );
}
