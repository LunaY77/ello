import type { Meta, StoryObj } from '@storybook/react-vite';
import { userEvent, within } from 'storybook/test';

import { MemoryDataRouter, MemoryStoryBoundary } from './MemoryStoryBoundary';
import { NewTopic } from './NewTopic';

const meta = {
  title: 'Memory/NewTopic',
  component: NewTopic,
  decorators: [
    (Story) => (
      <MemoryDataRouter>
        <MemoryStoryBoundary>
          <div className="mx-auto w-full max-w-[calc(720rem/14)] py-4">
            <Story />
          </div>
        </MemoryStoryBoundary>
      </MemoryDataRouter>
    ),
  ],
} satisfies Meta<typeof NewTopic>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.type(canvas.getByLabelText('名字'), 'commit-prefix');
    await userEvent.type(
      canvas.getByLabelText('描述'),
      '提交信息用中文，不加署名行。',
    );
    await userEvent.type(
      canvas.getByLabelText('正文'),
      '- 使用简洁中文描述本次改动。',
    );
  },
};

export const Empty: Story = {};

/** 表单填写中但尚未满足全部必填项时的中间状态。 */
export const Loading: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.type(canvas.getByLabelText('名字'), 'deploy-checklist');
    await userEvent.type(canvas.getByLabelText('描述'), '发布前核对清单');
  },
};

export const Error: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.type(canvas.getByLabelText('名字'), 'Invalid_Topic!');
    await userEvent.click(canvas.getByRole('button', { name: '创建' }));
  },
};

export const Overflow: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.type(
      canvas.getByLabelText('名字'),
      'very-long-topic-identifier-for-testing-input-overflow-handling',
    );
    await userEvent.type(
      canvas.getByLabelText('描述'),
      '这是一段非常长的记忆描述文本，用来测试字符计数器与输入框在接近或超过字数限制时的视觉表现和换行效果，确保不会破坏布局。',
    );
    await userEvent.type(
      canvas.getByLabelText('正文'),
      Array.from(
        { length: 12 },
        (_, i) => `- 第 ${i + 1} 条正文内容：测试多行输入与滚动条表现。`,
      ).join('\n'),
    );
  },
};
