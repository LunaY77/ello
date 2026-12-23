import { describe, expect, it } from 'vitest';

import {
  extractLinkedWorkItemId,
  mapConnectionPhaseToHostStatus,
  projectChromeAttention,
  projectSidebarWorkspace,
  projectTopBarRoute,
  resolveSessionOriginBotName,
} from './chrome-live-mappers';

import type { Bot, InboxItem, Session, WorkItemView } from '@/lib/api';

const NOW_MS = Date.parse('2026-12-23T10:00:00.000Z');

function buildBot(overrides: Partial<Bot> & { id: string; name: string }): Bot {
  const stamp = '2026-12-23T09:00:00.000Z';
  return {
    allowed_skills: [],
    archived_at: null,
    avatar_ref: 'preset:lead',
    color: 'indigo',
    computer_target: 'local',
    created_at: stamp,
    default_effort: 'medium',
    default_fast: false,
    default_harness_id: 'claude',
    default_model: 'claude-sonnet-4-5',
    default_permission_mode: 'accept_edits',
    enabled: true,
    fallback_model: null,
    folder_id: null,
    folder_position: 0,
    home_session_id: `home-${overrides.id}`,
    icon: 'code',
    mem_tidy_config: { cron: '', enabled: false, stale_days: 30 },
    muted: false,
    notify_prefs: { ask: true, done: true, fail: true },
    patrol_config: { enabled: false, every_sec: 0, precheck_cmd: null },
    paused: false,
    project_ids: [],
    projects: [],
    revision: 1,
    role: 'Developer',
    runtime_summary: {
      active_run_count: 0,
      last_active_at: stamp,
      next_scheduled_at: null,
      pending_inbox_count: 0,
      session_count: 1,
      unread_session_count: 0,
    },
    soul_revision: 'r1',
    updated_at: stamp,
    who_can_ask: 'owner_only',
    ...overrides,
  };
}

function buildSession(
  overrides: Partial<Session> & { id: string; bot_id: string; title: string },
): Session {
  const stamp = '2026-12-23T09:30:00.000Z';
  return {
    active_run: null,
    archived_at: null,
    bot_name: 'Lead',
    branch: null,
    cli_resume_command: null,
    context: {
      breakdown: null,
      prev_tokens: 0,
      tokens: 0,
      window: 200_000,
    },
    created_at: stamp,
    effective_config: {
      computer_target: 'local',
      effort: 'medium',
      fallback_model: null,
      fast: false,
      model: 'claude-sonnet-4-5',
      permission_mode: 'accept_edits',
    },
    ephemeral: false,
    forked_at_node_id: null,
    forked_from_session_id: null,
    harness_id: 'claude',
    harness_ref_valid: true,
    last_message_preview: '',
    last_read_seq: 0,
    last_suggestion: null,
    latest_seq: 1,
    muted: false,
    origin_bot_id: null,
    origin_bot_name: null,
    origin_workflow_id: null,
    origin_workflow_name: null,
    overrides: {},
    parent_call_id: null,
    parent_session_id: null,
    pinned: false,
    project_id: null,
    queued_count: 0,
    revision: 1,
    session_kind: 'project',
    side_chats: [],
    unread_count: 0,
    updated_at: stamp,
    worktree_id: null,
    ...overrides,
  };
}

describe('chrome-live-mappers (Node pure logic)', () => {
  it('extracts real work_item_id/item_id while rejecting inb_* identifiers', () => {
    expect(extractLinkedWorkItemId({ work_item_id: 'wi_42' })).toBe('wi_42');
    expect(extractLinkedWorkItemId({ item_id: 'wi_99' })).toBe('wi_99');
    expect(extractLinkedWorkItemId({ item_id: 'inb_123' })).toBeNull();
    expect(extractLinkedWorkItemId({ work_item_id: 'inb-456' })).toBeNull();
    expect(extractLinkedWorkItemId(null)).toBeNull();
  });

  it('deduplicates linked pending inbox items against needs_you work items and orders longest-waiting first', () => {
    const bots = [
      buildBot({ id: 'b1', name: '@Lead' }),
      buildBot({ id: 'b2', name: 'Ops' }),
    ];
    const botsById = new Map(bots.map((b) => [b.id, b]));
    const workItems: WorkItemView[] = [
      {
        active_ask: null,
        blocked_by_item_ids: [],
        closed_at: null,
        created_at: '2026-12-23T09:10:00.000Z',
        depth: 0,
        description: '',
        done_means: '',
        github_pr_snapshot: null,
        id: 'wi-older',
        origin_bot_id: null,
        origin_bot_name: null,
        owner_bot_id: 'b1',
        owner_bot_name: '@Lead',
        parent_item_id: null,
        pending_inbox_count: 1,
        pending_inbox_ids: ['inb-linked'],
        priority: 'p1',
        progress: {
          cancelled: 0,
          done: 0,
          in_progress: 0,
          needs_you: 1,
          total: 1,
          waiting: 0,
        },
        project_id: null,
        revision: 1,
        session_id: 'sess-1',
        source: null,
        status: 'needs_you',
        swarm_task_id: null,
        title: 'Approve architecture',
        updated_at: '2026-12-23T09:59:00.000Z',
        waiting_note: null,
        waiting_since: 'invalid-date',
        worktree_branch: null,
        worktree_id: null,
      },
    ];
    const pendingInbox: InboxItem[] = [
      {
        args_hash: null,
        bot_id: 'b1',
        call_id: null,
        created_at: '2026-12-23T09:11:00.000Z',
        decided_via: null,
        expires_at: null,
        id: 'inb-linked',
        kind: 'choice',
        outcome: null,
        payload: { work_item_id: 'wi-older' },
        resolution: null,
        resolved_at: null,
        revision: 1,
        run_id: null,
        session_id: 'sess-1',
        state: 'pending',
        summary: '',
        title: 'Approve architecture',
      },
      {
        args_hash: null,
        bot_id: 'b2',
        call_id: null,
        created_at: '2026-12-23T09:40:00.000Z',
        decided_via: null,
        expires_at: null,
        id: 'inb-cmd',
        kind: 'cmd',
        outcome: null,
        payload: {},
        resolution: null,
        resolved_at: null,
        revision: 1,
        run_id: null,
        session_id: 'sess-2',
        state: 'pending',
        summary: '',
        title: 'Allow db migrate?',
      },
    ];

    const summary = projectChromeAttention({
      needsYouWorkItems: workItems,
      pendingInbox,
      botsById,
      nowMs: NOW_MS,
      locale: 'en',
    });

    expect(summary.totalCount).toBe(2);
    expect(summary.items.map((item) => item.id)).toEqual([
      'work_item:wi-older',
      'inbox:inb-cmd',
    ]);
    expect(summary.items[0]?.botName).toBe('Lead');
    expect(summary.items[0]?.waitingDuration).toBe('50m');
    expect(summary.countByBotId.get('b1')).toBe(1);
    expect(summary.countByBotId.get('b2')).toBe(1);
    expect(summary.attentionSessionIds.has('sess-1')).toBe(true);
    expect(summary.attentionSessionIds.has('sess-2')).toBe(true);
  });

  it('resolves cross-bot delegation origin via parent_session_id and suppresses muted bot unread counts', () => {
    const lead = buildBot({ id: 'b-lead', name: '@Lead' });
    const mutedWorker = buildBot({
      id: 'b-worker',
      name: 'Worker',
      muted: true,
      runtime_summary: {
        active_run_count: 1,
        last_active_at: '2026-12-23T09:50:00.000Z',
        next_scheduled_at: null,
        pending_inbox_count: 0,
        session_count: 2,
        unread_session_count: 4,
      },
    });
    const archivedBot = buildBot({
      id: 'b-archived',
      name: 'Archived',
      archived_at: '2026-12-22T00:00:00.000Z',
    });

    const parentSession = buildSession({
      id: 's-parent',
      bot_id: 'b-lead',
      bot_name: '@Lead',
      session_kind: 'home',
      title: 'Home',
    });
    const delegatedSession = buildSession({
      id: 's-child',
      bot_id: 'b-worker',
      bot_name: 'Worker',
      session_kind: 'delegation',
      parent_session_id: 's-parent',
      title: 'Implement live sidebar',
      unread_count: 2,
      active_run: {
        id: 'r-1',
        status: 'running',
        started_at: '2026-12-23T09:51:00.000Z',
      },
    });

    const sessionsById = new Map([
      [parentSession.id, parentSession],
      [delegatedSession.id, delegatedSession],
    ]);
    const botsById = new Map([
      [lead.id, lead],
      [mutedWorker.id, mutedWorker],
    ]);

    expect(
      resolveSessionOriginBotName(delegatedSession, sessionsById, botsById),
    ).toBe('Lead');

    const attention = projectChromeAttention({
      needsYouWorkItems: [],
      pendingInbox: [],
      botsById,
      nowMs: NOW_MS,
      locale: 'en',
    });

    const workspace = projectSidebarWorkspace({
      bots: [lead, mutedWorker, archivedBot],
      folders: [],
      sessions: [parentSession, delegatedSession],
      attention,
      collapsedFolderIds: [],
      spacesByKey: {},
      activeSessionId: null,
      nowMs: NOW_MS,
      locale: 'en',
      allSessionsLoaded: true,
      attentionLoaded: true,
    });

    expect(workspace.ungroupedBots.map((b) => b.id)).toEqual([
      'b-worker',
      'b-lead',
    ]);
    const workerView = workspace.ungroupedBots[0];
    expect(workerView?.unreadCount).toBe(0);
    expect(workerView?.status).toBe('running');
    expect(workerView?.activeSessions).toHaveLength(1);
    expect(workerView?.activeSessions?.[0]?.delegatedFromBotName).toBe('Lead');
  });

  it('projects 3-level topbar route states and maps connection phases cleanly', () => {
    const bot = buildBot({
      id: 'b1',
      name: '@Lead',
      runtime_summary: {
        active_run_count: 0,
        last_active_at: null,
        next_scheduled_at: null,
        pending_inbox_count: 0,
        session_count: 5,
        unread_session_count: 0,
      },
    });
    const session = buildSession({
      id: 's1',
      bot_id: 'b1',
      bot_name: '@Lead',
      title: 'Release Sync',
      origin_workflow_name: 'Nightly Check',
    });

    expect(
      projectTopBarRoute({
        route: { kind: 'home', botId: null, sessionId: null },
        bots: [bot],
        sessions: [session],
        locale: 'en',
      }).zoomLevel,
    ).toBe('all-bots');

    const botLevel = projectTopBarRoute({
      route: { kind: 'bot', botId: 'b1', sessionId: null },
      bots: [bot],
      sessions: [session],
      locale: 'en',
    });
    expect(botLevel.zoomLevel).toBe('bot-sessions');
    expect(botLevel.activeBot?.name).toBe('Lead');
    expect(botLevel.activeBot?.sessionCount).toBe(5);

    const sessionLevel = projectTopBarRoute({
      route: { kind: 'session', botId: null, sessionId: 's1' },
      bots: [bot],
      sessions: [session],
      locale: 'en',
    });
    expect(sessionLevel.zoomLevel).toBe('session');
    expect(sessionLevel.activeSession?.title).toBe('Release Sync');
    expect(sessionLevel.activeSession?.source).toBe('Nightly Check');

    expect(mapConnectionPhaseToHostStatus('live')).toBe('online');
    expect(mapConnectionPhaseToHostStatus('connecting')).toBe('reconnecting');
    expect(mapConnectionPhaseToHostStatus('offline')).toBe('offline');
    expect(mapConnectionPhaseToHostStatus('unauthorized')).toBe('offline');
  });
});
