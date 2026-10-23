import { ElloClient } from '@ello/client';
import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { Transcript } from './Transcript';

import { FakeServer } from '@/testing/fake-server';
import {
  editedSession,
  SessionBuilder,
  streamingSession,
} from '@/testing/session-builder';

const client = new ElloClient({ connector: new FakeServer().connector });

const meta = {
  title: 'Session/Transcript',
  component: Transcript,
  args: {
    connectionId: 'local',
    client,
    state: editedSession(),
    onRewind: fn(),
  },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => <div className="flex h-[640px] flex-col">{Story()}</div>,
  ],
} satisfies Meta<typeof Transcript>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 一轮完整的编辑：思考折叠、读文件折叠、编辑默认展开 diff。 */
export const Edited: Story = {};

/** 流式中：思考尾部预览、回答逐块渲染、活动行计时。 */
export const Streaming: Story = { args: { state: streamingSession() } };

export const Failed: Story = {
  args: {
    state: new SessionBuilder()
      .user('跑一下测试')
      .runStarted()
      .runEnded('failed', 'run-1', {
        code: 'C1003',
        message: 'rate limited by provider',
      })
      .build(),
  },
};
