import type { Meta, StoryObj } from '@storybook/react-vite';

import { actionView } from '../model/action';

import { ActionDetail } from './ActionDetail';

const meta = {
  title: 'Approvals/ActionDetail',
  component: ActionDetail,
  args: {
    view: actionView(
      'bash',
      JSON.stringify({
        command: 'git status --short && pnpm --filter @ello/app test',
        timeout: 60,
        run_in_background: false,
      }),
    ),
  },
  decorators: [(Story) => <div className="w-[640px]">{Story()}</div>],
} satisfies Meta<typeof ActionDetail>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认：标准 bash 命令与超时说明。 */
export const Default: Story = {};

/** 空态：参数值均为空字符串或缺失。 */
export const Empty: Story = {
  args: {
    view: actionView(
      'write',
      JSON.stringify({
        file_path: '',
        content: '',
      }),
    ),
  },
};

/** 运行/后台态：委派子会话任务与后台执行标记。 */
export const Loading: Story = {
  args: {
    view: actionView(
      'delegate',
      JSON.stringify({
        action: 'start',
        agent: 'researcher',
        cwd: '/Users/owner/workspace/ello',
        continue_session: 'sess_01J9XYZ',
        task: '检索近期会议纪要并汇总待办事项',
      }),
    ),
  },
};

/** 异常态：非合法 JSON 原文与非标准参数提示。 */
export const Error: Story = {
  args: {
    view: actionView('bash', '{"command": "rm -rf /tmp/cache"'),
  },
};

/** 溢出态：超长多行命令折叠与附加参数。 */
export const Overflow: Story = {
  args: {
    view: actionView(
      'bash',
      JSON.stringify({
        command: Array.from(
          { length: 16 },
          (_, index) =>
            `echo "step ${index + 1}: checking artifact bundle integrity and verifying checksums for release-2026-11-26"`,
        ).join('\n'),
        run_in_background: true,
        timeout: '600',
        extra_flag: 'verbose-audit-mode',
      }),
    ),
  },
};

/** 文件编辑对比：展示改动前与改动后。 */
export const EditDiff: Story = {
  args: {
    view: actionView(
      'edit',
      JSON.stringify({
        file_path: 'client/packages/app/src/config/paths.ts',
        old_string: "export const DEFAULT_TAB = 'runs';",
        new_string:
          "export const DEFAULT_TAB = 'runs';\nexport const MAX_ITEMS = 50;",
        replace_all: false,
      }),
    ),
  },
};
