import { CalendarClock, CornerDownRight, MessageSquare } from 'lucide-react';
import type { KeyboardEvent } from 'react';

import { formatPureBotName } from './bot-overview-helpers';
import type {
  SessionThumbnailItem,
  SessionThumbnailSize,
} from './bot-overview-types';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

/** 三档缩略图几何尺寸表（与 Bot 概览及总览画布规范对齐）。 */
const SIZE_CONFIG: Record<
  SessionThumbnailSize,
  {
    rootWidth: string;
    cardHeight: string;
    cardPadding: string;
    footerHeight: string;
    footerText: string;
    previewLinesDefault: string;
    previewLinesWithStrip: string;
    stripPosition: string;
  }
> = {
  overview: {
    rootWidth: 'w-[184px]',
    cardHeight: 'h-[116px]',
    cardPadding: 'px-[11px] pt-[10px] pb-[9px]',
    footerHeight: 'h-[28px]',
    footerText: 'text-xs',
    previewLinesDefault: 'line-clamp-3',
    previewLinesWithStrip: 'line-clamp-2',
    stripPosition: 'inset-x-[11px] bottom-[37px]',
  },
  active: {
    rootWidth: 'w-[220px]',
    cardHeight: 'h-[136px]',
    cardPadding: 'px-3 pt-2.5 pb-2.5',
    footerHeight: 'h-[30px]',
    footerText: 'text-xs',
    previewLinesDefault: 'line-clamp-4',
    previewLinesWithStrip: 'line-clamp-3',
    stripPosition: 'inset-x-3 bottom-10',
  },
  home: {
    rootWidth: 'w-[292px]',
    cardHeight: 'h-[150px]',
    cardPadding: 'px-3.5 pt-3 pb-2.5',
    footerHeight: 'h-[30px]',
    footerText: 'text-xs',
    previewLinesDefault: 'line-clamp-4',
    previewLinesWithStrip: 'line-clamp-3',
    stripPosition: 'inset-x-3.5 bottom-10',
  },
};

export interface SessionThumbnailCardProps {
  /** 仅消费 `SessionView` 列表字段的静态视图模型。 */
  readonly session: SessionThumbnailItem;
  /** 三档尺寸变体：`overview`（184×116）、`active`（220×136）、`home`（292×150）。 */
  readonly size: SessionThumbnailSize;
  /** 点击或键盘 `Enter` / `Space` 打开会话回调。 */
  readonly onOpen?: (sessionId: string) => void;
  /** 可选：点击会话卡片上的待处理任务条时，直接打开全局一叠（Deck）对应工作项。 */
  readonly onOpenItem?: (itemId: string) => void;
  readonly className?: string;
}

export type SessionThumbnailProps = SessionThumbnailCardProps;

/**
 * 静态会话缩略图卡（`Sessions/SessionThumbnails`，供 `BotOverviewPage` 与所有 Bot 画布复用）。
 *
 * 工程不变量：
 * 1. 纯静态轻 DOM 排版，严禁挂载或缩放真实 `Transcript`，严禁发起 `/records` 请求；
 * 2. 使用 `--paper` 纸面、`--paper-inset` 暗色防融边内嵌条、`--paper-lift` 轻投影与 `--radius-xl` 同心圆角（与整页 `--radius-paper`、一叠 `--radius-deck` 保持递进阶梯）；
 * 3. `asking` 态仅使用 `1.5px` 暖琥珀外描边 + 底部 `20px` 中性内嵌微条与小点，严禁铺设琥珀底色；
 * 4. 所有 Bot 来源名强制剥离前导 `@`，整卡支持 `Enter` / `Space` 键盘打开且无嵌套交互元素；
 * 5. 头像只属于归属 Bot：缩略图卡片顶部来源行与底栏绝不渲染任何来源 `<BotAvatar>`，委派来源统一采用单色 `CornerDownRight` 微图标与安静纯文字。
 */
export function SessionThumbnailCard({
  session,
  size,
  onOpen,
  onOpenItem,
  className,
}: SessionThumbnailCardProps) {
  const { pick } = useI18n();
  const dims = SIZE_CONFIG[size];

  const cleanOriginBotName = formatPureBotName(session.originBotName);
  const automationName = session.originAutomationName?.trim() || null;
  const modelLabel = session.modelLabel?.trim() || null;
  const previewText = session.lastMessagePreview?.trim() || '';
  const userPromptPreview = session.lastUserPromptPreview?.trim() || '';
  const isEmptySession = !previewText && !userPromptPreview;

  const isAsking = session.state === 'asking';
  const isRunning = session.state === 'running';
  const isUnread = session.state === 'unread';
  const hasBottomStrip = isAsking || isRunning;

  const pendingWorkItemId = session.pendingWorkItemId?.trim() || null;
  const hasInteractiveTaskStrip =
    isAsking && Boolean(pendingWorkItemId) && Boolean(onOpenItem);

  const resolvedTitle =
    session.title.trim() ||
    (session.kind === 'home'
      ? pick({ zh: '主对话', en: 'Home' })
      : pick({ zh: '未命名会话', en: 'Untitled session' }));

  const sourceLabel =
    session.kind === 'home'
      ? pick({ zh: '主对话', en: 'Home' })
      : cleanOriginBotName
        ? pick({
            zh: `${cleanOriginBotName} 交代`,
            en: `From ${cleanOriginBotName}`,
          })
        : automationName
          ? automationName
          : pick({ zh: '会话', en: 'Session' });

  const stateAccessibleLabel = isAsking
    ? pick({ zh: '等你处理', en: 'Needs you' })
    : isRunning
      ? pick({ zh: '运行中', en: 'Running' })
      : isUnread
        ? pick({ zh: '未读', en: 'Unread' })
        : null;

  const askingStripLabel =
    session.pendingQuestionTitle?.trim() ||
    pick({ zh: '等你处理', en: 'Needs your decision' });

  const handleOpen = () => {
    onOpen?.(session.id);
  };

  /**
   * 统一拦截 `Enter` 与 `Space`：阻止默认行为（防止 Space 滚屏或二次触发原生合成 click）并单次打开会话，
   * 保证真实键盘、辅助技术与单测 `fireEvent.keyDown` / `userEvent.keyboard` 行为一致。
   */
  const handleKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    if (event.repeat) return;
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      handleOpen();
    }
  };

  const previewClampClass =
    hasBottomStrip || Boolean(userPromptPreview)
      ? dims.previewLinesWithStrip
      : dims.previewLinesDefault;

  const cardButton = (
    <button
      type="button"
      data-slot="session-thumbnail-card"
      data-testid={`session-thumbnail-card-${session.id}`}
      data-size={size}
      data-state={session.state}
      onClick={handleOpen}
      onKeyDown={handleKeyDown}
      className={cn(
        'group relative flex flex-none cursor-pointer flex-col text-left outline-none focus-visible:outline-none',
        hasInteractiveTaskStrip ? 'w-full' : dims.rootWidth,
        !hasInteractiveTaskStrip && className,
      )}
    >
      {/* 上半部分：静态纸面卡片（零真实 Transcript，零大面积琥珀铺底） */}
      <span
        data-slot="session-thumbnail-paper"
        className={cn(
          'flex w-full flex-col gap-1.5 overflow-hidden rounded-[var(--radius-xl)] bg-paper transition-[transform,box-shadow] duration-[160ms] ease-[var(--ease-out)]',
          'group-focus-visible:ring-2 group-focus-visible:ring-ring group-focus-visible:ring-offset-2 group-focus-visible:ring-offset-floor',
          'pointer-hover:group-hover:-translate-y-0.5',
          dims.cardHeight,
          dims.cardPadding,
          isAsking
            ? 'shadow-[0_0_0_1.5px_color-mix(in_srgb,var(--warning-dot)_72%,transparent),var(--paper-lift)] pointer-hover:group-hover:shadow-[0_0_0_1.5px_color-mix(in_srgb,var(--warning-dot)_85%,transparent),var(--shadow-md)]'
            : 'shadow-[var(--paper-lift)] pointer-hover:group-hover:shadow-[0_0_0_1px_var(--ring),var(--shadow-md)]',
        )}
      >
        {/* 1. 顶部微来源行（头像只代表归属：委派用单色 CornerDownRight，自动化用 CalendarClock，普通用 MessageSquare） */}
        <span className="flex h-4 shrink-0 items-center gap-1.5 text-2xs leading-4 text-muted-foreground">
          {session.kind !== 'home' && cleanOriginBotName ? (
            <CornerDownRight
              aria-hidden="true"
              className="size-3 shrink-0 text-muted-foreground/75"
            />
          ) : session.kind !== 'home' && automationName ? (
            <CalendarClock
              aria-hidden="true"
              className="size-3 shrink-0 text-muted-foreground"
            />
          ) : session.kind !== 'home' ? (
            <MessageSquare
              aria-hidden="true"
              className="size-3 shrink-0 text-muted-foreground"
            />
          ) : null}

          <span className="min-w-0 flex-1 truncate">{sourceLabel}</span>

          {modelLabel && (size !== 'overview' || session.kind === 'home') ? (
            <span
              className={cn(
                'ml-auto shrink-0 truncate text-2xs text-muted-foreground',
                size === 'home' ? 'max-w-[48%]' : 'max-w-[42%]',
              )}
            >
              {modelLabel}
            </span>
          ) : null}
        </span>

        {/* 2. 中部静态正文预览 / 空会话态 */}
        <span className="flex min-h-0 flex-1 flex-col gap-1 overflow-hidden">
          {isEmptySession ? (
            <span className="flex flex-1 items-center justify-center text-2xs text-muted-foreground">
              {pick({ zh: '暂无消息', en: 'No messages yet' })}
            </span>
          ) : (
            <>
              {userPromptPreview ? (
                <span className="ml-auto max-w-[86%] shrink-0 truncate rounded-[var(--radius-sm)] bg-paper-inset px-2 py-0.5 text-2xs leading-[1.35] text-muted-foreground">
                  {userPromptPreview}
                </span>
              ) : null}
              {previewText ? (
                <span
                  className={cn(
                    'text-2xs leading-[1.48] break-words text-foreground/85',
                    previewClampClass,
                  )}
                >
                  {previewText}
                </span>
              ) : null}
            </>
          )}
        </span>

        {/* 3. 底部微状态条（高度严格 20px；asking 仅用中性 --paper-inset 底与 6px 暖琥珀微点） */}
        {isAsking ? (
          hasInteractiveTaskStrip ? (
            <span aria-hidden="true" className="h-5 shrink-0" />
          ) : (
            <span
              data-slot="session-thumbnail-status-strip"
              className="flex h-5 shrink-0 items-center gap-1.5 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 text-2xs font-medium text-foreground"
            >
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
              <span className="min-w-0 flex-1 truncate">
                {askingStripLabel}
              </span>
            </span>
          )
        ) : isRunning ? (
          <span
            data-slot="session-thumbnail-status-strip"
            className="flex h-5 shrink-0 items-center gap-1.5 text-2xs text-muted-foreground"
          >
            <span
              aria-hidden="true"
              className="size-1.5 shrink-0 animate-breathe rounded-full bg-running"
            />
            <span className="min-w-0 flex-1 truncate">
              {session.runningActivityLabel?.trim() ||
                pick({ zh: '正在回复…', en: 'Replying…' })}
            </span>
          </span>
        ) : null}
      </span>

      {/* 下半部分：卡片外底栏（纯净截断标题 + 7px 状态微点，零重复来源头像；relative 约束 sr-only 包含块防横向滚动溢出） */}
      <span
        data-slot="session-thumbnail-footer"
        className={cn(
          'relative flex w-full items-center gap-1.5 px-0.5',
          dims.footerHeight,
          dims.footerText,
        )}
      >
        <span className="min-w-0 flex-1 truncate font-[550] text-foreground">
          {resolvedTitle}
        </span>

        {isAsking ? (
          <span
            aria-hidden="true"
            className="size-[7px] shrink-0 rounded-full bg-warning-dot"
          />
        ) : isRunning ? (
          <span
            aria-hidden="true"
            className="size-[7px] shrink-0 animate-breathe rounded-full bg-running"
          />
        ) : isUnread ? (
          <span
            aria-hidden="true"
            className="size-[7px] shrink-0 rounded-full bg-foreground"
          />
        ) : null}
        {stateAccessibleLabel ? (
          <span className="sr-only"> · {stateAccessibleLabel}</span>
        ) : null}
      </span>
    </button>
  );

  if (!hasInteractiveTaskStrip || !pendingWorkItemId) {
    return cardButton;
  }

  return (
    <div
      className={cn(
        'group/thumb relative flex flex-none flex-col',
        dims.rootWidth,
        className,
      )}
    >
      {cardButton}
      <button
        type="button"
        data-slot="session-thumbnail-status-strip"
        data-testid={`session-thumbnail-open-item-${session.id}`}
        aria-label={pick({
          zh: `打开待处理任务：${askingStripLabel}`,
          en: `Open pending item: ${askingStripLabel}`,
        })}
        onClick={() => {
          onOpenItem?.(pendingWorkItemId);
        }}
        className={cn(
          'ello-press absolute z-10 flex h-5 cursor-pointer items-center gap-1.5 rounded-[var(--radius-xs)] bg-paper-inset px-1.5 text-left text-2xs font-medium text-foreground transition-[transform,background-color] duration-[160ms] ease-[var(--ease-out)] outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring pointer-hover:group-hover/thumb:-translate-y-0.5',
          dims.stripPosition,
        )}
      >
        <span
          aria-hidden="true"
          className="size-1.5 shrink-0 rounded-full bg-warning-dot"
        />
        <span className="min-w-0 flex-1 truncate">{askingStripLabel}</span>
      </button>
    </div>
  );
}

/** `SessionThumbnailCard` 规范别名。 */
export const SessionThumbnail = SessionThumbnailCard;
