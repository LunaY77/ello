import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { MemoryTidyReceipt } from './MemoryTidyReceipt';
import { RewindRestoreBanner } from './RewindRestoreBanner';
import { Transcript } from './Transcript';

import type { Outgoing } from '@/store/connection';
import { createSampleMemoryTidyRun } from '@/testing/memory-tidy-fixture';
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

function multiCommandRecords() {
  return new RecordBuilder('s-trace')
    .runStarted()
    .owner('跑一遍类型检查、单测和 lint，顺便汇总耗时', 1)
    .reasoning('按顺序执行 typecheck、vitest 和 eslint，检查是否有阻断项。')
    .calls(
      { id: 'cmd-1', name: 'bash', args: { command: 'pnpm typecheck' } },
      { id: 'cmd-2', name: 'bash', args: { command: 'pnpm test' } },
      { id: 'cmd-3', name: 'bash', args: { command: 'pnpm lint' } },
    )
    .result('cmd-1', 'ok', { stdout: 'tsc clean\n', stderr: '', exit_code: 0 })
    .result('cmd-2', 'ok', {
      stdout: '48 passed in 1.9s\n',
      stderr: '',
      exit_code: 0,
    })
    .result('cmd-3', 'ok', { stdout: '0 errors\n', stderr: '', exit_code: 0 })
    .text(
      '基于 `Makefile` 和 `python/ello/agents/` 目录的只读检查，三项验证全部通过：\n\n- `pnpm typecheck`：0 错误（重点核查了 `python/ello/agents/permissions.py:18-24` 与 [App.tsx](client/packages/app/src/App.tsx#L10-L20)）\n- `pnpm test`：48 passed，导出契约位于 `openapi.json`\n- 已同步 @dev-lead 与 @qa-watch 复核，未改动 `project.name` 或 `>=3.12` 配置。',
    )
    .runEnded()
    .runStarted()
    .owner(
      '请 @dev-lead 用 $code-review 确认 @src/auth.py 的时区修复，完成后 /compact 并同步到 #release-check',
      2,
    )
    .text('已确认 `datetime.now(UTC)` 已合并，并且边界单测全部绿灯。')
    .runEnded()
    .build();
}

function longOverflowRecords() {
  const b = new RecordBuilder('s-overflow');
  for (let i = 1; i <= 8; i += 1) {
    b.runStarted()
      .owner(
        `第 ${i} 轮超长提示词测试：请验证 supercalifragilisticexpialidocious_long_identifier_without_breaks_${i} 在窄屏与长历史下的换行、轮次速跳轨和虚拟滚动表现`,
        i,
      )
      .calls(
        {
          id: `r-${i}-1`,
          name: 'read',
          args: {
            file_path: `client/packages/app/src/features/session/turn_${i}.tsx`,
          },
        },
        {
          id: `r-${i}-2`,
          name: 'read',
          args: {
            file_path: `client/packages/app/src/features/session/model_${i}.ts`,
          },
        },
      )
      .result(`r-${i}-1`, 'ok', {
        path: `turn_${i}.tsx`,
        start_line: 1,
        num_lines: 30,
        total_lines: 30,
      })
      .result(`r-${i}-2`, 'ok', {
        path: `model_${i}.ts`,
        start_line: 1,
        num_lines: 20,
        total_lines: 20,
      })
      .text(
        `第 ${i} 轮回复完成：已核验长标识符 \`supercalifragilisticexpialidocious_long_identifier_${i}\` 与滚动定位。`,
      )
      .runEnded();
  }
  return b.build();
}

const meta = {
  title: 'Session/Transcript',
  component: Transcript,
  args: {
    sessionId: 's-demo',
    transcript: loaded(demoRecords()),
    outgoing: [],
    runningRunId: null,
    noiseLevel: 'show_all',
    onRequestRewind: fn(),
    onReply: fn(),
  },
  parameters: { layout: 'fullscreen' },
  decorators: [
    (Story) => <div className="flex h-[640px] flex-col">{Story()}</div>,
  ],
} satisfies Meta<typeof Transcript>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：无框 3 级过程展开、轮次速跳轨、回退与引用操作。 */
export const Default: Story = {
  args: {
    transcript: loaded(multiCommandRecords()),
    topNotice: (
      <MemoryTidyReceipt
        run={createSampleMemoryTidyRun('dev-lead')}
        onUndo={fn()}
      />
    ),
    mergedSideChats: [
      {
        id: 'merge-demo-1',
        sideChatId: 'fork:s-demo:3',
        sourceSessionId: 's-demo',
        title: '确认 BEGIN IMMEDIATE 锁粒度',
        mode: 'summary',
        summary:
          '写事务统一用 BEGIN IMMEDIATE 并在 <10ms 内提交，读连接池完全免锁，不改主会话前缀 KV Cache。',
        turnCount: 2,
        mergedAt: '2026-12-01T08:12:00.000Z',
        kvCachePreserved: true,
      },
    ],
  },
};

/** 一次完整的运行：思考折叠、读文件折叠、编辑默认展开 diff。 */
export const Completed: Story = {};

/** 空态：尚无任何对话记录。 */
export const Empty: Story = {
  args: { transcript: loaded(new RecordBuilder().build()) },
};

/** 运行与流式态：最后是活动行；一条消息还在等待处理。 */
export const Loading: Story = {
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
        inputId: 'in-2',
        error: null,
        createdAt: Date.parse('2026-11-23T08:00:10Z'),
      } satisfies Outgoing,
    ],
  },
};

/** 异常态：失败运行与 Zen 模式下报错永不隐藏。 */
export const ErrorState: Story = {
  args: {
    noiseLevel: 'zen',
    transcript: loaded(
      new RecordBuilder()
        .runStarted()
        .owner('查一下报销进度并执行校验脚本', 1, { channel: 'feishu' })
        .calls(
          { id: 'ok-1', name: 'read', args: { file_path: 'reports/q4.md' } },
          {
            id: 'err-1',
            name: 'bash',
            args: { command: 'pytest tests/billing.py' },
          },
        )
        .result('ok-1', 'ok', {
          path: 'reports/q4.md',
          start_line: 1,
          num_lines: 12,
          total_lines: 12,
        })
        .result(
          'err-1',
          'AssertionError: tax mismatch',
          { code: 'TOOL_ERR', message: 'AssertionError: tax mismatch' },
          'failed',
        )
        .runEnded('failed', {
          code: 'common.upstream_rate_limited',
          message: 'Rate limited by upstream (429)',
          origin: 'upstream',
          retryable: true,
          retryAfterSeconds: 30,
        })
        .build(),
    ),
  },
};

/** 溢出与边界态：8 轮超长消息 + 顶部 Restore 横幅 + 轮次速跳轨。 */
export const Overflow: Story = {
  args: {
    transcript: loaded(longOverflowRecords()),
  },
  decorators: [
    (Story) => (
      <div className="flex h-[640px] flex-col">
        <RewindRestoreBanner
          receipt={{
            rewindId: 'rw_demo_001',
            sessionId: 's-overflow',
            discardedCount: 4,
            diskChangesKept: true,
            rewoundAt: '2026-12-01T08:20:00.000Z',
            targetExcerpt: '请验证超长提示词回退后顶部 Restore 条',
          }}
          onRestore={fn()}
          onDismiss={fn()}
        />
        {Story()}
      </div>
    ),
  ],
};

/** 周期日程到期与分派完成：左侧带边框的事件卡片。 */
export const Events: Story = {
  args: {
    transcript: loaded(
      new RecordBuilder()
        .runStarted()
        .event(
          'timer.due',
          '看看今天的日程，给你发一份简报。\n[schedule] 每日简报',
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
          code: 'common.upstream_rate_limited',
          message: 'Rate limited by upstream (429)',
          origin: 'upstream',
          retryable: true,
          retryAfterSeconds: 30,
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
        inputId: null,
        error: { text: '无法连接服务', code: null, detail: null },
        createdAt: Date.parse('2026-11-23T08:00:10Z'),
      },
    ],
  },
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

/** 工作项答复无框单行回执与合并唤醒（隐藏裸 `[work_item_*]` 报文头）。 */
export const WorkItemAnsweredNotices: Story = {
  args: {
    transcript: loaded([
      {
        seq: 1,
        kind: 'item',
        source_kind: 'work_item_ask_answered',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_ask_answered] item=witem_378_1 (WI-3781) status=in_progress title="平台选择" comment_id=wicmt_1\nQuestion: 请选择本轮需要覆盖的目标发布平台（支持多选）？\nSelected options: macOS Apple Silicon, Linux Headless CI',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:00Z',
            input_id: 'wiask:wicmt_1',
            run_id: 'run_story_378',
          },
        },
      },
      {
        seq: 2,
        kind: 'item',
        source_kind: 'work_item_ask_answered',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_ask_answered] item=witem_378_2 (WI-3782) status=in_progress title="超时策略" comment_id=wicmt_2\nQuestion: 等待超时后是否默认保留卡片待答？\nSelected option: 保留待答',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:01Z',
            input_id: 'wiask:wicmt_2',
            run_id: 'run_story_378',
          },
        },
      },
      {
        seq: 3,
        kind: 'item',
        source_kind: 'work_item_comment',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_comment] item=witem_378_2 (WI-3782) status=in_progress title="超时策略" comment_id=wicmt_3\nUser comment on work item WI-3782 ("超时策略"):\n顺便验证 Storybook 亮暗模式 WCAG AA 对比度。\nAttachments on work item witem_378_2 (WI-3782):\n- contrast-check.png (uri: /v1/items/witem_378_2/attachments/contrast-check.png)',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:02Z',
            input_id: 'wicmt:wicmt_3',
            run_id: 'run_story_378',
          },
        },
      },
      {
        seq: 4,
        kind: 'run.started',
        data: { run_id: 'run_story_378', at: '2026-12-21T08:00:03Z' },
      },
      {
        seq: 5,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              {
                type: 'output_text',
                text: '已收到合并后的两条决策答复与工作项留言，正在按 macOS + Linux 目标并行推进验证。',
              },
            ],
          },
          meta: { at: '2026-12-21T08:00:06Z', run_id: 'run_story_378' },
        },
      },
      {
        seq: 6,
        kind: 'run.ended',
        data: {
          run_id: 'run_story_378',
          status: 'completed',
          at: '2026-12-21T08:00:07Z',
        },
      },
    ]),
  },
};
