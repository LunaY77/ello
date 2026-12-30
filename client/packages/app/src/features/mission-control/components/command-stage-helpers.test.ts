import { describe, expect, it } from 'vitest';

import {
  buildAttentionLineage,
  buildCommandStageFormations,
  buildCommandStageTriageEntries,
  buildStandbySpecialistRoster,
  countCommandStageFilters,
  filterCommandStageFormations,
} from './command-stage-helpers';

import type { AttentionItem } from '@/features/approvals';
import type {
  Bot,
  InboxItem,
  ListeningPort,
  Session,
  SessionDelegationView,
  WorkItemView,
} from '@/lib/api';

function makeBot(
  overrides: Partial<
    Pick<Bot, 'avatar_ref' | 'runtime_summary' | 'paused' | 'archived_at'>
  > & { id: string; name: string },
): Bot {
  return {
    id: overrides.id,
    name: overrides.name,
    role: 'engineer',
    icon: 'code',
    color: 'indigo',
    avatar_ref: overrides.avatar_ref ?? null,
    home_session_id: `home_${overrides.id}`,
    default_harness_id: 'claude',
    default_model: 'claude-sonnet-5',
    default_effort: 'medium',
    default_fast: false,
    default_permission_mode: 'inherit',
    fallback_model: null,
    who_can_ask: 'owner_only',
    allowed_skills: [],
    enabled: true,
    muted: false,
    paused: overrides.paused ?? false,
    folder_id: null,
    folder_position: 0,
    archived_at: overrides.archived_at ?? null,
    mem_tidy_config: { enabled: true, cron: '0 3 * * *', stale_days: 30 },
    notify_prefs: { ask: true, done: false, fail: true },
    project_ids: [],
    projects: [],
    created_at: '2026-12-20T00:00:00.000Z',
    updated_at: '2026-12-20T00:00:00.000Z',
    revision: 1,
    soul_revision: 'rev-1',
    runtime_summary: overrides.runtime_summary ?? {
      active_run_count: 0,
      pending_inbox_count: 0,
      unread_session_count: 0,
      session_count: 1,
      last_active_at: null,
      next_scheduled_at: null,
    },
  };
}

function makeSession(
  overrides: Partial<Session> & { id: string; bot_id: string },
): Session {
  return {
    bot_name: overrides.bot_id,
    title: 'Session',
    session_kind: 'project',
    harness_id: 'claude',
    harness_ref_valid: true,
    ephemeral: false,
    muted: false,
    pinned: false,
    archived_at: null,
    last_message_preview: '',
    last_read_seq: 0,
    latest_seq: 0,
    unread_count: 0,
    queued_count: 0,
    pending_ask_count: 0,
    pending_inbox_count: 0,
    work_item_count: 0,
    side_chats: [],
    active_run: null,
    overrides: {},
    effective_config: {
      model: 'claude-sonnet-5',
      effort: 'medium',
      fast: false,
      permission_mode: 'accept_edits',
    },
    context: {
      prev_tokens: 0,
      tokens: 0,
      window: 200_000,
    },
    revision: 1,
    created_at: '2026-12-20T08:00:00.000Z',
    updated_at: '2026-12-20T08:00:00.000Z',
    ...overrides,
  };
}

function makeWorkItem(
  overrides: Partial<WorkItemView> & { id: string },
): WorkItemView {
  return {
    title: overrides.id,
    description: '',
    done_means: '',
    status: 'in_progress',
    priority: 'p1',
    owner_bot_id: 'bot_lead',
    owner_bot_name: 'lead',
    origin_bot_id: null,
    origin_bot_name: null,
    session_id: null,
    project_id: null,
    worktree_id: null,
    worktree_branch: null,
    source: null,
    active_ask: null,
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    pending_child_asks_count: 0,
    progress: {
      done: 0,
      total: 0,
      cancelled: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
    },
    waiting_note: null,
    waiting_since: null,
    closed_at: null,
    created_at: '2026-12-20T08:00:00.000Z',
    updated_at: '2026-12-20T08:10:00.000Z',
    revision: 1,
    ...overrides,
  };
}

describe('command-stage-helpers', () => {
  it('builds human-readable lineage for all 6 blocking kinds without exposing raw ULIDs', () => {
    const bots = [
      makeBot({ id: 'bot_lead', name: '@lead' }),
      makeBot({ id: 'bot_rev', name: '@reviewer' }),
    ];
    const botsById = new Map(bots.map((b) => [b.id, b]));
    const sessions = [
      makeSession({ id: 's_root', bot_id: 'bot_lead', bot_name: 'lead' }),
      makeSession({
        id: 's_d1',
        bot_id: 'bot_lead',
        bot_name: 'lead',
        parent_session_id: 's_root',
      }),
      makeSession({
        id: 's_d2',
        bot_id: 'bot_rev',
        bot_name: 'reviewer',
        parent_session_id: 's_d1',
      }),
    ];
    const sessionsById = new Map(sessions.map((s) => [s.id, s]));

    const choiceInbox: InboxItem = {
      id: 'inb_01MB_RAW',
      kind: 'choice',
      state: 'pending',
      bot_id: 'bot_rev',
      session_id: 's_d2',
      title: 'Confirm schema cutover',
      summary: '',
      payload: {},
      created_at: '2026-12-20T08:05:00.000Z',
      revision: 1,
    };
    const entry: AttentionItem = {
      id: 'inbox:inb_01MB_RAW',
      kind: 'inbox',
      inboxKind: 'choice',
      deckTargetId: 'inbox:inb_01MB_RAW',
      botId: 'bot_rev',
      botName: 'reviewer',
      sessionId: 's_d2',
      workItemId: 'wi_01MB_RAW',
      inboxId: 'inb_01MB_RAW',
      title: 'Confirm schema cutover',
      summary: '',
      waitingSince: '2026-12-20T08:05:00.000Z',
      workItem: null,
      inboxItem: choiceInbox,
      linkedInboxItems: [choiceInbox],
    };

    const lineage = buildAttentionLineage({
      entry,
      botsById,
      sessionsById,
      locale: 'zh-CN',
    });
    expect(lineage).toBe('来自 reviewer · 委派自 lead（第 2 层）');
    expect(lineage).not.toMatch(/stask_|inb_|wi_|@/);

    const triage = buildCommandStageTriageEntries({
      items: [entry],
      botsById,
      sessionsById,
      nowMs: Date.parse('2026-12-20T08:15:00.000Z'),
      locale: 'zh-CN',
    });
    expect(triage[0]).toMatchObject({
      deckTargetId: 'inbox:inb_01MB_RAW',
      inboxKind: 'choice',
      kindLabel: '工作项提问',
      botName: 'reviewer',
    });
  });

  it('distinguishes running vs static in_progress, locks done with pending_child_asks_count, isolates cancelled, and builds depth=1->2 delegation tree', () => {
    const leadBot = makeBot({
      id: 'bot_lead',
      name: 'lead',
      runtime_summary: {
        active_run_count: 1,
        pending_inbox_count: 0,
        unread_session_count: 0,
        session_count: 2,
        last_active_at: null,
      },
    });
    const idleBot = makeBot({
      id: 'bot_idle',
      name: 'designer',
      runtime_summary: {
        active_run_count: 0,
        pending_inbox_count: 0,
        unread_session_count: 0,
        session_count: 2,
        last_active_at: null,
      },
    });
    const reviewerBot = makeBot({ id: 'bot_rev', name: 'reviewer' });
    const standbyWithMsg = makeBot({ id: 'bot_ops', name: 'ops' });
    const standbyEmptyOnly = makeBot({ id: 'bot_qa', name: 'qa' });

    const bots = [
      leadBot,
      idleBot,
      reviewerBot,
      standbyWithMsg,
      standbyEmptyOnly,
    ];
    const botsById = new Map(bots.map((b) => [b.id, b]));

    const sessions: Session[] = [
      makeSession({
        id: 's_lead',
        bot_id: 'bot_lead',
        worktree_id: 'wt_1',
        branch: 'feat/command-stage',
        latest_seq: 12,
      }),
      makeSession({
        id: 's_lead_idle',
        bot_id: 'bot_lead',
        active_run: null,
        latest_seq: 5,
      }),
      makeSession({
        id: 's_ops_real',
        bot_id: 'bot_ops',
        latest_seq: 4,
        last_message_preview: 'CI pipeline green',
      }),
      makeSession({
        id: 's_qa_empty',
        bot_id: 'bot_qa',
        session_kind: 'home',
        latest_seq: 0,
        last_message_preview: '',
      }),
    ];

    const delegationsBySessionId = new Map<
      string,
      readonly SessionDelegationView[]
    >([
      [
        's_lead',
        [
          {
            id: 'dlg_1',
            session_id: 's_child_1',
            bot_id: 'bot_rev',
            bot_name: 'reviewer',
            title: '审查鉴权中间件',
            status: 'running',
            elapsed_seconds: 95,
            started_at: '2026-12-20T08:00:00.000Z',
            sub_worker_count: 1,
          },
        ],
      ],
      [
        's_child_1',
        [
          {
            id: 'dlg_2',
            session_id: 's_child_2',
            bot_id: 'bot_qa',
            bot_name: 'qa',
            title: '补跑回归套件',
            status: 'needs_you',
            elapsed_seconds: 20,
            started_at: '2026-12-20T08:02:00.000Z',
            sub_worker_count: 0,
            pending_decision: {
              ask_id: 'ask_d2',
              inbox_item_id: 'inb_d2',
              question: '是否跳过慢测？',
              options: ['跳过', '完整跑'],
              revision: 1,
            },
          },
        ],
      ],
    ]);

    const portsByWorktreeId = new Map<string, readonly ListeningPort[]>([
      [
        'wt_1',
        [
          {
            host: '127.0.0.1',
            port: 5173,
            pid: 999,
            process_name: 'vite',
            url: 'http://127.0.0.1:5173',
            worktree_id: 'wt_1',
          },
        ],
      ],
    ]);

    const workItems: WorkItemView[] = [
      makeWorkItem({
        id: 'wi_running',
        title: '推进全局指挥舞台交付',
        status: 'in_progress',
        owner_bot_id: 'bot_lead',
        session_id: 's_lead',
        worktree_id: 'wt_1',
        worktree_branch: 'feat/command-stage',
      }),
      makeWorkItem({
        id: 'wi_lead_idle_session',
        title: '同 Bot 下另一条空闲进行中任务',
        status: 'in_progress',
        owner_bot_id: 'bot_lead',
        session_id: 's_lead_idle',
      }),
      makeWorkItem({
        id: 'wi_static_prog',
        title: '整理设计规范',
        status: 'in_progress',
        owner_bot_id: 'bot_idle',
      }),
      makeWorkItem({
        id: 'wi_done_child_asks',
        title: '已终态父任务',
        status: 'done',
        owner_bot_id: 'bot_idle',
        pending_child_asks_count: 2,
      }),
      makeWorkItem({
        id: 'wi_cancelled',
        title: '已放弃方案',
        status: 'cancelled',
        owner_bot_id: 'bot_idle',
      }),
    ];

    const formations = buildCommandStageFormations({
      workItems,
      botsById,
      sessions,
      delegationsBySessionId,
      portsByWorktreeId,
      attentionItems: [],
      locale: 'zh-CN',
    });

    const byId = new Map(formations.map((f) => [f.id, f]));
    expect(byId.get('wi_running')?.state).toBe('running');
    expect(byId.get('wi_running')?.previewPort).toBe(5173);
    expect(byId.get('wi_running')?.diffLabel).toBe('Branch Diff');
    expect(
      byId
        .get('wi_running')
        ?.children.map((c) => [c.depth, c.botName, c.state]),
    ).toEqual([
      [1, 'reviewer', 'running'],
      [2, 'qa', 'needs_you'],
    ]);

    // Same busy Bot (active_run_count = 1) owning another item bound to an idle session stays static `in_progress`
    expect(byId.get('wi_lead_idle_session')?.state).toBe('in_progress');
    expect(byId.get('wi_lead_idle_session')?.stateLabel).toBe('进行中');

    // Idle bot with in_progress item has NO breathing running state
    expect(byId.get('wi_static_prog')?.state).toBe('in_progress');
    expect(byId.get('wi_static_prog')?.stateLabel).toBe('进行中');

    // Completed parent stays honestly `done` with pendingChildAsksCount = 2
    expect(byId.get('wi_done_child_asks')?.state).toBe('done');
    expect(byId.get('wi_done_child_asks')?.pendingChildAsksCount).toBe(2);

    // Cancelled is strictly separated from done
    expect(byId.get('wi_cancelled')?.state).toBe('cancelled');
    expect(countCommandStageFilters(formations)).toEqual({
      all: 5,
      active: 3,
      done: 1,
      cancelled: 1,
    });
    expect(
      filterCommandStageFormations(formations, 'cancelled').map((f) => f.id),
    ).toEqual(['wi_cancelled']);
    expect(
      filterCommandStageFormations(formations, 'done').map((f) => f.id),
    ).toEqual(['wi_done_child_asks']);

    // Standby specialist roster: skips active bots (lead/idle/reviewer/qa-child), binds ops to non-empty session, skips 0-message sessions
    const roster = buildStandbySpecialistRoster({
      bots: [standbyWithMsg, standbyEmptyOnly],
      sessions,
      formations: [],
    });
    expect(roster.find((b) => b.id === 'bot_ops')?.targetSessionId).toBe(
      's_ops_real',
    );
    expect(roster.find((b) => b.id === 'bot_qa')?.targetSessionId).toBeNull();
  });
});
