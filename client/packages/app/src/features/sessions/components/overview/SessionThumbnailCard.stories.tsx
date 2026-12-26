import type { Meta, StoryObj } from '@storybook/react-vite';
import type { CSSProperties } from 'react';
import { fn } from 'storybook/test';

import type {
  SessionThumbnailItem,
  SessionThumbnailSize,
} from './bot-overview-types';
import { SessionThumbnailCard } from './SessionThumbnailCard';

import { getAvatarHueSync } from '@/components/bot-avatar';

const NOW_ISO = '2026-12-22T12:00:00.000Z';

function botFloorStyle(avatar: string): CSSProperties {
  const hue = getAvatarHueSync(avatar);
  return {
    '--bot-hue': String(hue?.hue ?? 260),
    '--bot-chroma': String(hue?.chroma ?? 1),
  } as CSSProperties;
}

const SAMPLE_SESSIONS: Record<
  'asking' | 'running' | 'unread' | 'quiet' | 'empty',
  SessionThumbnailItem
> = {
  asking: {
    id: 'sess-asking',
    title: 'OneBot 连接器拆分',
    kind: 'delegation',
    lastMessagePreview:
      '模块和 24 项单测都通过了，差一个默认连接方式等你拍板。',
    originBotId: 'bot-lead',
    originBotName: '主控',
    originBotAvatar: 'preset:lead',
    modelLabel: 'GPT-5.5 Codex',
    state: 'asking',
    pendingQuestionTitle: 'OneBot 默认用哪种连接？',
    updatedAt: NOW_ISO,
  },
  running: {
    id: 'sess-running',
    title: '断线重连测试',
    kind: 'project',
    lastMessagePreview: '正在执行断线重连 50 次并发竞态回归测试…',
    modelLabel: 'GPT-5.5 Codex',
    state: 'running',
    runningActivityLabel: '运行 go test -race',
    updatedAt: NOW_ISO,
  },
  unread: {
    id: 'sess-unread',
    title: '授权接口按 Bot 取数',
    kind: 'delegation',
    lastMessagePreview:
      '已补齐 scoped token 按 Bot 过滤，授权接口回归测试全部通过。',
    originBotId: 'bot-frontend',
    originBotName: '前端',
    originBotAvatar: 'preset:frontend',
    state: 'unread',
    updatedAt: NOW_ISO,
  },
  quiet: {
    id: 'sess-quiet',
    title: '每日迭代同步',
    kind: 'automation',
    lastMessagePreview:
      '今日 3 个 PR 已通过白盒审查并合并到 dev，剩余 1 条等待明早确认。',
    originAutomationName: '定时 · 日报',
    modelLabel: 'Sonnet 4.5',
    state: 'quiet',
    updatedAt: NOW_ISO,
  },
  empty: {
    id: 'sess-empty',
    title: '主对话',
    kind: 'home',
    lastMessagePreview: '',
    modelLabel: 'Sonnet 4.5',
    state: 'quiet',
    updatedAt: NOW_ISO,
  },
};

const SIZES: readonly {
  readonly size: SessionThumbnailSize;
  readonly label: string;
}[] = [
  { size: 'overview', label: 'overview (184×116)' },
  { size: 'active', label: 'active (220×136)' },
  { size: 'home', label: 'home (292×150)' },
];

const meta = {
  title: 'Sessions/SessionThumbnails',
  component: SessionThumbnailCard,
  args: {
    session: SAMPLE_SESSIONS.asking,
    size: 'active',
    onOpen: fn(),
  },
  parameters: {
    layout: 'fullscreen',
  },
  decorators: [
    (Story) => (
      <div
        data-bot-floor=""
        style={botFloorStyle('preset:backend')}
        className="min-h-[260px] bg-floor p-6 text-foreground"
      >
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof SessionThumbnailCard>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 三档尺寸（overview / active / home）× 5 种状态（asking / running / unread / quiet / empty）全矩阵。 */
export const SizeAndStateMatrix: Story = {
  render: (args) => (
    <div className="flex flex-col gap-6">
      {SIZES.map(({ size, label }) => (
        <section key={size} className="flex flex-col gap-2">
          <h2 className="text-xs font-medium text-muted-foreground">{label}</h2>
          <div className="flex flex-wrap items-end gap-3.5">
            {(['asking', 'running', 'unread', 'quiet', 'empty'] as const).map(
              (stateKey) => {
                const base = SAMPLE_SESSIONS[stateKey];
                const item: SessionThumbnailItem =
                  size === 'home' && stateKey === 'quiet'
                    ? {
                        ...base,
                        id: `${size}-${stateKey}`,
                        kind: 'home',
                        title: '主对话',
                        originAutomationName: null,
                        lastUserPromptPreview: '发布说明以后都用中英双语。',
                        lastMessagePreview:
                          '收到，从 0.9.2 起全部按双语模板生成并自动校验链接。',
                      }
                    : { ...base, id: `${size}-${stateKey}` };
                return (
                  <SessionThumbnailCard
                    key={item.id}
                    session={item}
                    size={size}
                    onOpen={args.onOpen}
                  />
                );
              },
            )}
          </div>
        </section>
      ))}
    </div>
  ),
};

/** 单张 Home 档主对话缩略图（含最近一句用户气泡摘要）。 */
export const HomeVariantWithUserPrompt: Story = {
  args: {
    size: 'home',
    session: {
      id: 'sess-home-prompt',
      title: '主对话',
      kind: 'home',
      lastUserPromptPreview: '数据库升级脚本别忘了配回滚。',
      lastMessagePreview:
        '会带上。每个迁移脚本都会配一份可重复执行的回滚验证，发布前在双端都跑一遍。',
      modelLabel: 'GPT-5.5 Codex',
      state: 'asking',
      pendingQuestionTitle: '设置页发布放 12 月还是 1 月？',
      updatedAt: NOW_ISO,
    },
  },
};

/** 极端超长中英文标题、来源名、问题与模型名截断压力测试。 */
export const LongTextOverflowBilingual: Story = {
  render: (args) => (
    <div className="flex flex-wrap items-end gap-4">
      <SessionThumbnailCard
        size="overview"
        onOpen={args.onOpen}
        session={{
          id: 'overflow-zh-overview',
          title:
            '超长中文会话标题：拆分多连接器抽象层并补齐跨平台断线重连并发竞态回归测试矩阵',
          kind: 'delegation',
          originBotId: 'bot-long-zh',
          originBotName: '@架构统筹与跨端质量治理主控机器人一号',
          originBotAvatar: 'preset:lead',
          modelLabel: 'Claude Sonnet 4.5 Extended',
          lastMessagePreview:
            '已完成全部四个模块的接口迁移与边界回归测试，其中连接器状态机在弱网断连后会在指数退避窗口内重新建立长连接并追平事件序号，不会丢失任何待审批卡片或未读计数。',
          state: 'asking',
          pendingQuestionTitle:
            '生产环境默认启用正向 WebSocket 还是反向重连通道并同步迁移历史连接器配置？',
          updatedAt: NOW_ISO,
        }}
      />
      <SessionThumbnailCard
        size="active"
        onOpen={args.onOpen}
        session={{
          id: 'overflow-en-active',
          title:
            'Cross-platform WebContentsView occlusion & high-DPI snapshot synchronization audit',
          kind: 'delegation',
          originBotId: 'bot-long-en',
          originBotName: 'principal-distributed-systems-frontend-architect',
          originBotAvatar: 'preset:frontend',
          modelLabel: 'gpt-5.5-codex-preview',
          lastMessagePreview:
            'Verified native viewport bounds across 720px, 960px, and 1280px breakpoints with zero z-order bleed over modal decks, overlays, or hover-expanded sidebars.',
          state: 'running',
          runningActivityLabel:
            'Running pnpm --filter @ello/app verify-storybook across 98 suites…',
          updatedAt: NOW_ISO,
        }}
      />
      <SessionThumbnailCard
        size="home"
        onOpen={args.onOpen}
        session={{
          id: 'overflow-automation-home',
          title:
            'Automated Nightly Regression Patrol & Dependency Vulnerability Digest',
          kind: 'automation',
          originAutomationName:
            'Scheduled · Daily Security & Dependency Patrol',
          modelLabel: 'Claude Opus 4.5 High',
          lastUserPromptPreview:
            'Summarize every high-severity advisory and open work items automatically if patches fail.',
          lastMessagePreview:
            'Completed full repository scan across Go server, CLI, and Electron desktop client. Zero critical advisories detected; two minor updates queued for weekly maintenance.',
          state: 'unread',
          updatedAt: NOW_ISO,
        }}
      />
    </div>
  ),
};
