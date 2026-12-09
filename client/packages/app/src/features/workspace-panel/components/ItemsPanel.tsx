import { Check, Moon, Repeat, X } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import { ItemDetailView } from './ItemDetailView';
import {
  formatCompactAge,
  formatWorkItemNum,
  pureBotName,
  toBotItemStatusIcon,
} from './items-helpers';

import { BotItemStatusIcon } from '@/components/status';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  type InboxItem,
  type WorkItemComment,
  type WorkItemStatus,
  type WorkItemView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useUiStore } from '@/store/ui';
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
  itemsOverride?: readonly WorkItemView[];
  childrenByParentOverride?: Readonly<Record<string, readonly WorkItemView[]>>;
  hasMoreOverride?: boolean;
  automationsOverride?: readonly AutomationSummaryRow[];
  initialSelectedId?: string | null;
  commentsOverride?: readonly WorkItemComment[];
  inboxItemsOverride?: readonly InboxItem[];
  conflictNoticeOverride?: string | null;
  onLoadMoreOverride?: () => void;
  onNeedsCountChange?: (count: number) => void;
}

type GroupKey = 'needs_you' | 'in_progress' | 'waiting' | 'closed';

interface ItemGroup {
  key: GroupKey;
  label: string;
  items: WorkItemView[];
}

const CLOSED_DEFAULT_LIMIT = 5;

/**
 * C26 · 100% 纯净无框分组清单（方案 A+ 定稿）：
 * - 分组顺序：Needs you → In progress → Waiting → Closed（默认展示最近 5 条，超出缩进 ml-[24px] Show N more）；空分组不渲染
 * - 单行 30px BotItemRow：10×10px 状态图标 + #编号 + 单行截断标题 + 右端静息态（可选 2/3 进度微签 + 5px 未读点 + 极短时间）
 * - 开放项 Hover / Focus 原地替换为 ✓ Done / × Cancel 快捷钮
 * - 底部保留 Automations + 安静引导文案
 */
export function ItemsPanel({
  botId,
  botDisplayName,
  headerSlot,
  filterGroup = 'all',
  pageSize = 50,
  itemsOverride,
  childrenByParentOverride,
  hasMoreOverride = false,
  automationsOverride,
  initialSelectedId = null,
  commentsOverride,
  inboxItemsOverride,
  conflictNoticeOverride = null,
  onLoadMoreOverride,
  onNeedsCountChange,
}: ItemsPanelProps) {
  const { pick } = useI18n();
  const shell = useShell();

  const [items, setItems] = useState<WorkItemView[]>(() =>
    itemsOverride ? [...itemsOverride] : [],
  );
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [hasMore, setHasMore] = useState(hasMoreOverride);
  const [loading, setLoading] = useState(!itemsOverride);
  const [loadingMore, setLoadingMore] = useState(false);
  const [closedExpanded, setClosedExpanded] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(
    initialSelectedId,
  );
  const [mutatingId, setMutatingId] = useState<string | null>(null);
  const pendingItemDetailId = useUiStore((s) => s.pendingItemDetailId);
  const setPendingItemDetailId = useUiStore((s) => s.setPendingItemDetailId);

  useEffect(() => {
    if (!pendingItemDetailId || loading) return;
    const matched = items.find((it) => it.id === pendingItemDetailId);
    if (matched) {
      setSelectedId(matched.id);
      setPendingItemDetailId(null);
      return;
    }
    if (!shell) return;
    let cancelled = false;
    void shell.api
      .getWorkItem(pendingItemDetailId)
      .then((detail) => {
        if (cancelled) return;
        setItems((prev) =>
          prev.some((it) => it.id === detail.id) ? prev : [detail, ...prev],
        );
        setSelectedId(detail.id);
        setPendingItemDetailId(null);
      })
      .catch(() => {
        if (!cancelled) setPendingItemDetailId(null);
      });
    return () => {
      cancelled = true;
    };
  }, [items, loading, pendingItemDetailId, setPendingItemDetailId, shell]);

  useEffect(() => {
    if (itemsOverride) {
      setItems([...itemsOverride]);
      setHasMore(hasMoreOverride);
      setLoading(false);
      return;
    }
    if (!shell) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    shell.api
      .listWorkItems({ owner_bot_id: botId, limit: pageSize })
      .then((res) => {
        if (cancelled) return;
        setItems((prev) => {
          const keepPinned =
            selectedId &&
            !res.items.some((it) => it.id === selectedId) &&
            prev.find((it) => it.id === selectedId);
          return keepPinned ? [keepPinned, ...res.items] : res.items;
        });
        setNextCursor(res.next_cursor);
        setHasMore(res.has_more);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          toast.error(describeError(err).text);
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [botId, hasMoreOverride, itemsOverride, pageSize, shell]);

  const handleLoadMore = useCallback(async () => {
    if (onLoadMoreOverride) {
      onLoadMoreOverride();
      return;
    }
    if (!shell || !nextCursor || loadingMore) return;
    setLoadingMore(true);
    try {
      const res = await shell.api.listWorkItems({
        owner_bot_id: botId,
        cursor: nextCursor,
        limit: pageSize,
      });
      setItems((prev) => {
        const seen = new Set(prev.map((x) => x.id));
        const merged = [...prev];
        for (const entry of res.items) {
          if (!seen.has(entry.id)) merged.push(entry);
        }
        return merged;
      });
      setNextCursor(res.next_cursor);
      setHasMore(res.has_more);
    } catch (err) {
      toast.error(describeError(err).text);
    } finally {
      setLoadingMore(false);
    }
  }, [botId, loadingMore, nextCursor, onLoadMoreOverride, pageSize, shell]);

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
      { key: 'needs_you', label: 'Needs you', items: needsYou },
      { key: 'in_progress', label: 'In progress', items: inProgress },
      { key: 'waiting', label: 'Waiting', items: waiting },
      { key: 'closed', label: 'Closed', items: closed },
    ];

    return allGroups.filter((g) => {
      if (g.items.length === 0) return false;
      if (filterGroup === 'all') return true;
      return g.key === filterGroup;
    });
  }, [filterGroup, items]);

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
    () =>
      automationsOverride
        ? [...automationsOverride]
        : [
            {
              id: 'auto-tidy-memory',
              name: 'Tidy memory',
              schedule: 'Nightly',
              enabled: true,
              icon: 'moon',
            },
          ],
    [automationsOverride],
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

  const handleItemUpdated = useCallback((updated: WorkItemView) => {
    setItems((prev) => {
      const exists = prev.some((entry) => entry.id === updated.id);
      if (!exists) return [updated, ...prev];
      return prev.map((entry) => (entry.id === updated.id ? updated : entry));
    });
  }, []);

  const handleQuickStatus = useCallback(
    async (item: WorkItemView, nextStatus: WorkItemStatus) => {
      if (mutatingId) return;
      setMutatingId(item.id);
      try {
        if (shell) {
          const updated = await shell.api.patchWorkItem(item.id, {
            status: nextStatus,
            expected_revision: item.revision,
          });
          handleItemUpdated(updated);
        } else {
          handleItemUpdated({
            ...item,
            status: nextStatus,
            revision: item.revision + 1,
          });
        }
      } catch (err) {
        const isConflict =
          err instanceof ApiError &&
          (err.status === 409 || err.code === 'REVISION_CONFLICT');
        if (isConflict && shell) {
          toast.warning(
            pick({
              zh: '工作项已被更新，已自动刷新最新状态。',
              en: 'Item changed concurrently; refreshed.',
            }),
          );
          try {
            const latest = await shell.api.getWorkItem(item.id);
            handleItemUpdated(latest);
          } catch {
            // ignore refresh failure
          }
        } else {
          toast.error(describeError(err).text);
        }
      } finally {
        setMutatingId(null);
      }
    },
    [handleItemUpdated, mutatingId, pick, shell],
  );

  const handleDrillChildItem = useCallback((child: WorkItemView) => {
    setItems((prev) =>
      prev.some((entry) => entry.id === child.id) ? prev : [...prev, child],
    );
    setSelectedId(child.id);
  }, []);

  const handleDrillParentItem = useCallback(
    (parentId: string) => {
      const existing = items.find((entry) => entry.id === parentId);
      if (existing) {
        setSelectedId(existing.id);
        return;
      }
      if (!shell) return;
      void shell.api
        .getWorkItem(parentId)
        .then((detail) => {
          setItems((prev) =>
            prev.some((entry) => entry.id === detail.id)
              ? prev
              : [detail, ...prev],
          );
          setSelectedId(detail.id);
        })
        .catch(() => undefined);
    },
    [items, shell],
  );

  if (selectedContext?.item) {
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
        }}
        onStepPrev={() => {
          const prev = group.items[idx - 1];
          if (prev) setSelectedId(prev.id);
        }}
        onStepNext={() => {
          const next = group.items[idx + 1];
          if (next) setSelectedId(next.id);
        }}
        onItemUpdated={handleItemUpdated}
        onSelectChildItem={handleDrillChildItem}
        childrenOverride={childrenByParentOverride?.[item.id]}
        commentsOverride={commentsOverride}
        inboxItemsOverride={inboxItemsOverride}
        conflictNoticeOverride={conflictNoticeOverride}
      />
    );
  }

  const pureName =
    pureBotName(botDisplayName) ||
    pureBotName(items[0]?.owner_bot_handle) ||
    pureBotName(botId);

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
                      const hasProgress = (item.progress?.total ?? 0) > 0;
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
                                {item.progress?.done ?? 0}/
                                {item.progress?.total ?? 0}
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
                        ? 'Show less'
                        : `Show ${String(hiddenCount)} more`}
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
                Automations
              </div>
              {automations.length > 0 ? (
                <div className="flex flex-col">
                  {automations.map((auto) => (
                    <div
                      key={auto.id}
                      className="flex h-[30px] items-center gap-2 rounded-[6px] px-1.5 text-[13px] text-foreground transition-colors hover:bg-accent"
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
                    </div>
                  ))}
                </div>
              ) : null}
              <p className="mt-1 px-1.5 pl-[26px] text-[11.5px] leading-[17px] text-muted-foreground">
                Ask {pureName} in chat to run something on a schedule or when
                something happens.
              </p>
            </section>
          </>
        )}
      </div>
    </div>
  );
}
