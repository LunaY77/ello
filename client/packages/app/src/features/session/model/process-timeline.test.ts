import { describe, expect, it } from 'vitest';

import {
  buildDraftTimelineSegments,
  buildLiveFocusWindow,
  buildTimelineModel,
  buildTurnTimelineSegments,
  formatTimelineDuration,
  isSubstantiveMarkdownText,
  isTurnLiveForRun,
  parseThoughtParagraphs,
  thoughtPreview,
  type TimelineInputItem,
  type TimelineToolEntry,
} from './process-timeline';
import { buildSteps } from './steps';

import type { RecordLine } from '@/lib/api';
import type { StreamBuffer } from '@/store/stream-buffer';
import { RecordBuilder } from '@/testing/record-builder';

function makeTool(
  id: string,
  overrides: Partial<TimelineToolEntry> = {},
): TimelineToolEntry {
  return {
    id,
    name: 'Bash',
    title: 'Bash',
    subject: `cmd-${id}`,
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

describe('process-timeline pure model', () => {
  it('formats durations matching Spec §4.2', () => {
    expect(formatTimelineDuration(0)).toBe('<1s');
    expect(formatTimelineDuration(450)).toBe('<1s');
    expect(formatTimelineDuration(4_000)).toBe('4s');
    expect(formatTimelineDuration(68_000)).toBe('1m 08s');
    expect(formatTimelineDuration(120_000)).toBe('2m');
    expect(formatTimelineDuration(134_000)).toBe('2m 14s');
    expect(formatTimelineDuration(3_900_000)).toBe('1h 05m');
  });

  it('extracts bold subheadings from thought paragraphs and builds clean semantic preview', () => {
    const raw = [
      '**核对 Bot 提案与目录基线**\n先确认当前工作区是否包含 `docs/` 与 `design/` 目录。',
      '**安排只读体检**\n执行 `ello` 只读状态检查。',
    ].join('\n\n');

    const parsed = parseThoughtParagraphs(raw);
    expect(parsed).toEqual([
      {
        heading: '核对 Bot 提案与目录基线',
        body: '先确认当前工作区是否包含 `docs/` 与 `design/` 目录。',
      },
      {
        heading: '安排只读体检',
        body: '执行 `ello` 只读状态检查。',
      },
    ]);

    const preview = thoughtPreview(raw, 40);
    expect(preview).not.toContain('**');
    expect(preview).not.toContain('`');
    expect(preview.startsWith('核对 Bot 提案与目录基线')).toBe(true);
  });

  it('preserves strict chronological interleaving and groups ONLY adjacent >=2 non-edit tools within the same batch', () => {
    const items: TimelineInputItem[] = [
      { kind: 'thought', id: 'th-1', text: '阶段一思考', durationMs: 4_000 },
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
      {
        kind: 'tool',
        tool: makeTool('e1', {
          name: 'Edit',
          title: 'Edit',
          subject: 'src/a.ts',
          category: 'edit',
          diffAdded: 10,
          diffDeleted: 2,
        }),
      },
      {
        kind: 'tool',
        tool: makeTool('e2', {
          name: 'Edit',
          title: 'Edit',
          subject: 'src/b.ts',
          category: 'edit',
          diffAdded: 5,
          diffDeleted: 1,
        }),
      },
      {
        kind: 'tool',
        tool: makeTool('r3', {
          name: 'Read',
          title: 'Read',
          subject: 'src/c.ts',
          category: 'read',
        }),
      },
      { kind: 'commentary', id: 'cm-1', text: '第一阶段核对完成。' },
      { kind: 'thought', id: 'th-2', text: '阶段二思考', durationMs: 6_000 },
      {
        kind: 'tool',
        tool: makeTool('b1', {
          subject: 'ls docs',
          failed: true,
          exitCode: 1,
        }),
      },
      { kind: 'tool', tool: makeTool('b2', { subject: 'git status' }) },
    ];

    const model = buildTimelineModel(items, {
      live: false,
      durationMs: 134_000,
      runStatus: 'completed',
      hasFinalAnswer: true,
    });

    expect(model.nodes.map((n) => n.kind)).toEqual([
      'thought',
      'tool-batch',
      'commentary',
      'thought',
      'tool-batch',
    ]);
    expect(model.thoughtCount).toBe(2);
    expect(model.toolCount).toBe(7);
    expect(model.commentaryCount).toBe(1);
    expect(model.failedCount).toBe(1);
    expect(model.isLightweight).toBe(false);
    // 中间探测性失败但整体 completed 且有终答 -> 默认折叠（State B）
    expect(model.defaultOpen).toBe(false);

    const firstBatch = model.nodes[1];
    expect(firstBatch?.kind).toBe('tool-batch');
    if (firstBatch?.kind === 'tool-batch') {
      // [Read x2 -> group], [Edit e1 -> single], [Edit e2 -> single], [Read r3 -> single]
      // r3 未与前面的 r1/r2 跨编辑重排合并！
      expect(firstBatch.entries.map((e) => e.kind)).toEqual([
        'group',
        'single',
        'single',
        'single',
      ]);
      expect(firstBatch.hasGroups).toBe(true);
      if (firstBatch.entries[0]?.kind === 'group') {
        expect(firstBatch.entries[0].tools).toHaveLength(2);
        expect(firstBatch.entries[0].category).toBe('read');
      }
    }

    const secondBatch = model.nodes[4];
    expect(secondBatch?.kind).toBe('tool-batch');
    if (secondBatch?.kind === 'tool-batch') {
      expect(secondBatch.failedCount).toBe(1);
      expect(secondBatch.entries).toHaveLength(1);
      expect(secondBatch.entries[0]?.kind).toBe('group');
    }
  });

  it('detects State D lightweight tasks accurately and disables lightweight when >3 steps, failed, or with commentary', () => {
    const light = buildTimelineModel(
      [
        { kind: 'thought', id: 't1', text: '快速核对配置', durationMs: 2_000 },
        {
          kind: 'tool',
          tool: makeTool('r1', {
            category: 'read',
            name: 'Read',
            title: 'Read',
          }),
        },
        {
          kind: 'tool',
          tool: makeTool('r2', {
            category: 'read',
            name: 'Read',
            title: 'Read',
          }),
        },
      ],
      {
        live: false,
        durationMs: 2_500,
        runStatus: 'completed',
        hasFinalAnswer: true,
      },
    );
    expect(light.isLightweight).toBe(true);
    expect(light.lightweightCategories).toEqual([
      { category: 'read', count: 2 },
    ]);
    expect(light.defaultOpen).toBe(false);

    const withCommentary = buildTimelineModel(
      [
        { kind: 'thought', id: 't1', text: '思考', durationMs: 2_000 },
        { kind: 'commentary', id: 'c1', text: '旁白' },
        { kind: 'tool', tool: makeTool('r1', { category: 'read' }) },
      ],
      {
        live: false,
        durationMs: 2_500,
        runStatus: 'completed',
        hasFinalAnswer: true,
      },
    );
    expect(withCommentary.isLightweight).toBe(false);

    const withFailure = buildTimelineModel(
      [
        { kind: 'thought', id: 't1', text: '思考', durationMs: 2_000 },
        { kind: 'tool', tool: makeTool('b1', { failed: true, exitCode: 1 }) },
      ],
      {
        live: false,
        durationMs: 2_500,
        runStatus: 'completed',
        hasFinalAnswer: true,
      },
    );
    expect(withFailure.isLightweight).toBe(false);
    expect(withFailure.defaultOpen).toBe(false);
  });

  it('keeps timeline defaultOpen on run failure, interruption, cancellation, or pending approval', () => {
    const items: TimelineInputItem[] = [
      { kind: 'thought', id: 't1', text: '准备执行', durationMs: 1_000 },
      { kind: 'tool', tool: makeTool('b1') },
    ];
    expect(
      buildTimelineModel(items, {
        live: false,
        durationMs: 3_000,
        runStatus: 'failed',
        hasFinalAnswer: false,
      }).defaultOpen,
    ).toBe(true);
    expect(
      buildTimelineModel(items, {
        live: false,
        durationMs: 3_000,
        runStatus: 'interrupted',
        hasFinalAnswer: false,
      }).defaultOpen,
    ).toBe(true);
    expect(
      buildTimelineModel(items, {
        live: false,
        durationMs: 3_000,
        runStatus: 'completed',
        hasPendingApproval: true,
        hasFinalAnswer: false,
      }).defaultOpen,
    ).toBe(true);
  });

  it('builds State A live focus window keeping earlier summary, recent commentary, active thought, and up to 4 active tools including all running/failed', () => {
    const items: TimelineInputItem[] = [
      { kind: 'thought', id: 'th-1', text: '早期思考 1', durationMs: 2_000 },
      {
        kind: 'tool',
        tool: makeTool('early-1', { failed: true, exitCode: 1 }),
      },
      { kind: 'tool', tool: makeTool('early-2') },
      { kind: 'commentary', id: 'cm-1', text: '更早旁白' },
      { kind: 'thought', id: 'th-2', text: '早期思考 2', durationMs: 3_000 },
      { kind: 'commentary', id: 'cm-2', text: '最近一条阶段旁白' },
      { kind: 'thought', id: 'th-3', text: '当前活跃思考', durationMs: 6_000 },
      { kind: 'tool', tool: makeTool('cur-1', { failed: true, exitCode: 1 }) },
      { kind: 'tool', tool: makeTool('cur-2') },
      { kind: 'tool', tool: makeTool('cur-3') },
      { kind: 'tool', tool: makeTool('cur-4') },
      { kind: 'tool', tool: makeTool('cur-5') },
      {
        kind: 'tool',
        tool: makeTool('cur-6', { status: 'running', exitCode: null }),
      },
    ];

    const model = buildTimelineModel(items, {
      live: true,
      durationMs: 68_000,
      hasFinalAnswer: false,
    });
    const focus = buildLiveFocusWindow(model.nodes);

    expect(focus.recentCommentary?.id).toBe('cm-2');
    expect(focus.activeThought?.id).toBe('th-3');
    // 已有后续活跃工具批 -> 思考光标撤去
    expect(focus.activeThoughtStreaming).toBe(false);
    // 当前活跃工具批最多保留 4 条，且强制保留 cur-1 (failed) 与 cur-6 (running) + 最近两条 cur-4/cur-5
    expect(focus.activeTools.map((t) => t.id)).toEqual([
      'cur-1',
      'cur-4',
      'cur-5',
      'cur-6',
    ]);
    expect(focus.activeToolsHasRunning).toBe(true);
    expect(focus.activeToolsHasFailed).toBe(true);
    // 更早步骤汇总包含 th-1, early-1, early-2, cm-1, th-2 + 同批被裁剪的 cur-2, cur-3
    expect(focus.earlierSummary).toEqual({
      stepCount: 7,
      thoughtCount: 2,
      toolCount: 4,
      failedCount: 1,
    });

    // 若最后一个节点是思考（尚未调用工具），activeThoughtStreaming 为 true
    const thoughtTailModel = buildTimelineModel(
      [
        {
          kind: 'thought',
          id: 'th-live',
          text: '正在推理中…',
          durationMs: null,
        },
      ],
      { live: true, durationMs: 2_000, hasFinalAnswer: false },
    );
    expect(
      buildLiveFocusWindow(thoughtTailModel.nodes).activeThoughtStreaming,
    ).toBe(true);
  });

  it('classifies intermediate texts as commentary and splits ProcessTimeline around interactive anchors without swallowing them', () => {
    const records = new RecordBuilder('s-anchors')
      .owner('演示全流程', 1)
      .runStarted()
      .reasoning('第一阶段先排查环境')
      .calls(
        { id: 'r1', name: 'read', args: { file_path: 'README.md' } },
        { id: 'apr1', name: 'bash', args: { command: 'rm -rf tmp' } },
        { id: 'r2', name: 'read', args: { file_path: 'package.json' } },
      )
      .result('r1', 'ok', {
        path: 'README.md',
        start_line: 1,
        num_lines: 10,
        total_lines: 10,
      })
      .result('apr1', 'waiting', { approval_id: 99 })
      .result('r2', 'ok', {
        path: 'package.json',
        start_line: 1,
        num_lines: 20,
        total_lines: 20,
      })
      .text('中间旁白：审批已发出，继续读取后续配置。')
      .reasoning('第二阶段核对结果')
      .calls({ id: 'b1', name: 'bash', args: { command: 'pnpm test' } })
      .result('b1', 'ok', { stdout: 'ok', stderr: '', exit_code: 0 })
      .text('这是最终正式答复。')
      .runEnded()
      .build();

    const { steps } = buildSteps(records);
    const segments = buildTurnTimelineSegments(steps, {
      durationMs: 18_000,
      live: false,
    });

    // 顺序应为：owner -> run.started -> timeline(前段) -> approval(锚点) -> timeline(后段含旁白) -> final text -> run.ended
    expect(
      segments.map((s) => (s.kind === 'step' ? `step:${s.step.kind}` : s.kind)),
    ).toEqual([
      'step:owner',
      'step:run.started',
      'timeline',
      'approval',
      'timeline',
      'step:text',
      'step:run.ended',
    ]);

    const secondTimeline = segments[4];
    expect(secondTimeline?.kind).toBe('timeline');
    if (secondTimeline?.kind === 'timeline') {
      expect(secondTimeline.model.commentaryCount).toBe(1);
      expect(secondTimeline.model.nodes.map((n) => n.kind)).toEqual([
        'tool-batch',
        'commentary',
        'thought',
        'tool-batch',
      ]);
    }

    const finalStep = segments[5];
    expect(finalStep?.kind).toBe('step');
    if (finalStep?.kind === 'step' && finalStep.step.kind === 'text') {
      expect(finalStep.step.text).toBe('这是最终正式答复。');
    }
  });

  it('builds isomorphic timeline and shares runId timelineKey between StreamBuffer and persisted Turn steps', () => {
    const runId = '1'.padStart(32, '0');
    const draft: StreamBuffer = {
      id: 1,
      runId,
      ended: false,
      baseline: 1,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '先检查基线' },
        {
          kind: 'tool',
          callId: 'c1',
          name: 'Read',
          displayTitle: 'Read',
          argumentsSummary: 'README.md',
          outputSummary: 'ok',
          outcome: 'ok',
          startedAt: '2026-12-18T10:00:00Z',
          finishedAt: '2026-12-18T10:00:01Z',
        },
        { kind: 'text', itemIndex: 0, text: '阶段旁白：基线已核对。' },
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
        { kind: 'text', itemIndex: 1, text: '正在汇总最终结论。' },
      ],
    };

    const draftOut = buildDraftTimelineSegments(draft, {
      startedAt: '2026-12-18T10:00:00Z',
    });
    expect(draftOut.timelineKey).toBe(`run:${runId}:0`);
    expect(draftOut.timeline?.nodes.map((n) => n.kind)).toEqual([
      'thought',
      'tool-batch',
      'commentary',
      'tool-batch',
    ]);
    expect(draftOut.finalTexts.map((f) => f.text)).toEqual([
      '正在汇总最终结论。',
    ]);

    const records = new RecordBuilder('s-iso')
      .owner('检查基线', 1)
      .runStarted()
      .reasoning('先检查基线')
      .calls({ id: 'c1', name: 'Read', args: { file_path: 'README.md' } })
      .result('c1', 'ok')
      .text('阶段旁白：基线已核对。')
      .calls({ id: 'c2', name: 'Bash', args: { command: 'pnpm test' } })
      .result('c2', 'ok', { stdout: 'ok', stderr: '', exit_code: 0 })
      .text('最终结论。')
      .runEnded()
      .build();

    const turnSegs = buildTurnTimelineSegments(buildSteps(records).steps, {
      durationMs: 4_000,
      live: false,
    });
    const turnTimeline = turnSegs.find((s) => s.kind === 'timeline');
    expect(turnTimeline?.kind).toBe('timeline');
    if (turnTimeline?.kind === 'timeline') {
      expect(turnTimeline.timelineKey).toBe(`run:${runId}:0`);
      expect(turnTimeline.model.nodes.map((n) => n.kind)).toEqual([
        'thought',
        'tool-batch',
        'commentary',
        'tool-batch',
      ]);
    }
  });

  it('never stays live on ended turns or closed drafts containing orphan running tools (Fix #1)', () => {
    // 1. 失败/打断落盘轮次中存在未配对 function_call（outcome === null）
    const failedWithOrphan = new RecordBuilder('s-orphan')
      .owner('执行耗时命令', 1)
      .runStarted()
      .calls({ id: 'orphan-1', name: 'bash', args: { command: 'sleep 99' } })
      .runEnded('failed', { code: 'E_CRASH', message: 'worker crashed' })
      .build();

    const failedSegs = buildTurnTimelineSegments(
      buildSteps(failedWithOrphan).steps,
      { durationMs: 5_000, live: false },
    );
    const failedTl = failedSegs.find((s) => s.kind === 'timeline');
    expect(failedTl?.kind).toBe('timeline');
    if (failedTl?.kind === 'timeline') {
      expect(failedTl.model.live).toBe(false);
      expect(failedTl.model.runningCount).toBe(0);
      const batch = failedTl.model.nodes[0];
      expect(batch?.kind).toBe('tool-batch');
      if (batch?.kind === 'tool-batch') {
        expect(batch.tools[0]?.status).toBe('interrupted');
      }
    }

    // 2. 已取消落盘轮次中存在未配对工具 -> 收敛为 cancelled
    const cancelledWithOrphan = new RecordBuilder('s-orphan-cancel')
      .owner('取消测试', 1)
      .runStarted()
      .calls({ id: 'orphan-2', name: 'bash', args: { command: 'sleep 99' } })
      .runEnded('cancelled')
      .build();
    const cancelSegs = buildTurnTimelineSegments(
      buildSteps(cancelledWithOrphan).steps,
      { durationMs: 2_000, live: false },
    );
    const cancelTl = cancelSegs.find((s) => s.kind === 'timeline');
    expect(cancelTl?.kind).toBe('timeline');
    if (cancelTl?.kind === 'timeline') {
      expect(cancelTl.model.live).toBe(false);
      expect(cancelTl.model.runningCount).toBe(0);
      const batch = cancelTl.model.nodes[0];
      if (batch?.kind === 'tool-batch') {
        expect(batch.tools[0]?.status).toBe('cancelled');
      }
    }

    // 3. 已封口流式草稿（draft.ended === true）含未收尾 running 工具 -> 绝不卡在 live 态
    const closedDraft: StreamBuffer = {
      id: 7,
      runId: 'run-closed-orphan',
      ended: true,
      baseline: 0,
      items: [
        {
          kind: 'tool',
          callId: 'orphan-3',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'pnpm test',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:00Z',
          finishedAt: null,
        },
      ],
    };
    const closedOut = buildDraftTimelineSegments(closedDraft);
    expect(closedOut.timeline?.live).toBe(false);
    expect(closedOut.timeline?.runningCount).toBe(0);
    const closedBatch = closedOut.timeline?.nodes[0];
    if (closedBatch?.kind === 'tool-batch') {
      expect(closedBatch.tools[0]?.status).toBe('interrupted');
    }
  });

  it('keeps live Turn running tools in State A for both run.started primary path and step.runId fallback without run.started (Issue #275)', () => {
    const runId = '1'.padStart(32, '0');

    // (a) 主路径：包含 run.started + 已落盘运行中工具 -> live: true、工具保持 running 零 interrupted
    const primaryRecords = new RecordBuilder('s-live-primary')
      .owner('检查状态', 1)
      .runStarted()
      .calls({ id: 'c-live-1', name: 'bash', args: { command: 'git status' } })
      .build();
    const primaryBuilt = buildSteps(primaryRecords);
    const primaryTurn = { steps: primaryBuilt.steps };

    expect(isTurnLiveForRun(primaryTurn, runId, primaryBuilt.openRun)).toBe(
      true,
    );
    expect(isTurnLiveForRun(primaryTurn, null, null)).toBe(false);
    expect(isTurnLiveForRun(primaryTurn, 'other-run', null)).toBe(false);

    const primarySegs = buildTurnTimelineSegments(primaryBuilt.steps, {
      durationMs: null,
      live: true,
    });
    const primaryTimelines = primarySegs.filter((s) => s.kind === 'timeline');
    expect(primaryTimelines).toHaveLength(1);
    expect(primaryTimelines[0]?.timelineKey).toBe(`run:${runId}:0`);
    expect(primaryTimelines[0]?.model.live).toBe(true);
    expect(primaryTimelines[0]?.model.runningCount).toBe(1);
    expect(primaryTimelines[0]?.model.startedAt).toBeTruthy();
    const primaryBatch = primaryTimelines[0]?.model.nodes[0];
    expect(primaryBatch?.kind).toBe('tool-batch');
    if (primaryBatch?.kind === 'tool-batch') {
      expect(primaryBatch.tools[0]?.status).toBe('running');
    }

    // (b) 兜底路径：缺少 run.started，但已落盘步骤携带 runId === runningRunId 且无 run.ended
    const fallbackRecords: RecordLine[] = primaryRecords.filter(
      (line) => line.kind !== 'run.started',
    );
    const fallbackBuilt = buildSteps(fallbackRecords);
    expect(fallbackBuilt.openRun).toBeNull();
    const toolStep = fallbackBuilt.steps.find((s) => s.kind === 'tools');
    expect(toolStep?.kind === 'tools' ? toolStep.runId : undefined).toBe(runId);

    const fallbackTurn = { steps: fallbackBuilt.steps };
    expect(isTurnLiveForRun(fallbackTurn, runId, null)).toBe(true);

    const fallbackSegs = buildTurnTimelineSegments(fallbackBuilt.steps, {
      durationMs: null,
      live: true,
    });
    const fallbackTimelines = fallbackSegs.filter((s) => s.kind === 'timeline');
    expect(fallbackTimelines).toHaveLength(1);
    expect(fallbackTimelines[0]?.timelineKey).toBe(`run:${runId}:0`);
    expect(fallbackTimelines[0]?.model.live).toBe(true);
    expect(fallbackTimelines[0]?.model.runningCount).toBe(1);
    expect(fallbackTimelines[0]?.model.startedAt).toBe(
      toolStep?.kind === 'tools' ? toolStep.at : null,
    );
    const fallbackBatch = fallbackTimelines[0]?.model.nodes[0];
    if (fallbackBatch?.kind === 'tool-batch') {
      expect(fallbackBatch.tools[0]?.status).toBe('running');
    }
  });

  it('merges persisted partial steps and active liveDraft into ONE timeline, absorbs commentary, emits streaming finalText below, and converges to State B on run.ended (Issue #275)', () => {
    const runId = '1'.padStart(32, '0');
    const partialRecords = new RecordBuilder('s-merge-live')
      .owner('检查分支和状态', 1)
      .runStarted()
      .reasoning('先检查工作区 git 状态')
      .calls({
        id: 'c-done-1',
        name: 'bash',
        args: { command: 'git status -sb' },
      })
      .result('c-done-1', 'clean', {
        stdout: 'clean',
        stderr: '',
        exit_code: 0,
      })
      .text('接着查看当前分支与工作区状态。')
      .build();

    const liveDraft: StreamBuffer = {
      id: 77,
      runId,
      ended: false,
      baseline: 1,
      items: [
        // 防御性验证：即便 liveDraft 中仍残留已落盘同 callId 工具，合流时也自动去重
        {
          kind: 'tool',
          callId: 'c-done-1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git status -sb',
          outputSummary: 'clean',
          outcome: 'ok',
          startedAt: '2026-12-18T10:00:01Z',
          finishedAt: '2026-12-18T10:00:02Z',
        },
        { kind: 'reasoning', itemIndex: 1, text: '核对分支跟踪关系' },
        {
          kind: 'tool',
          callId: 'c-stream-2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git branch -vv',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:03Z',
          finishedAt: null,
        },
        { kind: 'text', itemIndex: 2, text: '正在汇总最终检查结论。' },
      ],
    };

    // (c) 已落盘 reasoning + tool(done) + commentary 与 liveDraft 合流 -> 仅 1 条 ProcessTimeline
    const partialSteps = buildSteps(partialRecords).steps;
    const mergedSegs = buildTurnTimelineSegments(partialSteps, {
      durationMs: null,
      live: true,
      liveDraft,
    });

    const timelines = mergedSegs.filter((s) => s.kind === 'timeline');
    expect(timelines).toHaveLength(1);
    const tl = timelines[0];
    expect(tl?.timelineKey).toBe(`run:${runId}:0`);
    expect(tl?.model.live).toBe(true);
    expect(tl?.model.toolCount).toBe(2);
    expect(tl?.model.runningCount).toBe(1);
    expect(tl?.model.commentaryCount).toBe(1);
    expect(tl?.model.nodes.map((n) => n.kind)).toEqual([
      'thought',
      'tool-batch',
      'commentary',
      'thought',
      'tool-batch',
    ]);

    // 阶段旁白已归入时间线，不会提前冒成独立 step:text；流式终答以 live-text 位于时间线下方
    expect(
      mergedSegs.filter((s) => s.kind === 'step' && s.step.kind === 'text'),
    ).toHaveLength(0);
    const liveTexts = mergedSegs.filter((s) => s.kind === 'live-text');
    expect(liveTexts.map((t) => t.text)).toEqual(['正在汇总最终检查结论。']);
    const tlIdx = mergedSegs.findIndex((s) => s.kind === 'timeline');
    const liveTextIdx = mergedSegs.findIndex((s) => s.kind === 'live-text');
    expect(liveTextIdx).toBeGreaterThan(tlIdx);

    // (d) run.ended 到达后自动收敛为非活态 State B
    const completedRecords = new RecordBuilder('s-merge-live')
      .owner('检查分支和状态', 1)
      .runStarted()
      .reasoning('先检查工作区 git 状态')
      .calls({
        id: 'c-done-1',
        name: 'bash',
        args: { command: 'git status -sb' },
      })
      .result('c-done-1', 'clean', {
        stdout: 'clean',
        stderr: '',
        exit_code: 0,
      })
      .text('接着查看当前分支与工作区状态。')
      .reasoning('核对分支跟踪关系')
      .calls({
        id: 'c-stream-2',
        name: 'bash',
        args: { command: 'git branch -vv' },
      })
      .result('c-stream-2', 'dev', { stdout: 'dev', stderr: '', exit_code: 0 })
      .text('最终检查结论：分支与工作区均干净。')
      .runEnded('completed')
      .build();
    const completedBuilt = buildSteps(completedRecords);
    expect(
      isTurnLiveForRun(
        { steps: completedBuilt.steps },
        runId,
        completedBuilt.openRun,
      ),
    ).toBe(false);

    const completedSegs = buildTurnTimelineSegments(completedBuilt.steps, {
      durationMs: 12_000,
      live: false,
      liveDraft,
    });
    const doneTimelines = completedSegs.filter((s) => s.kind === 'timeline');
    expect(doneTimelines).toHaveLength(1);
    expect(doneTimelines[0]?.timelineKey).toBe(`run:${runId}:0`);
    expect(doneTimelines[0]?.model.live).toBe(false);
    expect(doneTimelines[0]?.model.defaultOpen).toBe(false);
    expect(doneTimelines[0]?.model.runningCount).toBe(0);
    expect(completedSegs.filter((s) => s.kind === 'live-text')).toHaveLength(0);
  });

  it('defensively deduplicates persisted Stage 1 reasoning/commentary/tool from raw baseline=null liveDraft and keeps stable run-scoped segment.key across lifecycle (PR #276 P1 & P2)', () => {
    const runId = '1'.padStart(32, '0');

    // 阶段 0：仅有 run.started + 纯 liveDraft
    const startOnlySteps = buildSteps(
      new RecordBuilder('s-stable-key')
        .owner('首轮任务', 1)
        .runStarted()
        .build(),
    ).steps;
    const rawBaselineNullDraft: StreamBuffer = {
      id: 88,
      runId,
      ended: false,
      baseline: null,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '阶段一思考内容' },
        { kind: 'text', itemIndex: 0, text: '阶段一旁白内容' },
        {
          kind: 'tool',
          callId: 'c-raw-1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git status',
          outputSummary: 'ok',
          outcome: 'ok',
          startedAt: '2026-12-18T10:00:01Z',
          finishedAt: '2026-12-18T10:00:02Z',
        },
        { kind: 'reasoning', itemIndex: 1, text: '阶段二思考内容' },
        {
          kind: 'tool',
          callId: 'c-raw-2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git log -1',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:03Z',
          finishedAt: null,
        },
        { kind: 'text', itemIndex: 2, text: '最终流式正文' },
      ],
    };

    const segsDraftOnly = buildTurnTimelineSegments(startOnlySteps, {
      durationMs: null,
      live: true,
      liveDraft: rawBaselineNullDraft,
    });
    const tl0 = segsDraftOnly.find((s) => s.kind === 'timeline');
    expect(tl0?.kind).toBe('timeline');
    expect(tl0?.key).toBe(`run:${runId}:0:proc`);

    // 阶段 1 落盘后直接传入未经 visibleDrafts 剥离的 rawBaselineNullDraft -> 思考与旁白严格零双份且 segment.key 不变
    const stage1PersistedSteps = buildSteps(
      new RecordBuilder('s-stable-key')
        .owner('首轮任务', 1)
        .runStarted()
        .reasoning('阶段一思考内容')
        .text('阶段一旁白内容')
        .calls({ id: 'c-raw-1', name: 'bash', args: { command: 'git status' } })
        .result('c-raw-1', 'ok', { stdout: 'ok', stderr: '', exit_code: 0 })
        .build(),
    ).steps;

    const segsMerged = buildTurnTimelineSegments(stage1PersistedSteps, {
      durationMs: null,
      live: true,
      liveDraft: rawBaselineNullDraft,
    });
    const timelines = segsMerged.filter((s) => s.kind === 'timeline');
    expect(timelines).toHaveLength(1);
    const tl1 = timelines[0];
    expect(tl1?.key).toBe(`run:${runId}:0:proc`);
    expect(tl1?.timelineKey).toBe(`run:${runId}:0`);
    expect(tl1?.model.thoughtCount).toBe(2);
    expect(tl1?.model.commentaryCount).toBe(1);
    expect(tl1?.model.toolCount).toBe(2);
    expect(
      tl1?.model.nodes.filter((n) => n.kind === 'thought').map((n) => n.text),
    ).toEqual(['阶段一思考内容', '阶段二思考内容']);
    expect(
      segsMerged.filter((s) => s.kind === 'live-text').map((s) => s.text),
    ).toEqual(['最终流式正文']);
  });

  it('detects substantive markdown text across all 6 deterministic rules while keeping short transition lines as commentary', () => {
    expect(isSubstantiveMarkdownText('好的，我先排查一下。')).toBe(false);
    expect(isSubstantiveMarkdownText('正在运行单测，请稍候。')).toBe(false);
    expect(isSubstantiveMarkdownText('## 一、整体进展\n已完成')).toBe(true);
    expect(isSubstantiveMarkdownText('```ts\nconst x = 1;\n```')).toBe(true);
    expect(
      isSubstantiveMarkdownText('| 列1 | 列2 |\n| --- | --- |\n| a | b |'),
    ).toBe(true);
    expect(isSubstantiveMarkdownText('- 第一项\n- 第二项')).toBe(true);
    expect(isSubstantiveMarkdownText('第一段内容。\n\n第二段内容。')).toBe(
      true,
    );
    expect(isSubstantiveMarkdownText('a'.repeat(181))).toBe(true);
    expect(isSubstantiveMarkdownText('行1\n行2\n行3\n行4')).toBe(true);
  });

  it('alternates [Timeline A] -> [Substantive Report] -> [Timeline B] -> [Ending] with single live blue dot invariant in persisted turns and live drafts', () => {
    const report =
      '## 阶段验收报告\n\n- 后端门禁全部通过\n- 前端单测 100% 绿灯\n- 性能指标符合预期';
    const records = new RecordBuilder('s-long-report')
      .owner('执行验收并总结', 1)
      .runStarted()
      .calls({ id: 'r1', name: 'read', args: { file_path: 'README.md' } })
      .result('r1', 'ok')
      .text(report)
      .calls({
        id: 'b2',
        name: 'bash',
        args: { command: 'ello items done item-1' },
      })
      .result('b2', 'ok', { stdout: 'done', stderr: '', exit_code: 0 })
      .text('以上任务已全部归档。')
      .runEnded()
      .build();

    const segs = buildTurnTimelineSegments(buildSteps(records).steps, {
      durationMs: 12_000,
      live: false,
    });
    expect(
      segs.map((s) => (s.kind === 'step' ? `step:${s.step.kind}` : s.kind)),
    ).toEqual([
      'step:owner',
      'step:run.started',
      'timeline',
      'step:text',
      'timeline',
      'step:text',
      'step:run.ended',
    ]);

    const draft: StreamBuffer = {
      id: 21,
      runId: 'run-live-seg',
      ended: false,
      baseline: 0,
      items: [
        {
          kind: 'tool',
          callId: 'c1',
          name: 'Read',
          displayTitle: 'Read',
          argumentsSummary: 'a.ts',
          outputSummary: 'ok',
          outcome: 'ok',
          startedAt: '2026-12-20T00:00:00Z',
          finishedAt: '2026-12-20T00:00:02Z',
        },
        { kind: 'text', itemIndex: 0, text: report },
        {
          kind: 'tool',
          callId: 'c2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'ello items done',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-20T00:00:03Z',
          finishedAt: null,
        },
      ],
    };
    const draftOut = buildDraftTimelineSegments(draft, {
      startedAt: '2026-12-20T00:00:00Z',
    });
    expect(draftOut.segments.map((s) => s.kind)).toEqual([
      'timeline',
      'live-text',
      'timeline',
    ]);
    const liveTimelines = draftOut.segments.filter(
      (s) => s.kind === 'timeline' && s.model.live,
    );
    expect(liveTimelines).toHaveLength(1);
    const firstSeg = draftOut.segments[0];
    expect(firstSeg?.kind === 'timeline' && firstSeg.model.live).toBe(false);
  });

  it('groups consecutive session.activity notices into activities segment and marks matching bash call superseded in live focus window', () => {
    const records = new RecordBuilder('s-activity-group')
      .owner('协调评审并跟踪 PR', 1)
      .runStarted()
      .calls({
        id: 'call_mail_1',
        name: 'bash',
        args: { command: 'ello mail ask --to reviewer 请检查 PR #357' },
      })
      .result('call_mail_1', 'ok', { stdout: 'sent', stderr: '', exit_code: 0 })
      .build();
    const seqBase = (records.at(-1)?.seq ?? 0) + 1;
    records.push(
      {
        seq: seqBase,
        kind: 'system.notice',
        data: {
          code: 'session.activity',
          text: 'Asked reviewer',
          metadata: {
            activity_id: 'act_1',
            domain: 'mail',
            verb: 'asked',
            entity_id: 'msg_1',
            subject_label: '@reviewer',
            summary: '请检查 PR #357 差异',
            call_id: 'call_mail_1',
          },
        },
      },
      {
        seq: seqBase + 1,
        kind: 'system.notice',
        data: {
          code: 'session.activity',
          text: 'Updated work item',
          metadata: {
            activity_id: 'act_2',
            domain: 'work_item',
            verb: 'item_updated',
            entity_id: 'wi_1',
            state: 'waiting',
            subject_label: '交付 Issue #357',
            summary: '等待评审',
            target_kind: 'work_item',
            target_id: 'wi_1',
          },
        },
      },
    );

    const segs = buildTurnTimelineSegments(buildSteps(records).steps, {
      durationMs: 4_000,
      live: false,
    });
    const activitiesSeg = segs.find((s) => s.kind === 'activities');
    expect(activitiesSeg?.kind).toBe('activities');
    if (activitiesSeg?.kind === 'activities') {
      expect(activitiesSeg.steps).toHaveLength(2);
      expect(activitiesSeg.steps[0]?.subjectLabel).toBe('reviewer');
    }
    const timelineSeg = segs.find((s) => s.kind === 'timeline');
    expect(timelineSeg?.kind).toBe('timeline');
    if (timelineSeg?.kind === 'timeline') {
      const focus = buildLiveFocusWindow(timelineSeg.model.nodes);
      expect(focus.activeTools).toHaveLength(0);
    }
  });

  it('falls back to outer RecordLine.created_at when session.activity metadata omits at/created_at', () => {
    const records = new RecordBuilder('s-activity-ts')
      .owner('查看后台更新', 1)
      .runStarted()
      .build();
    const seqBase = (records.at(-1)?.seq ?? 0) + 1;
    records.push({
      seq: seqBase,
      kind: 'system.notice',
      created_at: '2026-12-20T14:42:00Z',
      data: {
        code: 'session.activity',
        text: '工作项更新',
        metadata: {
          domain: 'work_item',
          verb: 'item_updated',
          entity_id: 'wi_99',
          state: 'in_progress',
          subject_label: '桌面端全量回归',
          summary: '已开始执行',
        },
      },
    });

    const built = buildSteps(records);
    const activity = built.steps.find((s) => s.kind === 'session.activity');
    expect(activity?.kind).toBe('session.activity');
    if (activity?.kind === 'session.activity') {
      expect(activity.at).toBe('2026-12-20T14:42:00Z');
    }
  });
});
