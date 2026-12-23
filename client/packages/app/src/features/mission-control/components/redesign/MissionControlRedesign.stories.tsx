import type { Meta, StoryObj } from '@storybook/react-vite';
import { ArrowLeft, ArrowRight } from 'lucide-react';
import { useCallback, useMemo, useState, type ReactNode } from 'react';
import { fn } from 'storybook/test';

import type {
  MissionControlRedesignBot,
  MissionControlRedesignItem,
} from './mission-control-redesign-types';
import { MissionControlRedesign } from './MissionControlRedesign';

import {
  deriveSidebarVisualState,
  RedesignSidebar,
  ToggleSidebarButton,
  type RedesignBotGroup,
  type RedesignNeedsYouItem,
  type RedesignSidebarBot,
} from '@/components/layouts/redesign';
import {
  formatSelectedOptionLabels,
  type DeckItem,
  type DecisionSubmitPayload,
} from '@/features/approvals';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkItemProgressSummary, WorkItemStatus } from '@/lib/api';

const STORY_NOW = Date.now();
const minutesAgo = (minutes: number) =>
  new Date(STORY_NOW - minutes * 60_000).toISOString();
const hoursAgo = (hours: number) =>
  new Date(STORY_NOW - hours * 3_600_000).toISOString();

const EMPTY_PROGRESS: WorkItemProgressSummary = {
  total: 0,
  done: 0,
  cancelled: 0,
  needs_you: 0,
  in_progress: 0,
  waiting: 0,
};

function makeWorkItem(
  overrides: Partial<MissionControlRedesignItem> & {
    id: string;
    title: string;
    status: WorkItemStatus;
    owner_bot_id: string;
    owner_bot_name: string;
  },
): MissionControlRedesignItem {
  return {
    blocked_by_item_ids: [],
    created_at: hoursAgo(6),
    depth: overrides.parent_item_id ? 1 : 0,
    description: '',
    done_means: '',
    pending_inbox_count: overrides.status === 'needs_you' ? 1 : 0,
    pending_inbox_ids:
      overrides.status === 'needs_you' ? [`inbox-${overrides.id}`] : [],
    priority: 'p1',
    progress: EMPTY_PROGRESS,
    revision: 1,
    updated_at: minutesAgo(12),
    ...overrides,
  };
}

function createBaseBots(
  pick: (v: { zh: string; en: string }) => string,
): MissionControlRedesignBot[] {
  return [
    {
      id: 'bot-lead',
      name: pick({ zh: '主控', en: 'Lead' }),
      avatar_ref: 'preset:lead',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-backend',
      name: pick({ zh: '后端', en: 'Backend' }),
      avatar_ref: 'preset:backend',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-frontend',
      name: pick({ zh: '前端', en: 'Frontend' }),
      avatar_ref: 'preset:frontend',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-designer',
      name: pick({ zh: '设计', en: 'Designer' }),
      avatar_ref: 'preset:designer',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-ops',
      name: pick({ zh: '运维', en: 'Ops' }),
      avatar_ref: 'preset:ops',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-researcher',
      name: pick({ zh: '调研', en: 'Researcher' }),
      avatar_ref: 'preset:researcher',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-docs',
      name: pick({ zh: '文档', en: 'Docs' }),
      avatar_ref: 'preset:studio',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-qa',
      name: pick({ zh: '验收', en: 'QA' }),
      avatar_ref: 'preset:acceptance',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-reviewer',
      name: pick({ zh: '审查', en: 'Reviewer' }),
      avatar_ref: 'preset:backend-reviewer',
      enabled: true,
      paused: false,
    },
  ];
}

function createRichDataset(pick: (v: { zh: string; en: string }) => string): {
  bots: MissionControlRedesignBot[];
  items: MissionControlRedesignItem[];
  childrenByParent: Record<string, MissionControlRedesignItem[]>;
  needsYouChildren: MissionControlRedesignItem[];
  doneRootItems: MissionControlRedesignItem[];
  deckItemsById: Record<string, DeckItem>;
} {
  const bots = createBaseBots(pick);
  const nameOf = (id: string) => bots.find((b) => b.id === id)?.name ?? id;

  const child112 = makeWorkItem({
    id: 'wi-112',
    title: pick({
      zh: 'OneBot 默认用哪种连接？',
      en: 'Default OneBot transport mode?',
    }),
    done_means: pick({
      zh: '确定反向 WebSocket 或正向 HTTP 默认接入协议并更新配置文档',
      en: 'Lock default reverse WS or HTTP transport mode and update docs',
    }),
    status: 'needs_you',
    parent_item_id: 'wi-101',
    parent_title: pick({
      zh: '连接器 v2 重构与窄屏适配',
      en: 'Connector v2 refactor & narrow layout',
    }),
    owner_bot_id: 'bot-backend',
    owner_bot_name: nameOf('bot-backend'),
    origin_bot_id: 'bot-lead',
    origin_bot_name: nameOf('bot-lead'),
    session_id: 'sess-be-onebot',
    waiting_since: minutesAgo(4),
    updated_at: minutesAgo(4),
    github_pr_snapshot: {
      ci_status: 'passed',
      ci_summary: 'All 18 checks passed',
      host: 'github.com',
      kind: 'pr',
      mergeable: 'mergeable',
      number: 402,
      owner: 'LunaY77',
      repo: 'ello',
      state: 'open',
      synced_at: minutesAgo(2),
      title: 'feat(connectors): split OneBot transport adapter',
      unresolved_threads: 0,
      url: 'https://github.com/LunaY77/ello/pull/402',
    },
  });

  const child113 = makeWorkItem({
    id: 'wi-113',
    title: pick({
      zh: '重构 layout-math.ts 720px 窄屏断点',
      en: 'Refactor layout-math.ts 720px breakpoint',
    }),
    done_means: pick({
      zh: '在 720px 下保证零横向滚动条并通过全部响应式单测',
      en: 'Ensure zero horizontal overflow at 720px and pass responsive tests',
    }),
    status: 'in_progress',
    parent_item_id: 'wi-101',
    parent_title: pick({
      zh: '连接器 v2 重构与窄屏适配',
      en: 'Connector v2 refactor & narrow layout',
    }),
    owner_bot_id: 'bot-frontend',
    owner_bot_name: nameOf('bot-frontend'),
    origin_bot_id: 'bot-designer',
    origin_bot_name: nameOf('bot-designer'),
    session_id: 'sess-fe-layout',
    updated_at: minutesAgo(2),
  });

  const child114 = makeWorkItem({
    id: 'wi-114',
    title: pick({
      zh: '补齐 scoped token 按 Bot 过滤与回归单测',
      en: 'Add scoped token per-bot filter and regression tests',
    }),
    done_means: pick({
      zh: 'CLI 与控制面均按 bot_id 隔离连接器凭证读取',
      en: 'Scope connector credentials by bot_id across CLI and server',
    }),
    status: 'done',
    parent_item_id: 'wi-101',
    parent_title: pick({
      zh: '连接器 v2 重构与窄屏适配',
      en: 'Connector v2 refactor & narrow layout',
    }),
    owner_bot_id: 'bot-backend',
    owner_bot_name: nameOf('bot-backend'),
    origin_bot_id: 'bot-lead',
    origin_bot_name: nameOf('bot-lead'),
    session_id: 'sess-be-scope',
    updated_at: minutesAgo(18),
  });

  const child120 = makeWorkItem({
    id: 'wi-120',
    title: pick({
      zh: '暗色对比度矩阵 88 组回归',
      en: 'Run 88-pair dark mode contrast matrix',
    }),
    status: 'done',
    parent_item_id: 'wi-106',
    owner_bot_id: 'bot-frontend',
    owner_bot_name: nameOf('bot-frontend'),
    origin_bot_id: 'bot-qa',
    origin_bot_name: nameOf('bot-qa'),
    updated_at: minutesAgo(15),
  });

  const child121 = makeWorkItem({
    id: 'wi-121',
    title: pick({
      zh: '补齐 DeckDialog 焦点陷阱回归用例',
      en: 'Add DeckDialog focus-trap regression spec',
    }),
    status: 'in_progress',
    parent_item_id: 'wi-106',
    owner_bot_id: 'bot-frontend',
    owner_bot_name: nameOf('bot-frontend'),
    origin_bot_id: 'bot-lead',
    origin_bot_name: nameOf('bot-lead'),
    updated_at: minutesAgo(6),
  });

  const item104 = makeWorkItem({
    id: 'wi-104',
    title: pick({ zh: '12 月发布范围', en: 'December release scope' }),
    done_means: pick({
      zh: '锁定 0.9.2 发布清单并同步前后端分支排期',
      en: 'Lock 0.9.2 release scope and align frontend & backend branches',
    }),
    status: 'needs_you',
    owner_bot_id: 'bot-lead',
    owner_bot_name: nameOf('bot-lead'),
    session_id: 'sess-lead-home',
    waiting_since: minutesAgo(40),
    updated_at: minutesAgo(40),
    github_pr_snapshot: {
      ci_status: 'passed',
      ci_summary: 'All 24 checks passed',
      host: 'github.com',
      kind: 'pr',
      mergeable: 'mergeable',
      number: 396,
      owner: 'LunaY77',
      repo: 'ello',
      state: 'open',
      synced_at: minutesAgo(5),
      title: 'feat(connectors): split connector runtime v2',
      unresolved_threads: 0,
      url: 'https://github.com/LunaY77/ello/pull/396',
    },
  });

  const item109 = makeWorkItem({
    id: 'wi-109',
    title: pick({
      zh: '连接器空状态选哪一版？',
      en: 'Which empty state for Connectors?',
    }),
    done_means: pick({
      zh: '确认单栏极简版或双卡片引导版空状态并同步设计令牌',
      en: 'Approve minimal or guided empty state and freeze design tokens',
    }),
    status: 'needs_you',
    owner_bot_id: 'bot-designer',
    owner_bot_name: nameOf('bot-designer'),
    session_id: 'sess-design-empty',
    waiting_since: minutesAgo(26),
    updated_at: minutesAgo(26),
  });

  const item101 = makeWorkItem({
    id: 'wi-101',
    title: pick({
      zh: '连接器 v2 重构与窄屏适配',
      en: 'Connector v2 refactor & narrow layout',
    }),
    done_means: pick({
      zh: '完成 OneBot 适配器拆分、720px 断点重构与 scoped token 回归',
      en: 'Finish OneBot split, 720px layout pass, and scoped token tests',
    }),
    status: 'in_progress',
    owner_bot_id: 'bot-lead',
    owner_bot_name: nameOf('bot-lead'),
    session_id: 'sess-lead-connectors',
    updated_at: minutesAgo(12),
    progress: {
      total: 3,
      done: 2,
      cancelled: 0,
      needs_you: 1,
      in_progress: 1,
      waiting: 0,
    },
  });

  const item106 = makeWorkItem({
    id: 'wi-106',
    title: pick({
      zh: 'Storybook 双主题与 axe-core 全量门禁',
      en: 'Storybook dual-theme & axe-core full gate',
    }),
    done_means: pick({
      zh: '全部 Redesign 套件在 Light/Dark 下零控制台错误与零 axe 违规',
      en: 'Zero console errors and zero axe-core violations across themes',
    }),
    status: 'in_progress',
    owner_bot_id: 'bot-frontend',
    owner_bot_name: nameOf('bot-frontend'),
    session_id: 'sess-fe-sb',
    updated_at: minutesAgo(8),
    progress: {
      total: 5,
      done: 4,
      cancelled: 0,
      needs_you: 0,
      in_progress: 1,
      waiting: 0,
    },
  });

  const item108 = makeWorkItem({
    id: 'wi-108',
    title: pick({
      zh: '等待 TestFlight 构建审核回执',
      en: 'Waiting for TestFlight build review receipt',
    }),
    done_means: pick({
      zh: '收到苹果审核通过回执并推送内部测试组',
      en: 'Receive review receipt and publish to internal beta group',
    }),
    status: 'waiting',
    waiting_note: pick({ zh: '苹果审核队列', en: 'App Review queue' }),
    blocked_by_item_ids: ['wi-104'],
    owner_bot_id: 'bot-ops',
    owner_bot_name: nameOf('bot-ops'),
    session_id: 'sess-ops-tf',
    updated_at: hoursAgo(2),
  });

  const item115 = makeWorkItem({
    id: 'wi-115',
    title: pick({
      zh: '规划 0.9.3 Android SSE 断线追平策略',
      en: 'Plan 0.9.3 Android SSE catch-up strategy',
    }),
    done_means: pick({
      zh: '输出移动端增量序列追平与后台重连退避规格',
      en: 'Draft mobile change-seq catch-up and reconnect backoff spec',
    }),
    status: 'planned',
    owner_bot_id: 'bot-researcher',
    owner_bot_name: nameOf('bot-researcher'),
    session_id: 'sess-res-android',
    updated_at: hoursAgo(3),
  });

  const doneRootItems: MissionControlRedesignItem[] = [
    makeWorkItem({
      id: 'wi-098',
      title: pick({
        zh: '迁移 Playwright E2E 至真实编译版 Go ello-server',
        en: 'Migrate Playwright E2E to compiled Go ello-server',
      }),
      status: 'done',
      owner_bot_id: 'bot-backend',
      owner_bot_name: nameOf('bot-backend'),
      updated_at: hoursAgo(5),
    }),
    makeWorkItem({
      id: 'wi-097',
      title: pick({
        zh: '锁定暗色纸面与内嵌防融边 Token 体系',
        en: 'Freeze dark paper and inset border tokens',
      }),
      status: 'done',
      owner_bot_id: 'bot-designer',
      owner_bot_name: nameOf('bot-designer'),
      updated_at: hoursAgo(8),
    }),
    makeWorkItem({
      id: 'wi-096',
      title: pick({
        zh: '废弃旧版 HTTP fake-backend 独立进程脚本',
        en: 'Retire legacy standalone HTTP fake-backend script',
      }),
      status: 'cancelled',
      owner_bot_id: 'bot-ops',
      owner_bot_name: nameOf('bot-ops'),
      updated_at: hoursAgo(12),
    }),
  ];

  const deckItemsById: Record<string, DeckItem> = {
    'wi-104': {
      id: 'wi-104',
      title: item104.title,
      doneMeans: item104.done_means,
      status: 'needs_you',
      waitStartedAt: Date.parse(minutesAgo(40)),
      waitLabel: pick({ zh: '40 分钟', en: '40m' }),
      bot: {
        id: 'bot-lead',
        name: nameOf('bot-lead'),
        avatar: 'preset:lead',
      },
      sessionId: 'sess-lead-home',
      sessionTitle: pick({ zh: '主对话', en: 'Main chat' }),
      attachments: [
        {
          id: 'att-release-notes',
          name: pick({ zh: '0.9.2 版本说明.md', en: 'release-0.9.2.md' }),
          kind: 'file',
          meta: '4.2 KB',
        },
        {
          id: 'att-pr-396',
          name: 'PR #396',
          kind: 'pr',
          statusLabel: pick({ zh: '已合入', en: 'Merged' }),
        },
      ],
      subtasks: [
        {
          id: 'sub-pr-396',
          title: pick({
            zh: '合入连接器拆分 PR #396 与单测',
            en: 'Merge connector split PR #396 & tests',
          }),
          status: 'done',
          ownerBotName: nameOf('bot-backend'),
          targetItemId: 'wi-114',
        },
        {
          id: 'sub-onebot',
          title: child112.title,
          status: 'needs_you',
          ownerBotName: nameOf('bot-backend'),
          targetItemId: 'wi-112',
        },
      ],
      activities: [
        {
          id: 'act-104-1',
          kind: 'status',
          authorKind: 'bot',
          authorBotId: 'bot-backend',
          authorAvatar: 'preset:backend',
          authorName: nameOf('bot-backend'),
          text: pick({
            zh: '后端已完成连接器拆分与 24 项回归测试',
            en: 'Backend finished connector split with 24 passing tests',
          }),
          timestampLabel: '52m',
          source: null,
        },
        {
          id: 'act-104-2',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorAvatar: 'preset:lead',
          authorName: nameOf('bot-lead'),
          text: pick({
            zh: '已核对冲突文件，发起发布范围确认',
            en: 'Checked file overlap and requested release scope confirmation',
          }),
          timestampLabel: '40m',
          source: {
            sessionId: 'sess-lead-home',
            nodeId: 'n-104-ask',
            seq: 18,
            runId: 'run-104',
            reachable: true,
          },
        },
      ],
      question: {
        askId: 'ask-104',
        prompt: pick({
          zh: '设置页改版 12 月一起发，还是拆到 1 月？',
          en: 'Ship settings redesign in December or defer to January?',
        }),
        options: [
          {
            id: 'opt-jan',
            label: pick({
              zh: '12 月只发连接器拆分，设置页改版放 1 月',
              en: 'Ship connector split in Dec; move settings redesign to Jan',
            }),
            recommended: true,
          },
          {
            id: 'opt-dec',
            label: pick({
              zh: '两项合并在 12 月一起发版',
              en: 'Ship both together in December',
            }),
          },
        ],
        shortcutsEnabled: true,
      },
      sourceExcerpt: {
        sessionId: 'sess-lead-home',
        sessionTitle: pick({ zh: '主对话', en: 'Main chat' }),
        state: 'anchored',
        anchor: {
          sessionId: 'sess-lead-home',
          nodeId: 'n-104-ask',
          seq: 18,
          runId: 'run-104',
          reachable: true,
        },
        hasEarlier: false,
        hasLater: false,
        messages: [
          {
            id: 'm-104-1',
            nodeId: 'n-104-user',
            seq: 16,
            role: 'user',
            content: pick({
              zh: '帮我核一下 0.9.2 的改动范围，看看设置页改版和连接器拆分有没有文件冲突。',
              en: 'Check 0.9.2 scope and see whether settings redesign overlaps with the connector split.',
            }),
            timestampLabel: '10:08',
          },
          {
            id: 'm-104-2',
            nodeId: 'n-104-ask',
            seq: 18,
            runId: 'run-104',
            role: 'assistant',
            content: pick({
              zh: '我对比了两条分支的改动清单：后端连接器拆分已经跑通全部单测并合入 PR #396；设置页改版触及顶栏与导航壳层。如果 12 月只先发连接器拆分，今晚就能切候选分支。',
              en: 'Backend connector split already passed tests and merged in PR #396; settings redesign touches topbar chrome. Shipping connector split alone lets us cut a release candidate tonight.',
            }),
            timestampLabel: '10:14',
            attachments: [
              {
                id: 'tr-104-doc',
                name: pick({ zh: '0.9.2 版本说明.md', en: 'release-0.9.2.md' }),
                kind: 'file',
                meta: '4.2 KB',
              },
            ],
          },
        ],
      },
    },
    'wi-112': {
      id: 'wi-112',
      title: child112.title,
      doneMeans: child112.done_means,
      status: 'needs_you',
      waitStartedAt: Date.parse(minutesAgo(4)),
      waitLabel: pick({ zh: '4 分钟', en: '4m' }),
      bot: {
        id: 'bot-backend',
        name: nameOf('bot-backend'),
        avatar: 'preset:backend',
      },
      sessionId: 'sess-be-onebot',
      sessionTitle: pick({
        zh: 'OneBot 连接器拆分',
        en: 'OneBot adapter split',
      }),
      attachments: [
        {
          id: 'att-pr-402',
          name: 'PR #402',
          kind: 'pr',
          statusLabel: 'CI ✓',
        },
      ],
      activities: [
        {
          id: 'act-112-1',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-backend',
          authorAvatar: 'preset:backend',
          authorName: nameOf('bot-backend'),
          text: pick({
            zh: '正向 HTTP 与反向 WS 均已实现，等待确认默认模式',
            en: 'Both reverse WS and HTTP adapters are ready; awaiting default mode pick',
          }),
          timestampLabel: '4m',
          source: {
            sessionId: 'sess-be-onebot',
            nodeId: 'n-112-ask',
            seq: 9,
            runId: 'run-112',
            reachable: true,
          },
        },
      ],
      question: {
        askId: 'ask-112',
        prompt: pick({
          zh: 'OneBot v11 默认选用反向 WebSocket 还是正向 HTTP 轮询？',
          en: 'Use reverse WebSocket or forward HTTP polling as the OneBot v11 default?',
        }),
        options: [
          {
            id: 'opt-rws',
            label: pick({
              zh: '反向 WebSocket（低延迟、免公网端口映射）',
              en: 'Reverse WebSocket (low latency, no port forwarding)',
            }),
            recommended: true,
          },
          {
            id: 'opt-http',
            label: pick({
              zh: '正向 HTTP（仅兼容旧脚本）',
              en: 'Forward HTTP (legacy script compatibility)',
            }),
          },
        ],
        shortcutsEnabled: true,
      },
      sourceExcerpt: {
        sessionId: 'sess-be-onebot',
        sessionTitle: pick({
          zh: 'OneBot 连接器拆分',
          en: 'OneBot adapter split',
        }),
        state: 'anchored',
        anchor: {
          sessionId: 'sess-be-onebot',
          nodeId: 'n-112-ask',
          seq: 9,
          runId: 'run-112',
          reachable: true,
        },
        messages: [
          {
            id: 'm-112-1',
            nodeId: 'n-112-ask',
            seq: 9,
            runId: 'run-112',
            role: 'assistant',
            content: pick({
              zh: 'PR #402 的 24 项回归测试已通过。反向 WS 无需暴露宿主机端口，建议作为默认连接模式。',
              en: 'All 24 regression tests in PR #402 passed. Reverse WS avoids opening host ports and is recommended as default.',
            }),
            timestampLabel: '09:56',
          },
        ],
      },
    },
    'wi-109': {
      id: 'wi-109',
      title: item109.title,
      doneMeans: item109.done_means,
      status: 'needs_you',
      waitStartedAt: Date.parse(minutesAgo(26)),
      waitLabel: pick({ zh: '26 分钟', en: '26m' }),
      bot: {
        id: 'bot-designer',
        name: nameOf('bot-designer'),
        avatar: 'preset:designer',
      },
      sessionId: 'sess-design-empty',
      sessionTitle: pick({
        zh: '连接器空状态方案',
        en: 'Connectors empty state',
      }),
      activities: [
        {
          id: 'act-109-1',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-designer',
          authorAvatar: 'preset:designer',
          authorName: nameOf('bot-designer'),
          text: pick({
            zh: '两版明暗截图已对齐，等待定稿版本',
            en: 'Both light/dark drafts aligned; awaiting final pick',
          }),
          timestampLabel: '26m',
          source: null,
        },
      ],
      question: {
        askId: 'ask-109',
        prompt: pick({
          zh: '连接器空状态采用极简居中卡，还是带常用接入快捷卡？',
          en: 'Use a minimal centered empty card or quick-connect starter cards?',
        }),
        options: [
          {
            id: 'opt-minimal',
            label: pick({
              zh: '极简居中卡（单主按钮，视觉更克制）',
              en: 'Minimal centered card (single CTA, cleaner)',
            }),
            recommended: true,
          },
          {
            id: 'opt-starter',
            label: pick({
              zh: '常用接入快捷卡（直达 GitHub / Slack / 飞书）',
              en: 'Starter cards (direct GitHub / Slack / Feishu shortcuts)',
            }),
          },
        ],
        shortcutsEnabled: true,
      },
      sourceExcerpt: {
        sessionId: 'sess-design-empty',
        sessionTitle: pick({
          zh: '连接器空状态方案',
          en: 'Connectors empty state',
        }),
        state: 'unanchored',
        messages: [
          {
            id: 'm-109-1',
            nodeId: 'n-109-1',
            seq: 1,
            role: 'assistant',
            content: pick({
              zh: '已按 DESIGN.md 中性纸面约束产出两版空状态草图，均无大面积着色。',
              en: 'Prepared both empty-state drafts under DESIGN.md neutral paper rules.',
            }),
            timestampLabel: '09:34',
          },
        ],
      },
    },
  };

  return {
    bots,
    items: [item104, item109, item101, item106, item108, item115],
    childrenByParent: {
      'wi-101': [child112, child113, child114],
      'wi-106': [child120, child121],
    },
    needsYouChildren: [child112],
    doneRootItems,
    deckItemsById,
  };
}

function DesktopChromeFrame({
  width = 1140,
  height = 700,
  needsYouItems = [],
  children,
}: {
  width?: number;
  height?: number;
  needsYouItems?: readonly RedesignNeedsYouItem[];
  children: ReactNode;
}) {
  const { pick } = useI18n();
  const [pinned, setPinned] = useState(false);
  const [hoverPeek, setHoverPeek] = useState(false);
  const visualState = deriveSidebarVisualState(pinned, hoverPeek);

  const ungroupedBots: readonly RedesignSidebarBot[] = useMemo(
    () => [
      {
        id: 'bot-lead',
        name: pick({ zh: '主控', en: 'Lead' }),
        avatar: 'preset:lead',
        status: needsYouItems.some((i) => i.botId === 'bot-lead')
          ? 'needs_you'
          : 'idle',
      },
      {
        id: 'bot-docs',
        name: pick({ zh: '文档', en: 'Docs' }),
        avatar: 'preset:studio',
        status: 'idle',
      },
    ],
    [needsYouItems, pick],
  );

  const groups: readonly RedesignBotGroup[] = useMemo(
    () => [
      {
        id: 'grp-eng',
        name: { zh: '研发团队', en: 'Engineering' },
        collapsed: false,
        bots: [
          {
            id: 'bot-backend',
            name: pick({ zh: '后端', en: 'Backend' }),
            avatar: 'preset:backend',
            status: needsYouItems.some((i) => i.botId === 'bot-backend')
              ? 'needs_you'
              : 'running',
          },
          {
            id: 'bot-frontend',
            name: pick({ zh: '前端', en: 'Frontend' }),
            avatar: 'preset:frontend',
            status: 'running',
          },
          {
            id: 'bot-designer',
            name: pick({ zh: '设计', en: 'Designer' }),
            avatar: 'preset:designer',
            status: needsYouItems.some((i) => i.botId === 'bot-designer')
              ? 'needs_you'
              : 'idle',
          },
        ],
      },
    ],
    [needsYouItems, pick],
  );

  return (
    <div
      data-bot-floor=""
      style={{
        ['--bot-chroma' as string]: '0',
        width: `${width}px`,
        height: `${height}px`,
      }}
      className="relative flex max-w-full overflow-hidden rounded-[14px] border border-border bg-floor text-foreground shadow-lg"
    >
      {/* 模拟 macOS 红绿灯安全区 */}
      <div
        aria-hidden="true"
        className="pointer-events-none absolute top-[16px] left-[12px] z-[30] flex items-center gap-[8px]"
      >
        <span className="size-[12px] rounded-full bg-destructive ring-1 ring-foreground/15 ring-inset" />
        <span className="size-[12px] rounded-full bg-warning-dot ring-1 ring-foreground/15 ring-inset" />
        <span className="size-[12px] rounded-full bg-success ring-1 ring-foreground/15 ring-inset" />
      </div>

      <RedesignSidebar
        pinned={pinned}
        onPinnedChange={(next) => {
          setPinned(next);
          setHoverPeek(false);
        }}
        hoverPeek={hoverPeek}
        onHoverPeekChange={setHoverPeek}
        activeNavId="tasks"
        needsYouItems={needsYouItems}
        ungroupedBots={ungroupedBots}
        groups={groups}
        host={{
          id: 'local',
          label: { zh: '本机', en: 'This Mac' },
          status: 'online',
        }}
        simulateMacTrafficLights
        isMac
      />

      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {/* 44px 顶部导航条 */}
        <div className="flex h-[44px] shrink-0 items-center gap-1 px-2">
          {visualState === 'collapsed' ? (
            <>
              <ToggleSidebarButton
                visualState="collapsed"
                onClick={() => {
                  setPinned(true);
                  setHoverPeek(false);
                }}
                isMac
              />
              <span
                aria-hidden="true"
                className="mx-1 h-[14px] w-px bg-foreground/12"
              />
            </>
          ) : null}
          <button
            type="button"
            disabled
            aria-label={pick({ zh: '后退', en: 'Back' })}
            className="inline-flex size-7 items-center justify-center rounded-[7px] text-muted-foreground opacity-[0.32]"
          >
            <ArrowLeft aria-hidden="true" className="size-[15px]" />
          </button>
          <button
            type="button"
            disabled
            aria-label={pick({ zh: '前进', en: 'Forward' })}
            className="inline-flex size-7 items-center justify-center rounded-[7px] text-muted-foreground opacity-[0.32]"
          >
            <ArrowRight aria-hidden="true" className="size-[15px]" />
          </button>
          <span className="ml-1 text-[13px] font-medium text-foreground">
            {pick({ zh: '任务', en: 'Mission Control' })}
          </span>
        </div>

        <div className="relative flex min-h-0 min-w-0 flex-1 overflow-hidden">
          {children}
        </div>
      </div>
    </div>
  );
}

/** 交互式完整任务页 + 实机联动真实 DeckDialog（支持连续拍板、状态迁入进行中与 Esc 焦点回原行）。 */
function InteractiveMissionControlStory({
  initialOpenDeckItemId = null,
  deckAutoFocusOnOpen = true,
}: {
  initialOpenDeckItemId?: string | null;
  deckAutoFocusOnOpen?: boolean;
}) {
  const { locale, pick } = useI18n();
  const initialData = useMemo(() => createRichDataset(pick), [pick]);
  const [items, setItems] = useState(initialData.items);
  const [childrenByParent, setChildrenByParent] = useState(
    initialData.childrenByParent,
  );
  const [needsYouChildren, setNeedsYouChildren] = useState(
    initialData.needsYouChildren,
  );
  const [deckItemsById, setDeckItemsById] = useState(initialData.deckItemsById);

  const handleDecisionSubmit = useCallback(
    (itemId: string, payload: DecisionSubmitPayload) => {
      if (payload.mode !== 'decide') return;
      const targetDeck = Object.hasOwn(deckItemsById, itemId)
        ? deckItemsById[itemId]
        : undefined;
      const optionSummary = formatSelectedOptionLabels(
        payload.selectedOptionIds,
        targetDeck?.question?.options ?? [],
        locale,
      );
      const summary =
        [optionSummary, payload.text.trim()].filter(Boolean).join(' · ') ||
        pick({ zh: '已确认', en: 'Confirmed' });

      setItems((prev) =>
        prev.map((it) =>
          it.id === itemId
            ? {
                ...it,
                status: 'in_progress',
                pending_inbox_count: 0,
                pending_inbox_ids: [],
              }
            : it,
        ),
      );
      setChildrenByParent((prev) => {
        const next: Record<string, MissionControlRedesignItem[]> = {};
        for (const [parentId, children] of Object.entries(prev)) {
          next[parentId] = children.map((child) =>
            child.id === itemId
              ? {
                  ...child,
                  status: 'in_progress',
                  pending_inbox_count: 0,
                  pending_inbox_ids: [],
                }
              : child,
          );
        }
        return next;
      });
      setNeedsYouChildren((prev) => prev.filter((c) => c.id !== itemId));
      setDeckItemsById((prev) => {
        const existing = prev[itemId];
        if (!existing) return prev;
        return {
          ...prev,
          [itemId]: {
            ...existing,
            status: 'in_progress',
            question: existing.question
              ? { ...existing.question, resolvedAnswer: summary }
              : null,
          },
        };
      });
    },
    [deckItemsById, locale, pick],
  );

  const sidebarNeedsYou = useMemo<RedesignNeedsYouItem[]>(() => {
    const allNeeds = [
      ...items.filter((i) => i.status === 'needs_you'),
      ...needsYouChildren.filter((c) => c.status === 'needs_you'),
    ];
    return allNeeds.map((it) => ({
      id: it.id,
      title: it.title,
      botId: it.owner_bot_id,
      botName: it.owner_bot_name,
      botAvatar:
        initialData.bots.find((b) => b.id === it.owner_bot_id)?.avatar_ref ??
        null,
      waitingDuration: '12m',
    }));
  }, [initialData.bots, items, needsYouChildren]);

  return (
    <DesktopChromeFrame needsYouItems={sidebarNeedsYou}>
      <MissionControlRedesign
        items={items}
        childrenByParent={childrenByParent}
        needsYouChildren={needsYouChildren}
        doneRootItems={initialData.doneRootItems}
        bots={initialData.bots}
        deckItemsById={deckItemsById}
        initialOpenDeckItemId={initialOpenDeckItemId}
        deckPresentation="contained"
        deckAutoFocusOnOpen={deckAutoFocusOnOpen}
        onDecisionSubmit={handleDecisionSubmit}
        onChatWithBot={fn()}
        onJumpToSource={fn()}
      />
    </DesktopChromeFrame>
  );
}

/** 清空 Needs you 后的安静绿勾态（支持一键切换「有后台任务」与「全局全空」双子态）。 */
function AllClearQuietStory() {
  const { pick } = useI18n();
  const data = useMemo(() => createRichDataset(pick), [pick]);
  const [globalEmpty, setGlobalEmpty] = useState(false);

  const quietItems = useMemo(
    () =>
      data.items
        .filter((it) => it.status !== 'needs_you')
        .map((it) =>
          it.id === 'wi-101'
            ? {
                ...it,
                progress: {
                  ...it.progress,
                  needs_you: 0,
                  done: 2,
                  in_progress: 1,
                },
              }
            : it,
        ),
    [data.items],
  );

  const quietChildren = useMemo(
    () => ({
      'wi-101': (data.childrenByParent['wi-101'] ?? []).map((c) =>
        c.status === 'needs_you'
          ? {
              ...c,
              status: 'in_progress' as const,
              pending_inbox_count: 0,
              pending_inbox_ids: [],
            }
          : c,
      ),
      'wi-106': data.childrenByParent['wi-106'] ?? [],
    }),
    [data.childrenByParent],
  );

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={() => {
            setGlobalEmpty(false);
          }}
          className="rounded-[7px] border border-border bg-paper px-3 py-1 text-[12px] font-medium text-foreground shadow-[var(--paper-lift)]"
        >
          {pick({ zh: '有进行中/等待中任务', en: 'With running items' })}
        </button>
        <button
          type="button"
          onClick={() => {
            setGlobalEmpty(true);
          }}
          className="rounded-[7px] border border-border bg-paper px-3 py-1 text-[12px] font-medium text-foreground shadow-[var(--paper-lift)]"
        >
          {pick({ zh: '全局零任务空态', en: 'Global empty' })}
        </button>
      </div>
      <DesktopChromeFrame height={560}>
        <MissionControlRedesign
          items={globalEmpty ? [] : quietItems}
          childrenByParent={globalEmpty ? {} : quietChildren}
          doneRootItems={globalEmpty ? [] : data.doneRootItems}
          bots={data.bots}
          deckPresentation="contained"
          onChatWithBot={fn()}
        />
      </DesktopChromeFrame>
    </div>
  );
}

/** 单空闲 Bot 双钮空态 + 多条件筛选无匹配态对比展示。 */
function IdleAndFilteredEmptyStory() {
  const { pick } = useI18n();
  const data = useMemo(() => createRichDataset(pick), [pick]);

  return (
    <div className="flex flex-col gap-5">
      <div className="h-[340px] w-[960px] max-w-full overflow-hidden rounded-[14px] border border-border shadow-md">
        <MissionControlRedesign
          items={data.items}
          childrenByParent={data.childrenByParent}
          needsYouChildren={data.needsYouChildren}
          bots={data.bots}
          initialSelectedBotIds={['bot-docs']}
          headingLevel="h2"
          ariaLabel={pick({
            zh: '单空闲 Bot 空态列表',
            en: 'Single idle bot empty state',
          })}
          deckPresentation="contained"
          onChatWithBot={fn()}
        />
      </div>

      <div className="h-[340px] w-[960px] max-w-full overflow-hidden rounded-[14px] border border-border shadow-md">
        <MissionControlRedesign
          items={data.items}
          childrenByParent={data.childrenByParent}
          needsYouChildren={data.needsYouChildren}
          bots={data.bots}
          initialSearchText="nonexistent-pr-999"
          headingLevel="h2"
          ariaLabel={pick({
            zh: '多条件无匹配空态列表',
            en: 'Filtered empty state',
          })}
          deckPresentation="contained"
          onChatWithBot={fn()}
        />
      </div>
    </div>
  );
}

/** 加载骨架态与错误重试恢复态。 */
function LoadingAndErrorStory() {
  const { pick } = useI18n();
  const data = useMemo(() => createRichDataset(pick), [pick]);
  const [recovered, setRecovered] = useState(false);

  return (
    <div className="flex flex-col gap-5">
      <div className="h-[380px] w-[960px] max-w-full overflow-hidden rounded-[14px] border border-border shadow-md">
        <MissionControlRedesign
          items={[]}
          bots={data.bots}
          loading
          headingLevel="h2"
          ariaLabel={pick({
            zh: '任务加载骨架态',
            en: 'Loading skeleton state',
          })}
          deckPresentation="contained"
        />
      </div>

      <div className="h-[340px] w-[960px] max-w-full overflow-hidden rounded-[14px] border border-border shadow-md">
        <MissionControlRedesign
          items={recovered ? data.items : []}
          childrenByParent={recovered ? data.childrenByParent : {}}
          needsYouChildren={recovered ? data.needsYouChildren : []}
          bots={data.bots}
          error={
            recovered
              ? null
              : pick({
                  zh: '控制面返回 HTTP 503：SQLite 只读连接池繁忙',
                  en: 'Control plane returned HTTP 503: SQLite reader pool busy',
                })
          }
          onRetry={() => {
            setRecovered(true);
          }}
          headingLevel="h2"
          ariaLabel={pick({ zh: '任务失败重试态', en: 'Error retry state' })}
          deckPresentation="contained"
        />
      </div>
    </div>
  );
}

/** 720px 窄屏 + 英文长不可断标题/Bot 名零溢出压力验证（点行触发 Deck <= 959px 上下排布）。 */
function Narrow720pxStory() {
  const longBots: MissionControlRedesignBot[] = [
    {
      id: 'bot-arch',
      name: 'PrincipalArchitectureCoordinatorWithoutSpaces',
      avatar_ref: 'preset:lead',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-dist',
      name: 'DistributedSystemsVerificationSpecialist',
      avatar_ref: 'preset:backend',
      enabled: true,
      paused: false,
    },
    {
      id: 'bot-ui',
      name: 'DesktopAccessibilityDesignEngineer',
      avatar_ref: 'preset:frontend',
      enabled: true,
      paused: false,
    },
  ];

  const longChild = makeWorkItem({
    id: 'wi-902',
    title:
      'InvestigateUnbreakableTokenOverflowInVeryLongRepositoryIdentifierhttps://github.com/org/super-long-repository-name/pull/99999',
    done_means:
      'Verify zero horizontal scrollbars across 720px container and stacked Deck dialog',
    status: 'needs_you',
    parent_item_id: 'wi-901',
    parent_title:
      'CrossPlatformDesktopLayoutHardeningAndNarrowViewportVerificationSuite',
    owner_bot_id: 'bot-dist',
    owner_bot_name: 'DistributedSystemsVerificationSpecialist',
    origin_bot_id: 'bot-arch',
    origin_bot_name: 'PrincipalArchitectureCoordinatorWithoutSpaces',
    session_id: 'sess-narrow-902',
    waiting_since: minutesAgo(14),
    updated_at: minutesAgo(14),
    github_pr_snapshot: {
      ci_status: 'passed',
      ci_summary: 'Checks green',
      host: 'github.com',
      kind: 'pr',
      mergeable: 'mergeable',
      number: 9999,
      owner: 'LunaY77',
      repo: 'ello',
      state: 'open',
      synced_at: minutesAgo(3),
      title: 'fix(layout): eliminate horizontal overflow at 720px',
      unresolved_threads: 1,
      url: 'https://github.com/LunaY77/ello/pull/9999',
    },
  });

  const longItems: MissionControlRedesignItem[] = [
    makeWorkItem({
      id: 'wi-901',
      title:
        'CrossPlatformDesktopLayoutHardeningAndNarrowViewportVerificationSuite',
      done_means:
        'Zero horizontal overflow across all breakpoints down to 720px',
      status: 'in_progress',
      owner_bot_id: 'bot-arch',
      owner_bot_name: 'PrincipalArchitectureCoordinatorWithoutSpaces',
      session_id: 'sess-narrow-901',
      updated_at: minutesAgo(9),
      progress: {
        total: 2,
        done: 1,
        cancelled: 0,
        needs_you: 1,
        in_progress: 0,
        waiting: 0,
      },
    }),
    makeWorkItem({
      id: 'wi-904',
      title:
        'AwaitingExternalSignOffForMultiRegionInferenceFallbackConfigurationPolicy',
      done_means: 'Receive sign-off before enabling automatic region failover',
      status: 'waiting',
      waiting_note: 'External security architecture review board queue',
      blocked_by_item_ids: ['wi-901', 'wi-902'],
      owner_bot_id: 'bot-ui',
      owner_bot_name: 'DesktopAccessibilityDesignEngineer',
      session_id: 'sess-narrow-904',
      updated_at: hoursAgo(1),
    }),
  ];

  const longChildren: Record<string, MissionControlRedesignItem[]> = {
    'wi-901': [
      longChild,
      makeWorkItem({
        id: 'wi-903',
        title:
          'VerifyKeyboardFocusRestorationAfterClosingStackedDeckOverlayAt720px',
        status: 'done',
        parent_item_id: 'wi-901',
        owner_bot_id: 'bot-ui',
        owner_bot_name: 'DesktopAccessibilityDesignEngineer',
        origin_bot_id: 'bot-arch',
        origin_bot_name: 'PrincipalArchitectureCoordinatorWithoutSpaces',
        updated_at: minutesAgo(22),
      }),
    ],
  };

  return (
    <DesktopChromeFrame width={720} height={680}>
      <MissionControlRedesign
        items={longItems}
        childrenByParent={longChildren}
        needsYouChildren={[longChild]}
        bots={longBots}
        deckPresentation="contained"
      />
    </DesktopChromeFrame>
  );
}

/** 12+ 常驻 Bot 多选 Popover 搜索与活态条 +{K} 活跃动态折叠态。 */
function ManyBotsOverflowStory() {
  const { pick } = useI18n();
  const manyBots: MissionControlRedesignBot[] = useMemo(
    () => [
      {
        id: 'b-1',
        name: pick({ zh: '主控', en: 'Lead' }),
        avatar_ref: 'preset:lead',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-2',
        name: pick({ zh: '后端', en: 'Backend' }),
        avatar_ref: 'preset:backend',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-3',
        name: pick({ zh: '前端', en: 'Frontend' }),
        avatar_ref: 'preset:frontend',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-4',
        name: pick({ zh: '设计', en: 'Designer' }),
        avatar_ref: 'preset:designer',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-5',
        name: pick({ zh: '运维', en: 'Ops' }),
        avatar_ref: 'preset:ops',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-6',
        name: pick({ zh: '验收', en: 'QA' }),
        avatar_ref: 'preset:acceptance',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-7',
        name: pick({ zh: '调研', en: 'Research' }),
        avatar_ref: 'preset:researcher',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-8',
        name: pick({ zh: '审查', en: 'Reviewer' }),
        avatar_ref: 'preset:backend-reviewer',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-9',
        name: pick({ zh: '安卓', en: 'Android' }),
        avatar_ref: 'preset:studio',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-10',
        name: pick({ zh: '安全', en: 'Security' }),
        avatar_ref: 'preset:ops',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-11',
        name: pick({ zh: '发版', en: 'Release' }),
        avatar_ref: 'preset:lead',
        enabled: true,
        paused: false,
      },
      // 已暂停但名下仍有活跃待处理项的 Bot（必须保留并标注 (已暂停)）
      {
        id: 'b-12',
        name: pick({ zh: '旧迁移', en: 'Legacy' }),
        avatar_ref: 'preset:backend',
        enabled: true,
        paused: true,
      },
      // 纯空闲常驻 Bot（绝不出现在活态快捷条，仅在 Popover「其余常驻」中可见）
      {
        id: 'b-13',
        name: pick({ zh: '文档', en: 'Docs' }),
        avatar_ref: 'preset:studio',
        enabled: true,
        paused: false,
      },
      {
        id: 'b-14',
        name: pick({ zh: '归档', en: 'Archive' }),
        avatar_ref: 'preset:designer',
        enabled: true,
        paused: false,
      },
    ],
    [pick],
  );

  const manyItems: MissionControlRedesignItem[] = useMemo(
    () =>
      manyBots.slice(0, 12).map((bot, idx) =>
        makeWorkItem({
          id: `wi-m-${idx + 1}`,
          title:
            idx < 4 || bot.id === 'b-12'
              ? pick({
                  zh: `${bot.name} 发起第 ${idx + 1} 项待拍板决策`,
                  en: `${bot.name} decision request #${idx + 1}`,
                })
              : pick({
                  zh: `${bot.name} 正在推进并行交付流水线 #${idx + 1}`,
                  en: `${bot.name} parallel delivery track #${idx + 1}`,
                }),
          status: idx < 4 || bot.id === 'b-12' ? 'needs_you' : 'in_progress',
          owner_bot_id: bot.id,
          owner_bot_name: bot.name,
          waiting_since: minutesAgo((idx + 1) * 5),
          updated_at: minutesAgo((idx + 1) * 3),
        }),
      ),
    [manyBots, pick],
  );

  return (
    <DesktopChromeFrame width={960} height={640}>
      <MissionControlRedesign
        items={manyItems}
        bots={manyBots}
        deckPresentation="contained"
      />
    </DesktopChromeFrame>
  );
}

const meta = {
  title: 'Redesign/08-MissionControl',
  component: MissionControlRedesign,
  parameters: {
    layout: 'padded',
  },
  args: {
    items: [],
    bots: [],
  },
} satisfies Meta<typeof MissionControlRedesign>;

export default meta;
type Story = StoryObj<typeof meta>;

export const InteractiveListWithDeck: Story = {
  render: () => <InteractiveMissionControlStory />,
};

export const DeckOpenOverlayState: Story = {
  render: () => (
    <InteractiveMissionControlStory
      initialOpenDeckItemId="wi-104"
      deckAutoFocusOnOpen={false}
    />
  ),
};

export const AllClearQuietState: Story = {
  render: () => <AllClearQuietStory />,
};

export const IdleBotEmptyAndFilterEmpty: Story = {
  render: () => <IdleAndFilteredEmptyStory />,
};

export const LoadingAndErrorStates: Story = {
  render: () => <LoadingAndErrorStory />,
};

export const Narrow720pxResponsive: Story = {
  render: () => <Narrow720pxStory />,
};

export const ManyBotsOverflowStrip: Story = {
  render: () => <ManyBotsOverflowStory />,
};
