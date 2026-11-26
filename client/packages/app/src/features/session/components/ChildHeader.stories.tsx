import type { Meta, StoryObj } from '@storybook/react-vite';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';

import { ChildHeader } from './ChildHeader';

import { queryKeys } from '@/features/connection';
import type { Agent, Session } from '@/lib/api';
import { sessionOf } from '@/testing/record-builder';

const parentSession = sessionOf({
  id: 's-parent',
  title: '整理 inbox 里的 PDF',
});

const defaultAgent: Agent = {
  name: 'coder',
  description: '负责代码修改、脚本编写与单元测试的分派执行者。',
  harness: 'claude-code',
  boundary: 'workspace',
  grants: [],
  model: null,
  resolved_model: null,
  tools: null,
  delegable: true,
  origin: 'builtin',
  path: 'builtin://coder',
};

function ChildSeed({
  parent = parentSession,
  agent = defaultAgent,
  children,
}: {
  parent?: Session;
  agent?: Agent;
  children: ReactNode;
}) {
  const [qc] = useState(() => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    client.setQueryData(queryKeys.session(parent.id), parent);
    client.setQueryData(queryKeys.agents(), { items: [agent] });
    return client;
  });

  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

const meta = {
  title: 'Session/ChildHeader',
  component: ChildHeader,
  parameters: { layout: 'fullscreen' },
  args: {
    session: sessionOf({
      id: 's-child',
      parent_id: 's-parent',
      title: '归档 2026 年 11 月财务发票',
      agent: 'coder',
      harness: 'claude-code',
      last_run_status: 'completed',
    }),
    startedAt: '2026-11-23T08:00:00.000Z',
    endedAt: '2026-11-23T08:00:45.000Z',
  },
  decorators: [
    (Story) => (
      <ChildSeed>
        <div className="w-[760px] border border-border">{Story()}</div>
      </ChildSeed>
    ),
  ],
} satisfies Meta<typeof ChildHeader>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：已完成的分派任务，显示父会话面包屑、Agent 标签与用时。 */
export const Default: Story = {};

/** 空/未开始态：子会话尚无运行记录，显示等待开始。 */
export const Empty: Story = {
  args: {
    session: sessionOf({
      id: 's-child-empty',
      parent_id: 's-parent',
      title: null,
      agent: 'coder',
      harness: 'native',
      last_run_status: null,
    }),
    startedAt: null,
    endedAt: null,
  },
};

/** 运行态：正在执行，显示呼吸点、已运行计时与“停止”按钮。 */
export const Loading: Story = {
  args: {
    session: sessionOf({
      id: 's-child-running',
      parent_id: 's-parent',
      title: '批量重命名并生成索引',
      agent: 'coder',
      harness: 'claude-code',
      running_run_id: 'c'.repeat(32),
      last_run_status: 'running',
    }),
    startedAt: '2026-11-23T08:00:00.000Z',
    endedAt: null,
  },
};

/** 异常态：分派任务执行失败，显示失败状态点与耗时。 */
export const Error: Story = {
  args: {
    session: sessionOf({
      id: 's-child-failed',
      parent_id: 's-parent',
      title: '拉取远端构建日志',
      agent: 'coder',
      harness: 'claude-code',
      last_run_status: 'failed',
    }),
    startedAt: '2026-11-23T08:00:00.000Z',
    endedAt: '2026-11-23T08:01:12.000Z',
  },
};

/** 溢出与窄屏边界：超长父标题、超长子任务标题与窄容器截断。 */
export const Overflow: Story = {
  args: {
    session: sessionOf({
      id: 's-child-overflow',
      parent_id: 's-parent-long',
      title:
        '超长子任务标题：遍历所有历史归档目录并校验每一份 PDF 文件的摘要与命名规范',
      agent: 'long-specialist-agent',
      harness: 'claude-code',
      running_run_id: 'd'.repeat(32),
      last_run_status: 'running',
    }),
    startedAt: '2026-11-23T08:00:00.000Z',
    endedAt: null,
  },
  decorators: [
    (Story) => (
      <ChildSeed
        parent={sessionOf({
          id: 's-parent-long',
          title: '超长父会话标题：整理全年研发周报与归档全部季度附件资料',
        })}
        agent={{
          ...defaultAgent,
          name: 'long-specialist-agent',
          boundary: 'full',
        }}
      >
        <div className="w-[420px] border border-border">{Story()}</div>
      </ChildSeed>
    ),
  ],
};
