import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ForkThreadTab } from './ForkThreadTab';

import type { SideChatThread } from '@/features/session';
import type { PanelTab } from '@/store/workbench';

const baseTab: PanelTab = {
  id: 'fork:story:1',
  kind: 'fork',
  sourceSessionId: 's-acl',
  sourceSeq: 4,
  botId: 'dev-lead',
  title: 'AgentCatalog 权限审查',
  excerpt:
    '问题在 AgentCatalog.resolve()：它直接返回了 Bot 的全部工具，没有按权限模式过滤。',
};

const activeThread: SideChatThread = {
  id: 'fork:story:active',
  sourceSessionId: 's-acl',
  sourceSeq: 4,
  botId: 'dev-lead',
  title: 'AgentCatalog 权限审查',
  excerpt: baseTab.excerpt,
  status: 'awaiting_approval',
  updatedAt: '2026-12-01T08:15:00.000Z',
  turns: [
    {
      id: 'u-1',
      role: 'user',
      text: '这个改动会不会影响外部连接器的默认工具列表？',
      createdAt: '2026-12-01T08:12:00.000Z',
    },
    {
      id: 'a-1',
      role: 'assistant',
      text: '不会影响白名单内的只读工具；未声明的危险命令会按 `accept_edits` 策略转入审批。',
      createdAt: '2026-12-01T08:12:10.000Z',
    },
    {
      id: 'u-2',
      role: 'user',
      text: '帮我跑一下 pytest 验证一下权限边界',
      createdAt: '2026-12-01T08:14:00.000Z',
    },
    {
      id: 'a-2',
      role: 'assistant',
      text: '',
      createdAt: '2026-12-01T08:14:02.000Z',
      approval: {
        id: 'apr-story-1',
        tool: 'bash',
        command: 'pytest tests/test_agents.py -q',
        summary: '运行权限单元测试',
        status: 'pending',
      },
    },
  ],
};

const meta = {
  title: 'WorkspacePanel/ForkThreadTab',
  component: ForkThreadTab,
  args: {
    tab: { ...baseTab, id: 'fork:story:active' },
    fallbackBotId: 'dev-lead',
    initialThread: activeThread,
    chunkDelayMs: 0,
    onAddToChat: fn(),
    onPromote: fn(),
  },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => (
      <div className="h-[580px] w-[420px] border border-border">{Story()}</div>
    ),
  ],
} satisfies Meta<typeof ForkThreadTab>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：含旁路问答轮次、待确认工具审批卡与右上角 Add to chat / Promote 双出口。 */
export const Default: Story = {};

/** 空态：刚开启的旁路分支，展示锚定摘录与引导说明。 */
export const Empty: Story = {
  args: {
    tab: { ...baseTab, id: 'fork:story:empty' },
    initialThread: {
      ...activeThread,
      id: 'fork:story:empty',
      status: 'active',
      turns: [],
    },
  },
};

/** 流式态：正在逐段输出旁路回复，底部发送键切换为停止键。 */
export const Loading: Story = {
  args: {
    tab: { ...baseTab, id: 'fork:story:streaming' },
    initialThread: {
      ...activeThread,
      id: 'fork:story:streaming',
      status: 'streaming',
      turns: [
        {
          id: 'u-s1',
          role: 'user',
          text: '为什么要用 BEGIN IMMEDIATE 而不是默认 DEFERRED？',
          createdAt: '2026-12-01T08:16:00.000Z',
        },
        {
          id: 'a-s1',
          role: 'assistant',
          text: '因为默认 `DEFERRED` 在读升级为写时会绕过 `busy_timeout` 直接抛出 `SQLITE_BUSY`…',
          createdAt: '2026-12-01T08:16:02.000Z',
          streaming: true,
        },
      ],
    },
  },
};

/** 错误态：旁路流断线失败，保留已有消息并提供一键重试。 */
export const ErrorState: Story = {
  args: {
    tab: { ...baseTab, id: 'fork:story:error' },
    initialThread: {
      ...activeThread,
      id: 'fork:story:error',
      status: 'error',
      errorMessage:
        '旁路 SSE 连接超时（504 Gateway Timeout），原对话未受影响。',
      turns: activeThread.turns.slice(0, 2),
    },
  },
};

/** 溢出与已回并态：超长标题、多轮对话在窄面板（320px）下滚动且回并状态清晰。 */
export const Overflow: Story = {
  args: {
    tab: {
      ...baseTab,
      id: 'fork:story:overflow',
      title:
        '超长分支标题测试_verify_dual_exits_and_kv_cache_preserving_merge_without_header_clipping',
    },
    initialThread: {
      ...activeThread,
      id: 'fork:story:overflow',
      title:
        '超长分支标题测试_verify_dual_exits_and_kv_cache_preserving_merge_without_header_clipping',
      status: 'merged',
      mergedAt: '2026-12-01T08:22:00.000Z',
      turns: Array.from({ length: 6 }, (_, idx) => ({
        id: `ov-${idx}`,
        role: idx % 2 === 0 ? ('user' as const) : ('assistant' as const),
        text:
          idx % 2 === 0
            ? `第 ${idx + 1} 条追问：确认 long_identifier_without_spaces_${idx}_compatibility 是否兼容？`
            : `第 ${idx + 1} 条回复：已核对协议，保留主线程前缀缓存并记录完整溯源 ID。`,
        createdAt: '2026-12-01T08:20:00.000Z',
      })),
    },
  },
  decorators: [
    (Story) => (
      <div className="h-[580px] w-[320px] border border-border">{Story()}</div>
    ),
  ],
};
