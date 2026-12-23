import {
  Check,
  FolderInput,
  MessageSquarePlus,
  PauseCircle,
  WifiOff,
} from 'lucide-react';
import { useMemo, useState } from 'react';

import {
  deriveBotLaneStatus,
  MAX_LANE_THUMBNAILS,
  selectLanePreviewSessions,
  type AllBotsBotStatus,
  type AllBotsFolderOption,
  type AllBotsLaneModel,
} from './all-bots-types';

import { BotAvatar } from '@/components/bot-avatar';
import { RelativeTime } from '@/components/time';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { formatPureBotName, SessionThumbnailCard } from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

/** 32px 头像右下角同心 2px 径向镂空遮罩（与 `AvatarStatusOverlay` md 规格像素级一致，同时保持中/英双语无障碍标签）。 */
const LANE_AVATAR_CONCAVE_MASK =
  '[mask-image:radial-gradient(circle_at_calc(100%-4px)_calc(100%-4px),transparent_5.5px,black_6.5px)] [-webkit-mask-image:radial-gradient(circle_at_calc(100%-4px)_calc(100%-4px),transparent_5.5px,black_6.5px)]';

function LaneAvatarWithStatus({
  botId,
  avatar,
  displayName,
  status,
  paused,
}: {
  readonly botId: string;
  readonly avatar?: string | null;
  readonly displayName: string;
  readonly status: AllBotsBotStatus;
  readonly paused: boolean;
}) {
  const { pick } = useI18n();

  const avatarNode = (
    <BotAvatar
      botId={botId}
      avatar={avatar}
      name={displayName}
      size="md"
      status="none"
      className={cn(
        'rounded-[var(--radius-md)]',
        paused && 'opacity-70 grayscale-[45%]',
      )}
    />
  );

  if (status === 'none') {
    return avatarNode;
  }

  const dotClass =
    status === 'needs_you'
      ? 'bg-warning-dot'
      : status === 'running'
        ? 'animate-breathe bg-running'
        : 'bg-destructive';

  const statusLabel =
    status === 'needs_you'
      ? pick({ zh: '等你处理', en: 'Needs you' })
      : status === 'running'
        ? pick({ zh: '运行中', en: 'Running' })
        : pick({ zh: '执行失败', en: 'Failed' });

  return (
    <span
      data-slot="bot-lane-avatar-status"
      data-status={status}
      className="relative inline-flex shrink-0"
    >
      <span className={cn('inline-flex', LANE_AVATAR_CONCAVE_MASK)}>
        {avatarNode}
      </span>
      <span
        aria-hidden="true"
        className={cn(
          'pointer-events-none absolute right-0 bottom-0 size-2 rounded-full',
          dotClass,
        )}
      />
      <span className="sr-only">{statusLabel}</span>
    </span>
  );
}

function BotFolderAssignMenu({
  botId,
  displayName,
  currentFolderId,
  folderOptions,
  onMoveBotToFolder,
}: {
  readonly botId: string;
  readonly displayName: string;
  readonly currentFolderId: string | null;
  readonly folderOptions: readonly AllBotsFolderOption[];
  readonly onMoveBotToFolder: (botId: string, folderId: string | null) => void;
}) {
  const { pick } = useI18n();
  const [open, setOpen] = useState(false);

  // 所有弹层/下拉菜单受控接入原生浏览器遮罩避让
  useNativeBrowserOcclusion(open);

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-testid={`bot-swimlane-folder-menu-${botId}`}
          aria-label={pick({
            zh: `调整 ${displayName} 的分组`,
            en: `Move ${displayName} to folder`,
          })}
          className="ello-press inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-md)] text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          <FolderInput aria-hidden="true" className="size-3.5" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        data-testid={`bot-swimlane-folder-menu-content-${botId}`}
        className="min-w-44"
      >
        <DropdownMenuLabel className="text-xs font-medium text-muted-foreground">
          {pick({ zh: '移动到分组', en: 'Move to folder' })}
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          data-testid={`bot-swimlane-move-ungrouped-${botId}`}
          onSelect={() => {
            onMoveBotToFolder(botId, null);
          }}
          className="text-xs"
        >
          <span className="flex-1 truncate">
            {pick({ zh: '未分组', en: 'Ungrouped' })}
          </span>
          {currentFolderId === null ? (
            <Check aria-hidden="true" className="size-3.5 shrink-0" />
          ) : null}
        </DropdownMenuItem>
        {folderOptions.map((folder) => {
          const isCurrent = currentFolderId === folder.id;
          return (
            <DropdownMenuItem
              key={folder.id}
              data-testid={`bot-swimlane-move-${botId}-to-${folder.id}`}
              onSelect={() => {
                onMoveBotToFolder(botId, folder.id);
              }}
              className="text-xs"
            >
              <span className="flex-1 truncate">{folder.name}</span>
              {isCurrent ? (
                <Check aria-hidden="true" className="size-3.5 shrink-0" />
              ) : null}
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export interface BotSwimlaneCardProps {
  /** 单个 Bot 泳道静态总览模型。 */
  readonly bot: AllBotsLaneModel;
  /** 从顶部待处理区汇总到的该 Bot 待处理数量（用于准确呈现头像角标）。 */
  readonly attentionCount?: number;
  /** 是否处于 `⌘↑` / `⌘↓` 键盘焦点高亮态。 */
  readonly focused?: boolean;
  /** 可选用户文件夹列表（传入且配合 `onMoveBotToFolder` 时展示分组归类菜单）。 */
  readonly folderOptions?: readonly AllBotsFolderOption[];
  /** 将当前 Bot 移动至目标文件夹或未分组回调。 */
  readonly onMoveBotToFolder?: (botId: string, folderId: string | null) => void;
  /** 点击泳道头部或尾部「另外 N 个」卡进入该 Bot 页。 */
  readonly onOpenBot?: (botId: string) => void;
  /** 点击静态会话缩略图卡进入对应会话。 */
  readonly onOpenSession?: (sessionId: string, botId: string) => void;
  /** 点击 0 会话占位区「开始新对话」按钮。 */
  readonly onStartNewChat?: (botId: string) => void;
  /** 确定性基准时间（Storybook 与单测传入）。 */
  readonly now?: number;
  readonly className?: string;
}

/**
 * 单个 Bot 总览泳道卡（`AllBotsCanvas` 的基础单元）：
 * - 泳道头：`32px` `BotAvatar`（带径向镂空状态角标）+ Bot 纯名（零 `@`）+ 精简暂停/离线徽标 + 可选状态摘要与最近活跃时间；
 * - 泳道主体：直接复用共享 `SessionThumbnailCard`（`size="overview"`），最多横排 3 张 + 尾部柔和虚线「另外 N 个」卡；
 * - 零会话时渲染安静占位与「开始新对话」动作按钮；暂停态仅柔和降噪头像与标出精简徽标，严禁降低文字对比度；
 * - 横排容器预留 `-mx-2 -mt-1 -mb-2 px-2 pt-3 pb-3` 充裕内距，确保聚焦环与卡片上浮悬停阴影四边完整零裁切。
 */
export function BotSwimlaneCard({
  bot,
  attentionCount = 0,
  focused = false,
  folderOptions,
  onMoveBotToFolder,
  onOpenBot,
  onOpenSession,
  onStartNewChat,
  now,
  className,
}: BotSwimlaneCardProps) {
  const { pick } = useI18n();

  const displayName = formatPureBotName(bot.name, bot.id);
  const badgeStatus = useMemo(
    () => deriveBotLaneStatus(bot, attentionCount),
    [attentionCount, bot],
  );
  const preview = useMemo(
    () =>
      selectLanePreviewSessions(
        bot.sessions,
        bot.totalSessionCount,
        MAX_LANE_THUMBNAILS,
      ),
    [bot.sessions, bot.totalSessionCount],
  );

  const summary = bot.summary?.trim() || null;
  const isPaused = Boolean(bot.paused);
  const isOffline = Boolean(bot.offline);
  const showFolderAssignMenu =
    Boolean(onMoveBotToFolder) && (folderOptions?.length ?? 0) > 0;

  const handleOpenBot = () => {
    onOpenBot?.(bot.id);
  };

  const handleOpenSession = (sessionId: string) => {
    onOpenSession?.(sessionId, bot.id);
  };

  const handleStartNewChat = () => {
    if (onStartNewChat) {
      onStartNewChat(bot.id);
    } else {
      onOpenBot?.(bot.id);
    }
  };

  const headerButton = (
    <button
      type="button"
      data-testid={`bot-swimlane-header-${bot.id}`}
      data-focused={focused ? 'true' : undefined}
      onClick={handleOpenBot}
      className={cn(
        'group/head -mx-1.5 flex min-h-9 min-w-0 flex-1 cursor-pointer items-center gap-2.5 rounded-[var(--radius-lg)] px-1.5 py-1 text-left transition-[background-color,box-shadow] duration-[var(--duration-row)] ease-[var(--ease-row)] hover:bg-foreground/[0.05] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
        focused && 'bg-foreground/[0.05] ring-2 ring-ring',
      )}
    >
      <LaneAvatarWithStatus
        botId={bot.id}
        avatar={bot.avatar}
        displayName={displayName}
        status={badgeStatus}
        paused={isPaused}
      />

      <span className="max-w-[44%] shrink-0 truncate text-sm font-semibold text-foreground">
        {displayName}
      </span>

      {isPaused ? (
        <span
          data-testid={`bot-swimlane-paused-${bot.id}`}
          className="inline-flex h-5 shrink-0 items-center gap-1 rounded-[var(--radius-xs)] bg-paper px-1.5 text-2xs font-medium text-muted-foreground shadow-[var(--paper-lift)]"
        >
          <PauseCircle aria-hidden="true" className="size-3 shrink-0" />
          <span>{pick({ zh: '暂停中', en: 'Paused' })}</span>
        </span>
      ) : null}

      {isOffline ? (
        <span
          data-testid={`bot-swimlane-offline-${bot.id}`}
          className="inline-flex h-5 shrink-0 items-center gap-1 rounded-[var(--radius-xs)] bg-paper px-1.5 text-2xs font-medium text-muted-foreground shadow-[var(--paper-lift)]"
        >
          <WifiOff aria-hidden="true" className="size-3 shrink-0" />
          <span>{pick({ zh: '离线', en: 'Offline' })}</span>
        </span>
      ) : null}

      {summary ? (
        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
          {summary}
        </span>
      ) : (
        <span className="flex-1" />
      )}

      {bot.updatedAt ? (
        <RelativeTime
          value={bot.updatedAt}
          mode="time"
          now={now}
          className="shrink-0 text-xs text-muted-foreground tabular-nums"
        />
      ) : preview.totalSessionCount > 0 ? (
        <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
          {pick({
            zh: `${preview.totalSessionCount} 个会话`,
            en:
              preview.totalSessionCount === 1
                ? '1 chat'
                : `${preview.totalSessionCount} chats`,
          })}
        </span>
      ) : null}
    </button>
  );

  return (
    <article
      aria-label={displayName}
      data-slot="bot-swimlane-card"
      data-testid={`bot-swimlane-${bot.id}`}
      data-bot-id={bot.id}
      data-focused={focused ? 'true' : 'false'}
      data-paused={isPaused ? 'true' : 'false'}
      data-offline={isOffline ? 'true' : 'false'}
      className={cn('flex min-w-0 flex-col gap-1', className)}
    >
      {/* 泳道头：点击整行进入该 Bot 页，零多余灰色解释副行 */}
      {showFolderAssignMenu && folderOptions && onMoveBotToFolder ? (
        <div className="flex min-w-0 items-center gap-1">
          {headerButton}
          <BotFolderAssignMenu
            botId={bot.id}
            displayName={displayName}
            currentFolderId={bot.folderId ?? null}
            folderOptions={folderOptions}
            onMoveBotToFolder={onMoveBotToFolder}
          />
        </div>
      ) : (
        headerButton
      )}

      {/* 泳道主体：最多 3 张共享静态 SessionThumbnailCard (size="overview") + 精确「另外 N 个」卡 */}
      {preview.visibleSessions.length === 0 ? (
        <div
          data-testid={`bot-swimlane-empty-${bot.id}`}
          className="mt-2 flex h-[116px] w-full max-w-[380px] items-center justify-between gap-3 rounded-[var(--radius-xl)] border border-dashed border-foreground/[0.18] bg-paper px-4 shadow-[var(--paper-lift)]"
        >
          <span className="min-w-0 truncate text-xs text-muted-foreground">
            {pick({ zh: '暂无会话', en: 'No sessions yet' })}
          </span>
          <button
            type="button"
            data-testid={`bot-swimlane-new-chat-${bot.id}`}
            onClick={handleStartNewChat}
            className="ello-press inline-flex h-8 shrink-0 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-paper-inset px-3 text-xs font-medium text-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <MessageSquarePlus aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '开始新对话', en: 'Start new chat' })}</span>
          </button>
        </div>
      ) : (
        <div
          data-slot="bot-swimlane-strip"
          className="-mx-2 -mt-1 -mb-2 flex items-start gap-2.5 overflow-x-auto px-2 pt-3 pb-3"
        >
          {preview.visibleSessions.map((session) => (
            <SessionThumbnailCard
              key={session.id}
              session={session}
              size="overview"
              onOpen={handleOpenSession}
            />
          ))}

          {preview.overflowCount > 0 ? (
            <button
              type="button"
              data-slot="bot-swimlane-more-card"
              data-testid={`bot-swimlane-more-${bot.id}`}
              aria-label={pick({
                zh: `查看 ${displayName} 的另外 ${preview.overflowCount} 个会话`,
                en: `View ${preview.overflowCount} more chats for ${displayName}`,
              })}
              onClick={handleOpenBot}
              className="ello-press flex h-[116px] min-w-[88px] shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-xl)] border border-dashed border-foreground/[0.18] bg-transparent px-3.5 text-xs font-medium whitespace-nowrap text-muted-foreground tabular-nums transition-[background-color,border-color,color] duration-[140ms] ease-[var(--ease-out)] hover:border-foreground/[0.32] hover:bg-foreground/[0.04] hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-floor focus-visible:outline-none"
            >
              {pick({
                zh: `另外 ${preview.overflowCount} 个`,
                en: `${preview.overflowCount} more`,
              })}
            </button>
          ) : null}
        </div>
      )}
    </article>
  );
}
