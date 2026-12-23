/**
 * `Redesign/10-SessionWorkspace`（主会话完整组合页）共享强类型与集中双语字典。
 *
 * 架构不变量：
 * 1. 所有面向用户的静态文案统一以 `LocalizedText`（`{ zh, en }`）声明并经 `useI18n().pick()` 消费，
 *    绝不修改全局 `lib/i18n/messages.ts`，也绝不在生产源码中裸写中文。
 * 2. 完整复用已合入的 `RedesignSidebar` / `RedesignTopBar` / `ProviderQuotaPopover` / `SessionTasksBar` /
 *    `InSessionDecisionCard` / `ScrolledAwayDecisionPill` / `SplitWorkbenchCanvas` / `SideQuestionPane` /
 *    `SideQuestionFoldRow` 与纯净 `Composer` 子原语，严禁重复实现或向 Composer 内联 `Needs you` 决策卡。
 * 3. 严禁暴露已废除的 `web` / `browser` / `terminal` 布尔工具开关，严禁具体 Bot 名带 `@` 前缀。
 */

import type {
  RedesignBotGroup,
  RedesignHostInfo,
  RedesignNeedsYouItem,
  RedesignSidebarBot,
  RedesignSidebarNavItemId,
  RedesignThemeMode,
  RedesignTopBarBot,
  RedesignTopBarSession,
} from '@/components/layouts/redesign';
import type { ProviderQuotaItem } from '@/components/provider-quota';
import type {
  DecisionAttachment,
  DecisionNoteEntry,
  DecisionOption,
  DecisionResolutionState,
  DecisionSubmitPayload,
  DecisionSubmitPhase,
  SessionTaskEntry,
} from '@/features/approvals';
import type {
  SideQuestionFoldRowData,
  SideQuestionMergeBlockReason,
  SideQuestionMessage,
  SideQuestionStatus,
  SplitWorkbenchTab,
} from '@/features/workspace-panel';
import type { ContextBreakdown, HarnessId, ReasoningEffort } from '@/lib/api';
import type {
  ComposerPermissionMode,
  FollowUpDeliveryMode,
  HarnessCapabilitySchema,
  QueuedComposerItem,
} from '@/lib/composer';
import type { LocalizedText } from '@/lib/i18n';
import type { ComposerChip } from '@/store/composer-drafts';
import type { SendKeyMode } from '@/store/prefs';
import type { LayoutNode, ViewportSize } from '@/store/workbench-layout';

/** 工具过程折叠行中的单条执行明细。 */
export interface TimelineToolDetail {
  id: string;
  toolName: string;
  summary: string | LocalizedText;
  status: 'done' | 'running' | 'failed';
  durationLabel?: string;
  outputPreview?: string | LocalizedText;
}

/** 对话流内的代码改动快照文件行。 */
export interface CodeChangeDiffLine {
  kind: 'ctx' | 'add' | 'del';
  lineNo: string;
  code: string;
}

/** 对话流内的代码改动快照卡片数据。 */
export interface CodeChangeSnapshotData {
  id: string;
  filePath: string;
  additions: number;
  deletions: number;
  summary?: string | LocalizedText;
  /** 关联右侧工作台 Diff 标签 ID（点击可直接打开/聚焦右侧代码面板）。 */
  workbenchTabId?: string;
  previewLines: readonly CodeChangeDiffLine[];
}

/** 会话内命令授权审批条的生命周期状态。 */
export type CommandApprovalStatus =
  'pending' | 'approved_once' | 'approved_always' | 'denied';

/** 会话内命令授权审批数据（使用 `.security-surface` 中性面，零大面积琥珀铺底）。 */
export interface CommandApprovalEntry {
  id: string;
  command: string;
  cwd: string;
  reason?: string | LocalizedText;
  status: CommandApprovalStatus;
  riskLevel?: 'standard' | 'high';
}

/** 主会话对话时间线条目联合类型。 */
export type SessionTimelineItem =
  | {
      kind: 'tool_process';
      id: string;
      summary: string | LocalizedText;
      running?: boolean;
      durationLabel?: string;
      fileChips?: readonly string[];
      details?: readonly TimelineToolDetail[];
      defaultExpanded?: boolean;
    }
  | {
      kind: 'assistant_message';
      id: string;
      paragraphs: readonly (string | LocalizedText)[];
      codeBlock?: {
        language: string;
        fileName?: string;
        code: string;
      };
      streaming?: boolean;
      timestamp?: string;
    }
  | {
      kind: 'user_message';
      id: string;
      content: string | LocalizedText;
      chips?: readonly string[];
      timestamp?: string;
      /**
       * 可选消息来源标识（如 `'app'` / `'work_item_ask_answered'` / `'work_item_comment'`），
       * 透传给真实 `parseWorkItemWakeNotice` 做来源白名单守卫，绝不误吞普通用户手打报文。
       */
      sourceKind?: string | null;
    }
  | {
      kind: 'code_change_snapshot';
      id: string;
      snapshot: CodeChangeSnapshotData;
    }
  | {
      kind: 'side_question_fold';
      id: string;
      data: SideQuestionFoldRowData;
    }
  | {
      kind: 'in_session_decision';
      id: string;
      /** 关联 `SessionTasksBar` 中的任务 ID，提交决策时即时联动扣减待办计数。 */
      taskId?: string | null;
      taskTitle?: string | LocalizedText | null;
      question: string | LocalizedText;
      waitLabel?: string | LocalizedText | null;
      options: readonly {
        id: string;
        label: string | LocalizedText;
        recommended?: boolean;
        disabled?: boolean;
      }[];
      multiSelect?: boolean;
      state: DecisionResolutionState;
      resolvedAnswer?: string | LocalizedText | null;
      notes?: readonly DecisionNoteEntry[];
      contextAttachments?: readonly DecisionAttachment[];
      submitPhase?: DecisionSubmitPhase;
      errorMessage?: string | LocalizedText | null;
    }
  | {
      /**
       * 已答复历史工作项或工作项留言的无框单行回执（`✓ 已回答 <问题…>` / `工作项留言 · <正文…>`），
       * 绝不把 `[work_item_ask_answered]` / `[work_item_comment]` 协议原文当用户气泡渲染。
       */
      kind: 'work_item_answer_receipt';
      id: string;
      variant?: 'ask_answered' | 'comment';
      workItemId?: string | null;
      question: string | LocalizedText;
      answerSummary?: string | LocalizedText | null;
      attachments?: readonly string[];
    }
  | {
      kind: 'command_approval';
      id: string;
      approval: CommandApprovalEntry;
    }
  | {
      kind: 'run_error';
      id: string;
      errorCode: string;
      errorMessage: string | LocalizedText;
      timestamp?: string;
      recovered?: boolean;
    };

/** 新会话空态下的推荐起步快捷指令。 */
export interface StarterQuickPrompt {
  id: string;
  label: string | LocalizedText;
  prompt: string | LocalizedText;
}

/** 右侧工作台代码 Diff 面板数据。 */
export interface WorkbenchDiffData {
  filePath: string;
  branch?: string;
  additions: number;
  deletions: number;
  lines: readonly CodeChangeDiffLine[];
}

/** 右侧工作台终端输出单行数据。 */
export interface WorkbenchTerminalLine {
  id: string;
  kind: 'cmd' | 'out' | 'success' | 'error' | 'muted';
  text: string;
}

/** 右侧工作台终端面板数据。 */
export interface WorkbenchTerminalData {
  shellLabel: string;
  cwd: string;
  running?: boolean;
  lines: readonly WorkbenchTerminalLine[];
}

/** 右侧工作台预览 / 工具输出面板数据。 */
export interface WorkbenchPreviewData {
  url: string;
  title: string | LocalizedText;
  statusLabel: string | LocalizedText;
  checks: readonly {
    id: string;
    label: string | LocalizedText;
    passed: boolean;
  }[];
  summary: string | LocalizedText;
}

/** 右侧工作台标签内容映射模型（支持 `/btw` 旁问、代码 Diff、终端、预览/工具输出）。 */
export type WorkbenchTabContentSpec =
  | {
      kind: 'btw';
      title: string | LocalizedText;
      status: SideQuestionStatus;
      messages: readonly SideQuestionMessage[];
      mergeBlockedReason?: SideQuestionMergeBlockReason | null;
    }
  | {
      kind: 'diff';
      data: WorkbenchDiffData;
    }
  | {
      kind: 'terminal';
      data: WorkbenchTerminalData;
    }
  | {
      kind: 'preview';
      data: WorkbenchPreviewData;
    };

/** 纯净 Composer 的外部初始/受控配置。 */
export interface SessionWorkspaceComposerConfig {
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast?: boolean;
  permissionMode: ComposerPermissionMode;
  supportsLiveSteer?: boolean;
  supportsSmartAuto?: boolean;
  sendKeyMode?: SendKeyMode;
  followUpMode?: FollowUpDeliveryMode;
  projectLabel?: string;
  branchLabel?: string;
  ctxTokens: number;
  ctxPrevTokens?: number;
  ctxWindow: number;
  ctxBreakdown?: ContextBreakdown | null;
  initialDraft?: string;
  initialChips?: readonly Exclude<ComposerChip, { type: 'bot' }>[];
  initialQueuedItems?: readonly QueuedComposerItem[];
  filePaths?: readonly string[];
  catalog?: Record<HarnessId, HarnessCapabilitySchema>;
}

/** `SessionWorkspaceRedesign` 完整组件 Props。 */
export interface SessionWorkspaceRedesignProps {
  /** 当前归属 Bot（驱动 `[data-bot-floor]` 色相微光与顶栏头像）。 */
  activeBot: RedesignTopBarBot;
  /** 当前活跃会话元信息（驱动无框 `›` 路径面包屑与次级来源文字）。 */
  activeSession: RedesignTopBarSession;
  /** 左侧栏「等你处理」条目。 */
  sidebarNeedsYou?: readonly RedesignNeedsYouItem[];
  /** 左侧栏未分组 Bot 列表。 */
  sidebarUngroupedBots?: readonly RedesignSidebarBot[];
  /** 左侧栏 Bot 分组列表。 */
  sidebarGroups?: readonly RedesignBotGroup[];
  /** 左侧栏左下角多供应商额度列表。 */
  quotaProviders?: readonly ProviderQuotaItem[];
  /** 活跃会话供应商 ID（供 `ProviderQuotaPopover` 聚焦）。 */
  activeProviderId?: string | null;
  /** 左侧栏底部主机状态。 */
  host?: RedesignHostInfo;
  /** 侧栏初始是否固定展开（默认 `false` 收起至 72px）。 */
  defaultSidebarPinned?: boolean;
  /** 顶栏可后退 / 前进态。 */
  canGoBack?: boolean;
  canGoForward?: boolean;
  /** 顶栏右侧运行中后台进程数。 */
  backgroundProcessCount?: number;
  /** 当前会话关联任务列表（供 `SessionTasksBar` 渲染）。 */
  initialTasks?: readonly SessionTaskEntry[];
  /** 当前会话对话流时间线条目。 */
  initialTimeline?: readonly SessionTimelineItem[];
  /** 当前会话初始是否处于流式运行中。 */
  initialRunning?: boolean;
  /** 空新会话推荐起步快捷指令。 */
  starterPrompts?: readonly StarterQuickPrompt[];
  /** 初始二叉树分屏布局（默认仅含主会话单格）。 */
  initialLayout?: LayoutNode;
  /** 分屏工作台标签元数据字典。 */
  initialTabs?: Readonly<Record<string, SplitWorkbenchTab>>;
  /** 受保护主会话标签 ID（默认 `'session:main'`）。 */
  mainSessionTabId?: string;
  /** 默认右侧旁问 `/btw` 标签 ID（点击 Composer `?` 钮时打开/聚焦）。 */
  defaultBtwTabId?: string;
  /** 默认右侧分屏切换目标标签 ID（`⌘\` 从单栏展开时使用）。 */
  defaultSplitSideTabId?: string;
  /** 右侧各工具/旁问标签的内容映射。 */
  initialTabContents?: Readonly<Record<string, WorkbenchTabContentSpec>>;
  /** 纯净 Composer 初始配置。 */
  composerConfig: SessionWorkspaceComposerConfig;
  /** 强制展示悬浮 `ScrolledAwayDecisionPill`（用于确定性展示滚离态）。 */
  forceScrolledAwayPill?: boolean;
  /** 传给 `SplitWorkbenchCanvas` 的可选视口尺寸覆写（用于 Storybook 720px/960px 帧校验）。 */
  workbenchViewportOverride?: ViewportSize;
  /** 是否模拟 macOS 红绿灯留白。 */
  simulateMacTrafficLights?: boolean;
  /** 是否按 macOS 展示快捷键标签。 */
  isMac?: boolean;
  /** 供 `ProviderQuotaPopover` 注入稳定时间戳（保证快照与对比测试确定性）。 */
  nowMsOverride?: number;
  /** 回调：点击决策卡「展开一叠」或任务胶囊打开 Deck。 */
  onOpenDeck?: (context: { taskId?: string | null; title?: string }) => void;
  /** 回调：提交方案 A 决策。 */
  onDecisionSubmit?: (
    decisionId: string,
    payload: DecisionSubmitPayload,
  ) => void;
  /** 回调：提交主输入框消息。 */
  onSendMessage?: (text: string, mode: 'send' | FollowUpDeliveryMode) => void;
  /** 回调：点击侧栏导航或新建会话。 */
  onSelectNav?: (id: RedesignSidebarNavItemId) => void;
  onNewSession?: () => void;
  /** 回调：点击命令授权操作。 */
  onResolveCommandApproval?: (
    approvalId: string,
    decision: Exclude<CommandApprovalStatus, 'pending'>,
  ) => void;
  /** 回调：点击运行失败重试。 */
  onRetryRunError?: (errorId: string) => void;
  /** 外部容器主题态覆写（未传时自动读取文档 `.dark` 类）。 */
  themeMode?: RedesignThemeMode;
  className?: string;
}

/** 集中双语静态文案字典（100% 经 `useI18n().pick()` 消费）。 */
export const SESSION_WORKSPACE_COPY = {
  mainRegionLabel: { zh: '主会话工作区', en: 'Main session workspace' },
  transcriptRegionLabel: { zh: '对话消息流', en: 'Conversation transcript' },
  composerRegionLabel: { zh: '消息输入区', en: 'Message composer' },
  composerPlaceholder: {
    zh: '告诉 {bot} 要做什么…',
    en: 'Tell {bot} what to do…',
  },
  composerPlaceholderGeneric: {
    zh: '输入消息，或键入 / 使用指令…',
    en: 'Type a message, or / for commands…',
  },
  sideQuestionTooltip: { zh: '旁问 /btw', en: 'Side question /btw' },
  sideQuestionAria: {
    zh: '打开或聚焦旁问面板',
    en: 'Open or focus side question',
  },
  splitToggleTooltip: { zh: '切换分屏工作台', en: 'Toggle split workbench' },
  worktreeUnbound: { zh: '未绑定工作目录', en: 'No workspace bound' },
  sendHintEnter: { zh: 'Enter 发送', en: 'Enter to send' },
  sendHintCmdEnter: { zh: '⌘↩ 发送', en: '⌘↩ to send' },
  sendHintCtrlEnter: { zh: 'Ctrl+↩ 发送', en: 'Ctrl+↩ to send' },
  queueReverseMac: { zh: '⌘↩ 排队', en: '⌘↩ queue' },
  queueReverseWin: { zh: 'Ctrl+↩ 排队', en: 'Ctrl+↩ queue' },
  steerMode: { zh: '插队', en: 'Steer' },
  queueMode: { zh: '排队', en: 'Queue' },
  queueNextTurnOnly: { zh: '排队（下一轮发送）', en: 'Queue (next turn)' },
  stopAction: { zh: '停止', en: 'Stop' },
  answeredPrefix: { zh: '已回答', en: 'Answered' },
  workItemCommentPrefix: { zh: '工作项留言', en: 'Work item comment' },
  workItemQuestionFallback: { zh: '工作项提问', en: 'Work item question' },
  workItemCommentFallback: { zh: '收到新留言', en: 'New comment' },
  sessionMenuToggleSplit: {
    zh: '切换分屏工作台',
    en: 'Toggle split workbench',
  },
  sessionMenuOpenBtw: { zh: '打开旁问 /btw', en: 'Open side question /btw' },
  sessionMenuOpenDeck: { zh: '在一叠中查看任务', en: 'View tasks in Deck' },
  sessionMenuNewSession: { zh: '新建会话', en: 'New session' },
  sessionMenuRegion: { zh: '会话操作菜单', en: 'Session actions menu' },
  streamingLabel: { zh: '正在思考并生成回复…', en: 'Thinking and generating…' },
  openInWorkbench: { zh: '在工作台查看 Diff', en: 'Inspect diff in workbench' },
  commandApprovalTitle: { zh: '需要命令授权', en: 'Command approval required' },
  commandApprovalHighRisk: { zh: '高影响操作', en: 'High impact' },
  commandApproveOnce: { zh: '允许一次', en: 'Allow once' },
  commandApproveAlways: { zh: '始终允许', en: 'Always allow' },
  commandDeny: { zh: '拒绝', en: 'Deny' },
  commandAllowedOnceReceipt: {
    zh: '已允许执行命令',
    en: 'Allowed command once',
  },
  commandAllowedAlwaysReceipt: {
    zh: '已设为始终允许',
    en: 'Always allowed command',
  },
  commandDeniedReceipt: { zh: '已拒绝执行命令', en: 'Denied command' },
  shortcutsPausedHint: {
    zh: '有待确认命令，上方 1–9 速选键已暂停',
    en: '1–9 quick keys paused while command approval is pending',
  },
  runErrorHeading: { zh: '本轮执行中断', en: 'Run interrupted' },
  runErrorRetry: { zh: '重试本轮', en: 'Retry run' },
  runErrorRecovered: { zh: '已重新发起执行', en: 'Retrying execution…' },
  emptyGreeting: {
    zh: '新会话已就绪',
    en: 'Ready for a new session',
  },
  emptyPromptsLabel: { zh: '快捷起步指令', en: 'Quick starter prompts' },
  slashCommandsHeader: { zh: '斜杠命令', en: 'Slash commands' },
  slashCmdPlanDesc: {
    zh: '先给出执行方案再动手',
    en: 'Draft a plan before editing',
  },
  slashCmdReviewDesc: {
    zh: '按边界与风险审查改动',
    en: 'Review diff for risks',
  },
  slashCmdCompactDesc: {
    zh: '压缩早期对话上下文',
    en: 'Compact earlier context',
  },
  slashCmdBtwDesc: {
    zh: '在右侧分屏开一条旁问',
    en: 'Open a side question in split pane',
  },
  deckFeedbackPrefix: { zh: '已在一叠中定位', en: 'Opened in Deck' },
  clearTerminal: { zh: '清屏', en: 'Clear' },
  terminalCleared: { zh: '终端输出已清空', en: 'Terminal output cleared' },
  diffHeaderAdditions: { zh: '处新增', en: 'additions' },
  diffHeaderDeletions: { zh: '处删除', en: 'deletions' },
  toolDetailsToggle: { zh: '展开或收起过程明细', en: 'Toggle process details' },
  previewChecksTitle: { zh: '实时门禁状态', en: 'Live checks' },
  workspaceSideTabTitle: { zh: '工作台', en: 'Workbench' },
  btwDefaultTitle: { zh: '临时旁问', en: 'Quick side question' },
  btwConclusionAdded: {
    zh: '已记录旁问结论',
    en: 'Side question conclusion recorded',
  },
} as const satisfies Record<string, LocalizedText>;

/** 格式化单选/多选标签文本辅助类型（内部复用）。 */
export type ResolvedDecisionOption = DecisionOption;
