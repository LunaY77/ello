import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { SessionHeader } from './SessionHeader';

import { getPrefsState } from '@/store/prefs';
import { sessionOf } from '@/testing/record-builder';

const meta = {
  title: 'Session/SessionHeader',
  component: SessionHeader,
  parameters: { layout: 'fullscreen' },
  args: {
    session: sessionOf({
      title: '整理本周的待办',
      last_run_status: 'completed',
    }),
  },
  decorators: [
    (Story) => <div className="w-[720px] border border-border">{Story()}</div>,
  ],
} satisfies Meta<typeof SessionHeader>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：常规会话标题，可点击原地改名。 */
export const Default: Story = {};

/** 空态：尚无标题的会话回退显示“新会话”。 */
export const Empty: Story = {
  args: {
    session: sessionOf({
      title: null,
      last_run_status: null,
    }),
  },
};

/** 运行态：右侧展示呼吸指示与“运行中”状态。 */
export const Loading: Story = {
  args: {
    session: sessionOf({
      title: '汇总季度复盘材料',
      running_run_id: 'a'.repeat(32),
      last_run_status: 'running',
      is_feishu_current: true,
    }),
  },
};

/** 异常态：上次运行失败，展示失败状态点与提示。 */
export const Error: Story = {
  args: {
    session: sessionOf({
      title: '查一下报销进度',
      last_run_status: 'failed',
    }),
  },
};

/** 溢出与窄屏边界：超长标题、长日程标签与飞书标签在窄宽度下截断不换行。 */
export const Overflow: Story = {
  args: {
    session: sessionOf({
      title:
        '超长会话标题测试：把今年第四季度所有跨团队项目进度和风险清单整理成汇报材料',
      timer_id: 7,
      timer_name: '每天早上九点整汇总所有待办事项并发送飞书日报',
      is_feishu_current: true,
      running_run_id: 'b'.repeat(32),
      last_run_status: 'running',
    }),
  },
  decorators: [
    (Story) => <div className="w-[360px] border border-border">{Story()}</div>,
  ],
};

/** 右侧栏收起态：顶栏最右显示唯一的打开右侧栏图标按钮。 */
export const RightPanelClosed: Story = {
  decorators: [
    (Story) => {
      useEffect(() => {
        const prev = getPrefsState().rightPanel.open;
        getPrefsState().setRightPanelOpen(false);
        return () => {
          getPrefsState().setRightPanelOpen(prev);
        };
      }, []);
      return Story();
    },
  ],
};
