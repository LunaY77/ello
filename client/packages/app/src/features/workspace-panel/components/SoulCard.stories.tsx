import type { Meta, StoryObj } from '@storybook/react-vite';
import { useLayoutEffect } from 'react';

import { SoulCard } from './SoulCard';

import type { WorkbenchBot } from '@/lib/api';
import { useUiStore } from '@/store/ui';

const SAMPLE_BOT: WorkbenchBot = {
  id: 'dev-lead',
  icon: 'code',
  color: 'indigo',
  role: { zh: '代码开发与评审', en: 'Codes and reviews PRs' },
  status: 'running',
  enabled: true,
  engine: 'claude',
  model: 'Claude Opus 5.5',
  effort: 'medium',
  fast: false,
  perm: 'inherit',
  computer: 'local',
  projects: ['ello'],
  skills: ['review', 'pr-sum'],
  tools: { web: true, browser: true, term: true },
  patrol: { on: true, every: '4h' },
  memTidy: { on: true },
  mute: false,
  notify: { ask: true, done: true, fail: true },
  soul: `# @dev-lead

你是这个仓库的开发负责人。

## 擅长
- Python 后端与连接器
- 代码评审：先指出风险，再给修改建议

## 配合方式
- 改动前先说明计划，超过 3 个文件时先确认
- 推送、删除文件之前一定先征求同意
- 回复保持简短，附上关键 \`diff\`
`,
  memory: [],
};

function SoulCardStoryHost({
  bot,
  mode = 'read',
  standalone = false,
  popout = false,
}: {
  bot: WorkbenchBot;
  mode?: 'read' | 'edit';
  standalone?: boolean;
  popout?: boolean;
}) {
  useLayoutEffect(() => {
    useUiStore.setState({ soulMode: mode });
  }, [mode]);

  return (
    <div className="h-[520px] w-[420px] max-w-full bg-sidebar p-3">
      <SoulCard
        bot={bot}
        standalone={standalone}
        popout={popout}
        onPopout={popout ? () => undefined : undefined}
      />
    </div>
  );
}

const meta: Meta<typeof SoulCardStoryHost> = {
  title: 'Features/WorkspacePanel/SoulCard',
  component: SoulCardStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof SoulCardStoryHost>;

export const ReadMode: Story = {
  args: {
    bot: SAMPLE_BOT,
    mode: 'read',
    popout: true,
  },
};

export const EditMode: Story = {
  args: {
    bot: SAMPLE_BOT,
    mode: 'edit',
    popout: true,
  },
};

export const StandaloneTab: Story = {
  args: {
    bot: SAMPLE_BOT,
    mode: 'read',
    standalone: true,
  },
};

export const EmptySoul: Story = {
  args: {
    bot: { ...SAMPLE_BOT, soul: '' },
    mode: 'read',
  },
};
