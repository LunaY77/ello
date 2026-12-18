import { act, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, describe, expect, it } from 'vitest';

import {
  buildTimelineModel,
  type TimelineInputItem,
  type TimelineToolEntry,
} from '../../model/process-timeline';
import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { ProcessTimeline } from './ProcessTimeline';
import { Transcript } from './Transcript';

import type { RecordLine } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import type { StreamBuffer } from '@/store/stream-buffer';
import { RecordBuilder } from '@/testing/record-builder';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function loaded(records: readonly RecordLine[]): TranscriptData {
  return {
    records: [...records],
    firstSeq: records[0]?.seq ?? null,
    lastSeq: records.at(-1)?.seq ?? null,
    hasMoreBefore: false,
    status: 'ready',
    error: null,
    loadingOlder: false,
    olderError: null,
    loadOlder: () => Promise.resolve(),
    reload: () => undefined,
  };
}

function makeTool(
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

afterEach(() => {
  getPrefsActions().setLocale('zh-CN');
});

describe('ProcessTimeline (States A–D)', () => {
  it('State A: renders live focus window with single breathing dot, earlier steps summary, recent commentary, active thought, and 4-tool cap with running spinner', async () => {
    const user = userEvent.setup();
    const items: TimelineInputItem[] = [
      { kind: 'thought', id: 'th-1', text: '早期思考一', durationMs: 3_000 },
      {
        kind: 'tool',
        tool: makeTool('early-fail', {
          subject: 'ls design/*',
          failed: true,
          exitCode: 1,
        }),
      },
      { kind: 'tool', tool: makeTool('early-ok', { subject: 'git status' }) },
      { kind: 'commentary', id: 'cm-1', text: '更早旁白不应在聚焦态露出。' },
      {
        kind: 'commentary',
        id: 'cm-2',
        text: '环境只读体检已通过，接下来演示 Mission Control 任务树联动。',
      },
      {
        kind: 'thought',
        id: 'th-active',
        text: '父工作项与两条带依赖关系的子工作项已经建好，现在校验解除上游阻塞后的状态流转。',
        durationMs: 6_000,
      },
      { kind: 'tool', tool: makeTool('t1', { subject: 'ello item create 1' }) },
      { kind: 'tool', tool: makeTool('t2', { subject: 'ello item create 2' }) },
      { kind: 'tool', tool: makeTool('t3', { subject: 'ello item create 3' }) },
      { kind: 'tool', tool: makeTool('t4', { subject: 'ello item create 4' }) },
      {
        kind: 'tool',
        tool: makeTool('t5', {
          subject: 'ello item list --tree',
          status: 'running',
          exitCode: null,
        }),
      },
    ];

    const model = buildTimelineModel(items, {
      live: true,
      durationMs: 68_000,
      hasFinalAnswer: false,
    });

    const { container } = renderWithProviders(
      <ProcessTimeline
        sessionId="s-state-a"
        timelineKey="run:r-live:0"
        model={model}
      />,
    );

    const root = screen.getByTestId('process-trace');
    expect(root).toHaveAttribute('data-timeline-state', 'live');
    expect(root).toHaveAttribute('data-live-mode', 'focus');
    expect(root).toHaveTextContent('正在执行');
    expect(root).toHaveTextContent('1m 08s');
    expect(root).toHaveTextContent('7 次调用');
    expect(root).toHaveTextContent('1 项失败');

    // 全组件仅顶行有 1 个呼吸点（animate-breathe），运行中工具行使用细环旋转 + 执行中
    expect(container.querySelectorAll('.animate-breathe')).toHaveLength(1);
    expect(container.querySelectorAll('.ello-tl-spinner')).toHaveLength(1);
    expect(root).toHaveTextContent('执行中');

    // 聚焦态裁剪：更早步骤折叠为 1 行、显示最近旁白与活跃思考、隐藏更早旁白、活跃工具上限 4 条
    expect(screen.getByTestId('timeline-earlier-steps')).toHaveTextContent(
      '更早的 5 个步骤',
    );
    expect(root).toHaveTextContent('环境只读体检已通过');
    expect(root).not.toHaveTextContent('更早旁白不应在聚焦态露出');
    expect(screen.getAllByTestId('timeline-tool-row')).toHaveLength(4);
    expect(screen.queryByTestId('thought-streaming-cursor')).toBeNull();

    // 点击“展开全部”切换为全量历史时间线，按钮文案变为“仅看当前”
    const toggleBtn = screen.getByTestId('timeline-live-toggle');
    expect(toggleBtn).toHaveTextContent('展开全部');
    await user.click(toggleBtn);
    expect(root).toHaveAttribute('data-live-mode', 'all');
    expect(toggleBtn).toHaveTextContent('仅看当前');
    expect(root).toHaveTextContent('更早旁白不应在聚焦态露出');

    // 再次点击切回聚焦窗
    await user.click(toggleBtn);
    expect(root).toHaveAttribute('data-live-mode', 'focus');
    expect(toggleBtn).toHaveTextContent('展开全部');
  });

  it('State B & C: folds completed long task with self-healed failures by default, auto-expands failed tool group, clamps >220px thoughts, and renders footer collapse when >4 nodes', async () => {
    const user = userEvent.setup();
    const longThoughtText = [
      '**核对 Bot 提案与目录基线**\n需要先确认当前工作区是否包含独立的 docs/ 与 design/ 目录，如果缺失则直接检索接口定义，确保字段完全符合后端契约。',
      '**安排只读体检与演示顺序**\n第一步对当前实例做只读状态检查，确认无脏数据干扰；第二步通过 Bridge 发起创建提案卡并保持 pending 状态。',
      '**验证 Mission Control 依赖联动**\n接着创建父子工作项并设置 blocked-by 依赖，完成上游子项后重新拉取树状列表，验证状态流转是否准确无误。',
      '**收尾核验**\n对比所有输出路径与日志，确保无多余残留进程与临时目录。',
    ].join('\n\n');

    const items: TimelineInputItem[] = [
      {
        kind: 'thought',
        id: 'th-1',
        text: '先确认仓库结构',
        durationMs: 4_000,
      },
      {
        kind: 'tool',
        tool: makeTool('r1', {
          name: 'Read',
          title: 'Read',
          subject: 'README.md',
          category: 'read',
        }),
      },
      {
        kind: 'tool',
        tool: makeTool('r2', {
          name: 'Read',
          title: 'Read',
          subject: 'idl/session.proto',
          category: 'read',
        }),
      },
      { kind: 'commentary', id: 'cm-1', text: '阶段一已完成基线确认。' },
      { kind: 'thought', id: 'th-2', text: longThoughtText, durationMs: 9_000 },
      {
        kind: 'tool',
        tool: makeTool('b-fail-1', {
          subject: 'ls docs',
          failed: true,
          exitCode: 1,
        }),
      },
      {
        kind: 'tool',
        tool: makeTool('b-ok-1', { subject: 'grep -n offer server/' }),
      },
      { kind: 'commentary', id: 'cm-2', text: '阶段二已完成接口定位。' },
    ];

    const model = buildTimelineModel(items, {
      live: false,
      durationMs: 134_000,
      runStatus: 'completed',
      hasFinalAnswer: true,
    });

    renderWithProviders(
      <ProcessTimeline
        sessionId="s-state-bc"
        timelineKey="run:r-long:0"
        model={model}
      />,
    );

    const root = screen.getByTestId('process-trace');
    expect(root).toHaveAttribute('data-timeline-state', 'folded');
    const headerBtn = within(root).getByRole('button');
    expect(headerBtn).toHaveAttribute('aria-expanded', 'false');
    expect(headerBtn).toHaveTextContent('已完成');
    expect(headerBtn).toHaveTextContent('2m 14s');
    expect(headerBtn).toHaveTextContent('2 段思考');
    expect(headerBtn).toHaveTextContent('4 次调用');
    expect(headerBtn).toHaveTextContent('1 项失败');

    // 点击展开 -> 进入状态 C
    await user.click(headerBtn);
    expect(root).toHaveAttribute('data-timeline-state', 'expanded');
    expect(headerBtn).toHaveAttribute('aria-expanded', 'true');

    // 含失败项的命令组默认自动展开，纯成功读文件组保持折叠
    const readGroupBtn = screen.getByRole('button', {
      name: /读取了 2 个文件/,
    });
    const cmdGroupBtn = screen.getByRole('button', { name: /执行了 2 条命令/ });
    expect(readGroupBtn).toHaveAttribute('aria-expanded', 'false');
    expect(cmdGroupBtn).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('exit 1')).toBeInTheDocument();

    // 展开长思考节点 -> 自动限高 + 独立一行“展开全文”按钮 -> 点击切换为“收起”
    const longThoughtTrigger = screen.getByRole('button', { name: /思考.*9s/ });
    await user.click(longThoughtTrigger);
    expect(screen.getByText('核对 Bot 提案与目录基线')).toBeInTheDocument();
    const thoughtBody = screen.getByTestId('thought-body');
    expect(thoughtBody).toHaveAttribute('data-clamped', 'true');
    expect(screen.getByTestId('thought-fade-mask')).toBeInTheDocument();

    const expandFullBtn = screen.getByTestId('thought-expand-full-btn');
    expect(expandFullBtn).toHaveTextContent('展开全文');
    await user.click(expandFullBtn);
    expect(thoughtBody).toHaveAttribute('data-clamped', 'false');
    expect(screen.queryByTestId('thought-fade-mask')).toBeNull();
    expect(expandFullBtn).toHaveTextContent('收起');

    // 超过 4 个节点时底部追加“收起过程”快捷口，点击可一键收起
    const footerCollapse = screen.getByTestId('timeline-footer-collapse');
    expect(footerCollapse).toHaveTextContent('收起过程');
    await user.click(footerCollapse);
    expect(root).toHaveAttribute('data-timeline-state', 'folded');
    expect(headerBtn).toHaveAttribute('aria-expanded', 'false');
  });

  it('State D: renders lightweight 1-line semantic summary in ZH and EN and expands flat 1-level without nested thought/group triggers', async () => {
    const user = userEvent.setup();
    const items: TimelineInputItem[] = [
      {
        kind: 'thought',
        id: 'th-light',
        text: '检查 `DraftView.tsx` 中的 `segmentDraftItems` 排序逻辑。',
        durationMs: 2_000,
      },
      {
        kind: 'tool',
        tool: makeTool('r1', {
          name: 'Read',
          title: 'Read',
          subject: 'DraftView.tsx',
          category: 'read',
        }),
      },
      {
        kind: 'tool',
        tool: makeTool('r2', {
          name: 'Read',
          title: 'Read',
          subject: 'drafts.ts',
          category: 'read',
        }),
      },
    ];
    const model = buildTimelineModel(items, {
      live: false,
      durationMs: 2_200,
      runStatus: 'completed',
      hasFinalAnswer: true,
    });

    const first = renderWithProviders(
      <ProcessTimeline
        sessionId="s-state-d-zh"
        timelineKey="run:r-light-zh:0"
        model={model}
      />,
    );
    const root = screen.getByTestId('process-trace');
    expect(root).toHaveAttribute('data-timeline-state', 'lightweight-folded');
    const trigger = within(root).getByRole('button');
    expect(trigger).toHaveTextContent('已思考 2s');
    expect(trigger).toHaveTextContent('读取了 2 个文件');
    expect(trigger).not.toHaveTextContent('已完成');

    await user.click(trigger);
    expect(root).toHaveAttribute('data-timeline-state', 'lightweight-expanded');
    // 扁平 1 层直出：直接展示思考正文与两条工具行，不套第二层思考触发器或 L2 分组
    expect(
      screen.getByTestId('timeline-lightweight-thought'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('timeline-thought-node')).toBeNull();
    expect(screen.queryByTestId('timeline-tool-group')).toBeNull();
    expect(screen.getAllByTestId('timeline-tool-row')).toHaveLength(2);
    first.unmount();

    // 英文模式精确对齐规格 §4.2
    getPrefsActions().setLocale('en');
    renderWithProviders(
      <ProcessTimeline
        sessionId="s-state-d-en"
        timelineKey="run:r-light-en:0"
        model={model}
      />,
    );
    const enTrigger = within(screen.getByTestId('process-trace')).getByRole(
      'button',
    );
    expect(enTrigger).toHaveTextContent('Thought for 2s');
    expect(enTrigger).toHaveTextContent('Read 2 files');
    expect(enTrigger.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('preserves user manual expansion from live DraftView into completed TurnView and collapses automatically when not manually expanded', async () => {
    const user = userEvent.setup();
    const runId = '7'.padStart(32, '0');
    const liveDraft: StreamBuffer = {
      id: 1,
      runId,
      ended: false,
      baseline: 2,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '第一段思考' },
        {
          kind: 'tool',
          callId: 'c1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'pnpm typecheck',
          outputSummary: 'ok',
          outcome: 'ok',
          startedAt: '2026-12-18T10:00:00Z',
          finishedAt: '2026-12-18T10:00:01Z',
        },
        { kind: 'text', itemIndex: 0, text: '中间阶段旁白' },
        {
          kind: 'tool',
          callId: 'c2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'pnpm test',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:02Z',
          finishedAt: null,
        },
      ],
    };

    const runningRecords = new RecordBuilder('s-handoff')
      .owner('跑一遍检查', 1)
      .runStarted()
      .build();

    // 手动重写 run_id 以匹配 liveDraft.runId
    const withRunId = (recs: RecordLine[]): RecordLine[] =>
      recs.map((line): RecordLine => {
        if (line.kind === 'run.started') {
          return { ...line, data: { ...line.data, run_id: runId } };
        }
        if (line.kind === 'run.ended') {
          return { ...line, data: { ...line.data, run_id: runId } };
        }
        if (line.kind === 'item') {
          return {
            ...line,
            data: { ...line.data, meta: { ...line.data.meta, run_id: runId } },
          };
        }
        return line;
      });

    const finishedRecords = withRunId(
      new RecordBuilder('s-handoff')
        .owner('跑一遍检查', 1)
        .runStarted()
        .reasoning('第一段思考')
        .calls({ id: 'c1', name: 'bash', args: { command: 'pnpm typecheck' } })
        .result('c1', 'ok', { stdout: 'ok', stderr: '', exit_code: 0 })
        .text('中间阶段旁白')
        .calls({ id: 'c2', name: 'bash', args: { command: 'pnpm test' } })
        .result('c2', 'ok', { stdout: 'ok', stderr: '', exit_code: 0 })
        .text('全部检查通过。')
        .runEnded()
        .build(),
    );

    let setPhase!: (done: boolean) => void;
    function HandoffHarness({ sessionId }: { sessionId: string }) {
      const [done, setDone] = useState(false);
      setPhase = setDone;
      return (
        <Transcript
          sessionId={sessionId}
          transcript={loaded(
            done ? finishedRecords : withRunId(runningRecords),
          )}
          outgoing={[]}
          runningRunId={done ? null : runId}
          drafts={done ? [{ ...liveDraft, ended: true }] : [liveDraft]}
        />
      );
    }

    // 场景 1：运行中手动点击“展开全部” -> 完成后保持展开，不被强行抢关
    const viewExpanded = renderWithProviders(
      <HandoffHarness sessionId="s-handoff-keep-open" />,
    );
    await user.click(screen.getByTestId('timeline-live-toggle'));
    expect(screen.getByTestId('process-trace')).toHaveAttribute(
      'data-live-mode',
      'all',
    );
    act(() => {
      setPhase(true);
    });
    expect(screen.getByTestId('process-trace')).toHaveAttribute(
      'data-timeline-state',
      'expanded',
    );
    expect(screen.getByText('全部检查通过。')).toBeInTheDocument();
    viewExpanded.unmount();

    // 场景 2：运行中未手动展开 -> 完成后自动收敛为折叠单行（状态 B）
    renderWithProviders(<HandoffHarness sessionId="s-handoff-auto-fold" />);
    expect(screen.getByTestId('process-trace')).toHaveAttribute(
      'data-live-mode',
      'focus',
    );
    act(() => {
      setPhase(true);
    });
    expect(screen.getByTestId('process-trace')).toHaveAttribute(
      'data-timeline-state',
      'folded',
    );
    expect(screen.getByText('全部检查通过。')).toBeInTheDocument();
  });

  it('never swallows interactive anchors (BotCreateOfferCard & ApprovalCallCard) into collapsed ProcessTimeline', () => {
    const records: RecordLine[] = [
      ...new RecordBuilder('s-anchor-ui')
        .owner('发一个 Bot 创建提案并执行受控命令', 1)
        .runStarted()
        .reasoning('先读取项目配置')
        .calls({ id: 'r1', name: 'read', args: { file_path: 'README.md' } })
        .result('r1', 'ok')
        .build(),
      {
        seq: 100,
        kind: 'system.notice',
        data: {
          code: 'bot.create_offer',
          text: 'Offer bot release-notes',
          metadata: {
            offer_id: 'offer_anchor_1',
            proposer_bot_id: 'bot_dev',
            proposer_bot_name: 'developer',
            status: 'pending',
            offered_at: '2026-12-18T10:00:05Z',
            proposal: {
              name: 'release-notes',
              role: 'Release Notes Writer',
              initial_soul: 'Write concise release notes.',
            },
          },
        },
      },
      ...new RecordBuilder('s-anchor-ui')
        .calls({ id: 'apr-1', name: 'bash', args: { command: 'rm -rf tmp' } })
        .result('apr-1', 'waiting', { approval_id: 88 })
        .reasoning('继续收尾')
        .calls({ id: 'r2', name: 'read', args: { file_path: 'package.json' } })
        .result('r2', 'ok')
        .text('提案和审批均已就绪。')
        .runEnded()
        .build()
        .map((r, idx) => ({ ...r, seq: 101 + idx })),
    ];

    renderWithProviders(
      <Transcript
        sessionId="s-anchor-ui"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId={null}
      />,
    );

    // 交互锚点直接留在主信息流中，不被吞进折叠时间线
    expect(screen.getByTestId('bot-create-offer-card')).toBeInTheDocument();
    expect(screen.getByRole('group', { name: '审批 #88' })).toBeInTheDocument();
    expect(screen.getByText('提案和审批均已就绪。')).toBeInTheDocument();
    // 锚点前后自然切分为两段独立 ProcessTimeline
    expect(screen.getAllByTestId('process-trace')).toHaveLength(2);
  });
});
