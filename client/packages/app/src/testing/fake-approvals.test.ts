import { describe, expect, it } from 'vitest';

import { UNCERTAIN_BODY } from './fake-approvals';
import { FakeBackend } from './fake-backend';

import type { Approval, Health, Page } from '@/lib/api';

function call(
  backend: FakeBackend,
  method: string,
  path: string,
  body?: unknown,
) {
  return backend.fetch(`http://127.0.0.1/v1${path}`, {
    method,
    headers: {
      Authorization: `Bearer ${backend.token}`,
      'Content-Type': 'application/json',
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

function setup() {
  const backend = new FakeBackend();
  const session = backend.createSession({ title: '整理文件' });
  const approval = backend.approvals.add({
    sessionId: session.id,
    tool: 'bash',
    arguments: { command: 'touch approved.txt' },
  });
  return { backend, session, approval };
}

describe('FakeBackend approvals', () => {
  it('lists pending approvals, newest first, and counts them in health', async () => {
    const { backend, session } = setup();
    backend.approvals.add({
      sessionId: session.id,
      tool: 'edit',
      arguments: { file_path: 'a.txt' },
    });
    const page = (await (
      await call(backend, 'GET', '/approvals?status=pending')
    ).json()) as Page<Approval>;
    expect(page.items.map((item) => item.id)).toEqual([2, 1]);
    expect(page.items[1]).toMatchObject({
      session_title: '整理文件',
      status: 'pending',
      arguments: '{"command":"touch approved.txt"}',
    });
    const health = (await (
      await call(backend, 'GET', '/health')
    ).json()) as Health;
    expect(health.counts.approvals_pending).toBe(2);
  });

  it('pairs the asked call with a result carrying approval_id', () => {
    const { backend, session, approval } = setup();
    const lines = backend
      .records(session.id)
      .filter((line) => line.kind === 'item');
    const lastLine = lines.at(-1);
    if (!lastLine) throw new Error('missing line');
    const output = lastLine.data as {
      item: { type: string };
      meta: { metadata: unknown };
    };
    expect(output.item.type).toBe('function_call_output');
    expect(output.meta.metadata).toEqual({ approval_id: approval.id });
  });

  it('walks allowed -> executing -> executed and writes one event at the end', async () => {
    const { backend, session, approval } = setup();
    const answered = (await (
      await call(backend, 'POST', `/approvals/${approval.id}`, {
        decision: 'allow',
      })
    ).json()) as Approval;
    expect(answered).toMatchObject({ status: 'allowed', decided_via: 'app' });
    const events = () =>
      backend
        .records(session.id)
        .filter((line) => JSON.stringify(line).includes('approval.answered'));
    expect(events()).toHaveLength(0);
    backend.approvals.startExecuting(approval.id);
    expect(events()).toHaveLength(0);
    backend.approvals.finish(approval.id, '(无输出)');
    expect(events()).toHaveLength(1);
    expect(backend.approvals.get(approval.id)).toMatchObject({
      status: 'executed',
      result: '(无输出)',
    });
    const last = backend.records(session.id).at(-1);
    if (!last) throw new Error('missing record');
    expect(last.kind === 'item' && last.data.meta.event?.payload).toMatchObject(
      {
        approval_id: approval.id,
        decision: 'allowed',
        status: 'executed',
      },
    );
  });

  it('walks allowed -> executing -> failed, supports status=failed filter and includes status in event payload', async () => {
    const { backend, session, approval } = setup();
    backend.approvals.answer(approval.id, true);
    backend.approvals.startExecuting(approval.id);
    backend.approvals.fail(approval.id, '执行失败（B2101）：目录不在授权范围');
    expect(backend.approvals.get(approval.id)).toMatchObject({
      status: 'failed',
      result: '执行失败（B2101）：目录不在授权范围',
    });
    const page = (await (
      await call(backend, 'GET', '/approvals?status=failed')
    ).json()) as Page<Approval>;
    expect(page.items.map((item) => item.id)).toEqual([approval.id]);
    const last = backend.records(session.id).at(-1);
    if (!last) throw new Error('missing record');
    expect(last.kind === 'item' && last.data.meta.event?.payload).toMatchObject(
      {
        approval_id: approval.id,
        decision: 'allowed',
        status: 'failed',
      },
    );
  });

  it('denies at once with an event, and answers 409 B2013 the second time', async () => {
    const { backend, session, approval } = setup();
    const first = await call(backend, 'POST', `/approvals/${approval.id}`, {
      decision: 'deny',
    });
    expect(first.status).toBe(200);
    expect(
      backend
        .records(session.id)
        .some((line) =>
          JSON.stringify(line).includes('[approval call_approval_1 denied]'),
        ),
    ).toBe(true);
    const second = await call(backend, 'POST', `/approvals/${approval.id}`, {
      decision: 'allow',
    });
    expect(second.status).toBe(409);
    expect(
      ((await second.json()) as { error: { code: string } }).error.code,
    ).toBe('B2013');
  });

  it('turns an executing approval into uncertain after a restart', () => {
    const { backend, session, approval } = setup();
    backend.approvals.answer(approval.id, true, 'feishu');
    backend.approvals.startExecuting(approval.id);
    backend.approvals.crash(approval.id);
    expect(backend.approvals.get(approval.id)).toMatchObject({
      status: 'uncertain',
      decided_via: 'feishu',
    });
    expect(
      backend
        .records(session.id)
        .some((line) => JSON.stringify(line).includes(UNCERTAIN_BODY)),
    ).toBe(true);
  });

  it('rejects a bad body, an unknown id and a bad status filter', async () => {
    const { backend } = setup();
    expect(
      (await call(backend, 'POST', '/approvals/1', { decision: 'maybe' }))
        .status,
    ).toBe(400);
    expect(
      (await call(backend, 'POST', '/approvals/99', { decision: 'allow' }))
        .status,
    ).toBe(404);
    expect((await call(backend, 'GET', '/approvals?status=nope')).status).toBe(
      400,
    );
  });
});
