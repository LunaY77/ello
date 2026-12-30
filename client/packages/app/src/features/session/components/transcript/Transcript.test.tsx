import { act, fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

const stepViewRenderCounts = new Map<string, number>();

vi.mock('./StepView', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./StepView')>();
  const OriginalStepView = actual.StepView;
  const WrappedStepView = (
    props: React.ComponentProps<typeof OriginalStepView>,
  ) => {
    const key = props.step.key;
    stepViewRenderCounts.set(key, (stepViewRenderCounts.get(key) ?? 0) + 1);
    return <OriginalStepView {...props} />;
  };
  return {
    ...actual,
    StepView: WrappedStepView,
  };
});

import { parseUnifiedDiffPatch } from '../../model/diff';
import {
  buildDraftTimelineSegments,
  buildTimelineModel,
} from '../../model/process-timeline';
import { buildSteps } from '../../model/steps';
import { toolView, type ToolCall } from '../../model/tool-view';
import type { TranscriptState as TranscriptData } from '../../model/use-transcript';
import { DiffView } from '../tools/DiffView';

import { AssistantItemRefChip } from './AssistantRefChip';
import { RunStart } from './Blocks';
import { ChangedFilesCard } from './ChangedFilesCard';
import { DraftView } from './DraftView';
import { ProcessTimeline } from './ProcessTimeline';
import { ReplyQuoteBar } from './ReplyQuoteBar';
import { RunErrorCard } from './RunErrorCard';
import { Transcript } from './Transcript';
import {
  formatAwaitingCommandSummary,
  type ProcessNoiseLevel,
} from './transcript-state';
import { TurnRail } from './TurnRail';

import { HarnessIcon } from '@/components/bot-avatar';
import { PaneActiveContext } from '@/components/layouts';
import { SideQuestionFoldRow } from '@/features/workspace-panel';
import type { RecordLine } from '@/lib/api';
import { childStatusText, type ChildStatus } from '@/lib/delegation';
import { composeSubmissionWithBrowserComments } from '@/lib/desktop';
import { getConnectionActions, type Outgoing } from '@/store/connection';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  flushStreamBufferQueue,
  getStreamBufferActions,
  type StreamBuffer,
  type StreamRunError,
  type StreamToolItem,
} from '@/store/stream-buffer';
import { getWorkbenchState, resetWorkbenchState } from '@/store/workbench';
import { demoRecords, RecordBuilder } from '@/testing/record-builder';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function loaded(
  records: readonly RecordLine[],
  patch: Partial<TranscriptData> = {},
): TranscriptData {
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
    ...patch,
  };
}

const show = (
  records: readonly RecordLine[],
  options: {
    outgoing?: Outgoing[];
    running?: string | null;
    noiseLevel?: ProcessNoiseLevel;
    patch?: Partial<TranscriptData>;
  } = {},
) =>
  renderWithProviders(
    <Transcript
      sessionId="s-demo"
      transcript={loaded(records, options.patch)}
      outgoing={options.outgoing ?? []}
      runningRunId={options.running ?? null}
      noiseLevel={options.noiseLevel ?? 'show_all'}
    />,
  );

describe('Transcript', () => {
  it('shows the owner message, defaults completed ProcessTrace collapsed, and expands edits with a diff on click', async () => {
    const user = userEvent.setup();
    show(demoRecords());
    const log = screen.getByRole('log', { name: '对话' });
    expect(
      within(log).getByText(/看看 auth\.py 里 token 过期/),
    ).toBeInTheDocument();
    // 事件头不显示。
    expect(log).not.toHaveTextContent('<event');
    // 已完成无错 4 步轮次默认折叠（状态 B），展开后进入状态 C（读折叠、编辑默认展开 diff、思考单行折叠）。
    const traceToggle = within(screen.getByTestId('process-trace')).getByRole(
      'button',
    );
    expect(traceToggle).toHaveAttribute('aria-expanded', 'false');
    await user.click(traceToggle);
    expect(screen.getByRole('button', { name: /^read/ })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    expect(screen.getByRole('button', { name: /^edit/ })).toHaveAttribute(
      'aria-expanded',
      'true',
    );
    expect(screen.getByText(/@@ -18,3 \+18,3 @@/)).toBeInTheDocument();
    expect(
      within(screen.getByTestId('timeline-thought-node')).getByRole('button'),
    ).toHaveAttribute('aria-expanded', 'false');
  });

  it('never shows encrypted reasoning', () => {
    show(new RecordBuilder().reasoning('', 'gAAAA-secret').build());
    expect(document.body).not.toHaveTextContent('gAAAA');
    expect(screen.queryByRole('button', { name: /思考/ })).toBeNull();
  });

  it('shows other events as cards, distinct from owner messages', () => {
    show(
      new RecordBuilder()
        .runStarted()
        .event('timer.due', '提醒我回邮件\n[schedule] 每日简报', 1)
        .text('好的')
        .runEnded()
        .runStarted()
        .event(
          'delegation.done',
          '[delegation call_1 worker completed]\n归档好了',
          2,
        )
        .build(),
    );
    const timer = screen.getByRole('region', { name: '周期日程「每日简报」' });
    expect(timer).toHaveTextContent('提醒我回邮件');
    expect(timer).not.toHaveTextContent('[schedule]');
    expect(
      screen.getByRole('region', { name: 'worker 已完成' }),
    ).toHaveTextContent('归档好了');
  });

  it('builds event cards from meta.event when the shell gives it', () => {
    show(
      new RecordBuilder()
        .runStarted()
        // 文字里的事件头和正文都与 payload 不同：以 payload 为准。
        .event('timer.due', '[schedule] 文字里的名字\n文字里的正文', 1, {
          timer_id: 3,
          timer_kind: 'schedule',
          name: '早间简报',
          prompt: '看看今天的日程',
          previous: [],
        })
        .build(),
    );
    const card = screen.getByRole('region', { name: '周期日程「早间简报」' });
    expect(card).toHaveTextContent('看看今天的日程');
    expect(card).not.toHaveTextContent('文字里');
  });

  it('shows a failed run with its code and other endings as notes', () => {
    show(
      new RecordBuilder()
        .runStarted()
        .owner('hi', 1)
        .runEnded('failed', {
          code: 'common.upstream_rate_limited',
          message: 'rate limited',
        })
        .runStarted()
        .runEnded('cancelled')
        .runStarted()
        .runEnded('interrupted')
        .build(),
    );
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('rate limited');
    expect(alert).toHaveTextContent('common.upstream_rate_limited');
    expect(screen.getByText(/任务已取消/)).toBeInTheDocument();
    expect(screen.getByText(/任务被服务重启打断/)).toBeInTheDocument();
  });

  it('expands failed bash output and marks interrupted calls', async () => {
    const user = userEvent.setup();
    show(
      new RecordBuilder()
        .runStarted()
        .calls(
          { id: 'b1', name: 'bash', args: { command: 'pytest' } },
          { id: 'b2', name: 'send_message', args: { text: '提醒' } },
        )
        .result('b1', 'failed', {
          exit_code: 1,
          stdout: '1 failed',
          stderr: 'boom',
        })
        .result(
          'b2',
          'Session interrupted; the tool call may or may not have run.',
          undefined,
          'failed',
        )
        .build(),
    );
    const traceToggle = within(screen.getByTestId('process-trace')).getByRole(
      'button',
    );
    await user.click(traceToggle);
    expect(screen.getByRole('button', { name: /^bash/ })).toHaveAttribute(
      'aria-expanded',
      'true',
    );
    expect(screen.getByText('boom')).toBeInTheDocument();
    expect(screen.getByText('被打断')).toBeInTheDocument();
  });

  it('shows the activity line while running and pending messages after the steps', () => {
    show(new RecordBuilder().runStarted().owner('第一句', 1).build(), {
      running: '1'.padStart(32, '0'),
      outgoing: [
        {
          clientId: 'c1',
          sessionId: 's-demo',
          text: '补充一句',
          attachments: [],
          status: 'queued',
          inputId: 'in-2',
          error: null,
          createdAt: 0,
        },
      ],
    });
    expect(screen.getByText('补充一句')).toBeInTheDocument();
    expect(screen.getByText('已送达，等待处理')).toBeInTheDocument();
    expect(screen.getAllByText(/运行中/).length).toBeGreaterThan(0);
  });

  it('offers older records when there are more', () => {
    show(new RecordBuilder().text('后面的').build(), {
      patch: { hasMoreBefore: true, firstSeq: 300 },
    });
    expect(
      screen.getByRole('button', { name: '加载更早的记录' }),
    ).toBeInTheDocument();
  });

  it('says so when the session has no records yet', () => {
    show([]);
    expect(screen.getByText('这个会话还没有记录。')).toBeInTheDocument();
  });

  it('supports frameless 3-level progressive disclosure: L1 Worked -> L2 Ran 4 commands -> L3 output', async () => {
    const user = userEvent.setup();
    show(
      new RecordBuilder('s-3level')
        .runStarted()
        .owner('运行全部检查', 1)
        .calls(
          { id: 'b1', name: 'bash', args: { command: 'pnpm typecheck' } },
          { id: 'b2', name: 'bash', args: { command: 'pnpm test' } },
          { id: 'b3', name: 'bash', args: { command: 'pnpm lint' } },
          { id: 'b4', name: 'bash', args: { command: 'pnpm build' } },
        )
        .result('b1', 'ok', { stdout: 'tsc ok\n', stderr: '', exit_code: 0 })
        .result('b2', 'ok', { stdout: 'vitest ok\n', stderr: '', exit_code: 0 })
        .result('b3', 'ok', { stdout: 'eslint ok\n', stderr: '', exit_code: 0 })
        .result('b4', 'ok', { stdout: 'vite ok\n', stderr: '', exit_code: 0 })
        .text('全部通过。')
        .runEnded()
        .build(),
    );

    // L1 collapsed by default on completed long turns (State B)
    const l1Btn = screen.getByRole('button', { name: /已完成/ });
    expect(l1Btn).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.queryByRole('button', { name: /执行了 4 条命令/ }),
    ).toBeNull();

    // Expand L1 -> L2 local group summary visible (State C)
    await user.click(l1Btn);
    const l2Btn = screen.getByRole('button', { name: /执行了 4 条命令/ });
    expect(l2Btn).toHaveAttribute('aria-expanded', 'false');

    // Expand L2 -> individual commands visible -> expand L3 output
    await user.click(l2Btn);
    const firstCmd = screen.getByRole('button', { name: /pnpm typecheck/ });
    await user.click(firstCmd);
    expect(screen.getByText('tsc ok')).toBeInTheDocument();
  });

  it('filters routine successful steps in Hide successful and Zen modes while NEVER hiding errors or pending approvals', () => {
    const records = new RecordBuilder('s-noise')
      .runStarted()
      .owner('检查并执行命令', 1)
      .calls(
        { id: 'ok-r', name: 'read', args: { file_path: 'README.md' } },
        { id: 'fail-b', name: 'bash', args: { command: 'pytest' } },
        { id: 'apr-b', name: 'bash', args: { command: 'rm -rf tmp' } },
      )
      .result('ok-r', 'ok', {
        path: 'README.md',
        start_line: 1,
        num_lines: 10,
        total_lines: 10,
      })
      .result(
        'fail-b',
        '1 failed',
        { code: 'ERR', message: '1 failed' },
        'failed',
      )
      .result('apr-b', 'waiting', { approval_id: 77 })
      .text('需要你确认危险命令并修复失败用例。')
      .runEnded('failed', {
        code: 'common.upstream_rate_limited',
        message: 'rate limited',
      })
      .build();

    const { unmount } = show(records, { noiseLevel: 'hide_successful' });
    expect(screen.queryByText('README.md')).toBeNull();
    expect(
      screen.getByTestId('process-trace-expand-summary'),
    ).toHaveTextContent(/已完成 \d+ 步操作/);
    expect(screen.getByRole('button', { name: /pytest/ })).toBeInTheDocument();
    expect(screen.getByRole('group', { name: '审批 #77' })).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent(
      'common.upstream_rate_limited',
    );
    unmount();

    show(records, { noiseLevel: 'zen' });
    expect(screen.queryByText('README.md')).toBeNull();
    expect(screen.getByRole('button', { name: /pytest/ })).toBeInTheDocument();
    expect(screen.getByRole('group', { name: '审批 #77' })).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent(
      'common.upstream_rate_limited',
    );
    expect(
      screen.getByText('需要你确认危险命令并修复失败用例。'),
    ).toBeInTheDocument();
  });

  it('renders vertical TurnRail for multi-turn transcripts and ReplyQuoteBar interactions', async () => {
    const user = userEvent.setup();
    show(
      new RecordBuilder('s-rail')
        .runStarted()
        .owner('第一轮问题', 1)
        .text('第一轮回答')
        .runEnded()
        .runStarted()
        .owner('第二轮问题', 2)
        .text('第二轮回答')
        .runEnded()
        .build(),
    );

    const rail = screen.getByTestId('turn-rail');
    const ticks = within(rail).getAllByRole('button');
    expect(ticks).toHaveLength(2);
    expect(rail).not.toHaveTextContent('第 1 / 2 轮');
    expect(ticks[0]).toHaveAttribute('aria-label', '第一轮问题');
    expect(ticks[1]).toHaveAttribute('aria-label', '第二轮问题');
    const secondTick = ticks[1];
    if (!secondTick) throw new Error('expected second rail tick');
    await user.hover(secondTick);
    const previewCard = screen.getByTestId('turn-rail-preview-card');
    expect(previewCard).toHaveTextContent('第二轮问题');
    expect(previewCard).toHaveTextContent('第二轮回答');
    await user.click(secondTick);
    expect(secondTick).toHaveAttribute('aria-current', 'step');

    const onJump = vi.fn();
    const onClear = vi.fn();
    renderWithProviders(
      <ReplyQuoteBar
        quote={{
          nodeId: 'nd_seq_4',
          stepKey: 'r:4:0',
          seq: 4,
          excerpt: '短摘录…',
          fullText: '短摘录加上完整的长段回复正文内容用于展开校验。',
          authorLabel: '@dev-lead',
        }}
        onJumpToSource={onJump}
        onClear={onClear}
      />,
    );

    await user.click(screen.getByRole('button', { name: /短摘录…/ }));
    expect(onJump).toHaveBeenCalledWith('r:4:0');
    await user.click(screen.getByRole('button', { name: '展开全文' }));
    expect(
      screen.getByText('短摘录加上完整的长段回复正文内容用于展开校验。'),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '取消引用' }));
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it('localizes ProcessTrace tool status labels in English and renders SideQuestionFoldRow conclusion cleanly', async () => {
    getPrefsActions().setLocale('en');
    try {
      const user = userEvent.setup();
      show(
        new RecordBuilder('s-en-trace')
          .runStarted()
          .owner('Run tests', 1)
          .calls({ id: 't-en-1', name: 'bash', args: { command: 'pytest -q' } })
          .result('t-en-1', '12 passed')
          .text('All tests passed.')
          .runEnded()
          .build(),
      );

      await user.click(
        within(screen.getByTestId('process-trace')).getByRole('button'),
      );
      expect(screen.getByLabelText('Done')).toBeInTheDocument();
      expect(screen.queryByLabelText('完成')).toBeNull();

      renderWithProviders(
        <SideQuestionFoldRow
          data={{
            id: 'fork-1',
            tabId: 'fork-1',
            question: 'ACL Check',
            status: 'merged',
            conclusionSummary: 'Safe to merge without mutating prefix.',
            turnCount: 1,
          }}
          onOpen={vi.fn()}
        />,
      );

      const notice = screen.getByTestId('side-question-fold-row-fork-1');
      expect(notice).toHaveTextContent('ACL Check');
      expect(notice).toHaveTextContent(
        'Safe to merge without mutating prefix.',
      );
    } finally {
      getPrefsActions().setLocale('zh-CN');
    }
  });

  it('keeps browser comments Popover open and deduplicates bubbles when PendingMessage hands off to persisted owner record', async () => {
    const user = userEvent.setup();
    const composed = composeSubmissionWithBrowserComments(
      '请按这两条网页批注优化界面',
      [],
      [
        {
          id: 'bcmt_1',
          url: 'http://localhost:5173',
          pageTitle: 'Local Dev',
          tagName: 'button',
          cssSelector: 'button#cta',
          textSnippet: 'Start',
          comment: '对齐按钮',
          createdAt: '2026-12-03T10:00:00.000Z',
        },
        {
          id: 'bcmt_2',
          url: 'https://www.baidu.com/',
          pageTitle: '百度一下，你就知道',
          tagName: 'input',
          cssSelector: '#su',
          textSnippet: '百度一下',
          comment: '圆角改成 8px',
          createdAt: '2026-12-03T10:01:00.000Z',
        },
      ],
    );

    const pendingItem: Outgoing = {
      clientId: 'cid-browser-comments-1',
      sessionId: 's-demo',
      text: composed.text,
      attachments: [],
      status: 'sending',
      inputId: null,
      error: null,
      createdAt: 1,
    };

    const initialRecords = new RecordBuilder('s-demo').runStarted().build();
    let updateState!: (next: {
      records: readonly RecordLine[];
      outgoing: Outgoing[];
    }) => void;

    function HandoffHarness() {
      const [state, setState] = useState<{
        records: readonly RecordLine[];
        outgoing: Outgoing[];
      }>({
        records: initialRecords,
        outgoing: [pendingItem],
      });
      updateState = setState;
      return (
        <Transcript
          sessionId="s-demo"
          transcript={loaded(state.records)}
          outgoing={state.outgoing}
          runningRunId={null}
          noiseLevel="show_all"
        />
      );
    }

    renderWithProviders(<HandoffHarness />);

    const pendingBubble = screen.getByTestId('user-message');
    expect(pendingBubble).toHaveAttribute('data-pending', 'true');
    await user.click(
      within(pendingBubble).getByTestId(
        'user-message-browser-comments-trigger',
      ),
    );

    const popoverBeforeHandoff = await screen.findByTestId(
      'browser-comments-popover',
    );
    expect(
      within(popoverBeforeHandoff).getAllByTestId('browser-comment-site-group'),
    ).toHaveLength(2);

    // 服务端 202 受理并拉回持久化记录（RecordBuilder.owner(text, 7) -> input_id = 'event:7'）
    const persistedRecords = new RecordBuilder('s-demo')
      .runStarted()
      .owner(composed.text, 7)
      .build();

    // 即使在 useEffect(confirmDelivered) 清理 outgoing 之前的同一帧，也不应出现重复气泡，且 Popover 保持展开
    const queuedItem: Outgoing = {
      ...pendingItem,
      status: 'queued',
      inputId: 'event:7',
    };
    act(() => {
      getConnectionActions().putOutgoing(pendingItem);
      getConnectionActions().outgoingAccepted(
        pendingItem.clientId,
        'event:7',
        's-demo',
      );
      updateState({ records: persistedRecords, outgoing: [queuedItem] });
    });
    expect(screen.getAllByTestId('user-message')).toHaveLength(1);
    expect(screen.getByTestId('user-message')).toHaveAttribute(
      'data-pending',
      'false',
    );

    // 交接完成后 outgoing 为空，Popover 仍保持展开且包含 2 个站点分组
    act(() => {
      updateState({ records: persistedRecords, outgoing: [] });
    });
    const popoverAfterHandoff = screen.getByTestId('browser-comments-popover');
    expect(
      within(popoverAfterHandoff).getAllByTestId('browser-comment-site-group'),
    ).toHaveLength(2);
    expect(
      within(popoverAfterHandoff).queryAllByTestId('browser-comment-edit-btn'),
    ).toHaveLength(0);
  });

  it('renders RunErrorCard and exits running state when an unpersisted SSE error fails a run', () => {
    getPrefsActions().setLocale('zh-CN');
    const runId = '1'.padStart(32, '0');
    const records = new RecordBuilder('s-fail')
      .runStarted()
      .owner('执行全权限命令', 1)
      .build();
    const runErrors: StreamRunError[] = [
      {
        runId,
        code: 'common.internal_error',
        message:
          'full_access mode requires ExecutionBoundary.allow_full_access=True.',
        origin: 'system',
        retryable: false,
        traceId: '4bf92f3577b34da6a3ce929d0e0e4736',
        at: '2026-12-11T10:21:00.000Z',
        seq: 12,
      },
    ];

    renderWithProviders(
      <Transcript
        sessionId="s-fail"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId={null}
        runErrors={runErrors}
      />,
    );

    const card = screen.getByTestId('run-error-card');
    expect(card).toHaveTextContent('任务失败');
    expect(card).toHaveTextContent('common.internal_error');
    expect(screen.getByTestId('run-error-origin')).toHaveTextContent(
      '本机服务',
    );
    expect(screen.getByTestId('run-error-trace-anchor')).toHaveAttribute(
      'title',
      '4bf92f3577b34da6a3ce929d0e0e4736',
    );
    expect(card).toHaveTextContent(
      'full_access mode requires ExecutionBoundary.allow_full_access=True.',
    );
    // runningRunId 为 null 时绝不能卡在“运行中”
    expect(screen.queryByText(/运行中/)).toBeNull();
  });

  it('shows live multi-tool trace during streaming and keeps thinking block above text before and after completion', () => {
    getPrefsActions().setLocale('zh-CN');
    const runId = '1'.padStart(32, '0');
    const liveDraft: StreamBuffer = {
      id: 1,
      runId,
      ended: false,
      baseline: 2,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '先检查代码库结构' },
        {
          kind: 'tool',
          callId: 't1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git status -sb',
          outputSummary: 'clean',
          outcome: 'ok',
          startedAt: '2026-12-11T10:22:00.000Z',
          finishedAt: '2026-12-11T10:22:01.000Z',
        },
        {
          kind: 'tool',
          callId: 't2',
          name: 'Read',
          displayTitle: 'Read',
          argumentsSummary: 'src/store/stream-buffer.ts',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-11T10:22:02.000Z',
          finishedAt: null,
        },
        { kind: 'text', itemIndex: 0, text: '正在定位问题根因。' },
      ],
    };

    const recordsWhileRunning = new RecordBuilder('s-live')
      .runStarted()
      .owner('帮我排查问题', 1)
      .build();

    let updateView!: (next: {
      records: RecordLine[];
      runningRunId: string | null;
      drafts: StreamBuffer[];
    }) => void;

    function LiveHarness() {
      const [state, setState] = useState<{
        records: RecordLine[];
        runningRunId: string | null;
        drafts: StreamBuffer[];
      }>({
        records: recordsWhileRunning,
        runningRunId: runId,
        drafts: [liveDraft],
      });
      updateView = setState;
      return (
        <Transcript
          sessionId="s-live"
          transcript={loaded(state.records)}
          outgoing={[]}
          runningRunId={state.runningRunId}
          drafts={state.drafts}
        />
      );
    }

    renderWithProviders(<LiveHarness />);

    const trace = screen.getByTestId('process-trace');
    expect(trace).toHaveAttribute('data-timeline-state', 'live');
    expect(trace).toHaveTextContent('Bash');
    expect(trace).toHaveTextContent('git status -sb');
    expect(trace).toHaveTextContent('Read');
    expect(trace).toHaveTextContent('src/store/stream-buffer.ts');

    // 流式阶段：统一 ProcessTimeline 位于正在流式输出的最终正文上方（结构同构）
    const draftGroup = screen.getByRole('group', { name: '正在输出的回答' });
    const thinkingLive = within(draftGroup).getByTestId(
      'timeline-live-thought',
    );
    const finalStreaming = within(draftGroup).getByText(
      (_, node) =>
        node?.tagName === 'P' &&
        node.textContent.trim() === '正在定位问题根因。',
    );
    expect(
      Boolean(
        thinkingLive.compareDocumentPosition(finalStreaming) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      Boolean(
        trace.compareDocumentPosition(finalStreaming) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    // 落盘完成后：ProcessTimeline 仍稳定在最终正文上方，绝不跳到正文底部
    const finishedRecords = new RecordBuilder('s-live')
      .runStarted()
      .owner('帮我排查问题', 1)
      .reasoning('先检查代码库结构')
      .text('已完成定位与修复。')
      .runEnded()
      .build();

    act(() => {
      updateView({
        records: finishedRecords,
        runningRunId: null,
        drafts: [{ ...liveDraft, ended: true }],
      });
    });

    const processTimeline = screen.getByTestId('process-trace');
    const finalAnswer = screen.getByText('已完成定位与修复。');
    expect(
      Boolean(
        processTimeline.compareDocumentPosition(finalAnswer) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    // 流式草稿已彻底退场，无残留孤儿草稿
    expect(screen.queryByRole('group', { name: '正在输出的回答' })).toBeNull();
  });

  it('respects English locale without leaking Chinese status labels or common.internal_error summary in Transcript', () => {
    getPrefsActions().setLocale('en');
    const records = new RecordBuilder('s-en')
      .runStarted()
      .owner('Hello', 1)
      .runEnded('failed', {
        code: 'common.internal_error',
        message: 'full_access mode requires allow_full_access=True',
        origin: 'system',
        retryable: false,
        traceId: '4bf92f3577b34da6a3ce929d0e0e4736',
      })
      .build();

    renderWithProviders(
      <Transcript
        sessionId="s-en"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId={null}
      />,
    );

    expect(screen.getByRole('log', { name: 'Transcript' })).toBeInTheDocument();
    const card = screen.getByTestId('run-error-card');
    expect(card).toHaveTextContent('Run failed');
    expect(card).toHaveTextContent('Local service');
    expect(card).toHaveTextContent('Internal server error');
    expect(card).toHaveTextContent(
      'full_access mode requires allow_full_access=True',
    );
    expect(card.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(screen.queryByText(/任务失败|服务内部错误|运行中|开始/)).toBeNull();

    // 恢复默认中文避免影响后续用例
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders RunErrorCard origin badge, /compact hint, retry trigger, and copyable trace anchor', async () => {
    getPrefsActions().setLocale('zh-CN');
    const user = userEvent.setup();
    const onRetry = vi.fn();

    renderWithProviders(
      <RunErrorCard
        errorCode="harness.context_overflow"
        errorMessage="Context window exceeded"
        origin="client"
        retryable={true}
        retryAfterSeconds={10}
        hint="Run /compact to compress history or start a new session."
        traceId="4bf92f3577b34da6a3ce929d0e0e4736"
        onRetry={onRetry}
      />,
    );

    expect(screen.getByTestId('run-error-origin')).toHaveTextContent(
      '用户/配置',
    );
    expect(screen.getByTestId('run-error-hint')).toHaveTextContent('/compact');
    await user.click(screen.getByTestId('run-error-retry'));
    expect(onRetry).toHaveBeenCalledTimes(1);

    const anchor = screen.getByTestId('run-error-trace-anchor');
    expect(anchor).toHaveAttribute('title', '4bf92f3577b34da6a3ce929d0e0e4736');
    expect(anchor).not.toHaveAttribute('aria-label');
    expect(anchor).toHaveTextContent('trace 4bf92f3577b3…');
    await user.click(anchor);
    expect(anchor).toHaveTextContent('已复制');
  });

  it('collapses unknown errorCode long error messages by default and toggles expand/collapse', async () => {
    getPrefsActions().setLocale('en');
    const user = userEvent.setup();
    const longStack = Array.from(
      { length: 8 },
      (_, idx) => `Frame ${idx + 1}: subprocess crashed at line ${idx * 17}`,
    ).join('\n');

    renderWithProviders(
      <RunErrorCard
        errorCode="HARNESS_PROCESS_CRASHED"
        errorMessage={longStack}
        at="2026-12-11T10:25:00.000Z"
      />,
    );

    const detail = screen.getByTestId('run-error-detail');
    expect(detail.className).toContain('line-clamp-4');
    const toggleBtn = screen.getByRole('button', { name: 'Show full error' });
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(toggleBtn).toHaveAttribute('aria-controls', detail.id);

    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'true');
    expect(detail.className).not.toContain('line-clamp-4');

    await user.click(screen.getByRole('button', { name: 'Hide details' }));
    expect(detail.className).toContain('line-clamp-4');

    getPrefsActions().setLocale('zh-CN');
  });

  it('localizes all ChildStatus labels in English and preserves early failed tools in StreamingToolTrace', () => {
    const statuses: ChildStatus[] = [
      'running',
      'waiting_for_user',
      'queued',
      'waiting',
      'completed',
      'failed',
      'cancelled',
      'interrupted',
    ];
    for (const status of statuses) {
      const en = childStatusText(status, 'en');
      const zh = childStatusText(status, 'zh-CN');
      expect(en).toBeTruthy();
      expect(en).not.toMatch(/[\u4e00-\u9fff]/);
      expect(zh).toBeTruthy();
    }

    getPrefsActions().setLocale('en');
    const tools: StreamToolItem[] = Array.from({ length: 10 }, (_, idx) => ({
      kind: 'tool',
      callId: `call-${idx + 1}`,
      name: 'Bash',
      displayTitle: `Tool-${idx + 1}`,
      argumentsSummary: `cmd-${idx + 1}`,
      outputSummary: '',
      outcome: idx === 0 ? 'failed' : idx === 9 ? 'running' : 'ok',
      startedAt: '2026-12-11T10:00:00.000Z',
      finishedAt: idx === 9 ? null : '2026-12-11T10:00:01.000Z',
    }));

    const draftOut = buildDraftTimelineSegments({
      id: 1,
      runId: 'run-preserve-failed',
      ended: false,
      baseline: 0,
      items: tools,
    });
    if (!draftOut.timeline) throw new Error('expected timeline');
    renderWithProviders(
      <ProcessTimeline
        sessionId="s-preserve-failed"
        timelineKey={draftOut.timelineKey}
        model={draftOut.timeline}
      />,
    );
    const trace = screen.getByTestId('process-trace');
    // 早期失败项 Tool-1 与最新运行项 Tool-10 均必须保留在活态聚焦窗中（上限 4 条）
    expect(trace).toHaveTextContent('Tool-1');
    expect(trace).toHaveTextContent('Tool-10');
    expect(screen.getAllByTestId('timeline-tool-row')).toHaveLength(4);

    getPrefsActions().setLocale('zh-CN');
  });

  it('shows olderError with retry button and stops auto-prepend', () => {
    const loadOlder = vi.fn(() => Promise.resolve());
    const records = new RecordBuilder().text('最新消息').build();
    const transcript: TranscriptData = {
      status: 'ready',
      records,
      firstSeq: records[0]?.seq ?? null,
      lastSeq: records.at(-1)?.seq ?? null,
      hasMoreBefore: true,
      loadingOlder: false,
      olderError: { text: '网络超时', code: 'E_NET', detail: null },
      error: null,
      loadOlder,
      reload: () => undefined,
    };
    renderWithProviders(
      <Transcript
        sessionId="s-err"
        transcript={transcript}
        outgoing={[]}
        runningRunId={null}
      />,
    );
    expect(
      screen.getByText(/加载更早的记录失败：网络超时/),
    ).toBeInTheDocument();
    expect(loadOlder).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    expect(loadOlder).toHaveBeenCalledTimes(1);
  });

  it('C18 & C20: DiffView computes dynamic ch gutter width and AssistantItemRefChip opens right panel items tab', async () => {
    const user = userEvent.setup();
    const first = renderWithProviders(
      <DiffView
        path="src/large.ts"
        hunks={[
          {
            old_start: 10240,
            old_lines: 2,
            new_start: 10240,
            new_lines: 2,
            lines: ['-const a = 1;', '+const a = 2;', ' const b = 3;'],
          },
        ]}
      />,
    );
    const diff = screen.getByTestId('diff-view');
    expect(diff).toHaveAttribute('data-gutter-ch', '5');
    expect(screen.getAllByText('10241')).toHaveLength(2);
    first.unmount();

    resetOverlaysState();
    const onSelect = vi.fn();
    renderWithProviders(
      <AssistantItemRefChip
        itemId="item-46"
        number={46}
        title="实现 Batch 5 宿主隔离审批"
        status="needs_you"
        onSelect={onSelect}
      />,
    );

    const chip = screen.getByRole('button', {
      name: '打开工作项 #46：实现 Batch 5 宿主隔离审批',
    });
    expect(chip).toHaveTextContent('#46');
    await user.click(chip);
    expect(getOverlaysState().deck?.itemId).toBe('item-46');
    expect(onSelect).toHaveBeenCalledWith('item-46');
  });

  it('TurnRail hides on <2 turns and renders 2-tier hover card without vertical counter on >=2 turns', async () => {
    const user = userEvent.setup();
    const first = renderWithProviders(
      <TurnRail
        items={[{ key: 't1', entryIndex: 0, turnNumber: 1, preview: '单轮' }]}
        activeIndex={0}
        onJump={() => undefined}
      />,
    );
    expect(screen.queryByTestId('turn-rail')).toBeNull();
    first.unmount();

    const onJump = vi.fn();
    renderWithProviders(
      <TurnRail
        items={[
          {
            key: 't1',
            entryIndex: 0,
            turnNumber: 1,
            preview: '第一轮问题',
            assistantSummary: '这是第一轮的助手摘要文本',
          },
          {
            key: 't2',
            entryIndex: 1,
            turnNumber: 2,
            preview: '第二轮问题',
            assistantSummary: '这是第二轮的助手摘要文本',
          },
        ]}
        activeIndex={0}
        onJump={onJump}
      />,
    );

    const rail = screen.getByTestId('turn-rail');
    expect(rail).not.toHaveTextContent('第 1 / 2 轮');
    const secondTick = screen.getByTestId('turn-rail-tick-1');
    await user.hover(secondTick);
    const card = screen.getByTestId('turn-rail-preview-card');
    expect(card).toHaveTextContent('第二轮问题');
    expect(card).toHaveTextContent('这是第二轮的助手摘要文本');
    await user.click(secondTick);
    expect(onJump).toHaveBeenCalledWith(
      expect.objectContaining({ key: 't2', turnNumber: 2 }),
    );
  });

  it('ChangedFilesCard summarizes counts, folds beyond 5 rows, opens clicked file, and auto-collapses when defaultExpanded flips', async () => {
    const user = userEvent.setup();
    const onOpenFile = vi.fn();
    const files = Array.from({ length: 7 }, (_, i) => ({
      path: `client/packages/app/src/file-${i + 1}.tsx`,
      added: 10 + i,
      deleted: i,
    }));

    const first = renderWithProviders(
      <ChangedFilesCard files={files} onOpenFile={onOpenFile} />,
    );

    const card = screen.getByTestId('changed-files-card');
    expect(card).toHaveTextContent('7 个已修改文件');
    expect(screen.getAllByTestId('changed-file-row')).toHaveLength(5);

    await user.click(screen.getByTestId('changed-files-show-more'));
    expect(screen.getAllByTestId('changed-file-row')).toHaveLength(7);

    const firstRow = screen.getAllByTestId('changed-file-row')[0];
    if (firstRow) {
      await user.click(firstRow);
    }
    expect(onOpenFile).toHaveBeenCalledWith(
      'client/packages/app/src/file-1.tsx',
    );
    first.unmount();

    const singleFile = [
      {
        path: 'src/a.ts',
        changeType: 'modified' as const,
        added: 1,
        deleted: 1,
      },
    ];
    function Harness() {
      const [isLatest, setIsLatest] = useState(true);
      const [, setTick] = useState(0);
      return (
        <div>
          <button
            type="button"
            data-testid="simulate-next-turn"
            onClick={() => {
              setIsLatest(false);
            }}
          >
            next
          </button>
          <button
            type="button"
            data-testid="simulate-noop-rerender"
            onClick={() => {
              setTick((n) => n + 1);
            }}
          >
            tick
          </button>
          <ChangedFilesCard files={singleFile} defaultExpanded={isLatest} />
        </div>
      );
    }

    renderWithProviders(<Harness />);
    const toggle = screen.getByTestId('changed-files-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('changed-file-row')).toBeInTheDocument();

    await user.click(screen.getByTestId('simulate-next-turn'));
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.getByTestId('changed-file-row').closest('.grid')?.className,
    ).toContain('grid-rows-[0fr]');

    await user.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByTestId('changed-file-row').closest('.grid')?.className,
    ).toContain('grid-rows-[1fr]');
    await user.click(screen.getByTestId('simulate-noop-rerender'));
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
  });

  it('ProcessTimeline formats durations in human-readable units and renders lightweight vs long headers cleanly', () => {
    const bashCall: ToolCall = {
      callId: 'c1',
      name: 'Bash',
      arguments: JSON.stringify({ command: 'echo hello' }),
      output: 'hello',
      outcome: 'success',
      metadata: {},
    };
    const view = toolView(bashCall);
    expect(view.builtin?.name).toBe('bash');
    expect(view.subject).toBe('echo hello');

    const makeFourToolsModel = (durationMs: number) =>
      buildTimelineModel(
        Array.from({ length: 4 }, (_, idx) => ({
          kind: 'tool' as const,
          tool: {
            id: `c-${idx}`,
            name: 'Bash',
            title: 'Bash',
            subject: `echo ${idx}`,
            category: 'command' as const,
            status: 'ok' as const,
            failed: false,
            exitCode: 0,
            summary: null,
            diffAdded: null,
            diffDeleted: null,
            persistedCall: bashCall,
          },
        })),
        {
          live: false,
          durationMs,
          runStatus: 'completed',
          hasFinalAnswer: true,
        },
      );

    const first = renderWithProviders(
      <ProcessTimeline
        sessionId="s-dur"
        timelineKey="trace-dur-1"
        model={makeFourToolsModel(18_000)}
      />,
    );
    const toggle = within(screen.getByTestId('process-trace')).getByRole(
      'button',
    );
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(toggle).toHaveTextContent('已完成');
    expect(toggle).toHaveTextContent('18s');
    first.unmount();

    const second = renderWithProviders(
      <ProcessTimeline
        sessionId="s-dur"
        timelineKey="trace-dur-2"
        model={makeFourToolsModel(72_000)}
      />,
    );
    expect(
      within(screen.getByTestId('process-trace')).getByRole('button'),
    ).toHaveTextContent('1m 12s');
    second.unmount();

    renderWithProviders(
      <ProcessTimeline
        sessionId="s-dur"
        timelineKey="trace-dur-3"
        model={makeFourToolsModel(420)}
      />,
    );
    expect(
      within(screen.getByTestId('process-trace')).getByRole('button'),
    ).toHaveTextContent('<1s');
  });

  it('renders turn-scoped ChangedFilesCard with inline DiffView, zero RunStart row, TurnRail AI summary, and unique HarnessIcon mask IDs', async () => {
    const user = userEvent.setup();

    const runStartView = renderWithProviders(
      <RunStart at="2026-12-12T10:00:00.000Z" open={true} />,
    );
    expect(runStartView.container.firstChild).toBeNull();
    runStartView.unmount();

    const iconsView = renderWithProviders(
      <div>
        <HarnessIcon engine="claude" size={16} />
        <HarnessIcon engine="codex" size={16} />
        <HarnessIcon engine="agy" size={16} />
        <HarnessIcon engine="agy" size={16} />
      </div>,
    );
    expect(
      iconsView.container.querySelector('[data-harness-icon="claude"]'),
    ).not.toBeNull();
    expect(
      iconsView.container.querySelector('[data-harness-icon="codex"]'),
    ).not.toBeNull();
    const agyMasks = iconsView.container.querySelectorAll(
      '[data-harness-icon="agy"] mask',
    );
    expect(agyMasks).toHaveLength(2);
    expect(agyMasks[0]?.id).not.toBe(agyMasks[1]?.id);
    iconsView.unmount();

    const parsed = parseUnifiedDiffPatch(
      '--- a/app.ts\n+++ b/app.ts\n@@ -1,2 +1,2 @@\n-const oldVal = 1;\n+const newVal = 2;\n export {};',
    );
    expect(parsed).toHaveLength(1);
    const diffView = renderWithProviders(
      <DiffView path="app.ts" hunks={parsed} />,
    );
    const table = diffView.container.querySelector('table');
    expect(table?.className).toContain('min-w-full');
    expect(table?.className).toContain('w-max');
    const addRow = diffView.container.querySelector('[data-diff-line="add"]');
    const delRow = diffView.container.querySelector('[data-diff-line="del"]');
    expect(addRow?.className).toContain('bg-diff-add-bg');
    expect(delRow?.className).toContain('bg-diff-del-bg');
    diffView.unmount();

    const records: RecordLine[] = [
      {
        seq: 1,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第一轮请创建 hello.ts' }],
          },
          meta: { at: '2026-12-12T10:00:00.000Z', run_id: 'r1' },
        },
      },
      {
        seq: 2,
        kind: 'run.started',
        data: { run_id: 'r1', at: '2026-12-12T10:00:01.000Z' },
      },
      {
        seq: 3,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              {
                type: 'output_text',
                text: '已完成创建 `hello.ts`，并补齐导出函数。\n\n```ts\nexport const hi = () => "hello";\n```',
              },
            ],
          },
          meta: { at: '2026-12-12T10:00:03.000Z', run_id: 'r1' },
        },
      },
      {
        seq: 4,
        kind: 'run.ended',
        data: {
          run_id: 'r1',
          at: '2026-12-12T10:00:04.000Z',
          status: 'completed',
          changed_files: [
            {
              path: 'src/hello.ts',
              change_type: 'added',
              additions: 1,
              deletions: 0,
              patch:
                '--- a/src/hello.ts\n+++ b/src/hello.ts\n@@ -0,0 +1,1 @@\n+export const hi = () => "hello";',
            },
          ],
        } as Extract<RecordLine, { kind: 'run.ended' }>['data'],
      },
      {
        seq: 5,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第二轮仅问答不改文件' }],
          },
          meta: { at: '2026-12-12T10:01:00.000Z', run_id: 'r2' },
        },
      },
      {
        seq: 6,
        kind: 'run.started',
        data: { run_id: 'r2', at: '2026-12-12T10:01:01.000Z' },
      },
      {
        seq: 7,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              {
                type: 'output_text',
                text: '第二轮纯文本回复摘要，不涉及任何文件修改。',
              },
            ],
          },
          meta: { at: '2026-12-12T10:01:02.000Z', run_id: 'r2' },
        },
      },
      {
        seq: 8,
        kind: 'run.ended',
        data: {
          run_id: 'r2',
          at: '2026-12-12T10:01:03.000Z',
          status: 'completed',
        },
      },
    ];

    const built = buildSteps(records);
    const runEnded1 = built.steps.find(
      (s): s is Extract<(typeof built.steps)[number], { kind: 'run.ended' }> =>
        s.kind === 'run.ended' && s.runId === 'r1',
    );
    expect(runEnded1?.changedFiles).toHaveLength(1);
    expect(runEnded1?.changedFiles[0]?.path).toBe('src/hello.ts');

    const transcriptView = renderWithProviders(
      <Transcript
        sessionId="s-transcript-b2"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId={null}
      />,
    );

    expect(screen.getAllByTestId('changed-files-card')).toHaveLength(1);
    await user.click(screen.getByTestId('changed-file-patch-toggle'));
    expect(screen.getByTestId('changed-file-patch-panel')).toBeInTheDocument();

    await user.hover(screen.getByTestId('turn-rail-tick-0'));
    const railCard = screen.getByTestId('turn-rail-preview-card');
    expect(railCard).toHaveTextContent('第一轮请创建 hello.ts');
    expect(screen.getByTestId('turn-rail-assistant-summary')).toHaveTextContent(
      '已完成创建 hello.ts，并补齐导出函数。',
    );
    expect(
      screen.getByTestId('turn-rail-assistant-summary'),
    ).not.toHaveTextContent('export const hi');

    await user.hover(screen.getByTestId('turn-rail-tick-1'));
    expect(screen.getByTestId('turn-rail-assistant-summary')).toHaveTextContent(
      '第二轮纯文本回复摘要，不涉及任何文件修改。',
    );
    transcriptView.unmount();
  });

  it('never renders a cancelled Turn 1 draft below Turn 2 "继续" bubble (retires on run.ended and anchors unpersisted draft to Turn 1)', () => {
    const run1 = '1'.padStart(32, '0');
    const run2 = '2'.padStart(32, '0');

    // Case A: Turn 1 has persisted run.ended('cancelled') -> Turn 1 stale draft retires completely
    const cancelledRecords = new RecordBuilder('s-cancel-continue')
      .owner('帮我调研架构', 1)
      .runStarted()
      .runEnded('cancelled')
      .owner('继续', 2)
      .runStarted()
      .build();
    const staleDraft: StreamBuffer = {
      id: 1,
      runId: run1,
      ended: false,
      baseline: 1,
      items: [{ kind: 'text', itemIndex: 0, text: '第一轮残留草稿文本' }],
    };

    const viewA = renderWithProviders(
      <Transcript
        sessionId="s-cancel-continue"
        transcript={loaded(cancelledRecords)}
        outgoing={[]}
        runningRunId={run2}
        drafts={[staleDraft]}
      />,
    );
    expect(screen.getByText('继续')).toBeInTheDocument();
    expect(screen.queryByText('第一轮残留草稿文本')).toBeNull();
    viewA.unmount();

    // Case B: Turn 1 has NOT yet persisted run.ended, while Turn 2 "继续" already arrived ->
    // Turn 1 draft MUST stay anchored after Turn 1 (strictly BEFORE Turn 2 "继续" in DOM order)
    const unendedTurn1Records = new RecordBuilder('s-anchor-turn1')
      .owner('帮我调研架构', 1)
      .runStarted()
      .owner('继续', 2)
      .runStarted()
      .build();
    const turn1Draft: StreamBuffer = {
      id: 2,
      runId: run1,
      ended: true,
      baseline: 2,
      items: [{ kind: 'text', itemIndex: 0, text: '第一轮锚定产出' }],
    };
    const turn2Draft: StreamBuffer = {
      id: 3,
      runId: run2,
      ended: false,
      baseline: 4,
      items: [{ kind: 'text', itemIndex: 0, text: '第二轮继续输出' }],
    };

    const viewB = renderWithProviders(
      <Transcript
        sessionId="s-anchor-turn1"
        transcript={loaded(unendedTurn1Records)}
        outgoing={[]}
        runningRunId={run2}
        drafts={[turn1Draft, turn2Draft]}
      />,
    );

    const findParagraph = (expected: string) =>
      screen.getByText(
        (_, node) =>
          node?.tagName === 'P' && node.textContent.trim() === expected,
      );

    const turn1DraftNode = findParagraph('第一轮锚定产出');
    const continueNode = screen.getByText('继续');
    const turn2DraftNode = findParagraph('第二轮继续输出');

    // 第一轮草稿严格位于「继续」气泡之前，第二轮草稿位于「继续」气泡之后
    expect(
      turn1DraftNode.compareDocumentPosition(continueNode) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      continueNode.compareDocumentPosition(turn2DraftNode) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    viewB.unmount();
  });

  it('DraftView renders multi-phase interleaved thinking -> commentary -> tool -> thinking -> commentary -> tool -> final text in real arrival order when expanded', async () => {
    const user = userEvent.setup();
    const tool1: StreamToolItem = {
      kind: 'tool',
      callId: 'c-phase-1',
      name: 'Read',
      displayTitle: 'Read AGENTS.md',
      argumentsSummary: 'AGENTS.md',
      outputSummary: 'ok',
      outcome: 'ok',
      startedAt: '2026-12-18T10:00:00Z',
      finishedAt: '2026-12-18T10:00:01Z',
    };
    const tool2: StreamToolItem = {
      kind: 'tool',
      callId: 'c-phase-2',
      name: 'Edit',
      displayTitle: 'Edit App.tsx',
      argumentsSummary: 'App.tsx',
      outputSummary: 'ok',
      outcome: 'ok',
      startedAt: '2026-12-18T10:00:02Z',
      finishedAt: '2026-12-18T10:00:03Z',
    };
    const draft: StreamBuffer = {
      id: 99,
      runId: 'run-interleaved',
      ended: false,
      baseline: 0,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '阶段一思考内容' },
        { kind: 'text', itemIndex: 0, text: '阶段一正文输出' },
        tool1,
        { kind: 'reasoning', itemIndex: 0, text: '阶段二思考内容' },
        { kind: 'text', itemIndex: 0, text: '阶段二正文输出' },
        tool2,
        { kind: 'text', itemIndex: 0, text: '阶段三最终汇总' },
      ],
    };

    const view = renderWithProviders(
      <DraftView sessionId="s-interleaved" draft={draft} />,
    );

    // 活态聚焦态展开全部历史，验证严格真实时序交错（阶段一旁白 -> tool1 -> 阶段二旁白 -> tool2 -> 阶段三终答）
    await user.click(screen.getByTestId('timeline-live-toggle'));

    const findParagraph = (expected: string) =>
      screen.getByText(
        (_, node) =>
          node?.tagName === 'P' && node.textContent.trim() === expected,
      );

    const p1Text = findParagraph('阶段一正文输出');
    const t1Node = screen.getByText('Read AGENTS.md');
    const p2Text = findParagraph('阶段二正文输出');
    const t2Node = screen.getByText('Edit App.tsx');
    const p3Text = findParagraph('阶段三最终汇总');

    expect(
      p1Text.compareDocumentPosition(t1Node) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      t1Node.compareDocumentPosition(p2Text) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      p2Text.compareDocumentPosition(t2Node) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      t2Node.compareDocumentPosition(p3Text) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    view.unmount();
  });

  it('Issue #275: unifies live Turn + active liveDraft into ONE State A ProcessTimeline with single breathing dot, zero interrupted/completed misread, and preserves zen/hide_successful ActivityLine', () => {
    getPrefsActions().setLocale('zh-CN');
    const runId = '1'.padStart(32, '0');

    // 场景 1：已落盘前序步骤（含阶段旁白）+ 活跃 liveDraft（思考 + 运行中工具 + 流式终答）
    const partialRecords = new RecordBuilder('s-275-merged')
      .owner('核对当前分支与工作区', 1)
      .runStarted()
      .reasoning('先确认 git 状态')
      .calls({
        id: 'c-275-1',
        name: 'bash',
        args: { command: 'git status -sb' },
      })
      .result('c-275-1', 'ok', { stdout: 'clean', stderr: '', exit_code: 0 })
      .text('接着查看当前分支与工作区状态。')
      .build();

    const activeDraft: StreamBuffer = {
      id: 275,
      runId,
      ended: false,
      baseline: 1,
      items: [
        { kind: 'reasoning', itemIndex: 1, text: '准备核对远程分支状态' },
        {
          kind: 'tool',
          callId: 'c-275-2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git branch -vv',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:05Z',
          finishedAt: null,
        },
        { kind: 'text', itemIndex: 2, text: '正在输出最终汇总结论。' },
      ],
    };

    const mergedView = renderWithProviders(
      <Transcript
        sessionId="s-275-merged"
        transcript={loaded(partialRecords)}
        outgoing={[]}
        runningRunId={runId}
        drafts={[activeDraft]}
        noiseLevel="show_all"
      />,
    );

    // 唯一 1 个活态 ProcessTimeline + 唯一 1 个蓝色呼吸点
    const traces = screen.getAllByTestId('process-trace');
    expect(traces).toHaveLength(1);
    const firstTrace = traces[0];
    if (!firstTrace) throw new Error('expected merged process-trace');
    expect(firstTrace).toHaveAttribute('data-timeline-state', 'live');
    expect(firstTrace).toHaveTextContent('正在执行');
    expect(firstTrace).toHaveTextContent('2 次调用');
    expect(
      mergedView.container.querySelectorAll('.animate-breathe'),
    ).toHaveLength(1);
    // 零误判「已完成」、零「被打断」、零重复「准备运行」
    expect(screen.queryByText('已完成')).toBeNull();
    expect(screen.queryByText('被打断')).toBeNull();
    expect(screen.queryByText('准备运行')).toBeNull();
    // 阶段旁白归入时间线内部，流式终答位于时间线下方
    const commentaryNode = within(firstTrace).getByTestId(
      'timeline-commentary-node',
    );
    expect(commentaryNode).toHaveTextContent('接着查看当前分支与工作区状态。');
    const streamingFinal = screen.getByText(
      (_, node) =>
        node?.tagName === 'P' &&
        node.textContent.trim() === '正在输出最终汇总结论。',
    );
    expect(
      Boolean(
        firstTrace.compareDocumentPosition(streamingFinal) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    mergedView.unmount();

    // 场景 2：缺 run.started 兜底活态 + 已落盘运行中工具 + 空草稿 -> 仍保持 State A，零「已完成 / 被打断 / 准备运行」
    const fallbackNoStartRecords = new RecordBuilder('s-275-fallback')
      .owner('执行测试套件', 1)
      .runStarted()
      .calls({
        id: 'c-275-run',
        name: 'bash',
        args: { command: 'pnpm test' },
      })
      .build()
      .filter((line) => line.kind !== 'run.started');

    const fallbackView = renderWithProviders(
      <Transcript
        sessionId="s-275-fallback"
        transcript={loaded(fallbackNoStartRecords)}
        outgoing={[]}
        runningRunId={runId}
        drafts={[]}
        noiseLevel="show_all"
      />,
    );

    const fallbackTraces = screen.getAllByTestId('process-trace');
    expect(fallbackTraces).toHaveLength(1);
    expect(fallbackTraces[0]).toHaveAttribute('data-timeline-state', 'live');
    expect(fallbackTraces[0]).toHaveTextContent('正在执行');
    expect(fallbackTraces[0]).toHaveTextContent('执行中');
    expect(
      fallbackView.container.querySelectorAll('.animate-breathe'),
    ).toHaveLength(1);
    expect(
      fallbackView.container.querySelectorAll('.ello-tl-spinner'),
    ).toHaveLength(1);
    expect(screen.queryByText('已完成')).toBeNull();
    expect(screen.queryByText('被打断')).toBeNull();
    expect(screen.queryByText('准备运行')).toBeNull();
    fallbackView.unmount();

    // 场景 3：合流后在 zen 与无可见异常 hide_successful 且尚无终答时，仍保留单行 ActivityLine
    const routineOnlyLiveDraft: StreamBuffer = {
      ...activeDraft,
      id: 276,
      items: activeDraft.items.filter((item) => item.kind !== 'text'),
    };
    const zenView = renderWithProviders(
      <Transcript
        sessionId="s-275-zen"
        transcript={loaded(partialRecords)}
        outgoing={[]}
        runningRunId={runId}
        drafts={[routineOnlyLiveDraft]}
        noiseLevel="zen"
      />,
    );
    expect(screen.queryByTestId('process-trace')).toBeNull();
    expect(screen.getByText('正在输出')).toBeInTheDocument();
    zenView.unmount();

    const hideView = renderWithProviders(
      <Transcript
        sessionId="s-275-hide"
        transcript={loaded(partialRecords)}
        outgoing={[]}
        runningRunId={runId}
        drafts={[routineOnlyLiveDraft]}
        noiseLevel="hide_successful"
      />,
    );
    expect(screen.getByText('正在输出')).toBeInTheDocument();
    hideView.unmount();
  });

  it('PR #276 P1 & P2: deduplicates Stage 1 thoughts/commentary under baseline=null cold-open merge and preserves ProcessTimeline DOM identity across draft flush', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('zh-CN');
    const runId = '1'.padStart(32, '0');

    const startOnlyRecords = new RecordBuilder('s-276-null')
      .owner('冷打开首轮检查', 1)
      .runStarted()
      .build();

    const stage1PersistedRecords = new RecordBuilder('s-276-null')
      .owner('冷打开首轮检查', 1)
      .runStarted()
      .reasoning('阶段一独特思考内容')
      .text('阶段一独特旁白内容')
      .calls({
        id: 'c-null-1',
        name: 'bash',
        args: { command: 'git status -sb' },
      })
      .result('c-null-1', 'ok', { stdout: 'clean', stderr: '', exit_code: 0 })
      .build();

    const stage1OnlyDraft: StreamBuffer = {
      id: 301,
      runId,
      ended: false,
      baseline: null,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '阶段一独特思考内容' },
        { kind: 'text', itemIndex: 0, text: '阶段一独特旁白内容' },
        {
          kind: 'tool',
          callId: 'c-null-1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git status -sb',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:01Z',
          finishedAt: null,
        },
      ],
    };

    const stage2DraftWithNullBaseline: StreamBuffer = {
      ...stage1OnlyDraft,
      items: [
        ...stage1OnlyDraft.items.slice(0, 2),
        {
          kind: 'tool',
          callId: 'c-null-1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git status -sb',
          outputSummary: 'clean',
          outcome: 'ok',
          startedAt: '2026-12-18T10:00:01Z',
          finishedAt: '2026-12-18T10:00:02Z',
        },
        { kind: 'reasoning', itemIndex: 1, text: '阶段二流式思考内容' },
        {
          kind: 'tool',
          callId: 'c-null-2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git branch -vv',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:03Z',
          finishedAt: null,
        },
      ],
    };

    let setPhase!: (next: {
      records: RecordLine[];
      drafts: StreamBuffer[];
    }) => void;

    function ColdOpenHarness() {
      const [state, setState] = useState<{
        records: RecordLine[];
        drafts: StreamBuffer[];
      }>({
        records: startOnlyRecords,
        drafts: [stage1OnlyDraft],
      });
      setPhase = setState;
      return (
        <Transcript
          sessionId="s-276-null"
          transcript={loaded(state.records)}
          outgoing={[]}
          runningRunId={runId}
          drafts={state.drafts}
          noiseLevel="show_all"
        />
      );
    }

    renderWithProviders(<ColdOpenHarness />);
    const initialTraceNode = screen.getByTestId('process-trace');

    // Step 1: 阶段 1 落盘且 tool.finished 短暂刷空 drafts -> ProcessTimeline DOM 实例保持同一节点（零卸载重挂）
    act(() => {
      setPhase({ records: stage1PersistedRecords, drafts: [] });
    });
    expect(screen.getByTestId('process-trace')).toBe(initialTraceNode);

    // Step 2: baseline === null 的阶段 2 草稿携带完整历史到达 -> DOM 实例仍不变，且展开全部后阶段 1 思考/旁白严格仅出现 1 次
    act(() => {
      setPhase({
        records: stage1PersistedRecords,
        drafts: [stage2DraftWithNullBaseline],
      });
    });
    expect(screen.getByTestId('process-trace')).toBe(initialTraceNode);

    await user.click(screen.getByTestId('timeline-live-toggle'));
    const expandedTrace = screen.getByTestId('process-trace');
    expect(expandedTrace).toHaveAttribute('data-live-mode', 'all');
    expect(
      within(expandedTrace).getAllByText('阶段一独特思考内容'),
    ).toHaveLength(1);
    expect(
      within(expandedTrace).getAllByText('阶段一独特旁白内容'),
    ).toHaveLength(1);
    expect(
      within(expandedTrace).getAllByText('阶段二流式思考内容'),
    ).toHaveLength(1);
    expect(
      within(expandedTrace).getAllByTestId('timeline-tool-row'),
    ).toHaveLength(2);
  });

  it('renders work_item_ask_answered and work_item_comment as compact borderless notices instead of raw user bubbles and jumps to work item detail on click', async () => {
    resetWorkbenchState();
    getPrefsActions().setLocale('zh-CN');
    const user = userEvent.setup();
    const records: RecordLine[] = [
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
                text: '[work_item_ask_answered] item=witem_378_a (WI-378a) status=in_progress title="平台选择" comment_id=wicmt_1\nQuestion: 首批发布目标平台？\nSelected options: macOS, Linux',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:00Z',
            input_id: 'wiask:wicmt_1',
            run_id: 'run_coalesced_378',
          },
        },
      },
      {
        seq: 2,
        kind: 'item',
        source_kind: 'work_item_comment',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_comment] item=witem_378_b (WI-378b) status=in_progress title="对比度检查" comment_id=wicmt_2\nUser comment on work item WI-378b ("对比度检查"):\n请同步核对暗色模式下的文字对比度\nAttachments on work item witem_378_b (WI-378b):\n- dark.png (uri: /v1/items/witem_378_b/attachments/dark.png)',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:01Z',
            input_id: 'wicmt:wicmt_2',
            run_id: 'run_coalesced_378',
          },
        },
      },
      {
        seq: 3,
        kind: 'run.started',
        data: {
          run_id: 'run_coalesced_378',
          at: '2026-12-21T08:00:02Z',
        },
      },
      {
        seq: 4,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              { type: 'output_text', text: '收到两项工作项更新，已合并处理。' },
            ],
          },
          meta: { at: '2026-12-21T08:00:05Z', run_id: 'run_coalesced_378' },
        },
      },
      {
        seq: 5,
        kind: 'run.ended',
        data: {
          run_id: 'run_coalesced_378',
          status: 'completed',
          at: '2026-12-21T08:00:06Z',
        },
      },
    ];

    renderWithProviders(
      <Transcript
        sessionId="s-378-notices"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId={null}
      />,
    );

    // Must NOT render raw protocol headers anywhere in the DOM.
    expect(screen.queryByText(/\[work_item_ask_answered\]/)).toBeNull();
    expect(screen.queryByText(/\[work_item_comment\]/)).toBeNull();

    // Ask-answered notice renders compact Orca-style row with hover title and jumps to work item detail on click.
    const askNotice = screen.getByTestId('work-item-ask-answered-notice');
    expect(askNotice).toHaveTextContent('已回答');
    expect(askNotice).toHaveTextContent('首批发布目标平台？');
    const askBtn = within(askNotice).getByRole('button');
    expect(askBtn).toHaveAttribute(
      'title',
      '首批发布目标平台？ → macOS, Linux',
    );
    resetOverlaysState();
    await user.click(askBtn);
    expect(getOverlaysState().deck?.itemId).toBe('witem_378_a');

    // Work item comment notice renders clean comment body + attachment count and jumps on click.
    const commentNotice = screen.getByTestId('work-item-comment-notice');
    expect(commentNotice).toHaveTextContent('工作项留言');
    expect(commentNotice).toHaveTextContent('请同步核对暗色模式下的文字对比度');
    expect(commentNotice).toHaveTextContent('dark.png');
    await user.click(within(commentNotice).getByRole('button'));
    expect(getOverlaysState().deck?.itemId).toBe('witem_378_b');

    // Coalesced notices and the following run.started share ONE single Turn container.
    const turnNodes = document.querySelectorAll('[data-turn-key]');
    expect(turnNodes).toHaveLength(1);
  });

  it('anchors promoted and ready SideQuestionFoldRow strictly after its originating turn rather than sticking to the bottom after later turns arrive', () => {
    getPrefsActions().setLocale('zh-CN');

    const records: RecordLine[] = [
      {
        seq: 1,
        node_id: 'nd_t1_user',
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第一轮问题：设计缓存层' }],
          },
          meta: { at: '2026-12-24T09:00:00Z', run_id: 'run_t1' },
        },
      },
      {
        seq: 2,
        node_id: 'nd_t1_reply',
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              { type: 'output_text', text: '第一轮答复：采用分层缓存。' },
            ],
          },
          meta: { at: '2026-12-24T09:00:01Z', run_id: 'run_t1' },
        },
      },
      {
        seq: 3,
        node_id: 'nd_t1_end',
        kind: 'run.ended',
        data: {
          run_id: 'run_t1',
          status: 'completed',
          at: '2026-12-24T09:00:02Z',
        },
      },
      {
        seq: 4,
        node_id: 'nd_t2_user',
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第二轮问题：补充失效策略' }],
          },
          meta: { at: '2026-12-24T09:01:00Z', run_id: 'run_t2' },
        },
      },
      {
        seq: 5,
        node_id: 'nd_t2_reply',
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              { type: 'output_text', text: '第二轮答复：按版本键失效。' },
            ],
          },
          meta: { at: '2026-12-24T09:01:01Z', run_id: 'run_t2' },
        },
      },
      {
        seq: 6,
        node_id: 'nd_t3_user',
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第三轮问题：压测目标 QPS' }],
          },
          meta: { at: '2026-12-24T09:02:00Z', run_id: 'run_t3' },
        },
      },
      {
        seq: 7,
        node_id: 'nd_t3_reply',
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              { type: 'output_text', text: '第三轮答复：单节点 5k QPS。' },
            ],
          },
          meta: { at: '2026-12-24T09:02:01Z', run_id: 'run_t3' },
        },
      },
    ];

    renderWithProviders(
      <Transcript
        sessionId="s-btw-anchor-order"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId={null}
        sideQuestions={[
          {
            id: 'side_promoted_t1',
            tabId: 'fork:s-btw-anchor-order:side_promoted_t1',
            question: '缓存击穿怎么防？',
            status: 'promoted',
            promotedSessionId: 'side_promoted_t1',
            forkedAtNodeId: 'nd_t1_end',
            anchorSeq: 3,
          },
          {
            id: 'side_unanchored_tail',
            tabId: 'fork:s-btw-anchor-order:tail',
            question: '无锚点兜底旁问',
            status: 'ready',
          },
        ]}
      />,
    );

    const turn1 = screen.getByText('第一轮答复：采用分层缓存。');
    const turn2 = screen.getByText('第二轮问题：补充失效策略');
    const turn3 = screen.getByText('第三轮答复：单节点 5k QPS。');
    const anchoredRow = screen.getByTestId(
      'side-question-fold-row-side_promoted_t1',
    );
    const tailRow = screen.getByTestId(
      'side-question-fold-row-side_unanchored_tail',
    );

    // Anchored fold row MUST appear strictly after Turn 1 and strictly before Turn 2 (never stuck at bottom!)
    expect(
      Boolean(
        turn1.compareDocumentPosition(anchoredRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
    expect(
      Boolean(
        anchoredRow.compareDocumentPosition(turn2) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);

    // Unanchored fallback row still sits cleanly after Turn 3
    expect(
      Boolean(
        turn3.compareDocumentPosition(tailRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      ),
    ).toBe(true);
  });

  it('preserves bottom-follow across keep-alive paneActive false -> true transitions without flashing jump button', () => {
    resetWorkbenchState();
    const records = new RecordBuilder()
      .runStarted()
      .owner('第一条消息', 1)
      .text('第一条回复')
      .runEnded()
      .runStarted()
      .owner('第二条消息', 2)
      .text('最新消息')
      .runEnded()
      .build();

    let scrollHeight = 2000;
    let clientHeight = 500;
    let clientWidth = 800;

    let setPaneActiveExternal: ((next: boolean) => void) | null = null;
    function KeepAliveHost() {
      const [active, setActive] = useState(true);
      setPaneActiveExternal = setActive;
      return (
        <PaneActiveContext.Provider value={active}>
          <Transcript
            sessionId="s-keepalive-scroll"
            transcript={loaded(records)}
            outgoing={[]}
            runningRunId={null}
            noiseLevel="show_all"
          />
        </PaneActiveContext.Provider>
      );
    }

    renderWithProviders(<KeepAliveHost />);
    const scroller = screen.getByRole('log', { name: '对话' });
    Object.defineProperty(scroller, 'scrollHeight', {
      configurable: true,
      get: () => scrollHeight,
    });
    Object.defineProperty(scroller, 'clientHeight', {
      configurable: true,
      get: () => clientHeight,
    });
    Object.defineProperty(scroller, 'clientWidth', {
      configurable: true,
      get: () => clientWidth,
    });

    // 初始处于底部跟随态
    scroller.scrollTop = 1500;
    fireEvent.scroll(scroller);
    expect(screen.queryByRole('button', { name: '滚动到最新内容' })).toBeNull();

    // 切换到 /b/:botId：保活容器失活，浏览器将容器置 w-0 h-0 并夹逼 scrollTop = 0
    act(() => {
      setPaneActiveExternal?.(false);
    });
    clientHeight = 0;
    clientWidth = 0;
    scroller.scrollTop = 0;
    fireEvent.scroll(scroller);
    expect(screen.queryByRole('button', { name: '滚动到最新内容' })).toBeNull();
    expect(getWorkbenchState().scroll['s-keepalive-scroll']).toEqual({
      top: 1500,
      atBottom: true,
    });

    // 切回 /s/:sessionId 且后台高度扩张：立刻恢复贴底且不亮回底按钮
    scrollHeight = 2800;
    clientHeight = 500;
    clientWidth = 800;
    act(() => {
      setPaneActiveExternal?.(true);
    });
    expect(scroller.scrollTop).toBe(2300);
    expect(screen.queryByRole('button', { name: '滚动到最新内容' })).toBeNull();
  });

  it('re-measures newly mounted long messages added while paneActive is false once reactivated and sticks to bottom', () => {
    resetWorkbenchState();
    const initialRecords = new RecordBuilder()
      .runStarted()
      .owner('第一条消息', 1)
      .text('第一条回复')
      .runEnded()
      .build();
    const updatedRecords = new RecordBuilder()
      .runStarted()
      .owner('第一条消息', 1)
      .text('第一条回复')
      .runEnded()
      .runStarted()
      .owner('后台新问题', 2)
      .text('后台产出的超长回复内容')
      .runEnded()
      .build();

    let setPaneActiveExternal: ((next: boolean) => void) | null = null;
    let setRecordsExternal: ((next: RecordLine[]) => void) | null = null;
    let paneActiveFlag = true;
    let scrollHeight = 400;
    let clientHeight = 300;
    let clientWidth = 800;

    // 模拟真实浏览器：保活失活时元素 offsetHeight 归零，激活后第 1 条高 160px、第 2 条长回复真实高 480px（远超 120px 估算值）
    const origOffsetHeight = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      'offsetHeight',
    );
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get(this: HTMLElement) {
        const idx = this.getAttribute('data-index');
        if (idx === '1') return paneActiveFlag ? 480 : 0;
        if (idx === '0') return paneActiveFlag ? 160 : 0;
        return 0;
      },
    });

    try {
      function KeepAliveGrowthHost() {
        const [active, setActive] = useState(true);
        const [recs, setRecs] = useState<RecordLine[]>(initialRecords);
        setPaneActiveExternal = setActive;
        setRecordsExternal = setRecs;
        return (
          <PaneActiveContext.Provider value={active}>
            <Transcript
              sessionId="s-keepalive-remeasure"
              transcript={loaded(recs)}
              outgoing={[]}
              runningRunId={null}
              noiseLevel="show_all"
            />
          </PaneActiveContext.Provider>
        );
      }

      renderWithProviders(<KeepAliveGrowthHost />);
      const scroller = screen.getByRole('log', { name: '对话' });
      Object.defineProperty(scroller, 'scrollHeight', {
        configurable: true,
        get: () => scrollHeight,
      });
      Object.defineProperty(scroller, 'clientHeight', {
        configurable: true,
        get: () => clientHeight,
      });
      Object.defineProperty(scroller, 'clientWidth', {
        configurable: true,
        get: () => clientWidth,
      });

      // 1. 失活保活容器并追加新长回复（在 paneActive === false 期间首次挂载 data-index="1"）
      paneActiveFlag = false;
      clientWidth = 0;
      clientHeight = 0;
      act(() => {
        setPaneActiveExternal?.(false);
      });
      act(() => {
        setRecordsExternal?.(updatedRecords);
      });

      const listContainer =
        scroller.querySelector<HTMLElement>('[data-index="1"]')?.parentElement;
      expect(listContainer).not.toBeNull();
      // 失活期间绝不被 0px 污染，维持已有实测 160px + 新项估算 120px = 280px
      expect(listContainer?.style.height).toBe('280px');

      // 2. 切回激活：新挂载项必须被同步重测为真实高度 480px（总高 160 + 480 = 640px）并贴底
      paneActiveFlag = true;
      clientWidth = 800;
      clientHeight = 300;
      scrollHeight = 640;
      act(() => {
        setPaneActiveExternal?.(true);
      });

      expect(listContainer?.style.height).toBe('640px');
      expect(scroller.scrollTop).toBe(340);
      expect(
        screen.queryByRole('button', { name: '滚动到最新内容' }),
      ).toBeNull();
    } finally {
      if (origOffsetHeight) {
        Object.defineProperty(
          HTMLElement.prototype,
          'offsetHeight',
          origOffsetHeight,
        );
      }
    }
  });

  it('skips re-rendering historical completed turns while the active turn streams token deltas', () => {
    stepViewRenderCounts.clear();
    const sessionId = 's-memo-history-turns';
    const records = new RecordBuilder(sessionId)
      .owner('第一轮历史问题', 1)
      .runStarted()
      .text('第一轮历史完整回答')
      .runEnded('completed')
      .owner('第二轮正在流式输出', 2)
      .runStarted()
      .build();

    const { steps } = buildSteps(records);
    const historicalOwnerKey = steps[0]?.key ?? '';
    const historicalTextKey = steps.find((s) => s.kind === 'text')?.key ?? '';
    expect(historicalOwnerKey).not.toBe('');
    expect(historicalTextKey).not.toBe('');

    const activeRunStep = [...steps]
      .reverse()
      .find((s) => s.kind === 'run.started');
    const activeRunId = activeRunStep?.runId ?? '';
    expect(activeRunId).not.toBe('');
    const transcriptData = loaded(records);

    renderWithProviders(
      <Transcript
        sessionId={sessionId}
        transcript={transcriptData}
        outgoing={[]}
        runningRunId={activeRunId}
        noiseLevel="show_all"
      />,
    );

    const initialOwnerRenders =
      stepViewRenderCounts.get(historicalOwnerKey) ?? 0;
    const initialTextRenders = stepViewRenderCounts.get(historicalTextKey) ?? 0;
    expect(initialOwnerRenders).toBeGreaterThanOrEqual(1);
    expect(initialTextRenders).toBeGreaterThanOrEqual(1);

    const actions = getStreamBufferActions();
    for (let i = 1; i <= 5; i += 1) {
      act(() => {
        actions.applyStreamEvent(
          sessionId,
          {
            seq: 100 + i,
            event: 'text.delta',
            session_id: sessionId,
            harness: 'claude',
            run_id: activeRunId,
            payload: { delta: `片段${i} ` },
            at: '2026-12-26T00:00:00Z',
          },
          records.at(-1)?.seq ?? 0,
        );
        flushStreamBufferQueue();
      });
    }

    expect(screen.getByRole('log')).toHaveTextContent(
      '片段1 片段2 片段3 片段4 片段5',
    );
    // 历史已完成轮次在 5 轮流式增量更新期间严格保持 0 次陪跑重渲染
    expect(stepViewRenderCounts.get(historicalOwnerKey)).toBe(
      initialOwnerRenders,
    );
    expect(stepViewRenderCounts.get(historicalTextKey)).toBe(
      initialTextRenders,
    );
  });

  it('parses JSON-string command arguments in AwaitingApprovalInlineRow without exposing raw braces or escaped quotes', () => {
    getPrefsActions().setLocale('zh-CN');

    const jsonStringArgs =
      '{"command":"git diff --stat main...HEAD && echo \\"interactive-ok preview.html\\""}';
    expect(formatAwaitingCommandSummary('bash', jsonStringArgs)).toBe(
      'git diff --stat main...HEAD && echo "interactive-ok preview.html"',
    );
    expect(
      formatAwaitingCommandSummary('edit', '{"file_path":"/src/App.tsx"}'),
    ).toBe('/src/App.tsx');
    expect(
      formatAwaitingCommandSummary('bash', { command: 'pnpm   test\n--run' }),
    ).toBe('pnpm test --run');
    expect(formatAwaitingCommandSummary('bash', 'git status --short')).toBe(
      'git status --short',
    );
    expect(formatAwaitingCommandSummary('custom_tool', '{"unknown":1}')).toBe(
      'custom_tool',
    );
    // Truncated streaming JSON object strings extract the clean value prefix or fall back to tool name
    expect(
      formatAwaitingCommandSummary(
        'bash',
        '{"command":"git status --short && echo \\"interactive-ok',
      ),
    ).toBe('git status --short && echo "interactive-ok');
    expect(formatAwaitingCommandSummary('bash', '{"unknown":"abc')).toBe(
      'bash',
    );
    expect(formatAwaitingCommandSummary('bash', '{"com')).toBe('bash');
    // Compound shell command starting with `{ ` is preserved intact
    expect(
      formatAwaitingCommandSummary('bash', '{ git status; echo ok; }'),
    ).toBe('{ git status; echo ok; }');

    const records = new RecordBuilder('s-docked-json-args')
      .runStarted()
      .owner('帮我检查 diff', 1)
      .call('call_docked_json', 'bash', {
        command:
          'git diff --stat main...HEAD && echo "interactive-ok preview.html"',
      })
      .result('call_docked_json', 'waiting', {
        approval_id: 'inb_docked_json_1',
      })
      .build();

    renderWithProviders(
      <Transcript
        sessionId="s-docked-json-args"
        transcript={loaded(records)}
        outgoing={[]}
        runningRunId="00000000000000000000000000000001"
        dockedCmdApprovalIds={new Set(['inb_docked_json_1'])}
        awaitingApproval={{ since: '2026-12-30T10:00:01Z', count: 1 }}
      />,
    );

    const inlineRow = screen.getByTestId('awaiting-approval-inline-row');
    expect(inlineRow).toHaveTextContent(
      'git diff --stat main...HEAD && echo "interactive-ok preview.html"',
    );
    expect(inlineRow).toHaveTextContent('等待批准');
    expect(inlineRow.textContent).not.toContain('{"command":');
    expect(inlineRow.textContent).not.toContain('\\"');
  });
});
