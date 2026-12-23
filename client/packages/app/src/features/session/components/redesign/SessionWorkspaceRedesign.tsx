/**
 * `Redesign/10-SessionWorkspace` 主会话完整组合页（`SessionWorkspaceRedesign`）。
 *
 * 100% 真组件装配与联动契约：
 * 1. 左外框 + 顶栏：复用真实 `RedesignSidebar`（72px 收起 / 272px 悬停或固定展开，左下角挂真实 `ProviderQuotaPopover`）
 *    与新版无框 `›` 路径面包屑 `RedesignTopBar`（含 `⌘⇧H`/`⌘⇧L` Tooltip 与无头像纯文本 `· 来自 <来源>`），
 *    外层承接 `[data-bot-floor]` 极淡归属 Bot 底色微光；
 * 2. 主分屏容器：复用真实 `SplitWorkbenchCanvas`，支持拖拽调宽、切单栏/双栏/最多 4 格、`⌘\` 快捷键与放大还原，
 *    单会话态自动隐藏分屏标签头；
 * 3. 主会话纸面（`bg-paper`）：
 *    - 顶部：真实 `SessionTasksBar`（提交决策后实时扣减待决计数，点击滚动定位或打开一叠）；
 *    - 中部：居中 `680px` 舒适读宽对话消息流，原位嵌入真实方案 A `InSessionDecisionCard` 与真实 `SideQuestionFoldRow`，
 *      自动归一化 `[work_item_ask_answered]` 为无框单行回执，且存在待确认命令授权时自动暂停决策卡 `1–9` 速选键；
 *    - 滚离提示：待决决策卡滚出底部视口时在 Composer 上方 `8px` 独立悬浮真实 `ScrolledAwayDecisionPill`；
 *    - 底部：100% 纯净 `SessionWorkspaceComposer`（严格 `0px` 左右对齐，绝不内联决策卡，绝无废弃工具开关与灰色副文案）。
 */

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from 'react';

import type { ModelSelection } from '../composer/ModelPickerPopover';

import {
  appendUserMessageToTimeline,
  applyCommandApprovalDecision,
  applyDecisionSubmission,
  countPendingDecisions,
  createQueuedComposerItem,
  DEFAULT_SESSION_SPLIT_RATIO,
  formatPureBotName,
  hasPendingCommandApproval,
  isWorkbenchTabOpen,
  localizeDecisionOptions,
  normalizeTimelineItems,
  openOrFocusWorkbenchTab,
  toggleSplitWorkbenchLayout,
} from './session-workspace-helpers';
import {
  SESSION_WORKSPACE_COPY,
  type CommandApprovalStatus,
  type SessionTimelineItem,
  type SessionWorkspaceRedesignProps,
  type WorkbenchTabContentSpec,
} from './session-workspace-types';
import {
  AssistantMessageBlock,
  CodeChangeSnapshotCard,
  CommandApprovalInlineCard,
  EmptySessionStarter,
  SessionRunErrorBanner,
  ToolProcessRow,
  UserMessageBubble,
  WorkItemAnswerReceiptRow,
} from './SessionTimelineBlocks';
import { SessionWorkspaceComposer } from './SessionWorkspaceComposer';
import { WorkbenchSideTabContent } from './WorkbenchToolPanes';

import { getAvatarHueSync, NEUTRAL_AVATAR_HUE } from '@/components/bot-avatar';
import {
  deriveSidebarVisualState,
  RedesignSidebar,
  RedesignTopBar,
  type RedesignBotGroup,
  type RedesignThemeMode,
} from '@/components/layouts/redesign';
import { ProviderQuotaPopover } from '@/components/provider-quota';
import {
  InSessionDecisionCard,
  ScrolledAwayDecisionPill,
  SessionTasksBar,
  type DecisionSubmitPayload,
  type SessionTaskEntry,
} from '@/features/approvals';
import {
  SideQuestionFoldRow,
  SplitWorkbenchCanvas,
  type SplitWorkbenchTab,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import type {
  ComposerPermissionMode,
  FollowUpDeliveryMode,
  QueuedComposerItem,
} from '@/lib/composer';
import { isMac as detectIsMac } from '@/lib/platform';
import type { ComposerChip } from '@/store/composer-drafts';
import {
  createSinglePaneLayout,
  type LayoutNode,
} from '@/store/workbench-layout';
import { cn } from '@/utils/cn';

/** 模拟 macOS hiddenInset 红绿灯留白占位（仅展示外观，无额外交互拦截）。 */
function MacTrafficLightsDecoration({ visible }: { visible: boolean }) {
  if (!visible) return null;
  return (
    <div
      aria-hidden="true"
      data-testid="workspace-mac-traffic-lights"
      className="pointer-events-none absolute top-[16px] left-[12px] z-[var(--z-deck)] flex items-center gap-[8px]"
    >
      <span className="size-3 rounded-full bg-destructive ring-1 ring-foreground/15 ring-inset" />
      <span className="size-3 rounded-full bg-warning-dot ring-1 ring-foreground/15 ring-inset" />
      <span className="size-3 rounded-full bg-success ring-1 ring-foreground/15 ring-inset" />
    </div>
  );
}

/**
 * Ello 桌面端改版主会话完整组合工作区（`Redesign/10-SessionWorkspace`）。
 */
export function SessionWorkspaceRedesign({
  activeBot,
  activeSession,
  sidebarNeedsYou = [],
  sidebarUngroupedBots = [],
  sidebarGroups = [],
  quotaProviders = [],
  activeProviderId = null,
  host,
  defaultSidebarPinned = false,
  canGoBack = true,
  canGoForward = false,
  backgroundProcessCount = 0,
  initialTasks = [],
  initialTimeline = [],
  initialRunning = false,
  starterPrompts = [],
  initialLayout,
  initialTabs,
  mainSessionTabId = 'session:main',
  defaultBtwTabId = 'btw:main',
  defaultSplitSideTabId,
  initialTabContents = {},
  composerConfig,
  forceScrolledAwayPill = false,
  workbenchViewportOverride,
  simulateMacTrafficLights = true,
  isMac,
  nowMsOverride,
  onOpenDeck,
  onDecisionSubmit,
  onSendMessage,
  onSelectNav,
  onNewSession,
  onResolveCommandApproval,
  onRetryRunError,
  themeMode: controlledThemeMode,
  className,
}: SessionWorkspaceRedesignProps) {
  const { locale, pick } = useI18n();
  const mac = isMac ?? detectIsMac();
  const rootRef = useRef<HTMLDivElement>(null);
  const composerInputRef = useRef<HTMLTextAreaElement>(null);
  const transcriptViewportRef = useRef<HTMLDivElement>(null);
  const decisionAnchorMapRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const msgCounterRef = useRef(0);

  // 左侧栏三态同步派生（零双 Toggle 闪烁）与分组展开状态
  const [sidebarPinned, setSidebarPinned] = useState(defaultSidebarPinned);
  const [sidebarHoverPeek, setSidebarHoverPeek] = useState(false);
  const [quotaPopoverOpen, setQuotaPopoverOpen] = useState(false);
  const [dndEnabled, setDndEnabled] = useState(false);
  const [groups, setGroups] =
    useState<readonly RedesignBotGroup[]>(sidebarGroups);
  const [sessionMenuOpen, setSessionMenuOpen] = useState(false);
  const [internalThemeMode, setInternalThemeMode] = useState<RedesignThemeMode>(
    () =>
      typeof document !== 'undefined' &&
      document.documentElement.classList.contains('dark')
        ? 'dark'
        : 'light',
  );
  const themeMode = controlledThemeMode ?? internalThemeMode;

  useEffect(() => {
    if (controlledThemeMode !== undefined || typeof document === 'undefined') {
      return;
    }
    const root = document.documentElement;
    const sync = () => {
      setInternalThemeMode(root.classList.contains('dark') ? 'dark' : 'light');
    };
    sync();
    const observer = new MutationObserver(sync);
    observer.observe(root, { attributes: true, attributeFilter: ['class'] });
    return () => {
      observer.disconnect();
    };
  }, [controlledThemeMode]);

  const sidebarVisualState = deriveSidebarVisualState(
    sidebarPinned,
    sidebarHoverPeek,
  );

  // 任务条、对话流与运行态
  const [tasks, setTasks] = useState<SessionTaskEntry[]>(() => [
    ...initialTasks,
  ]);
  const [timeline, setTimeline] = useState<SessionTimelineItem[]>(() =>
    normalizeTimelineItems(initialTimeline, locale),
  );
  const [running, setRunning] = useState(initialRunning);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [decisionScrolledAway, setDecisionScrolledAway] = useState(false);

  // 纯净 Composer 状态
  const [draft, setDraft] = useState(composerConfig.initialDraft ?? '');
  const [chips, setChips] = useState<Exclude<ComposerChip, { type: 'bot' }>[]>(
    () => [...(composerConfig.initialChips ?? [])],
  );
  const [modelSelection, setModelSelection] = useState<ModelSelection>({
    engine: composerConfig.engine,
    model: composerConfig.model,
    effort: composerConfig.effort,
    fast: composerConfig.fast ?? false,
  });
  const [permissionMode, setPermissionMode] = useState<ComposerPermissionMode>(
    composerConfig.permissionMode,
  );
  const [followUpMode, setFollowUpMode] = useState<FollowUpDeliveryMode>(
    composerConfig.followUpMode ?? 'steer',
  );
  const [queuedItems, setQueuedItems] = useState<QueuedComposerItem[]>(() => [
    ...(composerConfig.initialQueuedItems ?? []),
  ]);

  // 分屏工作台布局与右侧标签内容（含 `/btw` 旁问交互）
  const [layout, setLayout] = useState<LayoutNode>(
    () => initialLayout ?? createSinglePaneLayout(mainSessionTabId),
  );
  const [tabs, setTabs] = useState<Record<string, SplitWorkbenchTab>>(() => ({
    [mainSessionTabId]: {
      id: mainSessionTabId,
      kind: 'session',
      title: activeSession.title,
      sessionId: activeSession.id,
      botName: formatPureBotName(activeBot.name),
      botAvatar: activeBot.avatar,
      running: initialRunning,
    },
    ...initialTabs,
  }));
  const [tabContents, setTabContents] = useState<
    Record<string, WorkbenchTabContentSpec>
  >(() => ({ ...initialTabContents }));

  // 同步主会话标签上的运行呼吸点，不破坏其他标签。
  const effectiveTabs = useMemo<Record<string, SplitWorkbenchTab>>(() => {
    const mainTab = tabs[mainSessionTabId];
    if (!mainTab || mainTab.running === running) return tabs;
    return {
      ...tabs,
      [mainSessionTabId]: {
        ...mainTab,
        running,
      },
    };
  }, [mainSessionTabId, running, tabs]);

  const normalizedTimeline = useMemo(
    () => normalizeTimelineItems(timeline, locale),
    [locale, timeline],
  );
  const pendingDecisionCount = useMemo(
    () => countPendingDecisions(normalizedTimeline),
    [normalizedTimeline],
  );
  const pendingCommandApproval = useMemo(
    () => hasPendingCommandApproval(normalizedTimeline),
    [normalizedTimeline],
  );
  const btwOpen = isWorkbenchTabOpen(layout, defaultBtwTabId);

  const fallbackSideTabId = useMemo(() => {
    if (defaultSplitSideTabId) return defaultSplitSideTabId;
    const firstNonMain = Object.keys(tabs).find(
      (id) => id !== mainSessionTabId,
    );
    return firstNonMain ?? defaultBtwTabId;
  }, [defaultBtwTabId, defaultSplitSideTabId, mainSessionTabId, tabs]);

  // 监听待决决策卡滚出底部视口（无真实布局引擎时保持 `forceScrolledAwayPill` 精确可控）
  useEffect(() => {
    if (
      pendingDecisionCount <= 0 ||
      typeof IntersectionObserver === 'undefined'
    ) {
      setDecisionScrolledAway(false);
      return;
    }
    const viewport = transcriptViewportRef.current;
    if (!viewport) return;

    const pendingNodes: HTMLDivElement[] = [];
    for (const item of normalizedTimeline) {
      if (item.kind === 'in_session_decision' && item.state === 'pending') {
        const el = decisionAnchorMapRef.current.get(item.id);
        if (el) pendingNodes.push(el);
      }
    }
    if (pendingNodes.length === 0) {
      setDecisionScrolledAway(false);
      return;
    }

    const visibilityMap = new Map<Element, boolean>();
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          visibilityMap.set(entry.target, entry.isIntersecting);
        }
        const anyVisible = pendingNodes.some(
          (node) => visibilityMap.get(node) !== false,
        );
        setDecisionScrolledAway(!anyVisible);
      },
      { root: viewport, threshold: 0.15 },
    );

    for (const node of pendingNodes) {
      observer.observe(node);
    }
    return () => {
      observer.disconnect();
    };
  }, [normalizedTimeline, pendingDecisionCount]);

  // 归属 Bot 极淡底色微光变量
  const botFloorStyle = useMemo(() => {
    const hueInfo =
      getAvatarHueSync(activeBot.avatar, activeBot.id) ?? NEUTRAL_AVATAR_HUE;
    return {
      '--bot-hue': String(hueInfo.hue),
      '--bot-chroma': String(hueInfo.chroma),
    } as CSSProperties;
  }, [activeBot.avatar, activeBot.id]);

  // 确保指定 `/btw` 标签存在后打开或聚焦到右侧分屏（绝不清空主输入框草稿）
  const openSideQuestionTab = useCallback(
    (tabId: string, titleOverride?: string | { zh: string; en: string }) => {
      setTabs((prev) => {
        if (prev[tabId]) return prev;
        return {
          ...prev,
          [tabId]: {
            id: tabId,
            kind: 'btw',
            title: titleOverride ?? SESSION_WORKSPACE_COPY.btwDefaultTitle,
            sessionId: activeSession.id,
          },
        };
      });
      setTabContents((prev) => {
        if (prev[tabId]) return prev;
        return {
          ...prev,
          [tabId]: {
            kind: 'btw',
            title: titleOverride ?? SESSION_WORKSPACE_COPY.btwDefaultTitle,
            status: 'ready',
            messages: [],
          },
        };
      });
      setLayout((prev) =>
        openOrFocusWorkbenchTab({
          layout: prev,
          mainSessionTabId,
          targetTabId: tabId,
          viewport: workbenchViewportOverride,
          splitRatio: DEFAULT_SESSION_SPLIT_RATIO,
        }),
      );
    },
    [activeSession.id, mainSessionTabId, workbenchViewportOverride],
  );

  // `⌘\`（或非 macOS `Ctrl+\`）快速切换单栏纯对话与双栏分屏工作台
  const handleToggleSplitLayout = useCallback(() => {
    if (!tabs[fallbackSideTabId]) {
      openSideQuestionTab(fallbackSideTabId);
      return;
    }
    setLayout((prev) =>
      toggleSplitWorkbenchLayout({
        layout: prev,
        mainSessionTabId,
        defaultSideTabId: fallbackSideTabId,
        viewport: workbenchViewportOverride,
        splitRatio: DEFAULT_SESSION_SPLIT_RATIO,
      }),
    );
  }, [
    fallbackSideTabId,
    mainSessionTabId,
    openSideQuestionTab,
    tabs,
    workbenchViewportOverride,
  ]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.repeat) return;
      const modPressed = mac ? event.metaKey : event.ctrlKey;
      if (!modPressed || event.altKey || event.shiftKey) return;
      if (event.key !== '\\') return;

      const root = rootRef.current;
      if (!root || !root.isConnected) return;
      if (root.closest('[inert], [hidden]')) return;

      event.preventDefault();
      handleToggleSplitLayout();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [handleToggleSplitLayout, mac]);

  const handleOpenDeck = useCallback(
    (context: { taskId?: string | null; title?: string }) => {
      const label = context.title
        ? `${pick(SESSION_WORKSPACE_COPY.deckFeedbackPrefix)}: ${context.title}`
        : pick(SESSION_WORKSPACE_COPY.deckFeedbackPrefix);
      setActionNotice(label);
      onOpenDeck?.(context);
    },
    [onOpenDeck, pick],
  );

  const handleScrollToDecision = useCallback(
    (decisionId?: string) => {
      const targetId =
        decisionId ??
        normalizedTimeline.find(
          (item) =>
            item.kind === 'in_session_decision' && item.state === 'pending',
        )?.id;
      if (!targetId) return;
      const node = decisionAnchorMapRef.current.get(targetId);
      if (node && typeof node.scrollIntoView === 'function') {
        node.scrollIntoView({ behavior: 'smooth', block: 'center' });
      }
      setDecisionScrolledAway(false);
    },
    [normalizedTimeline],
  );

  const handleSelectTask = useCallback(
    (task: SessionTaskEntry) => {
      const linkedDecision = normalizedTimeline.find(
        (item) =>
          item.kind === 'in_session_decision' && item.taskId === task.id,
      );
      if (linkedDecision) {
        handleScrollToDecision(linkedDecision.id);
      }
      handleOpenDeck({ taskId: task.id, title: task.title });
    },
    [handleOpenDeck, handleScrollToDecision, normalizedTimeline],
  );

  const handleDecisionSubmit = useCallback(
    (decisionId: string, payload: DecisionSubmitPayload) => {
      const result = applyDecisionSubmission({
        items: timeline,
        tasks,
        decisionId,
        payload,
        locale,
      });
      setTimeline(result.items);
      setTasks(result.tasks);
      onDecisionSubmit?.(decisionId, payload);
    },
    [locale, onDecisionSubmit, tasks, timeline],
  );

  const handleCommandApprovalResolve = useCallback(
    (
      approvalId: string,
      decision: Exclude<CommandApprovalStatus, 'pending'>,
    ) => {
      setTimeline((prev) =>
        applyCommandApprovalDecision(prev, approvalId, decision),
      );
      onResolveCommandApproval?.(approvalId, decision);
    },
    [onResolveCommandApproval],
  );

  const handleRetryRunError = useCallback(
    (errorId: string) => {
      setTimeline((prev) =>
        prev.map((item) =>
          item.kind === 'run_error' && item.id === errorId
            ? { ...item, recovered: true }
            : item,
        ),
      );
      setRunning(true);
      onRetryRunError?.(errorId);
    },
    [onRetryRunError],
  );

  const handleSubmitDraft = useCallback(
    (modeOverride?: FollowUpDeliveryMode) => {
      const trimmed = draft.trim();
      const chipLabels = chips.map((c) => c.label);
      if (!trimmed && chipLabels.length === 0) return;

      msgCounterRef.current += 1;
      const nextSeq = msgCounterRef.current;

      if (running) {
        const supportsSteer = composerConfig.supportsLiveSteer ?? true;
        const delivery: FollowUpDeliveryMode = supportsSteer
          ? (modeOverride ?? followUpMode)
          : 'queue';
        const queued = createQueuedComposerItem({
          id: `queued-${nextSeq}`,
          text: trimmed || chipLabels.join(' '),
          deliveryMode: delivery,
        });
        setQueuedItems((prev) => [...prev, queued]);
        setDraft('');
        setChips([]);
        onSendMessage?.(trimmed, delivery);
        return;
      }

      setTimeline((prev) =>
        appendUserMessageToTimeline(
          prev,
          trimmed,
          chipLabels,
          `user-added-${nextSeq}`,
        ),
      );
      setDraft('');
      setChips([]);
      onSendMessage?.(trimmed, 'send');
    },
    [
      chips,
      composerConfig.supportsLiveSteer,
      draft,
      followUpMode,
      onSendMessage,
      running,
    ],
  );

  const handleStopRunning = useCallback(() => {
    setRunning(false);
    setTimeline((prev) =>
      prev.map((item) =>
        item.kind === 'assistant_message' && item.streaming
          ? { ...item, streaming: false }
          : item.kind === 'tool_process' && item.running
            ? { ...item, running: false }
            : item,
      ),
    );
  }, []);

  const handlePromoteQueueHead = useCallback(() => {
    const head = queuedItems[0];
    if (!head) return;
    setQueuedItems((prev) => prev.slice(1));
    setTimeline((prev) =>
      appendUserMessageToTimeline(
        prev,
        head.plainText,
        [],
        `q-sent-${head.id}`,
      ),
    );
  }, [queuedItems]);

  const handlePromoteQueueItemToFront = useCallback((id: string) => {
    setQueuedItems((prev) => {
      const target = prev.find((item) => item.id === id);
      if (!target) return prev;
      return [target, ...prev.filter((item) => item.id !== id)];
    });
  }, []);

  const handleRecallQueueItem = useCallback((id: string) => {
    setQueuedItems((prev) => {
      const target = prev.find((item) => item.id === id);
      if (target) {
        setDraft(target.plainText);
      }
      return prev.filter((item) => item.id !== id);
    });
    composerInputRef.current?.focus();
  }, []);

  const handleRemoveQueueItem = useCallback((id: string) => {
    setQueuedItems((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const handleSendBtwMessage = useCallback((tabId: string, text: string) => {
    setTabContents((prev) => {
      const current = prev[tabId];
      const prevMessages = current?.kind === 'btw' ? current.messages : [];
      const nextIndex = prevMessages.length + 1;
      return {
        ...prev,
        [tabId]: {
          kind: 'btw',
          title:
            current?.kind === 'btw'
              ? current.title
              : SESSION_WORKSPACE_COPY.btwDefaultTitle,
          status: 'ready',
          messages: [
            ...prevMessages,
            {
              id: `btw-u-${nextIndex}`,
              role: 'user',
              content: text,
            },
            {
              id: `btw-a-${nextIndex}`,
              role: 'assistant',
              content: {
                zh: `已记录旁问补充：「${text}」，不打断主对话执行流。`,
                en: `Noted side question: "${text}" without interrupting the main session.`,
              },
            },
          ],
        },
      };
    });
  }, []);

  const handleMergeBtwConclusion = useCallback(
    (tabId: string) => {
      const current = tabContents[tabId];
      if (!current || current.kind !== 'btw') return;
      const lastAssistant = [...current.messages]
        .reverse()
        .find((msg) => msg.role === 'assistant');
      const conclusionText = lastAssistant
        ? pick(lastAssistant.content)
        : pick(SESSION_WORKSPACE_COPY.btwConclusionAdded);

      setTabContents((prev) => ({
        ...prev,
        [tabId]: {
          ...current,
          status: 'merged',
        },
      }));

      setTimeline((prev) => {
        const exists = prev.some(
          (item) =>
            item.kind === 'side_question_fold' && item.data.tabId === tabId,
        );
        if (exists) {
          return prev.map((item) =>
            item.kind === 'side_question_fold' && item.data.tabId === tabId
              ? {
                  ...item,
                  data: {
                    ...item.data,
                    status: 'merged',
                    conclusionSummary: conclusionText,
                  },
                }
              : item,
          );
        }
        return [
          ...prev,
          {
            kind: 'side_question_fold',
            id: `fold-${tabId}`,
            data: {
              id: `fold-${tabId}`,
              tabId,
              question: current.title,
              status: 'merged',
              conclusionSummary: conclusionText,
            },
          },
        ];
      });
    },
    [pick, tabContents],
  );

  const handlePromoteBtw = useCallback(
    (tabId: string) => {
      const current = tabContents[tabId];
      if (!current || current.kind !== 'btw') return;
      setTabContents((prev) => ({
        ...prev,
        [tabId]: {
          ...current,
          status: 'promoted',
        },
      }));
    },
    [tabContents],
  );

  const showFloatingScrolledPill =
    pendingDecisionCount > 0 && (forceScrolledAwayPill || decisionScrolledAway);

  const renderMainSessionPaper = () => (
    <div
      data-testid="session-main-paper"
      className="flex h-full min-h-0 flex-col bg-paper text-foreground"
    >
      <SessionTasksBar tasks={tasks} onSelectTask={handleSelectTask} />

      {actionNotice ? (
        <div
          role="status"
          data-testid="session-action-notice"
          className="flex items-center justify-between gap-2 border-b border-border-subtle bg-card px-4 py-1.5 text-xs text-muted-foreground"
        >
          <span className="min-w-0 truncate">{actionNotice}</span>
          <button
            type="button"
            onClick={() => {
              setActionNotice(null);
            }}
            className="shrink-0 cursor-pointer rounded-sm px-1.5 py-0.5 text-2xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {pick({ zh: '知道了', en: 'Dismiss' })}
          </button>
        </div>
      ) : null}

      {/* 中部可滚动对话消息流（与底部 Composer 共享精确 680px 列宽与水平内边距） */}
      <div
        ref={transcriptViewportRef}
        aria-label={pick(SESSION_WORKSPACE_COPY.transcriptRegionLabel)}
        data-testid="session-transcript-scroll"
        className="@container flex min-h-0 flex-1 flex-col overflow-y-auto"
      >
        <div className="mx-auto flex w-full max-w-[680px] flex-1 flex-col gap-4 px-6 py-4 @max-[520px]:px-4">
          {normalizedTimeline.length === 0 ? (
            <EmptySessionStarter
              botId={activeBot.id}
              botName={activeBot.name}
              botAvatar={activeBot.avatar}
              prompts={starterPrompts}
              onSelectPrompt={(promptText) => {
                setDraft(promptText);
                composerInputRef.current?.focus();
              }}
            />
          ) : (
            normalizedTimeline.map((item) => {
              switch (item.kind) {
                case 'tool_process':
                  return (
                    <ToolProcessRow
                      key={item.id}
                      summary={item.summary}
                      running={item.running}
                      durationLabel={item.durationLabel}
                      fileChips={item.fileChips}
                      details={item.details}
                      defaultExpanded={item.defaultExpanded}
                    />
                  );
                case 'assistant_message':
                  return (
                    <AssistantMessageBlock
                      key={item.id}
                      paragraphs={item.paragraphs}
                      codeBlock={item.codeBlock}
                      streaming={item.streaming}
                    />
                  );
                case 'user_message':
                  return (
                    <UserMessageBubble
                      key={item.id}
                      content={item.content}
                      chips={item.chips}
                    />
                  );
                case 'code_change_snapshot':
                  return (
                    <CodeChangeSnapshotCard
                      key={item.id}
                      snapshot={item.snapshot}
                      onOpenWorkbenchDiff={(targetTabId) => {
                        setLayout((prev) =>
                          openOrFocusWorkbenchTab({
                            layout: prev,
                            mainSessionTabId,
                            targetTabId,
                            viewport: workbenchViewportOverride,
                            splitRatio: DEFAULT_SESSION_SPLIT_RATIO,
                          }),
                        );
                      }}
                    />
                  );
                case 'side_question_fold':
                  return (
                    <SideQuestionFoldRow
                      key={item.id}
                      data={item.data}
                      active={isWorkbenchTabOpen(layout, item.data.tabId)}
                      onOpen={(foldData) => {
                        openSideQuestionTab(foldData.tabId, foldData.question);
                      }}
                    />
                  );
                case 'in_session_decision': {
                  const localizedOptions = localizeDecisionOptions(
                    item.options,
                    locale,
                  );
                  return (
                    <div
                      key={item.id}
                      ref={(el) => {
                        if (el) {
                          decisionAnchorMapRef.current.set(item.id, el);
                        } else {
                          decisionAnchorMapRef.current.delete(item.id);
                        }
                      }}
                      className="w-full min-w-0"
                    >
                      <InSessionDecisionCard
                        decisionId={item.id}
                        question={pick(item.question)}
                        state={item.state}
                        resolvedAnswer={
                          item.resolvedAnswer ? pick(item.resolvedAnswer) : null
                        }
                        taskTitle={item.taskTitle ? pick(item.taskTitle) : null}
                        waitLabel={item.waitLabel ? pick(item.waitLabel) : null}
                        options={localizedOptions}
                        multiSelect={item.multiSelect}
                        shortcutsEnabled={!pendingCommandApproval}
                        notes={item.notes}
                        contextAttachments={item.contextAttachments}
                        submitPhase={item.submitPhase}
                        errorMessage={
                          item.errorMessage ? pick(item.errorMessage) : null
                        }
                        onOpenDeck={() => {
                          handleOpenDeck({
                            taskId: item.taskId,
                            title: pick(item.question),
                          });
                        }}
                        onOpenTask={
                          item.taskId
                            ? () => {
                                handleOpenDeck({
                                  taskId: item.taskId,
                                  title: item.taskTitle
                                    ? pick(item.taskTitle)
                                    : pick(item.question),
                                });
                              }
                            : undefined
                        }
                        onSubmit={(payload) => {
                          handleDecisionSubmit(item.id, payload);
                        }}
                      />
                    </div>
                  );
                }
                case 'work_item_answer_receipt':
                  return (
                    <WorkItemAnswerReceiptRow
                      key={item.id}
                      question={item.question}
                      answerSummary={item.answerSummary}
                      onOpenDeck={() => {
                        handleOpenDeck({
                          taskId: item.workItemId,
                          title: pick(item.question),
                        });
                      }}
                    />
                  );
                case 'command_approval':
                  return (
                    <CommandApprovalInlineCard
                      key={item.id}
                      approval={item.approval}
                      onResolve={handleCommandApprovalResolve}
                    />
                  );
                case 'run_error':
                  return (
                    <SessionRunErrorBanner
                      key={item.id}
                      id={item.id}
                      errorCode={item.errorCode}
                      errorMessage={item.errorMessage}
                      timestamp={item.timestamp}
                      recovered={item.recovered}
                      onRetry={handleRetryRunError}
                    />
                  );
              }
            })
          )}
        </div>
      </div>

      {/* 底部纯净 Composer 槽位 + 独立悬浮 `ScrolledAwayDecisionPill`（位于 ComposerCard 上方 8px，绝不拼入卡片内） */}
      <div className="@container shrink-0 pt-1 pb-3">
        <div className="mx-auto flex w-full max-w-[680px] flex-col px-6 @max-[520px]:px-4">
          {showFloatingScrolledPill ? (
            <div className="mb-2 flex justify-center">
              <ScrolledAwayDecisionPill
                count={pendingDecisionCount}
                visible
                onJump={() => {
                  handleScrollToDecision();
                }}
              />
            </div>
          ) : null}

          <SessionWorkspaceComposer
            botName={activeBot.name}
            config={composerConfig}
            draft={draft}
            onDraftChange={setDraft}
            chips={chips}
            onAddFileChip={(filePath) => {
              const name = filePath.split('/').pop() ?? filePath;
              setChips((prev) => {
                if (prev.some((c) => c.label === name)) return prev;
                return [
                  ...prev,
                  { id: `chip-${filePath}`, type: 'file', label: name },
                ];
              });
            }}
            onRemoveChip={(chipId) => {
              setChips((prev) => prev.filter((c) => c.id !== chipId));
            }}
            modelSelection={modelSelection}
            onModelChange={setModelSelection}
            permissionMode={permissionMode}
            onPermissionChange={setPermissionMode}
            running={running}
            followUpMode={followUpMode}
            onFollowUpModeChange={setFollowUpMode}
            queuedItems={queuedItems}
            onPromoteQueueHead={handlePromoteQueueHead}
            onPromoteQueueItemToFront={handlePromoteQueueItemToFront}
            onRecallQueueItem={handleRecallQueueItem}
            onRemoveQueueItem={handleRemoveQueueItem}
            btwOpen={btwOpen}
            onToggleBtw={() => {
              openSideQuestionTab(defaultBtwTabId);
            }}
            onSubmitDraft={handleSubmitDraft}
            onStop={handleStopRunning}
            isMac={mac}
            inputRef={composerInputRef}
          />
        </div>
      </div>
    </div>
  );

  return (
    <div
      ref={rootRef}
      data-bot-floor=""
      data-testid="session-workspace-redesign"
      style={botFloorStyle}
      className={cn(
        'relative flex h-full min-h-0 w-full min-w-0 overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      <MacTrafficLightsDecoration visible={simulateMacTrafficLights} />

      <RedesignSidebar
        pinned={sidebarPinned}
        onPinnedChange={setSidebarPinned}
        hoverPeek={sidebarHoverPeek}
        onHoverPeekChange={setSidebarHoverPeek}
        lockExpanded={quotaPopoverOpen}
        needsYouItems={sidebarNeedsYou}
        ungroupedBots={sidebarUngroupedBots}
        groups={groups}
        activeBotId={activeBot.id}
        onSelectNav={onSelectNav}
        onSelectNeedsYou={(item) => {
          handleOpenDeck({ title: pick(item.title) });
        }}
        onToggleGroup={(groupId) => {
          setGroups((prev) =>
            prev.map((group) =>
              group.id === groupId
                ? { ...group, collapsed: !group.collapsed }
                : group,
            ),
          );
        }}
        quotaSlot={
          quotaProviders.length > 0
            ? ({ collapsed }) => (
                <ProviderQuotaPopover
                  variant={collapsed ? 'collapsed' : 'expanded'}
                  providers={quotaProviders}
                  activeProviderId={activeProviderId}
                  open={quotaPopoverOpen}
                  onOpenChange={setQuotaPopoverOpen}
                  nowMsOverride={nowMsOverride}
                />
              )
            : undefined
        }
        host={host}
        dndEnabled={dndEnabled}
        onToggleDnd={() => {
          setDndEnabled((prev) => !prev);
        }}
        themeMode={themeMode}
        onToggleTheme={() => {
          if (typeof document !== 'undefined') {
            document.documentElement.classList.toggle('dark');
          }
        }}
        simulateMacTrafficLights={simulateMacTrafficLights}
        isMac={mac}
      />

      <main
        aria-label={pick(SESSION_WORKSPACE_COPY.mainRegionLabel)}
        className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
      >
        <RedesignTopBar
          sidebarVisualState={sidebarVisualState}
          onToggleSidebar={() => {
            setSidebarPinned((prev) => !prev);
            setSidebarHoverPeek(false);
          }}
          canGoBack={canGoBack}
          canGoForward={canGoForward}
          zoomLevel="session"
          activeBot={activeBot}
          activeSession={activeSession}
          sessionMenuOpen={sessionMenuOpen}
          onOpenSessionMenu={() => {
            setSessionMenuOpen((prev) => !prev);
          }}
          backgroundProcessCount={backgroundProcessCount}
          onOpenBackgroundProcesses={() => {
            handleToggleSplitLayout();
          }}
          onNewSession={onNewSession}
          isMac={mac}
        />

        <div className="min-h-0 flex-1 overflow-hidden">
          <SplitWorkbenchCanvas
            layout={layout}
            onLayoutChange={setLayout}
            tabs={effectiveTabs}
            protectedSessionTabId={mainSessionTabId}
            viewportOverride={workbenchViewportOverride}
            className="pt-0"
            renderTabContent={(tab, ctx) => {
              if (tab.id === mainSessionTabId) {
                return renderMainSessionPaper();
              }
              return (
                <WorkbenchSideTabContent
                  tab={tab}
                  spec={tabContents[tab.id]}
                  context={ctx}
                  onSendBtwMessage={handleSendBtwMessage}
                  onMergeBtwConclusion={handleMergeBtwConclusion}
                  onPromoteBtw={handlePromoteBtw}
                />
              );
            }}
          />
        </div>
      </main>
    </div>
  );
}
