import { describe, expect, it } from 'vitest';

import { eventInput, parseEventInput } from './event-input';
import { buildSteps } from './steps';

describe('parseEventInput [mail:*] JSON unpacking and originSessionId extraction', () => {
  it('unpacks JSON payloads across reply, question, task, handoff, status, and message mail types', () => {
    const reply = parseEventInput(
      '[mail:reply] from=bot_alpha from_session_id=sess_alpha_1 msg_id=bmsg_1 swarm_id=swm_1\n{"body":"已收到 hello，一切正常"}',
      'mailbox',
    );
    expect(reply.kind).toBe('delegation.task');
    expect(reply.body).toBe('已收到 hello，一切正常');
    expect(reply.body).not.toContain('{');
    expect(reply.incomingDelegation).toMatchObject({
      eventType: 'reply',
      originBotHandle: 'bot_alpha',
      originSessionId: 'sess_alpha_1',
    });

    const question = parseEventInput(
      '[mail:question] from=原生 质检员 from_session_id=sess_qa_2 msg_id=bmsg_2\n{"question":"一句话自我介绍，你擅长做什么？"}\nReply using: ello mail reply --to bmsg_2',
      'mailbox',
    );
    expect(question.body).toBe('一句话自我介绍，你擅长做什么？');
    expect(question.body).not.toContain('Reply using:');
    expect(question.incomingDelegation).toMatchObject({
      eventType: 'question',
      originBotHandle: '原生 质检员',
      originSessionId: 'sess_qa_2',
    });

    const task = parseEventInput(
      '[mail:task] from=lead msg_id=bmsg_3\n{"subject":"修复工具崩溃","task":"检查 outputText 与 ErrorBoundary","priority":"P0","from_session_id":"sess_lead_3"}',
      'mailbox',
    );
    expect(task.body).toBe('检查 outputText 与 ErrorBoundary\n\npriority: P0');
    expect(task.incomingDelegation).toMatchObject({
      eventType: 'task',
      subject: '修复工具崩溃',
      originSessionId: 'sess_lead_3',
    });

    const handoff = parseEventInput(
      '[mail:handoff] from=lead from_session_id=sess_lead_4 msg_id=bmsg_4\n{"summary":"PR 已就绪，请接手验收","result":"详细变更摘要"}',
      'mailbox',
    );
    expect(handoff.body).toContain('PR 已就绪，请接手验收');
    expect(handoff.body).not.toContain('{"');
    expect(handoff.incomingDelegation?.originSessionId).toBe('sess_lead_4');

    const status = parseEventInput(
      '[mail:status] from=developer msg_id=bmsg_5\n{"status":"in_progress","progress":"80%","msg_id":"bmsg_5"}',
      'mailbox',
    );
    expect(status.body).toBe('status: in_progress\nprogress: 80%');
    expect(status.body).not.toContain('bmsg_5');

    const message = parseEventInput(
      '[mail:message] from=designer msg_id=bmsg_6\n{"answer":"确认采用中性单色边界","content":"忽略低优先级"}',
      'mailbox',
    );
    expect(message.body).toContain('确认采用中性单色边界');
    expect(message.body).not.toContain('{');
  });

  it('respects primary key priority and unpacks nested JSON payloads', () => {
    const byPriority = parseEventInput(
      '[mail:reply] from=bot_1 msg_id=bmsg_p1\n{"text":"低优","message":"中优","body":"最高优正文"}',
      'mailbox',
    );
    expect(byPriority.body.startsWith('最高优正文')).toBe(true);

    const nested = parseEventInput(
      '[mail:reply] from=bot_1 msg_id=bmsg_p2\n{"body":"{\\"question\\":\\"嵌套问题正文\\",\\"from_session_id\\":\\"sess_nested\\"}"}',
      'mailbox',
    );
    expect(nested.body).toBe('嵌套问题正文');
    expect(nested.incomingDelegation?.originSessionId).toBe('sess_nested');
  });

  it('preserves plain non-JSON text and falls back gracefully on malformed JSON', () => {
    const plain = parseEventInput(
      '[mail:reply] from=bot_plain msg_id=bmsg_7\n纯文本回复，没有任何 JSON 包装。',
      'mailbox',
    );
    expect(plain.body).toBe('纯文本回复，没有任何 JSON 包装。');
    expect(plain.incomingDelegation?.originSessionId).toBeNull();

    const malformed = parseEventInput(
      '[mail:reply] from=bot_bad msg_id=bmsg_8\n{"body":"截断的畸形 JSON',
      'mailbox',
    );
    expect(malformed.body).toBe('{"body":"截断的畸形 JSON');
  });

  it('unpacks JSON string bodies and preserves header from_session_id when meta.event is present', () => {
    const structured = eventInput(
      '[mail:question] from=lead from_session_id=sess_hdr_9 msg_id=bmsg_9\n{"question":"能否发版？"}',
      {
        id: 'bmsg_9',
        kind: 'mailbox.message',
        source: 'mailbox',
        external_id: 'bmsg:bmsg_9',
        payload: {
          from_bot_id: 'bot_lead',
          from_bot_name: 'Lead',
          body: '{"question":"能否发版？"}',
        },
      },
      'mailbox',
    );
    expect(structured.body).toBe('能否发版？');
    expect(structured.incomingDelegation).toMatchObject({
      fromBotId: 'bot_lead',
      originBotHandle: 'Lead',
      originSessionId: 'sess_hdr_9',
    });
  });

  it('Issue #328: unpacks [mail:batch count=N] coalesced mails with per-sender metadata and persists side_chat.merged notices across reload', () => {
    const rawBatch = [
      '[mail:batch count=2]',
      '[mail:reply] from=bot_01JDEV000001 from_session_id=sess_dev_11 msg_id=bmsg_101 swarm_id=swm_9',
      '{"from_bot_name":"developer","subject":"C5 前端进度","body":"已完成 PTY 附着\\n---\\n附注分割线保留"}',
      'Reply using: ello mail reply --to bmsg_101',
      '',
      '---',
      '[mail:question] from=researcher from_session_id=sess_res_22 msg_id=bmsg_102 swarm_id=swm_9',
      '{"question":"请确认 OpenAPI 契约行号"}',
    ].join('\n');

    const parsed = parseEventInput(rawBatch, 'mailbox');
    expect(parsed.kind).toBe('delegation.task');
    expect(parsed.body).not.toContain('[mail:batch');
    expect(parsed.body).not.toContain('msg_id=');
    expect(parsed.body).not.toContain('{"');
    expect(parsed.body).not.toContain('Reply using:');
    expect(parsed.body).toContain('附注分割线保留');

    const items = parsed.incomingDelegation?.batchItems;
    expect(items).toHaveLength(2);
    expect(items?.[0]).toMatchObject({
      eventType: 'reply',
      fromBotId: 'bot_01JDEV000001',
      originBotHandle: 'developer',
      originSessionId: 'sess_dev_11',
      subject: 'C5 前端进度',
    });
    expect(items?.[1]).toMatchObject({
      eventType: 'question',
      originBotHandle: 'researcher',
      originSessionId: 'sess_res_22',
      body: '请确认 OpenAPI 契约行号',
    });

    // Persisted system.notice(side_chat.merged) survives reload in buildSteps
    const { steps } = buildSteps([
      {
        seq: 5,
        kind: 'system.notice',
        data: {
          code: 'side_chat.merged',
          text: '> 为什么用 WAL？\n\n读写不阻塞。',
          metadata: {
            side_chat_session_id: 'sess_btw_42',
            title: 'WAL 机制旁路',
            mode: 'summary',
            turns_merged: 3,
          },
        },
      },
    ]);
    expect(steps).toHaveLength(1);
    expect(steps[0]).toMatchObject({
      kind: 'side_chat.merged',
      sideChatId: 'sess_btw_42',
      title: 'WAL 机制旁路',
      mode: 'summary',
      summary: '> 为什么用 WAL？\n\n读写不阻塞。',
      turnCount: 3,
    });
  });
});
