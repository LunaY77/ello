import type { Meta, StoryObj } from '@storybook/react-vite';
import { userEvent, within } from 'storybook/test';

import {
  OVERFLOW_TOPIC_DETAIL,
  SAMPLE_TOPIC_DETAIL,
} from './memory-story-data';
import { MemoryDataRouter, MemoryStoryBoundary } from './MemoryStoryBoundary';
import { TopicEditor } from './TopicEditor';

const meta = {
  title: 'Memory/TopicEditor',
  component: TopicEditor,
  args: {
    initial: SAMPLE_TOPIC_DETAIL,
    latest: SAMPLE_TOPIC_DETAIL,
  },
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
} satisfies Meta<typeof TopicEditor>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

/** 外壳中已被删除，保留最后一次读到的内容。 */
export const Empty: Story = {
  args: {
    initial: { ...SAMPLE_TOPIC_DETAIL, body: '（原正文内容已归档）' },
    latest: null,
  },
};

/** 进入编辑态并修改内容，展示表单交互与未保存状态。 */
export const Loading: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(canvas.getByRole('button', { name: '编辑' }));
    const desc = canvas.getByLabelText('描述');
    await userEvent.type(desc, '（补充）');
  },
};

/** 清空必填字段后提交，展示校验错误提示。 */
export const Error: Story = {
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(canvas.getByRole('button', { name: '编辑' }));
    const desc = canvas.getByLabelText('描述');
    await userEvent.clear(desc);
    await userEvent.click(canvas.getByRole('button', { name: '保存' }));
  },
};

export const Overflow: Story = {
  args: {
    initial: OVERFLOW_TOPIC_DETAIL,
    latest: OVERFLOW_TOPIC_DETAIL,
  },
  decorators: [
    (Story) => (
      <div
        tabIndex={0}
        aria-label="滚动内容"
        className="max-h-[560px] overflow-y-auto pr-1"
      >
        <Story />
      </div>
    ),
  ],
};
