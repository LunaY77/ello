import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';
import { fn } from 'storybook/test';

import { Composer } from './Composer';

import { draftKey, getUiState } from '@/store/ui';

const meta = {
  title: 'Session/Composer',
  component: Composer,
  args: {
    sessionId: 's-demo',
    history: ['把 notes.md 里本周的待办整理成清单'],
    onSubmit: fn(),
    onStop: fn(),
  },
  decorators: [(Story) => <div className="w-[720px] pt-8">{Story()}</div>],
} satisfies Meta<typeof Composer>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Idle: Story = {};

/** 任务执行中：输入框照常可用，右侧切换为停止按钮。 */
export const Running: Story = { args: { running: true } };

/** 新会话的第一句还没有结果：发送按钮不可用。 */
export const Busy: Story = { args: { sessionId: null, busy: true } };

/** 带顶部引用芯片：展示文件引用与链接芯片。 */
export const WithChips: Story = {
  args: { sessionId: 's-chips' },
  decorators: [
    (Story) => {
      useEffect(() => {
        const key = draftKey('s-chips');
        getUiState().addComposerChip(key, {
          id: 'file:init',
          type: 'file',
          label: '@__init__.py#L14-20',
        });
        getUiState().addComposerChip(key, {
          id: 'link:docs',
          type: 'link',
          label: 'docs.anthropic.com/agents',
        });
        return () => {
          getUiState().clearComposerChips(key);
        };
      }, []);
      return Story();
    },
  ],
};
