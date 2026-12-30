import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import {
  buildTimelineModel,
  type TimelineInputItem,
  type TimelineToolEntry,
} from '../../model/process-timeline';

import { Markdown } from './Markdown';
import { ProcessTimeline } from './ProcessTimeline';

import { getWorkbenchActions } from '@/store/workbench';

function tool(
  id: string,
  overrides: Partial<TimelineToolEntry> = {},
): TimelineToolEntry {
  return {
    id,
    name: 'Bash',
    title: 'Bash',
    subject: `echo ${id}`,
    category: 'command',
    status: 'ok',
    failed: false,
    exitCode: 0,
    summary: null,
    diffAdded: null,
    diffDeleted: null,
    ...overrides,
  };
}

const LONG_THOUGHT_BODY = [
  '**核对 Bot 提案与目录基线**\n需要先确认当前工作区是否包含独立的 `docs/` 与 `design/` 目录，如果缺失则直接检索 `server/biz/handler` 下的 offer 接口定义，确保发起提案卡时字段结构完全符合后端契约。',
  '**安排只读体检与演示顺序**\n第一步用 `ello` CLI 对当前实例做只读状态检查（工作项、记忆、邮筒与租约），确认无脏数据干扰；第二步调用 `POST /v1/bots/offer` 发起 `release-notes` 创建提案卡，保持 pending 状态交由用户确认。',
  '**验证 Mission Control 依赖联动**\n接着创建父子工作项并设置 `blocked-by` 依赖，完成上游子项后重新拉取树状列表，验证状态是否自动转为可执行，并确认无额外僵尸进程或临时目录残留。',
  '**收尾检查与汇总**\n再次核对所有接口输出与改动文件统计，确认最终正式答复简洁直达结论。',
].join('\n\n');

const STATE_A_ITEMS: readonly TimelineInputItem[] = [
  {
    kind: 'thought',
    id: 'a-th-1',
    text: '先核对环境基线。',
    durationMs: 4_000,
  },
  {
    kind: 'tool',
    tool: tool('a-r-1', {
      name: 'Read',
      title: 'Read',
      subject: 'README.md',
      category: 'read',
    }),
  },
  {
    kind: 'tool',
    tool: tool('a-r-2', {
      name: 'Read',
      title: 'Read',
      subject: 'idl/session.proto',
      category: 'read',
    }),
  },
  {
    kind: 'thought',
    id: 'a-th-2',
    text: '检查可选目录并验证接口。',
    durationMs: 5_000,
  },
  {
    kind: 'tool',
    tool: tool('a-f-1', {
      subject: 'ls docs && find idl -maxdepth 2',
      failed: true,
      exitCode: 1,
    }),
  },
  {
    kind: 'tool',
    tool: tool('a-f-2', {
      subject: 'ls integrations 2>/dev/null; ls design/*',
      failed: true,
      exitCode: 1,
    }),
  },
  ...Array.from({ length: 7 }, (_, i) => ({
    kind: 'tool' as const,
    tool: tool(`a-early-${i}`, {
      subject: `ello doctor --check step-${i + 1}`,
    }),
  })),
  {
    kind: 'thought',
    id: 'a-th-3',
    text: '发起 Bot 提案并准备任务树。',
    durationMs: 3_000,
  },
  {
    kind: 'commentary',
    id: 'a-cm-recent',
    text: '环境只读体检已通过，并在本会话发出了 `release-notes` 的 Bot 创建提案。接下来演示 Mission Control 父子工作项的阻塞与解除联动。',
  },
  {
    kind: 'thought',
    id: 'a-th-active',
    text: '父工作项与两条带依赖关系的子工作项已经建好，现在校验解除上游阻塞后的状态流转，并拉取树形列表准备生成最终答复。',
    durationMs: 6_000,
  },
  {
    kind: 'tool',
    tool: tool('a-cur-1', {
      subject: 'ello item create --title "准备发布说明" --parent item_42',
    }),
  },
  {
    kind: 'tool',
    tool: tool('a-cur-2', {
      subject: 'ello item create --title "核对更新日志" --blocked-by item_43',
    }),
  },
  {
    kind: 'tool',
    tool: tool('a-cur-3', {
      subject: 'ello item list --tree --format json',
      status: 'running',
      exitCode: null,
    }),
  },
];

const LONG_TASK_ITEMS: readonly TimelineInputItem[] = [
  {
    kind: 'thought',
    id: 'c-th-1',
    text: '先确认仓库结构、IDL 契约与当前 UAT 实例环境，再安排实操演示。',
    durationMs: 4_000,
  },
  ...[
    'README.md',
    'idl/session.proto',
    'idl/bot.proto',
    'Makefile',
    'go.work',
  ].map((path, idx) => ({
    kind: 'tool' as const,
    tool: tool(`c-read-${idx}`, {
      name: 'Read',
      title: 'Read',
      subject: path,
      category: 'read',
    }),
  })),
  {
    kind: 'commentary',
    id: 'c-cm-1',
    text: '已确认当前运行在独立 UAT 实例，环境变量与本地 Bridge 均可用，接下来执行只读体检并定位提案接口。',
  },
  {
    kind: 'thought',
    id: 'c-th-2',
    text: LONG_THOUGHT_BODY,
    durationMs: 9_000,
  },
  {
    kind: 'tool',
    tool: tool('c-fail-1', {
      subject: 'ls docs && find idl -maxdepth 2',
      failed: true,
      exitCode: 1,
    }),
  },
  {
    kind: 'tool',
    tool: tool('c-fail-2', {
      subject: 'ls integrations 2>/dev/null; ls design/*',
      failed: true,
      exitCode: 1,
    }),
  },
  {
    kind: 'tool',
    tool: tool('c-ok-3', {
      subject: 'grep -n -i "offer" server/biz/handler/session/runs_branches.go',
    }),
  },
  {
    kind: 'tool',
    tool: tool('c-read-offer', {
      name: 'Read',
      title: 'Read',
      subject: 'server/biz/handler/bot/ask_and_offers.go',
      category: 'read',
    }),
  },
  {
    kind: 'commentary',
    id: 'c-cm-2',
    text: '已从 `bot/ask_and_offers.go` 确认提案字段，现发起 `release-notes` 创建提案，随后演示任务树阻塞解除。',
  },
  {
    kind: 'thought',
    id: 'c-th-3',
    text: '提案卡已发出，继续创建父子工作项并验证阻塞解除与状态流转。',
    durationMs: 11_000,
  },
  ...Array.from({ length: 35 }, (_, idx) => ({
    kind: 'tool' as const,
    tool: tool(`c-cmd-${idx}`, {
      subject:
        idx === 0
          ? 'ello bot list --json'
          : idx === 1
            ? 'ello item list --tree'
            : `ello doctor check-${idx + 1}`,
    }),
  })),
  {
    kind: 'tool',
    tool: tool('c-edit-1', {
      name: 'Edit',
      title: 'Edit',
      subject: 'tmp/demo-verification-summary.json',
      category: 'edit',
      diffAdded: 32,
      diffDeleted: 8,
    }),
  },
  {
    kind: 'tool',
    tool: tool('c-edit-2', {
      name: 'Edit',
      title: 'Edit',
      subject: 'tmp/demo-checklist.md',
      category: 'edit',
      diffAdded: 16,
      diffDeleted: 4,
    }),
  },
  {
    kind: 'tool',
    tool: tool('c-read-last', {
      name: 'Read',
      title: 'Read',
      subject: 'tmp/demo-verification-summary.json',
      category: 'read',
    }),
  },
];

const LIGHTWEIGHT_FOLDED_MODEL = buildTimelineModel(
  [
    {
      kind: 'thought',
      id: 'd1-th',
      text: '核对 `Thinking.tsx` 与 `thinking.ts` 中的默认截断长度常量。',
      durationMs: 2_000,
    },
    {
      kind: 'tool',
      tool: tool('d1-r1', {
        name: 'Read',
        title: 'Read',
        subject: 'features/session/components/transcript/ProcessTimeline.tsx',
        category: 'read',
      }),
    },
    {
      kind: 'tool',
      tool: tool('d1-r2', {
        name: 'Read',
        title: 'Read',
        subject: 'features/session/model/thinking.ts',
        category: 'read',
      }),
    },
  ],
  {
    live: false,
    durationMs: 2_000,
    runStatus: 'completed',
    hasFinalAnswer: true,
  },
);

const LIGHTWEIGHT_EXPANDED_MODEL = buildTimelineModel(
  [
    {
      kind: 'thought',
      id: 'd2-th',
      text: '检查 `DraftView.tsx` 中的 `segmentDraftItems`，核对 `reasoning` 与 `text` 在同 `itemIndex` 下的排序逻辑。',
      durationMs: 3_000,
    },
    {
      kind: 'tool',
      tool: tool('d2-r1', {
        name: 'Read',
        title: 'Read',
        subject: 'features/session/components/transcript/DraftView.tsx',
        category: 'read',
      }),
    },
  ],
  {
    live: false,
    durationMs: 3_000,
    runStatus: 'completed',
    hasFinalAnswer: true,
  },
);

const STATE_A_MODEL = buildTimelineModel(STATE_A_ITEMS, {
  live: true,
  durationMs: 68_000,
  hasFinalAnswer: false,
});

const STATE_BC_MODEL = buildTimelineModel(LONG_TASK_ITEMS, {
  live: false,
  durationMs: 134_000,
  runStatus: 'completed',
  hasFinalAnswer: true,
});

function PreExpandedTimeline({
  sessionId,
  timelineKey,
  model,
  defaultExpandedThoughtIds,
}: {
  sessionId: string;
  timelineKey: string;
  model: typeof STATE_BC_MODEL;
  defaultExpandedThoughtIds?: readonly string[];
}) {
  useEffect(() => {
    getWorkbenchActions().setExpanded(
      `${sessionId}/timeline:${timelineKey}`,
      true,
    );
  }, [sessionId, timelineKey]);

  return (
    <ProcessTimeline
      sessionId={sessionId}
      timelineKey={timelineKey}
      model={model}
      defaultExpandedThoughtIds={defaultExpandedThoughtIds}
    />
  );
}

const meta = {
  title: 'Session/ProcessTimeline',
  component: ProcessTimeline,
  args: {
    sessionId: 'sess-story-tl-b',
    timelineKey: 'run:story-b:0',
    model: STATE_BC_MODEL,
    noiseLevel: 'show_all',
  },
  decorators: [
    (Story) => (
      <div className="mx-auto w-full max-w-[720px] bg-background p-6 text-foreground">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof ProcessTimeline>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 状态 A：运行中活态聚焦窗（唯一呼吸点 + 更早步骤摘要 + 最近旁白 + 活跃思考 + 活跃工具与细环）。 */
export const StateALiveStreaming: Story = {
  args: {
    sessionId: 'sess-story-tl-a',
    timelineKey: 'run:story-a:0',
    model: STATE_A_MODEL,
  },
};

/** 状态 B：长任务完成默认折叠态（1 行无框总览条含低调红字失败计数，下方为 14px 全亮度正式答复）。 */
export const StateBLongTaskFolded: Story = {
  render: () => (
    <div className="flex flex-col gap-3.5">
      <ProcessTimeline
        sessionId="sess-story-tl-b"
        timelineKey="run:story-b:0"
        model={STATE_BC_MODEL}
      />
      <div className="text-[14px] leading-[1.68] text-foreground">
        <Markdown
          streaming={false}
          text="已经在本机实例中完成了一轮端到端实操演示：已生成 `release-notes` 创建提案卡，并验证了 Mission Control 父子工作项阻塞解除与 `ello` CLI 只读体检。"
        />
      </div>
    </div>
  ),
};

/** 状态 C：长任务完成展开过程时间线态（真实交错时序 + 220px 长思考限高渐隐 + 失败组自动展开 + 底部收起过程）。 */
export const StateCLongTaskExpanded: Story = {
  render: () => (
    <div className="flex flex-col gap-3.5">
      <PreExpandedTimeline
        sessionId="sess-story-tl-c"
        timelineKey="run:story-c:0"
        model={STATE_BC_MODEL}
        defaultExpandedThoughtIds={['c-th-2']}
      />
      <div className="text-[14px] leading-[1.68] text-foreground">
        <Markdown
          streaming={false}
          text="已经在本机实例中完成了一轮端到端实操演示，Ello 的核心能力包括：人机确认式 Bot 提案（已生成 `release-notes` 待确认卡片）、Mission Control 父子工作项阻塞联动，以及与桌面端共享同一无头内核的 `ello` CLI 体检能力。"
        />
      </div>
    </div>
  ),
};

/** 状态 D：轻量任务态（≤3 步无失败无旁白：上轮折叠直出语义摘要，下轮扁平 1 层展开无嵌套）。 */
export const StateDLightTask: Story = {
  render: () => (
    <div className="flex flex-col gap-8">
      <div className="flex flex-col gap-3.5">
        <ProcessTimeline
          sessionId="sess-story-tl-d1"
          timelineKey="run:story-d1:0"
          model={LIGHTWEIGHT_FOLDED_MODEL}
        />
        <div className="text-[14px] leading-[1.68] text-foreground">
          <Markdown
            streaming={false}
            text="`ProcessTimeline` 与 `thinking.ts` 均已对齐规格，轻量轮次默认折叠直出语义动作摘要。"
          />
        </div>
      </div>

      <div className="flex flex-col gap-3.5 border-t border-border pt-6">
        <PreExpandedTimeline
          sessionId="sess-story-tl-d2"
          timelineKey="run:story-d2:0"
          model={LIGHTWEIGHT_EXPANDED_MODEL}
        />
        <div className="text-[14px] leading-[1.68] text-foreground">
          <Markdown
            streaming={false}
            text="在 `DraftView.tsx` 与 `Transcript.tsx` 中统一复用 `buildTimelineModel`，流式与落盘结构 100% 同构。"
          />
        </div>
      </div>
    </div>
  ),
};

/** 降噪模式 `hide_successful`：仅保留失败调用与 1 行极轻隐藏步数提示。 */
export const HideSuccessfulNoiseMode: Story = {
  args: {
    sessionId: 'sess-story-tl-hide',
    timelineKey: 'run:story-hide:0',
    model: STATE_BC_MODEL,
    noiseLevel: 'hide_successful',
  },
};

/** 极端窄屏 360px + 超长无断行路径/命令与多失败计数（WorstCase，双主题自动巡检）。 */
export const WorstCaseNarrow360px: Story = {
  decorators: [
    (Story) => (
      <div className="w-[360px] rounded-lg bg-background p-3 text-foreground">
        <Story />
      </div>
    ),
  ],
  args: {
    sessionId: 'sess-story-tl-worst',
    timelineKey: 'run:story-worst:0',
    model: buildTimelineModel(
      [
        {
          kind: 'thought',
          id: 'w-th-1',
          text: '**超长不可断行标识符检查**\n排查 `supercalifragilisticexpialidocious_very_long_unbreakable_identifier_path_segment_v42` 在 360px 窄屏下的截断与滚动。',
          durationMs: 14_000,
        },
        {
          kind: 'tool',
          tool: tool('w-cmd-1', {
            subject:
              'pnpm --filter @ello/app exec vitest run src/features/session/components/transcript/ProcessTimeline.test.tsx --reporter=verbose --sequence.shuffle=false',
            failed: true,
            exitCode: 127,
          }),
        },
        {
          kind: 'tool',
          tool: tool('w-cmd-2', {
            subject:
              'cat /workspace/ello/client/packages/app/src/features/session/components/transcript/ProcessTimeline.tsx',
            status: 'running',
            exitCode: null,
          }),
        },
      ],
      {
        live: true,
        durationMs: 195_000,
        hasFinalAnswer: false,
      },
    ),
  },
};

export const AwaitingApprovalPaused: Story = {
  args: {
    sessionId: 'sess-story-tl-awaiting',
    timelineKey: 'run:story-awaiting:0',
    awaitingApproval: true,
    awaitingApprovalSince: new Date(Date.now() - 85_000).toISOString(),
    model: buildTimelineModel(
      [
        {
          kind: 'tool',
          tool: tool('aw-read-1', {
            name: 'Read',
            title: 'Read',
            subject: 'package.json',
            category: 'read',
          }),
        },
        {
          kind: 'tool',
          tool: tool('aw-cmd-1', {
            subject: 'pnpm --filter @ello/app build',
            status: 'running',
            exitCode: null,
          }),
        },
      ],
      {
        live: true,
        durationMs: null,
        hasFinalAnswer: false,
      },
    ),
  },
};

export const HideSuccessfulFolded: Story = {
  args: {
    sessionId: 'sess-story-tl-hide-ok',
    timelineKey: 'run:story-hide-ok:0',
    noiseLevel: 'hide_successful',
    model: buildTimelineModel(
      [
        {
          kind: 'tool',
          tool: tool('hs-1', {
            name: 'Read',
            title: 'Read',
            subject: 'src/app.tsx',
            category: 'read',
          }),
        },
        {
          kind: 'tool',
          tool: tool('hs-2', {
            subject: 'pnpm typecheck',
          }),
        },
      ],
      {
        live: false,
        durationMs: 6_400,
        hasFinalAnswer: true,
      },
    ),
  },
};
