import type { Meta, StoryObj } from '@storybook/react-vite';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useEffect, useState, type ReactNode } from 'react';
import { fn } from 'storybook/test';

import { SessionTree } from './SessionTree';

import { queryKeys } from '@/features/connection';
import type { Session } from '@/lib/api';
import { useUiStore } from '@/store/ui';
import { sessionOf } from '@/testing/record-builder';

const now = Date.parse('2026-11-23T08:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(now - minutes * 60_000).toISOString();

function TreeSeed({
  parent,
  childrenSessions,
  listState,
  expanded = true,
  children,
}: {
  parent: Session;
  childrenSessions: Session[];
  listState?: {
    status?: 'loading' | 'ready' | 'error';
    error?: { code: string | null; text: string; detail: string | null } | null;
    nextCursor?: string | null;
  };
  expanded?: boolean;
  children: ReactNode;
}) {
  const [qc] = useState(() => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    if (listState?.status === undefined || listState.status === 'ready') {
      client.setQueryData(queryKeys.sessions({ parent: parent.id }), {
        pages: [{ items: childrenSessions, next_cursor: null }],
        pageParams: [null],
      });
    }
    return client;
  });

  useEffect(() => {
    useUiStore
      .getState()
      .setExpanded(`sidebar/children:${parent.id}`, expanded);
  }, [parent.id, expanded]);

  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

const baseParent = sessionOf({
  id: 'st-parent',
  title: '整理 inbox 里的 PDF',
  child_count: 2,
  updated_at: minutesAgo(5),
});

const defaultChildren: Session[] = [
  sessionOf({
    id: 'st-child-1',
    parent_id: 'st-parent',
    title: '提取发票金额与日期',
    agent: 'coder',
    harness: 'claude-code',
    last_run_status: 'completed',
    updated_at: minutesAgo(4),
  }),
  sessionOf({
    id: 'st-child-2',
    parent_id: 'st-parent',
    title: '生成月度汇总表格',
    agent: 'reviewer',
    harness: 'native',
    last_run_status: 'completed',
    updated_at: minutesAgo(2),
  }),
];

const meta = {
  title: 'Sessions/SessionTree',
  component: SessionTree,
  args: {
    session: baseParent,
    current: 'st-child-1',
    now,
    onRename: fn(() => Promise.resolve()),
  },
  decorators: [
    (Story) => (
      <div className="w-[280px] rounded-md border border-border bg-sidebar py-2">
        {Story()}
      </div>
    ),
  ],
} satisfies Meta<typeof SessionTree>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：父会话展开并列出已委派的子任务。 */
export const Default: Story = {
  render: (args) => (
    <TreeSeed parent={baseParent} childrenSessions={defaultChildren}>
      <SessionTree {...args} />
    </TreeSeed>
  ),
};

/** 空/无子会话态：`child_count` 为 0 时直接渲染普通会话行。 */
export const Empty: Story = {
  args: {
    session: sessionOf({
      id: 'st-leaf',
      title: '没有委派任务的普通会话',
      child_count: 0,
      updated_at: minutesAgo(10),
    }),
    current: null,
  },
};

/** 加载/运行态：子任务正在读取或有子任务正在运行中。 */
export const Loading: Story = {
  render: (args) => {
    const runningParent = sessionOf({
      id: 'st-parent-loading',
      title: '并行分析仓库依赖',
      child_count: 2,
      updated_at: minutesAgo(1),
    });
    return (
      <TreeSeed
        parent={runningParent}
        childrenSessions={[]}
        listState={{ status: 'loading' }}
      >
        <SessionTree {...args} session={runningParent} current={null} />
      </TreeSeed>
    );
  },
};

/** 异常态：读取委派任务列表失败，显示错误提示与重试按钮。 */
export const Error: Story = {
  render: (args) => {
    const failedParent = sessionOf({
      id: 'st-parent-error',
      title: '拉取子任务列表失败的会话',
      child_count: 3,
      updated_at: minutesAgo(8),
    });
    return (
      <TreeSeed
        parent={failedParent}
        childrenSessions={[]}
        listState={{
          status: 'error',
          error: { text: '网络错误', code: null, detail: null },
        }}
      >
        <SessionTree {...args} session={failedParent} current={null} />
      </TreeSeed>
    );
  },
};

/** 溢出与窄屏边界：超长标题、多个子任务与“更多”分页入口。 */
export const Overflow: Story = {
  decorators: [
    (Story) => (
      <div className="w-[230px] rounded-md border border-border bg-sidebar py-2">
        {Story()}
      </div>
    ),
  ],
  render: (args) => {
    const overflowParent = sessionOf({
      id: 'st-parent-overflow',
      title: '超长父会话标题：自动化重构前端模块并补充完整状态矩阵测试',
      child_count: 6,
      updated_at: minutesAgo(1),
    });
    const manyChildren = Array.from({ length: 4 }, (_, index) =>
      sessionOf({
        id: `st-ov-${index + 1}`,
        parent_id: 'st-parent-overflow',
        title: `子任务 ${index + 1}：超长委派任务摘要说明文字截断测试`,
        agent: 'coder',
        harness: 'claude-code',
        running_run_id: index === 0 ? 'f'.repeat(32) : null,
        last_run_status: index === 0 ? 'running' : 'completed',
        updated_at: minutesAgo(index + 1),
      }),
    );
    return (
      <TreeSeed
        parent={overflowParent}
        childrenSessions={manyChildren}
        listState={{ nextCursor: 'cursor-next-page' }}
      >
        <SessionTree {...args} session={overflowParent} current="st-ov-1" />
      </TreeSeed>
    );
  },
};
