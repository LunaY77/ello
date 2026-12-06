import { useQueryClient } from '@tanstack/react-query';
import { ChevronRight, Inbox, Plus } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  buildMissionControlSections,
  canQuickComplete,
  evaluateKeyboardGuard,
  type MissionControlBucket,
  type MissionControlRowEntry,
  type MissionControlScope,
} from '../model/work-item-helpers';
import {
  useDoneRootItemsQuery,
  useExpandedChildrenQueries,
  useNeedsYouChildrenQuery,
  useWorkItemRealtimeSync,
  useWorkItemRootsQuery,
  workItemQueryKeys,
} from '../model/work-item-queries';

import { CreateWorkItemDialog } from './CreateWorkItemDialog';
import { MissionControlDetailPanel } from './MissionControlDetailPanel';
import { MissionControlHeader } from './MissionControlHeader';
import { WorkItemRow } from './WorkItemRow';

import { usePaneActive } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet';
import { Skeleton } from '@/components/ui/skeleton';
import { useBots, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  type CreateWorkItemInput,
  type WorkItemView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { usePrefsStore } from '@/store/prefs';
import { cn } from '@/utils/cn';

const SEARCH_DEBOUNCE_MS = 150;
const UNDO_TOAST_DURATION_MS = 5000;

export interface MissionControlPageProps {
  /** Storybook/测试可注入默认打开的工作项 ID。 */
  initialSelectedItemId?: string | null;
  /** Storybook/测试可覆盖容器断点宽度（避免 jsdom 下 ResizeObserver 宽度为 0）。 */
  overrideViewportWidth?: number;
}

/**
 * `C27` 全局 `Mission Control` MVP 主视图：
 * - 单层 36px `PageHeader`（含中部 `app-drag-region` 与 `<900px` `Filter` Popover）；
 * - 4 分组无边框列表 + 2 层 `1px` L 形连接树 + `@container/mc-list` 三档渐进折叠；
 * - 右侧 `ItemDetail`（`>=1024px` 页内分栏 / `<1024px` 右滑 `Sheet`）；
 * - 五重硬守卫纯键盘 Triage（`j`/`k`/`ArrowDown`/`ArrowUp`/`Enter`/`/`/`e`/`Esc`）。
 */
export function MissionControlPage({
  initialSelectedItemId = null,
  overrideViewportWidth,
}: MissionControlPageProps = {}) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const paneActive = usePaneActive();
  const { t } = useI18n();
  const dnd = usePrefsStore((s) => s.notifications.dnd);
  const mutedAttention = dnd.enabled && !dnd.allowP0Bypass;

  useWorkItemRealtimeSync();

  const botsQuery = useBots();
  const bots = botsQuery.bots;

  // 筛选状态（搜索框 150ms 防抖）
  const [searchText, setSearchText] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [ownerBotId, setOwnerBotId] = useState<string | null>(null);
  const [scope, setScope] = useState<MissionControlScope>('active');
  const [filterPopoverOpen, setFilterPopoverOpen] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);

  // 树展开、Done 折叠与选中详情
  const [userExpandedOverrides, setUserExpandedOverrides] = useState<
    Record<string, boolean>
  >({});
  const [doneExpanded, setDoneExpanded] = useState(false);
  const [selectedRowKey, setSelectedRowKey] = useState<string | null>(
    initialSelectedItemId ? `item:${initialSelectedItemId}` : null,
  );
  const [openDetailItemId, setOpenDetailItemId] = useState<string | null>(
    initialSelectedItemId,
  );
  const [focusBlockerToken, setFocusBlockerToken] = useState(0);

  // 响应式宽度观测（>=900px 顶栏展开 / >=1024px 页内分栏）
  const pageRef = useRef<HTMLDivElement | null>(null);
  const [measuredWidth, setMeasuredWidth] = useState<number>(() =>
    typeof window !== 'undefined' ? window.innerWidth : 1280,
  );

  useEffect(() => {
    if (overrideViewportWidth !== undefined) return;
    const node = pageRef.current;
    if (!node || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width && width > 0) {
        setMeasuredWidth(width);
      }
    });
    observer.observe(node);
    return () => {
      observer.disconnect();
    };
  }, [overrideViewportWidth]);

  const effectiveWidth = overrideViewportWidth ?? measuredWidth;
  const compactHeader = effectiveWidth < 900;
  const wideLayout = effectiveWidth >= 1024;

  // 150ms 搜索防抖
  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedQuery(searchText.trim());
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
    };
  }, [searchText]);

  const isSearchMode = debouncedQuery.length > 0;

  // 1. 根列表键集游标分页查询
  const rootsQuery = useWorkItemRootsQuery({
    ownerBotId,
    q: debouncedQuery,
    scope,
  });

  const rootItems = useMemo(
    () => rootsQuery.data?.pages.flatMap((p) => p.items) ?? [],
    [rootsQuery.data],
  );

  // 2. Done 分组按需懒拉（仅在 Active 模式下展开 Done 时激活；All 模式根查询已包含终态）
  const shouldLazyLoadDone =
    doneExpanded && scope === 'active' && !isSearchMode;
  const { doneQuery, cancelledQuery } = useDoneRootItemsQuery({
    ownerBotId,
    q: debouncedQuery,
    enabled: shouldLazyLoadDone,
  });

  const doneRootItems = useMemo(() => {
    if (!shouldLazyLoadDone) return [];
    const done = doneQuery.data?.pages.flatMap((p) => p.items) ?? [];
    const cancelled = cancelledQuery.data?.pages.flatMap((p) => p.items) ?? [];
    return [...done, ...cancelled].sort(
      (a, b) =>
        b.updated_at.localeCompare(a.updated_at) || b.id.localeCompare(a.id),
    );
  }, [cancelledQuery.data, doneQuery.data, shouldLazyLoadDone]);

  // 3. depth 2 待审批/需确认子项查询（零漏报置顶投影）
  const needsYouChildrenQuery = useNeedsYouChildrenQuery({
    ownerBotId,
    q: debouncedQuery,
  });

  // 4. 含 progress.needs_you > 0 的父项默认自动展开
  const expandedParentIds = useMemo(() => {
    const set = new Set<string>();
    for (const item of [...rootItems, ...doneRootItems]) {
      if (item.parent_item_id) continue;
      const override = userExpandedOverrides[item.id];
      if (override === true) {
        set.add(item.id);
      } else if (
        override === undefined &&
        (item.progress?.needs_you ?? 0) > 0
      ) {
        set.add(item.id);
      }
    }
    return set;
  }, [doneRootItems, rootItems, userExpandedOverrides]);

  const expandedParentIdList = useMemo(
    () => Array.from(expandedParentIds),
    [expandedParentIds],
  );

  // 5. 懒加载已展开父项的直接子项（不受 Active/All 隐藏已完成子项）
  const childrenQueries = useExpandedChildrenQueries(expandedParentIdList);
  const childrenByParent = useMemo(() => {
    const map: Record<string, WorkItemView[]> = {};
    expandedParentIdList.forEach((parentId, index) => {
      const data = childrenQueries[index]?.data;
      if (data) {
        map[parentId] = data.items;
      }
    });
    return map;
  }, [childrenQueries, expandedParentIdList]);

  const { sections, visibleRows, activeRootCount } = useMemo(
    () =>
      buildMissionControlSections({
        rootItems,
        expandedParentIds,
        childrenByParent,
        doneExpanded,
        doneRootItems,
        scope,
        isSearchMode,
        needsYouChildren: needsYouChildrenQuery.data?.items ?? [],
      }),
    [
      childrenByParent,
      doneExpanded,
      doneRootItems,
      expandedParentIds,
      isSearchMode,
      needsYouChildrenQuery.data?.items,
      rootItems,
      scope,
    ],
  );

  const effectiveSelectedRowKey = useMemo(() => {
    if (
      selectedRowKey &&
      visibleRows.some((r) => r.rowKey === selectedRowKey)
    ) {
      return selectedRowKey;
    }
    if (openDetailItemId) {
      return (
        visibleRows.find((r) => r.item.id === openDetailItemId)?.rowKey ??
        selectedRowKey
      );
    }
    return selectedRowKey;
  }, [openDetailItemId, selectedRowKey, visibleRows]);

  const handleSelectItemFromDetail = useCallback(
    (id: string) => {
      setOpenDetailItemId(id);
      const matched = visibleRows.find((r) => r.item.id === id);
      setSelectedRowKey(matched ? matched.rowKey : `item:${id}`);
    },
    [visibleRows],
  );

  // Refs：列表行焦点、搜索输入框、Detail 容器
  const rowRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const popoverSearchInputRef = useRef<HTMLInputElement | null>(null);
  const detailContainerRef = useRef<HTMLElement | null>(null);

  const registerRowRef = useCallback(
    (rowKey: string) => (el: HTMLDivElement | null) => {
      if (el) {
        rowRefs.current.set(rowKey, el);
      } else {
        rowRefs.current.delete(rowKey);
      }
    },
    [],
  );

  const focusRow = useCallback((rowKey: string) => {
    const el = rowRefs.current.get(rowKey);
    if (!el) return;
    el.focus();
    el.scrollIntoView({ block: 'nearest' });
  }, []);

  const handleToggleExpand = useCallback(
    (itemId: string) => {
      setUserExpandedOverrides((prev) => {
        const current = prev[itemId];
        if (current !== undefined) {
          return { ...prev, [itemId]: !current };
        }
        const isCurrentlyAutoExpanded = expandedParentIds.has(itemId);
        return { ...prev, [itemId]: !isCurrentlyAutoExpanded };
      });
    },
    [expandedParentIds],
  );

  const handleSelectRow = useCallback((entry: MissionControlRowEntry) => {
    setSelectedRowKey(entry.rowKey);
    setOpenDetailItemId(entry.item.id);
  }, []);

  const handleCloseDetail = useCallback(() => {
    setOpenDetailItemId(null);
    if (selectedRowKey) {
      requestAnimationFrame(() => {
        focusRow(selectedRowKey);
      });
    }
  }, [focusRow, selectedRowKey]);

  const handleCreateWorkItem = useCallback(
    async (input: CreateWorkItemInput) => {
      if (!shell) return;
      const created = await shell.api.createWorkItem(input);
      await queryClient.invalidateQueries({
        queryKey: workItemQueryKeys.all(),
      });
      setSelectedRowKey(`item:${created.id}`);
      setOpenDetailItemId(created.id);
    },
    [queryClient, shell],
  );

  // `e` 快捷键一键完成（含防误结阻断 + 焦点顺延 + 等新 revision 开放 5s 可撤销 Toast）
  const handleQuickComplete = useCallback(
    async (entry: MissionControlRowEntry, currentIndex: number) => {
      if (!shell) return;
      const check = canQuickComplete(entry.item);
      if (check.kind === 'noop') return;
      if (check.kind === 'blocked') {
        setSelectedRowKey(entry.rowKey);
        setOpenDetailItemId(entry.item.id);
        setFocusBlockerToken((n) => n + 1);
        toast.info(t('mc.blockedToast'));
        return;
      }

      const previousStatus = entry.item.status;
      const nextRow =
        visibleRows[currentIndex + 1] ?? visibleRows[currentIndex - 1] ?? null;

      try {
        const updated = await shell.api.updateWorkItem(entry.item.id, {
          status: 'done',
          expected_revision: entry.item.revision,
        });

        await queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });

        // 成功后焦点顺延至下一可见行（宽屏同步刷新 ItemDetail）
        if (nextRow) {
          setSelectedRowKey(nextRow.rowKey);
          if (wideLayout && openDetailItemId) {
            setOpenDetailItemId(nextRow.item.id);
          }
          requestAnimationFrame(() => {
            focusRow(nextRow.rowKey);
          });
        } else if (openDetailItemId === entry.item.id) {
          setOpenDetailItemId(null);
        }

        // 待 PATCH 返回新 revision 后开放 5s（Sonner 内置悬停/失焦暂停）可撤销 Toast
        const newRevision = updated.revision;
        toast(t('mc.markedDone', { title: entry.item.title }), {
          duration: UNDO_TOAST_DURATION_MS,
          action: {
            label: t('common.undo'),
            onClick: () => {
              void (async () => {
                try {
                  await shell.api.updateWorkItem(entry.item.id, {
                    status: previousStatus,
                    expected_revision: newRevision,
                  });
                  await queryClient.invalidateQueries({
                    queryKey: workItemQueryKeys.all(),
                  });
                  toast.success(t('mc.undone'));
                } catch (undoErr: unknown) {
                  if (undoErr instanceof ApiError && undoErr.status === 409) {
                    toast.info(t('mc.revisionConflict'));
                    await queryClient.invalidateQueries({
                      queryKey: workItemQueryKeys.all(),
                    });
                  } else {
                    toast.error(describeError(undoErr).text);
                  }
                }
              })();
            },
          },
        });
      } catch (error: unknown) {
        if (error instanceof ApiError && error.status === 409) {
          toast.info(t('mc.revisionConflict'));
          await queryClient.invalidateQueries({
            queryKey: workItemQueryKeys.all(),
          });
        } else {
          toast.error(describeError(error).text);
        }
      }
    },
    [
      focusRow,
      openDetailItemId,
      queryClient,
      shell,
      t,
      visibleRows,
      wideLayout,
    ],
  );

  // 五重纯键盘 Triage 监听器
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const guard = evaluateKeyboardGuard(event, {
        paneActive,
        detailContainer: detailContainerRef.current,
        detailOpen: openDetailItemId !== null,
      });
      if (!guard.allowed) return;

      if (guard.scope === 'detail_escape') {
        event.preventDefault();
        if (guard.blurTarget) {
          guard.blurTarget.blur();
          detailContainerRef.current?.focus();
        } else {
          handleCloseDetail();
        }
        return;
      }

      if (event.key === '/') {
        event.preventDefault();
        if (compactHeader) {
          setFilterPopoverOpen(true);
          requestAnimationFrame(() => {
            popoverSearchInputRef.current?.focus();
          });
        } else {
          searchInputRef.current?.focus();
        }
        return;
      }

      if (event.key === 'Escape') {
        if (openDetailItemId) {
          event.preventDefault();
          handleCloseDetail();
        }
        return;
      }

      if (visibleRows.length === 0) return;

      const currentIndex = effectiveSelectedRowKey
        ? visibleRows.findIndex((r) => r.rowKey === effectiveSelectedRowKey)
        : -1;

      if (event.key === 'j' || event.key === 'ArrowDown') {
        event.preventDefault();
        const nextIndex =
          currentIndex < 0
            ? 0
            : Math.min(visibleRows.length - 1, currentIndex + 1);
        const nextRow = visibleRows[nextIndex];
        if (nextRow) {
          setSelectedRowKey(nextRow.rowKey);
          if (wideLayout && openDetailItemId) {
            setOpenDetailItemId(nextRow.item.id);
          }
          focusRow(nextRow.rowKey);
        }
        return;
      }

      if (event.key === 'k' || event.key === 'ArrowUp') {
        event.preventDefault();
        const prevIndex = currentIndex <= 0 ? 0 : currentIndex - 1;
        const prevRow = visibleRows[prevIndex];
        if (prevRow) {
          setSelectedRowKey(prevRow.rowKey);
          if (wideLayout && openDetailItemId) {
            setOpenDetailItemId(prevRow.item.id);
          }
          focusRow(prevRow.rowKey);
        }
        return;
      }

      if (event.key === 'Enter') {
        const target =
          currentIndex >= 0 ? visibleRows[currentIndex] : visibleRows[0];
        if (target) {
          event.preventDefault();
          setSelectedRowKey(target.rowKey);
          setOpenDetailItemId(target.item.id);
          requestAnimationFrame(() => {
            detailContainerRef.current?.focus();
          });
        }
        return;
      }

      if (event.key === 'e') {
        const target = currentIndex >= 0 ? visibleRows[currentIndex] : null;
        if (target) {
          event.preventDefault();
          void handleQuickComplete(target, currentIndex);
        }
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [
    compactHeader,
    effectiveSelectedRowKey,
    focusRow,
    handleCloseDetail,
    handleQuickComplete,
    openDetailItemId,
    paneActive,
    visibleRows,
    wideLayout,
  ]);

  const isLoading =
    shell === null || (rootsQuery.isLoading && rootItems.length === 0);
  const error = rootsQuery.error;
  const hasAnyActiveOrDoneRows =
    sections.some((s) => s.bucket !== 'done' && s.rows.length > 0) ||
    (scope === 'all' && sections.some((s) => s.rows.length > 0));
  const isFiltered = isSearchMode || ownerBotId !== null;

  return (
    <div
      ref={pageRef}
      data-testid="mission-control-page"
      className="flex h-full min-h-0 flex-1 flex-col bg-background text-foreground"
    >
      <MissionControlHeader
        activeCount={activeRootCount}
        searchText={searchText}
        onSearchChange={setSearchText}
        ownerBotId={ownerBotId}
        onOwnerBotChange={setOwnerBotId}
        scope={scope}
        onScopeChange={setScope}
        bots={bots}
        compactHeader={compactHeader}
        filterPopoverOpen={filterPopoverOpen}
        onFilterPopoverOpenChange={setFilterPopoverOpen}
        searchInputRef={searchInputRef}
        popoverSearchInputRef={popoverSearchInputRef}
        onOpenCreate={() => {
          setCreateOpen(true);
        }}
      />

      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* 主列表列：声明 @container/mc-list 容器驱动三档渐进折叠 */}
        <div
          data-testid="mc-list-column"
          className="@container/mc-list flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto py-3"
        >
          {isLoading ? (
            <div className="flex flex-col gap-2 px-4" aria-hidden="true">
              <Skeleton className="h-9 w-full rounded-[6px]" />
              <Skeleton className="h-9 w-full rounded-[6px]" />
              <Skeleton className="h-9 w-full rounded-[6px]" />
            </div>
          ) : error && rootItems.length === 0 ? (
            <div
              role="alert"
              className="mx-4 flex items-center justify-between rounded-lg border border-destructive/30 bg-card px-4 py-3 text-sm text-destructive"
            >
              <span>{describeError(error).text}</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  void rootsQuery.refetch();
                }}
              >
                {t('home.retry')}
              </Button>
            </div>
          ) : !hasAnyActiveOrDoneRows && !doneExpanded ? (
            /* 安静 0 任务空态：零插画、零入场动画 */
            <div
              data-testid="mc-empty-state"
              className="flex flex-1 flex-col items-center justify-center gap-3 px-6 py-16 text-center"
            >
              <Inbox
                aria-hidden="true"
                className="size-6 stroke-[1.5] text-muted-foreground"
              />
              <p className="text-[13px] text-muted-foreground">
                {isFiltered ? t('mc.emptyFiltered') : t('mc.emptyTitle')}
              </p>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-7 gap-1 text-[12px]"
                onClick={() => {
                  setCreateOpen(true);
                }}
              >
                <Plus aria-hidden="true" className="size-3.5" />
                <span>{t('mc.newItem')}</span>
              </Button>
            </div>
          ) : (
            <div
              aria-label={t('mc.title')}
              className="flex flex-col gap-4 pb-6"
            >
              {sections.map((section) => {
                const isDoneGroup = section.bucket === 'done';
                if (!isDoneGroup && section.rows.length === 0) {
                  return null;
                }

                return (
                  <section
                    key={section.bucket}
                    data-testid={`mc-group-${section.bucket}`}
                    className="flex flex-col"
                  >
                    {isDoneGroup ? (
                      <button
                        type="button"
                        data-testid="mc-done-toggle"
                        aria-expanded={doneExpanded}
                        onClick={() => {
                          setDoneExpanded((prev) => !prev);
                        }}
                        className="mx-3 mb-1 flex h-7 items-center gap-1.5 text-left text-[11px] font-medium tracking-wide text-muted-foreground uppercase transition-colors hover:text-foreground"
                      >
                        <ChevronRight
                          aria-hidden="true"
                          className={cn(
                            'size-3.5 transition-transform duration-120 motion-reduce:transition-none',
                            doneExpanded && 'rotate-90',
                          )}
                        />
                        <span>{groupLabel(section.bucket, t)}</span>
                        {doneExpanded && (
                          <span className="font-mono tabular-nums">
                            {section.count}
                          </span>
                        )}
                      </button>
                    ) : (
                      <div className="mx-3 mb-1 flex h-7 items-center gap-2 text-[11px] font-medium tracking-wide uppercase">
                        <span
                          className={cn(
                            section.bucket === 'needs_you' && !mutedAttention
                              ? 'text-warning'
                              : 'text-muted-foreground',
                          )}
                        >
                          {groupLabel(section.bucket, t)}
                        </span>
                        <span className="font-mono text-muted-foreground tabular-nums">
                          {section.count}
                        </span>
                      </div>
                    )}

                    {(!isDoneGroup || doneExpanded) && (
                      <div role="list" className="flex flex-col gap-0.5">
                        {section.rows.map((entry) => (
                          <WorkItemRow
                            key={entry.rowKey}
                            entry={entry}
                            selected={effectiveSelectedRowKey === entry.rowKey}
                            expanded={expandedParentIds.has(entry.item.id)}
                            mutedAttention={mutedAttention}
                            onSelect={handleSelectRow}
                            onToggleExpand={handleToggleExpand}
                            rowRef={registerRowRef(entry.rowKey)}
                          />
                        ))}

                        {isDoneGroup &&
                          shouldLazyLoadDone &&
                          (doneQuery.isLoading || cancelledQuery.isLoading) && (
                            <div className="px-4 py-2 text-[12px] text-muted-foreground">
                              {t('mc.loadingChildren')}
                            </div>
                          )}

                        {isDoneGroup &&
                          shouldLazyLoadDone &&
                          (doneQuery.hasNextPage ||
                            cancelledQuery.hasNextPage) && (
                            <div className="px-3 pt-1">
                              <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                className="h-7 text-[12px]"
                                onClick={() => {
                                  if (doneQuery.hasNextPage) {
                                    void doneQuery.fetchNextPage();
                                  }
                                  if (cancelledQuery.hasNextPage) {
                                    void cancelledQuery.fetchNextPage();
                                  }
                                }}
                              >
                                {t('mc.loadMore')}
                              </Button>
                            </div>
                          )}
                      </div>
                    )}
                  </section>
                );
              })}

              {rootsQuery.hasNextPage && (
                <div className="flex justify-center pt-1">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    data-testid="mc-load-more-btn"
                    disabled={rootsQuery.isFetchingNextPage}
                    onClick={() => {
                      void rootsQuery.fetchNextPage();
                    }}
                    className="h-7 text-[12px]"
                  >
                    {t('mc.loadMore')}
                  </Button>
                </div>
              )}
            </div>
          )}
        </div>

        {/* 宽屏（>=1024px）：页内右侧分栏 w-[min(440px,45%)] */}
        {wideLayout && openDetailItemId && (
          <div
            data-testid="mc-detail-split"
            className="h-full w-[min(440px,45%)] shrink-0 border-l border-border bg-card"
          >
            <MissionControlDetailPanel
              itemId={openDetailItemId}
              onClose={handleCloseDetail}
              onSelectItem={handleSelectItemFromDetail}
              focusBlockerToken={focusBlockerToken}
              containerRef={(el) => {
                detailContainerRef.current = el;
              }}
            />
          </div>
        )}
      </div>

      {/* 窄屏（<1024px）：自动降级为右滑 Sheet 抽屉 */}
      {!wideLayout && (
        <Sheet
          open={openDetailItemId !== null}
          onOpenChange={(open) => {
            if (!open) handleCloseDetail();
          }}
        >
          <SheetContent
            side="right"
            showCloseButton={false}
            className="w-[min(calc(100vw-40px),440px)] max-w-none gap-0 p-0 sm:max-w-none"
          >
            <SheetTitle className="sr-only">Work item detail</SheetTitle>
            {openDetailItemId && (
              <MissionControlDetailPanel
                itemId={openDetailItemId}
                onClose={handleCloseDetail}
                onSelectItem={handleSelectItemFromDetail}
                focusBlockerToken={focusBlockerToken}
                containerRef={(el) => {
                  detailContainerRef.current = el;
                }}
              />
            )}
          </SheetContent>
        </Sheet>
      )}

      <CreateWorkItemDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        bots={bots}
        defaultOwnerBotId={ownerBotId}
        onSubmit={handleCreateWorkItem}
      />
    </div>
  );
}

function groupLabel(
  bucket: MissionControlBucket,
  t: (key: Parameters<ReturnType<typeof useI18n>['t']>[0]) => string,
): string {
  switch (bucket) {
    case 'needs_you':
      return t('mc.groupNeedsYou');
    case 'in_progress':
      return t('mc.groupInProgress');
    case 'waiting':
      return t('mc.groupWaiting');
    case 'done':
      return t('mc.groupDone');
  }
}
