import { describe, expect, it } from 'vitest';

import {
  extractLinkedWorkItemId,
  mapConnectionPhaseToHostStatus,
  projectBotLiveSessions,
  projectChromeAttention,
  projectSidebarWorkspace,
  projectTopBarRoute,
  resolveBotDirectSessionId,
  resolveSessionOriginBotName,
  sanitizeChromeAvatarRef,
} from './chrome-live-mappers';
import {
  classifySidebarBreakpoint,
  cycleThemeMode,
  MAX_VISIBLE_LIVE_SESSIONS,
  shouldAutoCollapseSidebar,
} from './chrome-types';

import type { Bot, InboxItem, Session, WorkItemView } from '@/lib/api';

const NOW_MS = Date.parse('2026-12-23T10:00:00.000Z');

function buildBot(overrides: Partial<Bot> & { id: string; name: string }): Bot {
  const stamp = '2026-12-23T09:00:00.000Z';
  return {
    allowed_skills: [],
    archived_at: null,
    avatar_ref: 'preset:lead',
    color: 'indigo',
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
    origin_automation_id: null,
    origin_automation_name: null,
    overrides: {},
    parent_call_id: null,
    parent_session_id: null,
    pending_ask_count: 0,
    pending_inbox_count: 0,
    pinned: false,
    project_id: null,
    queued_count: 0,
    revision: 1,
    session_kind: 'project',
    side_chats: [],
    unread_count: 0,
    updated_at: stamp,
    work_item_count: 0,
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
        closed_at: null,
        created_at: '2026-12-23T09:10:00.000Z',
        description: '',
        done_means: '',
        github_pr_snapshot: null,
        id: 'wi-older',
        origin_bot_id: null,
        origin_bot_name: null,
        owner_bot_id: 'b1',
        owner_bot_name: '@Lead',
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
      origin_automation_name: 'Nightly Check',
    });

    expect(
      projectTopBarRoute({
        route: { kind: 'home', botId: null, sessionId: null },
        bots: [bot],
        sessions: [session],
        locale: 'en',
      }).zoomLevel,
    ).toBe('all-bots');

    const tasksPage = projectTopBarRoute({
      route: { kind: 'mission-control', botId: null, sessionId: null },
      bots: [bot],
      sessions: [session],
      locale: 'zh-CN',
    });
    expect(tasksPage.zoomLevel).toBe('global-page');
    expect(tasksPage.globalPage).toEqual({
      id: 'tasks',
      title: { zh: '任务', en: 'Tasks' },
    });

    const automationsPage = projectTopBarRoute({
      route: { kind: 'automations', botId: null, sessionId: null },
      bots: [bot],
      sessions: [session],
      locale: 'zh-CN',
    });
    expect(automationsPage.zoomLevel).toBe('global-page');
    expect(automationsPage.globalPage).toEqual({
      id: 'automations',
      title: { zh: '自动化', en: 'Automations' },
    });

    const connectorsPage = projectTopBarRoute({
      route: { kind: 'connectors', botId: null, sessionId: null },
      bots: [bot],
      sessions: [session],
      locale: 'zh-CN',
    });
    expect(connectorsPage.zoomLevel).toBe('global-page');
    expect(connectorsPage.globalPage).toEqual({
      id: 'connectors',
      title: { zh: '连接器', en: 'Connectors' },
    });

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

  it('sanitizes bot avatar_ref across all attention, sidebar, and topbar projection paths', () => {
    // Allowlist: preset, raster Base64 DataURL within 2 MiB, cred-free https, loopback http, safe relative raster path
    expect(sanitizeChromeAvatarRef('preset:lead')).toBe('preset:lead');
    expect(sanitizeChromeAvatarRef('data:image/png;base64,iVBORw0KGgo=')).toBe(
      'data:image/png;base64,iVBORw0KGgo=',
    );
    expect(
      sanitizeChromeAvatarRef('data:image/webp;base64,UklGRh4AAABXRUJQ'),
    ).toBe('data:image/webp;base64,UklGRh4AAABXRUJQ');
    expect(sanitizeChromeAvatarRef('https://avatars.example.com/u/1.png')).toBe(
      'https://avatars.example.com/u/1.png',
    );
    expect(sanitizeChromeAvatarRef('http://127.0.0.1:8080/avatar.png')).toBe(
      'http://127.0.0.1:8080/avatar.png',
    );
    expect(sanitizeChromeAvatarRef('http://localhost:3000/bot.gif')).toBe(
      'http://localhost:3000/bot.gif',
    );
    expect(sanitizeChromeAvatarRef('/assets/bot-lead.png')).toBe(
      '/assets/bot-lead.png',
    );

    // Denylist: SVG data URLs, oversized DataURL, javascript:, blob:, file://, public http://, credentialed URLs, traversal, SVG path, control chars
    expect(
      sanitizeChromeAvatarRef('data:image/svg+xml;base64,PHN2Zz48L3N2Zz4='),
    ).toBeNull();
    expect(
      sanitizeChromeAvatarRef('data:image/svg+xml,<svg onload=alert(1)>'),
    ).toBeNull();
    expect(sanitizeChromeAvatarRef('data:image/png;base64,')).toBeNull();
    expect(
      sanitizeChromeAvatarRef(`data:image/png;base64,${'A'.repeat(2_800_000)}`),
    ).toBeNull();
    expect(sanitizeChromeAvatarRef('javascript:alert(1)')).toBeNull();
    expect(sanitizeChromeAvatarRef('blob:https://example.com/123')).toBeNull();
    expect(sanitizeChromeAvatarRef('file:///etc/passwd')).toBeNull();
    expect(
      sanitizeChromeAvatarRef('http://evil.example/avatar.png'),
    ).toBeNull();
    expect(
      sanitizeChromeAvatarRef('https://user:pass@evil.example/avatar.png'),
    ).toBeNull();
    expect(sanitizeChromeAvatarRef('/assets/../secret.png')).toBeNull();
    expect(sanitizeChromeAvatarRef('/assets/xss.svg')).toBeNull();
    expect(sanitizeChromeAvatarRef('//evil.example/avatar.png')).toBeNull();
    expect(sanitizeChromeAvatarRef('https:///@evil.com/a.png')).toBeNull();
    expect(sanitizeChromeAvatarRef('http:///localhost/a.png')).toBeNull();
    expect(
      sanitizeChromeAvatarRef('https://@cdn.example.com/a.png'),
    ).toBeNull();
    expect(
      sanitizeChromeAvatarRef('https://example.com/a.png);background:red'),
    ).toBeNull();
    expect(sanitizeChromeAvatarRef('preset:lead\n')).toBeNull();
    expect(sanitizeChromeAvatarRef('preset:le\x00ad')).toBeNull();
    expect(sanitizeChromeAvatarRef('PRESET:LEAD')).toBe('preset:lead');

    // Verify all 6 mapper sites sanitize untrusted bot.avatar_ref to null
    const maliciousBot = buildBot({
      id: 'b-xss',
      name: 'UnsafeBot',
      avatar_ref: 'data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=',
    });
    const botsById = new Map([[maliciousBot.id, maliciousBot]]);
    const wi: WorkItemView = {
      active_ask: null,
      closed_at: null,
      created_at: '2026-12-23T09:10:00.000Z',
      description: '',
      done_means: '',
      github_pr_snapshot: null,
      id: 'wi-xss',
      origin_bot_id: null,
      origin_bot_name: null,
      owner_bot_id: maliciousBot.id,
      owner_bot_name: maliciousBot.name,
      pending_inbox_count: 0,
      pending_inbox_ids: [],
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
      session_id: null,
      source: null,
      status: 'needs_you',
      swarm_task_id: null,
      title: 'Work item',
      updated_at: '2026-12-23T09:10:00.000Z',
      waiting_note: null,
      waiting_since: '2026-12-23T09:10:00.000Z',
      worktree_branch: null,
      worktree_id: null,
    };
    const choiceInbox: InboxItem = {
      args_hash: null,
      bot_id: maliciousBot.id,
      call_id: null,
      created_at: '2026-12-23T09:15:00.000Z',
      decided_via: null,
      expires_at: null,
      id: 'inb-choice',
      kind: 'choice',
      outcome: null,
      payload: { work_item_id: 'wi-other' },
      resolution: null,
      resolved_at: null,
      revision: 1,
      run_id: null,
      session_id: null,
      state: 'pending',
      summary: '',
      title: 'Unattached choice',
    };
    const cmdInbox: InboxItem = {
      args_hash: null,
      bot_id: maliciousBot.id,
      call_id: null,
      created_at: '2026-12-23T09:20:00.000Z',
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
      session_id: null,
      state: 'pending',
      summary: '',
      title: 'Standalone cmd',
    };

    const attn = projectChromeAttention({
      needsYouWorkItems: [wi],
      pendingInbox: [choiceInbox, cmdInbox],
      botsById,
      nowMs: NOW_MS,
      locale: 'en',
    });
    expect(attn.items).toHaveLength(3);
    for (const item of attn.items) {
      expect(item.botAvatar).toBeNull();
    }

    const ws = projectSidebarWorkspace({
      bots: [maliciousBot],
      folders: [],
      sessions: [],
      attention: attn,
      collapsedFolderIds: [],
      activeSessionId: null,
      nowMs: NOW_MS,
      locale: 'en',
      allSessionsLoaded: true,
      attentionLoaded: true,
    });
    expect(ws.ungroupedBots[0]?.avatar).toBeNull();

    const sess = buildSession({
      id: 'sess-xss',
      bot_id: maliciousBot.id,
      bot_name: maliciousBot.name,
      title: 'Chat',
    });
    expect(
      projectTopBarRoute({
        route: { kind: 'session', botId: null, sessionId: sess.id },
        bots: [maliciousBot],
        sessions: [sess],
        locale: 'en',
      }).activeBot?.avatar,
    ).toBeNull();
    expect(
      projectTopBarRoute({
        route: { kind: 'bot', botId: maliciousBot.id, sessionId: null },
        bots: [maliciousBot],
        sessions: [sess],
        locale: 'en',
      }).activeBot?.avatar,
    ).toBeNull();
  });

  it('guards against Object.prototype lookups and returns 0 unread when allSessionsLoaded is true with 0 sessions', () => {
    const inheritedPayload = Object.create({
      work_item_id: 'wi_inherited',
    }) as Record<string, unknown>;
    expect(extractLinkedWorkItemId(inheritedPayload)).toBeNull();

    const protoBots = [
      buildBot({
        id: 'toString',
        name: 'ToStringBot',
        runtime_summary: {
          active_run_count: 0,
          last_active_at: '2026-12-23T09:00:00.000Z',
          next_scheduled_at: null,
          pending_inbox_count: 0,
          session_count: 0,
          unread_session_count: 5,
        },
      }),
      buildBot({ id: 'constructor', name: 'ConstructorBot' }),
      buildBot({ id: '__proto__', name: 'ProtoBot' }),
    ];
    const botsById = new Map(protoBots.map((b) => [b.id, b]));
    const emptyAttention = projectChromeAttention({
      needsYouWorkItems: [],
      pendingInbox: [],
      botsById,
      nowMs: NOW_MS,
      locale: 'en',
    });

    // When allSessionsLoaded=true and bot has 0 sessions, unreadCount MUST be 0 (not stale serverUnread=5)
    const loadedWorkspace = projectSidebarWorkspace({
      bots: protoBots,
      folders: [],
      sessions: [],
      attention: emptyAttention,
      collapsedFolderIds: [],
      activeSessionId: null,
      nowMs: NOW_MS,
      locale: 'en',
      allSessionsLoaded: true,
      attentionLoaded: true,
    });
    expect(loadedWorkspace.ungroupedBots).toHaveLength(3);
    const toStringBotLoaded = loadedWorkspace.ungroupedBots.find(
      (b) => b.id === 'toString',
    );
    expect(toStringBotLoaded?.unreadCount).toBe(0);
    expect(toStringBotLoaded?.unread).toBe(false);

    // When allSessionsLoaded=false and botSessions is empty, falls back to serverUnread=5
    const loadingWorkspace = projectSidebarWorkspace({
      bots: protoBots,
      folders: [],
      sessions: [],
      attention: emptyAttention,
      collapsedFolderIds: [],
      activeSessionId: null,
      nowMs: NOW_MS,
      locale: 'en',
      allSessionsLoaded: false,
      attentionLoaded: false,
    });
    const toStringBotLoading = loadingWorkspace.ungroupedBots.find(
      (b) => b.id === 'toString',
    );
    expect(toStringBotLoading?.unreadCount).toBe(5);
    expect(toStringBotLoading?.unread).toBe(true);
  });

  it('filters only active, needs_you, and running sessions sorted by priority with hard cap of 3 and overflow counts', () => {
    const lead = buildBot({
      id: 'b-lead',
      name: 'Lead',
      runtime_summary: {
        active_run_count: 3,
        last_active_at: '2026-12-23T09:59:00.000Z',
        next_scheduled_at: null,
        pending_inbox_count: 1,
        session_count: 14,
        unread_session_count: 4,
      },
    });
    const sessions: Session[] = [
      // Quiet unread-only session: must stay tucked inside /b/:botId
      buildSession({
        id: 's-quiet-unread',
        bot_id: 'b-lead',
        title: 'Quiet unread chat',
        unread_count: 5,
        updated_at: '2026-12-23T09:59:59.000Z',
      }),
      // Idle history & finished swarm: must stay tucked inside /b/:botId
      buildSession({
        id: 's-idle-history',
        bot_id: 'b-lead',
        title: 'Old finished swarm',
        updated_at: '2026-12-23T09:58:00.000Z',
      }),
      // Side question & archived & ephemeral: always excluded
      buildSession({
        id: 's-btw',
        bot_id: 'b-lead',
        session_kind: 'btw',
        title: 'Side chat',
        active_run: {
          id: 'r-btw',
          status: 'running',
          started_at: '2026-12-23T09:55:00.000Z',
        },
      }),
      buildSession({
        id: 's-archived',
        bot_id: 'b-lead',
        title: 'Archived running',
        archived_at: '2026-12-23T09:55:00.000Z',
        active_run: {
          id: 'r-arch',
          status: 'running',
          started_at: '2026-12-23T09:55:00.000Z',
        },
      }),
      buildSession({
        id: 's-ephemeral',
        bot_id: 'b-lead',
        title: 'Ephemeral running',
        ephemeral: true,
        active_run: {
          id: 'r-eph',
          status: 'running',
          started_at: '2026-12-23T09:55:00.000Z',
        },
      }),
      // Active opened session (idle run, oldest updated_at) -> MUST rank #1
      buildSession({
        id: 's-active',
        bot_id: 'b-lead',
        title: 'Current open chat',
        updated_at: '2026-12-23T09:01:00.000Z',
      }),
      // Needs you via attentionSessionIds -> MUST rank #2
      buildSession({
        id: 's-attention',
        bot_id: 'b-lead',
        title: 'Needs decision',
        updated_at: '2026-12-23T09:10:00.000Z',
      }),
      // Running sessions (newest updated_at first after needs_you)
      buildSession({
        id: 's-run-old',
        bot_id: 'b-lead',
        title: 'Older running job',
        updated_at: '2026-12-23T09:20:00.000Z',
        active_run: {
          id: 'r-1',
          status: 'running',
          started_at: '2026-12-23T09:20:00.000Z',
        },
      }),
      buildSession({
        id: 's-run-new',
        bot_id: 'b-lead',
        title: 'Newest running job',
        updated_at: '2026-12-23T09:50:00.000Z',
        active_run: {
          id: 'r-2',
          status: 'queued',
          started_at: '2026-12-23T09:50:00.000Z',
        },
      }),
      buildSession({
        id: 's-run-mid',
        bot_id: 'b-lead',
        title: 'Middle running job',
        updated_at: '2026-12-23T09:35:00.000Z',
        active_run: {
          id: 'r-3',
          status: 'waiting_for_peer',
          started_at: '2026-12-23T09:35:00.000Z',
        },
      }),
    ];

    const botsById = new Map([[lead.id, lead]]);
    const sessionsById = new Map(sessions.map((s) => [s.id, s]));
    const projected = projectBotLiveSessions({
      botId: lead.id,
      sessions,
      sessionsById,
      botsById,
      activeSessionId: 's-active',
      attentionSessionIds: new Set(['s-attention']),
      locale: 'en',
    });

    expect(MAX_VISIBLE_LIVE_SESSIONS).toBe(3);
    expect(projected.visibleSessions.map((s) => s.id)).toEqual([
      's-active',
      's-attention',
      's-run-new',
    ]);
    expect(projected.visibleSessions[0]?.active).toBe(true);
    expect(projected.visibleSessions[1]?.status).toBe('needs_you');
    expect(projected.visibleSessions[2]?.status).toBe('running');
    expect(projected.totalLiveCount).toBe(5);
    expect(projected.overflowCount).toBe(2);
    expect(projected.runningCount).toBe(3);

    // Verify projectSidebarWorkspace forwards overflow & total counts onto SidebarBot
    const attention = projectChromeAttention({
      needsYouWorkItems: [],
      pendingInbox: [],
      botsById,
      nowMs: NOW_MS,
      locale: 'en',
    });
    const workspace = projectSidebarWorkspace({
      bots: [lead],
      folders: [],
      sessions,
      attention: {
        ...attention,
        attentionSessionIds: new Set(['s-attention']),
      },
      collapsedFolderIds: [],
      activeSessionId: 's-active',
      nowMs: NOW_MS,
      locale: 'en',
      allSessionsLoaded: true,
      attentionLoaded: true,
    });

    const leadView = workspace.ungroupedBots[0];
    expect(leadView?.activeSessions?.map((s) => s.id)).toEqual([
      's-active',
      's-attention',
      's-run-new',
    ]);
    expect(leadView?.overflowCount).toBe(2);
    expect(leadView?.totalLiveSessionCount).toBe(5);
    expect(leadView?.runningSessionCount).toBe(3);
    expect(leadView?.totalSessionCount).toBe(14);
    expect(leadView?.latestSessionId).toBe('s-active');
  });

  it('resolves direct Bot session navigation targets, breakpoint auto-collapse bands, and theme cycling', () => {
    const bot = buildBot({
      id: 'bot-direct',
      name: 'Direct',
      home_session_id: 's-home-direct',
    });

    // 1. Active live session wins first
    expect(
      resolveBotDirectSessionId(
        bot,
        [
          buildSession({
            id: 's-old',
            bot_id: bot.id,
            title: 'Old',
            latest_seq: 10,
            updated_at: '2026-12-23T09:50:00.000Z',
          }),
        ],
        [{ id: 's-live', title: 'Live', status: 'running' }],
      ),
    ).toBe('s-live');

    // 2. Otherwise most recently updated session with real messages wins over empty home
    expect(
      resolveBotDirectSessionId(
        bot,
        [
          buildSession({
            id: 's-empty',
            bot_id: bot.id,
            title: 'Empty',
            latest_seq: 0,
            updated_at: '2026-12-23T09:59:00.000Z',
          }),
          buildSession({
            id: 's-msg',
            bot_id: bot.id,
            title: 'Messaged',
            latest_seq: 4,
            updated_at: '2026-12-23T09:40:00.000Z',
          }),
        ],
        [],
      ),
    ).toBe('s-msg');

    // 3. No messaged sessions -> falls back to home_session_id for clean direct chat input
    expect(resolveBotDirectSessionId(bot, [], [])).toBe('s-home-direct');

    // 4. No home_session_id and no sessions -> null (caller routes to /new?bot=...)
    expect(
      resolveBotDirectSessionId(
        { id: 'bot-bare', home_session_id: '' },
        [],
        [],
      ),
    ).toBeNull();

    // 5. Responsive breakpoint auto-collapse rules
    expect(classifySidebarBreakpoint(960, 1)).toBe('narrow');
    expect(shouldAutoCollapseSidebar(1179, 1)).toBe(true);
    expect(classifySidebarBreakpoint(1280, 2)).toBe('wide');
    expect(shouldAutoCollapseSidebar(1280, 2)).toBe(false);
    expect(classifySidebarBreakpoint(1280, 3)).toBe('medium-crowded');
    expect(shouldAutoCollapseSidebar(1280, 3)).toBe(true);
    expect(classifySidebarBreakpoint(1440, 4)).toBe('wide');
    expect(shouldAutoCollapseSidebar(1440, 4)).toBe(false);

    // 6. Theme cycle helper
    expect(cycleThemeMode('light')).toBe('dark');
    expect(cycleThemeMode('dark')).toBe('system');
    expect(cycleThemeMode('system')).toBe('light');
  });
});
