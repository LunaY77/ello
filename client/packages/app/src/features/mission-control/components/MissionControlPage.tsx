import {
  AlertCircle,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Inbox,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from 'react';

import {
  buildMissionControlSections,
  filterWorkItemTreeByBots,
  isTerminalWorkItemStatus,
  type MissionControlBucket,
  type MissionControlRowEntry,
  type MissionControlScope,
} from '../model/work-item-helpers';

import {
  buildMissionControlDeckQueue,
  collectScopedDeckItems,
  collectSearchMatchedItems,
  evaluateMissionControlKeyboardGuard,
  filterBotsForMissionControl,
  findMostUrgentNeedsYouTarget,
  getMissionControlDeckDisplayProgress,
  getOwnChildren,
  hasVisibleForegroundOverlay,
  isInteractiveControlTarget,
  resolveDeckItemForWorkItem,
  resolveRestoreRowKey,
} from './mission-control-helpers';
import type {
  MissionControlBot,
  MissionControlItem,
  MissionControlPageProps,
} from './mission-control-types';
import { MissionControlFilterBar } from './MissionControlFilterBar';
import { MissionControlRow } from './MissionControlRow';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  DeckDialog,
  formatSelectedOptionLabels,
  getNextDeckItemId,
  isDeckOpenable,
  stripLeadingAtPrefix,
  type DeckBotRef,
  type DeckItem,
  type DeckQueueState,
  type DeckSourceAnchor,
  type DecisionSubmitPayload,
} from '@/features/approvals';
import { pureBotName } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const SEARCH_DEBOUNCE_MS = 150;
const EMPTY_CHILDREN: Readonly<Record<string, readonly MissionControlItem[]>> =
  {};
const EMPTY_ITEMS: readonly MissionControlItem[] = [];

const NEUTRAL_FLOOR_STYLE: CSSProperties = {
  '--bot-chroma': '0',
} as CSSProperties;

/**
 * 全局任务页 `MissionControlPage`（居中宽列表 + 全局唯一「一叠 Deck」联动）：
 * - 中性 `--floor`（`--bot-chroma: 0`）+ 居中 `max-w-[1000px]` 分组 `--paper` 卡片列表，彻底无右侧推挤抽屉与拖拽把手；
 * - 单层主筛选栏（零 `+ New Item`）+ 按需活态 Bot 快捷信号条（零 idle、零横滑）；
 * - 完整保留 `等你处理 -> 进行中 -> 等待中 -> 已规划 -> 折叠已完成` 分组顺序、depth 2/3 `needs_you` 跨层置顶投影、
 *   1px L 形树状导轨（0px 共轴、末子项无悬尾）及「头像只表归属」铁律；
 * - 生产路由通过 `onOpenDeckItem` 统一路由至 `Root.tsx` 全局唯一 `LiveDeckOverlay`，
 *   独立预览/测试省略 `onOpenDeckItem` 时原地挂载 `DeckDialog`；开启期间后台列表置 `inert` 防穿透，
 *   关闭后精准将 `selectedRowKey` 与键盘焦点恢复到一叠最后停留的工作项对应行。
 */
export function MissionControlPage({
  items,
  childrenByParent = EMPTY_CHILDREN,
  needsYouChildren = EMPTY_ITEMS,
  doneRootItems = EMPTY_ITEMS,
  bots: allBots,
  deckItemsById,
  onOpenDeckItem,
  externalDeckOpen,
  externalDeckCloseSeq = 0,
  externalLastClosedDeckItemId = null,
  onScopeChange: onScopeChangeProp,
  onDebouncedQueryChange,
  onExpandedParentIdsChange,
  loading = false,
  error = null,
  onRetry,
  hasMore = false,
  loadingMore = false,
  onLoadMore,
  paneActive = true,
  dndSuppressed = false,
  initialSelectedBotIds,
  initialSearchText = '',
  initialScope = 'active',
  initialExpandedParentIds,
  initialDoneExpanded = false,
  initialBotPickerOpen = false,
  initialOpenDeckItemId = null,
  urgentJumpSeq = 0,
  consumedUrgentJumpSeq,
  onConsumeUrgentJump,
  urgentJumpLoading = false,
  deckPresentation = 'modal',
  deckAutoFocusOnOpen = true,
  headingLevel = 'h1',
  ariaLabel,
  onChatWithBot,
  onDecisionSubmit,
  onFollowUpSubmit,
  onOverflowAction,
  onJumpToSource,
  className,
}: MissionControlPageProps) {
  const { locale, pick } = useI18n();

  // ---- 筛选与展开状态 ----
  const [searchText, setSearchText] = useState(initialSearchText);
  const [debouncedQuery, setDebouncedQuery] = useState(
    initialSearchText.trim(),
  );
  const [selectedBotIds, setSelectedBotIds] = useState<string[]>(() =>
    initialSelectedBotIds ? [...initialSelectedBotIds] : [],
  );
  const [scope, setScope] = useState<MissionControlScope>(initialScope);
  const [botPickerOpen, setBotPickerOpen] = useState(initialBotPickerOpen);
  const [doneExpanded, setDoneExpanded] = useState(initialDoneExpanded);

  const [expandedParentIds, setExpandedParentIds] = useState<Set<string>>(
    () => {
      const set = new Set(initialExpandedParentIds ?? []);
      for (const item of items) {
        if (item.progress.needs_you > 0) {
          set.add(item.id);
        }
      }
      return set;
    },
  );

  // 150ms 防抖搜索（初始一致时不启动定时器，杜绝测试异步副作用）
  useEffect(() => {
    const trimmed = searchText.trim();
    if (trimmed === debouncedQuery) return;
    const timer = window.setTimeout(() => {
      setDebouncedQuery(trimmed);
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      window.clearTimeout(timer);
    };
  }, [debouncedQuery, searchText]);

  useEffect(() => {
    onDebouncedQueryChange?.(debouncedQuery);
  }, [debouncedQuery, onDebouncedQueryChange]);

  useEffect(() => {
    onScopeChangeProp?.(scope);
  }, [onScopeChangeProp, scope]);

  // 服务端后续加载出含 needs_you 子项的父节点时自动展开
  useEffect(() => {
    const needing = items.filter((item) => item.progress.needs_you > 0);
    if (needing.length === 0) return;
    setExpandedParentIds((prev) => {
      let changed = false;
      const next = new Set(prev);
      for (const item of needing) {
        if (!next.has(item.id)) {
          next.add(item.id);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [items]);

  const isSearchMode = debouncedQuery.length > 0;
  const selectedBotSet = useMemo(
    () => new Set(selectedBotIds),
    [selectedBotIds],
  );

  const botsById = useMemo(() => {
    const map = new Map<string, MissionControlBot>();
    for (const bot of allBots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [allBots]);

  // 汇总全部已加载工作项（用于活态统计、Bot 可见性与全局急跳）
  const allLoadedItems = useMemo(() => {
    const map = new Map<string, MissionControlItem>();
    for (const item of items) map.set(item.id, item);
    for (const item of doneRootItems) {
      if (!map.has(item.id)) map.set(item.id, item);
    }
    for (const list of Object.values(childrenByParent)) {
      for (const child of list) {
        if (!map.has(child.id)) map.set(child.id, child);
      }
    }
    for (const child of needsYouChildren) {
      if (!map.has(child.id)) map.set(child.id, child);
    }
    return Array.from(map.values());
  }, [childrenByParent, doneRootItems, items, needsYouChildren]);

  const visibleBots = useMemo(
    () => filterBotsForMissionControl(allBots, allLoadedItems, selectedBotSet),
    [allBots, allLoadedItems, selectedBotSet],
  );

  // 使用无原型对象存储动态 ID 索引，避免传入 `constructor` / `hasOwnProperty` / `__proto__` 触发原型链碰撞
  const mutableChildrenByParent = useMemo(() => {
    const record = Object.create(null) as Record<string, MissionControlItem[]>;
    for (const [parentId, list] of Object.entries(childrenByParent)) {
      record[parentId] = [...list];
    }
    return record;
  }, [childrenByParent]);

  const parentTitleById = useMemo(() => {
    const map = Object.create(null) as Record<string, string>;
    for (const item of allLoadedItems) {
      map[item.id] = item.title;
    }
    return map;
  }, [allLoadedItems]);

  // 关键词搜索与多选 Bot 联合过滤
  const baseRootItems = useMemo(() => {
    if (!isSearchMode) {
      return [...items];
    }
    return collectSearchMatchedItems(
      items,
      childrenByParent,
      doneRootItems,
      needsYouChildren,
      debouncedQuery,
    );
  }, [
    childrenByParent,
    debouncedQuery,
    doneRootItems,
    isSearchMode,
    items,
    needsYouChildren,
  ]);

  const { matchedRoots, autoExpandParentIds } = useMemo(
    () =>
      filterWorkItemTreeByBots(
        baseRootItems,
        mutableChildrenByParent,
        selectedBotSet,
      ),
    [baseRootItems, mutableChildrenByParent, selectedBotSet],
  );

  const effectiveExpandedParentIds = useMemo(() => {
    if (autoExpandParentIds.size === 0) return expandedParentIds;
    const merged = new Set(expandedParentIds);
    for (const id of autoExpandParentIds) {
      merged.add(id);
    }
    return merged;
  }, [autoExpandParentIds, expandedParentIds]);

  const expandedParentIdsKey = useMemo(
    () => Array.from(effectiveExpandedParentIds).sort().join(','),
    [effectiveExpandedParentIds],
  );
  useEffect(() => {
    onExpandedParentIdsChange?.(
      expandedParentIdsKey ? expandedParentIdsKey.split(',') : [],
    );
  }, [expandedParentIdsKey, onExpandedParentIdsChange]);

  const filteredDoneRoots = useMemo(() => {
    if (selectedBotSet.size === 0) return [...doneRootItems];
    return filterWorkItemTreeByBots(
      doneRootItems,
      mutableChildrenByParent,
      selectedBotSet,
    ).matchedRoots;
  }, [doneRootItems, mutableChildrenByParent, selectedBotSet]);

  const filteredNeedsYouChildren = useMemo(() => {
    if (isSearchMode) return [];
    if (selectedBotSet.size === 0) return [...needsYouChildren];
    return needsYouChildren.filter(
      (child) =>
        selectedBotSet.has(child.owner_bot_id) ||
        Boolean(child.origin_bot_id && selectedBotSet.has(child.origin_bot_id)),
    );
  }, [isSearchMode, needsYouChildren, selectedBotSet]);

  const effectiveDoneExpanded = doneExpanded || isSearchMode;

  const { sections, visibleRows, activeRootCount } = useMemo(
    () =>
      buildMissionControlSections({
        rootItems: matchedRoots,
        expandedParentIds: effectiveExpandedParentIds,
        childrenByParent: mutableChildrenByParent,
        doneExpanded: effectiveDoneExpanded,
        doneRootItems: filteredDoneRoots,
        scope,
        isSearchMode,
        needsYouChildren: filteredNeedsYouChildren,
        parentTitleById,
      }),
    [
      effectiveDoneExpanded,
      effectiveExpandedParentIds,
      filteredDoneRoots,
      filteredNeedsYouChildren,
      isSearchMode,
      matchedRoots,
      mutableChildrenByParent,
      parentTitleById,
      scope,
    ],
  );

  // ---- 一叠（DeckDialog）数据映射与本地作答回执合并（Map 免疫原型链键名碰撞） ----
  const [localResolvedAnswers, setLocalResolvedAnswers] = useState<
    ReadonlyMap<string, string>
  >(() => new Map());

  const deckItemsMap = useMemo(() => {
    const map = new Map<string, DeckItem>();
    for (const item of allLoadedItems) {
      const resolved = resolveDeckItemForWorkItem(item, {
        deckItemsById,
        botsById,
        childrenByParent,
        locale,
      });
      const localAnswer = localResolvedAnswers.get(item.id);
      if (
        localAnswer &&
        resolved.question &&
        !resolved.question.resolvedAnswer
      ) {
        map.set(item.id, {
          ...resolved,
          question: {
            ...resolved.question,
            resolvedAnswer: localAnswer,
          },
        });
      } else {
        map.set(item.id, resolved);
      }
    }
    if (deckItemsById) {
      for (const [id, provided] of Object.entries(deckItemsById)) {
        if (!map.has(id)) {
          map.set(id, provided);
        }
      }
    }
    return map;
  }, [
    allLoadedItems,
    botsById,
    childrenByParent,
    deckItemsById,
    localResolvedAnswers,
    locale,
  ]);

  const deckAvailableBots = useMemo<DeckBotRef[]>(
    () =>
      allBots.map((bot) => ({
        id: bot.id,
        name: stripLeadingAtPrefix(bot.name || bot.id),
        avatar: bot.avatar_ref ?? null,
      })),
    [allBots],
  );

  // ---- 焦点行与一叠队列状态 ----
  // 首屏绝不自动弹窗遮挡列表：若有 needs_you，仅将 selectedRowKey 柔和落在首条待处理行上
  const [selectedRowKey, setSelectedRowKey] = useState<string | null>(() => {
    if (initialOpenDeckItemId) {
      const matched = visibleRows.find(
        (row) => row.item.id === initialOpenDeckItemId,
      );
      if (matched) return matched.rowKey;
    }
    const firstNeedsYou = sections.find((s) => s.bucket === 'needs_you')
      ?.rows[0];
    return firstNeedsYou?.rowKey ?? visibleRows[0]?.rowKey ?? null;
  });

  const [deckOpen, setDeckOpen] = useState<boolean>(() =>
    Boolean(initialOpenDeckItemId),
  );
  const effectiveDeckOpen =
    onOpenDeckItem !== undefined ? Boolean(externalDeckOpen) : deckOpen;
  const [deckQueue, setDeckQueue] = useState<DeckQueueState>(() => {
    if (initialOpenDeckItemId) {
      return buildMissionControlDeckQueue(
        visibleRows,
        deckItemsMap,
        initialOpenDeckItemId,
      );
    }
    return {
      lockedOrder: [],
      currentItemId: null,
      answeredIds: [],
      skippedIds: [],
    };
  });

  const listSurfaceRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const rowElementsRef = useRef<Map<string, HTMLElement>>(new Map());
  const lastNonNullDeckItemIdRef = useRef<string | null>(initialOpenDeckItemId);
  const previousSelectedIndexRef = useRef<number>(0);
  const pendingFocusRestoreRef = useRef<string | null>(null);
  const lastUrgentJumpSeqRef = useRef<number>(consumedUrgentJumpSeq ?? 0);
  const lastExternalDeckCloseSeqRef = useRef<number>(externalDeckCloseSeq);

  const effectiveSelectedRowKey = useMemo(() => {
    if (
      selectedRowKey &&
      visibleRows.some((row) => row.rowKey === selectedRowKey)
    ) {
      return selectedRowKey;
    }
    return visibleRows[0]?.rowKey ?? null;
  }, [selectedRowKey, visibleRows]);

  const selectedIndex = useMemo(() => {
    if (!effectiveSelectedRowKey) return -1;
    return visibleRows.findIndex(
      (row) => row.rowKey === effectiveSelectedRowKey,
    );
  }, [effectiveSelectedRowKey, visibleRows]);

  // 仅向一叠暴露当前筛选可见范围及队列已锁定工作项，严禁把被筛掉的其他 Bot 待处理项补回队尾
  const scopedDeckItems = useMemo(
    () => collectScopedDeckItems(visibleRows, deckItemsMap, deckQueue),
    [deckItemsMap, deckQueue, visibleRows],
  );

  const deckDisplay = useMemo(
    () => getMissionControlDeckDisplayProgress(deckQueue, scopedDeckItems),
    [deckQueue, scopedDeckItems],
  );

  // 同步记录一叠内最后停留的非空工作项 ID，确保即使推进到完成态关闭也能回落原行
  useEffect(() => {
    if (deckOpen && deckDisplay.currentItem) {
      lastNonNullDeckItemIdRef.current = deckDisplay.currentItem.id;
    }
  }, [deckDisplay.currentItem, deckOpen]);

  const openDeckForRow = useCallback(
    (entry: MissionControlRowEntry) => {
      const nextQueue = buildMissionControlDeckQueue(
        visibleRows,
        deckItemsMap,
        entry.item.id,
      );
      setSelectedRowKey(entry.rowKey);
      const rowIdx = visibleRows.findIndex((r) => r.rowKey === entry.rowKey);
      previousSelectedIndexRef.current = rowIdx >= 0 ? rowIdx : 0;
      if (!nextQueue.currentItemId) return;
      // 开叠前主动关闭已展开的 Bot Popover，杜绝 DeckDialog 内 hasVisibleRadixPopper 拦截 Esc/Tab
      setBotPickerOpen(false);
      lastNonNullDeckItemIdRef.current = nextQueue.currentItemId;
      if (onOpenDeckItem) {
        onOpenDeckItem(nextQueue.currentItemId, [...nextQueue.lockedOrder], {
          scopedQueue: selectedBotIds.length > 0 || isSearchMode,
        });
        return;
      }
      setDeckQueue(nextQueue);
      setDeckOpen(true);
    },
    [
      deckItemsMap,
      isSearchMode,
      onOpenDeckItem,
      selectedBotIds.length,
      visibleRows,
    ],
  );

  const handleTriggerUrgentJump = useCallback(() => {
    const target = findMostUrgentNeedsYouTarget(allLoadedItems, deckItemsMap);
    setSelectedBotIds([]);
    setSearchText('');
    setDebouncedQuery('');
    setScope('active');
    setBotPickerOpen(false);
    if (!target) return;

    setSelectedRowKey(target.rowKey);
    previousSelectedIndexRef.current = 0;
    lastNonNullDeckItemIdRef.current = target.urgentItem.id;
    if (onOpenDeckItem) {
      onOpenDeckItem(target.urgentItem.id, [...target.orderedActionableIds], {
        scopedQueue: false,
      });
      return;
    }
    setDeckQueue({
      lockedOrder: target.orderedActionableIds,
      currentItemId: target.urgentItem.id,
      answeredIds: [],
      skippedIds: [],
    });
    setDeckOpen(true);
  }, [allLoadedItems, deckItemsMap, onOpenDeckItem]);

  // 响应外部传入的 urgentJumpSeq 递增信号（跨路由首次挂载时不吞号，等待列表与待处理数据就绪后再自动打开最紧急一叠）
  useEffect(() => {
    const effectiveConsumed =
      consumedUrgentJumpSeq !== undefined
        ? Math.max(consumedUrgentJumpSeq, lastUrgentJumpSeqRef.current)
        : lastUrgentJumpSeqRef.current;
    if (urgentJumpSeq <= effectiveConsumed) return;
    if (loading || urgentJumpLoading) return;
    lastUrgentJumpSeqRef.current = urgentJumpSeq;
    onConsumeUrgentJump?.(urgentJumpSeq);
    handleTriggerUrgentJump();
  }, [
    consumedUrgentJumpSeq,
    handleTriggerUrgentJump,
    loading,
    onConsumeUrgentJump,
    urgentJumpLoading,
    urgentJumpSeq,
  ]);

  const handleCloseDeck = useCallback(() => {
    const lastViewedId =
      deckDisplay.reconciled.currentItemId ?? lastNonNullDeckItemIdRef.current;
    const restoredKey = resolveRestoreRowKey(
      visibleRows,
      lastViewedId,
      effectiveSelectedRowKey,
      previousSelectedIndexRef.current,
    );
    if (restoredKey) {
      setSelectedRowKey(restoredKey);
    }
    pendingFocusRestoreRef.current = restoredKey;
    setDeckOpen(false);
  }, [
    deckDisplay.reconciled.currentItemId,
    effectiveSelectedRowKey,
    visibleRows,
  ]);

  // 生产模式：响应全局唯一 LiveDeckOverlay 关闭事件，精准恢复 selectedRowKey 与键盘焦点
  useEffect(() => {
    if (!onOpenDeckItem) return;
    if (externalDeckCloseSeq === lastExternalDeckCloseSeqRef.current) return;
    lastExternalDeckCloseSeqRef.current = externalDeckCloseSeq;
    if (externalDeckOpen) return;

    const lastViewedId =
      externalLastClosedDeckItemId ?? lastNonNullDeckItemIdRef.current;
    const restoredKey = resolveRestoreRowKey(
      visibleRows,
      lastViewedId,
      effectiveSelectedRowKey,
      previousSelectedIndexRef.current,
    );
    if (restoredKey) {
      setSelectedRowKey(restoredKey);
      pendingFocusRestoreRef.current = restoredKey;
    }
  }, [
    effectiveSelectedRowKey,
    externalDeckCloseSeq,
    externalDeckOpen,
    externalLastClosedDeckItemId,
    onOpenDeckItem,
    visibleRows,
  ]);

  // 一叠关闭后在 inert 解除并晚于 DeckDialog 的 useLayoutEffect 时精确还原行焦点与滚动位置
  useEffect(() => {
    if (effectiveDeckOpen) return;
    const targetKey = pendingFocusRestoreRef.current;
    if (!targetKey) return;
    pendingFocusRestoreRef.current = null;

    const resolvedKey = visibleRows.some((row) => row.rowKey === targetKey)
      ? targetKey
      : resolveRestoreRowKey(
          visibleRows,
          externalLastClosedDeckItemId ?? lastNonNullDeckItemIdRef.current,
          targetKey,
          previousSelectedIndexRef.current,
        );

    if (!resolvedKey) return;
    if (resolvedKey !== selectedRowKey) {
      setSelectedRowKey(resolvedKey);
    }

    const focusTargetRow = (isFollowUpFrame: boolean) => {
      const el = rowElementsRef.current.get(resolvedKey);
      if (!el || !el.isConnected) return;
      if (isFollowUpFrame) {
        // 若用户在首帧内已打开新浮层（如按 B 唤起 Bot 筛选）或主动转移焦点，绝不抢回焦点导致误关浮层
        if (hasVisibleForegroundOverlay()) return;
        const active = document.activeElement;
        if (active !== null && active !== document.body && active !== el) {
          return;
        }
      }
      if (typeof el.scrollIntoView === 'function') {
        el.scrollIntoView({ block: 'nearest' });
      }
      el.focus();
    };

    focusTargetRow(false);
    const raf = window.requestAnimationFrame(() => {
      focusTargetRow(true);
    });
    return () => {
      window.cancelAnimationFrame(raf);
    };
  }, [
    botPickerOpen,
    effectiveDeckOpen,
    externalDeckCloseSeq,
    externalLastClosedDeckItemId,
    selectedRowKey,
    visibleRows,
  ]);

  const handleSelectItemInDeck = useCallback(
    (targetItemId: string) => {
      const target = deckItemsMap.get(targetItemId);
      if (!target || !isDeckOpenable(target)) return;
      lastNonNullDeckItemIdRef.current = target.id;
      setDeckQueue((prev) => ({
        ...prev,
        lockedOrder: prev.lockedOrder.includes(target.id)
          ? prev.lockedOrder
          : [...prev.lockedOrder, target.id],
        currentItemId: target.id,
      }));
    },
    [deckItemsMap],
  );

  const handleNextDeckItem = useCallback(() => {
    setDeckQueue((prev) => {
      const nextId = getNextDeckItemId(prev, scopedDeckItems);
      if (nextId) {
        lastNonNullDeckItemIdRef.current = nextId;
      }
      const nextSkipped =
        prev.currentItemId && !prev.answeredIds.includes(prev.currentItemId)
          ? [...new Set([...prev.skippedIds, prev.currentItemId])]
          : prev.skippedIds;
      return {
        ...prev,
        currentItemId: nextId,
        skippedIds: nextSkipped,
      };
    });
  }, [scopedDeckItems]);

  const handleDeckDecisionSubmit = useCallback(
    async (itemId: string, payload: DecisionSubmitPayload) => {
      await onDecisionSubmit?.(itemId, payload);
      if (payload.mode === 'decide') {
        const deckItem = deckItemsMap.get(itemId);
        const options = deckItem?.question?.options ?? [];
        const optionSummary = formatSelectedOptionLabels(
          payload.selectedOptionIds,
          options,
          locale,
        );
        const answerSummary =
          [optionSummary, payload.text.trim()].filter(Boolean).join(' · ') ||
          pick({ zh: '已提交决定', en: 'Decision submitted' });

        setLocalResolvedAnswers((prev) => {
          const next = new Map(prev);
          next.set(itemId, answerSummary);
          return next;
        });
        setDeckQueue((prev) => ({
          ...prev,
          answeredIds: prev.answeredIds.includes(itemId)
            ? prev.answeredIds
            : [...prev.answeredIds, itemId],
        }));
      }
    },
    [deckItemsMap, locale, onDecisionSubmit, pick],
  );

  const handleDeckJumpToSource = useCallback(
    (sessionId: string, anchor: DeckSourceAnchor | null) => {
      const itemId =
        deckDisplay.reconciled.currentItemId ??
        lastNonNullDeckItemIdRef.current ??
        '';
      handleCloseDeck();
      onJumpToSource?.(sessionId, anchor, itemId);
    },
    [deckDisplay.reconciled.currentItemId, handleCloseDeck, onJumpToSource],
  );

  // ---- 列表筛选与树展开回调 ----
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

  const handleResetFilters = useCallback(() => {
    setSelectedBotIds([]);
    setSearchText('');
    setDebouncedQuery('');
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

  // ---- 严格守卫的全局键盘 Triage（j/k/Enter/B///⌘⇧U，严禁 C/e） ----
  useEffect(() => {
    const handleWindowKeyDown = (event: KeyboardEvent) => {
      const guard = evaluateMissionControlKeyboardGuard(event, {
        paneActive,
        deckOpen: effectiveDeckOpen,
        listContainer: listSurfaceRef.current,
      });

      if (!guard.allowed) return;

      if (guard.action === 'urgent_jump') {
        event.preventDefault();
        handleTriggerUrgentJump();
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
        const el = rowElementsRef.current.get(target.rowKey);
        if (el && typeof el.scrollIntoView === 'function') {
          el.scrollIntoView({ block: 'nearest' });
        }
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
        const el = rowElementsRef.current.get(target.rowKey);
        if (el && typeof el.scrollIntoView === 'function') {
          el.scrollIntoView({ block: 'nearest' });
        }
        el?.focus();
        return;
      }

      if (event.key === 'Enter') {
        // 严禁劫持聚焦在原生/ARIA 按钮、链接、展开箭头、活态 Bot 胶囊等控件上的回车
        if (
          isInteractiveControlTarget(event.target) ||
          isInteractiveControlTarget(document.activeElement)
        ) {
          return;
        }
        const target =
          selectedIndex >= 0 ? visibleRows[selectedIndex] : visibleRows[0];
        if (!target) return;
        event.preventDefault();
        openDeckForRow(target);
      }
    };

    window.addEventListener('keydown', handleWindowKeyDown);
    return () => {
      window.removeEventListener('keydown', handleWindowKeyDown);
    };
  }, [
    effectiveDeckOpen,
    handleTriggerUrgentJump,
    openDeckForRow,
    paneActive,
    selectedIndex,
    visibleRows,
  ]);

  // ---- 视图状态派生 ----
  const hasError = Boolean(error);
  const errorDetail = typeof error === 'string' ? error : null;
  const totalSectionRows = sections.reduce((sum, s) => sum + s.rows.length, 0);
  const needsYouCount =
    sections.find((s) => s.bucket === 'needs_you')?.rows.length ?? 0;

  const activeRunningBotCount = useMemo(() => {
    const activeIds = new Set<string>();
    for (const item of allLoadedItems) {
      if (
        !isTerminalWorkItemStatus(item.status) &&
        (item.status === 'in_progress' || item.status === 'waiting')
      ) {
        activeIds.add(item.owner_bot_id);
      }
    }
    return activeIds.size;
  }, [allLoadedItems]);

  const singleSelectedBot = useMemo(() => {
    if (selectedBotIds.length !== 1) return null;
    const targetId = selectedBotIds[0];
    return targetId ? (botsById.get(targetId) ?? null) : null;
  }, [botsById, selectedBotIds]);

  const showAllClearStrip =
    !loading &&
    !hasError &&
    !isSearchMode &&
    needsYouCount === 0 &&
    totalSectionRows > 0;

  const bucketLabel = (bucket: MissionControlBucket): string => {
    switch (bucket) {
      case 'needs_you':
        return pick({ zh: '等你处理', en: 'Needs you' });
      case 'in_progress':
        return pick({ zh: '进行中', en: 'In progress' });
      case 'waiting':
        return pick({ zh: '等待中', en: 'Waiting' });
      case 'planned':
        return pick({ zh: '已规划', en: 'Planned' });
      case 'done':
        return pick({ zh: '已完成', en: 'Done' });
    }
  };

  const regionAriaLabel =
    ariaLabel ?? pick({ zh: '全局任务列表', en: 'Mission Control list' });

  return (
    <div
      data-bot-floor=""
      data-testid="mission-control-page"
      style={NEUTRAL_FLOOR_STYLE}
      className={cn(
        '@container/mc-stage relative flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      {/* 后台主内容区：一叠打开期间施加 inert 与 aria-hidden 彻底隔离按键与焦点穿透 */}
      <div
        ref={listSurfaceRef}
        inert={effectiveDeckOpen}
        aria-hidden={effectiveDeckOpen ? 'true' : undefined}
        data-testid="mc-list-surface"
        className="flex min-h-0 flex-1 flex-col overflow-x-hidden overflow-y-auto overscroll-contain px-[14px] pt-2 pb-6 @[780px]/mc-stage:px-6"
      >
        <div className="@container/mc-list mx-auto flex w-full max-w-[1000px] flex-1 flex-col gap-3">
          {/* 单层主筛选栏 + 按需活态 Bot 信号条 */}
          <MissionControlFilterBar
            activeRootCount={activeRootCount}
            bots={visibleBots}
            allItems={allLoadedItems}
            selectedBotIds={selectedBotIds}
            onToggleBot={handleToggleBot}
            onClearBots={handleClearBots}
            pickerOpen={botPickerOpen}
            onPickerOpenChange={setBotPickerOpen}
            searchText={searchText}
            onSearchChange={setSearchText}
            scope={scope}
            onScopeChange={setScope}
            searchInputRef={searchInputRef}
            headingLevel={headingLevel}
          />

          {/* All clear 安静绿勾条（仅当 0 待处理且存在进行中/等待中/已规划工作项时渲染，避免与全局 0 任务空态重复） */}
          {showAllClearStrip ? (
            <div
              data-testid="mc-all-clear"
              className="flex min-h-[38px] items-center gap-2 rounded-[var(--radius-lg)] bg-paper px-3.5 py-2 text-xs text-foreground shadow-[var(--paper-lift)]"
            >
              <CheckCircle2
                aria-hidden="true"
                className="size-4 shrink-0 text-success"
              />
              <span className="min-w-0 flex-1 truncate">
                <strong className="font-semibold">
                  {pick({ zh: '全部就绪', en: 'All clear' })}
                </strong>
                {' · '}
                {activeRunningBotCount > 0
                  ? pick({
                      zh: `待拍板事项已清空，${activeRunningBotCount} 个 Bot 正在后台稳态推进`,
                      en:
                        activeRunningBotCount === 1
                          ? '1 bot running steadily in background'
                          : `${activeRunningBotCount} bots running steadily in background`,
                    })
                  : pick({
                      zh: '暂无待拍板事项',
                      en: 'Nothing waiting on you',
                    })}
              </span>
            </div>
          ) : null}

          {/* 主体状态矩阵：加载骨架 / 失败重试 / 空态 / 分组 --paper 卡片列表 */}
          {loading ? (
            <div
              data-testid="mc-loading"
              aria-busy="true"
              className="flex flex-col gap-4 pt-1"
            >
              {[0, 1].map((groupIdx) => (
                <div key={groupIdx} className="flex flex-col gap-1.5">
                  <Skeleton className="ml-1 h-3.5 w-20 rounded" />
                  <div className="flex flex-col gap-1.5 rounded-[var(--radius-paper)] bg-paper p-2 shadow-[var(--paper-lift)]">
                    <Skeleton className="h-[38px] w-full rounded-[var(--radius-md)]" />
                    <Skeleton className="h-[38px] w-full rounded-[var(--radius-md)]" />
                    <Skeleton className="h-[38px] w-5/6 rounded-[var(--radius-md)]" />
                  </div>
                </div>
              ))}
            </div>
          ) : hasError ? (
            <div
              role="alert"
              data-testid="mc-error"
              className="my-4 flex flex-col items-center justify-center gap-3 rounded-[var(--radius-paper)] bg-paper px-6 py-12 text-center shadow-[var(--paper-lift)]"
            >
              <AlertCircle
                aria-hidden="true"
                className="size-7 text-destructive"
                strokeWidth={1.75}
              />
              <div className="flex flex-col gap-1">
                <p className="text-sm font-medium text-foreground">
                  {pick({
                    zh: '加载任务列表失败',
                    en: 'Failed to load work items',
                  })}
                </p>
                {errorDetail ? (
                  <p className="max-w-[420px] text-xs text-muted-foreground">
                    {errorDetail}
                  </p>
                ) : null}
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="mc-retry-btn"
                onClick={onRetry}
              >
                {pick({ zh: '重试', en: 'Retry' })}
              </Button>
            </div>
          ) : totalSectionRows === 0 ? (
            <div
              data-testid="mc-empty"
              className="my-4 flex flex-col items-center justify-center gap-3 rounded-[var(--radius-paper)] bg-paper px-6 py-14 text-center shadow-[var(--paper-lift)]"
            >
              <Inbox
                aria-hidden="true"
                className="size-8 text-muted-foreground/70"
                strokeWidth={1.5}
              />
              {singleSelectedBot && !isSearchMode ? (
                <>
                  <p className="text-sm text-muted-foreground">
                    {pick({
                      zh: `${pureBotName(singleSelectedBot.name)} 当前无活跃工作项`,
                      en: `${pureBotName(singleSelectedBot.name)} has no active work items`,
                    })}
                  </p>
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      data-testid="mc-view-all-bots-btn"
                      onClick={handleClearBots}
                    >
                      {pick({ zh: '查看全部 Bots', en: 'View all bots' })}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      data-testid="mc-chat-bot-btn"
                      onClick={() => {
                        onChatWithBot?.(singleSelectedBot.id);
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
                  <p className="text-sm text-muted-foreground">
                    {pick({
                      zh: '未找到匹配的工作项',
                      en: 'No matching work items',
                    })}
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    data-testid="mc-reset-filters-btn"
                    onClick={handleResetFilters}
                  >
                    {pick({ zh: '重置筛选', en: 'Reset filters' })}
                  </Button>
                </>
              ) : (
                <p className="text-sm text-muted-foreground">
                  {pick({
                    zh: '当前无进行中的全局工作项',
                    en: 'No active global work items',
                  })}
                </p>
              )}
            </div>
          ) : (
            <div
              data-mc-list="true"
              role="region"
              aria-label={regionAriaLabel}
              className="flex flex-col gap-3 pb-4"
            >
              {sections.map((section) => {
                if (section.rows.length === 0) return null;
                const isNeedsYou = section.bucket === 'needs_you';
                const isInProgress = section.bucket === 'in_progress';
                const isDone = section.bucket === 'done';
                const showCardRows = !isDone || effectiveDoneExpanded;

                return (
                  <div
                    key={section.bucket}
                    data-slot="mc-group"
                    data-bucket={section.bucket}
                    className="flex flex-col gap-1.5"
                  >
                    {/* 外置分组头（落在 --floor 上） */}
                    <div className="flex items-center px-1 pt-1">
                      {isDone ? (
                        <button
                          type="button"
                          data-testid="mc-done-toggle"
                          aria-expanded={showCardRows}
                          onClick={() => {
                            setDoneExpanded((prev) => !prev);
                          }}
                          className="ello-press-subtle inline-flex items-center gap-1.5 rounded-[var(--radius-sm)] px-1 py-0.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          {showCardRows ? (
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
                          <span className="font-mono text-2xs tabular-nums">
                            {section.count}
                          </span>
                        </button>
                      ) : (
                        <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
                          {isNeedsYou ? (
                            <span
                              aria-hidden="true"
                              data-slot="mc-needs-you-dot"
                              className={cn(
                                'size-1.5 shrink-0 rounded-full',
                                dndSuppressed
                                  ? 'bg-muted-foreground/50'
                                  : 'bg-warning-dot',
                              )}
                            />
                          ) : null}
                          {isInProgress ? (
                            <span
                              aria-hidden="true"
                              data-slot="mc-running-dot"
                              className="size-1.5 shrink-0 rounded-full bg-running"
                            />
                          ) : null}
                          <span
                            className={cn(
                              isNeedsYou && !dndSuppressed
                                ? 'text-foreground'
                                : 'text-muted-foreground',
                            )}
                          >
                            {bucketLabel(section.bucket)}
                          </span>
                          <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                            {section.count}
                          </span>
                        </div>
                      )}
                    </div>

                    {/* 独立圆角 --paper 卡片（严禁琥珀铺底） */}
                    {showCardRows ? (
                      <div
                        data-slot="mc-group-card"
                        className="flex flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper py-1 shadow-[var(--paper-lift)]"
                      >
                        {section.rows.map((entry, idx) => {
                          const nextEntry = section.rows[idx + 1];
                          const showBottomDivider =
                            nextEntry !== undefined &&
                            nextEntry.variant !== 'child';
                          const hasChildren =
                            entry.variant === 'parent' &&
                            (entry.item.progress.total > 0 ||
                              getOwnChildren(childrenByParent, entry.item.id)
                                .length > 0);

                          return (
                            <MissionControlRow
                              key={entry.rowKey}
                              entry={entry}
                              ownerBot={botsById.get(entry.item.owner_bot_id)}
                              isSelected={
                                effectiveSelectedRowKey === entry.rowKey
                              }
                              isExpanded={effectiveExpandedParentIds.has(
                                entry.item.id,
                              )}
                              hasChildren={hasChildren}
                              showBottomDivider={showBottomDivider}
                              mutedAttention={dndSuppressed}
                              onToggleExpand={handleToggleExpand}
                              onSelect={openDeckForRow}
                              rowRef={(el) => {
                                if (el) {
                                  rowElementsRef.current.set(entry.rowKey, el);
                                } else {
                                  rowElementsRef.current.delete(entry.rowKey);
                                }
                              }}
                            />
                          );
                        })}
                      </div>
                    ) : null}
                  </div>
                );
              })}

              {/* 分页加载更多 */}
              {hasMore ? (
                <div className="flex justify-center pt-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    data-testid="mc-load-more"
                    loading={loadingMore}
                    onClick={onLoadMore}
                    className="bg-paper shadow-[var(--paper-lift)]"
                  >
                    {pick({ zh: '加载更多', en: 'Load more' })}
                  </Button>
                </div>
              ) : null}
            </div>
          )}
        </div>
      </div>

      {/* 未注入全局 onOpenDeckItem（Storybook / 独立单测）时原地复用真实 DeckDialog */}
      {!onOpenDeckItem ? (
        <DeckDialog
          open={deckOpen}
          item={deckDisplay.currentItem}
          queueIndex={deckDisplay.queueIndex}
          queueTotal={deckDisplay.queueTotal}
          remainingNeedsYouCount={deckDisplay.remainingNeedsYouCount}
          nextItemPreview={deckDisplay.nextItemPreview}
          answered={deckDisplay.answered}
          availableBots={deckAvailableBots}
          onClose={handleCloseDeck}
          onSelectItem={handleSelectItemInDeck}
          onNextItem={handleNextDeckItem}
          onDecisionSubmit={handleDeckDecisionSubmit}
          onFollowUpSubmit={onFollowUpSubmit}
          onOverflowAction={onOverflowAction}
          onJumpToSource={handleDeckJumpToSource}
          presentation={deckPresentation}
          autoFocusOnOpen={deckAutoFocusOnOpen}
          className={cn(
            'backdrop-blur-[2px]',
            deckPresentation === 'contained' &&
              'absolute inset-0 h-full min-h-0 items-start overflow-y-auto overscroll-contain p-3 pb-6 sm:p-4 sm:pb-7 [&>div]:my-auto',
          )}
        />
      ) : null}
    </div>
  );
}
