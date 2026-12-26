import { describe, expect, it } from 'vitest';

import {
  indexPersistedRecordsForDrafts,
  placeDrafts,
  segmentDraftItems,
  visibleDrafts,
  visibleDraftsWithIndex,
} from './drafts';
import { buildSteps } from './steps';

import type { StreamBuffer as Draft } from '@/store/stream-buffer';
import { RecordBuilder } from '@/testing/record-builder';

const RUN = '1'.padStart(32, '0');

function draft(patch: Partial<Draft> = {}): Draft {
  return {
    id: 1,
    runId: RUN,
    items: [{ kind: 'text', itemIndex: 0, text: '整理好了' }],
    ended: false,
    baseline: 1,
    ...patch,
  };
}

describe('visibleDrafts', () => {
  const base = () => new RecordBuilder().runStarted();

  it('hides a draft whose text is already in a newer record of the same run', () => {
    const records = base().text('整理好了，一共三项。').build();
    expect(visibleDrafts([draft()], records)).toEqual([]);
    const reasoning = draft({
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '先看\n看' },
        { kind: 'text', itemIndex: 0, text: '整理好了' },
      ],
    });
    const both = base().reasoning('先看 看。').text('整理好了。').build();
    expect(visibleDrafts([reasoning], both)).toEqual([]);
  });

  it('keeps the draft when the record is older, of another run or a different text', () => {
    const shown = [draft()];
    // 草稿开始之前就加载了的记录（上一次模型请求）不算。
    const older = base().text('整理好了').build();
    expect(visibleDrafts([draft({ baseline: 2 })], older)).toHaveLength(1);
    // 还没读到记录时不知道从哪里算起。
    expect(visibleDrafts([draft({ baseline: null })], older)).toHaveLength(1);
    // 别的运行。
    expect(visibleDrafts([draft({ runId: 'other' })], older)).toHaveLength(1);
    // 文字接不上（新的一次请求）。
    expect(visibleDrafts(shown, base().text('另一段').build())).toBe(shown);
  });

  it('replaces the draft part by part: reasoning already in the record is not shown twice', () => {
    const mixed = draft({
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '想' },
        { kind: 'text', itemIndex: 0, text: '答' },
      ],
    });
    // 先读到推理的记录：草稿只剩正文，id 不变（不重新挂载）。
    const shown = visibleDrafts([mixed], base().reasoning('想').build());
    expect(shown).toHaveLength(1);
    expect(shown[0]?.id).toBe(mixed.id);
    expect(shown[0]?.items).toEqual([
      { kind: 'text', itemIndex: 0, text: '答' },
    ]);
    // 正文也到了：整份不显示。
    expect(
      visibleDrafts([mixed], base().reasoning('想').text('答').build()),
    ).toEqual([]);
    // 别的运行的推理不算（当前运行尚未落盘 run.ended 时，不因其他运行的同名思考误退场）。
    const otherRun = new RecordBuilder().runStarted().reasoning('想').build();
    const activeRun2Draft = draft({
      runId: '2'.padStart(32, '0'),
      items: mixed.items,
    });
    expect(visibleDrafts([activeRun2Draft], otherRun)).toEqual([
      activeRun2Draft,
    ]);
  });

  it("keeps the new draft when the previous request's record arrives late and both outputs start the same", () => {
    // 同一次运行里相邻两次请求的输出开头相同：第一份草稿已 end，第二份正在输出。
    const first = draft({ id: 1, ended: true, baseline: 1 });
    const second = draft({
      id: 2,
      baseline: 1,
      items: [{ kind: 'text', itemIndex: 0, text: '整理好了' }],
    });
    // 只有第一次请求的记录到了：只认领给第一份，第二份保留。
    const late = base().text('整理好了，先看邮件。').build();
    const shown = visibleDrafts([first, second], late);
    expect(shown.map((entry) => entry.id)).toEqual([2]);
    // 第二次请求的记录也到了：两份都不再显示。
    const both = base()
      .text('整理好了，先看邮件。')
      .text('整理好了，邮件看完了。')
      .build();
    expect(visibleDrafts([first, second], both)).toEqual([]);
    // 第一份已经去掉时，开头相同的记录无法和第二份区分，仍然按开头匹配。
    expect(visibleDrafts([second], late)).toEqual([]);
  });

  it('retires the entire ended draft when the same run already has persisted output, preventing orphan reasoning drafts', () => {
    const endedWithReasoning = draft({
      id: 10,
      ended: true,
      baseline: 1,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '先梳理一下思路' },
        { kind: 'text', itemIndex: 0, text: '这是最终回答' },
      ],
    });
    // 后端仅落盘了 assistant 正文（未落盘或改写了 thinking），ended 草稿必须整份退场
    const textOnlyRecord = base().text('这是最终回答').build();
    expect(visibleDrafts([endedWithReasoning], textOnlyRecord)).toEqual([]);

    // 即使正文经过重排不再前缀匹配，同 runId 已落盘且草稿已 ended 时也彻底退场
    const reformattedRecord = base().text('格式化后的最终回答').build();
    expect(visibleDrafts([endedWithReasoning], reformattedRecord)).toEqual([]);

    // baseline 为 null 但草稿已 ended 且同 runId 已有落盘记录时，同样整份退场
    const noBaselineEnded = draft({
      id: 11,
      ended: true,
      baseline: null,
      items: [{ kind: 'reasoning', itemIndex: 0, text: '思考过程' }],
    });
    expect(visibleDrafts([noBaselineEnded], textOnlyRecord)).toEqual([]);

    // 仍在流式输出中（ended: false）的 reasoning 段在未匹配到 reasoning 记录前继续保留
    const stillStreaming = draft({
      id: 12,
      ended: false,
      baseline: 1,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '先梳理一下思路' },
        { kind: 'text', itemIndex: 0, text: '这是最终回答' },
      ],
    });
    const remainingStreaming = visibleDrafts([stillStreaming], textOnlyRecord);
    expect(remainingStreaming).toHaveLength(1);
    expect(remainingStreaming[0]?.items).toEqual([
      { kind: 'reasoning', itemIndex: 0, text: '先梳理一下思路' },
    ]);
  });

  it('retires any draft immediately when persisted records already contain run.ended for its runId', () => {
    // 即使 SSE 漏收终态事件导致 draft.ended 仍为 false，持久化记录已含该 runId 的 run.ended 时必须彻底退场
    const cancelledRecords = new RecordBuilder()
      .owner('第一轮任务', 1)
      .runStarted()
      .runEnded('cancelled')
      .owner('继续', 2)
      .runStarted()
      .build();
    const staleUnended = draft({
      id: 21,
      runId: RUN,
      ended: false,
      baseline: 1,
      items: [{ kind: 'text', itemIndex: 0, text: '第一轮半截输出' }],
    });
    expect(visibleDrafts([staleUnended], cancelledRecords)).toEqual([]);
  });

  it('deduplicates persisted Stage 1 reasoning, commentary, and tool when baseline is null while preserving Stage 2 streaming items and cross-run isolation (PR #276 P1)', () => {
    const records = new RecordBuilder()
      .owner('新建会话首轮检查', 1)
      .runStarted()
      .reasoning('阶段一思考：先检查仓库状态')
      .text('阶段一旁白：准备运行 git status')
      .calls({
        id: 'tc-null-1',
        name: 'bash',
        args: { command: 'git status -sb' },
      })
      .result('tc-null-1', 'clean')
      .build();

    const liveNullBaseline = draft({
      id: 31,
      runId: RUN,
      ended: false,
      baseline: null,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '阶段一思考：先检查仓库状态' },
        { kind: 'text', itemIndex: 0, text: '阶段一旁白：准备运行 git status' },
        {
          kind: 'tool',
          callId: 'tc-null-1',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git status -sb',
          outputSummary: 'clean',
          outcome: 'ok',
          startedAt: '2026-12-18T10:00:01Z',
          finishedAt: '2026-12-18T10:00:02Z',
        },
        // 即便阶段 2 新思考与阶段 1 前缀相似，因位于已落盘工具之后且仅比对 seq > maxMatchedToolSeq，绝不误删
        { kind: 'reasoning', itemIndex: 1, text: '阶段一思考：继续检查分支' },
        {
          kind: 'tool',
          callId: 'tc-null-2',
          name: 'Bash',
          displayTitle: 'Bash',
          argumentsSummary: 'git branch -vv',
          outputSummary: '',
          outcome: 'running',
          startedAt: '2026-12-18T10:00:03Z',
          finishedAt: null,
        },
      ],
    });

    const shown = visibleDrafts([liveNullBaseline], records);
    expect(shown).toHaveLength(1);
    expect(shown[0]?.items).toEqual([
      { kind: 'reasoning', itemIndex: 1, text: '阶段一思考：继续检查分支' },
      expect.objectContaining({ kind: 'tool', callId: 'tc-null-2' }),
    ]);

    // 不同 runId 的草稿不受本轮已落盘步骤影响
    const otherRunDraft = draft({
      id: 32,
      runId: '2'.padStart(32, '0'),
      ended: false,
      baseline: null,
      items: liveNullBaseline.items,
    });
    const shownOther = visibleDrafts([otherRunDraft], records);
    expect(shownOther).toEqual([otherRunDraft]);
  });

  it('reuses a precomputed PersistedDraftIndex across repeated streaming deltas with identical deduplication semantics', () => {
    const records = new RecordBuilder()
      .owner('长对话测试', 1)
      .runStarted()
      .reasoning('已落盘推理')
      .text('已落盘回答')
      .runEnded('completed')
      .owner('下一轮', 2)
      .runStarted()
      .reasoning('新轮推理')
      .build();

    const index = indexPersistedRecordsForDrafts(records);
    const endedRunId = '1'.padStart(32, '0');
    const activeRunId = '2'.padStart(32, '0');
    expect(index.endedRuns.has(endedRunId)).toBe(true);
    expect(index.endedRuns.has(activeRunId)).toBe(false);

    // 同一份索引连续服务多帧流式更新，无需反复重扫 records
    const token1Draft = draft({
      id: 41,
      runId: activeRunId,
      baseline: 5,
      items: [
        { kind: 'reasoning', itemIndex: 0, text: '新轮推理' },
        { kind: 'text', itemIndex: 0, text: '正在' },
      ],
    });
    const token2Draft = draft({
      id: 41,
      runId: activeRunId,
      baseline: 5,
      items: [{ kind: 'text', itemIndex: 0, text: '正在流式输出' }],
    });

    const shown1 = visibleDraftsWithIndex([token1Draft], index);
    expect(shown1).toHaveLength(1);
    expect(shown1[0]?.items).toEqual([
      { kind: 'text', itemIndex: 0, text: '正在' },
    ]);

    const input2 = [token2Draft];
    expect(visibleDraftsWithIndex(input2, index)).toBe(input2);
  });
});

describe('placeDrafts', () => {
  it('anchors an earlier run draft right after its own turn instead of below a newer user turn', () => {
    const run1 = '1'.padStart(32, '0');
    const run2 = '2'.padStart(32, '0');
    const { steps } = buildSteps(
      new RecordBuilder()
        .owner('帮我分析', 1)
        .runStarted()
        .owner('继续', 2)
        .runStarted()
        .build(),
    );
    const turns = [
      { key: steps[0]?.key ?? '1', steps: steps.slice(0, 2) },
      { key: steps[2]?.key ?? '3', steps: steps.slice(2, 4) },
    ];
    const draft1 = draft({
      id: 1,
      runId: run1,
      ended: true,
      baseline: 2,
      items: [{ kind: 'text', itemIndex: 0, text: '第一轮草稿' }],
    });
    const draft2 = draft({
      id: 2,
      runId: run2,
      ended: false,
      baseline: 4,
      items: [{ kind: 'text', itemIndex: 0, text: '第二轮正在输出' }],
    });

    const placed = placeDrafts(turns, [draft1, draft2], run2);
    const turn1Key = turns[0]?.key ?? '';
    const turn2Key = turns[1]?.key ?? '';
    expect(placed.afterTurn.get(turn1Key)).toEqual([draft1]);
    expect(placed.afterTurn.get(turn2Key)).toEqual([draft2]);
    expect(placed.tail).toEqual([]);
  });

  it('anchors an ended draft by baseline when run.started is absent and keeps a live newer draft at tail', () => {
    const { steps } = buildSteps(
      new RecordBuilder().owner('第一轮', 1).owner('继续', 2).build(),
    );
    const turns = [
      { key: steps[0]?.key ?? '1', steps: steps.slice(0, 1) },
      { key: steps[1]?.key ?? '2', steps: steps.slice(1, 2) },
    ];
    const oldEnded = draft({
      id: 10,
      runId: 'run-old',
      ended: true,
      baseline: 1,
    });
    const liveNew = draft({
      id: 11,
      runId: 'run-new',
      ended: false,
      baseline: 1,
    });

    const placed = placeDrafts(turns, [oldEnded, liveNew], 'run-new');
    const turn1Key = turns[0]?.key ?? '';
    const turn2Key = turns[1]?.key ?? '';
    expect(placed.afterTurn.get(turn1Key)).toEqual([oldEnded]);
    expect(placed.afterTurn.get(turn2Key)).toBeUndefined();
    expect(placed.tail).toEqual([liveNew]);
  });
});

describe('segmentDraftItems', () => {
  it('keeps same-phase reasoning above same-index text without crossing a tool barrier and assigns unique keys', () => {
    const segments = segmentDraftItems([
      { kind: 'text', itemIndex: 0, text: '阶段1正文' },
      { kind: 'reasoning', itemIndex: 0, text: '阶段1思考' },
      {
        kind: 'tool',
        callId: 'c1',
        name: 'Bash',
        displayTitle: 'Bash',
        argumentsSummary: 'ls',
        outputSummary: '',
        outcome: 'ok',
        startedAt: '2026-12-18T10:00:00Z',
        finishedAt: '2026-12-18T10:00:01Z',
      },
      { kind: 'text', itemIndex: 0, text: '阶段2正文' },
      { kind: 'reasoning', itemIndex: 0, text: '阶段2思考' },
    ]);

    expect(
      segments.map((s) =>
        s.kind === 'tools'
          ? `tools:${s.tools[0]?.callId ?? ''}`
          : `${s.kind}:${s.text}`,
      ),
    ).toEqual([
      'reasoning:阶段1思考',
      'text:阶段1正文',
      'tools:c1',
      'reasoning:阶段2思考',
      'text:阶段2正文',
    ]);
    expect(new Set(segments.map((s) => s.key)).size).toBe(segments.length);
  });
});
