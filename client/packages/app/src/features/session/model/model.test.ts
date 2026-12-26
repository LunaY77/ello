import { describe, expect, it } from 'vitest';

import {
  diffStats,
  hunkLines,
  MAX_WORD_DIFF_LENGTH,
  parseUnifiedDiffPatch,
} from './diff';
import {
  channelLabel,
  eventInput,
  eventLabel,
  parseEventInput,
  receiptText,
} from './event-input';
import { ownerHistory } from './history';
import { checkAttachment, IMAGE_MAX_BYTES, TOTAL_MAX_BYTES } from './images';
import { buildSteps } from './steps';
import {
  INTERRUPTED_OUTPUT,
  normalizeToolName,
  outputText,
  toolView,
  type ToolCall,
} from './tool-view';

import { demoRecords, RecordBuilder } from '@/testing/record-builder';

describe('parseEventInput', () => {
  it('reads the header attributes and strips the extra lines from the body', () => {
    const input = parseEventInput(
      [
        '<event kind="owner.message" channel="feishu" time="2026-11-23 16:00 +08:00 Mon" reply="expected">',
        '看看这个报价',
        '[file] workspace/inbox/20261123-160005-报价.pdf (报价.pdf, 48213 bytes)',
        '[earlier message from you, sent 2026-11-23 09:00 +08:00] 早上好',
        '</event>',
      ].join('\n'),
    );
    expect(input).toMatchObject({
      kind: 'owner.message',
      attrs: { channel: 'feishu', reply: 'expected' },
      body: '看看这个报价',
      files: [
        {
          path: 'workspace/inbox/20261123-160005-报价.pdf',
          name: '报价.pdf',
          bytes: 48213,
        },
      ],
      carried: [{ sentAt: '2026-11-23 09:00 +08:00', text: '早上好' }],
    });
    expect(channelLabel(input.attrs.channel)).toBe('飞书');
  });

  it('reads schedule, delegation and approval lines only for their kinds', () => {
    const timer = parseEventInput(
      '<event kind="timer.due" channel="system">\n发简报\n[schedule] 每日简报\n[sent before, 2026-11-22 08:00 +08:00] 昨天的\n</event>',
    );
    expect(timer).toMatchObject({
      body: '发简报',
      schedule: '每日简报',
      sentBefore: [{ sentAt: '2026-11-22 08:00 +08:00', text: '昨天的' }],
    });
    expect(eventLabel(timer)).toBe('周期日程「每日简报」');

    const done = parseEventInput(
      '<event kind="delegation.done">\n[delegation call_1 worker failed]\n超时\n</event>',
    );
    expect(done.delegation).toEqual({
      callId: 'call_1',
      agent: 'worker',
      status: 'failed',
      childSessionId: null,
    });
    expect(done.body).toBe('超时');
    expect(eventLabel(done)).toBe('分派失败 · worker');

    const owner = parseEventInput(
      '<event kind="owner.message">\n[schedule] 不是附加行\n</event>',
    );
    expect(owner.schedule).toBeNull();
    expect(owner.body).toBe('[schedule] 不是附加行');
  });

  it('treats text without a header as plain body', () => {
    expect(parseEventInput('你好')).toMatchObject({ kind: null, body: '你好' });
  });
});

describe('eventInput', () => {
  it('takes kind, channel, body and attachments from meta.event instead of the text', () => {
    const input = eventInput(
      '<event kind="owner.message">\n别的文字\n</event>',
      {
        id: 7,
        kind: 'owner.message',
        source: 'feishu',
        external_id: 'om_1',
        payload: {
          channel: 'feishu',
          text: '看看这个报价',
          images: [],
          files: [
            {
              path: 'workspace/inbox/20261123-160005-报价.pdf',
              name: '报价.pdf',
              size: 48213,
            },
          ],
          carried: [
            { outbox_id: 1, sent_at: 'not a time', text: '早上好' },
            { outbox_id: 2, sent_at: 3 },
          ],
        },
      },
    );
    expect(input).toMatchObject({
      kind: 'owner.message',
      attrs: { channel: 'feishu' },
      body: '看看这个报价',
      files: [{ name: '报价.pdf', bytes: 48213 }],
      carried: [
        { sentAt: 'not a time', text: '早上好' },
        { sentAt: '', text: '' },
      ],
    });
  });

  it('reads timers, delegations and approvals from the payload', () => {
    const timer = eventInput('没有事件头', {
      id: 1,
      kind: 'timer.due',
      source: 'timer',
      external_id: 'timer:1:x',
      payload: {
        timer_kind: 'schedule',
        name: '每日简报',
        prompt: '发简报',
        previous: [{ sent_at: '2026-11-22T00:00:00.000Z', text: '昨天的' }],
      },
    });
    expect(timer).toMatchObject({ kind: 'timer.due', body: '发简报' });
    expect(eventLabel(timer)).toBe('周期日程「每日简报」');
    expect(timer.sentBefore).toHaveLength(1);
    expect(timer.sentBefore[0]?.sentAt).toMatch(/^2026-11-2[12] \d\d:\d\d$/);

    const followup = eventInput('', {
      id: 2,
      kind: 'timer.due',
      source: 'timer',
      external_id: 'timer:2:x',
      payload: { timer_kind: 'followup', name: '回邮件', prompt: '提醒' },
    });
    expect(eventLabel(followup)).toBe('单次提醒到期');

    const done = eventInput('', {
      id: 3,
      kind: 'delegation.done',
      source: 'delegation',
      external_id: 'done:r',
      payload: {
        call_id: 'call_1',
        agent: 'worker',
        status: 'failed',
        final_text: null,
        error: '超时',
      },
    });
    expect(done).toMatchObject({
      body: '超时',
      delegation: { callId: 'call_1', agent: 'worker', status: 'failed' },
    });
    expect(eventLabel(done)).toBe('分派失败 · worker');

    // 审批的执行结果只在文字里；payload 带 status 时优先按 payload.status。
    const approval = eventInput(
      '<event kind="approval.answered">\n[approval call_9 executed]\n已删除\n</event>',
      {
        id: 4,
        kind: 'approval.answered',
        source: 'approval',
        external_id: 'approval:1',
        payload: { call_id: 'call_9', decision: 'allowed' },
      },
    );
    expect(approval).toMatchObject({
      body: '已删除',
      approval: { callId: 'call_9', status: 'executed' },
    });

    const failedApproval = eventInput(
      '<event kind="approval.answered">\n[approval call_10 failed]\n执行失败：超时\n</event>',
      {
        id: 5,
        kind: 'approval.answered',
        source: 'approval',
        external_id: 'approval:2',
        payload: {
          approval_id: 2,
          call_id: 'call_10',
          decision: 'allowed',
          status: 'failed',
        },
      },
    );
    expect(failedApproval).toMatchObject({
      body: '执行失败：超时',
      approval: { id: 2, callId: 'call_10', status: 'failed' },
    });
    expect(eventLabel(failedApproval)).toBe('审批执行失败');
  });

  it('parses the text when there is no meta.event', () => {
    expect(eventInput('你好')).toMatchObject({ kind: null, body: '你好' });
  });

  it('maps structured swarm/mailbox meta.event and historical [swarm:*]/[mail:*] fallbacks into clean delegation.task events', () => {
    const structuredSwarm = eventInput(
      '[swarm:task] task_id=stsk_1 dispatch_id=sdsp_1 attempt=1 swarm_id=swm_1\nTitle: 整理清单\nSpec: {"instruction":"执行校对"}\nComplete with: ello swarm complete --task stsk_1 --dispatch sdsp_1 --result-json \'<json>\' --json',
      {
        id: 'sdsp_1',
        kind: 'delegation.task',
        source: 'swarm',
        external_id: 'sdsp:sdsp_1',
        payload: {
          event_type: 'task',
          from_bot_id: 'bot_lead',
          from_bot_name: '克劳德 工程师',
          from_session_id: 'sess_lead',
          title: '整理清单',
          subject: '整理清单',
          body: '执行校对',
          task_id: 'stsk_1',
          dispatch_id: 'sdsp_1',
        },
      },
      'swarm',
    );
    expect(structuredSwarm).toMatchObject({
      kind: 'delegation.task',
      body: '执行校对',
      incomingDelegation: {
        fromBotId: 'bot_lead',
        originBotHandle: '克劳德 工程师',
        originSessionId: 'sess_lead',
        subject: '整理清单',
      },
    });

    // 无 meta.event 的历史 [swarm:task] 文本兜底
    const legacySwarm = eventInput(
      '[swarm:task] task_id=stsk_2 dispatch_id=sdsp_2 attempt=1 swarm_id=swm_1\nTitle: 校对摘要\nSpec: {"work_item_id":"witem_2","instruction":"推进到 in_progress 并反馈"}\nComplete with: ello swarm complete --task stsk_2 --dispatch sdsp_2 --result-json \'<json>\' --json',
      undefined,
      'swarm',
    );
    expect(legacySwarm.kind).toBe('delegation.task');
    expect(legacySwarm.body).toBe('推进到 in_progress 并反馈');
    expect(legacySwarm.body).not.toContain('Complete with:');
    expect(legacySwarm.incomingDelegation?.subject).toBe('校对摘要');

    // 无 meta.event 的历史 [mail:reply]（含空格的 Bot 名称）兜底
    const legacyMail = eventInput(
      '[mail:reply] from=原生 质检员 msg_id=bmsg_9 swarm_id=swm_1 dispatch_id=sdsp_2\nSwarm task \'校对摘要\' (task_id=stsk_2, dispatch_id=sdsp_2) settled with status=completed.\nResult: {"summary":"已完成并切为 in_progress"}',
      undefined,
      'mailbox',
    );
    expect(legacyMail.kind).toBe('delegation.task');
    expect(legacyMail.incomingDelegation?.originBotHandle).toBe('原生 质检员');
    expect(legacyMail.body).toBe('已完成并切为 in_progress');
    expect(legacyMail.body).not.toContain('task_id=');
  });
});

describe('buildSteps', () => {
  it('turns a run into owner, reasoning, tools, text and run end', () => {
    const { steps, openRun } = buildSteps(demoRecords());
    expect(steps.map((step) => step.kind)).toEqual([
      'run.started',
      'owner',
      'reasoning',
      'tools',
      'tools',
      'text',
      'run.ended',
    ]);
    expect(openRun).toBeNull();
    // 同一次模型请求的两个调用合在一步里。
    const tools = steps.filter((step) => step.kind === 'tools');
    expect(tools.map((step) => step.calls.map((call) => call.callId))).toEqual([
      ['c1', 'c2'],
      ['c3'],
    ]);
    const end = steps.at(-1);
    expect(end).toMatchObject({ kind: 'run.ended', status: 'completed' });
    expect(end?.kind === 'run.ended' && end.text).toContain(
      'datetime.now(UTC)',
    );
  });

  it('marks other events distinct from the owner and keeps the run open', () => {
    const records = new RecordBuilder()
      .runStarted()
      .event('timer.due', '提醒我回邮件', 3)
      .resume('上一次运行被打断', 'r1')
      .build();
    const { steps, openRun } = buildSteps(records);
    expect(steps.map((step) => step.kind)).toEqual([
      'run.started',
      'event',
      'resume',
    ]);
    expect(steps[1]).toMatchObject({ input: { kind: 'timer.due' } });
    expect(openRun).not.toBeNull();
  });

  it('shows only the reasoning summary and hides encrypted-only reasoning', () => {
    const { steps } = buildSteps(
      new RecordBuilder()
        .reasoning('', 'gAAAA-secret')
        .reasoning('想一想', 'gAAAA-secret')
        .build(),
    );
    expect(steps).toEqual([
      expect.objectContaining({ kind: 'reasoning', text: '想一想' }),
    ]);
    expect(JSON.stringify(steps)).not.toContain('gAAAA');
  });

  it('shows an output whose call is on an earlier page by itself', () => {
    const { steps } = buildSteps(
      new RecordBuilder().result('old', 'done').build(),
    );
    expect(steps).toEqual([
      expect.objectContaining({
        kind: 'tools',
        calls: [expect.objectContaining({ callId: 'old', name: '' })],
      }),
    ]);
  });

  it('hides the first (automatic) title but shows later renames', () => {
    const { steps } = buildSteps(
      new RecordBuilder().title('自动标题').title('改过的').build(),
    );
    expect(steps).toEqual([
      expect.objectContaining({ kind: 'title', title: '改过的' }),
    ]);
  });

  it('keeps record images as refs', () => {
    const { steps } = buildSteps(
      new RecordBuilder().owner('看图', 1, { images: 2 }).build(),
    );
    expect(steps[0]).toMatchObject({
      kind: 'owner',
      eventId: 1,
      images: [
        { ref: '1:1', url: null },
        { ref: '1:2', url: null },
      ],
    });
  });

  it('parses session.activity commented work_item record into a SessionActivityStep', () => {
    const { steps } = buildSteps([
      {
        kind: 'system.notice',
        node_id: 'node_act_cmt',
        seq: 14,
        run_id: 'run_9',
        created_at: '2026-12-22T00:00:00Z',
        data: {
          code: 'session.activity',
          text: 'Added benchmark notes',
          metadata: {
            activity_id: 'act_cmt_1',
            domain: 'work_item',
            verb: 'commented',
            entity_id: 'witem_9',
            state: 'in_progress',
            subject_label: 'Phase 0-2',
            summary: 'Added benchmark notes',
            target_kind: 'work_item',
            target_id: 'witem_9',
          },
        },
      },
    ]);
    expect(steps).toHaveLength(1);
    expect(steps[0]).toMatchObject({
      kind: 'session.activity',
      domain: 'work_item',
      verb: 'commented',
      entityId: 'witem_9',
      state: 'in_progress',
      subjectLabel: 'Phase 0-2',
      summary: 'Added benchmark notes',
      targetKind: 'work_item',
      targetId: 'witem_9',
    });
  });
});

describe('toolView', () => {
  const call = (patch: Partial<ToolCall>): ToolCall => ({
    callId: 'c',
    name: 'bash',
    arguments: '{"command":"ls"}',
    output: null,
    outcome: null,
    metadata: undefined,
    ...patch,
  });

  it('maps outcomes to statuses', () => {
    expect(toolView(call({})).status).toBe('running');
    expect(toolView(call({ outcome: 'success', output: 'ok' })).status).toBe(
      'ok',
    );
    expect(toolView(call({ outcome: 'retry', output: 'bad' })).status).toBe(
      'retry',
    );
    expect(
      toolView(call({ outcome: 'failed', output: INTERRUPTED_OUTPUT })).status,
    ).toBe('interrupted');
    expect(
      toolView(
        call({
          outcome: 'failed',
          output: 'cancelled',
          metadata: { code: 'session.run_cancelled', message: 'Run cancelled' },
        }),
      ).status,
    ).toBe('cancelled');
    expect(toolView(call({ outcome: 'failed', output: 'boom' }))).toMatchObject(
      { status: 'failed', summary: 'boom' },
    );
  });

  it('takes the subject from the arguments', () => {
    expect(toolView(call({})).subject).toBe('ls');
  });
});

describe('ownerHistory', () => {
  it('keeps only what the owner said, without headers', () => {
    const records = new RecordBuilder()
      .owner('第一句', 1)
      .event('timer.due', '到点了', 2)
      .resume('续跑', 'r')
      .owner('第二句', 3)
      .build();
    expect(ownerHistory(records)).toEqual(['第一句', '第二句']);
  });
});

describe('diff', () => {
  const hunk = {
    old_start: 1,
    old_lines: 2,
    new_start: 1,
    new_lines: 2,
    lines: [' keep', '-const name = 1', '+const title = 1'],
  };

  it('numbers both sides and highlights only the changed words of paired lines', () => {
    const lines = hunkLines(hunk);
    expect(lines.map((line) => [line.kind, line.oldNo, line.newNo])).toEqual([
      ['context', 1, 1],
      ['del', 2, null],
      ['add', null, 2],
    ]);
    expect(
      lines[1]?.segments
        .filter((segment) => segment.changed)
        .map((segment) => segment.text),
    ).toEqual(['name']);
    expect(
      lines[2]?.segments
        .filter((segment) => segment.changed)
        .map((segment) => segment.text),
    ).toEqual(['title']);
    expect(diffStats([hunk])).toEqual({ added: 1, removed: 1 });
  });

  it('does not pair when only one side changed', () => {
    const lines = hunkLines({ ...hunk, lines: ['+a', '+b'] });
    expect(
      lines.every((line) => line.segments.every((segment) => !segment.changed)),
    ).toBe(true);
  });
});

describe('attachments', () => {
  const existing = (bytes: number) => [
    {
      id: 'a',
      kind: 'file' as const,
      name: 'a.bin',
      mediaType: 'application/octet-stream',
      url: '',
      bytes,
    },
  ];

  it('accepts an image of exactly 3.75 MB and rejects one byte more', () => {
    expect(
      checkAttachment(
        { type: 'image/png', size: IMAGE_MAX_BYTES, name: 'a.png' },
        [],
      ),
    ).toBeNull();
    expect(
      checkAttachment(
        { type: 'image/png', size: IMAGE_MAX_BYTES + 1, name: 'a.png' },
        [],
      ),
    ).toContain('3.75 MB');
  });

  it('caps the total so the request stays under the body limit', () => {
    expect(
      checkAttachment(
        { type: 'application/pdf', size: 1, name: 'b.pdf' },
        existing(TOTAL_MAX_BYTES - 1),
      ),
    ).toBeNull();
    expect(
      checkAttachment(
        { type: 'application/pdf', size: 2, name: 'b.pdf' },
        existing(TOTAL_MAX_BYTES - 1),
      ),
    ).toContain('加起来');
  });
});

describe('incremental buildSteps & diff / toolView guards', () => {
  it('preserves object identity of untouched earlier steps when appending records', () => {
    const base = new RecordBuilder()
      .runStarted()
      .owner('第一句', 1)
      .text('第一段回答')
      .runEnded()
      .build();
    const first = buildSteps(base);

    const extended = [
      ...base,
      ...new RecordBuilder()
        .runStarted()
        .owner('第二句', 2)
        .text('第二段回答')
        .build(),
    ];
    const normalized = extended.map((rec, idx) => ({ ...rec, seq: idx + 1 }));
    const prefixAndNew = [...base, ...normalized.slice(base.length)];
    const second = buildSteps(prefixAndNew);

    expect(second.steps.length).toBeGreaterThan(first.steps.length);
    for (let i = 0; i < first.steps.length; i++) {
      expect(second.steps[i]).toBe(first.steps[i]);
    }
  });

  it('clones pending delegation.cancel step when its output arrives incrementally', () => {
    const builder = new RecordBuilder()
      .runStarted()
      .owner('停止排队任务', 1)
      .call('c1', 'delegate', { action: 'cancel', session_id: 'child-1' });
    const firstRecords = builder.build();
    const first = buildSteps(firstRecords);

    builder.result(
      'c1',
      JSON.stringify({
        cancelled: true,
        was: 'queued',
        session_id: 'child-1',
      }),
    );
    const secondRecords = builder.build();
    const combined = [
      ...firstRecords,
      ...secondRecords.slice(firstRecords.length),
    ];
    const second = buildSteps(combined);

    const firstCancel = first.steps.find((s) => s.kind === 'delegation.cancel');
    const secondCancel = second.steps.find(
      (s) => s.kind === 'delegation.cancel',
    );
    expect(firstCancel).toBeDefined();
    expect(secondCancel).toBeDefined();
    expect(secondCancel).not.toBe(firstCancel);
    if (secondCancel?.kind === 'delegation.cancel') {
      expect(secondCancel.was).toBe('queued');
      expect(secondCancel.withdrawn).toBe(true);
    }
  });

  it('skips word-level diff when line length exceeds MAX_WORD_DIFF_LENGTH and computes word diff for normal lines', () => {
    const longA = 'a'.repeat(MAX_WORD_DIFF_LENGTH + 1);
    const longB = 'b'.repeat(MAX_WORD_DIFF_LENGTH + 1);
    const longLines = hunkLines({
      old_start: 1,
      old_lines: 1,
      new_start: 1,
      new_lines: 1,
      lines: [`-${longA}`, `+${longB}`],
    });
    expect(longLines).toHaveLength(2);
    expect(longLines[0]?.segments).toEqual([{ text: longA, changed: false }]);
    expect(longLines[1]?.segments).toEqual([{ text: longB, changed: false }]);

    const normalLines = hunkLines({
      old_start: 1,
      old_lines: 1,
      new_start: 1,
      new_lines: 1,
      lines: ['-hello world', '+hello ello'],
    });
    expect(normalLines[0]?.segments.some((s) => s.changed)).toBe(true);
    expect(normalLines[1]?.segments.some((s) => s.changed)).toBe(true);
  });

  it('parseUnifiedDiffPatch skips subsequent ---/+++ headers while preserving genuine -- code deletions', () => {
    const concatenatedPatch = [
      '--- a/src/demo.sql',
      '+++ b/src/demo.sql',
      '@@ -1,3 +1,3 @@',
      ' SELECT 1;',
      '--- old comment',
      '+-- new comment',
      ' SELECT 2;',
      'diff --git a/src/demo.sql b/src/demo.sql',
      'index 1111111..2222222 100644',
      '--- a/src/demo.sql',
      '+++ b/src/demo.sql',
      '@@ -10,2 +10,2 @@',
      '-SELECT 3;',
      '+SELECT 4;',
      ' SELECT 5;',
    ].join('\n');

    const hunks = parseUnifiedDiffPatch(concatenatedPatch);
    expect(hunks).toHaveLength(2);
    expect(hunks[0]?.lines).toEqual([
      ' SELECT 1;',
      '--- old comment',
      '+-- new comment',
      ' SELECT 2;',
    ]);
    expect(hunks[1]?.lines).toEqual(['-SELECT 3;', '+SELECT 4;', ' SELECT 5;']);
    const allLines = hunks.flatMap((h) => h.lines);
    expect(allLines.some((l) => l.includes('--- a/'))).toBe(false);
    expect(allLines.some((l) => l.includes('+++ b/'))).toBe(false);
  });

  it('validates edit patch hunks with Zod and normalizes 4-engine tool names', () => {
    expect(normalizeToolName('Bash')).toBe('bash');
    expect(normalizeToolName('run_command')).toBe('bash');
    expect(normalizeToolName('Read')).toBe('read');
    expect(normalizeToolName('read_file')).toBe('read');
    expect(normalizeToolName('Edit')).toBe('edit');
    expect(normalizeToolName('apply_patch')).toBe('edit');
    expect(normalizeToolName('Write')).toBe('write');
    expect(normalizeToolName('create_file')).toBe('write');

    const malformedCall: ToolCall = {
      callId: 'c1',
      name: 'edit',
      arguments: JSON.stringify({ file_path: 'a.ts' }),
      output: 'ok',
      outcome: 'success',
      metadata: {
        path: 'a.ts',
        patch: [{ old_start: 1, lines: [123] }],
      },
    };
    const malformedView = toolView(malformedCall);
    expect(malformedView.builtin).toBeNull();
    expect(malformedView.status).toBe('ok');

    const validCall: ToolCall = {
      callId: 'c2',
      name: 'edit',
      arguments: JSON.stringify({ file_path: 'a.ts' }),
      output: 'ok',
      outcome: 'success',
      metadata: {
        path: 'a.ts',
        patch: [
          {
            old_start: 1,
            old_lines: 1,
            new_start: 1,
            new_lines: 1,
            lines: ['-a', '+b'],
          },
        ],
      },
    };
    expect(toolView(validCall).builtin?.name).toBe('edit');
  });

  it('localizes eventLabel, receiptText, channelLabel, toolView, outputText, and checkAttachment in en with zero Chinese residue', () => {
    const cjk = /[\u4e00-\u9fff]/;

    const timer = parseEventInput(
      '<event kind="timer.due" channel="system">\nCheck status\n[schedule] Daily brief\n</event>',
    );
    const reminder = parseEventInput(
      '<event kind="timer.due">\nPing\n</event>',
    );
    const done = parseEventInput(
      '<event kind="delegation.done">\n[delegation call_1 worker failed]\nerr\n</event>',
    );
    const approval = eventInput('Execution failed: timeout', {
      id: 'ev-7',
      external_id: '',
      kind: 'approval.answered',
      source: 'app',
      payload: {
        call_id: 'call_2',
        status: 'failed',
        approval_id: 7,
        decision: 'allowed',
      },
    });

    expect(eventLabel(timer, 'en')).toBe('Scheduled: "Daily brief"');
    expect(eventLabel(reminder, 'en')).toBe('Reminder due');
    expect(eventLabel(done, 'en')).toBe('Delegation failed · worker');
    expect(eventLabel(approval, 'en')).toBe('Approval execution failed');
    expect(receiptText(approval, 'en')).toBe(
      'You approved #7, but execution failed',
    );
    expect(channelLabel('feishu', 'en')).toBe('Feishu');
    expect(channelLabel('app', 'en')).toBe('App');

    const imgOut = outputText([{ type: 'input_image', url: 'x' }], 'en');
    expect(imgOut).toBe('[Image]');

    const unnamed = toolView(
      {
        callId: 'en-1',
        name: '',
        arguments: '{}',
        output: 'ok',
        outcome: 'success',
        metadata: null,
      },
      'en',
    );
    expect(unnamed.title).toBe('Tool result');

    const interrupted = toolView(
      {
        callId: 'en-2',
        name: 'bash',
        arguments: '{"command":"ls"}',
        output: INTERRUPTED_OUTPUT,
        outcome: 'failed',
        metadata: null,
      },
      'en',
    );
    expect(interrupted.summary).toBe(
      'Session interrupted; this call may or may not have run',
    );

    const cancelled = toolView(
      {
        callId: 'en-3',
        name: 'bash',
        arguments: '{"command":"ls"}',
        output: 'cancelled',
        outcome: 'failed',
        metadata: { code: 'session.run_cancelled', message: 'cancelled' },
      },
      'en',
    );
    expect(cancelled.summary).toBe('Stopped');

    const readOk = toolView(
      {
        callId: 'en-4',
        name: 'read',
        arguments: '{"file_path":"a.ts"}',
        output: 'ok',
        outcome: 'success',
        metadata: {
          path: 'a.ts',
          start_line: 1,
          num_lines: 12,
          total_lines: 50,
        },
      },
      'en',
    );
    expect(readOk.summary).toBe('12 lines');

    const imgErr = checkAttachment(
      { type: 'image/png', size: IMAGE_MAX_BYTES + 1, name: 'big.png' },
      [],
      'en',
    );
    expect(imgErr).toMatch(/Image exceeds .*big\.png/);

    const totalErr = checkAttachment(
      { type: 'text/plain', size: TOTAL_MAX_BYTES + 1, name: 'huge.txt' },
      [],
      'en',
    );
    expect(totalErr).toMatch(/Total attachments exceed .*huge\.txt/);

    for (const s of [
      eventLabel(timer, 'en'),
      eventLabel(reminder, 'en'),
      eventLabel(done, 'en'),
      eventLabel(approval, 'en'),
      receiptText(approval, 'en'),
      channelLabel('feishu', 'en') ?? '',
      imgOut,
      unnamed.title,
      interrupted.summary ?? '',
      cancelled.summary ?? '',
      readOk.summary ?? '',
      imgErr ?? '',
      totalErr ?? '',
    ]) {
      expect(s).not.toMatch(cjk);
    }
  });

  it('strips domain.reason prefixes on delegation rejection and unpacks flat ProblemDetail on run.ended', () => {
    const records = new RecordBuilder()
      .runStarted()
      .calls({
        id: 'd-err',
        name: 'delegate',
        args: { agent: 'worker', task: 'check path' },
      })
      .result(
        'd-err',
        'Error (workspace.path_forbidden): Target path escapes workspace sandbox',
        null,
        'failed',
      )
      .runEnded('failed', {
        code: 'harness.context_overflow',
        message: 'Context window exceeded',
        origin: 'client',
        retryable: false,
        hint: 'Run /compact to compress history or start a new session.',
        traceId: '4bf92f3577b34da6a3ce929d0e0e4736',
      })
      .build();

    const { steps } = buildSteps(records);
    const delStep = steps.find((s) => s.kind === 'delegation');
    expect(delStep?.kind === 'delegation' ? delStep.error : null).toBe(
      'Target path escapes workspace sandbox',
    );
    const endedStep = steps.find((s) => s.kind === 'run.ended');
    expect(endedStep).toMatchObject({
      kind: 'run.ended',
      status: 'failed',
      errorCode: 'harness.context_overflow',
      errorMessage: 'Context window exceeded',
      errorOrigin: 'client',
      errorRetryable: false,
      errorHint: 'Run /compact to compress history or start a new session.',
      errorTraceId: '4bf92f3577b34da6a3ce929d0e0e4736',
    });
  });
});
