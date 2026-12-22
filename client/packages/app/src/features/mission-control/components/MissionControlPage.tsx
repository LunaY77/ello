import { useQueryClient } from '@tanstack/react-query';
import {
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Inbox,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router';

import {
  buildMissionControlSections,
  evaluateKeyboardGuard,
  filterWorkItemTreeByBots,
  type MissionControlBucket,
  type MissionControlRowEntry,
  type MissionControlScope,
} from '../model/work-item-helpers';
import {
  invalidateWorkItemQueries,
  useExpandedChildrenQueries,
  useWorkItemInfiniteList,
  useWorkItems,
  useWorkItemSseSync,
} from '../model/work-item-queries';

import { BotMultiSelectBar } from './BotMultiSelectBar';
import { MissionControlDetailPanel } from './MissionControlDetailPanel';
import { MissionControlHeader } from './MissionControlHeader';
import { MissionControlResizeHandle } from './MissionControlResizeHandle';
import { WorkItemRow } from './WorkItemRow';

import { usePaneActive } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { paths } from '@/config/paths';
import { useBots } from '@/features/connection';
import { pureBotName } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, WorkItemView } from '@/lib/api';
import { MC_DRAWER_WIDTH, useDndPrefs, useMcDrawerWidth } from '@/store/prefs';
import { useMcUrgentJumpSeq } from '@/store/workbench';
import { cn } from '@/utils/cn';

const PAGE_SIZE = 50;
const SEARCH_DEBOUNCE_MS = 150;

export interface MissionControlPageProps {
  /** 仅用于测试/Storybook 初始展开指定详情抽屉（传 `null` 显式关闭首屏自动聚焦）。 */
  initialOpenDetailItemId?: string | null;
  /** 仅用于测试/Storybook 初始多选 Bot IDs。 */
  initialSelectedBotIds?: readonly string[];
}

/**
 * C27 · 全局 Mission Control（v3 Phase 1 · ATC 分诊台）：
 * - 单层极简顶栏（零 `+ New Item`）+ 9–15+ 常驻 Bot 零横滑多选筛选条（`B` 键唤起）；
 * - 真实父子 Work Item 协作链 2 层树 + Spotlight 轻降噪聚焦（点击父/子行永远只开 `ItemDetail`，严禁改状态）；
 * - 右侧 `w-[356px]` 同层推挤共享抽屉（100% 复用 Batch 7B 方案 A+ `ItemDetailView` + 只读 Checklist）；
 * - 清空 `Needs you` 呈现安静绿勾 `All clear` 条；空闲 Bot 0 结果提供 `[查看全部 Bots]` + `[去和 {bot} 对话 ↗]`；
 * - 跨界面联动：响应全局 `⌘⇧U` 急跳最紧急待拍板项。
 */
export function MissionControlPage({
  initialOpenDetailItemId,
  initialSelectedBotIds,
}: MissionControlPageProps = {}) {
  const { t, pick } = useI18n();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const paneActive = usePaneActive();
  const dnd = useDndPrefs();
  const mcDrawerWidth = useMcDrawerWidth();
  const mcUrgentJumpSeq = useMcUrgentJumpSeq();

  useWorkItemSseSync();

  // 进入或切回 Mission Control 时主动失效共享缓存，防止 staleTime: Infinity 下遗留外部变更前的旧态
  useEffect(() => {
    if (!paneActive) return;
    invalidateWorkItemQueries(queryClient);
  }, [paneActive, queryClient]);

  const { bots: allBotsWithPaused } = useBots({ include_paused: true });

  const splitContainerRef = useRef<HTMLDivElement>(null);
  const [splitWidth, setSplitWidth] = useState(0);
  const [drawerResizing, setDrawerResizing] = useState(false);

  useEffect(() => {
    const el = splitContainerRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width === 0 || rect.height === 0) return;
      setSplitWidth(Math.floor(rect.width));
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);

  // Filter & scope state
  const [searchText, setSearchText] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [selectedBotIds, setSelectedBotIds] = useState<string[]>(() =>
    initialSelectedBotIds ? [...initialSelectedBotIds] : [],
  );
  const [scope, setScope] = useState<MissionControlScope>('active');
  const [botPickerOpen, setBotPickerOpen] = useState(false);

  // Tree expansion state
  const [expandedParentIds, setExpandedParentIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [doneExpanded, setDoneExpanded] = useState(false);

  // Focus & drawer state
  const [selectedRowKey, setSelectedRowKey] = useState<string | null>(
    initialOpenDetailItemId ? `item:${initialOpenDetailItemId}` : null,
  );
  const [openDetailItemId, setOpenDetailItemId] = useState<string | null>(
    initialOpenDetailItemId ?? null,
  );
  const autoOpenedInitialRef = useRef(initialOpenDetailItemId !== undefined);
  const lastHandledUrgentSeqRef = useRef(mcUrgentJumpSeq);

  const searchInputRef = useRef<HTMLInputElement>(null);
  const botPickerSearchRef = useRef<HTMLInputElement>(null);
  const detailContainerRef = useRef<HTMLElement | null>(null);
  const rowElementsRef = useRef<Map<string, HTMLElement>>(new Map());

  // 150ms debounced search
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(searchText.trim());
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      window.clearTimeout(timer);
    };
  }, [searchText]);

  const isSearchMode = debouncedQuery.length > 0;

  // Root list query (keyset cursor pagination, limit 50, 100% TanStack Query)
  const rootQuery = useWorkItemInfiniteList({
    root_only: isSearchMode ? undefined : true,
    q: debouncedQuery || undefined,
    limit: PAGE_SIZE,
  });

  // Depth-2 needs_you children query so unexpanded parents never hide urgent children
  const needsYouItemsQuery = useWorkItems(
    {
      status: 'needs_you',
      limit: 100,
    },
    !isSearchMode,
  );

  // Done / Cancelled lazy root items when scope === 'all'
  const doneQuery = useWorkItems(
    {
      status: 'done',
      root_only: true,
      limit: PAGE_SIZE,
    },
    scope === 'all' && !isSearchMode,
  );
  const cancelledQuery = useWorkItems(
    {
      status: 'cancelled',
      root_only: true,
      limit: PAGE_SIZE,
    },
    scope === 'all' && !isSearchMode,
  );

  // 合并首页根列表与全量 needs_you 根项，确保第 2+ 页的根级待拍板项绝不被分页截断漏报
  const allRootItems = useMemo(() => {
    if (isSearchMode) return rootQuery.items;
    const seen = new Set(rootQuery.items.map((it) => it.id));
    const extraUrgentRoots = needsYouItemsQuery.items.filter(
      (it) => !it.parent_item_id && !seen.has(it.id),
    );
    return extraUrgentRoots.length > 0
      ? [...extraUrgentRoots, ...rootQuery.items]
      : rootQuery.items;
  }, [isSearchMode, needsYouItemsQuery.items, rootQuery.items]);

  const doneRootItems = useMemo(() => {
    const merged: WorkItemView[] = [];
    const seen = new Set<string>();
    for (const item of [...doneQuery.items, ...cancelledQuery.items]) {
      if (seen.has(item.id)) continue;
      seen.add(item.id);
      merged.push(item);
    }
    return merged;
  }, [doneQuery.items, cancelledQuery.items]);

  // 合并需要加载直接子项的父节点（含带子项的根项与用户主动展开的父项），全部交由 TanStack Query 管理与同步刷新
  const childrenQueryParentIds = useMemo(() => {
    const ids = new Set<string>();
    for (const item of allRootItems) {
      if (item.progress.total > 0) {
        ids.add(item.id);
      }
    }
    for (const id of expandedParentIds) {
      ids.add(id);
    }
    return Array.from(ids).sort();
  }, [allRootItems, expandedParentIds]);

  const childrenQueries = useExpandedChildrenQueries(childrenQueryParentIds);
  const childrenCacheKey = childrenQueries
    .map((q) => String(q.dataUpdatedAt))
    .join('|');

  const childrenByParent = useMemo<Record<string, WorkItemView[]>>(() => {
    const map: Record<string, WorkItemView[]> = {};
    childrenQueryParentIds.forEach((parentId, idx) => {
      const items = childrenQueries[idx]?.data?.items;
      if (items) {
        map[parentId] = items;
      }
    });
    return map;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [childrenCacheKey, childrenQueryParentIds]);

  // Auto-expand parent rows that contain needs_you children
  useEffect(() => {
    const parentsNeedingExpand = allRootItems.filter(
      (item) => item.progress.needs_you > 0,
    );
    if (parentsNeedingExpand.length === 0) return;

    setExpandedParentIds((prev) => {
      let changed = false;
      const next = new Set(prev);
      for (const item of parentsNeedingExpand) {
        if (!next.has(item.id)) {
          next.add(item.id);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [allRootItems]);

  const selectedBotSet = useMemo(
    () => new Set(selectedBotIds),
    [selectedBotIds],
  );

  // Union match roots + delegated children for multi-select Bot filter
  const { matchedRoots, autoExpandParentIds } = useMemo(
    () =>
      filterWorkItemTreeByBots(allRootItems, childrenByParent, selectedBotSet),
    [allRootItems, childrenByParent, selectedBotSet],
  );

  const effectiveExpandedParentIds = useMemo(() => {
    if (autoExpandParentIds.size === 0) return expandedParentIds;
    const merged = new Set(expandedParentIds);
    for (const id of autoExpandParentIds) {
      merged.add(id);
    }
    return merged;
  }, [autoExpandParentIds, expandedParentIds]);

  const filteredDoneRoots = useMemo(() => {
    if (selectedBotSet.size === 0) return doneRootItems;
    return filterWorkItemTreeByBots(
      doneRootItems,
      childrenByParent,
      selectedBotSet,
    ).matchedRoots;
  }, [childrenByParent, doneRootItems, selectedBotSet]);

  const filteredNeedsYouChildren = useMemo(() => {
    const children = needsYouItemsQuery.items.filter((it) =>
      Boolean(it.parent_item_id),
    );
    if (selectedBotSet.size === 0) return children;
    return children.filter(
      (child) =>
        selectedBotSet.has(child.owner_bot_id) ||
        Boolean(child.origin_bot_id && selectedBotSet.has(child.origin_bot_id)),
    );
  }, [needsYouItemsQuery.items, selectedBotSet]);

  const parentTitleById = useMemo(() => {
    const map: Record<string, string> = {};
    for (const item of [...allRootItems, ...doneRootItems]) {
      map[item.id] = item.title;
    }
    for (const list of Object.values(childrenByParent)) {
      for (const child of list) {
        map[child.id] = child.title;
      }
    }
    return map;
  }, [allRootItems, childrenByParent, doneRootItems]);

  const allLoadedItems = useMemo(() => {
    const map = new Map<string, WorkItemView>();
    for (const item of [...allRootItems, ...doneRootItems]) {
      map.set(item.id, item);
    }
    for (const list of Object.values(childrenByParent)) {
      for (const child of list) {
        map.set(child.id, child);
      }
    }
    for (const item of needsYouItemsQuery.items) {
      map.set(item.id, item);
    }
    return Array.from(map.values());
  }, [allRootItems, childrenByParent, doneRootItems, needsYouItemsQuery.items]);

  // 保留全部未暂停常驻 Bot，同时纳入拥有非终态活跃工作项（或当前被选中）的已暂停 Bot，防止其待拍板项无法按 Bot 筛选
  const bots = useMemo(() => {
    const botsWithActiveItems = new Set<string>();
    for (const item of allLoadedItems) {
      if (item.status !== 'done' && item.status !== 'cancelled') {
        botsWithActiveItems.add(item.owner_bot_id);
        if (item.origin_bot_id) {
          botsWithActiveItems.add(item.origin_bot_id);
        }
      }
    }
    return allBotsWithPaused.filter((bot) => {
      const isPaused = bot.paused || !bot.enabled;
      if (!isPaused) return true;
      return botsWithActiveItems.has(bot.id) || selectedBotSet.has(bot.id);
    });
  }, [allBotsWithPaused, allLoadedItems, selectedBotSet]);

  const botsById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of allBotsWithPaused) {
      map.set(bot.id, bot);
    }
    return map;
  }, [allBotsWithPaused]);

  const itemLookup = useMemo(() => {
    const map = new Map<string, WorkItemView>();
    for (const item of allLoadedItems) {
      map.set(item.id, item);
    }
    return map;
  }, [allLoadedItems]);

  const { sections, visibleRows, activeRootCount } = useMemo(
    () =>
      buildMissionControlSections({
        rootItems: matchedRoots,
        expandedParentIds: effectiveExpandedParentIds,
        childrenByParent,
        doneExpanded: scope === 'all' ? true : doneExpanded,
        doneRootItems: filteredDoneRoots,
        scope,
        isSearchMode,
        needsYouChildren: filteredNeedsYouChildren,
        parentTitleById,
      }),
    [
      matchedRoots,
      effectiveExpandedParentIds,
      childrenByParent,
      scope,
      doneExpanded,
      filteredDoneRoots,
      isSearchMode,
      filteredNeedsYouChildren,
      parentTitleById,
    ],
  );

  // First-enter auto-focus: if Needs you exists, focus the first actionable Needs you item & open drawer
  useEffect(() => {
    if (autoOpenedInitialRef.current) return;
    if (rootQuery.isLoading) return;
    const needsYouSection = sections.find((s) => s.bucket === 'needs_you');
    const firstNeedsYou = needsYouSection?.rows[0];
    if (firstNeedsYou) {
      autoOpenedInitialRef.current = true;
      setSelectedRowKey(firstNeedsYou.rowKey);
      setOpenDetailItemId(firstNeedsYou.item.id);
    } else if (visibleRows.length > 0) {
      autoOpenedInitialRef.current = true;
    }
  }, [rootQuery.isLoading, sections, visibleRows.length]);

  // Global ⌘⇧U urgent jump handler
  useEffect(() => {
    if (mcUrgentJumpSeq === lastHandledUrgentSeqRef.current) return;
    if (rootQuery.isLoading) return;
    lastHandledUrgentSeqRef.current = mcUrgentJumpSeq;

    setSelectedBotIds([]);
    setSearchText('');
    setDebouncedQuery('');
    setScope('active');
    setBotPickerOpen(false);

    // Find most urgent actionable Needs you item across all loaded items
    const urgent = allLoadedItems.find(
      (it) =>
        it.status !== 'done' &&
        it.status !== 'cancelled' &&
        (it.status === 'needs_you' || it.pending_inbox_count > 0),
    );
    if (urgent) {
      setOpenDetailItemId(urgent.id);
      setSelectedRowKey(
        urgent.parent_item_id ? `projected:${urgent.id}` : `item:${urgent.id}`,
      );
    }
  }, [allLoadedItems, mcUrgentJumpSeq, rootQuery.isLoading]);

  const effectiveSelectedRowKey = useMemo(() => {
    if (
      selectedRowKey &&
      visibleRows.some((r) => r.rowKey === selectedRowKey)
    ) {
      return selectedRowKey;
    }
    if (openDetailItemId) {
      const matched = visibleRows.find((r) => r.item.id === openDetailItemId);
      if (matched) return matched.rowKey;
    }
    return selectedRowKey;
  }, [openDetailItemId, selectedRowKey, visibleRows]);

  const selectedIndex = useMemo(() => {
    if (!effectiveSelectedRowKey) return -1;
    return visibleRows.findIndex((r) => r.rowKey === effectiveSelectedRowKey);
  }, [effectiveSelectedRowKey, visibleRows]);

  const handleToggleBot = useCallback((botId: string) => {
    setSelectedBotIds((prev) =>
      prev.includes(botId)
        ? prev.filter((id) => id !== botId)
        : [...prev, botId],
    );
  }, []);

  const handleClearBots = useCallback(() => {
    setSelectedBotIds([]);
  }, []);

  const handleToggleExpand = useCallback((parentId: string) => {
    setExpandedParentIds((prev) => {
      const next = new Set(prev);
      if (next.has(parentId)) {
        next.delete(parentId);
      } else {
        next.add(parentId);
      }
      return next;
    });
  }, []);

  // Clicking ANY parent or delegated child row ONLY Spotlight-focuses & opens its ItemDetail (NEVER mutates status!)
  const handleSelectRow = useCallback((entry: MissionControlRowEntry) => {
    setSelectedRowKey(entry.rowKey);
    setOpenDetailItemId(entry.item.id);
  }, []);

  const handleCloseDetail = useCallback(() => {
    const keyToRestore = effectiveSelectedRowKey;
    setOpenDetailItemId(null);
    window.requestAnimationFrame(() => {
      if (keyToRestore) {
        rowElementsRef.current.get(keyToRestore)?.focus();
      }
    });
  }, [effectiveSelectedRowKey]);

  const handleSelectItemFromDetail = useCallback(
    (id: string) => {
      setOpenDetailItemId(id);
      const matched = visibleRows.find((r) => r.item.id === id);
      setSelectedRowKey(matched ? matched.rowKey : `item:${id}`);
    },
    [visibleRows],
  );

  const handleStepRow = useCallback(
    (delta: -1 | 1) => {
      if (visibleRows.length === 0) return;
      const baseIdx = selectedIndex < 0 ? 0 : selectedIndex;
      const nextIdx = Math.max(
        0,
        Math.min(visibleRows.length - 1, baseIdx + delta),
      );
      const target = visibleRows[nextIdx];
      if (!target) return;
      setSelectedRowKey(target.rowKey);
      if (openDetailItemId !== null) {
        setOpenDetailItemId(target.item.id);
      }
      const el = rowElementsRef.current.get(target.rowKey);
      el?.scrollIntoView({ block: 'nearest' });
    },
    [openDetailItemId, selectedIndex, visibleRows],
  );

  const loadingMoreRoots = rootQuery.isFetchingNextPage;

  const handleLoadMoreRoots = useCallback(async () => {
    if (!rootQuery.hasMore || rootQuery.isFetchingNextPage) return;
    await rootQuery.fetchNextPage();
  }, [rootQuery]);

  // 5-Layer Guarded Keyboard Triage (`B`, `j`/`k`/`ArrowDown`/`ArrowUp`, `Enter`, `/`, `Esc` — strictly NO `C` or `e`!)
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
        } else {
          handleCloseDetail();
        }
        return;
      }

      if (event.key === 'Escape') {
        if (botPickerOpen) {
          event.preventDefault();
          setBotPickerOpen(false);
          return;
        }
        if (openDetailItemId !== null) {
          event.preventDefault();
          handleCloseDetail();
        }
        return;
      }

      if (event.key === 'b' || event.key === 'B') {
        event.preventDefault();
        setBotPickerOpen((prev) => !prev);
        return;
      }

      if (event.key === '/') {
        event.preventDefault();
        searchInputRef.current?.focus();
        return;
      }

      if (event.key === 'j' || event.key === 'ArrowDown') {
        if (visibleRows.length === 0) return;
        event.preventDefault();
        const nextIdx =
          selectedIndex < 0
            ? 0
            : Math.min(visibleRows.length - 1, selectedIndex + 1);
        const target = visibleRows[nextIdx];
        if (!target) return;
        setSelectedRowKey(target.rowKey);
        if (openDetailItemId !== null) {
          setOpenDetailItemId(target.item.id);
        }
        const el = rowElementsRef.current.get(target.rowKey);
        el?.scrollIntoView({ block: 'nearest' });
        el?.focus();
        return;
      }

      if (event.key === 'k' || event.key === 'ArrowUp') {
        if (visibleRows.length === 0) return;
        event.preventDefault();
        const nextIdx = selectedIndex <= 0 ? 0 : Math.max(0, selectedIndex - 1);
        const target = visibleRows[nextIdx];
        if (!target) return;
        setSelectedRowKey(target.rowKey);
        if (openDetailItemId !== null) {
          setOpenDetailItemId(target.item.id);
        }
        const el = rowElementsRef.current.get(target.rowKey);
        el?.scrollIntoView({ block: 'nearest' });
        el?.focus();
        return;
      }

      if (event.key === 'Enter') {
        const target =
          selectedIndex >= 0 ? visibleRows[selectedIndex] : visibleRows[0];
        if (!target) return;
        event.preventDefault();
        setSelectedRowKey(target.rowKey);
        setOpenDetailItemId(target.item.id);
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [
    botPickerOpen,
    handleCloseDetail,
    openDetailItemId,
    paneActive,
    selectedIndex,
    visibleRows,
  ]);

  const dndSuppressed = dnd.enabled && !dnd.allowP0Bypass;
  const hasMoreRoots = rootQuery.hasMore;
  const isInitialLoading =
    rootQuery.isLoading &&
    allRootItems.length === 0 &&
    !rootQuery.isPlaceholderData;

  const totalVisibleItems = sections.reduce((acc, s) => acc + s.rows.length, 0);
  const needsYouCount =
    sections.find((s) => s.bucket === 'needs_you')?.rows.length ?? 0;

  const activeRunningBotCount = useMemo(() => {
    const activeBotIds = new Set<string>();
    for (const item of allLoadedItems) {
      if (item.status === 'in_progress' || item.status === 'waiting') {
        activeBotIds.add(item.owner_bot_id);
      }
    }
    return activeBotIds.size;
  }, [allLoadedItems]);

  const showInboxZeroStrip =
    !isInitialLoading &&
    needsYouCount === 0 &&
    totalVisibleItems > 0 &&
    !isSearchMode;

  const singleSelectedBot = useMemo(() => {
    if (selectedBotIds.length !== 1) return null;
    const id = selectedBotIds[0];
    return bots.find((b) => b.id === id) ?? null;
  }, [bots, selectedBotIds]);

  const bucketLabel = (bucket: MissionControlBucket): string => {
    switch (bucket) {
      case 'needs_you':
        return t('mc.groupNeedsYou');
      case 'in_progress':
        return t('mc.groupInProgress');
      case 'waiting':
        return t('mc.groupWaiting');
      case 'planned':
        return t('mc.groupPlanned');
      case 'done':
        return t('mc.groupDone');
    }
  };

  // Owner 覆盖裁决 ①：关闭抽屉期间保留最后渲染的详情内容直到 500ms 宽滑结束（或 prefers-reduced-motion 下即时卸载），避免空盒白屏滑出
  const [renderedDetailItemId, setRenderedDetailItemId] = useState<
    string | null
  >(openDetailItemId);

  useEffect(() => {
    if (openDetailItemId !== null) {
      setRenderedDetailItemId(openDetailItemId);
      return;
    }
    if (renderedDetailItemId === null) return;
    const reduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reduced) {
      setRenderedDetailItemId(null);
      return;
    }
    const timer = window.setTimeout(() => {
      setRenderedDetailItemId(null);
    }, 520);
    return () => {
      window.clearTimeout(timer);
    };
  }, [openDetailItemId, renderedDetailItemId]);

  const effectiveRenderedDetailItemId =
    openDetailItemId ?? renderedDetailItemId;

  const openDetailCachedItem = effectiveRenderedDetailItemId
    ? (itemLookup.get(effectiveRenderedDetailItemId) ?? null)
    : null;

  const openDetailParentItem = useMemo(() => {
    if (!openDetailCachedItem?.parent_item_id) return null;
    const pId = openDetailCachedItem.parent_item_id;
    const parentObj = itemLookup.get(pId);
    const title =
      parentObj?.title ??
      openDetailCachedItem.parent_title ??
      parentTitleById[pId] ??
      pId;
    return {
      id: pId,
      title,
      status: parentObj?.status,
    };
  }, [itemLookup, openDetailCachedItem, parentTitleById]);

  const drawerOpen = openDetailItemId !== null;
  const hasSpotlightFocus = drawerOpen && effectiveSelectedRowKey !== null;
  const maxDrawerWidth =
    splitWidth > 0
      ? Math.max(
          MC_DRAWER_WIDTH.min,
          Math.min(MC_DRAWER_WIDTH.max, splitWidth - 280),
        )
      : MC_DRAWER_WIDTH.max;
  const effectiveDrawerWidth = Math.min(
    maxDrawerWidth,
    Math.max(MC_DRAWER_WIDTH.min, mcDrawerWidth),
  );

  return (
    <div
      data-testid="mission-control-page"
      className="flex h-full min-h-0 flex-1 flex-col bg-background"
    >
      {/* Single-layer top chrome via Batch 2 PageHeader slot */}
      <MissionControlHeader
        activeCount={activeRootCount}
        searchText={searchText}
        onSearchChange={setSearchText}
        scope={scope}
        onScopeChange={setScope}
        searchInputRef={searchInputRef}
      />

      {/* Main split: Left ATC triage list + Same-layer resizable push drawer */}
      <div
        ref={splitContainerRef}
        className="flex min-h-0 min-w-0 flex-1 overflow-hidden"
      >
        {/* Left main column */}
        <div
          data-slot="mc-list-column"
          className="@container/mc-list flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
        >
          {/* 9+ Bot Multi-Select Zero-H-Scroll Bar */}
          <BotMultiSelectBar
            bots={bots}
            allItems={allLoadedItems}
            selectedBotIds={selectedBotIds}
            onToggleBot={handleToggleBot}
            onClearBots={handleClearBots}
            pickerOpen={botPickerOpen}
            onPickerOpenChange={setBotPickerOpen}
            pickerSearchInputRef={botPickerSearchRef}
          />

          {/* Inbox Zero Quiet Completion Strip */}
          {showInboxZeroStrip && (
            <div
              data-testid="mc-inbox-zero-strip"
              className="mx-3 mt-2.5 flex items-center gap-2 rounded-[9px] border border-border bg-card px-3 py-2 text-[12.5px] text-foreground"
            >
              <CheckCircle2
                aria-hidden="true"
                className="size-4 shrink-0 text-success"
              />
              <span className="min-w-0 flex-1 truncate">
                <strong className="font-semibold">All clear</strong>
                {' · '}
                {pick({
                  zh: `待拍板事项已清空，${String(activeRunningBotCount)} 个 Bot 正在后台稳态推进`,
                  en: `Inbox cleared · ${String(activeRunningBotCount)} bots running steadily in background`,
                })}
              </span>
            </div>
          )}

          {/* Main scrollable list */}
          <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain py-2">
            {isInitialLoading ? (
              <div className="flex flex-col gap-2 px-4 py-3">
                <Skeleton className="h-9 w-full rounded-[8px]" />
                <Skeleton className="h-9 w-full rounded-[8px]" />
                <Skeleton className="h-9 w-4/5 rounded-[8px]" />
              </div>
            ) : rootQuery.isError ? (
              <div className="flex h-full flex-col items-center justify-center gap-3 px-6 py-12 text-center">
                <p className="text-[13px] text-muted-foreground">
                  {pick({
                    zh: '加载工作项失败，请重试',
                    en: 'Failed to load work items',
                  })}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    invalidateWorkItemQueries(queryClient);
                  }}
                >
                  {pick({ zh: '重试', en: 'Retry' })}
                </Button>
              </div>
            ) : totalVisibleItems === 0 ? (
              <div
                data-testid="mc-empty-state"
                className="flex h-full flex-col items-center justify-center gap-3 px-6 py-16 text-center"
              >
                <Inbox
                  aria-hidden="true"
                  className="size-8 text-muted-foreground/60"
                  strokeWidth={1.5}
                />
                {singleSelectedBot ? (
                  <>
                    <p className="text-[13px] text-muted-foreground">
                      {pick({
                        zh: `${pureBotName(singleSelectedBot.name)} 当前无活跃工作项`,
                        en: `${pureBotName(singleSelectedBot.name)} has no active work items`,
                      })}
                    </p>
                    <div className="flex items-center gap-2">
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={handleClearBots}
                      >
                        {pick({ zh: '查看全部 Bots', en: 'View all bots' })}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        data-testid="mc-empty-chat-bot-btn"
                        onClick={() => {
                          void navigate(
                            paths.bot.getHref(singleSelectedBot.id),
                          );
                        }}
                      >
                        <span>
                          {pick({
                            zh: `去和 ${pureBotName(singleSelectedBot.name)} 对话`,
                            en: `Chat with ${pureBotName(singleSelectedBot.name)}`,
                          })}
                        </span>
                        <ArrowUpRight aria-hidden="true" className="size-3.5" />
                      </Button>
                    </div>
                  </>
                ) : selectedBotIds.length > 0 || isSearchMode ? (
                  <>
                    <p className="text-[13px] text-muted-foreground">
                      {t('mc.emptyFilteredTitle')}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => {
                        setSearchText('');
                        setDebouncedQuery('');
                        setSelectedBotIds([]);
                      }}
                    >
                      {pick({ zh: '查看全部 Bots', en: 'Reset filters' })}
                    </Button>
                  </>
                ) : (
                  <p className="text-[13px] text-muted-foreground">
                    {t('mc.emptyTitle')}
                  </p>
                )}
              </div>
            ) : (
              <div
                data-mc-list="true"
                aria-label={t('mc.title')}
                className="flex flex-col pb-6"
              >
                {sections.map((section) => {
                  const isDoneBucket = section.bucket === 'done';
                  if (section.rows.length === 0) {
                    return null;
                  }

                  const isNeedsYou = section.bucket === 'needs_you';
                  const showSectionRows =
                    !isDoneBucket || scope === 'all' || doneExpanded;

                  return (
                    <div
                      key={section.bucket}
                      role="presentation"
                      data-slot="mc-group"
                      data-bucket={section.bucket}
                      className="flex flex-col"
                    >
                      <div className="flex items-center justify-between px-4 pt-3 pb-1.5">
                        {isDoneBucket ? (
                          <button
                            type="button"
                            data-testid="mc-done-group-toggle"
                            aria-expanded={showSectionRows}
                            onClick={() => {
                              setDoneExpanded((prev) => !prev);
                            }}
                            className="inline-flex items-center gap-1.5 text-[11.5px] font-medium text-muted-foreground transition-colors hover:text-foreground"
                          >
                            {showSectionRows ? (
                              <ChevronDown
                                aria-hidden="true"
                                className="size-3.5"
                              />
                            ) : (
                              <ChevronRight
                                aria-hidden="true"
                                className="size-3.5"
                              />
                            )}
                            <span>{bucketLabel(section.bucket)}</span>
                            <span className="font-mono text-[11px] tabular-nums">
                              {section.count}
                            </span>
                          </button>
                        ) : (
                          <div className="flex items-center gap-2 text-[11.5px] font-medium text-muted-foreground">
                            {isNeedsYou && (
                              <span
                                aria-hidden="true"
                                data-slot="mc-needs-you-dot"
                                className={cn(
                                  'size-1.5 rounded-full',
                                  dndSuppressed
                                    ? 'bg-muted-foreground/50'
                                    : 'bg-warning-dot',
                                )}
                              />
                            )}
                            <span
                              className={cn(
                                isNeedsYou && !dndSuppressed
                                  ? 'text-foreground'
                                  : 'text-muted-foreground',
                              )}
                            >
                              {bucketLabel(section.bucket)}
                            </span>
                            <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                              {section.count}
                            </span>
                          </div>
                        )}
                      </div>

                      {showSectionRows && (
                        <div
                          role="presentation"
                          className="flex flex-col gap-0.5"
                        >
                          {section.rows.map((entry) => (
                            <WorkItemRow
                              key={entry.rowKey}
                              entry={entry}
                              ownerBot={botsById.get(entry.item.owner_bot_id)}
                              isSelected={
                                effectiveSelectedRowKey === entry.rowKey
                              }
                              hasSpotlightFocus={hasSpotlightFocus}
                              isExpanded={effectiveExpandedParentIds.has(
                                entry.item.id,
                              )}
                              hasChildren={
                                entry.variant === 'parent' &&
                                (entry.item.progress.total > 0 ||
                                  (childrenByParent[entry.item.id]?.length ??
                                    0) > 0)
                              }
                              onToggleExpand={handleToggleExpand}
                              onSelect={handleSelectRow}
                              rowRef={(el) => {
                                if (el) {
                                  rowElementsRef.current.set(entry.rowKey, el);
                                } else {
                                  rowElementsRef.current.delete(entry.rowKey);
                                }
                              }}
                            />
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })}

                {/* Keyset pagination load-more trigger */}
                {hasMoreRoots && (
                  <div className="flex justify-center pt-3">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      data-testid="mc-load-more-btn"
                      loading={loadingMoreRoots}
                      onClick={() => {
                        void handleLoadMoreRoots();
                      }}
                    >
                      {t('mc.loadMore')}
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        </div>

        {/* Resizable split handle + same-layer push right drawer (300px–680px, default 380px) */}
        {drawerOpen ? (
          <MissionControlResizeHandle
            effectiveWidth={effectiveDrawerWidth}
            minWidth={MC_DRAWER_WIDTH.min}
            maxWidth={maxDrawerWidth}
            onDraggingChange={setDrawerResizing}
          />
        ) : null}
        {/* Owner 覆盖裁决 ①：推挤抽屉展开/收起保留 500ms ease-in-out 从容过渡 + 内部定宽防文字重排壳；拖拽调宽严格 0ms */}
        <aside
          aria-label={t('mc.detailTitle')}
          aria-hidden={!drawerOpen}
          inert={!drawerOpen}
          data-testid="mc-drawer-shell"
          data-open={drawerOpen ? 'true' : 'false'}
          onTransitionEnd={(event) => {
            if (
              !drawerOpen &&
              event.target === event.currentTarget &&
              event.propertyName === 'width'
            ) {
              setRenderedDetailItemId(null);
            }
          }}
          style={{
            width: drawerOpen ? `${String(effectiveDrawerWidth)}px` : '0px',
          }}
          className={cn(
            'shrink-0 overflow-hidden bg-card',
            drawerResizing
              ? 'transition-none'
              : 'transition-[width] duration-500 ease-[var(--ease-drawer-smooth)]',
            !drawerOpen && 'pointer-events-none',
          )}
        >
          <div
            data-slot="mc-drawer-fixed-inner"
            className="h-full shrink-0"
            style={{ width: `${String(effectiveDrawerWidth)}px` }}
          >
            {effectiveRenderedDetailItemId ? (
              <MissionControlDetailPanel
                itemId={effectiveRenderedDetailItemId}
                cachedItem={openDetailCachedItem}
                parentItem={openDetailParentItem}
                canStepPrev={selectedIndex > 0}
                canStepNext={
                  selectedIndex >= 0 && selectedIndex < visibleRows.length - 1
                }
                stepIndex={selectedIndex >= 0 ? selectedIndex + 1 : 1}
                stepTotal={Math.max(1, visibleRows.length)}
                onStepPrev={() => {
                  handleStepRow(-1);
                }}
                onStepNext={() => {
                  handleStepRow(1);
                }}
                onClose={handleCloseDetail}
                onSelectItem={handleSelectItemFromDetail}
                containerRef={(el) => {
                  detailContainerRef.current = el;
                }}
              />
            ) : null}
          </div>
        </aside>
      </div>
    </div>
  );
}
