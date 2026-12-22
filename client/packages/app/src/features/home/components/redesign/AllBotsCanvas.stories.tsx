import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';
import { fn } from 'storybook/test';

import {
  UNGROUPED_FOLDER_ID,
  type AllBotsAttentionShortcut,
  type AllBotsCanvasProps,
  type AllBotsFolderGroup,
  type AllBotsLaneModel,
} from './all-bots-types';
import { AllBotsCanvas } from './AllBotsCanvas';

import type { SessionThumbnailItem } from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const FIXED_NOW = Date.parse('2026-12-22T12:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(FIXED_NOW - minutes * 60_000).toISOString();
const hoursAgo = (hours: number) =>
  new Date(FIXED_NOW - hours * 3_600_000).toISOString();

const DEFAULT_ATTENTION_ITEMS: readonly AllBotsAttentionShortcut[] = [
  {
    itemId: 'item-lead-settings',
    title: '设置页改版放 12 月还是 1 月？',
    botId: 'bot-lead',
    botName: '主控',
    botAvatar: 'preset:lead',
    sessionId: 'sess-lead-home',
    sessionTitle: '主对话',
    waitingSince: minutesAgo(40),
  },
  {
    itemId: 'item-lead-release',
    title: '0.9.2 发布窗口是否先合入桌面端？',
    botId: 'bot-lead',
    botName: '主控',
    botAvatar: 'preset:lead',
    sessionId: 'sess-lead-release',
    sessionTitle: '发版节奏对齐',
    waitingSince: minutesAgo(26),
  },
  {
    itemId: 'item-backend-onebot',
    title: 'OneBot 默认用哪种连接？',
    botId: 'bot-backend',
    botName: '后端',
    botAvatar: 'preset:backend',
    sessionId: 'sess-backend-onebot',
    sessionTitle: 'OneBot 连接器拆分',
    waitingSince: minutesAgo(4),
  },
];

const OVERFLOW_ATTENTION_ITEMS: readonly AllBotsAttentionShortcut[] = [
  ...DEFAULT_ATTENTION_ITEMS,
  {
    itemId: 'item-designer-empty',
    title: '连接器空状态选哪一版插画与按钮文案？',
    botId: 'bot-designer',
    botName: '设计',
    botAvatar: 'preset:designer',
    sessionId: 'sess-designer-empty',
    sessionTitle: '连接器空状态',
    waitingSince: minutesAgo(58),
  },
  {
    itemId: 'item-frontend-split',
    title: '窄屏 720px 下分屏按钮是否自动收起？',
    botId: 'bot-frontend',
    botName: '前端',
    botAvatar: 'preset:frontend',
    sessionId: 'sess-frontend-split',
    sessionTitle: '连接器窄屏布局',
    waitingSince: minutesAgo(19),
  },
  {
    itemId: 'item-ops-backup',
    title: '是否开启每日 03:00 SQLite 冷备自动清理？',
    botId: 'bot-ops',
    botName: '运维',
    botAvatar: 'preset:ops',
    sessionId: 'sess-ops-backup',
    sessionTitle: '每日冷备巡检',
    waitingSince: minutesAgo(15),
  },
  {
    itemId: 'item-researcher-sdk',
    title: 'Android 端 SSE 重连是否采用原生 OkHttp 客户端？',
    botId: 'bot-researcher',
    botName: '调研',
    botAvatar: 'preset:researcher',
    sessionId: 'sess-researcher-sdk',
    sessionTitle: '移动端同步方案',
    waitingSince: minutesAgo(9),
  },
  {
    itemId: 'item-acceptance-smoke',
    title: 'L3 Electron 真机录屏是否纳入每日发布清单？',
    botId: 'bot-acceptance',
    botName: '验收',
    botAvatar: 'preset:acceptance',
    sessionId: 'sess-acceptance-smoke',
    sessionTitle: '发版验收清单',
    waitingSince: minutesAgo(2),
  },
];

const MULTI_FOLDER_GROUPS: readonly AllBotsFolderGroup[] = [
  {
    id: UNGROUPED_FOLDER_ID,
    name: '',
    isUngrouped: true,
    bots: [
      {
        id: 'bot-lead',
        name: '主控',
        avatar: 'preset:lead',
        summary: '设置页改版放哪个月？',
        updatedAt: minutesAgo(0),
        totalSessionCount: 10,
        sessions: [
          {
            id: 'sess-lead-home',
            title: '主对话',
            kind: 'home',
            modelLabel: 'Sonnet 4.5',
            lastMessagePreview:
              '查过了：设置页改版和连接器拆分会改到同一批文件，建议 12 月先发连接器拆分。',
            state: 'asking',
            pendingQuestionTitle: '设置页改版放 12 月还是 1 月？',
            updatedAt: minutesAgo(1),
          },
          {
            id: 'sess-lead-daily',
            title: '每日迭代同步',
            kind: 'workflow',
            originWorkflowName: '定时 · 日报',
            modelLabel: 'Sonnet 4.5',
            lastMessagePreview:
              '今日 3 个 PR 已通过白盒审查并合并到 dev，剩余 1 条等待明早确认。',
            state: 'quiet',
            updatedAt: minutesAgo(18),
          },
        ],
      },
      {
        id: 'bot-docs',
        name: '文档',
        avatar: 'preset:studio',
        summary: '迁移说明写完初稿',
        updatedAt: minutesAgo(12),
        totalSessionCount: 2,
        sessions: [
          {
            id: 'sess-docs-migration',
            title: '迁移说明',
            kind: 'delegation',
            originBotId: 'bot-lead',
            originBotName: '主控',
            originBotAvatar: 'preset:lead',
            lastMessagePreview:
              '迁移指南已完成初稿，覆盖 00009 数据库升级与旧布局自动迁移注意事项。',
            state: 'unread',
            updatedAt: minutesAgo(12),
          },
          {
            id: 'sess-docs-home',
            title: '主对话',
            kind: 'home',
            lastUserPromptPreview: '发布说明以后都用中英双语。',
            lastMessagePreview: '收到，从 0.9.2 起全部按双语模板生成。',
            state: 'quiet',
            updatedAt: minutesAgo(45),
          },
        ],
      },
    ],
  },
  {
    id: 'folder-rd',
    name: '产品研发',
    order: 1,
    bots: [
      {
        id: 'bot-backend',
        name: '后端',
        avatar: 'preset:backend',
        summary: 'OneBot 默认用哪种连接？',
        updatedAt: minutesAgo(4),
        totalSessionCount: 3,
        sessions: [
          {
            id: 'sess-backend-onebot',
            title: 'OneBot 连接器拆分',
            kind: 'delegation',
            originBotId: 'bot-lead',
            originBotName: '主控',
            originBotAvatar: 'preset:lead',
            lastMessagePreview:
              '模块和 24 项单测都通过了，差一个默认连接方式等你拍板。',
            state: 'asking',
            pendingQuestionTitle: 'OneBot 默认用哪种连接？',
            updatedAt: minutesAgo(4),
          },
          {
            id: 'sess-backend-token',
            title: '授权接口按 Bot 取数',
            kind: 'delegation',
            originBotId: 'bot-frontend',
            originBotName: '前端',
            originBotAvatar: 'preset:frontend',
            lastMessagePreview:
              '已补齐 scoped token 按 Bot 过滤，授权接口回归测试全部通过。',
            state: 'unread',
            updatedAt: minutesAgo(9),
          },
          {
            id: 'sess-backend-reconnect',
            title: '断线重连测试',
            kind: 'home',
            lastMessagePreview: '正在执行断线重连 50 次并发竞态回归测试…',
            state: 'running',
            runningActivityLabel: '运行 go test -race',
            updatedAt: minutesAgo(2),
          },
        ],
      },
      {
        id: 'bot-frontend',
        name: '前端',
        avatar: 'preset:frontend',
        summary: '正在实现窄屏响应断点',
        updatedAt: minutesAgo(2),
        totalSessionCount: 16,
        sessions: [
          {
            id: 'sess-frontend-layout',
            title: '连接器窄屏布局',
            kind: 'delegation',
            originBotId: 'bot-designer',
            originBotName: '设计',
            originBotAvatar: 'preset:designer',
            lastMessagePreview:
              '正在按 720 / 960 / 1280 三档断点重构 layout-math.ts 并补齐 Storybook。',
            state: 'running',
            runningActivityLabel: '正在编辑 layout-math.ts',
            updatedAt: minutesAgo(2),
          },
          {
            id: 'sess-frontend-home',
            title: '主对话',
            kind: 'home',
            lastMessagePreview:
              'Storybook 双主题和 axe-core 巡检 94 套件已全部通过。',
            state: 'quiet',
            updatedAt: minutesAgo(25),
          },
        ],
      },
      {
        id: 'bot-designer',
        name: '设计',
        avatar: 'preset:designer',
        summary: '完成暗色纸面对比度复核',
        updatedAt: minutesAgo(26),
        totalSessionCount: 5,
        sessions: [
          {
            id: 'sess-designer-empty',
            title: '连接器空状态',
            kind: 'project',
            lastMessagePreview:
              '已输出 Light / Dark 双版本静态缩略图规格，待你确认默认间距。',
            state: 'unread',
            updatedAt: minutesAgo(26),
          },
          {
            id: 'sess-designer-home',
            title: '主对话',
            kind: 'home',
            lastMessagePreview: '已完成全站 88 组对比度矩阵核验。',
            state: 'quiet',
            updatedAt: hoursAgo(2),
          },
          {
            id: 'sess-designer-icons',
            title: '连接器图标收敛',
            kind: 'delegation',
            originBotId: 'bot-lead',
            originBotName: '主控',
            originBotAvatar: 'preset:lead',
            lastMessagePreview: '全部品牌图标已统一至 16px 像素网格。',
            state: 'quiet',
            updatedAt: hoursAgo(4),
          },
        ],
      },
    ],
  },
  {
    id: 'folder-qa-ops',
    name: '质量与运维',
    order: 2,
    bots: [
      {
        id: 'bot-acceptance',
        name: '验收',
        avatar: 'preset:acceptance',
        summary: '准备 L3 桌面端冒烟走查',
        updatedAt: minutesAgo(35),
        totalSessionCount: 4,
        sessions: [
          {
            id: 'sess-acc-home',
            title: '主对话',
            kind: 'home',
            lastMessagePreview: '本轮 6 组 Redesign 组件验收清单已归档。',
            state: 'quiet',
            updatedAt: minutesAgo(35),
          },
          {
            id: 'sess-acc-smoke',
            title: 'Electron 40 冒烟验证',
            kind: 'delegation',
            originBotId: 'bot-lead',
            originBotName: '主控',
            originBotAvatar: 'preset:lead',
            lastMessagePreview: '窗口最小尺寸 720×480 与双主题首帧无闪白通过。',
            state: 'quiet',
            updatedAt: hoursAgo(3),
          },
          {
            id: 'sess-acc-a11y',
            title: '键盘可达性回归',
            kind: 'project',
            lastMessagePreview: '焦点环与折叠面板 aria-expanded 巡检通过。',
            state: 'quiet',
            updatedAt: hoursAgo(6),
          },
        ],
      },
      {
        id: 'bot-ops',
        name: '运维',
        avatar: 'preset:ops',
        summary: '定时清理陈旧 worktree 完成',
        updatedAt: hoursAgo(1),
        totalSessionCount: 1,
        sessions: [
          {
            id: 'sess-ops-patrol',
            title: '每日巡检',
            kind: 'workflow',
            originWorkflowName: '每日巡检',
            lastMessagePreview:
              '全部远端分支与本地工作树保持整洁，无残留进程。',
            state: 'quiet',
            updatedAt: hoursAgo(1),
          },
        ],
      },
    ],
  },
];

const CLEAN_GROUPS_NO_ATTENTION: readonly AllBotsFolderGroup[] =
  MULTI_FOLDER_GROUPS.map((group) => ({
    ...group,
    bots: group.bots.map((bot) => ({
      ...bot,
      sessions: bot.sessions.map((session) =>
        session.state === 'asking'
          ? {
              ...session,
              state: 'quiet' as const,
              pendingQuestionTitle: null,
            }
          : session,
      ),
    })),
  }));

function buildScale20BotsData(): {
  groups: AllBotsFolderGroup[];
  attentionItems: AllBotsAttentionShortcut[];
} {
  const presets = [
    'preset:lead',
    'preset:backend',
    'preset:frontend',
    'preset:designer',
    'preset:researcher',
    'preset:acceptance',
    'preset:ops',
    'preset:backend-reviewer',
    'preset:studio',
  ] as const;

  const folderSpecs = [
    { id: UNGROUPED_FOLDER_ID, name: '', isUngrouped: true, count: 4 },
    { id: 'scale-core', name: '核心控制面', count: 4 },
    { id: 'scale-desktop', name: '桌面端体验', count: 4 },
    { id: 'scale-connectors', name: '外部连接器', count: 4 },
    { id: 'scale-qa', name: '质量与巡检', count: 4 },
  ] as const;

  const groups: AllBotsFolderGroup[] = [];
  const attentionItems: AllBotsAttentionShortcut[] = [];
  let botCounter = 0;

  for (const [folderIdx, spec] of folderSpecs.entries()) {
    const bots: AllBotsLaneModel[] = [];
    for (let i = 0; i < spec.count; i += 1) {
      botCounter += 1;
      const botId = `scale-bot-${botCounter}`;
      const botName = `工程助手 ${String(botCounter).padStart(2, '0')}`;
      const avatar = presets[botCounter % presets.length] ?? 'preset:lead';
      const sessionCount = 5 + (botCounter % 3); // 20 bots × ~6 sessions ≈ 120 sessions
      const sessions: SessionThumbnailItem[] = [];

      for (let s = 1; s <= sessionCount; s += 1) {
        const isFirst = s === 1;
        const isAsking = isFirst && botCounter % 5 === 1;
        const isRunning = !isAsking && s === 2 && botCounter % 3 === 0;
        const isUnread = !isAsking && !isRunning && s === 2;
        const sessionId = `${botId}-sess-${s}`;
        sessions.push({
          id: sessionId,
          title: isFirst ? '主对话' : `并行任务会话 #${s}`,
          kind: isFirst ? 'home' : s % 3 === 0 ? 'workflow' : 'delegation',
          originBotId: isFirst || s % 3 === 0 ? null : 'bot-lead',
          originBotName: isFirst || s % 3 === 0 ? null : '主控',
          originBotAvatar: isFirst || s % 3 === 0 ? null : 'preset:lead',
          originWorkflowName: s % 3 === 0 ? '定时巡检' : null,
          modelLabel: isFirst ? 'GPT-5.5 Codex' : null,
          lastMessagePreview: isAsking
            ? `已完成第 ${botCounter} 号模块改动与单测，需要确认默认策略后再合入。`
            : `第 ${botCounter} 号 Bot 会话 ${s} 的最新摘要，均直接来自列表投影字段。`,
          state: isAsking
            ? 'asking'
            : isRunning
              ? 'running'
              : isUnread
                ? 'unread'
                : 'quiet',
          pendingQuestionTitle: isAsking
            ? `确认模块 ${botCounter} 的默认发布开关？`
            : null,
          runningActivityLabel: isRunning ? '运行并发回归测试' : null,
          updatedAt: minutesAgo(botCounter * 3 + s),
        });

        if (isAsking) {
          attentionItems.push({
            itemId: `scale-item-${botCounter}`,
            title: `确认模块 ${botCounter} 的默认发布开关？`,
            botId,
            botName,
            botAvatar: avatar,
            sessionId,
            sessionTitle: '主对话',
            waitingSince: minutesAgo(botCounter * 5 + 4),
          });
        }
      }

      bots.push({
        id: botId,
        name: botName,
        avatar,
        summary:
          botCounter % 5 === 1
            ? '等待确认发布开关'
            : botCounter % 3 === 0
              ? '正在执行回归测试'
              : '已完成本轮同步',
        updatedAt: minutesAgo(botCounter * 2),
        paused: botCounter === 18,
        sessions,
        totalSessionCount: sessionCount,
      });
    }

    groups.push({
      id: spec.id,
      name: spec.name,
      isUngrouped: 'isUngrouped' in spec ? spec.isUngrouped : false,
      order: folderIdx,
      bots,
    });
  }

  return { groups, attentionItems };
}

const LONG_UNBREAKABLE_GROUPS: readonly AllBotsFolderGroup[] = [
  {
    id: UNGROUPED_FOLDER_ID,
    name: 'Ungrouped',
    isUngrouped: true,
    bots: [
      {
        id: 'bot-long-architect',
        name: 'principal-distributed-systems-architecture-orchestrator',
        avatar: 'preset:lead',
        summary:
          'ReviewingCrossPlatformWebContentsViewOcclusionAndHighDPISnapshotSync',
        updatedAt: minutesAgo(3),
        totalSessionCount: 11,
        sessions: [
          {
            id: 'long-s-1',
            title:
              'WebContentsViewOcclusionAndHighDPISynchronizationRegressionSuite_v2026',
            kind: 'delegation',
            originBotId: 'bot-long-reviewer',
            originBotName: 'autonomous-security-and-accessibility-gatekeeper',
            originBotAvatar: 'preset:backend-reviewer',
            lastMessagePreview:
              'VerifiedZeroHorizontalOverflowAcross1600_1280_960_720BreakpointsWithUnbreakableIdentifiersAndContinuousStrings.',
            state: 'asking',
            pendingQuestionTitle:
              'EnableStrictContainerResponsiveTwoColumnThresholdAt1280px?',
            updatedAt: minutesAgo(3),
          },
          {
            id: 'long-s-2',
            title: 'Home',
            kind: 'home',
            modelLabel: 'claude-sonnet-4.5-extended',
            lastMessagePreview:
              'All baseline contrast matrices and keyboard focus rings passed verification in both light and dark modes.',
            state: 'running',
            runningActivityLabel:
              'pnpm --filter @ello/app verify-storybook --all-suites',
            updatedAt: minutesAgo(8),
          },
          {
            id: 'long-s-3',
            title:
              'ContinuousIntegrationMultiPlatformArtifactVerificationPipeline',
            kind: 'workflow',
            originWorkflowName: 'Scheduled · NightlySecurityPatrol',
            lastMessagePreview:
              'Zero critical advisories found across Go server, CLI, and Electron desktop client packages.',
            state: 'unread',
            updatedAt: minutesAgo(16),
          },
        ],
      },
      {
        id: 'bot-long-frontend',
        name: 'desktop-electron-40-renderer-and-storybook-craftsperson',
        avatar: 'preset:frontend',
        summary: 'Verifying responsive swimlane degradation at 960px and 720px',
        updatedAt: minutesAgo(7),
        totalSessionCount: 2,
        sessions: [
          {
            id: 'long-f-1',
            title: 'ResponsiveBreakpointAndFocusRingAntiClippingAudit',
            kind: 'project',
            lastMessagePreview:
              'Confirmed focus ring offset and hover lift shadows stay unclipped across narrow and wide frames.',
            state: 'quiet',
            updatedAt: minutesAgo(7),
          },
          {
            id: 'long-f-2',
            title: 'Home',
            kind: 'home',
            lastMessagePreview:
              'Ready for dual-theme Storybook visual review and axe-core checks.',
            state: 'quiet',
            updatedAt: minutesAgo(29),
          },
        ],
      },
    ],
  },
];

const LONG_UNBREAKABLE_ATTENTION: readonly AllBotsAttentionShortcut[] = [
  {
    itemId: 'item-long-unbreakable-1',
    title:
      'ApproveStrictZeroHorizontalOverflowPolicyForSuperLongUnbreakableIdentifiersInNarrow720pxDesktopWindows?',
    botId: 'bot-long-architect',
    botName: 'principal-distributed-systems-architecture-orchestrator',
    botAvatar: 'preset:lead',
    sessionId: 'long-s-1',
    sessionTitle:
      'WebContentsViewOcclusionAndHighDPISynchronizationRegressionSuite_v2026',
    waitingSince: minutesAgo(42),
  },
];

const SCALE_20_DATA = buildScale20BotsData();

const meta = {
  title: 'Redesign/07-AllBotsCanvas',
  component: AllBotsCanvas,
  args: {
    groups: MULTI_FOLDER_GROUPS,
    attentionItems: DEFAULT_ATTENTION_ITEMS,
    now: FIXED_NOW,
    onOpenItem: fn(),
    onOpenAllTasks: fn(),
    onOpenBot: fn(),
    onOpenSession: fn(),
    onStartNewChat: fn(),
    onCreateFirstBot: fn(),
    onReconnect: fn(),
    onToggleFolderCollapse: fn(),
  },
  parameters: {
    layout: 'fullscreen',
  },
} satisfies Meta<typeof AllBotsCanvas>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 典型多文件夹 + 未分组 + 顶部「等你处理」3 条（含同 Bot 2 条独立 `itemId` 卡，且该 Bot 完整留在原分组）。 */
export const DefaultMultiFolderWithAttention: Story = {};

/** 2. 顶部「等你处理」超出 6 条（8 条待处理，仅渲染前 6 条 + 右侧「查看全部 8 项 ↗」）。 */
export const AttentionOverflowMoreThan6: Story = {
  args: {
    attentionItems: OVERFLOW_ATTENTION_ITEMS,
    totalAttentionCount: OVERFLOW_ATTENTION_ITEMS.length,
  },
};

/** 3. 零待处理项：顶部快捷区整块隐藏，仅保留纯净原分组画布。 */
export const NoAttentionCleanCanvas: Story = {
  args: {
    groups: CLEAN_GROUPS_NO_ATTENTION,
    attentionItems: [],
  },
};

/** 4. 0-Bot 空态：无任何空分组标题，画布居中展示极简就绪卡与「创建第一个 Bot」按钮。 */
export const ZeroBotsEmptyReady: Story = {
  args: {
    groups: [],
    attentionItems: [],
  },
  render: (args) => (
    <div className="min-h-screen">
      <AllBotsCanvas {...args} className="min-h-screen" />
    </div>
  ),
};

function SingleBotPausedAndOfflineShowcase(args: AllBotsCanvasProps) {
  const { pick } = useI18n();

  const singleBotGroup: AllBotsFolderGroup[] = [
    {
      id: UNGROUPED_FOLDER_ID,
      name: '',
      isUngrouped: true,
      bots: [MULTI_FOLDER_GROUPS[1]?.bots[0]].filter(
        (bot): bot is AllBotsLaneModel => Boolean(bot),
      ),
    },
  ];

  const pausedAndOfflineGroups: AllBotsFolderGroup[] = [
    {
      id: 'folder-paused-offline',
      name: pick({ zh: '已暂停与待激活', en: 'Paused & standby' }),
      order: 1,
      bots: [
        {
          id: 'bot-paused-active-history',
          name: '调研',
          avatar: 'preset:researcher',
          summary: '竞品分析已归档，当前暂停接收新委派',
          updatedAt: hoursAgo(3),
          paused: true,
          totalSessionCount: 5,
          sessions: [
            {
              id: 'paused-s-1',
              title: '主对话',
              kind: 'home',
              lastMessagePreview: '已完成 4 款桌面端工作台交互模式拆解报告。',
              state: 'quiet',
              updatedAt: hoursAgo(3),
            },
            {
              id: 'paused-s-2',
              title: '大列表滚动性能评估',
              kind: 'delegation',
              originBotId: 'bot-lead',
              originBotName: '主控',
              originBotAvatar: 'preset:lead',
              lastMessagePreview:
                '建议采用轻量视口按需加载方案，兼顾滚动流畅与低内存占用。',
              state: 'quiet',
              updatedAt: hoursAgo(6),
            },
          ],
        },
        {
          id: 'bot-offline-zero',
          name: '新实验节点',
          avatar: 'preset:ops',
          summary: '等待远端工作节点上线',
          paused: true,
          offline: true,
          sessions: [],
          totalSessionCount: 0,
        },
      ],
    },
  ];

  return (
    <div className="flex flex-col gap-6 bg-background p-4">
      <div className="overflow-hidden rounded-[var(--radius-paper)] border border-border">
        <div className="border-b border-border bg-card px-4 py-2 text-xs font-medium text-muted-foreground">
          {pick({
            zh: '单 Bot 态（自然全宽舒展）',
            en: 'Single bot (full-width layout)',
          })}
        </div>
        <AllBotsCanvas
          {...args}
          groups={singleBotGroup}
          attentionItems={[]}
          connectionState="connected"
        />
      </div>

      <div className="overflow-hidden rounded-[var(--radius-paper)] border border-border">
        <div className="border-b border-border bg-card px-4 py-2 text-xs font-medium text-muted-foreground">
          {pick({
            zh: '已暂停 Bot + 0 会话占位 + 服务断线横幅（缓存可读）',
            en: 'Paused bot + empty session placeholder + offline banner (cached lanes readable)',
          })}
        </div>
        <AllBotsCanvas
          {...args}
          groups={pausedAndOfflineGroups}
          attentionItems={[]}
          connectionState="offline"
        />
      </div>
    </div>
  );
}

/** 5. 组合态：单 Bot 自然全宽舒展、已暂停 Bot、0 会话 Bot 占位与顶部服务断线横幅。 */
export const SingleBotPausedAndOffline: Story = {
  render: (args) => <SingleBotPausedAndOfflineShowcase {...args} />,
};

/** 6. 20 Bot + 100+ 会话虚拟化与折叠性能压测（首屏仅挂载前 6 条，其余按视口懒挂载，零 Transcript）。 */
export const Scale20Bots100SessionsVirtualized: Story = {
  args: {
    groups: SCALE_20_DATA.groups,
    attentionItems: SCALE_20_DATA.attentionItems,
    defaultCollapsedFolderIds: ['scale-qa'],
    virtualization: {
      enabled: true,
      initialEagerCount: 6,
      rootMargin: '280px 0px',
    },
  },
};

type ResponsivePreset = 'all' | 1600 | 1280 | 960 | 720;

function ResponsiveWidthShowcase(
  props: AllBotsCanvasProps & { readonly initialWidth?: ResponsivePreset },
) {
  const { pick } = useI18n();
  const [selected, setSelected] = useState<ResponsivePreset>(
    props.initialWidth ?? 'all',
  );
  const widths: readonly (1600 | 1280 | 960 | 720)[] =
    selected === 'all' ? [1600, 1280, 960, 720] : [selected];

  const options: readonly {
    readonly value: ResponsivePreset;
    label: string;
  }[] = [
    {
      value: 'all',
      label: pick({
        zh: '全部四档 (1600/1280/960/720)',
        en: 'All 4 widths (1600/1280/960/720)',
      }),
    },
    { value: 1600, label: '1600px' },
    { value: 1280, label: '1280px' },
    { value: 960, label: '960px' },
    { value: 720, label: '720px' },
  ];

  return (
    <div className="flex flex-col gap-5 bg-background p-4 text-foreground">
      <div
        role="group"
        aria-label={pick({
          zh: '响应式宽度档位切换',
          en: 'Responsive width presets',
        })}
        className="flex flex-wrap items-center gap-1.5"
      >
        {options.map((opt) => (
          <button
            key={String(opt.value)}
            type="button"
            aria-pressed={selected === opt.value}
            onClick={() => {
              setSelected(opt.value);
            }}
            className={cn(
              'ello-press h-7 cursor-pointer rounded-[var(--radius-md)] px-2.5 text-xs font-medium transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)]',
              selected === opt.value
                ? 'bg-primary text-primary-foreground'
                : 'bg-secondary text-muted-foreground hover:text-foreground',
            )}
          >
            {opt.label}
          </button>
        ))}
      </div>

      <div className="flex flex-col gap-6">
        {widths.map((widthPx) => (
          <section key={widthPx} className="flex flex-col gap-2">
            <h2 className="text-xs font-semibold text-muted-foreground tabular-nums">
              {widthPx >= 1440
                ? pick({
                    zh: `${widthPx}px 容器宽度 · 双列自适应（672px 列下限，零裁切）`,
                    en: `${widthPx}px container · 2-column adaptive (672px min track, zero clipping)`,
                  })
                : pick({
                    zh: `${widthPx}px 容器宽度 · 单列平滑退让（零裁切零横向溢出）`,
                    en: `${widthPx}px container · Single-column layout (zero clipping & overflow)`,
                  })}
            </h2>
            <div className="overflow-x-auto pb-1">
              <div
                style={{ width: `${widthPx}px` }}
                className="overflow-hidden rounded-[var(--radius-paper)] border border-border"
              >
                <AllBotsCanvas {...props} />
              </div>
            </div>
          </section>
        ))}
      </div>
    </div>
  );
}

/** 7. 1600 / 1280 / 960 / 720 四档宽度自适应验证，含英文超长不可断 Bot 名与会话名零溢出。 */
export const Responsive1600_1280_960_720: Story = {
  args: {
    groups: LONG_UNBREAKABLE_GROUPS,
    attentionItems: LONG_UNBREAKABLE_ATTENTION,
  },
  render: (args) => <ResponsiveWidthShowcase {...args} />,
};

function InteractiveCanvasHarness(props: AllBotsCanvasProps) {
  const { pick } = useI18n();
  const [lastAction, setLastAction] = useState<string | null>(null);
  const [collapsedIds, setCollapsedIds] = useState<string[]>(['folder-qa-ops']);

  const receiptText =
    lastAction ??
    pick({
      zh: '点击任意分组标题、待处理快捷卡、Bot 头、缩略图或「另外 N 个」查看动作回执',
      en: 'Click any folder header, attention card, bot header, thumbnail, or "N more" to see action receipts',
    });

  return (
    <div className="flex min-h-screen flex-col bg-floor">
      <div
        role="status"
        data-testid="all-bots-interactive-receipt"
        className="flex flex-wrap items-center justify-between gap-2 border-b border-foreground/[0.12] bg-paper px-6 py-2.5 text-xs text-foreground"
      >
        <span className="font-medium">
          {pick({ zh: '最近动作回执：', en: 'Last action:' })}
        </span>
        <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground">
          {receiptText}
        </span>
      </div>

      <AllBotsCanvas
        {...props}
        collapsedFolderIds={collapsedIds}
        onToggleFolderCollapse={(folderId, collapsed) => {
          setCollapsedIds((prev) =>
            collapsed
              ? [...new Set([...prev, folderId])]
              : prev.filter((id) => id !== folderId),
          );
          setLastAction(
            `toggleFolderCollapse(${folderId}, collapsed=${String(collapsed)})`,
          );
          props.onToggleFolderCollapse?.(folderId, collapsed);
        }}
        onOpenItem={(itemId) => {
          setLastAction(
            pick({
              zh: `openItem(${itemId}) -> 打开一叠 Deck`,
              en: `openItem(${itemId}) -> open Deck`,
            }),
          );
          props.onOpenItem?.(itemId);
        }}
        onOpenAllTasks={() => {
          setLastAction(
            pick({
              zh: 'openAllTasks() -> 跳转全局任务页',
              en: 'openAllTasks() -> open all tasks',
            }),
          );
          props.onOpenAllTasks?.();
        }}
        onOpenBot={(botId) => {
          setLastAction(
            pick({
              zh: `openBot(${botId}) -> 进入 Bot 概览页`,
              en: `openBot(${botId}) -> open bot overview`,
            }),
          );
          props.onOpenBot?.(botId);
        }}
        onOpenSession={(sessionId, botId) => {
          setLastAction(`openSession(${sessionId}, botId=${botId})`);
          props.onOpenSession?.(sessionId, botId);
        }}
        onStartNewChat={(botId) => {
          setLastAction(`startNewChat(${botId})`);
          props.onStartNewChat?.(botId);
        }}
      />
    </div>
  );
}

/** 8. 全交互回执演练：支持折叠/展开分组、点击待处理快捷卡、点击 Bot 头、缩略图与「另外 N 个」。 */
export const InteractiveFolderCollapseAndOpen: Story = {
  args: {
    groups: MULTI_FOLDER_GROUPS,
    attentionItems: OVERFLOW_ATTENTION_ITEMS,
    totalAttentionCount: OVERFLOW_ATTENTION_ITEMS.length,
  },
  render: (args) => <InteractiveCanvasHarness {...args} />,
};
