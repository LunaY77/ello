import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
} from 'react';
import { useBlocker, useInRouterContext, useNavigate } from 'react-router';
import { toast } from 'sonner';

import {
  extractLinkedWorkItemId,
  formatChoiceAnswerLabel,
} from '../../model/choice';
import { approvalStatusOf } from '../../model/status';
import { parseDeckTargetId, useAttention } from '../../model/use-attention';
import {
  formatSelectedOptionLabels,
  type DecisionAttachment,
  type DecisionConflictResolution,
  type DecisionNoteEntry,
  type DecisionSubmitPayload,
  type DecisionSubmitPhase,
} from '../decision/decision-types';

import {
  buildDecisionIdempotencyFingerprint,
  buildLiveDeckItem,
  buildLiveInboxDeckItem,
  extractDeckConflictResolution,
  isCommandApprovalInboxKind,
  isDeckConflictError,
  isIdempotencyConflictError,
  isSafeExternalUrl,
  loadPersistedDeckDrafts,
  mapAttentionItemToDeckSummary,
  mapRecordLinesToDeckMessages,
  mergeSessionRecordLines,
  mergeWorkItemComments,
  removePersistedDeckDraft,
  resolveDeckTargetSessionAndAnchor,
  savePersistedDeckDraft,
  type DeckUploadedAttachment,
} from './deck-live-helpers';
import {
  createEmptyDeckDraft,
  getDeckQueueProgress,
  getNextDeckItemId,
  readDeckDraft,
  reconcileDeckQueue,
  stripLeadingAtPrefix,
  type DeckAttachment,
  type DeckBotRef,
  type DeckDraftRecord,
  type DeckInboxResolutionPayload,
  type DeckItem,
  type DeckOverflowAction,
  type DeckQueueState,
  type DeckSourceAnchor,
  type DeckSourceExcerpt,
  type DeckSwarmLink,
} from './deck-types';
import { DeckDialog } from './DeckDialog';

import { paths } from '@/config/paths';
import {
  invalidateWorkItemQueries,
  queryKeys,
  useBots,
  useSession,
  useShell,
  useWorkItemCommentsQuery,
  useWorkItemDetailQuery,
  useWorkItemPendingInboxQueries,
  useWorkItemRealtimeSync,
  workItemQueryKeys,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import {
  ApiError,
  createIdempotencyKey,
  type Bot,
  type InboxItem,
  type InboxResolveRequest,
  type RecordLine,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { translate } from '@/lib/i18n';
import { navigateTo } from '@/lib/navigation';
import { isMac } from '@/lib/platform';
import { useGlobalKeydown } from '@/lib/shortcuts/use-global-keydown';
import {
  matchNavHistoryShortcut,
  matchNavMouseButton,
} from '@/store/nav-history';
import {
  getOverlaysState,
  useDeckOverlay,
  useOverlaysActions,
} from '@/store/overlays';
import { validateAttachmentFiles } from '@/utils/clipboard-files';

interface WorkItemAttachmentUploadResponse {
  uri: string;
  filename: string;
  content_type: string;
  size_bytes: number;
}

interface ItemSubmitState {
  phase: DecisionSubmitPhase;
  errorMessage: string | null;
  conflictResolution: DecisionConflictResolution | null;
  resolvedAnswer: string | null;
  localNotes: DecisionNoteEntry[];
}

interface TranscriptSliceState {
  sessionId: string | null;
  records: RecordLine[];
  hasEarlier: boolean;
  hasLater: boolean;
  loadingEarlier: boolean;
  loadingLater: boolean;
  loaded: boolean;
}

const EMPTY_SLICE: TranscriptSliceState = {
  sessionId: null,
  records: [],
  hasEarlier: false,
  hasLater: false,
  loadingEarlier: false,
  loadingLater: false,
  loaded: false,
};

function readFileAsBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const res = typeof reader.result === 'string' ? reader.result : '';
      const commaIdx = res.indexOf(',');
      resolve(commaIdx >= 0 ? res.slice(commaIdx + 1) : res);
    };
    reader.onerror = () => {
      reject(reader.error ?? new Error('Failed to read file'));
    };
    reader.readAsDataURL(file);
  });
}

function getUploadedAttachmentUris(
  attachments: readonly DecisionAttachment[],
): string[] {
  const uris: string[] = [];
  for (const att of attachments) {
    const candidate = (att as DeckUploadedAttachment).uri ?? att.id;
    if (candidate && candidate.trim()) {
      uris.push(candidate.trim());
    }
  }
  return uris;
}

/**
 * 浏览器 / Electron 原生返回手势与 `popstate` 拦截器（仅挂载于 Data Router 上下文）：
 * - 一叠打开期间保持 URL 不变，用户触发浏览器返回（`POP`）时拦截路由跳转并优先关闭一叠；
 * - 同步绑定 `useNavigate()`，兼容生产 `createHashRouter` 与测试 `createMemoryRouter`。
 */
function DeckPopstateBlocker({
  open,
  onClose,
  navigateRef,
}: {
  open: boolean;
  onClose: () => void;
  navigateRef: { current: ((href: string) => void) | null };
}) {
  const navigate = useNavigate();
  useEffect(() => {
    navigateRef.current = (href: string) => {
      void navigate(href);
    };
    return () => {
      navigateRef.current = null;
    };
  }, [navigate, navigateRef]);

  const blocker = useBlocker(
    useCallback(
      ({ historyAction }: { historyAction: string }) =>
        open && historyAction === 'POP',
      [open],
    ),
  );

  useEffect(() => {
    if (blocker.state !== 'blocked') return;
    onClose();
    blocker.reset();
  }, [blocker, onClose]);

  return null;
}

/**
 * 全局唯一真实数据「一叠（Deck）」浮层容器（挂载于 `Root.tsx`）：
 * - 统一承接会话决策卡、会话顶部任务条、Mission Control、系统通知、`⌘K` 搜索与 Bot 主页打开的工作项；
 * - 对接 `GET /v1/items/{id}`（含关联链接与 `swarm_id`）、`GET /v1/sessions/{sid}/records?around_seq=...`、
 *   原子 `POST /v1/inbox/{id}/resolve`（含 `attachments[]`）、`plain: true/false` 评论唤醒及右上角 `⋯` 全量运维操作；
 * - 按 `item:<id>` 持久化未提交草稿，409 冲突无缝刷新收敛，断网保留草稿可重试，跨 Bot 锁序队列自动推进下一件；
 * - URL 保持不变，打开期间由 `DeckDialog` 自动避让 Electron 原生 `WebContentsView`，返回键（`⌘[` / `Alt+←` / 鼠标侧键 / 浏览器返回）优先关闭一叠。
 */
export function LiveDeckOverlay() {
  const deck = useDeckOverlay();
  const { closeDeck, goBackOrCloseDeck, setDeckItem } = useOverlaysActions();
  const inRouter = useInRouterContext();

  const open = deck !== null;

  const lastViewedItemIdRef = useRef<string | null>(null);
  const navigateRef = useRef<((href: string) => void) | null>(null);

  const navigateFromDeck = useCallback((href: string) => {
    if (navigateRef.current) {
      navigateRef.current(href);
      return;
    }
    navigateTo(href);
  }, []);

  const handleCloseDeck = useCallback(() => {
    closeDeck(lastViewedItemIdRef.current ?? deck?.itemId ?? null);
  }, [closeDeck, deck?.itemId]);

  const handlePopstateBack = useCallback(() => {
    goBackOrCloseDeck('popstate');
  }, [goBackOrCloseDeck]);

  // 捕获阶段拦截返回快捷键（⌘[ / Alt+←）与鼠标返回侧键（button === 3）：
  // 存在前景模态弹窗（dialog !== null）时放行；复用 store 跨源去重直接关闭一叠
  useGlobalKeydown(
    (event) => {
      if (getOverlaysState().dialog !== null) return;
      const direction = matchNavHistoryShortcut(event, { mac: isMac() });
      if (direction === 'back') {
        event.preventDefault();
        event.stopImmediatePropagation();
        goBackOrCloseDeck('keydown');
      }
    },
    {
      enabled: open,
      capture: true,
      allowDefaultPrevented: true,
      allowInEditable: true,
      allowWhenModalOpen: true,
    },
  );

  useEffect(() => {
    if (!open) return;
    const onMouseUp = (event: MouseEvent) => {
      if (getOverlaysState().dialog !== null) return;
      const direction = matchNavMouseButton(event);
      if (direction === 'back') {
        event.preventDefault();
        event.stopImmediatePropagation();
        goBackOrCloseDeck('mouse');
      }
    };
    window.addEventListener('mouseup', onMouseUp, true);
    return () => {
      window.removeEventListener('mouseup', onMouseUp, true);
    };
  }, [goBackOrCloseDeck, open]);

  return (
    <>
      {inRouter ? (
        <DeckPopstateBlocker
          open={open}
          onClose={handlePopstateBack}
          navigateRef={navigateRef}
        />
      ) : null}
      {deck ? (
        <LiveDeckOverlaySession
          key={deck.openSeq}
          deckItemId={deck.itemId}
          initialQueueOrder={deck.queueOrder}
          scopedQueue={Boolean(deck.scopedQueue)}
          onTrackViewedItem={(id) => {
            lastViewedItemIdRef.current = id;
          }}
          onSyncStoreItem={(id, order) => {
            setDeckItem(id, order);
          }}
          onNavigate={navigateFromDeck}
          onClose={handleCloseDeck}
        />
      ) : null}
    </>
  );
}

interface LiveDeckOverlaySessionProps {
  deckItemId: string;
  initialQueueOrder: readonly string[];
  scopedQueue: boolean;
  onTrackViewedItem: (itemId: string | null) => void;
  onSyncStoreItem: (itemId: string, queueOrder: readonly string[]) => void;
  onNavigate: (href: string) => void;
  onClose: () => void;
}

function LiveDeckOverlaySession({
  deckItemId,
  initialQueueOrder,
  scopedQueue,
  onTrackViewedItem,
  onSyncStoreItem,
  onNavigate,
  onClose,
}: LiveDeckOverlaySessionProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, pick } = useI18n();
  const mountedRef = useRef(true);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const pendingUploadTargetRef = useRef<{
    itemId: string;
    slot: 'decision' | 'followUp';
  } | null>(null);
  const idempotencyMapRef = useRef<
    Map<string, { fingerprint: string; key: string }>
  >(new Map());
  const transcriptReqSeqRef = useRef(0);
  const earlierPaginationAbortRef = useRef<AbortController | null>(null);
  const laterPaginationAbortRef = useRef<AbortController | null>(null);
  const inFlightDecisionItemsRef = useRef<Set<string>>(new Set());
  const inFlightOverflowItemsRef = useRef<Set<string>>(new Set());
  const inFlightInboxResolveRef = useRef<Set<string>>(new Set());

  useWorkItemRealtimeSync();

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      earlierPaginationAbortRef.current?.abort();
      earlierPaginationAbortRef.current = null;
      laterPaginationAbortRef.current?.abort();
      laterPaginationAbortRef.current = null;
    };
  }, []);

  const { bots } = useBots({ include_paused: true });
  const attention = useAttention(true);

  const botsById = useMemo(() => {
    const map = new Map<string, Bot>();
    for (const bot of bots) {
      map.set(bot.id, bot);
    }
    return map;
  }, [bots]);

  const availableBots = useMemo<DeckBotRef[]>(
    () =>
      bots
        .filter((b) => !b.archived_at)
        .map((bot) => ({
          id: bot.id,
          name: stripLeadingAtPrefix(bot.name || bot.id),
          avatar: bot.avatar_ref ?? null,
        })),
    [bots],
  );

  // 跨 Bot `needs_you` 工作项摘要索引（按等待时长升序，严禁混入 command_approval）
  const attentionDeckItems = useMemo<DeckItem[]>(() => {
    const out: DeckItem[] = [];
    for (const entry of attention.items) {
      const mapped = mapAttentionItemToDeckSummary(entry, botsById, locale);
      if (mapped) out.push(mapped);
    }
    return out;
  }, [attention.items, botsById, locale]);

  // 锁定打开时的队列顺序：单件打开且非筛选锁序时尊重跨 Bot 最久等待序；多件/筛选锁序保持调用方现序
  const [queue, setQueue] = useState<DeckQueueState>(() => {
    const baseOrder: string[] = [];
    const seen = new Set<string>();
    const append = (id: string) => {
      if (!id || seen.has(id)) return;
      seen.add(id);
      baseOrder.push(id);
    };

    if (!scopedQueue && initialQueueOrder.length <= 1) {
      const waitIds = attentionDeckItems.map((item) => item.id);
      if (waitIds.includes(deckItemId)) {
        for (const id of waitIds) append(id);
      } else {
        append(deckItemId);
        for (const id of waitIds) append(id);
      }
    } else {
      for (const id of initialQueueOrder) append(id);
      append(deckItemId);
      if (!scopedQueue) {
        for (const attItem of attentionDeckItems) {
          append(attItem.id);
        }
      }
    }
    return {
      lockedOrder: baseOrder,
      currentItemId: deckItemId,
      answeredIds: [],
      skippedIds: [],
    };
  });

  const [trackedExternalItemId, setTrackedExternalItemId] =
    useState(deckItemId);
  if (trackedExternalItemId !== deckItemId) {
    setTrackedExternalItemId(deckItemId);
    setQueue((prev) => ({
      ...prev,
      lockedOrder: prev.lockedOrder.includes(deckItemId)
        ? prev.lockedOrder
        : [deckItemId, ...prev.lockedOrder],
      currentItemId: deckItemId,
    }));
  }

  // 非筛选锁序模式下，一旦 attention 首次加载完成或新 needs_you 到来，将其按等待顺序追加至队尾
  useEffect(() => {
    if (scopedQueue || attentionDeckItems.length === 0) return;
    setQueue((prev) => {
      const existing = new Set(prev.lockedOrder);
      const additions: string[] = [];
      for (const item of attentionDeckItems) {
        if (!existing.has(item.id)) {
          additions.push(item.id);
        }
      }
      if (additions.length === 0) return prev;
      return {
        ...prev,
        lockedOrder: [...prev.lockedOrder, ...additions],
      };
    });
  }, [attentionDeckItems, scopedQueue]);

  const currentItemId = queue.currentItemId;

  useEffect(() => {
    if (currentItemId) {
      onTrackViewedItem(currentItemId);
    }
  }, [currentItemId, onTrackViewedItem]);

  // 持久化的 `item:<id>` 草稿字典
  const [drafts, setDrafts] = useState<Record<string, DeckDraftRecord>>(() =>
    loadPersistedDeckDrafts(),
  );
  const [submitStateByItem, setSubmitStateByItem] = useState<
    Record<string, ItemSubmitState>
  >({});
  const [uploadingSlotByItem, setUploadingSlotByItem] = useState<
    Record<string, 'decision' | 'followUp' | null>
  >({});
  const [uploadErrorByItem, setUploadErrorByItem] = useState<
    Record<string, string | null>
  >({});

  // 拉取当前卡片（支持工作项 ID 与 `inbox:<id>` 全部 6 类阻塞卡）
  const parsedTarget = useMemo(
    () => parseDeckTargetId(currentItemId),
    [currentItemId],
  );
  const directInboxId =
    parsedTarget?.kind === 'inbox' ? parsedTarget.inboxItemId : null;
  const directWorkItemId =
    parsedTarget?.kind === 'work_item' ? parsedTarget.workItemId : null;

  const directInboxQuery = useQuery<InboxItem>({
    queryKey: queryKeys.inboxItem(directInboxId ?? ''),
    enabled: Boolean(shell && directInboxId),
    queryFn: ({ signal }) => {
      if (!shell || !directInboxId) throw new Error('Shell not connected');
      return shell.api.getInboxItem(directInboxId, signal);
    },
  });

  // 详情尚未返回前优先从 attention 缓存拿到基础工作项/收件箱快照，杜绝首帧白屏闪烁
  const fallbackAttentionEntry = useMemo(
    () =>
      currentItemId
        ? (attention.items.find(
            (entry) =>
              entry.deckTargetId === currentItemId ||
              entry.workItemId === currentItemId ||
              (directInboxId !== null && entry.inboxId === directInboxId),
          ) ?? null)
        : null,
    [attention.items, currentItemId, directInboxId],
  );

  const directInboxItem = useMemo<InboxItem | null>(() => {
    if (!directInboxId) return null;
    if (directInboxQuery.data) return directInboxQuery.data;
    if (fallbackAttentionEntry?.inboxItem?.id === directInboxId) {
      return fallbackAttentionEntry.inboxItem;
    }
    return (
      attention.pendingInbox.find((inb) => inb.id === directInboxId) ?? null
    );
  }, [
    attention.pendingInbox,
    directInboxId,
    directInboxQuery.data,
    fallbackAttentionEntry?.inboxItem,
  ]);

  const linkedWorkItemIdFromInbox = useMemo(
    () =>
      directInboxItem ? extractLinkedWorkItemId(directInboxItem.payload) : null,
    [directInboxItem],
  );
  const effectiveWorkItemId =
    directWorkItemId ??
    linkedWorkItemIdFromInbox ??
    fallbackAttentionEntry?.workItemId ??
    null;

  const detailQuery = useWorkItemDetailQuery(
    effectiveWorkItemId,
    Boolean(effectiveWorkItemId),
  );
  const commentsQuery = useWorkItemCommentsQuery(
    effectiveWorkItemId,
    Boolean(effectiveWorkItemId),
  );

  const activeWorkItem =
    detailQuery.data ?? fallbackAttentionEntry?.workItem ?? null;

  const mergedComments = useMemo(
    () =>
      mergeWorkItemComments(detailQuery.data?.comments, commentsQuery.comments),
    [commentsQuery.comments, detailQuery.data?.comments],
  );

  const pendingInboxIds = useMemo(() => {
    if (directInboxId) return [];
    const ids = new Set<string>();
    if (activeWorkItem?.active_ask?.inbox_item_id) {
      ids.add(activeWorkItem.active_ask.inbox_item_id);
    }
    for (const id of activeWorkItem?.pending_inbox_ids ?? []) {
      if (id) ids.add(id);
    }
    for (const link of detailQuery.data?.links ?? []) {
      if (link.link_kind === 'inbox_item' && link.inbox_item_id) {
        ids.add(link.inbox_item_id);
      }
    }
    return Array.from(ids);
  }, [activeWorkItem, detailQuery.data?.links, directInboxId]);

  const fetchedPendingInboxes = useWorkItemPendingInboxQueries(pendingInboxIds);

  const allLinkedInboxes = useMemo(() => {
    const byId = new Map<string, (typeof fetchedPendingInboxes)[number]>();
    if (directInboxItem) {
      byId.set(directInboxItem.id, directInboxItem);
    }
    for (const inb of fallbackAttentionEntry?.linkedInboxItems ?? []) {
      byId.set(inb.id, inb);
    }
    for (const inb of fetchedPendingInboxes) {
      byId.set(inb.id, inb);
    }
    return Array.from(byId.values());
  }, [
    directInboxItem,
    fallbackAttentionEntry?.linkedInboxItems,
    fetchedPendingInboxes,
  ]);

  const activeChoiceInbox = useMemo(() => {
    if (directInboxItem) {
      return directInboxItem.kind === 'choice' ? directInboxItem : null;
    }
    const preferredId = activeWorkItem?.active_ask?.inbox_item_id;
    if (preferredId) {
      const exact = allLinkedInboxes.find(
        (inb) => inb.id === preferredId && inb.kind === 'choice',
      );
      if (exact) return exact;
    }
    return (
      allLinkedInboxes.find(
        (inb) => inb.kind === 'choice' && inb.state === 'pending',
      ) ?? null
    );
  }, [
    activeWorkItem?.active_ask?.inbox_item_id,
    allLinkedInboxes,
    directInboxItem,
  ]);

  const hasCommandApprovalOnly = useMemo(() => {
    if (directInboxId) return false;
    if (!activeWorkItem) return false;
    if (activeChoiceInbox || activeWorkItem.active_ask) return false;
    const pendingInboxes = allLinkedInboxes.filter(
      (inb) => inb.state === 'pending',
    );
    return (
      pendingInboxes.length > 0 &&
      pendingInboxes.every((inb) => isCommandApprovalInboxKind(inb.kind))
    );
  }, [activeChoiceInbox, activeWorkItem, allLinkedInboxes, directInboxId]);

  // 严格按 `activeInboxItem.session_id` 优先 → 回退 `activeWorkItem.session_id` 解析右栏目标会话与锚点（根治 depth=2 错位）
  const activeInboxForSource = directInboxItem ?? activeChoiceInbox;
  const { sessionId: targetSessionId, anchor: resolvedAnchor } = useMemo(
    () =>
      resolveDeckTargetSessionAndAnchor({
        activeInboxItem: activeInboxForSource,
        activeWorkItem,
        comments: mergedComments,
      }),
    [activeInboxForSource, activeWorkItem, mergedComments],
  );

  const { data: targetSession } = useSession(targetSessionId);

  const [transcriptSlice, setTranscriptSlice] =
    useState<TranscriptSliceState>(EMPTY_SLICE);

  // 若加载的会话切片中已存在对应 `source_node_seq` 节点，补全真实 `nodeId` / `runId` 供精准标框
  const primaryAnchor = useMemo<DeckSourceAnchor | null>(() => {
    if (!resolvedAnchor) return null;
    if (
      transcriptSlice.sessionId === resolvedAnchor.sessionId &&
      transcriptSlice.records.length > 0
    ) {
      const exactRec = transcriptSlice.records.find(
        (rec) => rec.seq === resolvedAnchor.seq,
      );
      if (exactRec) {
        return {
          ...resolvedAnchor,
          nodeId: exactRec.node_id?.trim() || resolvedAnchor.nodeId,
          runId: exactRec.run_id ?? resolvedAnchor.runId ?? null,
        };
      }
    }
    return resolvedAnchor;
  }, [resolvedAnchor, transcriptSlice.records, transcriptSlice.sessionId]);

  // 严格提取标量依赖：禁止把每次渲染重建的 `primaryAnchor` 对象引用放入依赖数组，
  // 防止评论提交/SSE 刷新误中止并清空用户已展开的「加载更早 / 加载后续」翻页记录。
  const anchorSessionId = resolvedAnchor?.sessionId ?? null;
  const anchorSeq = resolvedAnchor?.reachable ? resolvedAnchor.seq : null;
  const anchorFetchKey = targetSessionId
    ? `${targetSessionId}:${anchorSessionId ?? ''}:${anchorSeq ?? 'tail'}`
    : 'none';

  useEffect(() => {
    // 无论是否切入无会话卡，始终递增请求序号并中止上下双向旧分页请求，杜绝旧卡滞后回包串台
    const reqSeq = transcriptReqSeqRef.current + 1;
    transcriptReqSeqRef.current = reqSeq;
    earlierPaginationAbortRef.current?.abort();
    earlierPaginationAbortRef.current = null;
    laterPaginationAbortRef.current?.abort();
    laterPaginationAbortRef.current = null;

    if (!shell || !targetSessionId) {
      setTranscriptSlice(EMPTY_SLICE);
      return;
    }

    const controller = new AbortController();

    setTranscriptSlice({
      sessionId: targetSessionId,
      records: [],
      hasEarlier: false,
      hasLater: false,
      loadingEarlier: false,
      loadingLater: false,
      loaded: false,
    });

    const query =
      anchorSeq !== null
        ? { around_seq: anchorSeq, before_limit: 12, after_limit: 12 }
        : { limit: 25 };

    void shell.api
      .records(targetSessionId, query, controller.signal)
      .then((page) => {
        if (
          !mountedRef.current ||
          transcriptReqSeqRef.current !== reqSeq ||
          controller.signal.aborted
        ) {
          return;
        }
        setTranscriptSlice({
          sessionId: targetSessionId,
          records: mergeSessionRecordLines([], page.records),
          hasEarlier: page.has_more_before,
          hasLater: page.has_more_after,
          loadingEarlier: false,
          loadingLater: false,
          loaded: true,
        });
      })
      .catch(() => {
        if (
          !mountedRef.current ||
          transcriptReqSeqRef.current !== reqSeq ||
          controller.signal.aborted
        ) {
          return;
        }
        setTranscriptSlice((prev) => ({
          ...prev,
          sessionId: targetSessionId,
          loaded: true,
        }));
      });

    return () => {
      controller.abort();
    };
  }, [anchorFetchKey, anchorSeq, shell, targetSessionId]);

  const handleLoadEarlierTranscript = useCallback(
    async (sessionId: string) => {
      if (!shell || transcriptSlice.sessionId !== sessionId) return;
      if (transcriptSlice.loadingEarlier) return;
      const firstSeq = transcriptSlice.records[0]?.seq;
      if (firstSeq === undefined) return;

      const reqSeq = transcriptReqSeqRef.current;
      earlierPaginationAbortRef.current?.abort();
      const controller = new AbortController();
      earlierPaginationAbortRef.current = controller;
      setTranscriptSlice((prev) => ({ ...prev, loadingEarlier: true }));
      try {
        const page = await shell.api.records(
          sessionId,
          {
            before_seq: firstSeq,
            limit: 20,
          },
          controller.signal,
        );
        if (
          !mountedRef.current ||
          transcriptReqSeqRef.current !== reqSeq ||
          controller.signal.aborted
        ) {
          return;
        }
        setTranscriptSlice((prev) => ({
          ...prev,
          records: mergeSessionRecordLines(prev.records, page.records),
          hasEarlier: page.has_more_before,
          loadingEarlier: false,
        }));
      } catch (err) {
        if (!mountedRef.current || transcriptReqSeqRef.current !== reqSeq) {
          return;
        }
        if (controller.signal.aborted) {
          // 若同向请求被外部中止且无更新的同向请求接管，确保复原 loadingEarlier 避免按钮永久转圈
          if (earlierPaginationAbortRef.current === controller) {
            setTranscriptSlice((prev) => ({ ...prev, loadingEarlier: false }));
          }
          return;
        }
        setTranscriptSlice((prev) => ({ ...prev, loadingEarlier: false }));
        toast.error(describeError(err, locale).text);
      } finally {
        if (earlierPaginationAbortRef.current === controller) {
          earlierPaginationAbortRef.current = null;
        }
      }
    },
    [locale, shell, transcriptSlice],
  );

  const handleLoadLaterTranscript = useCallback(
    async (sessionId: string) => {
      if (!shell || transcriptSlice.sessionId !== sessionId) return;
      if (transcriptSlice.loadingLater) return;
      const lastSeq = transcriptSlice.records.at(-1)?.seq;
      if (lastSeq === undefined) return;

      const reqSeq = transcriptReqSeqRef.current;
      laterPaginationAbortRef.current?.abort();
      const controller = new AbortController();
      laterPaginationAbortRef.current = controller;
      setTranscriptSlice((prev) => ({ ...prev, loadingLater: true }));
      try {
        const page = await shell.api.records(
          sessionId,
          {
            after_seq: lastSeq,
            limit: 20,
          },
          controller.signal,
        );
        if (
          !mountedRef.current ||
          transcriptReqSeqRef.current !== reqSeq ||
          controller.signal.aborted
        ) {
          return;
        }
        setTranscriptSlice((prev) => ({
          ...prev,
          records: mergeSessionRecordLines(prev.records, page.records),
          hasLater: page.has_more_after,
          loadingLater: false,
        }));
      } catch (err) {
        if (!mountedRef.current || transcriptReqSeqRef.current !== reqSeq) {
          return;
        }
        if (controller.signal.aborted) {
          if (laterPaginationAbortRef.current === controller) {
            setTranscriptSlice((prev) => ({ ...prev, loadingLater: false }));
          }
          return;
        }
        setTranscriptSlice((prev) => ({ ...prev, loadingLater: false }));
        toast.error(describeError(err, locale).text);
      } finally {
        if (laterPaginationAbortRef.current === controller) {
          laterPaginationAbortRef.current = null;
        }
      }
    },
    [locale, shell, transcriptSlice],
  );

  const pendingQuestionPromptForTranscript = useMemo(() => {
    if (currentItemId && queue.answeredIds.includes(currentItemId)) return null;
    if (directInboxItem) {
      if (directInboxItem.state !== 'pending') return null;
      return (
        directInboxItem.title.trim() || directInboxItem.summary.trim() || null
      );
    }
    if (!activeWorkItem || activeWorkItem.status !== 'needs_you') return null;
    if (queue.answeredIds.includes(activeWorkItem.id)) return null;
    return (
      activeWorkItem.active_ask?.question.trim() ||
      activeChoiceInbox?.title.trim() ||
      activeWorkItem.title
    );
  }, [
    activeChoiceInbox?.title,
    activeWorkItem,
    currentItemId,
    directInboxItem,
    queue.answeredIds,
  ]);

  const sourceExcerpt = useMemo<DeckSourceExcerpt | null>(() => {
    if (!targetSessionId) {
      return { state: 'no_session', messages: [] };
    }
    const messages = mapRecordLinesToDeckMessages(
      transcriptSlice.sessionId === targetSessionId
        ? transcriptSlice.records
        : [],
      locale,
      primaryAnchor,
      pendingQuestionPromptForTranscript,
    );
    const state =
      primaryAnchor && !primaryAnchor.reachable
        ? 'retracted'
        : primaryAnchor
          ? 'anchored'
          : 'unanchored';
    const isBotTyping =
      targetSession?.active_run?.status === 'running' ||
      targetSession?.active_run?.status === 'queued';

    return {
      sessionId: targetSessionId,
      sessionTitle:
        targetSession?.title.trim() ||
        (targetSession?.session_kind === 'home'
          ? pick({ zh: '主对话', en: 'Home chat' })
          : pick({ zh: '原会话', en: 'Original session' })),
      state,
      anchor: primaryAnchor,
      messages,
      hasEarlier:
        transcriptSlice.sessionId === targetSessionId &&
        transcriptSlice.hasEarlier,
      hasLater:
        transcriptSlice.sessionId === targetSessionId &&
        transcriptSlice.hasLater,
      loadingEarlier:
        transcriptSlice.sessionId === targetSessionId &&
        transcriptSlice.loadingEarlier,
      loadingLater:
        transcriptSlice.sessionId === targetSessionId &&
        transcriptSlice.loadingLater,
      isBotTyping,
    };
  }, [
    locale,
    pendingQuestionPromptForTranscript,
    pick,
    primaryAnchor,
    targetSession,
    targetSessionId,
    transcriptSlice,
  ]);

  const currentSubmitState =
    currentItemId && Object.hasOwn(submitStateByItem, currentItemId)
      ? submitStateByItem[currentItemId]
      : undefined;

  const isEffectivelyWaiting =
    ((directInboxItem !== null && directInboxItem.state === 'pending') ||
      activeWorkItem?.status === 'needs_you') &&
    !(currentItemId && queue.answeredIds.includes(currentItemId)) &&
    currentSubmitState?.phase !== 'conflict';
  const clockNow = useNow(isEffectivelyWaiting, 60_000);

  const currentDeckItem = useMemo<DeckItem | null>(() => {
    if (directInboxId) {
      if (!directInboxItem || !currentItemId) return null;
      return buildLiveInboxDeckItem({
        targetId: currentItemId,
        inboxItem: directInboxItem,
        linkedWorkItem: activeWorkItem,
        comments: mergedComments,
        botsById,
        sourceExcerpt,
        locale,
        clockNow,
        submitPhase: currentSubmitState?.phase ?? 'idle',
        errorMessage: currentSubmitState?.errorMessage ?? null,
        conflictResolution: currentSubmitState?.conflictResolution ?? null,
        resolvedAnswer: currentSubmitState?.resolvedAnswer ?? null,
        localNotes: currentSubmitState?.localNotes ?? [],
      });
    }
    if (!activeWorkItem) return null;
    return buildLiveDeckItem({
      item: activeWorkItem,
      comments: mergedComments,
      activeChoiceInbox,
      hasCommandApprovalOnly,
      botsById,
      sourceExcerpt,
      locale,
      clockNow,
      submitPhase: currentSubmitState?.phase ?? 'idle',
      errorMessage: currentSubmitState?.errorMessage ?? null,
      conflictResolution: currentSubmitState?.conflictResolution ?? null,
      resolvedAnswer: currentSubmitState?.resolvedAnswer ?? null,
      localNotes: currentSubmitState?.localNotes ?? [],
    });
  }, [
    activeChoiceInbox,
    activeWorkItem,
    botsById,
    clockNow,
    currentItemId,
    currentSubmitState,
    directInboxId,
    directInboxItem,
    hasCommandApprovalOnly,
    locale,
    mergedComments,
    sourceExcerpt,
  ]);

  // 构造队列对齐集合：限定在锁定队列 +（非 scoped 模式下）全量跨 Bot 待处理集合
  const queuePoolItems = useMemo<DeckItem[]>(() => {
    const byId = new Map<string, DeckItem>();
    for (const attItem of attentionDeckItems) {
      if (scopedQueue && !queue.lockedOrder.includes(attItem.id)) continue;
      byId.set(attItem.id, attItem);
    }
    if (currentDeckItem) {
      byId.set(currentDeckItem.id, currentDeckItem);
    }
    // 对已锁定但尚未从 attention 读到的占位 ID，维持轻量占位防被误裁
    for (const lockedId of queue.lockedOrder) {
      if (byId.has(lockedId)) continue;
      const fallback = attentionDeckItems.find((a) => a.id === lockedId);
      if (fallback) {
        byId.set(lockedId, fallback);
      }
    }
    return Array.from(byId.values());
  }, [attentionDeckItems, currentDeckItem, queue.lockedOrder, scopedQueue]);

  const reconciledQueue = useMemo(
    () => reconcileDeckQueue(queue, queuePoolItems),
    [queue, queuePoolItems],
  );
  const queueProgress = useMemo(
    () => getDeckQueueProgress(reconciledQueue, queuePoolItems),
    [queuePoolItems, reconciledQueue],
  );
  const nextItemId = useMemo(
    () => getNextDeckItemId(reconciledQueue, queuePoolItems),
    [queuePoolItems, reconciledQueue],
  );
  const nextItemPreview = useMemo(() => {
    if (!nextItemId) return null;
    const found =
      queuePoolItems.find((item) => item.id === nextItemId) ??
      attentionDeckItems.find((item) => item.id === nextItemId);
    return found ? { id: found.id, title: found.title } : null;
  }, [attentionDeckItems, nextItemId, queuePoolItems]);

  const isAnswered = Boolean(
    currentItemId && queue.answeredIds.includes(currentItemId),
  );
  const latestQueueRef = useRef(queue);
  const latestQueuePoolRef = useRef(queuePoolItems);
  useLayoutEffect(() => {
    latestQueueRef.current = queue;
    latestQueuePoolRef.current = queuePoolItems;
  }, [queue, queuePoolItems]);
  const isReviewingNonNeedsYouAlone =
    currentDeckItem !== null &&
    currentDeckItem.status !== 'needs_you' &&
    queueProgress.remainingOthersCount === 0;

  const currentDraft = useMemo(
    () => readDeckDraft(drafts, currentItemId),
    [currentItemId, drafts],
  );

  const handleDraftChange = useCallback(
    (itemId: string, nextDraft: DeckDraftRecord) => {
      setDrafts(savePersistedDeckDraft(itemId, nextDraft));
    },
    [],
  );

  const handleSelectItem = useCallback(
    (targetItemId: string) => {
      if (!targetItemId || targetItemId === currentItemId) return;
      const nextOrder = queue.lockedOrder.includes(targetItemId)
        ? queue.lockedOrder
        : [...queue.lockedOrder, targetItemId];
      setQueue((prev) => ({
        ...prev,
        lockedOrder: prev.lockedOrder.includes(targetItemId)
          ? prev.lockedOrder
          : [...prev.lockedOrder, targetItemId],
        currentItemId: targetItemId,
      }));
      onSyncStoreItem(targetItemId, nextOrder);
    },
    [currentItemId, onSyncStoreItem, queue.lockedOrder],
  );

  const handleNextItem = useCallback(() => {
    const nextId = getNextDeckItemId(queue, queuePoolItems);
    const nextSkipped =
      queue.currentItemId && !queue.answeredIds.includes(queue.currentItemId)
        ? [...new Set([...queue.skippedIds, queue.currentItemId])]
        : queue.skippedIds;
    setQueue((prev) => ({
      ...prev,
      currentItemId: nextId,
      skippedIds: nextSkipped,
    }));
    if (nextId) {
      onSyncStoreItem(nextId, queue.lockedOrder);
    }
  }, [onSyncStoreItem, queue, queuePoolItems]);

  const setItemSubmitState = useCallback(
    (itemId: string, updater: (prev: ItemSubmitState) => ItemSubmitState) => {
      setSubmitStateByItem((prev) => {
        const base: ItemSubmitState = Object.hasOwn(prev, itemId)
          ? (prev[itemId] ?? {
              phase: 'idle',
              errorMessage: null,
              conflictResolution: null,
              resolvedAnswer: null,
              localNotes: [],
            })
          : {
              phase: 'idle',
              errorMessage: null,
              conflictResolution: null,
              resolvedAnswer: null,
              localNotes: [],
            };
        return { ...prev, [itemId]: updater(base) };
      });
    },
    [],
  );

  const persistCommentWithFallback = useCallback(
    async (params: {
      itemId: string;
      body: string;
      attachmentUris: readonly string[];
      fallbackNames: string;
      plain: boolean;
      idempotencyKey: string;
    }) => {
      if (!shell) return;
      try {
        await shell.api.createWorkItemComment(
          params.itemId,
          {
            body: params.body,
            author_kind: 'user',
            attachments: [...params.attachmentUris],
            plain: params.plain,
          },
          { idempotencyKey: params.idempotencyKey },
        );
      } catch (firstErr) {
        if (
          firstErr instanceof ApiError &&
          firstErr.status === 422 &&
          firstErr.code === 'common.validation_error' &&
          params.body === '' &&
          params.fallbackNames
        ) {
          await shell.api.createWorkItemComment(
            params.itemId,
            {
              body: params.fallbackNames,
              author_kind: 'user',
              attachments: [...params.attachmentUris],
              plain: params.plain,
            },
            { idempotencyKey: `${params.idempotencyKey}-nonempty` },
          );
        } else {
          throw firstErr;
        }
      }
    },
    [shell],
  );

  // 附件上传（独立错误通道，绝不覆盖表单提交错误态；同时服务 📎 选择、Cmd+V 贴图与拖拽上传）
  const handleTriggerUpload = useCallback(
    (itemId: string, slot: 'decision' | 'followUp') => {
      pendingUploadTargetRef.current = { itemId, slot };
      setUploadErrorByItem((prev) => ({ ...prev, [itemId]: null }));
      fileInputRef.current?.click();
    },
    [],
  );

  const uploadAttachmentFiles = useCallback(
    async (
      itemId: string,
      slot: 'decision' | 'followUp',
      files: readonly File[],
    ) => {
      if (files.length === 0 || !shell || !itemId) return;

      const parsedUploadTarget = parseDeckTargetId(itemId);
      const uploadWorkItemId =
        parsedUploadTarget?.kind === 'work_item' ? itemId : effectiveWorkItemId;
      if (!uploadWorkItemId) {
        const missingWorkItemMsg = pick({
          zh: '当前待拍板事项未关联工作项，暂不支持上传附件。',
          en: 'This item is not linked to a work item and does not support attachments.',
        });
        if (slot === 'decision') {
          setUploadErrorByItem((prev) => ({
            ...prev,
            [itemId]: missingWorkItemMsg,
          }));
        } else {
          toast.error(missingWorkItemMsg);
        }
        return;
      }

      const { valid, rejected } = validateAttachmentFiles(files);
      const firstRejected = rejected[0];
      const validationError = firstRejected
        ? translate(
            locale,
            firstRejected.reason === 'empty'
              ? 'approvals.attachmentEmpty'
              : 'approvals.attachmentTooLarge',
            { name: firstRejected.file.name || 'attachment.bin' },
          )
        : null;

      if (valid.length === 0) {
        if (validationError) {
          if (slot === 'decision') {
            setUploadErrorByItem((prev) => ({
              ...prev,
              [itemId]: validationError,
            }));
          } else {
            toast.error(validationError);
          }
        }
        return;
      }

      setUploadingSlotByItem((prev) => ({ ...prev, [itemId]: slot }));
      setUploadErrorByItem((prev) => ({ ...prev, [itemId]: null }));

      const added: DeckUploadedAttachment[] = [];
      let errorText: string | null = validationError;
      try {
        for (const file of valid) {
          const dataBase64 = await readFileAsBase64(file);
          const contentType = file.type || 'application/octet-stream';
          const filename = file.name || 'attachment.bin';
          const res =
            await shell.api.requestJson<WorkItemAttachmentUploadResponse>(
              'POST',
              `/v1/items/${encodeURIComponent(uploadWorkItemId)}/attachments`,
              {
                body: {
                  filename,
                  content_type: contentType,
                  data_base64: dataBase64,
                },
                headers: { 'Idempotency-Key': createIdempotencyKey() },
              },
            );
          added.push({
            id: res.uri,
            uri: res.uri,
            name: res.filename || filename,
            kind: 'file',
            removable: true,
          });
        }
      } catch (err) {
        errorText = describeError(err, locale).text;
      } finally {
        if (mountedRef.current) {
          // 多文件上传遇后续文件失败时，始终保留已上传成功的附件不丢弃
          if (added.length > 0) {
            setDrafts((prev) => {
              const current = readDeckDraft(prev, itemId);
              const updatedDraft: DeckDraftRecord =
                slot === 'decision'
                  ? {
                      ...current,
                      attachments: [...current.attachments, ...added],
                    }
                  : {
                      ...current,
                      followUpAttachments: [
                        ...current.followUpAttachments,
                        ...added,
                      ],
                    };
              return savePersistedDeckDraft(itemId, updatedDraft);
            });
          }
          if (errorText) {
            if (slot === 'decision') {
              setUploadErrorByItem((prev) => ({
                ...prev,
                [itemId]: errorText,
              }));
            } else {
              toast.error(errorText);
            }
          }
          setUploadingSlotByItem((prev) => ({ ...prev, [itemId]: null }));
        }
      }
    },
    [effectiveWorkItemId, locale, pick, shell],
  );

  const handleFileInputChange = useCallback(
    async (event: ChangeEvent<HTMLInputElement>) => {
      const files = event.target.files ? Array.from(event.target.files) : [];
      event.target.value = '';
      const target =
        pendingUploadTargetRef.current ??
        (currentItemId
          ? {
              itemId: currentItemId,
              slot:
                currentDeckItem?.status === 'needs_you' && !isAnswered
                  ? ('decision' as const)
                  : ('followUp' as const),
            }
          : null);
      pendingUploadTargetRef.current = null;
      if (!target) return;
      await uploadAttachmentFiles(target.itemId, target.slot, files);
    },
    [currentDeckItem?.status, currentItemId, isAnswered, uploadAttachmentFiles],
  );

  // 提交决策 / 只补充（支持原子 resolveInboxItem attachments[] + 409 刷新 + 失败保稿重试 + 并发互斥）
  const handleDecisionSubmit = useCallback(
    async (itemId: string, payload: DecisionSubmitPayload) => {
      if (!shell) return;
      if (inFlightDecisionItemsRef.current.has(itemId)) return;
      const uploadingSlot = Object.hasOwn(uploadingSlotByItem, itemId)
        ? uploadingSlotByItem[itemId]
        : null;
      if (uploadingSlot === 'decision') return;

      const trimmedText = payload.text.trim();
      const attachmentUris = getUploadedAttachmentUris(payload.attachments);
      const attachmentNames = payload.attachments
        .map((att) => att.name)
        .join(', ');

      inFlightDecisionItemsRef.current.add(itemId);
      try {
        // 1. 「只补充」模式：plain: true 评论，不改变 needs_you 状态、不唤醒 Bot
        if (payload.mode === 'note') {
          const commentWorkItemId =
            parseDeckTargetId(itemId)?.kind === 'work_item'
              ? itemId
              : effectiveWorkItemId;
          if (!commentWorkItemId) return;
          const fingerprint = buildDecisionIdempotencyFingerprint([
            'note',
            commentWorkItemId,
            trimmedText,
            attachmentUris,
          ]);
          const existingIdem = idempotencyMapRef.current.get(itemId);
          const idemKey =
            existingIdem && existingIdem.fingerprint === fingerprint
              ? existingIdem.key
              : createIdempotencyKey();
          idempotencyMapRef.current.set(itemId, { fingerprint, key: idemKey });

          setItemSubmitState(itemId, (prev) => ({
            ...prev,
            phase: 'submitting',
            errorMessage: null,
          }));
          try {
            await persistCommentWithFallback({
              itemId: commentWorkItemId,
              body: trimmedText,
              attachmentUris,
              fallbackNames: attachmentNames,
              plain: true,
              idempotencyKey: idemKey,
            });
            if (!mountedRef.current) return;
            idempotencyMapRef.current.delete(itemId);

            setDrafts((prev) => {
              const cur = readDeckDraft(prev, itemId);
              return savePersistedDeckDraft(itemId, {
                ...cur,
                text: '',
                attachments: [],
              });
            });
            setItemSubmitState(itemId, (prev) => ({
              ...prev,
              phase: 'idle',
              errorMessage: null,
              localNotes: [
                ...prev.localNotes,
                {
                  id: `note-${Date.now()}-${prev.localNotes.length + 1}`,
                  author: pick({ zh: '我', en: 'You' }),
                  text: trimmedText || attachmentNames,
                  timestampLabel: pick({ zh: '刚刚', en: 'Just now' }),
                },
              ],
            }));
            invalidateWorkItemQueries(queryClient, commentWorkItemId);
          } catch (err) {
            if (!mountedRef.current) return;
            if (isIdempotencyConflictError(err)) {
              idempotencyMapRef.current.delete(itemId);
            }
            setItemSubmitState(itemId, (prev) => ({
              ...prev,
              phase: 'error',
              errorMessage: describeError(err, locale).text,
            }));
          }
          return;
        }

        // 2. 「决定」模式：支持工作项绑定的 choice 与并发/独立 `inbox:<id>` choice
        const parsedSubmitTarget = parseDeckTargetId(itemId);
        const targetWorkItem =
          parsedSubmitTarget?.kind === 'work_item' &&
          activeWorkItem?.id === itemId
            ? activeWorkItem
            : parsedSubmitTarget?.kind === 'inbox'
              ? activeWorkItem
              : null;

        let inboxToResolve: InboxItem | null = null;
        if (parsedSubmitTarget?.kind === 'inbox') {
          if (
            directInboxItem &&
            directInboxItem.id === parsedSubmitTarget.inboxItemId &&
            directInboxItem.kind === 'choice'
          ) {
            inboxToResolve = directInboxItem;
          }
        } else {
          if (!targetWorkItem) return;
          const targetAskInboxId =
            targetWorkItem.active_ask?.inbox_item_id ?? null;
          const targetPendingInboxIds = targetWorkItem.pending_inbox_ids;
          const isInboxOwnedByTarget = (inb: InboxItem): boolean => {
            if (inb.kind !== 'choice') return false;
            if (targetAskInboxId && inb.id === targetAskInboxId) return true;
            if (targetPendingInboxIds.includes(inb.id)) return true;
            return extractLinkedWorkItemId(inb.payload) === itemId;
          };
          if (activeChoiceInbox && isInboxOwnedByTarget(activeChoiceInbox)) {
            inboxToResolve = activeChoiceInbox;
          }
        }

        const targetAskInboxId =
          parsedSubmitTarget?.kind === 'inbox'
            ? parsedSubmitTarget.inboxItemId
            : (targetWorkItem?.active_ask?.inbox_item_id ?? null);
        const targetPendingInboxIds = targetWorkItem?.pending_inbox_ids ?? [];

        setItemSubmitState(itemId, (prev) => ({
          ...prev,
          phase: 'submitting',
          errorMessage: null,
        }));

        try {
          // 冷加载保护：若详情已含 active_ask.inbox_item_id 或 pending_inbox_ids 但收件箱查询尚未返回，
          // 显式按 ID 补拉对应 choice inbox，绝不跌入 /comments 丢弃 selected_option_ids。
          if (
            !inboxToResolve &&
            (targetAskInboxId || targetPendingInboxIds.length > 0)
          ) {
            if (targetAskInboxId) {
              const hydrated = await shell.api.getInboxItem(targetAskInboxId);
              if (!mountedRef.current) return;
              if (hydrated.kind === 'choice') {
                inboxToResolve = hydrated;
              }
            } else {
              for (const candidateId of targetPendingInboxIds) {
                const hydrated = await shell.api.getInboxItem(candidateId);
                if (!mountedRef.current) return;
                if (
                  hydrated.kind === 'choice' &&
                  hydrated.state === 'pending'
                ) {
                  inboxToResolve = hydrated;
                  break;
                }
              }
            }
          }

          if (
            !inboxToResolve &&
            (targetAskInboxId || payload.selectedOptionIds.length > 0)
          ) {
            setItemSubmitState(itemId, (prev) => ({
              ...prev,
              phase: 'error',
              errorMessage: pick({
                zh: '当前待决问题尚未同步完成，请重试提交。',
                en: 'Decision details are still syncing. Please retry.',
              }),
            }));
            return;
          }

          const fingerprint = buildDecisionIdempotencyFingerprint([
            'decide',
            itemId,
            inboxToResolve?.id ?? 'comment',
            inboxToResolve?.revision ?? null,
            payload.selectedOptionIds,
            trimmedText,
            attachmentUris,
          ]);
          const existingIdem = idempotencyMapRef.current.get(itemId);
          const idemKey =
            existingIdem && existingIdem.fingerprint === fingerprint
              ? existingIdem.key
              : createIdempotencyKey();
          idempotencyMapRef.current.set(itemId, { fingerprint, key: idemKey });

          const effectiveNote =
            trimmedText ||
            (payload.selectedOptionIds.length === 0 && attachmentNames
              ? attachmentNames
              : '');

          let answerSummary = effectiveNote;

          if (inboxToResolve) {
            const resolveBody: InboxResolveRequest = {
              kind: 'choice',
              decision: 'selected',
              decided_via: 'app',
              expected_revision: inboxToResolve.revision,
              ...(payload.selectedOptionIds.length > 0
                ? { selected_option_ids: payload.selectedOptionIds }
                : {}),
              ...(effectiveNote ? { note: effectiveNote } : {}),
              ...(attachmentUris.length > 0
                ? { attachments: attachmentUris }
                : {}),
            };

            const result = await shell.resolveInboxItem(
              inboxToResolve.id,
              resolveBody,
              idemKey,
            );
            if (!mountedRef.current) return;
            idempotencyMapRef.current.delete(itemId);

            if (
              'already_resolved' in result &&
              (result as { already_resolved?: boolean }).already_resolved ===
                true
            ) {
              const conflictInfo = extractDeckConflictResolution(
                result.item,
                locale,
              );
              setDrafts(removePersistedDeckDraft(itemId));
              setItemSubmitState(itemId, (prev) => ({
                ...prev,
                phase: 'conflict',
                errorMessage: null,
                conflictResolution: conflictInfo,
              }));
              setQueue((prev) => ({
                ...prev,
                answeredIds: prev.answeredIds.includes(itemId)
                  ? prev.answeredIds
                  : [...prev.answeredIds, itemId],
              }));
              const resolvedWorkItemId =
                parseDeckTargetId(itemId)?.kind === 'work_item'
                  ? itemId
                  : effectiveWorkItemId;
              if (resolvedWorkItemId) {
                invalidateWorkItemQueries(queryClient, resolvedWorkItemId);
              } else {
                void queryClient.invalidateQueries({
                  queryKey: workItemQueryKeys.all(),
                });
              }
              void queryClient.invalidateQueries({
                queryKey: ['inbox'],
              });
              return;
            }

            const resolvedFromServer = formatChoiceAnswerLabel(
              result.item,
              approvalStatusOf(result.item),
              locale,
            );
            const selectedLabels = formatSelectedOptionLabels(
              payload.selectedOptionIds,
              currentDeckItem?.question?.options ?? [],
              locale,
            );
            answerSummary =
              resolvedFromServer ??
              ([selectedLabels, effectiveNote].filter(Boolean).join(' · ') ||
                pick({ zh: '已提交决定', en: 'Decision submitted' }));
          } else {
            // 无关联 choice inbox 的开放式 needs_you 任务：通过 plain: false 唤醒评论提交答复
            await persistCommentWithFallback({
              itemId,
              body: effectiveNote,
              attachmentUris,
              fallbackNames: attachmentNames,
              plain: false,
              idempotencyKey: idemKey,
            });
            if (!mountedRef.current) return;
            idempotencyMapRef.current.delete(itemId);
            answerSummary =
              effectiveNote ||
              pick({ zh: '已提交决定', en: 'Decision submitted' });
          }

          setDrafts(removePersistedDeckDraft(itemId));
          setItemSubmitState(itemId, (prev) => ({
            ...prev,
            phase: 'idle',
            errorMessage: null,
            resolvedAnswer: answerSummary,
          }));
          setQueue((prev) => ({
            ...prev,
            answeredIds: prev.answeredIds.includes(itemId)
              ? prev.answeredIds
              : [...prev.answeredIds, itemId],
          }));
          if (effectiveWorkItemId) {
            invalidateWorkItemQueries(queryClient, effectiveWorkItemId);
          } else {
            void queryClient.invalidateQueries({
              queryKey: workItemQueryKeys.all(),
            });
          }
          void queryClient.invalidateQueries({ queryKey: ['inbox'] });
        } catch (err) {
          if (!mountedRef.current) return;
          if (isIdempotencyConflictError(err)) {
            // 幂等键载荷不匹配：清掉旧键并保留草稿进入可重试错误态，绝不误判为他端已答
            idempotencyMapRef.current.delete(itemId);
            setItemSubmitState(itemId, (prev) => ({
              ...prev,
              phase: 'error',
              errorMessage: describeError(err, locale).text,
            }));
            return;
          }
          if (isDeckConflictError(err)) {
            idempotencyMapRef.current.delete(itemId);
            setDrafts(removePersistedDeckDraft(itemId));
            setItemSubmitState(itemId, (prev) => ({
              ...prev,
              phase: 'conflict',
              errorMessage: null,
            }));
            setQueue((prev) => ({
              ...prev,
              answeredIds: prev.answeredIds.includes(itemId)
                ? prev.answeredIds
                : [...prev.answeredIds, itemId],
            }));
            void queryClient.invalidateQueries({ queryKey: ['inbox'] });
            const conflictWorkItemId =
              parseDeckTargetId(itemId)?.kind === 'work_item'
                ? itemId
                : effectiveWorkItemId;
            if (conflictWorkItemId) {
              invalidateWorkItemQueries(queryClient, conflictWorkItemId);
            } else {
              void queryClient.invalidateQueries({
                queryKey: workItemQueryKeys.all(),
              });
            }
            if (inboxToResolve) {
              void shell.api
                .getInboxItem(inboxToResolve.id)
                .then((latest) => {
                  if (!mountedRef.current) return;
                  setItemSubmitState(itemId, (prev) => ({
                    ...prev,
                    conflictResolution: extractDeckConflictResolution(
                      latest,
                      locale,
                    ),
                  }));
                })
                .catch(() => undefined);
            }
            return;
          }
          setItemSubmitState(itemId, (prev) => ({
            ...prev,
            phase: 'error',
            errorMessage: describeError(err, locale).text,
          }));
        }
      } finally {
        inFlightDecisionItemsRef.current.delete(itemId);
      }
    },
    [
      activeChoiceInbox,
      activeWorkItem,
      currentDeckItem?.question?.options,
      directInboxItem,
      effectiveWorkItemId,
      locale,
      persistCommentWithFallback,
      pick,
      queryClient,
      setItemSubmitState,
      shell,
      uploadingSlotByItem,
    ],
  );

  // 5 类非 `choice` 阻塞卡（`cmd`/`bot_offer`/`soul_edit`/`memory_candidate`/`fail`）统一走标准 `decision` 决议
  const handleInboxResolve = useCallback(
    async (payload: DeckInboxResolutionPayload) => {
      if (!shell || !currentItemId) return;
      const targetId = currentItemId;
      if (inFlightInboxResolveRef.current.has(targetId)) return;

      const targetInbox =
        directInboxItem?.id === payload.inboxItemId
          ? directInboxItem
          : (attention.pendingInbox.find((i) => i.id === payload.inboxItemId) ??
            null);

      inFlightInboxResolveRef.current.add(targetId);
      setItemSubmitState(targetId, (prev) => ({
        ...prev,
        phase: 'submitting',
        errorMessage: null,
      }));

      try {
        const resolveBody: InboxResolveRequest = {
          kind: payload.kind,
          decision: payload.decision,
          decided_via: 'app',
          ...(payload.kind === 'cmd' ? { remember_scope: 'once' } : {}),
          ...(targetInbox ? { expected_revision: targetInbox.revision } : {}),
          ...(targetInbox?.args_hash
            ? { expected_args_hash: targetInbox.args_hash }
            : {}),
          ...(payload.kind === 'memory_candidate' &&
          payload.decision === 'edit_accept' &&
          payload.editedBody !== undefined
            ? { edited_body: payload.editedBody }
            : {}),
        };

        await shell.resolveInboxItem(
          payload.inboxItemId,
          resolveBody,
          createIdempotencyKey(),
        );
        if (!mountedRef.current) return;

        const receiptLabel = (() => {
          const isEn = locale === 'en';
          switch (payload.decision) {
            case 'allow':
              return isEn ? 'Approved' : '已批准';
            case 'deny':
              return isEn ? 'Denied' : '已拒绝';
            case 'dismiss':
              return isEn ? 'Dismissed' : '已忽略';
            case 'accept':
              return isEn ? 'Promoted to memory' : '已晋升写入记忆';
            case 'edit_accept':
              return isEn ? 'Edited & promoted' : '已微调并晋升写入记忆';
            case 'reject':
              return isEn ? 'Ignored candidate' : '已忽略候选';
            case 'retry':
              return isEn ? 'Retry scheduled' : '已发起重试运行';
            case 'mark_handled':
            case 'ignore':
              return isEn ? 'Acknowledged' : '已标记已知晓';
            default:
              return isEn ? 'Resolved' : '已处理';
          }
        })();

        setItemSubmitState(targetId, (prev) => ({
          ...prev,
          phase: 'idle',
          errorMessage: null,
          resolvedAnswer: receiptLabel,
        }));
        setQueue((prev) => ({
          ...prev,
          answeredIds: prev.answeredIds.includes(targetId)
            ? prev.answeredIds
            : [...prev.answeredIds, targetId],
        }));

        void queryClient.invalidateQueries({ queryKey: ['inbox'] });
        void queryClient.invalidateQueries({ queryKey: queryKeys.bots() });
        void queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });
        if (targetInbox?.bot_id) {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botSoul(targetInbox.bot_id),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botMemory(targetInbox.bot_id),
          });
          void queryClient.invalidateQueries({
            queryKey: queryKeys.botMemoryIndex(targetInbox.bot_id),
          });
        }
        if (targetSessionId) {
          void queryClient.invalidateQueries({
            queryKey: queryKeys.transcript(targetSessionId),
          });
        }
      } catch (err) {
        if (!mountedRef.current) return;
        if (isDeckConflictError(err)) {
          setItemSubmitState(targetId, (prev) => ({
            ...prev,
            phase: 'conflict',
            errorMessage: null,
            resolvedAnswer: pick({
              zh: '已在其他设备完成处理',
              en: 'Resolved elsewhere',
            }),
          }));
          setQueue((prev) => ({
            ...prev,
            answeredIds: prev.answeredIds.includes(targetId)
              ? prev.answeredIds
              : [...prev.answeredIds, targetId],
          }));
          void queryClient.invalidateQueries({ queryKey: ['inbox'] });
          void queryClient.invalidateQueries({
            queryKey: workItemQueryKeys.all(),
          });
          return;
        }
        setItemSubmitState(targetId, (prev) => ({
          ...prev,
          phase: 'error',
          errorMessage: describeError(err, locale).text,
        }));
      } finally {
        inFlightInboxResolveRef.current.delete(targetId);
      }
    },
    [
      attention.pendingInbox,
      currentItemId,
      directInboxItem,
      locale,
      pick,
      queryClient,
      setItemSubmitState,
      shell,
      targetSessionId,
    ],
  );

  // 非待决「接着说」唤醒 / 静默评论
  const handleFollowUpSubmit = useCallback(
    async (
      itemId: string,
      payload: {
        text: string;
        attachments: DecisionAttachment[];
        wakeBot: boolean;
      },
    ) => {
      if (!shell) return;
      const trimmed = payload.text.trim();
      const attachmentUris = getUploadedAttachmentUris(payload.attachments);
      const attachmentNames = payload.attachments
        .map((att) => att.name)
        .join(', ');
      if (!trimmed && attachmentUris.length === 0) return;

      try {
        await persistCommentWithFallback({
          itemId,
          body: trimmed,
          attachmentUris,
          fallbackNames: attachmentNames,
          plain: !payload.wakeBot,
          idempotencyKey: createIdempotencyKey(),
        });
        if (!mountedRef.current) return;
        setDrafts((prev) => {
          const cur = readDeckDraft(prev, itemId);
          return savePersistedDeckDraft(itemId, {
            ...cur,
            followUpText: '',
            followUpAttachments: [],
          });
        });
        invalidateWorkItemQueries(queryClient, itemId);
      } catch (err) {
        throw new Error(describeError(err, locale).text, { cause: err });
      }
    },
    [locale, persistCommentWithFallback, queryClient, shell],
  );

  // 右上角 `⋯` 溢出菜单：改状态 / 填原因强制完成或取消 / 转交 owner_bot_id / 删除（按 itemId 互斥防连击）
  const handleOverflowAction = useCallback(
    async (action: DeckOverflowAction) => {
      if (!shell) return;
      const itemId = action.itemId;
      if (inFlightOverflowItemsRef.current.has(itemId)) return;
      const expectedRevision =
        detailQuery.data?.id === itemId
          ? detailQuery.data.revision
          : activeWorkItem?.id === itemId
            ? activeWorkItem.revision
            : undefined;

      inFlightOverflowItemsRef.current.add(itemId);
      try {
        if (action.type === 'delete') {
          await shell.api.deleteWorkItem(itemId, true);
          if (!mountedRef.current) return;
          setDrafts(removePersistedDeckDraft(itemId));
          invalidateWorkItemQueries(queryClient, itemId);
          void queryClient.invalidateQueries({ queryKey: ['inbox'] });
          toast.success(pick({ zh: '已删除任务', en: 'Task deleted' }));

          // 基于最新状态核对归属：若在途期间用户已切到另一张卡，仅摘除被删项而不误关/误切当前卡
          const latestQueue = latestQueueRef.current;
          const remainingPool = latestQueuePoolRef.current.filter(
            (i) => i.id !== itemId,
          );
          const nextLockedOrder = latestQueue.lockedOrder.filter(
            (id) => id !== itemId,
          );
          const nextAnsweredIds = latestQueue.answeredIds.filter(
            (id) => id !== itemId,
          );
          const nextSkippedIds = latestQueue.skippedIds.filter(
            (id) => id !== itemId,
          );

          if (latestQueue.currentItemId !== itemId) {
            const preservedCurrentId = latestQueue.currentItemId;
            setQueue({
              lockedOrder: nextLockedOrder,
              currentItemId: preservedCurrentId,
              answeredIds: nextAnsweredIds,
              skippedIds: nextSkippedIds,
            });
            if (preservedCurrentId) {
              onSyncStoreItem(preservedCurrentId, nextLockedOrder);
            }
            return;
          }

          const prunedQueue: DeckQueueState = {
            lockedOrder: nextLockedOrder,
            currentItemId: null,
            answeredIds: nextAnsweredIds,
            skippedIds: nextSkippedIds,
          };
          const nextId = getNextDeckItemId(prunedQueue, remainingPool);
          if (nextId) {
            onSyncStoreItem(nextId, prunedQueue.lockedOrder);
            setQueue({ ...prunedQueue, currentItemId: nextId });
          } else {
            onClose();
          }
          return;
        }

        if (action.type === 'set_status') {
          await shell.api.patchWorkItem(itemId, {
            status: action.status,
            expected_revision: expectedRevision,
          });
        } else if (action.type === 'force_complete') {
          await shell.api.patchWorkItem(itemId, {
            status: 'done',
            force: true,
            force_reason: action.reason,
            expected_revision: expectedRevision,
          });
        } else if (action.type === 'force_cancel') {
          await shell.api.patchWorkItem(itemId, {
            status: 'cancelled',
            force: true,
            force_reason: action.reason,
            expected_revision: expectedRevision,
          });
        } else {
          await shell.api.patchWorkItem(itemId, {
            owner_bot_id: action.targetBotId,
            expected_revision: expectedRevision,
          });
        }

        if (!mountedRef.current) return;
        invalidateWorkItemQueries(queryClient, itemId);
        void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
        void queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.detail(itemId),
        });
      } catch (err) {
        if (!mountedRef.current) return;
        if (isDeckConflictError(err)) {
          toast.warning(
            pick({
              zh: '工作项已被更新，已自动刷新最新状态。',
              en: 'Work item changed concurrently; refreshed.',
            }),
          );
          invalidateWorkItemQueries(queryClient, itemId);
        } else {
          toast.error(describeError(err, locale).text);
        }
      } finally {
        inFlightOverflowItemsRef.current.delete(itemId);
      }
    },
    [
      activeWorkItem,
      detailQuery.data,
      locale,
      onClose,
      onSyncStoreItem,
      pick,
      queryClient,
      shell,
    ],
  );

  // 点击「回到原话 / 打开会话」：关闭一叠并切入原会话
  const handleJumpToSource = useCallback(
    (sessionId: string, _anchor: DeckSourceAnchor | null) => {
      onClose();
      onNavigate(paths.session.getHref(sessionId));
    },
    [onClose, onNavigate],
  );

  const handleOpenAttachment = useCallback(
    (att: DeckAttachment | DecisionAttachment) => {
      const safeHref = 'href' in att ? isSafeExternalUrl(att.href) : undefined;
      if (safeHref) {
        window.open(safeHref, '_blank', 'noopener,noreferrer');
      }
    },
    [],
  );

  const handleOpenSwarmLink = useCallback(
    (link: DeckSwarmLink) => {
      if (link.targetItemId) {
        handleSelectItem(link.targetItemId);
        return;
      }
      if (link.sessionId) {
        onClose();
        onNavigate(paths.session.getHref(link.sessionId));
      }
    },
    [handleSelectItem, onClose, onNavigate],
  );

  const activePrimaryQuery = directInboxId ? directInboxQuery : detailQuery;
  const isLoadingColdItem =
    Boolean(currentItemId) &&
    !currentDeckItem &&
    !activePrimaryQuery.isError &&
    (activePrimaryQuery.isPending || activePrimaryQuery.isFetching || !shell);
  const loadErrorMessage =
    Boolean(currentItemId) && !currentDeckItem && activePrimaryQuery.isError
      ? describeError(activePrimaryQuery.error, locale).text
      : null;

  const activeUploadingSlot =
    currentItemId && Object.hasOwn(uploadingSlotByItem, currentItemId)
      ? uploadingSlotByItem[currentItemId]
      : null;
  const decisionUploading = activeUploadingSlot === 'decision';
  const followUpUploading = activeUploadingSlot === 'followUp';
  const decisionUploadError =
    (currentItemId && Object.hasOwn(uploadErrorByItem, currentItemId)
      ? uploadErrorByItem[currentItemId]
      : null) ?? null;

  return (
    <>
      {shell && (
        <input
          ref={fileInputRef}
          type="file"
          multiple
          tabIndex={-1}
          aria-hidden="true"
          data-testid="deck-attachment-file-input"
          className="hidden"
          onChange={(event) => {
            void handleFileInputChange(event);
          }}
        />
      )}
      <DeckDialog
        open
        item={currentDeckItem}
        loading={isLoadingColdItem}
        loadErrorMessage={loadErrorMessage}
        onRetryLoad={() => {
          void activePrimaryQuery.refetch();
        }}
        queueIndex={
          isReviewingNonNeedsYouAlone
            ? undefined
            : queueProgress.currentPosition > 0
              ? queueProgress.currentPosition
              : undefined
        }
        queueTotal={
          isReviewingNonNeedsYouAlone
            ? undefined
            : queueProgress.totalInQueue > 0
              ? queueProgress.totalInQueue
              : undefined
        }
        remainingNeedsYouCount={queueProgress.remainingOthersCount}
        nextItemPreview={nextItemPreview}
        answered={isAnswered}
        availableBots={availableBots}
        draft={currentItemId ? currentDraft : createEmptyDeckDraft()}
        onDraftChange={handleDraftChange}
        onClose={onClose}
        onSelectItem={handleSelectItem}
        onNextItem={handleNextItem}
        onDecisionSubmit={handleDecisionSubmit}
        onDecisionRetry={handleDecisionSubmit}
        onInboxResolve={handleInboxResolve}
        inboxResolving={currentSubmitState?.phase === 'submitting'}
        inboxErrorMessage={
          directInboxItem && directInboxItem.kind !== 'choice'
            ? (currentSubmitState?.errorMessage ?? null)
            : null
        }
        inboxResolvedReceipt={
          directInboxItem && directInboxItem.kind !== 'choice'
            ? (currentSubmitState?.resolvedAnswer ?? null)
            : null
        }
        onAddDecisionAttachment={
          shell && (!directInboxId || effectiveWorkItemId)
            ? (itemId) => {
                handleTriggerUpload(itemId, 'decision');
              }
            : undefined
        }
        onAddDecisionFiles={
          shell && (!directInboxId || effectiveWorkItemId)
            ? (itemId, files) => {
                void uploadAttachmentFiles(itemId, 'decision', files);
              }
            : undefined
        }
        decisionAttachmentsUploading={decisionUploading}
        decisionAttachmentError={decisionUploadError}
        onDismissDecisionAttachmentError={
          currentItemId
            ? () => {
                setUploadErrorByItem((prev) => ({
                  ...prev,
                  [currentItemId]: null,
                }));
              }
            : undefined
        }
        onFollowUpSubmit={handleFollowUpSubmit}
        onAddFollowUpAttachment={
          shell
            ? (itemId) => {
                handleTriggerUpload(itemId, 'followUp');
              }
            : undefined
        }
        onAddFollowUpFiles={
          shell
            ? (itemId, files) => {
                void uploadAttachmentFiles(itemId, 'followUp', files);
              }
            : undefined
        }
        followUpAttachmentsUploading={followUpUploading}
        onOverflowAction={(action) => {
          void handleOverflowAction(action);
        }}
        onOpenAttachment={handleOpenAttachment}
        onOpenSwarmLink={handleOpenSwarmLink}
        onJumpToSource={handleJumpToSource}
        onLoadEarlierTranscript={(sid) => {
          void handleLoadEarlierTranscript(sid);
        }}
        onLoadLaterTranscript={(sid) => {
          void handleLoadLaterTranscript(sid);
        }}
        presentation="modal"
        className="backdrop-blur-[2px]"
      />
    </>
  );
}
