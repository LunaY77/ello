import { useQueryClient } from '@tanstack/react-query';
import { Check, Moon, Repeat, X } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import { InboxDecisionDetail } from './InboxDecisionDetail';
import { ItemDetailView } from './ItemDetailView';
import {
  formatCompactAge,
  formatWorkItemNum,
  toBotItemStatusIcon,
} from './items-helpers';

import { BotItemStatusIcon } from '@/components/status';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  invalidateWorkItemQueries,
  useShell,
  useWorkItemDetailQuery,
  useWorkItemInfiniteList,
  useWorkItemRealtimeSync,
  workItemQueryKeys,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  type WorkItemDetailView,
  type WorkItemStatus,
  type WorkItemView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import {
  usePendingItemDetailId,
  useSelectedInboxId,
  useSelectedItemId,
  useWorkbenchActions,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface AutomationSummaryRow {
  id: string;
  name: string;
  schedule: string;
  enabled: boolean;
  icon?: 'moon' | 'repeat';
}

export type ItemFilterGroup =
  'all' | 'needs_you' | 'in_progress' | 'waiting' | 'closed';

export interface ItemsPanelProps {
  botId: string;
  botDisplayName?: string;
  headerSlot?: ReactNode;
  filterGroup?: ItemFilterGroup;
  pageSize?: number;
  automations?: readonly AutomationSummaryRow[];
  initialSelectedId?: string | null;
  onNeedsCountChange?: (count: number) => void;
}

type GroupKey = 'needs_you' | 'in_progress' | 'waiting' | 'closed';

interface ItemGroup {
  key: GroupKey;
  label: string;
  items: WorkItemView[];
}

const CLOSED_DEFAULT_LIMIT = 5;

const EMPTY_AUTOMATIONS: readonly AutomationSummaryRow[] = [];

/**
 * C26 · 100% 纯净无框分组清单（方案 A+ 定稿）：
 * - 服务端工作项数据 100% 归 TanStack Query（与 MissionControlPage 共享 `workItemQueryKeys` 缓存）
 * - 分组顺序：Needs you → In progress → Waiting → Closed（默认展示最近 5 条，超出缩进 ml-[24px] Show N more）；空分组不渲染
 * - 单行 30px BotItemRow：10×10px 状态图标 + #编号 + 单行截断标题 + 右端静息态（可选 2/3 进度微签 + 5px 未读点 + 极短时间）
 * - 开放项 Hover / Focus 原地替换为 ✓ Done / × Cancel 快捷钮
 * - 底部保留 Automations + 安静引导文案
 */
export function ItemsPanel({
  botId,
  headerSlot,
  filterGroup = 'all',
  pageSize = 50,
  automations: automationsProp,
  initialSelectedId = null,
  onNeedsCountChange,
}: ItemsPanelProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  useWorkItemRealtimeSync();

  const listQuery = useWorkItemInfiniteList({
    owner_bot_id: botId,
    limit: pageSize,
  });

  const [closedExpanded, setClosedExpanded] = useState(false);
  const storeSelectedItemId = useSelectedItemId();
  const selectedInboxId = useSelectedInboxId();
  const [selectedId, setSelectedId] = useState<string | null>(
    initialSelectedId ?? storeSelectedItemId,
  );
  const [mutatingId, setMutatingId] = useState<string | null>(null);
  const pendingItemDetailId = usePendingItemDetailId();
  const { selectItem, selectInbox, setPendingItemDetailId } =
    useWorkbenchActions();

  // 切换 Bot 时立即重置右栏残留的 selectedInboxId（以及无跨 Bot 直跳目标时的 selectedId / selectedItemId），
  // 防止上一个 Bot 打开的决策详情滞留劫持新 Bot 的右侧栏。
  const prevBotIdRef = useRef(botId);
  const isSwitchingBot = prevBotIdRef.current !== botId;
  useEffect(() => {
    if (prevBotIdRef.current === botId) return;
    prevBotIdRef.current = botId;
    selectInbox(null);
    if (!pendingItemDetailId) {
      setSelectedId(null);
      selectItem(null);
    }
  }, [botId, pendingItemDetailId, selectInbox, selectItem]);

  // 同步外部（如对话流 NeedsYouInlinePrompt）发起的 selectItem / selectInbox 互斥切换
  useEffect(() => {
    if (selectedInboxId) {
      setSelectedId(null);
      return;
    }
    if (storeSelectedItemId) {
      setSelectedId(storeSelectedItemId);
    }
  }, [selectedInboxId, storeSelectedItemId]);

  // 若待查看项不在当前 Bot 的分页列表内（如跨 Bot 子项或 Mission Control 直跳），通过共享 detail query 补拉
  const activeTargetId =
    pendingItemDetailId ?? storeSelectedItemId ?? selectedId;
  const targetMissingFromList =
    Boolean(activeTargetId) &&
    !listQuery.items.some((entry) => entry.id === activeTargetId);
  const missingDetailQuery = useWorkItemDetailQuery(
    targetMissingFromList ? activeTargetId : null,
  );

  useEffect(() => {
    if (!pendingItemDetailId || listQuery.isLoading) return;
    const matched = listQuery.items.find((it) => it.id === pendingItemDetailId);
    if (matched) {
      setSelectedId(matched.id);
      setPendingItemDetailId(null);
      return;
    }
    if (missingDetailQuery.data?.id === pendingItemDetailId) {
      setSelectedId(missingDetailQuery.data.id);
      setPendingItemDetailId(null);
      return;
    }
    if (missingDetailQuery.isError) {
      setPendingItemDetailId(null);
    }
  }, [
    listQuery.isLoading,
    listQuery.items,
    missingDetailQuery.data?.id,
    missingDetailQuery.isError,
    pendingItemDetailId,
    setPendingItemDetailId,
  ]);

  const items = useMemo<WorkItemView[]>(() => {
    const base = listQuery.items;
    const pinned = missingDetailQuery.data;
    if (!pinned || base.some((entry) => entry.id === pinned.id)) {
      return base;
    }
    return [pinned, ...base];
  }, [listQuery.items, missingDetailQuery.data]);

  const loading = listQuery.isLoading && items.length === 0;
  const hasMore = listQuery.hasMore;
  const loadingMore = listQuery.isFetchingNextPage;

  const handleLoadMore = useCallback(async () => {
    if (!hasMore || loadingMore) return;
    try {
      await listQuery.fetchNextPage();
    } catch (err) {
      toast.error(describeError(err).text);
    }
  }, [hasMore, listQuery, loadingMore]);

  const groups = useMemo<ItemGroup[]>(() => {
    const needsYou: WorkItemView[] = [];
    const inProgress: WorkItemView[] = [];
    const waiting: WorkItemView[] = [];
    const closed: WorkItemView[] = [];

    for (const item of items) {
      if (item.status === 'done' || item.status === 'cancelled') {
        closed.push(item);
      } else if (item.status === 'needs_you' || item.pending_inbox_count > 0) {
        needsYou.push(item);
      } else if (item.status === 'waiting') {
        waiting.push(item);
      } else {
        inProgress.push(item);
      }
    }

    const allGroups: ItemGroup[] = [
      {
        key: 'needs_you',
        label: pick({ zh: '待你处理', en: 'Needs you' }),
        items: needsYou,
      },
      {
        key: 'in_progress',
        label: pick({ zh: '进行中', en: 'In progress' }),
        items: inProgress,
      },
      {
        key: 'waiting',
        label: pick({ zh: '等待中', en: 'Waiting' }),
        items: waiting,
      },
      {
        key: 'closed',
        label: pick({ zh: '已关闭', en: 'Closed' }),
        items: closed,
      },
    ];

    return allGroups.filter((g) => {
      if (g.items.length === 0) return false;
      if (filterGroup === 'all') return true;
      return g.key === filterGroup;
    });
  }, [filterGroup, items, pick]);

  const needsYouCount = useMemo(
    () =>
      items.filter(
        (it) =>
          it.status !== 'done' &&
          it.status !== 'cancelled' &&
          (it.status === 'needs_you' || it.pending_inbox_count > 0),
      ).length,
    [items],
  );

  useEffect(() => {
    onNeedsCountChange?.(needsYouCount);
  }, [needsYouCount, onNeedsCountChange]);

  const automations = useMemo<AutomationSummaryRow[]>(
    () => (automationsProp ? [...automationsProp] : [...EMPTY_AUTOMATIONS]),
    [automationsProp],
  );

  const selectedContext = useMemo(() => {
    if (!selectedId) return null;
    for (const group of groups) {
      const idx = group.items.findIndex((it) => it.id === selectedId);
      if (idx >= 0) {
        return {
          group,
          idx,
          item: group.items[idx],
        };
      }
    }
    const direct = items.find((it) => it.id === selectedId);
    if (direct) {
      return {
        group: { key: 'in_progress' as const, label: '', items: [direct] },
        idx: 0,
        item: direct,
      };
    }
    return null;
  }, [groups, items, selectedId]);

  const handleItemUpdated = useCallback(
    (updated: WorkItemView) => {
      queryClient.setQueryData<WorkItemDetailView>(
        workItemQueryKeys.detail(updated.id),
        (prev) =>
          prev
            ? {
                ...prev,
                ...updated,
                links: updated.links ?? prev.links,
                children:
                  'children' in updated
                    ? (updated as WorkItemDetailView).children
                    : prev.children,
              }
            : prev,
      );
      invalidateWorkItemQueries(queryClient, updated.id);
    },
    [queryClient],
  );

  const handleQuickStatus = useCallback(
    async (item: WorkItemView, nextStatus: WorkItemStatus) => {
      if (mutatingId || !shell) return;
      setMutatingId(item.id);
      try {
        const updated = await shell.api.patchWorkItem(item.id, {
          status: nextStatus,
          expected_revision: item.revision,
        });
        handleItemUpdated(updated);
      } catch (err) {
        const isConflict =
          err instanceof ApiError &&
          (err.status === 409 || err.code === 'REVISION_CONFLICT');
        if (isConflict) {
          toast.warning(
            pick({
              zh: '工作项已被更新，已自动刷新最新状态。',
              en: 'Item changed concurrently; refreshed.',
            }),
          );
          invalidateWorkItemQueries(queryClient, item.id);
        } else {
          toast.error(describeError(err).text);
        }
      } finally {
        setMutatingId(null);
      }
    },
    [handleItemUpdated, mutatingId, pick, queryClient, shell],
  );

  const handleDrillChildItem = useCallback(
    (child: WorkItemView) => {
      setSelectedId(child.id);
      selectItem(child.id);
    },
    [selectItem],
  );

  const handleDrillParentItem = useCallback(
    (parentId: string) => {
      setSelectedId(parentId);
      selectItem(parentId);
    },
    [selectItem],
  );

  if (selectedInboxId && !isSwitchingBot) {
    return (
      <InboxDecisionDetail
        inboxId={selectedInboxId}
        expectedBotId={botId}
        onBack={() => {
          selectInbox(null);
        }}
      />
    );
  }

  if (
    (!isSwitchingBot || Boolean(pendingItemDetailId)) &&
    selectedContext?.item
  ) {
    const { group, idx, item } = selectedContext;
    const parentObj = item.parent_item_id
      ? items.find((entry) => entry.id === item.parent_item_id)
      : undefined;
    const parentItemMeta = item.parent_item_id
      ? {
          id: item.parent_item_id,
          title: parentObj?.title ?? item.parent_title ?? item.parent_item_id,
          status: parentObj?.status,
        }
      : null;
    return (
      <ItemDetailView
        item={item}
        parentItem={parentItemMeta}
        onSelectParentItem={handleDrillParentItem}
        canStepPrev={idx > 0}
        canStepNext={idx < group.items.length - 1}
        stepIndex={idx + 1}
        stepTotal={group.items.length}
        onBack={() => {
          setSelectedId(null);
          selectItem(null);
        }}
        onStepPrev={() => {
          const prev = group.items[idx - 1];
          if (prev) {
            setSelectedId(prev.id);
            selectItem(prev.id);
          }
        }}
        onStepNext={() => {
          const next = group.items[idx + 1];
          if (next) {
            setSelectedId(next.id);
            selectItem(next.id);
          }
        }}
        onItemUpdated={handleItemUpdated}
        onSelectChildItem={handleDrillChildItem}
      />
    );
  }

  return (
    <div
      data-testid="items-panel"
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {headerSlot}

      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2.5 pt-1 pb-5">
        {loading ? (
          <div className="space-y-1.5 px-1 py-2" aria-busy="true">
            {[0, 1, 2].map((idx) => (
              <Skeleton
                key={idx}
                className="h-[30px] w-full rounded-[6px] bg-muted"
              />
            ))}
          </div>
        ) : (
          <>
            {groups.map((group, groupIdx) => {
              const isClosed = group.key === 'closed';
              const visibleItems =
                isClosed && !closedExpanded
                  ? group.items.slice(0, CLOSED_DEFAULT_LIMIT)
                  : group.items;
              const hiddenCount = isClosed
                ? Math.max(0, group.items.length - CLOSED_DEFAULT_LIMIT)
                : 0;

              return (
                <section
                  key={group.key}
                  data-items-group={group.key}
                  className={cn(groupIdx === 0 ? 'mt-1' : 'mt-3')}
                >
                  <div className="px-1.5 pt-0.5 pb-1 text-[12px] font-medium text-muted-foreground">
                    {group.label}
                  </div>

                  <div className="flex flex-col">
                    {visibleItems.map((item) => {
                      const isRowClosed =
                        item.status === 'done' || item.status === 'cancelled';
                      const isUnread =
                        !isRowClosed &&
                        (item.status === 'needs_you' ||
                          item.pending_inbox_count > 0);
                      const hasProgress = item.progress.total > 0;
                      const compactAge = formatCompactAge(item.updated_at);
                      const busy = mutatingId === item.id;

                      return (
                        <div
                          key={item.id}
                          data-work-item-id={item.id}
                          className="group relative flex h-[30px] items-center gap-2 rounded-[6px] px-1.5 transition-colors hover:bg-accent"
                        >
                          <button
                            type="button"
                            onClick={() => {
                              setSelectedId(item.id);
                              selectItem(item.id);
                            }}
                            className="flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2 text-left focus-visible:outline-none"
                          >
                            <BotItemStatusIcon
                              status={toBotItemStatusIcon(
                                item.status,
                                item.pending_inbox_count,
                              )}
                            />
                            <span className="w-[34px] shrink-0 font-mono text-[12px] text-muted-foreground tabular-nums">
                              {formatWorkItemNum(item.id)}
                            </span>
                            <span
                              className={cn(
                                'min-w-0 flex-1 truncate text-[13px]',
                                isRowClosed
                                  ? 'text-muted-foreground'
                                  : 'text-foreground',
                              )}
                            >
                              {item.title}
                            </span>
                          </button>

                          {/* Resting right metadata */}
                          <span
                            className={cn(
                              'inline-flex shrink-0 items-center gap-1.5 text-[11.5px] text-muted-foreground tabular-nums',
                              !isRowClosed &&
                                'group-focus-within:hidden group-hover:hidden',
                            )}
                          >
                            {hasProgress ? (
                              <span
                                data-testid={`item-progress-${item.id}`}
                                className="rounded-[4px] bg-secondary px-1 font-mono text-[10.5px] text-muted-foreground tabular-nums"
                              >
                                {item.progress.done}/{item.progress.total}
                              </span>
                            ) : null}
                            {isUnread ? (
                              <span
                                aria-hidden
                                className="size-[5px] rounded-full bg-foreground/65"
                              />
                            ) : null}
                            {compactAge ? <span>{compactAge}</span> : null}
                          </span>

                          {/* Hover / Focus quick actions (open items only) */}
                          {!isRowClosed ? (
                            <span className="hidden shrink-0 items-center gap-0.5 group-focus-within:inline-flex group-hover:inline-flex">
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-xs"
                                disabled={busy}
                                aria-label={pick({
                                  zh: `标记 ${item.title} 完成`,
                                  en: `Mark ${item.title} done`,
                                })}
                                title={pick({
                                  zh: '标记完成',
                                  en: 'Mark done',
                                })}
                                onClick={(event) => {
                                  event.stopPropagation();
                                  void handleQuickStatus(item, 'done');
                                }}
                              >
                                <Check aria-hidden className="size-3" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-xs"
                                disabled={busy}
                                aria-label={pick({
                                  zh: `取消 ${item.title}`,
                                  en: `Cancel ${item.title}`,
                                })}
                                title={pick({ zh: '取消', en: 'Cancel' })}
                                onClick={(event) => {
                                  event.stopPropagation();
                                  void handleQuickStatus(item, 'cancelled');
                                }}
                              >
                                <X aria-hidden className="size-3" />
                              </Button>
                            </span>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>

                  {isClosed && hiddenCount > 0 ? (
                    <button
                      type="button"
                      onClick={() => {
                        setClosedExpanded((prev) => !prev);
                      }}
                      className="mt-0.5 ml-[24px] inline-flex h-6 items-center rounded-[5px] px-1.5 text-[12px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                    >
                      {closedExpanded
                        ? pick({ zh: '收起', en: 'Show less' })
                        : pick({
                            zh: `展开其余 ${String(hiddenCount)} 项`,
                            en: `Show ${String(hiddenCount)} more`,
                          })}
                    </button>
                  ) : null}
                </section>
              );
            })}

            {hasMore ? (
              <div className="mt-1.5 ml-[24px]">
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  loading={loadingMore}
                  onClick={() => {
                    void handleLoadMore();
                  }}
                  className="h-6 px-1.5 text-[12px] text-muted-foreground hover:text-foreground"
                >
                  {pick({ zh: '加载更多', en: 'Load more' })}
                </Button>
              </div>
            ) : null}

            {/* Bottom Automations section */}
            <section data-items-group="automations" className="mt-4">
              <div className="px-1.5 pt-0.5 pb-1 text-[12px] font-medium text-muted-foreground">
                {pick({ zh: '自动化', en: 'Automations' })}
              </div>
              {automations.length > 0 ? (
                <div className="flex flex-col">
                  {automations.map((auto) => (
                    <div
                      key={auto.id}
                      data-testid={`bot-automation-${auto.id}`}
                      className={cn(
                        'flex h-[30px] items-center gap-2 rounded-[6px] px-1.5 text-[13px] transition-colors hover:bg-accent',
                        auto.enabled
                          ? 'text-foreground'
                          : 'text-muted-foreground',
                      )}
                    >
                      {auto.icon === 'moon' ||
                      auto.name.toLowerCase().includes('memory') ? (
                        <Moon
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                      ) : (
                        <Repeat
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                      )}
                      <span className="min-w-0 flex-1 truncate">
                        {auto.name}
                      </span>
                      {auto.schedule ? (
                        <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                          {auto.schedule}
                        </span>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : (
                <p
                  data-testid="bot-automations-empty"
                  className="px-1.5 py-1 text-[12px] text-muted-foreground"
                >
                  {pick({
                    zh: '暂无关联的自动化工作流',
                    en: 'No automations configured for this bot',
                  })}
                </p>
              )}
            </section>
          </>
        )}
      </div>
    </div>
  );
}
