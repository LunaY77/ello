import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import type { ScheduleGroup } from '../model/groups';

import { ScheduleGroups } from './ScheduleGroups';

import { sessionOf } from '@/testing/record-builder';

const now = Date.parse('2026-11-23T08:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(now - minutes * 60_000).toISOString();

function makeGroup(
  timerId: number,
  name: string,
  sessions: ReturnType<typeof sessionOf>[],
): ScheduleGroup {
  return {
    timerId,
    name,
    sessions,
    latest: sessions[0]?.updated_at ?? minutesAgo(10),
  };
}

const defaultGroups: ScheduleGroup[] = [
  makeGroup(1, '每日简报', [
    sessionOf({
      id: 'sg-1',
      title: '11-23 早间简报',
      timer_id: 1,
      timer_name: '每日简报',
      updated_at: minutesAgo(15),
    }),
    sessionOf({
      id: 'sg-2',
      title: '11-22 早间简报',
      timer_id: 1,
      timer_name: '每日简报',
      updated_at: minutesAgo(60 * 24),
    }),
  ]),
  makeGroup(2, '每周复盘', [
    sessionOf({
      id: 'sg-3',
      title: '第 47 周复盘',
      timer_id: 2,
      timer_name: '每周复盘',
      updated_at: minutesAgo(60 * 48),
    }),
  ]),
];

const meta = {
  title: 'Sessions/ScheduleGroups',
  component: ScheduleGroups,
  args: {
    groups: defaultGroups,
    current: 'sg-1',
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
} satisfies Meta<typeof ScheduleGroups>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：多个日程分组，当前查看的会话所在分组自动展开。 */
export const Default: Story = {};

/** 空态：没有日程产生的会话时组件不渲染内容。 */
export const Empty: Story = {
  args: { groups: [], current: null },
  render: (args) => (
    <div>
      <ScheduleGroups {...args} />
      <p className="px-4 py-2 text-2xs text-muted-foreground">
        暂无日程产生的会话
      </p>
    </div>
  ),
};

/** 运行态：日程分组内包含正在运行的会话。 */
export const Loading: Story = {
  args: {
    current: 'sg-run',
    groups: [
      makeGroup(3, '定时巡检', [
        sessionOf({
          id: 'sg-run',
          title: '正在执行仓库巡检',
          timer_id: 3,
          timer_name: '定时巡检',
          running_run_id: 'e'.repeat(32),
          last_run_status: 'running',
          updated_at: minutesAgo(1),
        }),
      ]),
    ],
  },
};

/** 异常态：日程分组内包含上次运行失败的会话。 */
export const Error: Story = {
  args: {
    current: 'sg-fail',
    groups: [
      makeGroup(4, '日报推送', [
        sessionOf({
          id: 'sg-fail',
          title: '推送飞书日报失败',
          timer_id: 4,
          timer_name: '日报推送',
          last_run_status: 'failed',
          updated_at: minutesAgo(30),
        }),
      ]),
    ],
  },
};

/** 溢出与窄屏边界：超长日程名、多条会话与窄侧栏下的截断表现。 */
export const Overflow: Story = {
  args: {
    current: 'sg-ov-1',
    groups: [
      makeGroup(
        5,
        '超长日程名称：每天定时汇总所有子项目进度与告警信息并归档',
        Array.from({ length: 6 }, (_, index) =>
          sessionOf({
            id: `sg-ov-${index + 1}`,
            title: `超长定时会话标题第 ${index + 1} 次执行结果记录与摘要`,
            timer_id: 5,
            timer_name:
              '超长日程名称：每天定时汇总所有子项目进度与告警信息并归档',
            updated_at: minutesAgo((index + 1) * 15),
          }),
        ),
      ),
    ],
  },
  decorators: [
    (Story) => (
      <div className="w-[220px] rounded-md border border-border bg-sidebar py-2">
        {Story()}
      </div>
    ),
  ],
};
