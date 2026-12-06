import { useQueryClient } from '@tanstack/react-query';
import { Square } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { checkAttachment, readAttachment } from '../../model/images';
import { resolveSessionContext } from '../../model/session-meta';

import { Attachments } from './Attachments';
import { BrowserCommentsBar } from './BrowserCommentsBar';
import { CommentChipPopover } from './CommentChipPopover';
import { ComposerActionButton } from './ComposerActionButton';
import { ComposerEditor, type ComposerEditorHandle } from './ComposerEditor';
import {
  AttachMenu,
  PermissionPopover,
  ReferenceChip,
  type SlashCommand,
} from './ComposerMenus';
import { ComposerQueueBar } from './ComposerQueueBar';
import { ComposerSuggestPopover } from './ComposerSuggestPopover';
import { ContextPopover } from './ContextPopover';
import { ModelPickerPopover, type ModelSelection } from './ModelPickerPopover';

import {
  queryKeys,
  useBootstrapWorktrees,
  useBots,
  useCodeComments,
  useHarnesses,
  usePrimaryWorktreeId,
  useProjects,
  useSession,
  useSessionQueue,
  useSessions,
  useShell,
  useSkills,
  useWorktreeTree,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Bot,
  CodeComment,
  ContextBreakdown,
  HarnessId,
  QueueItem,
  ReasoningEffort,
  TreeNode,
} from '@/lib/api';
import {
  buildHarnessCapabilityCatalog,
  buildTriSuggestItems,
  composerSegmentsToApiSegments,
  fileBaseName,
  formatCompactTokens,
  normalizePermissionMode,
  resolveModelCapability,
  skillDescriptorToComposerSkill,
  stripTokenTriggerPrefix,
  type ComposerChatRef,
  type ComposerPermissionMode,
  type ComposerSegment,
  type ComposerSkill,
  type ComposerSubmitMeta,
  type ComposerSuggestItem,
  type ComposerTriggerMatch,
  type FollowUpDeliveryMode,
  type HarnessCapabilitySchema,
  type QueuedComposerItem,
  type SerializedComposerMessage,
} from '@/lib/composer';
import { composeSubmissionWithBrowserComments } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { getPrefsState } from '@/store/prefs';
import {
  draftKey,
  EMPTY_DRAFT,
  getUiState,
  useUiStore,
  type Attachment,
  type ComposerChip,
  type Draft,
} from '@/store/ui';
import { cn } from '@/utils/cn';

const EMPTY_CHIPS: readonly ComposerChip[] = [];

function flattenTreeFiles(nodes: readonly TreeNode[] | undefined): string[] {
  if (!nodes || nodes.length === 0) return [];
  const out: string[] = [];
  const walk = (list: readonly TreeNode[]) => {
    for (const node of list) {
      if (node.kind === 'file') out.push(node.path);
      if (node.children?.length) walk(node.children);
    }
  };
  walk(nodes);
  return out;
}

function mapQueueItemToComposer(item: QueueItem): QueuedComposerItem {
  return {
    id: item.id,
    segments: item.text ? [{ type: 'text', text: item.text }] : [],
    plainText: item.text,
    attachments: [],
    deliveryMode: item.delivery_mode === 'steer' ? 'steer' : 'queue',
    createdAt: Date.parse(item.created_at) || Date.now(),
  };
}

export interface ComposerProps {
  /** 新会话为 null。 */
  sessionId: string | null;
  /** 这个会话里用户说过的话，旧的在前；空输入框里按 ↑ 浏览。 */
  history?: readonly string[];
  /** 任务执行中：空输入显示停止，输入即平滑变形为插队/排队按钮。 */
  running?: boolean;
  /** 禁用整个输入框与提交（例如 0 Bot 冷启动态）。 */
  disabled?: boolean;
  /** 紧凑容器模式：去掉外层 horizontal padding，由调用方容器控制（如 HomeView px-5）。 */
  flush?: boolean;
  placeholder?: string;
  /** 上一条还没有结果、这时不能再发（新会话的第一句）：发送按钮不可用，输入框照常可用。 */
  busy?: boolean;
  /** 分屏副面板中使用：不绑定全局 `#composer` ID，避免重复 ID。 */
  isSplitPane?: boolean;
  /** 可选自定义 Skills 列表（缺省自动消费 `GET /v1/skills`）。 */
  skills?: readonly ComposerSkill[];
  /** 可选自定义按 Bot 分组的可引用会话列表（用于 `@bot > Chats` 钻取）。 */
  chatsByBotOverride?: ReadonlyMap<string, readonly ComposerChatRef[]>;
  /** 可选自定义模型能力目录（缺省自动消费 `GET /v1/harnesses`）。 */
  harnessCatalog?: Record<HarnessId, HarnessCapabilitySchema>;
  /** 可选精确整型上下文明细覆盖（用于 Storybook/测试）。 */
  contextBreakdown?: ContextBreakdown;
  /** 可选默认运行中追问策略（默认 `steer`）。 */
  defaultFollowUpMode?: FollowUpDeliveryMode;
  /** 仅用于 Storybook/测试预置结构化片段。 */
  initialSegments?: readonly ComposerSegment[];
  /** 仅用于 Storybook/测试预置排队项。 */
  initialQueuedItems?: readonly QueuedComposerItem[];
  /** 仅用于 Storybook/测试预置错误提示。 */
  initialError?: string | null;
  /** 停止当前运行的可选回调（缺省调用 `shell.cancelSession(sessionId)`）。 */
  onStop?: () => void;
  /** 权限变更回调（返回完整四级权限值）。 */
  onPermissionChange?: (next: ComposerPermissionMode) => void;
  /** 交出一条消息，附带保序结构化 `segments[]` 与投递策略。 */
  onSubmit: (
    text: string,
    attachments: readonly Attachment[],
    meta?: ComposerSubmitMeta,
  ) => void;
}

/**
 * 富文本输入器：极简 Tiptap 内核、内联 `@bot` 保序混排、`/` 与 `$` 原子块单键整删、
 * 四级权限分段条、精确整型 Context 进度环与运行中 `Stop ↔ Steer/Queue` 平滑变形。
 */
export function Composer({
  sessionId,
  history = [],
  running = false,
  disabled = false,
  flush = false,
  placeholder,
  busy = false,
  isSplitPane = false,
  skills: skillsProp,
  chatsByBotOverride,
  harnessCatalog: harnessCatalogProp,
  contextBreakdown,
  defaultFollowUpMode = 'steer',
  initialSegments,
  initialQueuedItems,
  initialError = null,
  onStop,
  onPermissionChange,
  onSubmit,
}: ComposerProps) {
  const key = draftKey(sessionId);
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t } = useI18n();

  const { data: session } = useSession(sessionId);
  const { bots } = useBots();
  const { projects } = useProjects();
  const { harnesses } = useHarnesses();
  const { sessions: allSessions } = useSessions({
    include_archived: false,
    limit: 100,
  });
  const { comments: sessionComments } = useCodeComments(
    sessionId ? { session_id: sessionId, status: 'open' } : {},
    Boolean(sessionId),
  );
  const { items: serverQueueItems } = useSessionQueue(sessionId);

  const ctx = useMemo(
    () =>
      resolveSessionContext({
        session,
        bots,
        projects,
        harnesses,
        sessionId,
      }),
    [session, bots, projects, harnesses, sessionId],
  );

  const bootstrapWorktrees = useBootstrapWorktrees();
  const primaryWorktreeId = usePrimaryWorktreeId(ctx.project?.id ?? null);
  const effectiveWorktreeId =
    ctx.worktreeId ?? primaryWorktreeId ?? bootstrapWorktrees[0]?.id ?? null;
  const treeQuery = useWorktreeTree(
    effectiveWorktreeId,
    '',
    Boolean(effectiveWorktreeId),
  );
  const filePaths = useMemo(
    () => flattenTreeFiles(treeQuery.data?.entries),
    [treeQuery.data?.entries],
  );

  const harnessCatalog = useMemo(
    () => harnessCatalogProp ?? buildHarnessCapabilityCatalog(harnesses),
    [harnessCatalogProp, harnesses],
  );

  const draft = useUiStore((state) => state.drafts[key] ?? EMPTY_DRAFT);
  const setDraft = useUiStore((state) => state.setDraft);
  const clearDraft = useUiStore((state) => state.clearDraft);
  const removeBrowserComment = useUiStore(
    (state) => state.removeBrowserComment,
  );
  const clearBrowserComments = useUiStore(
    (state) => state.clearBrowserComments,
  );
  const browserComments = draft.browserComments ?? [];
  const rawChips = useUiStore(
    (state) => state.composerChips[key] ?? EMPTY_CHIPS,
  );
  const addComposerChip = useUiStore((state) => state.addComposerChip);
  const removeComposerChip = useUiStore((state) => state.removeComposerChip);
  const clearComposerChips = useUiStore((state) => state.clearComposerChips);

  const externalNonBotChips = useMemo(
    () =>
      rawChips.filter(
        (chip): chip is Exclude<ComposerChip, { type: 'bot' }> =>
          chip.type !== 'bot',
      ),
    [rawChips],
  );

  const editorRef = useRef<ComposerEditorHandle>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const browsing = useRef<{ index: number; saved: string } | null>(null);
  const mountedRef = useRef(true);
  const dragDepthRef = useRef(0);
  const compactingRef = useRef(false);
  const prevKeyRef = useRef(key);
  const lastEditorPlainTextRef = useRef(draft.text);

  const [serialized, setSerialized] = useState<SerializedComposerMessage>(
    () => ({
      segments: initialSegments ?? [],
      plainText: draft.text,
      mentionedBotIds: [],
      hasContent:
        (initialSegments?.length ?? 0) > 0 || draft.text.trim().length > 0,
    }),
  );
  const [error, setError] = useState<string | null>(initialError);
  const [dragging, setDragging] = useState(false);
  const [focused, setFocused] = useState(false);
  const [compacting, setCompacting] = useState(false);
  const [followUpMode, setFollowUpMode] =
    useState<FollowUpDeliveryMode>(defaultFollowUpMode);
  const [localQueue, setLocalQueue] = useState<QueuedComposerItem[]>(() =>
    initialQueuedItems ? [...initialQueuedItems] : [],
  );

  const queue = useMemo<QueuedComposerItem[]>(() => {
    if (shell && sessionId && !initialQueuedItems) {
      return serverQueueItems
        .filter(
          (item) => item.status === 'queued' || item.status === 'steering',
        )
        .map(mapQueueItemToComposer);
    }
    return localQueue;
  }, [initialQueuedItems, localQueue, serverQueueItems, sessionId, shell]);

  const queueRef = useRef<QueuedComposerItem[]>(queue);
  queueRef.current = queue;

  const [localModelOverride, setLocalModelOverride] =
    useState<ModelSelection | null>(null);
  const [effortByModel, setEffortByModel] = useState<
    Record<string, ReasoningEffort>
  >({});
  const [localPermOverride, setLocalPermOverride] =
    useState<ComposerPermissionMode | null>(null);
  const [trigger, setTrigger] = useState<ComposerTriggerMatch | null>(null);
  const triggerRef = useRef<ComposerTriggerMatch | null>(trigger);
  triggerRef.current = trigger;
  const [drillBot, setDrillBot] = useState<Bot | null>(null);
  const [suggestIndex, setSuggestIndex] = useState(0);

  const activeEngine = localModelOverride?.engine ?? ctx.engine;
  const activeModel = localModelOverride?.model ?? ctx.model;
  const activeEffort = localModelOverride?.effort ?? ctx.effort;
  const activeFast = localModelOverride?.fast ?? ctx.fast;
  const activeUltracode = localModelOverride?.ultracode ?? false;
  const activePerm: ComposerPermissionMode =
    localPermOverride ?? normalizePermissionMode(ctx.perm);

  const { skills: fetchedSkills } = useSkills(
    {
      harness_id: activeEngine,
      bot_id: ctx.bot?.id,
      project_id: ctx.project?.id,
    },
    skillsProp === undefined,
  );
  const skills = useMemo<readonly ComposerSkill[]>(
    () => skillsProp ?? fetchedSkills.map(skillDescriptorToComposerSkill),
    [fetchedSkills, skillsProp],
  );
  const providerCommands = useMemo(() => {
    const info = harnesses.find((item) => item.harness_id === activeEngine);
    return info?.provider_commands ?? [];
  }, [activeEngine, harnesses]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setLocalModelOverride(null);
    setLocalPermOverride(null);
    setDrillBot(null);
    triggerRef.current = null;
    setTrigger(null);
  }, [sessionId]);

  // 切换会话时同步对应草稿并聚焦主输入框。
  useEffect(() => {
    if (prevKeyRef.current !== key) {
      prevKeyRef.current = key;
      const nextDraft = getUiState().drafts[key] ?? EMPTY_DRAFT;
      lastEditorPlainTextRef.current = nextDraft.text;
      editorRef.current?.setPlainText(nextDraft.text);
    }
    if (!isSplitPane) editorRef.current?.focus();
    browsing.current = null;
  }, [key, isSplitPane]);

  // 响应同会话内来自外部（如 Rewind 预填）的草稿写入。
  useEffect(() => {
    if (draft.text !== lastEditorPlainTextRef.current) {
      lastEditorPlainTextRef.current = draft.text;
      editorRef.current?.setPlainText(draft.text);
    }
  }, [draft.text]);

  // 为 `@bot > Chats` 钻取构建按 Bot 分组的其他会话列表。
  const chatsByBot = useMemo(() => {
    if (chatsByBotOverride) return chatsByBotOverride;
    const map = new Map<string, ComposerChatRef[]>();
    for (const item of allSessions) {
      if (item.id === sessionId || item.archived_at) continue;
      const list = map.get(item.bot_id) ?? [];
      list.push({
        sessionId: item.id,
        botId: item.bot_id,
        title:
          item.session_kind === 'home'
            ? t('composer.homeChatTitle', { bot: item.bot_handle })
            : item.title || item.branch || item.id,
        branch: item.branch ?? undefined,
      });
      map.set(item.bot_id, list);
    }
    return map;
  }, [allSessions, chatsByBotOverride, sessionId, t]);

  const hasContent =
    serialized.hasContent ||
    draft.attachments.length > 0 ||
    browserComments.length > 0;
  const canSend = hasContent && !busy;

  const updateDraft = useCallback(
    (updater: (current: Draft) => Draft) => {
      const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
      setDraft(key, updater(current));
    },
    [key, setDraft],
  );

  const handleEditorChange = useCallback(
    (next: SerializedComposerMessage, source: 'user' | 'programmatic') => {
      if (source === 'user') browsing.current = null;
      lastEditorPlainTextRef.current = next.plainText;
      setSerialized(next);
      updateDraft((current) => ({ ...current, text: next.plainText }));
    },
    [updateDraft],
  );

  const handleTriggerChange = useCallback(
    (match: ComposerTriggerMatch | null) => {
      const prev = triggerRef.current;
      triggerRef.current = match;
      setTrigger(match);
      if (!match) {
        setDrillBot(null);
        return;
      }
      if (prev?.kind !== match.kind || prev.query !== match.query) {
        setSuggestIndex(0);
      }
      if (match.kind !== 'mention') {
        setDrillBot(null);
      }
    },
    [],
  );

  const suggestItems = useMemo(
    () =>
      trigger
        ? buildTriSuggestItems({
            kind: trigger.kind,
            query: trigger.query,
            engine: activeEngine,
            bots,
            filePaths,
            skills,
            providerCommands,
            chatsByBot,
            drillBotId: drillBot?.id ?? null,
          })
        : [],
    [
      activeEngine,
      bots,
      chatsByBot,
      drillBot?.id,
      filePaths,
      providerCommands,
      skills,
      trigger,
    ],
  );
  const safeSuggestIndex =
    suggestItems.length > 0 ? suggestIndex % suggestItems.length : 0;

  const handleCompact = useCallback(async () => {
    if (!shell || !sessionId || running || compactingRef.current) return;
    compactingRef.current = true;
    setCompacting(true);
    try {
      const result = await shell.api.compactSession(sessionId);
      const freed = Math.max(0, result.saved_tokens);
      const fresh = await shell.api.records(sessionId, { limit: 200 });
      queryClient.setQueryData(queryKeys.transcript(sessionId), fresh);
      void queryClient.invalidateQueries({
        queryKey: queryKeys.session(sessionId),
      });
      toast.success(
        t('ctx.compacted', {
          amount: formatCompactTokens(freed),
        }),
      );
    } catch (err: unknown) {
      toast.error(describeError(err).text);
    } finally {
      compactingRef.current = false;
      if (mountedRef.current) setCompacting(false);
    }
  }, [queryClient, running, sessionId, shell, t]);

  const runStandaloneWorkbenchCommand = useCallback(
    (command: string): boolean => {
      if (command === '/compact' && sessionId && shell && !running) {
        void handleCompact();
        return true;
      }
      if (command === '/diff') {
        getPrefsState().setRightPanelOpen(true);
        getUiState().openPanelTab({ id: 'diff', kind: 'diff' });
        return true;
      }
      if (command === '/terminal') {
        getPrefsState().setRightPanelOpen(true);
        getUiState().openPanelTab({ id: 'terminal', kind: 'terminal' });
        return true;
      }
      if (command === '/soul') {
        getPrefsState().setRightPanelOpen(true);
        if (ctx.bot) {
          getUiState().openPanelTab({
            id: `soul:${ctx.bot.id}`,
            kind: 'soul',
            botId: ctx.bot.id,
          });
        }
        return true;
      }
      if (command === '/btw') {
        getPrefsState().setRightPanelOpen(true);
        const forkId = `fork:${sessionId ?? 'new'}:${Date.now().toString(36)}`;
        getUiState().openPanelTab({
          id: forkId,
          kind: 'fork',
          sourceSessionId: sessionId ?? undefined,
          botId: ctx.bot?.id,
          title: t('panel.tabFork'),
        });
        return true;
      }
      return false;
    },
    [ctx.bot, handleCompact, running, sessionId, shell, t],
  );

  const submitCurrent = useCallback(
    (invertDelivery = false) => {
      const currentDoc = editorRef.current?.getSerialized() ?? serialized;
      const latestDraft = getUiState().drafts[key] ?? EMPTY_DRAFT;
      const latestBrowserComments = latestDraft.browserComments ?? [];
      const contentReady =
        currentDoc.hasContent ||
        latestDraft.attachments.length > 0 ||
        latestBrowserComments.length > 0;
      if (!contentReady || busy) return;

      // 若整条消息仅包含单个工作台直达指令（无额外文本），直接执行工作台动作。
      if (
        !running &&
        latestDraft.attachments.length === 0 &&
        latestBrowserComments.length === 0 &&
        currentDoc.segments.length === 1 &&
        currentDoc.segments[0]?.type === 'slash_command'
      ) {
        if (runStandaloneWorkbenchCommand(currentDoc.segments[0].command)) {
          editorRef.current?.clear();
          clearDraft(key);
          clearComposerChips(key, true);
          setError(null);
          browsing.current = null;
          return;
        }
      }

      const composed = composeSubmissionWithBrowserComments(
        currentDoc.plainText,
        latestDraft.attachments,
        latestBrowserComments,
      );

      const effectiveDelivery: FollowUpDeliveryMode | undefined = running
        ? invertDelivery
          ? followUpMode === 'steer'
            ? 'queue'
            : 'steer'
          : followUpMode
        : undefined;

      const apiSegments = composerSegmentsToApiSegments(currentDoc.segments);

      if (running && effectiveDelivery === 'queue') {
        if (shell && sessionId && !initialQueuedItems) {
          void shell
            .send(sessionId, composed.text, composed.attachments, {
              deliveryMode: 'queue',
              segments: apiSegments,
            })
            .then(() =>
              queryClient.invalidateQueries({
                queryKey: queryKeys.sessionQueue(sessionId),
              }),
            )
            .catch((err: unknown) => {
              toast.error(describeError(err).text);
            });
        } else {
          const queued: QueuedComposerItem = {
            id: `q-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
            segments: currentDoc.segments,
            plainText: composed.text,
            attachments: composed.attachments,
            deliveryMode: 'queue',
            createdAt: Date.now(),
          };
          const nextQueue = [...queueRef.current, queued];
          queueRef.current = nextQueue;
          setLocalQueue(nextQueue);
        }
        editorRef.current?.clear();
        clearDraft(key);
        clearComposerChips(key, true);
        setError(null);
        browsing.current = null;
        return;
      }

      onSubmit(composed.text, composed.attachments, {
        segments: currentDoc.segments,
        apiSegments,
        mentionedBotIds: currentDoc.mentionedBotIds,
        deliveryMode: effectiveDelivery,
        permissionMode: activePerm,
      });
      editorRef.current?.clear();
      clearDraft(key);
      clearComposerChips(key, true);
      setError(null);
      browsing.current = null;
    },
    [
      activePerm,
      busy,
      clearComposerChips,
      clearDraft,
      followUpMode,
      initialQueuedItems,
      key,
      onSubmit,
      queryClient,
      runStandaloneWorkbenchCommand,
      running,
      serialized,
      sessionId,
      shell,
    ],
  );

  const promoteQueueHead = useCallback(() => {
    const [head, ...rest] = queueRef.current;
    if (!head) return;
    if (shell && sessionId && !initialQueuedItems) {
      void shell.api
        .promoteQueueItem(sessionId, head.id)
        .then(() =>
          queryClient.invalidateQueries({
            queryKey: queryKeys.sessionQueue(sessionId),
          }),
        )
        .catch((err: unknown) => {
          toast.error(describeError(err).text);
        });
      return;
    }
    queueRef.current = rest;
    setLocalQueue(rest);
    onSubmit(head.plainText, head.attachments, {
      segments: head.segments,
      apiSegments: composerSegmentsToApiSegments(head.segments),
      mentionedBotIds: head.segments
        .filter(
          (seg): seg is Extract<ComposerSegment, { type: 'bot_mention' }> =>
            seg.type === 'bot_mention',
        )
        .map((seg) => seg.bot_id),
      deliveryMode: 'steer',
      permissionMode: activePerm,
    });
  }, [activePerm, initialQueuedItems, onSubmit, queryClient, sessionId, shell]);

  const recallQueuedItem = useCallback(
    (id?: string) => {
      const list = queueRef.current;
      if (list.length === 0) return;
      const targetIndex = id
        ? list.findIndex((item) => item.id === id)
        : list.length - 1;
      if (targetIndex < 0) return;
      const target = list[targetIndex];
      if (!target) return;
      if (shell && sessionId && !initialQueuedItems) {
        void shell.api
          .deleteQueueItem(sessionId, target.id)
          .then(() =>
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionQueue(sessionId),
            }),
          )
          .catch((err: unknown) => {
            toast.error(describeError(err).text);
          });
      } else {
        const nextQueue = list.filter((_, idx) => idx !== targetIndex);
        queueRef.current = nextQueue;
        setLocalQueue(nextQueue);
      }
      editorRef.current?.setSegments(target.segments);
    },
    [initialQueuedItems, queryClient, sessionId, shell],
  );

  const removeQueuedItem = useCallback(
    (id: string) => {
      if (shell && sessionId && !initialQueuedItems) {
        void shell.api
          .deleteQueueItem(sessionId, id)
          .then(() =>
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionQueue(sessionId),
            }),
          )
          .catch((err: unknown) => {
            toast.error(describeError(err).text);
          });
        return;
      }
      const nextQueue = queueRef.current.filter((item) => item.id !== id);
      queueRef.current = nextQueue;
      setLocalQueue(nextQueue);
    },
    [initialQueuedItems, queryClient, sessionId, shell],
  );

  const addFiles = useCallback(
    async (files: readonly File[]) => {
      if (!files.length) return;
      const isMounted = () => mountedRef.current;
      for (const file of files) {
        if (!isMounted()) return;
        const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
        const problem = checkAttachment(file, current.attachments);
        if (problem) {
          setError(problem);
          continue;
        }
        try {
          const added = await readAttachment(file);
          if (!isMounted()) return;
          updateDraft((latest) => ({
            ...latest,
            attachments: [...latest.attachments, added],
          }));
          setError(null);
        } catch {
          if (!isMounted()) return;
          setError(t('composer.readFailed', { name: file.name }));
        }
      }
    },
    [key, t, updateDraft],
  );

  const handleModelChange = (next: ModelSelection) => {
    const prevCap = resolveModelCapability(
      harnessCatalog,
      activeEngine,
      activeModel,
    );
    const targetEngine = next.engine ?? activeEngine;
    const nextCap = resolveModelCapability(
      harnessCatalog,
      targetEngine,
      next.model,
    );
    setEffortByModel((prev) => {
      const updated: Record<string, ReasoningEffort> = { ...prev };
      if (prevCap && prevCap.id !== nextCap?.id) {
        updated[prevCap.id] = activeEffort;
        updated[activeModel] = activeEffort;
      }
      if (nextCap) {
        updated[nextCap.id] = next.effort;
      }
      updated[next.model] = next.effort;
      return updated;
    });
    setLocalModelOverride(next);
    if (!shell || !sessionId) return;
    void shell
      .patchSession(sessionId, {
        model_override: next.model,
        effort_override: next.effort,
        fast_override: next.fast,
      })
      .catch((err: unknown) => {
        toast.error(describeError(err).text);
      });
  };

  const handlePermChange = (next: ComposerPermissionMode) => {
    setLocalPermOverride(next);
    onPermissionChange?.(next);
    if (!shell || !sessionId) return;
    void shell
      .patchSession(sessionId, {
        permission_mode_override: next,
      })
      .catch((err: unknown) => {
        toast.error(describeError(err).text);
      });
  };

  const handleDeleteComment = (comment: CodeComment) => {
    if (!shell) return;
    void shell.api
      .deleteCodeComment(comment.id)
      .then(async () => {
        await queryClient.invalidateQueries({ queryKey: ['code-comments'] });
        toast.success(t('cmt.remove'), {
          action: {
            label: t('common.undo'),
            onClick: () => {
              void shell.api
                .createCodeComment({
                  session_id: comment.session_id,
                  worktree_id: comment.worktree_id,
                  file_path: comment.file_path,
                  start_line: comment.start_line,
                  end_line: comment.end_line,
                  side: comment.side,
                  body: comment.body,
                })
                .then(() =>
                  queryClient.invalidateQueries({
                    queryKey: ['code-comments'],
                  }),
                )
                .catch((err: unknown) => {
                  toast.error(describeError(err).text);
                });
            },
          },
        });
      })
      .catch((err: unknown) => {
        toast.error(describeError(err).text);
      });
  };

  const handleSelectSuggest = useCallback(
    (item: ComposerSuggestItem) => {
      const activeTrigger = triggerRef.current;
      triggerRef.current = null;
      setTrigger(null);
      setDrillBot(null);
      setSuggestIndex(0);

      const insertOrReplace = (
        attrs: Parameters<ComposerEditorHandle['insertToken']>[0],
      ) => {
        if (activeTrigger) {
          editorRef.current?.replaceRangeWithToken(
            activeTrigger.from,
            activeTrigger.to,
            attrs,
          );
        } else {
          editorRef.current?.insertToken(attrs);
        }
      };

      if (item.kind === 'bot') {
        insertOrReplace({
          kind: 'bot_mention',
          id: item.bot.id,
          label: item.bot.handle,
          botId: item.bot.id,
          handle: item.bot.handle,
        });
        return;
      }

      if (item.kind === 'file') {
        insertOrReplace({
          kind: 'file_mention',
          id: item.path,
          label: fileBaseName(item.path),
          path: item.path,
        });
        return;
      }

      if (item.kind === 'chat') {
        const targetBot = bots.find((b) => b.id === item.chat.botId);
        const handle = targetBot?.handle ?? item.chat.botId;
        insertOrReplace({
          kind: 'bot_mention',
          id: `${item.chat.botId}:${item.chat.sessionId}`,
          label: handle,
          botId: item.chat.botId,
          handle,
          sessionId: item.chat.sessionId,
          title: item.chat.title,
        });
        return;
      }

      if (item.kind === 'skill') {
        insertOrReplace({
          kind: 'skill_ref',
          id: item.skill.id,
          label: item.skill.name,
          skillId: item.skill.id,
          skillName: item.skill.name,
          skillSource: item.skill.source,
        });
        return;
      }

      if (item.command.source === 'skill_mirror' && item.command.skill) {
        insertOrReplace({
          kind: 'skill_ref',
          id: item.command.skill.id,
          label: item.command.skill.name,
          skillId: item.command.skill.id,
          skillName: item.command.skill.name,
          skillSource: item.command.skill.source,
        });
        return;
      }

      insertOrReplace({
        kind: 'slash_command',
        id: item.command.command,
        label: stripTokenTriggerPrefix(item.command.command),
        command: item.command.command,
        commandSource:
          item.command.source === 'provider' ? 'provider' : 'builtin',
      });
    },
    [bots],
  );

  const handleAttachCommand = (cmd: SlashCommand) => {
    triggerRef.current = null;
    setTrigger(null);
    if (cmd === '/compact' && sessionId && shell && !running) {
      void handleCompact();
      return;
    }
    editorRef.current?.insertToken({
      kind: 'slash_command',
      id: cmd,
      label: stripTokenTriggerPrefix(cmd),
      command: cmd,
      commandSource: 'builtin',
    });
  };

  const handleStop = () => {
    if (onStop) {
      onStop();
      return;
    }
    if (!shell || !sessionId) return;
    void shell.cancelSession(sessionId).catch((err: unknown) => {
      toast.error(describeError(err).text);
    });
  };

  const handleEditorKeyDown = useCallback(
    (event: KeyboardEvent): boolean => {
      const mod = event.metaKey || event.ctrlKey;

      if (trigger) {
        if (event.key === 'ArrowDown') {
          event.preventDefault();
          if (suggestItems.length > 0) {
            setSuggestIndex((prev) => (prev + 1) % suggestItems.length);
          }
          return true;
        }
        if (event.key === 'ArrowUp') {
          event.preventDefault();
          if (suggestItems.length > 0) {
            setSuggestIndex(
              (prev) => (prev - 1 + suggestItems.length) % suggestItems.length,
            );
          }
          return true;
        }
        if (
          event.key === 'ArrowRight' &&
          trigger.kind === 'mention' &&
          !drillBot
        ) {
          const highlighted = suggestItems[safeSuggestIndex];
          if (highlighted?.kind === 'bot') {
            event.preventDefault();
            setDrillBot(highlighted.bot);
            setSuggestIndex(0);
            return true;
          }
        }
        if (event.key === 'ArrowLeft' && drillBot) {
          event.preventDefault();
          setDrillBot(null);
          setSuggestIndex(0);
          return true;
        }
        if ((event.key === 'Enter' && !event.shiftKey) || event.key === 'Tab') {
          const picked = suggestItems[safeSuggestIndex];
          if (picked) {
            event.preventDefault();
            handleSelectSuggest(picked);
            return true;
          }
        }
        if (event.key === 'Escape') {
          event.preventDefault();
          if (drillBot) {
            setDrillBot(null);
            setSuggestIndex(0);
          } else {
            triggerRef.current = null;
            setTrigger(null);
          }
          return true;
        }
      }

      // ⇧⌘Enter：立即发射队列首条消息
      if (event.key === 'Enter' && mod && event.shiftKey && queue.length > 0) {
        event.preventDefault();
        promoteQueueHead();
        return true;
      }

      // ⌘Enter：运行中单次反转 Steer ↔ Queue；空闲态直接发送
      if (event.key === 'Enter' && mod && !event.shiftKey) {
        event.preventDefault();
        submitCurrent(true);
        return true;
      }

      // ⌥Up：撤回队列最后一条到编辑器继续修改
      if (event.key === 'ArrowUp' && event.altKey && !mod && queue.length > 0) {
        event.preventDefault();
        recallQueuedItem();
        return true;
      }

      // Shift+Enter：换行
      if (event.key === 'Enter' && event.shiftKey) {
        event.preventDefault();
        editorRef.current?.insertNewline();
        return true;
      }

      // Enter：提交
      if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault();
        submitCurrent(false);
        return true;
      }

      // 空输入态按 ↑/↓ 浏览历史消息
      if (
        (event.key === 'ArrowUp' || event.key === 'ArrowDown') &&
        !event.shiftKey &&
        !event.altKey &&
        !mod &&
        history.length > 0
      ) {
        const state = browsing.current;
        const currentText = editorRef.current?.getSerialized().plainText ?? '';
        if (!state && (currentText !== '' || event.key === 'ArrowDown')) {
          return false;
        }
        event.preventDefault();
        const index = state
          ? state.index + (event.key === 'ArrowUp' ? -1 : 1)
          : history.length - 1;
        if (index >= history.length) {
          editorRef.current?.setPlainText(state?.saved ?? '');
          browsing.current = null;
          return true;
        }
        const clamped = Math.max(0, index);
        const entry = history[clamped];
        if (entry === undefined) return false;
        browsing.current = {
          index: clamped,
          saved: state?.saved ?? currentText,
        };
        editorRef.current?.setPlainText(entry);
        return true;
      }

      return false;
    },
    [
      drillBot,
      handleSelectSuggest,
      history,
      promoteQueueHead,
      queue.length,
      recallQueuedItem,
      safeSuggestIndex,
      submitCurrent,
      suggestItems,
      trigger,
    ],
  );

  const showContextStrip =
    sessionComments.length > 0 || externalNonBotChips.length > 0;
  const activeHarnessSpec = harnessCatalog[activeEngine];

  return (
    <div
      className={cn(
        'ello-composer-shell w-full',
        disabled && 'pointer-events-none opacity-60',
      )}
      aria-disabled={disabled || undefined}
      data-disabled={disabled ? 'true' : undefined}
    >
      <div
        className={cn(
          'ello-composer-inner mx-auto w-full',
          flush ? '' : 'max-w-[calc(720rem/14+48rem/14)] px-4 pb-4 sm:px-6',
        )}
      >
        <div
          className={cn(
            'relative rounded-xl border bg-card shadow-sm transition-[border-color,box-shadow] duration-[120ms]',
            focused ? 'border-ring shadow-md' : 'border-input',
            dragging && 'border-dashed border-ring',
          )}
          onDragEnter={(event) => {
            if (event.dataTransfer.types.includes('Files')) {
              dragDepthRef.current += 1;
              setDragging(true);
            }
          }}
          onDragOver={(event) => {
            if (event.dataTransfer.types.includes('Files')) {
              event.preventDefault();
              setDragging(true);
            }
          }}
          onDragLeave={() => {
            dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
            if (dragDepthRef.current === 0) setDragging(false);
          }}
          onDrop={(event) => {
            event.preventDefault();
            dragDepthRef.current = 0;
            setDragging(false);
            void addFiles([...event.dataTransfer.files]);
          }}
        >
          {trigger && (
            <ComposerSuggestPopover
              kind={trigger.kind}
              engine={activeEngine}
              items={suggestItems}
              activeIndex={safeSuggestIndex}
              drillBot={drillBot}
              placement="top"
              onHover={setSuggestIndex}
              onSelect={handleSelectSuggest}
              onDrillBot={(bot) => {
                setDrillBot(bot);
                setSuggestIndex(0);
              }}
              onExitDrill={() => {
                setDrillBot(null);
                setSuggestIndex(0);
              }}
            />
          )}

          <BrowserCommentsBar
            comments={browserComments}
            onRemove={(id) => {
              removeBrowserComment(key, id);
            }}
            onClearAll={() => {
              clearBrowserComments(key);
            }}
          />

          <ComposerQueueBar
            items={queue}
            bots={bots}
            onPromoteHead={promoteQueueHead}
            onRecallItem={recallQueuedItem}
            onRemoveItem={removeQueuedItem}
          />

          {showContextStrip && (
            <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5">
              {sessionId && sessionComments.length > 0 && (
                <CommentChipPopover
                  comments={sessionComments}
                  onDelete={shell ? handleDeleteComment : undefined}
                />
              )}
              {externalNonBotChips.map((chip) => (
                <ReferenceChip
                  key={chip.id}
                  chip={chip}
                  onRemove={() => {
                    removeComposerChip(key, chip.id);
                  }}
                />
              ))}
            </div>
          )}

          <Attachments
            items={draft.attachments}
            error={error}
            onRemove={(id) => {
              updateDraft((latest) => ({
                ...latest,
                attachments: latest.attachments.filter(
                  (item) => item.id !== id,
                ),
              }));
            }}
          />

          <div className="px-3 pt-2.5 pb-1.5">
            <ComposerEditor
              ref={editorRef}
              isSplitPane={isSplitPane}
              disabled={disabled}
              ariaLabel={t('composer.inputLabel')}
              placeholder={placeholder ?? t('composer.replyPh')}
              initialText={draft.text}
              initialSegments={initialSegments}
              bots={bots}
              filePaths={filePaths}
              skills={skills}
              providerCommands={providerCommands}
              chatsByBot={chatsByBot}
              engine={activeEngine}
              onChange={handleEditorChange}
              onTriggerChange={handleTriggerChange}
              onKeyDown={handleEditorKeyDown}
              onFocusChange={setFocused}
              onPasteFiles={(files) => {
                void addFiles(files);
              }}
            />
          </div>

          <div className="ello-composer-toolbar">
            <div className="ello-composer-toolbar-row flex items-center gap-1 px-2 pb-2">
              <AttachMenu
                filePaths={filePaths}
                onAddFile={(path) => {
                  editorRef.current?.insertToken({
                    kind: 'file_mention',
                    id: path,
                    label: fileBaseName(path),
                    path,
                  });
                }}
                onUploadImage={() => {
                  fileInput.current?.click();
                }}
                onAddLink={() => {
                  addComposerChip(key, {
                    id: 'link:docs.anthropic.com/agents',
                    type: 'link',
                    label: 'docs.anthropic.com/agents',
                  });
                }}
                onCommand={handleAttachCommand}
              />
              <input
                ref={fileInput}
                type="file"
                multiple
                hidden
                data-testid="composer-file"
                onChange={(event) => {
                  void addFiles([...(event.target.files ?? [])]);
                  event.target.value = '';
                }}
              />

              {sessionId !== null && (
                <ModelPickerPopover
                  engine={activeEngine}
                  model={activeModel}
                  effort={activeEffort}
                  fast={activeFast}
                  ultracode={activeUltracode}
                  catalog={harnessCatalog}
                  effortByModel={effortByModel}
                  onChange={handleModelChange}
                />
              )}

              <div className="ello-composer-toolbar-right ml-auto flex shrink-0 items-center gap-1">
                {sessionId !== null && (
                  <ContextPopover
                    ctxTokens={ctx.ctxTokens}
                    ctxPrevTokens={ctx.ctxPrevTokens}
                    ctxWindow={ctx.ctxWindow}
                    running={running}
                    breakdown={contextBreakdown ?? ctx.ctxBreakdown}
                    compacting={compacting}
                    onCompact={
                      shell
                        ? () => {
                            void handleCompact();
                          }
                        : undefined
                    }
                  />
                )}

                <PermissionPopover
                  value={activePerm}
                  supportsSmartAuto={activeHarnessSpec.supportsSmartAuto}
                  onChange={handlePermChange}
                />

                <ComposerActionButton
                  running={running}
                  hasContent={hasContent}
                  canSend={canSend && !disabled}
                  followUpMode={followUpMode}
                  onSend={() => {
                    submitCurrent(false);
                  }}
                  onStop={handleStop}
                />
              </div>
            </div>
          </div>
        </div>

        {running && (
          <div className="mt-1.5 flex items-center justify-between gap-2 px-1 text-2xs text-muted-foreground">
            <span>
              {followUpMode === 'steer'
                ? t('composer.runningStatusSteer')
                : t('composer.runningStatusQueue')}
            </span>
            <div className="flex shrink-0 items-center gap-2">
              <button
                type="button"
                aria-label={`${t('composer.followUpDefault')}: ${followUpMode === 'steer' ? t('composer.steer') : t('composer.queue')}`}
                onClick={() => {
                  setFollowUpMode((prev) =>
                    prev === 'steer' ? 'queue' : 'steer',
                  );
                }}
                className="rounded-sm px-1.5 py-0.5 text-2xs font-medium text-foreground/80 transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {followUpMode === 'steer'
                  ? t('composer.steer')
                  : t('composer.queue')}
              </button>
              {hasContent && (
                <button
                  type="button"
                  aria-label={t('composer.stop')}
                  onClick={handleStop}
                  className="inline-flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-2xs font-medium text-destructive transition-colors duration-[120ms] hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Square aria-hidden className="size-2.5 fill-current" />
                  <span>{t('composer.stop')}</span>
                </button>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
