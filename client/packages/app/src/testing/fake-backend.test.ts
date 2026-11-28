import { describe, expect, it } from 'vitest';

import { FakeBackend, STREAM_BACKLOG } from './fake-backend';

/** 读出一个 SSE 响应体里的全部事件（直到连接结束）。 */
async function readEvents(response: Response): Promise<unknown[]> {
  const text = await response.text();
  return text
    .split('\n\n')
    .map((frame) => /^data: (.*)$/m.exec(frame)?.[1])
    .filter((data): data is string => data !== undefined)
    .map((data) => JSON.parse(data) as unknown);
}

describe('FakeBackend stream', () => {
  it('replaces the backlog of a slow reader with one full', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    const response = await backend.fetch(
      `http://127.0.0.1/v1/sessions/${session.id}/stream`,
      { headers: { Authorization: `Bearer ${backend.token}` } },
    );
    // 一条也不读，推满积压再多一条。
    for (let index = 0; index <= STREAM_BACKLOG; index++)
      backend.streamDelta(session.id, 'text', 'a');
    backend.streamDelta(session.id, 'text', 'b');
    backend.dropStreams(session.id, false);
    const events = await readEvents(response);
    const runId = backend.session(session.id)?.running_run_id;
    expect(events[0]).toEqual({
      event: 'full',
      run_id: runId,
      items: [
        { kind: 'text', item_index: 0, text: 'a'.repeat(STREAM_BACKLOG + 1) },
      ],
    });
    // 满了之后来的照常排在后面。
    expect(events.slice(1)).toEqual([
      { event: 'delta', run_id: runId, kind: 'text', item_index: 0, text: 'b' },
    ]);
  });

  it('keeps every event when the reader keeps up', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    backend.startRun(session.id);
    const response = await backend.fetch(
      `http://127.0.0.1/v1/sessions/${session.id}/stream`,
      { headers: { Authorization: `Bearer ${backend.token}` } },
    );
    // 积压正好到上限：一条也不丢。
    for (let index = 0; index < STREAM_BACKLOG - 1; index++)
      backend.streamDelta(session.id, 'text', 'a');
    backend.streamEnd(session.id);
    backend.dropStreams(session.id, false);
    const events = (await readEvents(response)) as { event: string }[];
    expect(events).toHaveLength(STREAM_BACKLOG);
    expect(events.at(-1)?.event).toBe('end');
  });
});

interface ErrBody {
  error: { code: string; message: string };
}

/** 带 Token 调模拟服务的 HTTP 接口。 */
async function call(
  backend: FakeBackend,
  method: string,
  path: string,
  body?: unknown,
): Promise<{ status: number; json: unknown }> {
  const response = await backend.fetch(`http://127.0.0.1/v1${path}`, {
    method,
    headers: {
      Authorization: `Bearer ${backend.token}`,
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return { status: response.status, json: (await response.json()) as unknown };
}

describe('FakeBackend runs', () => {
  it('lists runs newest first with their trigger kinds and cancels a running one', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '整理待办' });
    backend.startRun(session.id);
    backend.deliver(session.id);
    backend.endRun(session.id);
    const second = backend.createSession({ title: '早间简报' });
    const runId = backend.startRun(second.id);
    backend.deliverEvent(second.id, 'timer.due', '简报');

    const all = await call(backend, 'GET', '/runs');
    const allBody = all.json as { items: { status: string }[] };
    expect(allBody.items.map((run) => run.status)).toEqual([
      'running',
      'completed',
    ]);
    expect(allBody.items[0]).toMatchObject({
      id: runId,
      session_title: '早间简报',
      trigger_kinds: ['timer.due'],
      ended_at: null,
    });
    const running = await call(backend, 'GET', '/runs?status=running');
    expect((running.json as { items: unknown[] }).items).toHaveLength(1);
    expect((await call(backend, 'GET', '/runs?status=bogus')).status).toBe(400);

    expect((await call(backend, 'POST', `/runs/${runId}/cancel`)).json).toEqual(
      { cancelled: true },
    );
    expect(backend.session(second.id)).toMatchObject({
      running_run_id: null,
      last_run_status: 'cancelled',
    });
    // 已经结束的再取消：409 A0006；不存在：404 A0007。
    const again = await call(backend, 'POST', `/runs/${runId}/cancel`);
    expect([again.status, (again.json as ErrBody).error.code]).toEqual([
      409,
      'A0006',
    ]);
    expect((await call(backend, 'POST', '/runs/nope/cancel')).status).toBe(404);
  });
});

describe('FakeBackend delegation', () => {
  it('creates a child session, lists it under its parent and sends the receipt back', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession({ title: '分派' });
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '在工作区里新建 note.txt',
      callId: 'call_1',
    });
    const children = await call(
      backend,
      'GET',
      `/sessions?parent=${parent.id}`,
    );
    expect((children.json as { items: unknown[] }).items).toEqual([
      expect.objectContaining({
        id: child,
        agent: 'coder',
        harness: 'native',
        parent_id: parent.id,
        parent_call_id: 'call_1',
        title: '在工作区里新建 note.txt',
      }),
    ]);
    const root = await call(backend, 'GET', '/sessions');
    expect(
      (root.json as { items: { id: string }[] }).items.map((item) => item.id),
    ).toEqual([parent.id]);
    const task = backend.records(child).find((line) => line.kind === 'item');
    expect(task?.kind === 'item' && task.data.meta.event).toMatchObject({
      kind: 'delegation.task',
      payload: {
        parent_session_id: parent.id,
        call_id: 'call_1',
        continuation: false,
      },
    });
    backend.endRun(parent.id);

    backend.finishDelegation(child, 'completed', 'hello');
    const done = backend.records(parent.id).at(-1);
    expect(done?.kind === 'item' && done.data.meta.event).toMatchObject({
      kind: 'delegation.done',
      payload: {
        child_session_id: child,
        call_id: 'call_1',
        agent: 'coder',
        status: 'completed',
        final_text: 'hello',
      },
    });
    // 回执叫起了父会话的一次运行。
    expect(backend.session(parent.id)?.running_run_id).not.toBeNull();
    // 子会话不接受消息，也不能改名。
    expect(
      (
        await call(backend, 'POST', `/sessions/${child}/messages`, {
          client_id: 'x',
          text: 'hi',
        })
      ).status,
    ).toBe(403);
    expect(
      (await call(backend, 'PATCH', `/sessions/${child}`, { title: 'x' }))
        .status,
    ).toBe(403);
  });

  it('cancels a child: cancelled is false once it is no longer running', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: 'sleep 60',
    });
    backend.endRun(parent.id);
    expect(
      (await call(backend, 'POST', `/sessions/${child}/cancel`)).json,
    ).toEqual({ cancelled: true });
    expect(backend.session(child)?.last_run_status).toBe('cancelled');
    const done = backend.records(parent.id).at(-1);
    expect(done?.kind === 'item' && done.data.meta.event?.payload.status).toBe(
      'cancelled',
    );
    expect(
      (await call(backend, 'POST', `/sessions/${child}/cancel`)).json,
    ).toEqual({ cancelled: false });
    expect((await call(backend, 'POST', '/sessions/nope/cancel')).status).toBe(
      404,
    );
  });

  it('rejects invalid delegations with a failed tool result like the real shell', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    const other = backend.createSession();
    backend.startRun(parent.id);
    backend.startRun(other.id);
    const child = backend.delegate(parent.id, { agent: 'coder', task: '写' });
    const foreign = backend.delegate(other.id, { agent: 'coder', task: '写' });
    backend.finishDelegation(child, 'completed', 'ok');
    const cases: [Parameters<FakeBackend['tryDelegate']>[1], string][] = [
      [
        { agent: 'coder', task: '再写', continueSession: 'nope' },
        '不是本会话的子会话',
      ],
      [
        { agent: 'coder', task: '再写', continueSession: foreign },
        '不是本会话的子会话',
      ],
      [{ agent: 'ello', task: '写' }, '需要可分派的 Agent 和非空任务'],
      [{ agent: 'nobody', task: '写' }, '需要可分派的 Agent 和非空任务'],
      [{ agent: 'coder', task: '  ' }, '需要可分派的 Agent 和非空任务'],
      [
        { agent: 'claude-coder', task: '再写', continueSession: child },
        '续接的 Agent 不符',
      ],
      [
        { agent: 'coder', task: '写', cwd: '/nope' },
        '执行目录不存在或不在授权目录内',
      ],
      [
        { agent: 'coder', task: '再写', continueSession: child, cwd: '/nope' },
        '执行目录不存在或不在授权目录内',
      ],
      [
        {
          agent: 'coder',
          task: '再写',
          continueSession: child,
          cwd: '/home/owner/code',
        },
        '续接不能更改执行目录',
      ],
    ];
    const parentSession = backend.session(parent.id);
    if (!parentSession) throw new Error('missing parent session');
    const sessions = parentSession.child_count;
    for (const [init, reason] of cases) {
      expect(backend.tryDelegate(parent.id, init)).toBeNull();
      const output = backend.records(parent.id).at(-1);
      expect(output?.kind === 'item' && output.data).toMatchObject({
        item: {
          type: 'function_call_output',
          output: `Error (B2101): ${reason}`,
        },
        meta: { outcome: 'failed' },
      });
    }
    expect(backend.session(parent.id)?.child_count).toBe(sessions);
    expect(() =>
      backend.delegate(parent.id, { agent: 'coder', task: '写', cwd: '/nope' }),
    ).toThrow();
    // 合法的续接照常交付。
    expect(
      backend.tryDelegate(parent.id, {
        agent: 'coder',
        task: '再写',
        continueSession: child,
      }),
    ).toBe(child);
  });

  it('cancels a queued delegation: marks child cancelled with a session change and sends a receipt', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      callId: 'call_q',
      queuedBehind: 1,
    });
    const beforeSeq = backend.seq;
    backend.cancelDelegation(parent.id, child, 'call_c');
    const lines = backend.records(parent.id).slice(-2);
    expect(lines[0]?.kind === 'item' && lines[0].data.item).toMatchObject({
      type: 'function_call_output',
      call_id: 'call_c',
      output: JSON.stringify({
        session_id: child,
        cancelled: true,
        was: 'queued',
      }),
    });
    expect(lines[1]?.kind === 'item' && lines[1].data.meta.event).toMatchObject(
      {
        kind: 'delegation.done',
        payload: {
          child_session_id: child,
          call_id: 'call_q',
          status: 'cancelled',
        },
      },
    );
    expect(backend.session(child)).toMatchObject({
      running_run_id: null,
      last_run_status: 'cancelled',
    });
    const changes = await call(
      backend,
      'GET',
      `/changes?after=${beforeSeq}&wait=0`,
    );
    expect((changes.json as { changes: unknown[] }).changes).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ entity: 'session', entity_id: child }),
      ]),
    );
    expect(() => {
      backend.startQueued(child);
    }).toThrow();
  });

  it('pages raw records by seq like the real shell', async () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const child = backend.delegate(parent.id, {
      agent: 'claude-coder',
      task: '读文件',
    });
    expect(
      ((await call(backend, 'GET', `/sessions/${child}/raw`)).json as ErrBody)
        .error.code,
    ).toBe('A0007');
    backend.appendRaw(child, { type: 'system', subtype: 'init' });
    backend.appendRaw(child, 'not json');
    backend.appendRaw(child, { type: 'result', subtype: 'success' });
    const first = await call(backend, 'GET', `/sessions/${child}/raw?limit=2`);
    expect(first.json).toMatchObject({
      format: 'claude-code/stream-json',
      last_seq: 1,
      has_more_after: true,
    });
    expect((first.json as { lines: unknown[] }).lines[1]).toMatchObject({
      seq: 1,
      format: 'text',
      text: 'not json',
    });
    const rest = await call(backend, 'GET', `/sessions/${child}/raw?after=1`);
    expect(rest.json).toMatchObject({ last_seq: 2, has_more_after: false });
    const empty = await call(backend, 'GET', `/sessions/${child}/raw?after=2`);
    expect(empty.json).toMatchObject({
      lines: [],
      last_seq: 2,
      has_more_after: false,
    });
    expect(backend.session(child)?.raw_format).toBe('claude-code/stream-json');
  });

  it('holds a delegate for approval and runs it with the same call_id after allow, like the real shell', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const id = backend.holdDelegate(parent.id, {
      agent: 'coder',
      task: '写',
      callId: 'call_h',
    });
    const held = backend.records(parent.id).at(-1);
    if (!held) throw new Error('missing held record');
    expect(held.kind === 'item' && held.data).toMatchObject({
      item: { type: 'function_call_output', call_id: 'call_h' },
      meta: { outcome: 'success', metadata: { approval_id: id } },
    });
    // 被拦下时还没有子会话。
    expect(backend.session(parent.id)?.child_count).toBe(0);
    backend.approvals.answer(id, true);
    const child = backend.executeHeldDelegation(id);
    if (!child) throw new Error('missing child');
    expect(backend.session(child)).toMatchObject({
      parent_id: parent.id,
      parent_call_id: 'call_h',
    });
    expect(backend.approvals.get(id)).toMatchObject({
      status: 'executed',
      result: JSON.stringify({
        child_session_id: child,
        status: 'accepted',
        queued_behind: 0,
      }),
    });
    const answered = backend.records(parent.id).at(-1);
    if (!answered) throw new Error('missing answered record');
    expect(answered.kind === 'item' && answered.data.meta.event).toMatchObject({
      kind: 'approval.answered',
      payload: { approval_id: id, call_id: 'call_h', decision: 'allowed' },
    });
    const task = backend.records(child).at(-1);
    if (!task) throw new Error('missing task record');
    expect(task.kind === 'item' && task.data.meta.event).toMatchObject({
      kind: 'delegation.task',
      payload: { call_id: 'call_h', continuation: false },
    });
  });

  it('writes the shell refusal as the result when an allowed delegate fails to run', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const id = backend.holdDelegate(parent.id, {
      agent: 'coder',
      task: '写',
      cwd: '/nope',
    });
    backend.approvals.answer(id, true);
    expect(backend.executeHeldDelegation(id)).toBeNull();
    expect(backend.approvals.get(id)).toMatchObject({
      status: 'failed',
      result: '执行失败（B2101）：执行目录不存在或不在授权目录内',
    });
    const answered = backend.records(parent.id).at(-1);
    if (!answered) throw new Error('missing answered record');
    expect(answered.kind === 'item' && answered.data.meta.event).toMatchObject({
      kind: 'approval.answered',
      payload: { approval_id: id, decision: 'allowed', status: 'failed' },
    });
    expect(backend.session(parent.id)?.child_count).toBe(0);
  });

  it('runs an allowed cancel like the real executor: running, queued, refused', () => {
    const backend = new FakeBackend();
    const parent = backend.createSession();
    backend.startRun(parent.id);
    const running = backend.delegate(parent.id, { agent: 'coder', task: '慢' });
    const queued = backend.delegate(parent.id, {
      agent: 'coder',
      task: '排着',
      callId: 'call_q',
      queuedBehind: 1,
    });
    const event = (index: number) => {
      const line = backend.records(parent.id).at(index);
      return line?.kind === 'item' ? line.data.meta.event : undefined;
    };

    // 参数不对：什么都不停，结果是执行失败。
    const refused = backend.holdCancel(parent.id, running, {
      extra: { agent: 'coder' },
    });
    backend.approvals.answer(refused, true);
    backend.executeHeldDelegation(refused);
    expect(backend.approvals.get(refused)).toMatchObject({
      status: 'failed',
      result: '执行失败（B2101）：取消需要 session_id',
    });
    expect(backend.session(running)?.running_run_id).not.toBeNull();

    // 排队中的：先有已取消的回执，再有 approval.answered，结果是 {session_id, cancelled: true, was: 'queued'}。
    const withdraw = backend.holdCancel(parent.id, queued);
    backend.approvals.answer(withdraw, true);
    backend.executeHeldDelegation(withdraw);
    expect(backend.approvals.get(withdraw)?.result).toBe(
      JSON.stringify({ session_id: queued, cancelled: true, was: 'queued' }),
    );
    expect(event(-2)).toMatchObject({
      kind: 'delegation.done',
      payload: { call_id: 'call_q', status: 'cancelled' },
    });
    expect(event(-1)).toMatchObject({
      kind: 'approval.answered',
      payload: { approval_id: withdraw, decision: 'allowed' },
    });
    expect(() => {
      backend.startQueued(queued);
    }).toThrow();

    // 在跑的：停下来，结果是 {session_id, cancelled: true, was: 'running'}。
    const stop = backend.holdCancel(parent.id, running);
    backend.approvals.answer(stop, true);
    backend.executeHeldDelegation(stop);
    expect(backend.approvals.get(stop)?.result).toBe(
      JSON.stringify({ session_id: running, cancelled: true, was: 'running' }),
    );
    expect(backend.session(running)).toMatchObject({
      running_run_id: null,
      last_run_status: 'cancelled',
    });

    // 已结束的：结果是 {session_id, cancelled: false, was: 'already_ended'}。
    const late = backend.holdCancel(parent.id, running);
    backend.approvals.answer(late, true);
    backend.executeHeldDelegation(late);
    expect(backend.approvals.get(late)?.result).toBe(
      JSON.stringify({
        session_id: running,
        cancelled: false,
        was: 'already_ended',
      }),
    );
  });

  it('lists the agents', async () => {
    const backend = new FakeBackend();
    const agents = await call(backend, 'GET', '/agents');
    expect(
      (agents.json as { items: { name: string }[] }).items.map(
        (agent) => agent.name,
      ),
    ).toEqual(['agy-coder', 'claude-coder', 'coder', 'ello']);
  });
});

describe('FakeBackend timers', () => {
  it('answers like the real shell on conflicts and invalid queries', async () => {
    const backend = new FakeBackend();
    const live = backend.createTimer({ kind: 'followup' });
    const done = backend.createTimer({ kind: 'followup', status: 'done' });
    const dream = backend.createTimer({ name: 'dream', created_by: 'system' });
    const patch = (id: number, status: string) =>
      call(backend, 'PATCH', `/timers/${id}`, { status });
    // 已经是目标状态：409。
    expect(await patch(live.id, 'active')).toMatchObject({ status: 409 });
    expect((await patch(live.id, 'paused')).status).toBe(200);
    expect(await patch(live.id, 'paused')).toMatchObject({ status: 409 });
    // 不接受 done：400。
    expect(await patch(live.id, 'done')).toMatchObject({ status: 400 });
    // 已结束的：暂停、恢复、删除都是 409。
    expect(await patch(done.id, 'paused')).toMatchObject({ status: 409 });
    expect(await call(backend, 'DELETE', `/timers/${done.id}`)).toMatchObject({
      status: 409,
    });
    // 系统日程的删除是 409，并说明原因。
    const system = await call(backend, 'DELETE', `/timers/${dream.id}`);
    expect(system).toMatchObject({ status: 409 });
    expect((system.json as ErrBody).error.message).toBe('系统日程不能删除');
    // 非法筛选：400，不是空列表。
    for (const path of [
      '/timers?status=bogus',
      '/timers?kind=bogus',
      '/timers?limit=0',
      '/timers?cursor=zzz',
      '/runs?status=bogus',
      '/outbox?kind=bogus',
      '/outbox?status=bogus',
    ])
      expect(await call(backend, 'GET', path)).toMatchObject({ status: 400 });
  });

  it('lists, pauses, resumes and cancels timers; system timers cannot be deleted', async () => {
    const backend = new FakeBackend();
    const schedule = backend.createTimer({ name: '早间简报' });
    const followup = backend.createTimer({
      kind: 'followup',
      prompt: '提醒我喝水',
      next_fire_at: '2026-11-23T09:01:00.000Z',
    });
    const dream = backend.createTimer({ name: 'dream', created_by: 'system' });

    const list = await call(backend, 'GET', '/timers');
    const listBody = list.json as { items: { id: number }[] };
    expect(listBody.items.map((timer) => timer.id)).toEqual([
      dream.id,
      followup.id,
      schedule.id,
    ]);
    expect(listBody.items[2]).toMatchObject({
      cron: '0 9 * * *',
      next_fire_local: '2026-11-24T09:00:00+08:00',
    });
    expect(
      (
        (await call(backend, 'GET', '/timers?kind=followup')).json as {
          items: unknown[];
        }
      ).items,
    ).toHaveLength(1);

    const paused = await call(backend, 'PATCH', `/timers/${schedule.id}`, {
      status: 'paused',
    });
    expect((paused.json as { status: string }).status).toBe('paused');
    expect(
      (
        await call(backend, 'PATCH', `/timers/${schedule.id}`, {
          status: 'cancelled',
        })
      ).status,
    ).toBe(400);
    const resumed = await call(backend, 'PATCH', `/timers/${schedule.id}`, {
      status: 'active',
    });
    expect((resumed.json as { status: string }).status).toBe('active');

    const system = await call(backend, 'DELETE', `/timers/${dream.id}`);
    expect([system.status, (system.json as ErrBody).error.code]).toEqual([
      409,
      'A0006',
    ]);
    expect(
      (await call(backend, 'DELETE', `/timers/${followup.id}`)).json,
    ).toEqual({ id: followup.id, status: 'cancelled' });
    // 已取消的不能再暂停。
    const late = await call(backend, 'PATCH', `/timers/${followup.id}`, {
      status: 'paused',
    });
    expect(late.status).toBe(409);
    expect((await call(backend, 'GET', '/timers/999')).status).toBe(404);
  });

  it('fires a schedule into a new session and a followup into its own', () => {
    const backend = new FakeBackend();
    const home = backend.createSession({ title: '聊天' });
    const schedule = backend.createTimer({ name: '早间简报' });
    const followup = backend.createTimer({
      kind: 'followup',
      session_id: home.id,
    });
    const fired = backend.fireTimer(schedule.id);
    expect(backend.session(fired.sessionId)).toMatchObject({
      timer_id: schedule.id,
      timer_name: '早间简报',
    });
    expect(backend.timer(schedule.id)).toMatchObject({
      status: 'active',
      next_fire_local: '2026-11-25T09:00:00+08:00',
    });
    backend.endRun(fired.sessionId);
    const back = backend.fireTimer(followup.id);
    expect(back.sessionId).toBe(home.id);
    expect(backend.timer(followup.id)).toMatchObject({
      status: 'done',
      next_fire_at: null,
    });
    expect(backend.runs().map((run) => run.trigger_kinds)).toEqual([
      ['timer.due'],
      ['timer.due'],
    ]);
  });
});

describe('FakeBackend outbox', () => {
  it('lists rows across sessions and per session, filtered by kind and status', async () => {
    const backend = new FakeBackend();
    const a = backend.createSession();
    const b = backend.createSession();
    const reply = backend.addOutbox({ session_id: a.id, kind: 'reply' });
    const proactive = backend.addOutbox({ session_id: b.id });
    backend.addOutbox({ session_id: b.id, status: 'uncertain' });

    interface OutboxItem {
      id: number;
      session_id?: string;
      parts: { status: string }[];
    }
    const pro = await call(backend, 'GET', '/outbox?kind=proactive');
    const proItems = (pro.json as { items: OutboxItem[] }).items;
    expect(proItems.map((row) => row.id)).toEqual([3, proactive.id]);
    expect(proItems[0]?.session_id).toBe(b.id);
    const uncertain = await call(backend, 'GET', '/outbox?status=uncertain');
    const uncertainItems = (uncertain.json as { items: OutboxItem[] }).items;
    expect(uncertainItems).toHaveLength(1);
    expect(uncertainItems[0]?.parts[0]?.status).toBe('uncertain');
    // 会话下的列表按 id 升序，不带 session_id。
    const mine = await call(backend, 'GET', `/sessions/${b.id}/outbox`);
    const mineItems = (mine.json as { items: OutboxItem[] }).items;
    expect(mineItems.map((row) => row.id)).toEqual([2, 3]);
    expect(mineItems[0]).not.toHaveProperty('session_id');
    expect(
      (
        (await call(backend, 'GET', `/sessions/${a.id}/outbox`)).json as {
          items: OutboxItem[];
        }
      ).items[0]?.id,
    ).toBe(reply.id);
  });

  it('resolves an uncertain row either way and refuses the others', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const first = backend.addOutbox({
      session_id: session.id,
      status: 'uncertain',
    });
    const second = backend.addOutbox({
      session_id: session.id,
      status: 'uncertain',
    });
    const sent = await call(backend, 'POST', `/outbox/${first.id}/resolve`, {
      action: 'mark_sent',
    });
    expect(sent.json).toMatchObject({ status: 'sent' });
    expect(
      (sent.json as { parts: { status: string }[] }).parts[0]?.status,
    ).toBe('sent');
    const resent = await call(backend, 'POST', `/outbox/${second.id}/resolve`, {
      action: 'resend',
    });
    expect(resent.json).toMatchObject({ status: 'pending', attempts: 0 });
    expect(
      (resent.json as { parts: { status: string }[] }).parts[0]?.status,
    ).toBe('pending');
    const again = await call(backend, 'POST', `/outbox/${first.id}/resolve`, {
      action: 'resend',
    });
    expect([again.status, (again.json as ErrBody).error.code]).toEqual([
      409,
      'A0006',
    ]);
    expect(
      (
        await call(backend, 'POST', `/outbox/${second.id}/resolve`, {
          action: 'x',
        })
      ).status,
    ).toBe(400);
    expect(
      (await call(backend, 'POST', '/outbox/99/resolve', { action: 'resend' }))
        .status,
    ).toBe(404);
    const health = await call(backend, 'GET', '/health');
    expect(
      (health.json as { counts: Record<string, number> }).counts,
    ).toMatchObject({
      outbox_uncertain: 0,
      outbox_pending: 1,
    });
  });
});

describe('FakeBackend list parameters match the shell', () => {
  async function get(backend: FakeBackend, path: string): Promise<Response> {
    return backend.fetch(`http://127.0.0.1/v1${path}`, {
      headers: { Authorization: `Bearer ${backend.token}` },
    });
  }

  it('answers 400 A0004 for an empty or out-of-range limit and for a cursor it did not issue', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    for (const list of [
      '/sessions',
      '/timers',
      '/runs',
      '/approvals',
      '/outbox',
    ]) {
      for (const query of [
        'cursor=1',
        'cursor=abc',
        'limit=',
        'limit=0',
        'limit=201',
        'limit=abc',
      ]) {
        const response = await get(backend, `${list}?${query}`);
        expect(response.status, `${list}?${query}`).toBe(400);
        expect(await response.json(), `${list}?${query}`).toMatchObject({
          error: { code: 'A0004' },
        });
      }
    }
  });

  it('still reads the first page with no cursor or an empty one, and follows a cursor it issued', async () => {
    const backend = new FakeBackend();
    backend.createSession();
    backend.createSession();
    const first = (await (await get(backend, '/sessions?limit=1')).json()) as {
      next_cursor: string;
    };
    const cursor = first.next_cursor;
    expect((await get(backend, '/sessions?cursor=')).status).toBe(200);
    const second = await get(
      backend,
      `/sessions?limit=1&cursor=${encodeURIComponent(cursor)}`,
    );
    expect(second.status).toBe(200);
  });

  it('rejects an empty after or wait on the long poll', async () => {
    const backend = new FakeBackend();
    expect((await get(backend, '/changes?after=')).status).toBe(400);
    expect((await get(backend, '/changes?wait=')).status).toBe(400);
  });
});

describe('FakeBackend request bodies match the shell on extra fields', () => {
  async function send(
    backend: FakeBackend,
    method: string,
    path: string,
    body: unknown,
  ): Promise<Response> {
    return backend.fetch(`http://127.0.0.1/v1${path}`, {
      method,
      headers: {
        Authorization: `Bearer ${backend.token}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(body),
    });
  }

  it('rejects an extra field when answering an approval, changing a timer, or writing memory', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const approval = backend.approvals.add({
      sessionId: session.id,
      tool: 'bash',
      arguments: { command: 'touch a' },
    });
    const timer = backend.createTimer({ created_by: 'user' });
    const cases: [string, string, unknown][] = [
      ['POST', `/approvals/${approval.id}`, { decision: 'allow', extra: 1 }],
      ['PATCH', `/timers/${timer.id}`, { status: 'paused', extra: 1 }],
      [
        'PUT',
        '/memory/probe',
        {
          description: 'd',
          type: 'user',
          body: 'b',
          expected_revision: null,
          extra: 1,
        },
      ],
      [
        'PUT',
        '/instructions/agents_md',
        { text: 'x', expected_revision: null, extra: 1 },
      ],
    ];
    // 真实服务：审批和定时器是 A0004，记忆和指令是 B2303。
    for (const [method, path, body] of cases) {
      const response = await send(backend, method, path, body);
      expect(response.status, `${method} ${path}`).toBe(400);
      const memory = path.startsWith('/memory') || path.startsWith('/instr');
      expect(await response.json(), `${method} ${path}`).toMatchObject({
        error: { code: memory ? 'B2303' : 'A0004' },
      });
    }
    // 被拒绝的请求没有改任何东西。
    expect(backend.approvals.get(approval.id)?.status).toBe('pending');
    expect(backend.approvals.pendingCount()).toBe(1);
  });

  it('ignores an extra field when renaming a session, as the shell does', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    const response = await send(backend, 'PATCH', `/sessions/${session.id}`, {
      title: '新名字',
      extra: 1,
    });
    expect(response.status).toBe(200);
    expect(backend.session(session.id)?.title).toBe('新名字');
  });
});

describe('FakeBackend records limit', () => {
  it('defaults limit to 200, allows 1..1000, and rejects out-of-range or invalid limits with 400 A0004', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession();
    for (let index = 0; index < 1005; index++)
      backend.appendItem(session.id, {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text: `第 ${index} 条` }],
      });

    const def = await call(backend, 'GET', `/sessions/${session.id}/records`);
    expect(def.status).toBe(200);
    expect((def.json as { records: unknown[] }).records).toHaveLength(200);

    const min = await call(
      backend,
      'GET',
      `/sessions/${session.id}/records?limit=1`,
    );
    expect(min.status).toBe(200);
    expect((min.json as { records: unknown[] }).records).toHaveLength(1);

    const max = await call(
      backend,
      'GET',
      `/sessions/${session.id}/records?limit=1000`,
    );
    expect(max.status).toBe(200);
    expect((max.json as { records: unknown[] }).records).toHaveLength(1000);

    for (const bad of ['0', '-1', '1001', 'abc', '1.5', '']) {
      const response = await call(
        backend,
        'GET',
        `/sessions/${session.id}/records?limit=${bad}`,
      );
      expect(response.status, `limit=${bad}`).toBe(400);
      expect(response.json, `limit=${bad}`).toMatchObject({
        error: { code: 'A0004' },
      });
    }
  });
});
