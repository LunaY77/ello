import { ChevronDown, ChevronRight, Clock, Repeat } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { toast } from 'sonner';

import { ItemDetailView } from './ItemDetailView';
import { toBotItemStatusIcon } from './items-helpers';

import { BotItemStatusIcon } from '@/components/status';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { InboxItem, WorkItemComment, WorkItemView } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

export interface AutomationSummaryRow {
  id: string;
  name: string;
  schedule: string;
  enabled: boolean;
}

export interface ItemsPanelProps {
  botId: string;
  pageSize?: number;
  itemsOverride?: readonly WorkItemView[];
  hasMoreOverride?: boolean;
  automationsOverride?: readonly AutomationSummaryRow[];
  initialSelectedId?: string | null;
  commentsOverride?: readonly WorkItemComment[];
  inboxItemsOverride?: readonly InboxItem[];
  conflictNoticeOverride?: string | null;
  onLoadMoreOverride?: () => void;
}

type GroupKey = 'needs_you' | 'in_progress' | 'waiting' | 'closed';

interface ItemGroup {
  key: GroupKey;
  label: string;
  items: WorkItemView[];
}

/**
 * C26 · 无边框安静分组 Items 列表（严格对齐 /v1/items 键集游标分页与零双轨审批投影）：
 * - 5 个安静分组头：Needs you / In progress / Waiting / Closed（默认折叠仅显计数）+ Automations
 * - 每行 min-h-[40px] 无边框极简行，左 BotItemStatusIcon (10×10px)，中标题 + 显式归属 `@owner · from @sender`，右相对时间 + pending_inbox 暖琥珀微签
 * - 点击原地钻取 ItemDetailView（支持同分组上下步进 [ / ]）
 */
export function ItemsPanel({
  botId,
  pageSize = 50,
  itemsOverride,
  hasMoreOverride = false,
  automationsOverride,
  initialSelectedId = null,
  commentsOverride,
  inboxItemsOverride,
  conflictNoticeOverride = null,
  onLoadMoreOverride,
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
        setItems(res.items);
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

    return [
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
  }, [items, pick]);

  const automations = useMemo<AutomationSummaryRow[]>(
    () =>
      automationsOverride
        ? [...automationsOverride]
        : [
            {
              id: 'auto-patrol',
              name: pick({ zh: '定时巡检', en: 'Patrol check' }),
              schedule: 'every 1h',
              enabled: true,
            },
          ],
    [automationsOverride, pick],
  );

  // Locate selected item and its sibling group for [ / ] stepping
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
    return null;
  }, [groups, selectedId]);

  const handleItemUpdated = useCallback((updated: WorkItemView) => {
    setItems((prev) =>
      prev.map((entry) => (entry.id === updated.id ? updated : entry)),
    );
  }, []);

  if (selectedContext?.item) {
    const { group, idx, item } = selectedContext;
    return (
      <ItemDetailView
        item={item}
        canStepPrev={idx > 0}
        canStepNext={idx < group.items.length - 1}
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
        commentsOverride={commentsOverride}
        inboxItemsOverride={inboxItemsOverride}
        conflictNoticeOverride={conflictNoticeOverride}
      />
    );
  }

  return (
    <div
      data-testid="items-panel"
      className="flex h-full min-h-0 flex-col overflow-y-auto overscroll-contain bg-card pb-6"
    >
      {loading ? (
        <div className="space-y-2 p-3" aria-busy="true">
          {[0, 1, 2].map((idx) => (
            <Skeleton
              key={idx}
              className="h-10 w-full rounded-[6px] bg-muted"
            />
          ))}
        </div>
      ) : (
        <>
          {groups.map((group) => {
            const isClosed = group.key === 'closed';
            const showItems = !isClosed || closedExpanded;
            return (
              <section
                key={group.key}
                data-items-group={group.key}
                className="flex flex-col"
              >
                {isClosed ? (
                  <button
                    type="button"
                    aria-expanded={closedExpanded}
                    onClick={() => {
                      setClosedExpanded((prev) => !prev);
                    }}
                    className="flex items-center justify-between px-3 pt-3 pb-1 text-left text-[11px] font-medium text-muted-foreground transition-colors hover:text-foreground"
                  >
                    <span className="inline-flex items-center gap-1">
                      {closedExpanded ? (
                        <ChevronDown aria-hidden className="size-3" />
                      ) : (
                        <ChevronRight aria-hidden className="size-3" />
                      )}
                      <span>{group.label}</span>
                    </span>
                    <span className="font-mono tabular-nums">
                      {group.items.length}
                    </span>
                  </button>
                ) : (
                  <div className="flex items-center justify-between px-3 pt-3 pb-1 text-[11px] font-medium text-muted-foreground">
                    <span>{group.label}</span>
                    <span className="font-mono tabular-nums">
                      {group.items.length}
                    </span>
                  </div>
                )}

                {showItems ? (
                  group.items.length === 0 ? (
                    <div className="px-3 py-1.5 text-[11px] text-muted-foreground">
                      {pick({ zh: '暂无项目', en: 'None' })}
                    </div>
                  ) : (
                    <div className="flex flex-col gap-0.5">
                      {group.items.map((item) => {
                        const originText = item.origin_bot_id
                          ? `from @${item.origin_bot_handle ?? item.origin_bot_id}`
                          : 'from Owner';
                        return (
                          <button
                            key={item.id}
                            type="button"
                            data-work-item-id={item.id}
                            onClick={() => {
                              setSelectedId(item.id);
                            }}
                            className="mx-1.5 flex min-h-[40px] items-start gap-2 rounded-[6px] px-3 py-1.5 text-left transition-colors hover:bg-accent/55 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                          >
                            <span className="mt-1 shrink-0">
                              <BotItemStatusIcon
                                status={toBotItemStatusIcon(
                                  item.status,
                                  item.pending_inbox_count,
                                )}
                              />
                            </span>

                            <span className="min-w-0 flex-1">
                              <span className="block truncate text-[13px] leading-snug text-foreground">
                                {item.title}
                              </span>
                              <span className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                                <span className="max-w-[65%] shrink-0 truncate font-mono">
                                  @{item.owner_bot_handle} · {originText}
                                </span>
                                {item.parent_title ? (
                                  <span className="min-w-0 truncate opacity-85">
                                    ↳ {item.parent_title}
                                  </span>
                                ) : null}
                              </span>
                            </span>

                            <span className="flex shrink-0 flex-col items-end gap-1 pt-0.5">
                              <span className="text-[11px] text-muted-foreground tabular-nums">
                                <RelativeTime value={item.updated_at} />
                              </span>
                              {item.pending_inbox_count > 0 ? (
                                <span
                                  data-testid={`pending-inbox-badge-${item.id}`}
                                  className="inline-flex h-[18px] items-center rounded-[5px] bg-warning/15 px-1.5 font-mono text-[10px] font-medium text-warning tabular-nums"
                                >
                                  {item.pending_inbox_count}{' '}
                                  {pick({ zh: '待审', en: 'pending' })}
                                </span>
                              ) : null}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  )
                ) : null}
              </section>
            );
          })}

          {hasMore ? (
            <div className="px-3 pt-2">
              <Button
                type="button"
                variant="outline"
                size="xs"
                loading={loadingMore}
                onClick={() => {
                  void handleLoadMore();
                }}
                className="w-full"
              >
                {pick({ zh: '加载更多', en: 'Load more' })}
              </Button>
            </div>
          ) : null}

          {/* 5th quiet group: Automations */}
          <section
            data-items-group="automations"
            className="mt-1 flex flex-col border-t border-border/60 pt-1"
          >
            <div className="flex items-center justify-between px-3 pt-2 pb-1 text-[11px] font-medium text-muted-foreground">
              <span>{pick({ zh: '自动化', en: 'Automations' })}</span>
              <span className="font-mono tabular-nums">
                {automations.length}
              </span>
            </div>
            {automations.length === 0 ? (
              <div className="px-3 py-1.5 text-[11px] text-muted-foreground">
                {pick({ zh: '暂无自动化规则', en: 'No automations' })}
              </div>
            ) : (
              <div className="flex flex-col gap-0.5">
                {automations.map((auto) => (
                  <div
                    key={auto.id}
                    className="mx-1.5 flex min-h-8 items-center gap-2 rounded-[6px] px-3 py-1 text-xs text-foreground"
                  >
                    <Repeat
                      aria-hidden
                      className={cn(
                        'size-3 shrink-0',
                        auto.enabled
                          ? 'text-muted-foreground'
                          : 'text-muted-foreground/45',
                      )}
                    />
                    <span className="min-w-0 flex-1 truncate">{auto.name}</span>
                    <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px] text-muted-foreground tabular-nums">
                      <Clock aria-hidden className="size-3" />
                      {auto.schedule}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </section>
        </>
      )}
    </div>
  );
}
