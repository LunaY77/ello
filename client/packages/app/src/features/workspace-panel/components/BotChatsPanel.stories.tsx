import type { Meta, StoryObj } from '@storybook/react-vite';
import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';

import { storyShell } from '../../../../.storybook/preview';

import { BotChatsPanel, type BotChatsPanelProps } from './BotChatsPanel';

import { getWorkbenchActions, resetWorkbenchState } from '@/store/workbench';
import type { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';

const NOW = Date.parse('2026-12-19T10:00:00.000Z');
const ago = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();

function seedMultiLevelTree(backend: FakeBackend): void {
  const existingIds = new Set(backend.allSessions().map((s) => s.id));
  const ensure = (
    spec: Parameters<FakeBackend['addSession']>[0] & { id: string },
  ) => {
    if (!existingIds.has(spec.id)) {
      backend.addSession(spec);
      existingIds.add(spec.id);
    }
  };

  ensure({
    id: 'story-home-dev',
    bot_id: SEED_BOT_IDS.devLead,
    session_kind: 'home',
    title: '',
    last_suggestion: '已完成五轮增量快验与热环境保活',
    updated_at: ago(0),
  });
  ensure({
    id: 'story-root-1',
    bot_id: SEED_BOT_IDS.devLead,
    title: '新对话',
    last_suggestion: '这是 reviewer 对自我介绍提问的回复，上一轮已同步完成',
    updated_at: ago(0),
  });
  ensure({
    id: 'story-d1-swarm',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-root-1',
    title: 'Swarm AGY Dogfood',
    last_suggestion: '已完成 3 项基准核验并同步日志',
    active_run: {
      id: '1'.repeat(32),
      status: 'running',
      started_at: ago(17),
    },
    updated_at: ago(17),
  });
  ensure({
    id: 'story-d2-retrieval',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-d1-swarm',
    title: '检索策略对比与排序实验',
    last_suggestion: 'Recall@10 稳定提升至 94.2%',
    updated_at: ago(12),
  });
  ensure({
    id: 'story-d3-regression',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-d2-retrieval',
    title: '回归用例集 A 差异排查',
    last_suggestion: '定位到 2 处边界超时待确认',
    active_run: {
      id: '2'.repeat(32),
      status: 'waiting_for_user',
      started_at: ago(6),
    },
    updated_at: ago(6),
  });
  ensure({
    id: 'story-d4-long',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-d3-regression',
    title: '超长深层嵌套验证：最小宽度下单行可读零裁切',
    last_suggestion: '全部断言已绿',
    updated_at: ago(2),
  });
  ensure({
    id: 'story-d4-patch',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-d3-regression',
    title: '补丁二次回归验证',
    last_suggestion: '等待主分支合入',
    updated_at: ago(1),
  });
  ensure({
    id: 'story-d1-mobile',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-root-1',
    title: '移动端暗黑对比度巡检',
    last_suggestion: '4 张真机截图均达到 AA 标准',
    updated_at: ago(28),
  });
  ensure({
    id: 'story-root-2',
    bot_id: SEED_BOT_IDS.devLead,
    title: 'R4 审批链路架构复盘',
    last_suggestion: '已收口为统一单行入口与右栏详情',
    unread_count: 1,
    updated_at: ago(120),
  });
  ensure({
    id: 'story-root-2-child',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'story-root-2',
    title: 'InboxDecisionDetail 交互收口',
    last_suggestion: '待复审',
    updated_at: ago(125),
  });
  ensure({
    id: 'story-root-3',
    bot_id: SEED_BOT_IDS.devLead,
    title: '发布前 Checklist 核对',
    last_suggestion: 'ARM64 DMG 签名与公证脚本已就绪',
    updated_at: ago(1440),
  });
}

interface SeededBotChatsStoryProps extends BotChatsPanelProps {
  paneWidthClass?: string;
}

function SeededBotChatsStory({
  paneWidthClass = 'w-[360px]',
  ...panelProps
}: SeededBotChatsStoryProps) {
  const queryClient = useQueryClient();
  const [ready, setReady] = useState(false);

  useEffect(() => {
    resetWorkbenchState();
    seedMultiLevelTree(storyShell.backend);
    getWorkbenchActions().openSessionTab({
      botId: panelProps.botId,
      sessionId: 'story-root-1',
      title: '新对话',
    });
    void queryClient.invalidateQueries();
    setReady(true);
  }, [panelProps.botId, queryClient]);

  return (
    <div
      className={`h-[640px] ${paneWidthClass} overflow-hidden rounded-[10px] border border-border bg-card`}
    >
      {ready ? <BotChatsPanel {...panelProps} /> : null}
    </div>
  );
}

const meta = {
  title: 'Features/WorkspacePanel/BotChatsPanel',
  component: SeededBotChatsStory,
  parameters: { layout: 'centered' },
  args: {
    botId: SEED_BOT_IDS.devLead,
    botName: 'developer',
    homeSessionId: 'story-home-dev',
    defaultExpandedIds: [
      'story-root-1',
      'story-d1-swarm',
      'story-d2-retrieval',
      'story-d3-regression',
    ],
  },
} satisfies Meta<typeof SeededBotChatsStory>;

export default meta;
type Story = StoryObj<typeof meta>;

export const MultiLevelTreeStandard360: Story = {
  args: {
    paneWidthClass: 'w-[360px]',
  },
};

export const MultiLevelTreeNarrow320: Story = {
  args: {
    paneWidthClass: 'w-[320px]',
  },
};
