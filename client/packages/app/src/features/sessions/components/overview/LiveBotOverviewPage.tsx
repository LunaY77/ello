import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type CSSProperties,
} from 'react';
import { useNavigate } from 'react-router';

import {
  buildBotOverviewDeckQueueOrder,
  filterOverviewWorkItems,
} from '../../model/bot-overview-mappers';
import { useLiveBotOverview } from '../../model/use-live-bot-overview';

import type {
  BotOverviewItemStatusFilter,
  BotOverviewTab,
} from './bot-overview-types';
import { BotOverviewPage } from './BotOverviewPage';

import {
  getAvatarHueSync,
  NEUTRAL_AVATAR_HUE,
  resolveAvatarHue,
  type AvatarHue,
} from '@/components/bot-avatar';
import { paths } from '@/config/paths';
import { LiveBotConfigView } from '@/features/bots';
import { useI18n } from '@/hooks/use-i18n';
import { useOverlaysActions } from '@/store/overlays';
import { useBotFloorPrefs } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const CONFIG_TAB_LABEL = { zh: '配置', en: 'Config' } as const;

export interface LiveBotOverviewPageProps {
  /** 目标 Bot ID（对应路由 `/b/:botId`）。 */
  readonly botId: string;
  /** 外部受控切页（供路由与 `?tab=chats|items|about` 双向同步）。 */
  readonly activeTab?: BotOverviewTab;
  readonly defaultTab?: BotOverviewTab;
  readonly onTabChange?: (tab: BotOverviewTab) => void;
  /** 可选自定义打开会话回调；缺省打开工作区标签并导航至 `/s/:sessionId`。 */
  readonly onOpenSession?: (sessionId: string) => void;
  /** 可选自定义「放到旁边」分屏打开回调；缺省在当前 Bot 右分屏打开该会话。 */
  readonly onOpenBeside?: (sessionId: string) => void;
  /** 可选自定义一叠打开回调；缺省调用全局 `useOverlaysActions().openDeckItem`。 */
  readonly onOpenDeckItem?: (
    itemId: string,
    queueOrder: readonly string[],
    options?: { scopedQueue?: boolean },
  ) => void;
  /** Bot 在「配置」页签被删除后的外部回调（如路由跳转回工作台首页）。 */
  readonly onBotDeleted?: (deletedBotId: string) => void;
  /** 可选固定基准时间（单测注入）。 */
  readonly now?: number;
  readonly className?: string;
}

function buildBotFloorStyle(hue: AvatarHue): CSSProperties {
  return {
    '--bot-hue': String(hue.hue),
    '--bot-chroma': String(hue.chroma),
  } as CSSProperties;
}

/**
 * 内部内容区（通过外层 `key={botId}` 隔离）：
 * 切换 `botId` 时原子重置所有局部筛选、状态条、重命名弹窗与下拉状态，彻底杜绝跨 Bot 残影。
 */
function LiveBotOverviewContent({
  botId,
  activeTab: controlledTab,
  defaultTab = 'chats',
  onTabChange,
  onOpenSession,
  onOpenBeside,
  onOpenDeckItem,
  onBotDeleted,
  now,
  className,
}: LiveBotOverviewPageProps) {
  const { pick } = useI18n();
  const navigate = useNavigate();
  const { openDeckItem } = useOverlaysActions();
  const botFloor = useBotFloorPrefs();

  const [uncontrolledTab, setUncontrolledTab] =
    useState<BotOverviewTab>(defaultTab);
  const [itemsStatusFilter, setItemsStatusFilter] =
    useState<BotOverviewItemStatusFilter>('all');

  const resolvedTab = controlledTab ?? uncontrolledTab;

  const handleTabChange = useCallback(
    (nextTab: BotOverviewTab) => {
      if (controlledTab === undefined) {
        setUncontrolledTab(nextTab);
      }
      onTabChange?.(nextTab);
    },
    [controlledTab, onTabChange],
  );

  const navigateToSession = useCallback(
    (sessionId: string) => {
      if (onOpenSession) {
        onOpenSession(sessionId);
        return;
      }
      void navigate(paths.session.getHref(sessionId));
    },
    [navigate, onOpenSession],
  );

  const live = useLiveBotOverview(botId, {
    activeTab: resolvedTab,
    onSessionCreated: navigateToSession,
  });

  // 同步提取头像色相以驱动 `[data-bot-floor]` 环境底色，异步提取结果带取消防串台
  const [resolvedHue, setResolvedHue] = useState<AvatarHue>(
    () => getAvatarHueSync(live.bot.avatar, live.bot.id) ?? NEUTRAL_AVATAR_HUE,
  );

  useEffect(() => {
    const syncHue = getAvatarHueSync(live.bot.avatar, live.bot.id);
    if (syncHue) {
      setResolvedHue(syncHue);
      return;
    }
    let cancelled = false;
    void resolveAvatarHue(live.bot.avatar, live.bot.id).then((nextHue) => {
      if (!cancelled) {
        setResolvedHue(nextHue);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [live.bot.avatar, live.bot.id]);

  const sessionTitleById = useMemo(() => {
    const map = new Map<string, string>();
    for (const session of live.sessions) {
      map.set(session.id, session.title);
    }
    return map;
  }, [live.sessions]);

  const handleOpenSession = useCallback(
    (sessionId: string) => {
      const title =
        sessionTitleById.get(sessionId)?.trim() ||
        pick({ zh: '新会话', en: 'New chat' });
      getWorkbenchActions().openSessionTab({
        botId,
        sessionId,
        title,
        pane: 'primary',
      });
      navigateToSession(sessionId);
    },
    [botId, navigateToSession, pick, sessionTitleById],
  );

  const handleOpenBeside = useCallback(
    (sessionId: string) => {
      if (onOpenBeside) {
        onOpenBeside(sessionId);
        return;
      }
      const title =
        sessionTitleById.get(sessionId)?.trim() ||
        pick({ zh: '新会话', en: 'New chat' });
      getWorkbenchActions().openSessionTab({
        botId,
        sessionId,
        title,
        pane: 'secondary',
      });
    },
    [botId, onOpenBeside, pick, sessionTitleById],
  );

  const visibleFilteredItems = useMemo(
    () => filterOverviewWorkItems(live.items, itemsStatusFilter),
    [itemsStatusFilter, live.items],
  );

  const handleOpenItem = useCallback(
    (itemId: string) => {
      const pool =
        resolvedTab === 'items' && visibleFilteredItems.length > 0
          ? visibleFilteredItems
          : live.items;
      const queueOrder = buildBotOverviewDeckQueueOrder(itemId, pool);
      const dispatch = onOpenDeckItem ?? openDeckItem;
      dispatch(itemId, queueOrder, { scopedQueue: true });
    },
    [
      live.items,
      onOpenDeckItem,
      openDeckItem,
      resolvedTab,
      visibleFilteredItems,
    ],
  );

  const handleCreateSession = useCallback(() => {
    void live.createSession();
  }, [live]);

  const handleTogglePaused = useCallback(
    (nextPaused: boolean) => {
      void live.togglePaused(nextPaused);
    },
    [live],
  );

  const renderAboutTab = useCallback(
    () => (
      <div
        data-testid="live-bot-overview-config-panel"
        className="flex min-h-[560px] flex-1 flex-col"
      >
        <LiveBotConfigView
          key={botId}
          botId={botId}
          hideHeader
          onDeleted={onBotDeleted}
          className="min-h-0 flex-1"
        />
      </div>
    ),
    [botId, onBotDeleted],
  );

  const effectiveFloorHue = botFloor.enabled
    ? resolvedHue
    : { hue: resolvedHue.hue, chroma: 0 };

  return (
    <div
      data-bot-floor=""
      data-testid="live-bot-overview-page"
      style={buildBotFloorStyle(effectiveFloorHue)}
      className={cn('flex min-h-full w-full flex-col bg-floor', className)}
    >
      <BotOverviewPage
        bot={live.bot}
        sessions={live.sessions}
        items={live.items}
        tab={resolvedTab}
        onTabChange={handleTabChange}
        aboutTabLabel={CONFIG_TAB_LABEL}
        renderAboutTab={renderAboutTab}
        showItemsStatusFilter
        itemsStatusFilter={itemsStatusFilter}
        onItemsStatusFilterChange={setItemsStatusFilter}
        totalSessionCount={live.totalSessionCount}
        totalQuietCount={live.totalQuietCount}
        loadState={live.loadState}
        errorMessage={live.errorMessage}
        onRetry={live.retry}
        now={now}
        onOpenSession={handleOpenSession}
        onOpenBeside={handleOpenBeside}
        onLoadMoreQuiet={live.loadMoreSessions}
        onCreateSession={handleCreateSession}
        isCreatingSession={live.isCreatingSession}
        onRenameSession={live.renameSession}
        onArchiveSession={live.archiveSession}
        onDeleteSession={live.deleteSession}
        pendingSessionIds={live.pendingSessionIds}
        onOpenItem={handleOpenItem}
        onTogglePaused={handleTogglePaused}
      />
    </div>
  );
}

/**
 * 生产级 Bot 概览页容器（支持 `/b/:botId?tab=chats|items|about`）：
 * - 顶部三页签：`会话`（`chats`）、`任务`（`items`）、`配置`（`about`），支持外部受控 `activeTab` + `onTabChange`；
 * - `会话` 页签对接真实会话列表与新建/重命名/归档/关闭删改（防连击与失败回滚）；
 * - `任务` 页签展示该 Bot 归属与参与的工作项，支持按状态筛选并调用 `openDeckItem` 拉起全局一叠；
 * - `配置` 页签直接嵌入 `LiveBotConfigView`，零重复造轮子；
 * - 外层以 `key={botId}` 彻底隔离跨 Bot 状态，杜绝切换 Bot 时局部状态或异步回包串台。
 */
export function LiveBotOverviewPage(props: LiveBotOverviewPageProps) {
  return <LiveBotOverviewContent key={props.botId} {...props} />;
}
