import type { Meta, StoryObj } from '@storybook/react-vite';

import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { Transcript } from './Transcript';

import type { Outgoing } from '@/store/shell';
import { demoRecords, RecordBuilder } from '@/testing/record-builder';

function loaded(records: TranscriptData['records']): TranscriptData {
  return {
    records,
    firstSeq: records[0]?.seq ?? null,
    lastSeq: records[records.length - 1]?.seq ?? null,
    hasMoreBefore: false,
    status: 'ready',
    error: null,
    loadingOlder: false,
    olderError: null,
    loadOlder: () => Promise.resolve(),
    reload: () => undefined,
  };
}

const meta = {
  title: 'Session/Transcript',
  component: Transcript,
  args: {
    sessionId: 's-demo',
    transcript: loaded(demoRecords()),
    outgoing: [],
    runningRunId: null,
  },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => <div className="flex h-[640px] flex-col">{Story()}</div>,
  ],
} satisfies Meta<typeof Transcript>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 一次完整的运行：思考折叠、读文件折叠、编辑默认展开 diff。 */
export const Completed: Story = {};

/** 运行中：最后是活动行；一条消息还在等 Ello 读到。 */
export const Running: Story = {
  args: {
    transcript: loaded(
      new RecordBuilder()
        .runStarted()
        .owner('看看 inbox 里有什么', 1)
        .reasoning('先列出 inbox 目录。')
        .calls({ id: 'c1', name: 'bash', args: { command: 'ls inbox' } })
        .build(),
    ),
    runningRunId: '1'.padStart(32, '0'),
    outgoing: [
      {
        clientId: 'c-1',
        sessionId: 's-demo',
        text: '顺便看看 reports',
        attachments: [],
        status: 'queued',
        eventId: 2,
        error: null,
        createdAt: Date.parse('2026-11-23T08:00:10Z'),
      } satisfies Outgoing,
    ],
  },
};

/** 日程到期与委派完成：左侧带边框的事件卡片。 */
export const Events: Story = {
  args: {
    transcript: loaded(
      new RecordBuilder()
        .runStarted()
        .event(
          'timer.due',
          '看看今天的日程，给主人发一份简报。\n[schedule] 每日简报',
          1,
        )
        .text('今天有 1 个会，简报已发到飞书。')
        .runEnded()
        .runStarted()
        .event(
          'delegation.done',
          '[delegation call_1 worker completed]\n已归档 12 个 PDF。',
          2,
        )
        .text('PDF 已经归档好了。')
        .runEnded()
        .build(),
    ),
  },
};

export const Failed: Story = {
  args: {
    transcript: loaded(
      new RecordBuilder()
        .runStarted()
        .owner('查一下报销进度', 1, { channel: 'feishu' })
        .runEnded('failed', {
          code: 'C1003',
          message: 'Rate limited by upstream (429)',
        })
        .build(),
    ),
  },
};

/** 发送失败：可以用同一个 client_id 重发。 */
export const SendFailed: Story = {
  args: {
    transcript: loaded(new RecordBuilder().build()),
    outgoing: [
      {
        clientId: 'c-1',
        sessionId: 's-demo',
        text: '明早 9 点提醒我给王磊回邮件',
        attachments: [],
        status: 'failed',
        eventId: null,
        error: { text: '连不上外壳', code: null, detail: null },
        createdAt: Date.parse('2026-11-23T08:00:10Z'),
      },
    ],
  },
};

export const Empty: Story = {
  args: { transcript: loaded(new RecordBuilder().build()) },
};

/** 向上补页失败：停止自动补页并显示重试按钮。 */
export const OlderError: Story = {
  args: {
    transcript: {
      ...loaded(demoRecords()),
      hasMoreBefore: true,
      olderError: { text: '网络超时', code: 'E_NET', detail: null },
    },
  },
};
