import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type CSSProperties } from 'react';
import { fn } from 'storybook/test';

import type {
  BotOverviewAboutData,
  BotOverviewProfile,
  BotOverviewWorkItem,
  SessionThumbnailItem,
} from './bot-overview-types';
import { BotOverviewPage, type BotOverviewPageProps } from './BotOverviewPage';

import { getAvatarHueSync } from '@/components/bot-avatar';

const FIXED_NOW = Date.parse('2026-12-22T12:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(FIXED_NOW - minutes * 60_000).toISOString();
const daysAgo = (days: number, extraHours = 0) =>
  new Date(FIXED_NOW - (days * 24 + extraHours) * 3_600_000).toISOString();

function botFloorStyle(avatar: string): CSSProperties {
  const hue = getAvatarHueSync(avatar);
  return {
    '--bot-hue': String(hue?.hue ?? 260),
    '--bot-chroma': String(hue?.chroma ?? 1),
  } as CSSProperties;
}

const BACKEND_BOT: BotOverviewProfile = {
  id: 'bot-backend',
  name: '后端',
  role: 'Go 控制面与存储',
  avatar: 'preset:backend',
  paused: false,
};

const CORE_ACTIVE_SESSIONS: readonly SessionThumbnailItem[] = [
  {
    id: 's-home',
    title: '主对话',
    kind: 'home',
    lastUserPromptPreview: '数据库升级脚本别忘了配回滚。',
    lastMessagePreview:
      '会带上。每个迁移脚本都会配一份回滚验证，发布前两边都跑一遍。',
    modelLabel: 'GPT-5.5 Codex',
    state: 'quiet',
    updatedAt: minutesAgo(3),
  },
  {
    id: 's-onebot',
    title: 'OneBot 连接器拆分',
    kind: 'delegation',
    originBotId: 'bot-lead',
    originBotName: '主控',
    originBotAvatar: 'preset:lead',
    lastMessagePreview:
      '模块和 24 项单测都通过了，差一个默认连接方式等你拍板。',
    modelLabel: 'GPT-5.5 Codex',
    state: 'asking',
    pendingQuestionTitle: 'OneBot 默认用哪种连接？',
    updatedAt: minutesAgo(4),
  },
  {
    id: 's-token-scope',
    title: '授权接口按 Bot 取数',
    kind: 'delegation',
    originBotId: 'bot-frontend',
    originBotName: '前端',
    originBotAvatar: 'preset:frontend',
    lastMessagePreview:
      '加好了，传 Bot 编号后只返回它能用的连接器，回归测试全绿。',
    state: 'unread',
    updatedAt: minutesAgo(11),
  },
  {
    id: 's-reconnect',
    title: '断线重连测试',
    kind: 'delegation',
    originBotId: 'bot-lead',
    originBotName: '主控',
    originBotAvatar: 'preset:lead',
    lastMessagePreview: '正在跑心跳超时与并发重连边界压测，还剩两组。',
    state: 'running',
    runningActivityLabel: '运行 go test -race',
    updatedAt: minutesAgo(2),
  },
];

const QUIET_SESSIONS: readonly SessionThumbnailItem[] = [
  {
    id: 'q-1',
    title: '权限按模式过滤',
    kind: 'delegation',
    originBotId: 'bot-lead',
    originBotName: '主控',
    originBotAvatar: 'preset:lead',
    lastMessagePreview: '做完了，改动已经合并。',
    state: 'quiet',
    updatedAt: daysAgo(1, 2),
  },
  {
    id: 'q-2',
    title: '写事务拆小',
    kind: 'delegation',
    originBotId: 'bot-acceptance',
    originBotName: '验收',
    originBotAvatar: 'preset:acceptance',
    lastMessagePreview: '做完了，改动已经合并。',
    state: 'quiet',
    updatedAt: daysAgo(1, 4),
  },
  {
    id: 'q-3',
    title: '事件补发',
    kind: 'delegation',
    originBotId: 'bot-reviewer',
    originBotName: '审查',
    originBotAvatar: 'preset:backend-reviewer',
    lastMessagePreview: '做完了，改动已经合并。',
    state: 'quiet',
    updatedAt: daysAgo(1, 7),
  },
  {
    id: 'q-4',
    title: '配对链接过期',
    kind: 'delegation',
    originBotId: 'bot-frontend',
    originBotName: '前端',
    originBotAvatar: 'preset:frontend',
    lastMessagePreview: '做完了，改动已经合并。',
    state: 'quiet',
    updatedAt: daysAgo(2, 1),
  },
  {
    id: 'q-5',
    title: '节点重连退避',
    kind: 'delegation',
    originBotId: 'bot-designer',
    originBotName: '设计',
    originBotAvatar: 'preset:designer',
    lastMessagePreview: '做完了，改动已经合并。',
    state: 'quiet',
    updatedAt: daysAgo(2, 3),
  },
  {
    id: 'q-6',
    title: '数据库升级脚本',
    kind: 'delegation',
    originBotId: 'bot-lead',
    originBotName: '主控',
    originBotAvatar: 'preset:lead',
    lastMessagePreview: '做完了，改动已经合并。',
    state: 'quiet',
    updatedAt: daysAgo(2, 6),
  },
  {
    id: 'q-7',
    title: '每日依赖巡检汇总',
    kind: 'automation',
    originAutomationName: '每日巡检',
    lastMessagePreview: '本周 Go 依赖无高危漏洞，go.sum 校验一致。',
    state: 'quiet',
    updatedAt: daysAgo(3, 2),
  },
  {
    id: 'q-8',
    title: 'WAL 检点调优记录',
    kind: 'project',
    lastMessagePreview: '已完成 10 万条消息压测，P99 写入保持在 4ms 以内。',
    state: 'quiet',
    updatedAt: daysAgo(4, 1),
  },
  {
    id: 'q-arch-1',
    title: '历史连接器清理归档',
    kind: 'delegation',
    originBotId: 'bot-ops',
    originBotName: '运维',
    originBotAvatar: 'preset:ops',
    lastMessagePreview: '已归档历史连接器核对记录，配置目录已收口。',
    state: 'quiet',
    archived: true,
    updatedAt: daysAgo(9, 2),
  },
  {
    id: 'q-arch-2',
    title: '每周备份演练归档',
    kind: 'automation',
    originAutomationName: '每周备份',
    lastMessagePreview: 'SQLite 冷备恢复演练通过，校验和完全一致。',
    state: 'quiet',
    archived: true,
    updatedAt: daysAgo(12, 4),
  },
];

function createManySessions(count: number): SessionThumbnailItem[] {
  const originPool = [
    { id: 'bot-lead', name: '主控', avatar: 'preset:lead' },
    { id: 'bot-frontend', name: '前端', avatar: 'preset:frontend' },
    { id: 'bot-designer', name: '设计', avatar: 'preset:designer' },
    { id: 'bot-acceptance', name: '验收', avatar: 'preset:acceptance' },
  ] as const;

  const generated: SessionThumbnailItem[] = [
    ...CORE_ACTIVE_SESSIONS,
    ...QUIET_SESSIONS,
  ];
  for (let i = 1; i <= count; i += 1) {
    const isAutomation = i % 7 === 0;
    const isArchived = i % 15 === 0;
    const sender = originPool[i % originPool.length];
    generated.push({
      id: `q-gen-${i}`,
      title: isAutomation
        ? `自动化巡检报告 #${i}`
        : `后端接口迭代记录 ${i}：SQLite 事务与 SSE 稳定性优化`,
      kind: isAutomation ? 'automation' : 'delegation',
      originBotId: isAutomation ? null : sender?.id,
      originBotName: isAutomation ? null : sender?.name,
      originBotAvatar: isAutomation ? null : sender?.avatar,
      originAutomationName: isAutomation
        ? i % 14 === 0
          ? '每日巡检'
          : '每周备份'
        : null,
      lastMessagePreview: `已完成第 ${i} 项回归验证，所有并发竞态与边界单测通过。`,
      state: 'quiet',
      archived: isArchived,
      updatedAt: daysAgo(2 + Math.floor(i / 4), (i % 4) * 3),
    });
  }
  return generated;
}

const SAMPLE_ITEMS: readonly BotOverviewWorkItem[] = [
  {
    id: 'item-onebot',
    title: 'OneBot 连接器拆分',
    status: 'needs_you',
    sessionId: 's-onebot',
    sessionTitle: 'OneBot 连接器拆分',
    pendingQuestionTitle: 'OneBot 默认用哪种连接？',
    updatedAt: minutesAgo(4),
  },
  {
    id: 'item-reconnect',
    title: '断线重连 50 次并发压测',
    status: 'in_progress',
    sessionId: 's-reconnect',
    sessionTitle: '断线重连测试',
    updatedAt: minutesAgo(16),
  },
  {
    id: 'item-ci-gate',
    title: '等待上游 OpenAPI 契约冻结',
    status: 'waiting',
    sessionId: 's-token-scope',
    sessionTitle: '授权接口按 Bot 取数',
    updatedAt: minutesAgo(55),
  },
  {
    id: 'item-tx',
    title: '写事务拆小',
    status: 'done',
    sessionId: 'q-2',
    sessionTitle: '写事务拆小',
    updatedAt: daysAgo(1, 2),
  },
  {
    id: 'item-perm',
    title: '权限按模式过滤',
    status: 'done',
    sessionId: 'q-1',
    sessionTitle: '权限按模式过滤',
    updatedAt: daysAgo(1, 5),
  },
];

const SAMPLE_ABOUT: BotOverviewAboutData = {
  runtime: {
    modelLabel: 'GPT-5.5 Codex',
    harnessLabel: 'Codex',
    reasoningEffortLabel: '高',
    permissionModeLabel: '改文件，命令先问',
    computerLabel: '本机',
    projectDirs: [
      { id: 'proj-ello', name: 'ello', path: '/Users/dev/Code/ello' },
      { id: 'proj-docs', name: 'ello-docs', path: '/Users/dev/Code/ello-docs' },
    ],
    connectors: [
      { id: 'conn-gh', name: 'GitHub', connected: true },
      { id: 'conn-feishu', name: '飞书', connected: true },
    ],
    skills: [
      { id: 'sk-go', name: 'ello-go-craft' },
      { id: 'sk-tdd', name: 'test-driven-development' },
      { id: 'sk-debug', name: 'systematic-debugging' },
      { id: 'sk-verify', name: 'verification-before-completion' },
    ],
    whoCanAskLabel: '我和其他 Bot',
  },
  personalityAndMemory: {
    soulSummary: 'Go 控制面与存储专家',
    memoryIndexSummary:
      '数据库写入严格单连接串行化（_txlock=immediate）；事务内严禁网络请求；所有接口契约以 top-level idl/ 为唯一真相源。',
    lastTidyAt: daysAgo(1, 1),
    memoryTopics: [
      {
        name: 'sqlite-write-discipline',
        type: 'project',
        description: 'SQLite 单写连接与短事务原则，禁止事务内发外部请求',
        maintenance: 'manual',
      },
      {
        name: 'idl-zero-drift-pipeline',
        type: 'reference',
        description:
          '修改 Protobuf 后同步生成 OpenAPI、TS schema 与 CLI 客户端',
        maintenance: 'auto',
      },
      {
        name: 'owner-review-preferences',
        type: 'feedback',
        description: '提 PR 前附真实编译运行输出与精确 PID 清理证明',
        maintenance: 'auto',
      },
    ],
  },
  controls: {
    paused: false,
    notificationsMuted: false,
  },
};

function InteractiveBotOverview(props: BotOverviewPageProps) {
  const baseAbout = props.about ?? SAMPLE_ABOUT;
  const [paused, setPaused] = useState(
    props.bot.paused ?? baseAbout.controls.paused,
  );
  const [muted, setMuted] = useState(baseAbout.controls.notificationsMuted);
  const [tidying, setTidying] = useState(
    Boolean(baseAbout.personalityAndMemory.tidyingMemory),
  );

  return (
    <BotOverviewPage
      {...props}
      bot={{ ...props.bot, paused }}
      about={{
        ...baseAbout,
        personalityAndMemory: {
          ...baseAbout.personalityAndMemory,
          tidyingMemory: tidying,
        },
        controls: {
          paused,
          notificationsMuted: muted,
        },
      }}
      onTogglePaused={(nextPaused) => {
        setPaused(nextPaused);
        props.onTogglePaused?.(nextPaused);
      }}
      onToggleNotificationsMuted={(nextMuted) => {
        setMuted(nextMuted);
        props.onToggleNotificationsMuted?.(nextMuted);
      }}
      onTriggerMemoryTidy={() => {
        setTidying((prev) => !prev);
        props.onTriggerMemoryTidy?.();
      }}
    />
  );
}

const meta = {
  title: 'Sessions/BotOverview',
  component: BotOverviewPage,
  args: {
    bot: BACKEND_BOT,
    sessions: [...CORE_ACTIVE_SESSIONS, ...QUIET_SESSIONS],
    items: SAMPLE_ITEMS,
    about: SAMPLE_ABOUT,
    defaultTab: 'chats',
    now: FIXED_NOW,
    onTabChange: fn(),
    onOpenSession: fn(),
    onOpenBeside: fn(),
    onLoadMoreQuiet: fn(),
    onOpenItem: fn(),
    onOpenRuntimeSection: fn(),
    onOpenSoul: fn(),
    onOpenMemoryIndex: fn(),
    onOpenMemoryTopic: fn(),
    onTriggerMemoryTidy: fn(),
    onTogglePaused: fn(),
    onToggleNotificationsMuted: fn(),
    onRetry: fn(),
  },
  parameters: {
    layout: 'fullscreen',
  },
  decorators: [
    (Story, context) => {
      const avatar = context.args.bot.avatar ?? 'preset:backend';
      return (
        <div
          data-bot-floor=""
          style={botFloorStyle(avatar)}
          className="min-h-screen bg-floor"
        >
          {Story()}
        </div>
      );
    },
  ],
} satisfies Meta<typeof BotOverviewPage>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认「会话」切页：固定主对话 + 3 张活跃缩略图 + 搜索/归档/来源筛选 + 6 条安静会话与「更早的 N 个」。 */
export const ChatsTabDefault: Story = {
  render: (args) => <InteractiveBotOverview {...args} />,
};

/** 「任务」切页：按 等你处理 / 进行中 / 等待中 / 已完成 四组展示，点击行仅打开一叠不直接改状态。 */
export const ItemsTabGrouped: Story = {
  args: {
    defaultTab: 'items',
  },
  render: (args) => <InteractiveBotOverview {...args} />,
};

/** 「资料」切页：双栏展示真实 Ello Bot 运行配置、SOUL/MEMORY 记忆与真实启停/通知开关。 */
export const AboutTabRealAttributes: Story = {
  args: {
    defaultTab: 'about',
  },
  render: (args) => <InteractiveBotOverview {...args} />,
};

/** 100+ 会话分页与搜索/归档/来源筛选下拉交互压力场景（首屏仅渲染 6 条安静会话 + 精确「更早的 N 个」）。 */
export const HundredPlusSessionsPagination: Story = {
  args: {
    bot: {
      id: 'bot-frontend',
      name: '前端',
      role: 'React 19 / Electron 40 桌面交互与视觉体系',
      avatar: 'preset:frontend',
      paused: false,
    },
    sessions: createManySessions(112),
    defaultTab: 'chats',
  },
  render: (args) => <InteractiveBotOverview {...args} />,
};

/** 空态：全新创建的 Bot（0 会话、0 任务、0 单篇记忆）。 */
export const EmptyBot: Story = {
  args: {
    bot: {
      id: 'bot-new',
      name: '调研',
      role: '架构调研与竞品拆解',
      avatar: 'preset:researcher',
      paused: false,
    },
    sessions: [],
    items: [],
    about: {
      ...SAMPLE_ABOUT,
      runtime: {
        ...SAMPLE_ABOUT.runtime,
        projectDirs: [],
        connectors: [],
        skills: [],
      },
      personalityAndMemory: {
        soulSummary: null,
        memoryIndexSummary: null,
        memoryTopics: [],
      },
    },
    defaultTab: 'chats',
  },
  render: (args) => <InteractiveBotOverview {...args} />,
};

/** 加载骨架态。 */
export const LoadingSkeleton: Story = {
  args: {
    loadState: 'loading',
  },
};

/** 断线/错误恢复态。 */
export const DisconnectedErrorState: Story = {
  args: {
    loadState: 'error',
    errorMessage:
      '无法连接本地控制面（127.0.0.1:18421），请确认 ello-server 已运行后重试。',
  },
};

/** 已暂停 Bot 态（中性提示条 + 一键恢复启用，零大面积琥珀铺底）。 */
export const PausedBotState: Story = {
  args: {
    bot: {
      ...BACKEND_BOT,
      avatar: 'preset:designer',
      name: '设计',
      role: '界面原型、视觉基线与无障碍审查',
      paused: true,
    },
    about: {
      ...SAMPLE_ABOUT,
      controls: {
        paused: true,
        notificationsMuted: true,
      },
    },
  },
  render: (args) => <InteractiveBotOverview {...args} />,
};
