import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect, type ReactNode } from 'react';
import { fn } from 'storybook/test';

import type {
  SessionTimelineItem,
  SessionWorkspaceComposerConfig,
  SessionWorkspaceRedesignProps,
  StarterQuickPrompt,
  WorkbenchTabContentSpec,
} from './session-workspace-types';
import { SessionWorkspaceRedesign } from './SessionWorkspaceRedesign';

import {
  RedesignLocaleContext,
  type RedesignBotGroup,
  type RedesignHostInfo,
  type RedesignNeedsYouItem,
  type RedesignSidebarBot,
  type RedesignTopBarBot,
  type RedesignTopBarSession,
} from '@/components/layouts/redesign';
import type { ProviderQuotaItem } from '@/components/provider-quota';
import type { SessionTaskEntry } from '@/features/approvals';
import type { SplitWorkbenchTab } from '@/features/workspace-panel';
import { useI18n, type Locale } from '@/hooks/use-i18n';
import type { HarnessId } from '@/lib/api';
import {
  emptyHarnessCapabilities,
  type HarnessCapabilitySchema,
  type QueuedComposerItem,
} from '@/lib/composer';
import { pickText } from '@/lib/i18n';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  createSinglePaneLayout,
  type LayoutNode,
} from '@/store/workbench-layout';

const FIXED_NOW_MS = Date.parse('2026-12-23T09:00:00.000Z');
const minutesFromNow = (mins: number) =>
  new Date(FIXED_NOW_MS + mins * 60_000).toISOString();

const MAIN_SESSION_TAB_ID = 'session:main';
const BTW_MIGRATION_TAB_ID = 'btw:migration-00009';
const DIFF_ONEBOT_TAB_ID = 'file:onebot-go';
const TERMINAL_TEST_TAB_ID = 'term:go-test';
const PREVIEW_CHECK_TAB_ID = 'browser:release-preview';

/** 隔离式双语作用域：切换英文 Story 时同步更新 prefs 与 RedesignLocaleContext，并在卸载时还原原语言防止污染其他并发 Story。 */
function StoryLocaleScope({
  locale,
  children,
}: {
  locale: Locale;
  children: ReactNode;
}) {
  useLayoutEffect(() => {
    const previous = getPrefsState().locale;
    if (previous !== locale) {
      getPrefsActions().setLocale(locale);
    }
    return () => {
      if (getPrefsState().locale !== previous) {
        getPrefsActions().setLocale(previous);
      }
    };
  }, [locale]);

  return (
    <RedesignLocaleContext.Provider value={locale}>
      {children}
    </RedesignLocaleContext.Provider>
  );
}

/** 构造贴合设计稿的真实多引擎模型能力目录（用于交互打开 `ModelPickerPopover` 与思考强度浮层）。 */
function buildStoryCatalog(): Record<HarnessId, HarnessCapabilitySchema> {
  const base = emptyHarnessCapabilities();
  return {
    ...base,
    agy: {
      ...base.agy,
      installed: true,
      healthy: true,
      supportsLiveSteer: true,
      models: [
        {
          id: 'gemini-neon',
          name: 'Gemini Neon',
          harness: 'agy',
          contextWindow: 1_000_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh'],
          defaultEffort: 'high',
          fast: true,
          ultracode: false,
          available: true,
        },
        {
          id: 'gemini-carbon',
          name: 'Gemini Carbon',
          harness: 'agy',
          contextWindow: 1_000_000,
          effort_levels: ['low', 'medium', 'high'],
          defaultEffort: 'medium',
          fast: true,
          ultracode: false,
          available: true,
        },
      ],
    },
    claude: {
      ...base.claude,
      installed: true,
      healthy: true,
      supportsLiveSteer: true,
      models: [
        {
          id: 'claude-sonnet-4-6',
          name: 'Claude Sonnet 4.6',
          harness: 'claude',
          contextWindow: 1_000_000,
          effort_levels: ['low', 'medium', 'high', 'max'],
          defaultEffort: 'high',
          fast: true,
          ultracode: true,
          available: true,
        },
      ],
    },
    codex: {
      ...base.codex,
      installed: true,
      healthy: true,
      supportsLiveSteer: true,
      models: [
        {
          id: 'gpt-5-5-codex',
          name: 'GPT-5.5 Codex',
          harness: 'codex',
          contextWindow: 400_000,
          effort_levels: ['low', 'medium', 'high', 'xhigh'],
          defaultEffort: 'high',
          fast: false,
          ultracode: false,
          available: true,
        },
      ],
    },
  };
}

const STORY_CATALOG = buildStoryCatalog();

const MAIN_SESSION: RedesignTopBarSession = {
  id: 'sess-main-release',
  title: { zh: '主对话', en: 'Main chat' },
  source: { zh: '后端', en: 'Backend' },
};

const SAMPLE_HOST: RedesignHostInfo = {
  id: 'host-local',
  label: { zh: '本机 Mac', en: 'This Mac' },
  status: 'online',
};

const SAMPLE_QUOTA_PROVIDERS: readonly ProviderQuotaItem[] = [
  {
    providerId: 'claude',
    displayName: 'Claude',
    iconKey: 'claude',
    billingKind: 'windowed',
    isActiveInSession: true,
    accountLabel: 'Max',
    canSwitchAccount: true,
    windows: [
      {
        id: '5h',
        label: { zh: '5 小时窗口', en: '5h window' },
        usedPercent: 36,
        resetsAt: minutesFromNow(138),
      },
      {
        id: 'weekly',
        label: { zh: '本周窗口', en: 'Weekly' },
        usedPercent: 19,
        resetsAt: minutesFromNow(4_560),
      },
    ],
  },
  {
    providerId: 'antigravity',
    displayName: 'Antigravity',
    iconKey: 'antigravity',
    billingKind: 'windowed',
    accountLabel: 'alan@gmail.com',
    canSwitchAccount: true,
    poolGroups: [
      {
        id: 'gemini-pool',
        label: { zh: 'Gemini 模型池', en: 'Gemini pool' },
        windows: [
          {
            id: 'gemini-neon',
            label: 'Gemini Neon',
            usedPercent: 22,
            resetsAt: minutesFromNow(195),
          },
        ],
      },
    ],
  },
  {
    providerId: 'codex',
    displayName: 'Codex',
    iconKey: 'codex',
    billingKind: 'windowed',
    accountLabel: 'Plus',
    windows: [
      {
        id: 'codex-5h',
        label: { zh: '5 小时窗口', en: '5h window' },
        usedPercent: 28,
        resetsAt: minutesFromNow(110),
      },
    ],
  },
];

/** 按当前语言构造 100% 双语一致的夹具集合（宽屏切 `en` 零 CJK 混排）。 */
function buildLocalizedStoryData(locale: Locale) {
  const leadName = pickText(locale, { zh: '主控', en: 'Lead' });
  const frontendName = pickText(locale, { zh: '前端', en: 'Frontend' });
  const backendName = pickText(locale, { zh: '后端', en: 'Backend' });
  const designerName = pickText(locale, { zh: '设计', en: 'Design' });
  const releaseNotesChip = pickText(locale, {
    zh: '0.9.2 版本说明.md',
    en: 'release-notes-0.9.2.md',
  });

  const activeBot: RedesignTopBarBot = {
    id: 'bot-lead',
    name: leadName,
    avatar: 'preset:lead',
    sessionCount: 12,
  };

  const sidebarNeedsYou: readonly RedesignNeedsYouItem[] = [
    {
      id: 'ny-1',
      title: {
        zh: '设置页改版放 12 月还是 1 月？',
        en: 'Ship settings redesign in Dec or Jan?',
      },
      botId: 'bot-lead',
      botName: leadName,
      botAvatar: 'preset:lead',
      waitingDuration: { zh: '40 分钟', en: '40m' },
      waitingMinutes: 40,
      active: true,
    },
    {
      id: 'ny-2',
      title: {
        zh: 'OneBot 默认用哪种连接？',
        en: 'Default OneBot transport mode?',
      },
      botId: 'bot-backend',
      botName: backendName,
      botAvatar: 'preset:backend',
      waitingDuration: { zh: '14 分钟', en: '14m' },
      waitingMinutes: 14,
    },
    {
      id: 'ny-3',
      title: {
        zh: '连接器空状态选哪一版？',
        en: 'Which empty state for Connectors?',
      },
      botId: 'bot-designer',
      botName: designerName,
      botAvatar: 'preset:designer',
      waitingDuration: { zh: '8 分钟', en: '8m' },
      waitingMinutes: 8,
    },
  ];

  const sidebarUngroupedBots: readonly RedesignSidebarBot[] = [
    {
      id: 'bot-lead',
      name: leadName,
      avatar: 'preset:lead',
      lastSummary: {
        zh: '设置页改版放 12 月还是 1 月？',
        en: 'Dec or Jan for settings redesign?',
      },
      lastActivityTime: { zh: '刚刚', en: 'now' },
      status: 'needs_you',
      pendingCount: 1,
      unread: true,
    },
  ];

  const sidebarGroups: readonly RedesignBotGroup[] = [
    {
      id: 'grp-product',
      name: { zh: '产品研发', en: 'Product Engineering' },
      collapsed: false,
      bots: [
        {
          id: 'bot-frontend',
          name: frontendName,
          avatar: 'preset:frontend',
          lastSummary: {
            zh: '联调主会话分屏工作台',
            en: 'Integrating split session workbench',
          },
          lastActivityTime: '2m',
          status: 'running',
        },
        {
          id: 'bot-backend',
          name: backendName,
          avatar: 'preset:backend',
          lastSummary: {
            zh: 'OneBot 默认用哪种连接？',
            en: 'Default OneBot transport mode?',
          },
          lastActivityTime: '4m',
          status: 'needs_you',
          pendingCount: 1,
        },
        {
          id: 'bot-designer',
          name: designerName,
          avatar: 'preset:designer',
          lastSummary: {
            zh: '定稿 10-SessionWorkspace',
            en: 'Finalized 10-SessionWorkspace spec',
          },
          lastActivityTime: '18m',
          status: 'idle',
        },
      ],
    },
  ];

  const tasks: readonly SessionTaskEntry[] = [
    {
      id: 'task-dec-scope',
      title: pickText(locale, { zh: '12 月发布范围', en: 'Dec release scope' }),
      status: 'needs_you',
      ageLabel: '40m',
    },
    {
      id: 'task-connectors',
      title: pickText(locale, {
        zh: '连接器拆分并合并',
        en: 'Split & merge connectors',
      }),
      status: 'in_progress',
      ageLabel: '12m',
    },
    {
      id: 'task-changelog',
      title: pickText(locale, {
        zh: '更新 0.9.2 发版说明',
        en: 'Update 0.9.2 release notes',
      }),
      status: 'in_progress',
      ageLabel: '6m',
    },
    {
      id: 'task-notarize',
      title: pickText(locale, {
        zh: 'macOS 公证校验',
        en: 'macOS notarization check',
      }),
      status: 'waiting',
      ageLabel: '3m',
    },
    {
      id: 'task-done-1',
      title: pickText(locale, {
        zh: '同步 OpenAPI 契约',
        en: 'Sync OpenAPI contract',
      }),
      status: 'done',
      ageLabel: '1h',
    },
    {
      id: 'task-done-2',
      title: pickText(locale, {
        zh: '合并无框顶栏面包屑',
        en: 'Merge borderless topbar breadcrumb',
      }),
      status: 'done',
      ageLabel: '2h',
    },
    {
      id: 'task-done-3',
      title: pickText(locale, {
        zh: '验证 SQLite 00009 迁移',
        en: 'Verify SQLite 00009 migration',
      }),
      status: 'done',
      ageLabel: '3h',
    },
  ];

  const timeline: readonly SessionTimelineItem[] = [
    {
      kind: 'tool_process',
      id: 'proc-1',
      summary: {
        zh: '已核对 4 个改动分支与发布日程',
        en: 'Checked 4 active branches against release schedule',
      },
      durationLabel: '1.8s',
      fileChips: [releaseNotesChip],
      details: [
        {
          id: 'd-1',
          toolName: 'git.diff',
          summary: {
            zh: '比对 connector-split 与 settings-overhaul 重叠文件集合',
            en: 'Compared overlapping files between connector-split and settings-overhaul',
          },
          status: 'done',
          durationLabel: '0.7s',
          outputPreview:
            'client/packages/app/src/features/settings/components/SettingsPage.tsx\nclient/packages/app/src/config/paths.ts',
        },
        {
          id: 'd-2',
          toolName: 'read_file',
          summary: {
            zh: '读取 0.9.2 发布窗口与冻结里程碑',
            en: 'Read 0.9.2 release window and freeze milestones',
          },
          status: 'done',
          durationLabel: '1.1s',
        },
      ],
    },
    {
      kind: 'assistant_message',
      id: 'asst-1',
      paragraphs: [
        {
          zh: '查过了：设置页改版和连接器拆分会改到同一批文件，一起放要多花两天解决合并冲突。建议 12 月先发连接器拆分，设置页改版挪到 1 月窗口。',
          en: 'Checked both branches: the settings redesign and connector split touch the same routing files, adding roughly two days of merge resolution. Recommend shipping the connector split in December and moving settings to January.',
        },
      ],
    },
    {
      kind: 'user_message',
      id: 'user-1',
      sourceKind: 'app',
      content: {
        zh: '下午我外出，把需要我拍板的整理成明确选项，我直接点选。',
        en: 'I will be away this afternoon — put the release decision into clear options so I can pick directly.',
      },
    },
    {
      kind: 'side_question_fold',
      id: 'btw-fold-1',
      data: {
        id: 'btw-fold-1',
        tabId: BTW_MIGRATION_TAB_ID,
        question: {
          zh: '合并冲突会影响 00009 数据库迁移吗？',
          en: 'Will merge conflicts affect the 00009 SQLite migration?',
        },
        status: 'merged',
        conclusionSummary: {
          zh: '结论已带回：两批改动不涉及 SQLite schema 变更，00009 迁移脚本可独立合入 dev。',
          en: 'Conclusion brought back: neither branch touches SQLite schema; migration 00009 can land on dev independently.',
        },
      },
    },
    {
      kind: 'in_session_decision',
      id: 'dec-release-scope',
      taskId: 'task-dec-scope',
      taskTitle: { zh: '12 月发布范围', en: 'Dec release scope' },
      question: {
        zh: '设置页改版放 12 月还是 1 月？',
        en: 'Ship settings redesign in Dec or Jan?',
      },
      waitLabel: { zh: '40 分钟', en: '40m' },
      state: 'pending',
      options: [
        {
          id: 'opt-jan',
          label: {
            zh: '挪到 1 月，12 月先发连接器拆分',
            en: 'Move to Jan; ship connector split in Dec',
          },
          recommended: true,
        },
        {
          id: 'opt-dec',
          label: {
            zh: '仍放 12 月，接受多两天合并成本',
            en: 'Keep in Dec and absorb two merge days',
          },
        },
      ],
    },
  ];

  return {
    activeBot,
    sidebarNeedsYou,
    sidebarUngroupedBots,
    sidebarGroups,
    tasks,
    timeline,
    releaseNotesChip,
  };
}

const WORKBENCH_TABS: Record<string, SplitWorkbenchTab> = {
  [BTW_MIGRATION_TAB_ID]: {
    id: BTW_MIGRATION_TAB_ID,
    kind: 'btw',
    title: {
      zh: '合并冲突会影响迁移吗',
      en: 'Does conflict affect migration?',
    },
    sessionId: MAIN_SESSION.id,
  },
  [DIFF_ONEBOT_TAB_ID]: {
    id: DIFF_ONEBOT_TAB_ID,
    kind: 'file',
    title: 'onebot.go',
  },
  [TERMINAL_TEST_TAB_ID]: {
    id: TERMINAL_TEST_TAB_ID,
    kind: 'terminal',
    title: { zh: '终端', en: 'Terminal' },
    running: true,
  },
  [PREVIEW_CHECK_TAB_ID]: {
    id: PREVIEW_CHECK_TAB_ID,
    kind: 'browser',
    title: '127.0.0.1:6006',
  },
};

const WORKBENCH_CONTENTS: Record<string, WorkbenchTabContentSpec> = {
  [BTW_MIGRATION_TAB_ID]: {
    kind: 'btw',
    title: {
      zh: '合并冲突会影响迁移吗',
      en: 'Does conflict affect migration?',
    },
    status: 'ready',
    messages: [
      {
        id: 'btw-1',
        role: 'user',
        content: {
          zh: '连接器拆分和设置页改版的冲突，会波及 00009 数据库迁移脚本吗？',
          en: 'Will conflicts between connector split and settings redesign affect migration 00009?',
        },
      },
      {
        id: 'btw-2',
        role: 'assistant',
        content: {
          zh: '不会。我核对了两条分支的 diff：\n\n1. 连接器拆分只改动前端配置层与 HTTP handler，不碰 migration 目录；\n2. 00009 迁移脚本仅新增 work_item_source_anchor 索引，可安全随 12 月批次先行合入 dev。',
          en: 'No. I checked both diffs:\n\n1. Connector split only touches frontend config and HTTP handlers, never migrations;\n2. Migration 00009 only adds the work_item_source_anchor index and can safely merge into dev first.',
        },
      },
    ],
  },
  [DIFF_ONEBOT_TAB_ID]: {
    kind: 'diff',
    data: {
      filePath: 'server/biz/service/connector/onebot.go',
      branch: 'feat/connector-split',
      additions: 14,
      deletions: 3,
      lines: [
        { kind: 'ctx', lineNo: '18', code: 'type OneBotConfig struct {' },
        { kind: 'ctx', lineNo: '19', code: '    Endpoint string' },
        {
          kind: 'add',
          lineNo: '20',
          code: '    Mode     TransportMode // forward | reverse',
        },
        { kind: 'ctx', lineNo: '21', code: '}' },
        {
          kind: 'del',
          lineNo: '',
          code: 'func NewClient(cfg OneBotConfig) *Client {',
        },
        {
          kind: 'add',
          lineNo: '23',
          code: 'func NewClient(ctx context.Context, cfg OneBotConfig) (*Client, error) {',
        },
        { kind: 'add', lineNo: '24', code: '    if cfg.Mode == "" {' },
        { kind: 'add', lineNo: '25', code: '        cfg.Mode = ModeForward' },
        { kind: 'add', lineNo: '26', code: '    }' },
        {
          kind: 'add',
          lineNo: '27',
          code: '    return dialWithBackoff(ctx, cfg)',
        },
        { kind: 'ctx', lineNo: '28', code: '}' },
      ],
    },
  },
  [TERMINAL_TEST_TAB_ID]: {
    kind: 'terminal',
    data: {
      shellLabel: 'zsh',
      cwd: '~/code/ello/server',
      running: true,
      lines: [
        {
          id: 't-1',
          kind: 'cmd',
          text: '$ go test -race ./biz/service/connector/...',
        },
        {
          id: 't-2',
          kind: 'out',
          text: '=== RUN   TestOneBotForwardTransportReconnect',
        },
        {
          id: 't-3',
          kind: 'success',
          text: '--- PASS: TestOneBotForwardTransportReconnect (0.14s)',
        },
        {
          id: 't-4',
          kind: 'out',
          text: '=== RUN   TestMigration00009SourceAnchorIndex',
        },
        {
          id: 't-5',
          kind: 'success',
          text: '--- PASS: TestMigration00009SourceAnchorIndex (0.08s)',
        },
        {
          id: 't-6',
          kind: 'muted',
          text: 'ok  ./biz/service/connector  0.29s',
        },
      ],
    },
  },
  [PREVIEW_CHECK_TAB_ID]: {
    kind: 'preview',
    data: {
      url: 'http://127.0.0.1:6006/?path=/story/redesign-10-sessionworkspace',
      title: {
        zh: 'Storybook 双主题门禁预览',
        en: 'Storybook Dual-Theme Check',
      },
      statusLabel: { zh: '就绪', en: 'Ready' },
      summary: {
        zh: '已验证 Light / Dark 双主题下四级中性明度阶梯、无框面包屑与方案 A 决策卡收敛。',
        en: 'Verified 4-level neutral dark elevation, borderless breadcrumbs, and Scheme A decision convergence in Light and Dark themes.',
      },
      checks: [
        {
          id: 'c-1',
          label: { zh: 'axe-core 无障碍 0 违规', en: 'axe-core 0 violations' },
          passed: true,
        },
        {
          id: 'c-2',
          label: {
            zh: '对话流与 Composer 严格 0px 对齐',
            en: 'Transcript & Composer 0px horizontal alignment',
          },
          passed: true,
        },
      ],
    },
  },
};

const DUAL_SPLIT_LAYOUT: LayoutNode = {
  type: 'split',
  id: 's-main',
  dir: 'row',
  ratio: 0.57,
  a: {
    type: 'group',
    id: 'g-session',
    tabs: [MAIN_SESSION_TAB_ID],
    active: MAIN_SESSION_TAB_ID,
  },
  b: {
    type: 'group',
    id: 'g-tools',
    tabs: [BTW_MIGRATION_TAB_ID, DIFF_ONEBOT_TAB_ID, TERMINAL_TEST_TAB_ID],
    active: BTW_MIGRATION_TAB_ID,
  },
};

const BASE_COMPOSER_CONFIG: SessionWorkspaceComposerConfig = {
  engine: 'agy',
  model: 'gemini-neon',
  effort: 'high',
  fast: false,
  permissionMode: 'accept_edits',
  supportsLiveSteer: true,
  supportsSmartAuto: true,
  sendKeyMode: 'enter',
  followUpMode: 'steer',
  projectLabel: 'ello',
  branchLabel: 'dev',
  ctxTokens: 76_400,
  ctxPrevTokens: 76_400,
  ctxWindow: 1_000_000,
  filePaths: [
    'client/packages/app/src/store/workbench-layout.ts',
    'server/biz/service/connector/onebot.go',
    'docs/product/05-sessions-composer-and-context.md',
  ],
  catalog: STORY_CATALOG,
};

const DEFAULT_STORY_DATA = buildLocalizedStoryData('zh-CN');

const BASE_PROPS: SessionWorkspaceRedesignProps = {
  activeBot: DEFAULT_STORY_DATA.activeBot,
  activeSession: MAIN_SESSION,
  sidebarNeedsYou: DEFAULT_STORY_DATA.sidebarNeedsYou,
  sidebarUngroupedBots: DEFAULT_STORY_DATA.sidebarUngroupedBots,
  sidebarGroups: DEFAULT_STORY_DATA.sidebarGroups,
  quotaProviders: SAMPLE_QUOTA_PROVIDERS,
  activeProviderId: 'claude',
  host: SAMPLE_HOST,
  canGoBack: true,
  canGoForward: false,
  backgroundProcessCount: 2,
  initialTasks: DEFAULT_STORY_DATA.tasks,
  initialTimeline: DEFAULT_STORY_DATA.timeline,
  initialTabs: WORKBENCH_TABS,
  initialTabContents: WORKBENCH_CONTENTS,
  mainSessionTabId: MAIN_SESSION_TAB_ID,
  defaultBtwTabId: BTW_MIGRATION_TAB_ID,
  defaultSplitSideTabId: BTW_MIGRATION_TAB_ID,
  composerConfig: BASE_COMPOSER_CONFIG,
  nowMsOverride: FIXED_NOW_MS,
  onOpenDeck: fn(),
  onDecisionSubmit: fn(),
  onSendMessage: fn(),
  onNewSession: fn(),
  onResolveCommandApproval: fn(),
  onRetryRunError: fn(),
};

/** 响应式窗口外框：支持随真实视口缩窄触发 `SplitWorkbenchCanvas` 真实 `ResizeObserver` 退让，严禁硬编码覆写。 */
function WorkspaceFrame({
  maxWidth = 1280,
  height = 760,
  children,
}: {
  maxWidth?: number;
  height?: number;
  children: ReactNode;
}) {
  return (
    <div className="flex min-h-screen w-full items-start justify-center bg-background p-4">
      <div
        style={{
          width: '100%',
          maxWidth: `${maxWidth}px`,
          height: `${height}px`,
        }}
        className="min-w-0 overflow-hidden rounded-[var(--radius-paper)] border border-border shadow-lg"
      >
        {children}
      </div>
    </div>
  );
}

/** 响应式双语故事包装器：自动消费当前 locale 并以 `key={locale}` 同步刷新全部夹具，确保切 `en` 零 CJK 混排。 */
function LocalizedWorkspaceStory({
  args,
  maxWidth = 1280,
  height = 760,
  buildOverrides,
}: {
  args: SessionWorkspaceRedesignProps;
  maxWidth?: number;
  height?: number;
  buildOverrides: (
    locale: Locale,
    base: ReturnType<typeof buildLocalizedStoryData>,
  ) => Partial<SessionWorkspaceRedesignProps>;
}) {
  const { locale } = useI18n();
  const localized = buildLocalizedStoryData(locale);
  const overrides = buildOverrides(locale, localized);

  return (
    <WorkspaceFrame maxWidth={maxWidth} height={height}>
      <SessionWorkspaceRedesign
        key={locale}
        {...args}
        activeBot={localized.activeBot}
        sidebarNeedsYou={localized.sidebarNeedsYou}
        sidebarUngroupedBots={localized.sidebarUngroupedBots}
        sidebarGroups={localized.sidebarGroups}
        initialTasks={localized.tasks}
        initialTimeline={localized.timeline}
        {...overrides}
      />
    </WorkspaceFrame>
  );
}

const meta = {
  title: 'Redesign/10-SessionWorkspace',
  component: SessionWorkspaceRedesign,
  parameters: {
    layout: 'fullscreen',
  },
  args: BASE_PROPS,
} satisfies Meta<typeof SessionWorkspaceRedesign>;

export default meta;
type Story = StoryObj<typeof meta>;

/**
 * 1. 完整可交互组合页（72px 推开侧栏 + 无框 `›` 顶栏 + 双栏分屏 + `SessionTasksBar` + 方案 A 决策卡可点选收敛 + 纯净 Composer 可输入追加 + 右栏 `/btw`/代码/终端切换）。
 * 不传递硬编码 `workbenchViewportOverride`，视口缩窄至 720px 时由 `ResizeObserver` 自然退让为可关闭浮层。
 */
export const InteractiveFullWorkspace: Story = {
  render: (args) => (
    <LocalizedWorkspaceStory
      args={args}
      maxWidth={1280}
      height={760}
      buildOverrides={() => ({
        initialLayout: DUAL_SPLIT_LAYOUT,
      })}
    />
  ),
};

/**
 * 2. 单栏专注纯对话态（对齐 10A 截图：隐藏分屏标签头，680px 居中舒适读宽，`0px` 列对齐 + `layout-math.ts` 引用芯片）。
 */
export const SinglePaneFocusedChat: Story = {
  render: (args) => (
    <LocalizedWorkspaceStory
      args={args}
      maxWidth={1120}
      height={760}
      buildOverrides={() => ({
        initialLayout: createSinglePaneLayout(MAIN_SESSION_TAB_ID),
        composerConfig: {
          ...BASE_COMPOSER_CONFIG,
          initialChips: [
            { id: 'chip-layout-math', type: 'file', label: 'layout-math.ts' },
          ],
        },
      })}
    />
  ),
};

/**
 * 3. 流式输出中 + 真实滚离触发 `ScrolledAwayDecisionPill`（零 `forceScrolledAwayPill` 假覆盖、零重叠）+ 队列中追问 + 停止生成。
 */
export const StreamingWithQueuedMessage: Story = {
  render: (args) => (
    <LocalizedWorkspaceStory
      args={args}
      maxWidth={1280}
      height={760}
      buildOverrides={(locale, base) => {
        const queuedText = pickText(locale, {
          zh: '等 0.9.2 发版检查清单生成后，一并补充 Android 最小版本号说明',
          en: 'Once the 0.9.2 release checklist is ready, also note the minimum Android version.',
        });
        const draftText = pickText(locale, {
          zh: '顺便把 00009 迁移说明也同步核对一下',
          en: 'Please also double-check the 00009 migration notes',
        });
        const queuedItems: QueuedComposerItem[] = [
          {
            id: 'q-1',
            segments: [{ type: 'text', text: queuedText }],
            plainText: queuedText,
            attachments: [],
            deliveryMode: 'queue',
            createdAt: FIXED_NOW_MS - 30_000,
          },
        ];

        // 上半段流式进展与改动快照自然填满首屏可视高度，使待决决策卡真正位于视口下方，
        // 经 `IntersectionObserver` 自然浮现 `ScrolledAwayDecisionPill`，点击后平滑滚回并隐藏胶囊。
        const streamingTimeline: SessionTimelineItem[] = [
          {
            kind: 'user_message',
            id: 'stream-u1',
            sourceKind: 'app',
            content: {
              zh: '先核对 12 月连接器拆分分支、PR 依赖和 00009 迁移，同时生成 0.9.2 发版检查清单。',
              en: 'Audit the December connector split, PR dependencies, and migration 00009, then draft the 0.9.2 release checklist.',
            },
          },
          {
            kind: 'assistant_message',
            id: 'stream-a1',
            paragraphs: [
              {
                zh: '正在按 12 月连接器拆分清单逐项核对 PR 依赖与 CI 状态，同时把设置页改版标记为 1 月里程碑。',
                en: 'Verifying PR dependencies and CI status for the December connector split while scheduling the settings redesign for January.',
              },
              {
                zh: '目前已完成连接器配置层、OneBot 传输模式默认值和 SQLite 00009 索引脚本的交叉校验，均未引入破坏性变更。',
                en: 'Cross-checked the connector config layer, OneBot default transport mode, and SQLite 00009 index migration with zero breaking changes.',
              },
            ],
            streaming: true,
          },
          {
            kind: 'tool_process',
            id: 'stream-p1',
            summary: {
              zh: '已校验 PR 402 / 405 变基状态与回归测试',
              en: 'Verified PR 402 / 405 rebase state and regression tests',
            },
            durationLabel: '2.4s',
            fileChips: [base.releaseNotesChip],
          },
          {
            kind: 'code_change_snapshot',
            id: 'stream-snap-1',
            snapshot: {
              id: 'stream-snap-1',
              filePath: 'server/biz/service/connector/onebot.go',
              additions: 14,
              deletions: 3,
              workbenchTabId: DIFF_ONEBOT_TAB_ID,
              summary: {
                zh: '默认启用正向连接并补充上下文重连退避',
                en: 'Default to forward transport with context-aware reconnect backoff',
              },
              previewLines: [
                { kind: 'ctx', lineNo: '19', code: '    Endpoint string' },
                {
                  kind: 'add',
                  lineNo: '20',
                  code: '    Mode     TransportMode // forward | reverse',
                },
                {
                  kind: 'del',
                  lineNo: '',
                  code: 'func NewClient(cfg OneBotConfig) *Client {',
                },
                {
                  kind: 'add',
                  lineNo: '23',
                  code: 'func NewClient(ctx context.Context, cfg OneBotConfig) (*Client, error) {',
                },
              ],
            },
          },
          {
            kind: 'tool_process',
            id: 'stream-p2',
            summary: {
              zh: '正在生成 0.9.2 发版检查清单…',
              en: 'Generating 0.9.2 release checklist…',
            },
            running: true,
          },
          {
            kind: 'in_session_decision',
            id: 'dec-stream-pending',
            taskId: 'task-dec-scope',
            taskTitle: { zh: '12 月发布范围', en: 'Dec release scope' },
            question: {
              zh: '设置页改版放 12 月还是 1 月？',
              en: 'Ship settings redesign in Dec or Jan?',
            },
            waitLabel: { zh: '40 分钟', en: '40m' },
            state: 'pending',
            options: [
              {
                id: 'opt-jan',
                label: {
                  zh: '挪到 1 月，12 月先发连接器拆分',
                  en: 'Move to Jan; ship connector split in Dec',
                },
                recommended: true,
              },
              {
                id: 'opt-dec',
                label: {
                  zh: '仍放 12 月，接受多两天合并成本',
                  en: 'Keep in Dec and absorb two merge days',
                },
              },
            ],
          },
        ];

        const streamingSplitLayout: LayoutNode = {
          type: 'split',
          id: 's-stream',
          dir: 'row',
          ratio: 0.57,
          a: {
            type: 'group',
            id: 'g-stream-main',
            tabs: [MAIN_SESSION_TAB_ID],
            active: MAIN_SESSION_TAB_ID,
          },
          b: {
            type: 'group',
            id: 'g-stream-side',
            tabs: [BTW_MIGRATION_TAB_ID, TERMINAL_TEST_TAB_ID],
            active: BTW_MIGRATION_TAB_ID,
          },
        };

        return {
          initialRunning: true,
          initialTimeline: streamingTimeline,
          initialLayout: streamingSplitLayout,
          composerConfig: {
            ...BASE_COMPOSER_CONFIG,
            initialDraft: draftText,
            initialQueuedItems: queuedItems,
          },
        };
      }}
    />
  ),
};

/**
 * 4. 多条已答复决策收敛时间线（真实后端 `[work_item_ask_answered]` 经 `workitem-wake-parser` 归一化为无框单行 `✓ 已回答 …`、方案 A 已答复回执、工具块与代码改动快照）。
 */
export const ResolvedDecisionTimeline: Story = {
  render: (args) => (
    <LocalizedWorkspaceStory
      args={args}
      maxWidth={1180}
      height={760}
      buildOverrides={(locale) => {
        const resolvedTasks: SessionTaskEntry[] = [
          {
            id: 't-done-1',
            title: pickText(locale, {
              zh: '12 月发布范围',
              en: 'Dec release scope',
            }),
            status: 'done',
            ageLabel: '18m',
          },
          {
            id: 't-done-2',
            title: pickText(locale, {
              zh: '连接器拆分并合并',
              en: 'Split & merge connectors',
            }),
            status: 'done',
            ageLabel: '9m',
          },
          {
            id: 't-done-3',
            title: pickText(locale, {
              zh: '00009 迁移核验',
              en: 'Verify migration 00009',
            }),
            status: 'done',
            ageLabel: '4m',
          },
        ];

        const rawBackendWakePayload =
          locale === 'en'
            ? [
                '[work_item_ask_answered] item=witem_00009 (WI-00009) status=in_progress title="Migration 00009" comment_id=wicmt_00009',
                'Question: Merge migration 00009 into dev independently with the December batch?',
                'Selected option: Merge into dev independently',
              ].join('\n')
            : [
                '[work_item_ask_answered] item=witem_00009 (WI-00009) status=in_progress title="00009 迁移" comment_id=wicmt_00009',
                'Question: 是否将 00009 迁移脚本随 12 月批次独立合入 dev？',
                'Selected option: 独立合入 dev',
              ].join('\n');

        const resolvedTimeline: SessionTimelineItem[] = [
          {
            kind: 'user_message',
            id: 'raw-protocol-normalized',
            sourceKind: 'work_item_ask_answered',
            content: rawBackendWakePayload,
          },
          {
            kind: 'in_session_decision',
            id: 'dec-resolved-1',
            taskId: 't-done-1',
            taskTitle: { zh: '12 月发布范围', en: 'Dec release scope' },
            question: {
              zh: '设置页改版放 12 月还是 1 月？',
              en: 'Ship settings redesign in Dec or Jan?',
            },
            state: 'answered',
            resolvedAnswer: {
              zh: '挪到 1 月，12 月先发连接器拆分',
              en: 'Move to Jan; ship connector split in Dec',
            },
            options: [],
          },
          {
            kind: 'work_item_answer_receipt',
            id: 'receipt-onebot-mode',
            variant: 'ask_answered',
            workItemId: 'wi-onebot',
            question: {
              zh: 'OneBot 连接器默认传输模式选正向还是反向？',
              en: 'Default OneBot transport: forward or reverse?',
            },
            answerSummary: {
              zh: '默认正向连接，保留反向配置项',
              en: 'Default to forward mode with reverse opt-in',
            },
          },
          {
            kind: 'tool_process',
            id: 'proc-resolved-1',
            summary: {
              zh: '已运行 Go 后端单测与 OpenAPI 零漂移校验',
              en: 'Ran Go backend tests and OpenAPI zero-drift check',
            },
            durationLabel: '3.2s',
            fileChips: ['onebot.go', 'openapi.json'],
          },
          {
            kind: 'code_change_snapshot',
            id: 'snap-onebot',
            snapshot: {
              id: 'snap-onebot',
              filePath: 'server/biz/service/connector/onebot.go',
              additions: 14,
              deletions: 3,
              workbenchTabId: DIFF_ONEBOT_TAB_ID,
              summary: {
                zh: '新增 TransportMode 默认回退与带上下文的重连退避',
                en: 'Added default TransportMode fallback and context-aware reconnect backoff',
              },
              previewLines: [
                { kind: 'ctx', lineNo: '19', code: '    Endpoint string' },
                {
                  kind: 'add',
                  lineNo: '20',
                  code: '    Mode     TransportMode // forward | reverse',
                },
                {
                  kind: 'del',
                  lineNo: '',
                  code: 'func NewClient(cfg OneBotConfig) *Client {',
                },
                {
                  kind: 'add',
                  lineNo: '23',
                  code: 'func NewClient(ctx context.Context, cfg OneBotConfig) (*Client, error) {',
                },
              ],
            },
          },
          {
            kind: 'assistant_message',
            id: 'asst-resolved-final',
            paragraphs: [
              {
                zh: '全部决定已按顺序落盘，代码改动和单测已就绪，点击上方快照可在右侧工作台查看完整 Diff。',
                en: 'All decisions have been applied and tests are green. Open the snapshot above to inspect the full diff in the side workbench.',
              },
            ],
          },
        ];

        return {
          backgroundProcessCount: 0,
          initialTasks: resolvedTasks,
          initialTimeline: resolvedTimeline,
          initialLayout: createSinglePaneLayout(MAIN_SESSION_TAB_ID),
        };
      }}
    />
  ),
};

/**
 * 5. 全新空白会话启动态（零任务条、纯净 Composer 与可点击推荐起步指令）。
 */
export const FreshEmptySession: Story = {
  render: (args) => {
    const starterPrompts: StarterQuickPrompt[] = [
      {
        id: 'p-release',
        label: {
          zh: '梳理 0.9.2 发版风险清单',
          en: 'Audit 0.9.2 release risks',
        },
        prompt: {
          zh: '请帮我核对当前 dev 分支尚未关闭的发版阻塞项并给出优先级建议。',
          en: 'Audit open release blockers on dev and rank them by risk.',
        },
      },
      {
        id: 'p-diff',
        label: {
          zh: '审查最近一次 PR 架构边界',
          en: 'Review latest PR boundaries',
        },
        prompt: {
          zh: '检查最近合入的跨 feature 导出与 Storybook 门禁覆盖情况。',
          en: 'Inspect recent cross-feature exports and Storybook gate coverage.',
        },
      },
      {
        id: 'p-tests',
        label: {
          zh: '运行前后端离线验证门禁',
          en: 'Run offline verification gates',
        },
        prompt: {
          zh: '请执行离线静态与单测检查，并汇总失败项与修复建议。',
          en: 'Run offline lint/typecheck/unit suites and summarize any failures.',
        },
      },
      {
        id: 'p-plan',
        label: {
          zh: '起草下一阶段工作波次',
          en: 'Draft next engineering wave',
        },
        prompt: {
          zh: '/plan 按无冲突文件边界拆解下一波并行开发任务。',
          en: '/plan Split the next parallel wave along conflict-free file boundaries.',
        },
      },
    ];

    return (
      <LocalizedWorkspaceStory
        args={args}
        maxWidth={1120}
        height={720}
        buildOverrides={() => ({
          activeSession: {
            id: 'sess-fresh',
            title: { zh: '新会话', en: 'New chat' },
          },
          backgroundProcessCount: 0,
          initialTasks: [],
          initialTimeline: [],
          starterPrompts,
          initialLayout: createSinglePaneLayout(MAIN_SESSION_TAB_ID),
          composerConfig: {
            ...BASE_COMPOSER_CONFIG,
            ctxTokens: 4_200,
            ctxPrevTokens: 4_200,
          },
        })}
      />
    );
  },
};

/**
 * 6. 会话内命令授权待确认条（`.security-surface` 中性面，自动暂停方案 A 决策卡 `1–9` 键帽防误触）+ 错误重试恢复态。
 */
export const CommandApprovalAndErrorRecovery: Story = {
  render: (args) => (
    <LocalizedWorkspaceStory
      args={args}
      maxWidth={1180}
      height={780}
      buildOverrides={(_locale, base) => {
        const securityTimeline: SessionTimelineItem[] = [
          {
            kind: 'assistant_message',
            id: 'sec-a1',
            paragraphs: [
              {
                zh: '分支变基已完成，准备更新远端特性分支前需要你确认下面这条命令：',
                en: 'Rebase finished cleanly. Please confirm the command below before updating the remote feature branch:',
              },
            ],
          },
          {
            kind: 'command_approval',
            id: 'cmd-app-1',
            approval: {
              id: 'cmd-push-lease',
              command:
                'git push --force-with-lease origin feat/connector-split-dec',
              cwd: '~/code/ello/worktrees/connector-split',
              riskLevel: 'high',
              reason: {
                zh: '仅在远端分支无他人新提交时覆写变基后的历史。',
                en: 'Updates the rebased branch only if remote HEAD has not moved.',
              },
              status: 'pending',
            },
          },
          {
            kind: 'in_session_decision',
            id: 'dec-coexist-1',
            taskId: 'task-dec-scope',
            taskTitle: { zh: '发版通知', en: 'Release notice' },
            question: {
              zh: '合并后是否同步在研发群播报 0.9.2 变更摘要？',
              en: 'Post the 0.9.2 summary to the engineering channel after merge?',
            },
            waitLabel: { zh: '6 分钟', en: '6m' },
            state: 'pending',
            options: [
              {
                id: 'notify-yes',
                label: {
                  zh: '合并后自动播报',
                  en: 'Post automatically after merge',
                },
                recommended: true,
              },
              {
                id: 'notify-no',
                label: { zh: '仅记录在 PR，不群发', en: 'Keep on PR only' },
              },
            ],
          },
          {
            kind: 'run_error',
            id: 'err-upstream-1',
            errorCode: 'UPSTREAM_TIMEOUT',
            errorMessage: {
              zh: '上游模型连接在 45 秒后超时，本地草稿与已执行工具记录已完整保留，可点击下方按钮安全重试。',
              en: 'Upstream model stream timed out after 45s. Local draft and completed tool records are preserved; retry safely below.',
            },
            timestamp: '10:12',
          },
        ];

        return {
          initialTasks: base.tasks.slice(0, 3),
          initialTimeline: securityTimeline,
          initialLayout: createSinglePaneLayout(MAIN_SESSION_TAB_ID),
        };
      }}
    />
  ),
};

/**
 * 7. `720px` 窄屏自动退让 + 英文极长不可断标题/文件路径/代码零横向溢出（含 100% 英文双语切换与真实 `ResizeObserver` 窄屏浮层联动）。
 */
export const Narrow720pxEnglishOverflow: Story = {
  render: (args) => {
    const enTasks: SessionTaskEntry[] = [
      {
        id: 'en-task-1',
        title:
          'FinalizeMultiRegionEventSourcingMigrationCheckpointWithoutDowntime',
        status: 'needs_you',
        ageLabel: '42m',
      },
      {
        id: 'en-task-2',
        title: 'VerifyConnectorBootstrapIdempotencyAcrossReconnects',
        status: 'in_progress',
        ageLabel: '15m',
      },
      {
        id: 'en-task-3',
        title: 'SyncOpenApiSchemaAndCliGeneratedClients',
        status: 'done',
        ageLabel: '1h',
      },
    ];

    const enTimeline: SessionTimelineItem[] = [
      {
        kind: 'tool_process',
        id: 'en-proc-1',
        summary:
          'Audited unbreakable workspace synchronization paths and schema boundaries',
        durationLabel: '2.1s',
        fileChips: [
          'packages/distributed-synchronization-engine/src/protocols/superlongunbreakableidentifier_v2_migration_coordinator.ts',
        ],
      },
      {
        kind: 'assistant_message',
        id: 'en-asst-1',
        paragraphs: [
          'Verified zero-downtime checkpoint behavior for SuperLongUnbreakableDistributedWorkspaceSynchronizationCoordinatorV2 across narrow 720px desktop windows.',
        ],
        codeBlock: {
          language: 'ts',
          fileName:
            'packages/distributed-synchronization-engine/src/protocols/superlongunbreakableidentifier_v2_migration_coordinator.ts',
          code: 'export const synchronizeDistributedWorkspaceSnapshotWithoutHorizontalOverflowV2 = (checkpointIdentifier: string, workspaceRootDirectoryPath: string) => `${workspaceRootDirectoryPath}::${checkpointIdentifier}`;',
        },
      },
      {
        kind: 'user_message',
        id: 'en-user-1',
        sourceKind: 'app',
        content:
          'Confirm whether https://internal.engineering.example.com/releases/2026-12/superlongunbreakableartifactidentifier/checksums.sha256 needs manual pinning before tagging.',
      },
      {
        kind: 'in_session_decision',
        id: 'en-dec-1',
        taskId: 'en-task-1',
        taskTitle:
          'FinalizeMultiRegionEventSourcingMigrationCheckpointWithoutDowntime',
        question:
          'Should SuperLongUnbreakableDistributedWorkspaceSynchronizationCoordinatorV2 enable strict checksum pinning before the December freeze?',
        waitLabel: '42m',
        state: 'pending',
        options: [
          {
            id: 'en-opt-1',
            label:
              'Enable strict SHA-256 pinning and roll out across eu-west-1 / us-east-1 canary rings first',
            recommended: true,
          },
          {
            id: 'en-opt-2',
            label:
              'Defer strict pinning until January after completing legacy client deprecation',
          },
        ],
      },
    ];

    const enBot: RedesignTopBarBot = {
      id: 'bot-en-lead',
      name: 'ReleaseCoordinator',
      avatar: 'preset:lead',
      sessionCount: 18,
    };

    const enSession: RedesignTopBarSession = {
      id: 'sess-en-narrow',
      title:
        'RefactorMultiTenantDistributedSynchronizationPipelineForZeroDowntimeMigrationV2',
      source: 'BackendOrchestrator',
    };

    return (
      <StoryLocaleScope locale="en">
        <WorkspaceFrame maxWidth={720} height={740}>
          <SessionWorkspaceRedesign
            {...args}
            activeBot={enBot}
            activeSession={enSession}
            sidebarNeedsYou={[
              {
                id: 'en-ny-1',
                title:
                  'Enable strict checksum pinning for distributed synchronization pipeline?',
                botId: enBot.id,
                botName: enBot.name,
                botAvatar: enBot.avatar,
                waitingDuration: '42m',
                waitingMinutes: 42,
              },
            ]}
            sidebarUngroupedBots={[
              {
                id: enBot.id,
                name: enBot.name,
                avatar: enBot.avatar,
                lastSummary: 'Awaiting checksum pinning decision',
                lastActivityTime: 'now',
                status: 'needs_you',
                pendingCount: 1,
              },
            ]}
            sidebarGroups={[]}
            initialTasks={enTasks}
            initialTimeline={enTimeline}
            initialLayout={createSinglePaneLayout(MAIN_SESSION_TAB_ID)}
            composerConfig={{
              ...BASE_COMPOSER_CONFIG,
              projectLabel: 'ello-distributed-monorepo',
              branchLabel: 'feat/zero-downtime-migration-v2',
              supportsLiveSteer: false,
            }}
          />
        </WorkspaceFrame>
      </StoryLocaleScope>
    );
  },
};
