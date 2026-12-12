import { describe, expect, it } from 'vitest';

import { ApiClient, ApiError } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import {
  SEED_BOT_IDS,
  SEED_CONNECTOR_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-seed';

function clientFor(backend: FakeBackend): ApiClient {
  return new ApiClient(
    { baseUrl: 'http://127.0.0.1:8765', token: backend.token },
    backend.fetch,
  );
}

describe('FakeBackend OpenAPI contract', () => {
  it('retires /v1/workbench (404) and serves /v1/bootstrap + /v1/health + /v1/auth/stream-ticket', async () => {
    const backend = new FakeBackend();
    const wbRes = await backend.fetch('http://127.0.0.1:8765/v1/workbench', {
      headers: { Authorization: `Bearer ${backend.token}` },
    });
    expect(wbRes.status).toBe(404);

    const api = clientFor(backend);
    const health = await api.health();
    expect(health.status).toBe('ok');
    expect(health.api_schema_version).toBe(2);

    const boot = await api.bootstrap();
    expect(boot.api_schema_version).toBe(2);
    expect(boot.bots.length).toBeGreaterThanOrEqual(3);
    expect(boot.projects.length).toBeGreaterThanOrEqual(1);

    const ticket = await api.issueStreamTicket();
    expect(ticket.ticket).toBeTruthy();
    expect(ticket.ttl_seconds).toBe(30);
  });

  it('enforces optimistic locking (409) on settings, sessions, and inbox', async () => {
    const backend = new FakeBackend();
    const api = clientFor(backend);

    const settings = await api.getSettings();
    const updated = await api.patchSettings({
      default_permission_mode: 'ask',
      expected_revision: settings.revision,
    });
    expect(updated.default_permission_mode).toBe('ask');
    expect(updated.revision).toBe(settings.revision + 1);

    await expect(
      api.patchSettings({
        default_permission_mode: 'smart_auto',
        expected_revision: settings.revision,
      }),
    ).rejects.toMatchObject({ status: 409 });

    const session = backend.addSession({ title: 'Lock test' });
    const initialRevision = session.revision;
    backend.startRun(session.id);
    backend.appendOwnerMessage(session.id, 'in-flight record');
    backend.endRun(session.id);
    const afterRun = await api.getSession(session.id);
    expect(afterRun.revision).toBe(initialRevision);
    expect(afterRun.latest_seq).toBeGreaterThan(0);

    await expect(
      api.patchSession(session.id, {
        title: 'Stale',
        expected_revision: 999,
      }),
    ).rejects.toMatchObject({ status: 409 });

    const pending = backend.inbox.find((i) => i.state === 'pending');
    if (!pending) throw new Error('expected pending inbox');
    await expect(
      api.resolveInboxItem(pending.id, {
        kind: 'cmd',
        decision: 'allow',
        remember_scope: 'once',
        decided_via: 'app',
        expected_revision: 999,
      }),
    ).rejects.toMatchObject({ status: 409 });
  });

  it('supports non-destructive Rewind + Restore by rewind_id, Fork/Promote/Merge, and Handover', async () => {
    const backend = new FakeBackend();
    const api = clientFor(backend);
    const session = backend.addSession({ title: 'DAG test' });
    backend.startRun(session.id);
    backend.appendOwnerMessage(session.id, '第一轮提问');
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '第一轮回答' }],
    });
    backend.endRun(session.id);

    const beforeRecords = await api.records(session.id);
    const firstUserSeq = beforeRecords.records.find(
      (r) =>
        r.kind === 'item' &&
        r.data.item.type === 'message' &&
        r.data.item.role === 'user',
    )?.seq;
    expect(firstUserSeq).toBeDefined();

    const rewound = await api.rewindSession(session.id, {
      before_node_id: `seq:${firstUserSeq}`,
      revert_files: false,
    });
    expect(rewound.rewind_id).toBeTruthy();
    expect(rewound.prefill_text).toBe('第一轮提问');

    const afterRewind = await api.records(session.id);
    expect(afterRewind.records.length).toBeLessThan(
      beforeRecords.records.length,
    );

    const restored = await api.restoreRewind(session.id, {
      rewind_id: rewound.rewind_id,
    });
    expect(restored.rewind_id).toBe(rewound.rewind_id);
    const afterRestore = await api.records(session.id);
    expect(afterRestore.records.length).toBe(beforeRecords.records.length);

    // Fork btw + merge + promote
    const forked = await api.forkSession(session.id, {
      mode: 'btw',
      title: '旁路讨论',
    });
    expect(forked.session.session_kind).toBe('btw');
    const merged = await api.mergeSideChat(session.id, forked.session.id, {
      mode: 'summary',
      conclusion: '结论已合并',
    });
    expect(merged.side_chat_id).toBe(forked.session.id);

    const promoted = await api.promoteSession(forked.session.id);
    expect(promoted.session_kind).toBe('project');

    // Handover
    const handed = await api.handoverSession(session.id, {
      target_bot_id: SEED_BOT_IDS.researcher,
      harness_policy: 'switch_on_next_turn',
      handoff_strategy: 'latest_status',
      transfer_worktree: true,
      auto_start_run: false,
    });
    expect(handed.session.bot_id).toBe(SEED_BOT_IDS.researcher);
  });

  it('supports Bot two-step archive vs hard delete with asset reassignment', async () => {
    const backend = new FakeBackend();
    const api = clientFor(backend);

    const created = await api.createBot({
      name: 'temp-bot',
      role: 'Tester',
      icon: 'bot',
      color: 'indigo',
      default_harness_id: 'claude',
      default_model: 'Claude Opus 5.5',
      default_effort: 'medium',
      default_fast: false,
      default_permission_mode: 'smart_auto',
      computer_target: 'local',
      allowed_skills: [],
      project_ids: [],
      enabled: true,
      paused: false,
      muted: false,
      tools_config: {
        web: true,
        browser: false,
        terminal: true,
        computer_use: false,
      },
      who_can_ask: 'owner_only',
    });
    expect(created.name).toBe('temp-bot');

    // Archive (soft delete)
    const archived = await api.deleteBot(created.id, { mode: 'archive' });
    expect(archived.mode).toBe('archive');
    expect(
      backend.bots.find((b) => b.id === created.id)?.archived_at,
    ).not.toBeNull();

    // Hard delete devLead reassigning worktrees to researcher
    const hard = await api.deleteBot(SEED_BOT_IDS.devLead, {
      mode: 'hard',
      reassign_to_bot_id: SEED_BOT_IDS.researcher,
    });
    expect(hard.mode).toBe('hard');
    expect(backend.bots.some((b) => b.id === SEED_BOT_IDS.devLead)).toBe(false);
    expect(
      backend.worktrees.some(
        (w) =>
          w.id === SEED_WORKTREE_IDS.elloConnectors &&
          w.owner_bot_id === SEED_BOT_IDS.researcher,
      ),
    ).toBe(true);
  });

  it('serves harnesses, skills, usage, observability, workflows 202, connectors write-only secrets & whitelist, and worktree lazy dev tools', async () => {
    const backend = new FakeBackend();
    const api = clientFor(backend);

    const harnesses = await api.listHarnesses();
    expect(harnesses.items.map((h) => h.harness_id)).toEqual(
      expect.arrayContaining(['claude', 'codex', 'agy', 'native']),
    );
    const skills = await api.listSkills();
    expect(skills.items.length).toBeGreaterThan(0);

    const usage = await api.getUsage({ window: '7d' });
    expect(usage.cost_usd_est).toBeGreaterThan(0);
    expect(usage.daily_series.length).toBeGreaterThan(0);

    const obs = await api.getObservabilityStatus();
    expect(obs.exporter).toBeTruthy();

    // Workflow 202 async run
    const wfList = await api.listWorkflows();
    const wf = wfList.items[0];
    if (!wf) throw new Error('expected at least one seeded workflow');
    const run = await api.triggerWorkflow(wf.id);
    expect(run.workflow_id).toBe(wf.id);

    // Connector write-only secret & whitelist CRUD
    const currentConn = backend.connectors.find(
      (c) => c.id === SEED_CONNECTOR_IDS.qq,
    );
    if (!currentConn) throw new Error('expected seeded qq connector');
    const conn = await api.updateConnector(SEED_CONNECTOR_IDS.qq, {
      secret_ref: 'super-secret-token',
      clear_secret: false,
      clear_encrypt_key: false,
      expected_revision: currentConn.revision,
    });
    expect(conn.has_secret).toBe(true);
    expect(JSON.stringify(conn)).not.toContain('super-secret-token');

    const added = await api.addConnectorWhitelist(SEED_CONNECTOR_IDS.qq, {
      peer_id: 'u-999',
      peer_kind: 'dm',
      display_name: 'Alice',
      note: 'Test user',
    });
    expect(added.peer_id).toBe('u-999');
    await api.removeConnectorWhitelist(SEED_CONNECTOR_IDS.qq, 'u-999');

    // Worktree lazy dev tools
    const tree = await api.getWorktreeTree(SEED_WORKTREE_IDS.elloMain);
    expect(tree.entries.length).toBeGreaterThan(0);
    const diff = await api.getWorktreeGitDiff(SEED_WORKTREE_IDS.elloMain);
    expect((diff.files ?? []).length).toBeGreaterThan(0);
    const prs = await api.listWorktreePrs(SEED_WORKTREE_IDS.elloMain);
    expect((prs.items ?? []).length).toBeGreaterThan(0);

    const term = await api.createWorktreeTerminal(
      SEED_WORKTREE_IDS.elloMain,
      {},
    );
    expect(term.id).toBeTruthy();

    // Unauthorized check
    const badClient = new ApiClient(
      { baseUrl: 'http://127.0.0.1:8765', token: 'wrong' },
      backend.fetch,
    );
    await expect(badClient.bootstrap()).rejects.toBeInstanceOf(ApiError);
    expect(SEED_PROJECT_IDS.ello).toBeTruthy();
  });
});
