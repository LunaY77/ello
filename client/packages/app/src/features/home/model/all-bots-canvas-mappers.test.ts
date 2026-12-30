import { describe, expect, it } from 'vitest';

import { UNGROUPED_FOLDER_ID } from '../components/all-bots-types';

import {
  buildAllBotsFolderGroups,
  collectVisibleOrderedBotIds,
  filterAllBotsCanvasData,
  isDeckWorkItemId,
  mapAttentionToShortcuts,
  mapBotFoldersToOptions,
  mapConnectionPhaseToCanvasState,
  mapSessionToThumbnailItem,
  stepFocusedBotId,
  validateBotFolderName,
} from './all-bots-canvas-mappers';

import type { AttentionItem } from '@/features/approvals';
import type {
  Bot,
  BotFolderView,
  InboxItem,
  Session,
  WorkItemView,
} from '@/lib/api';

const FIXED_NOW = Date.parse('2026-12-23T10:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(FIXED_NOW - minutes * 60_000).toISOString();

function makeBot(overrides: Partial<Bot> & { readonly id: string }): Bot {
  return {
    allowed_skills: [],
    archived_at: null,
    avatar_ref: null,
    color: 'indigo',
    created_at: minutesAgo(120),
    default_effort: 'medium',
    default_fast: false,
    default_harness_id: 'claude',
    default_model: 'Claude Sonnet 5.5',
    default_permission_mode: 'accept_edits',
    enabled: true,
    fallback_model: null,
    folder_id: null,
    folder_position: 0,
    home_session_id: null,
    icon: 'spark',
    mem_tidy_config: {
      cron: '0 3 * * *',
      enabled: false,
      stale_days: 30,
    },
    muted: false,
    name: overrides.id,
    notify_prefs: {
      ask: true,
      done: true,
      fail: true,
    },
    paused: false,
    project_ids: [],
    projects: [],
    revision: 1,
    role: '',
    runtime_summary: {
      active_run_count: 0,
      last_active_at: minutesAgo(10),
      next_scheduled_at: null,
      pending_inbox_count: 0,
      session_count: 0,
      unread_session_count: 0,
    },
    soul_revision: 'rev-1',
    updated_at: minutesAgo(10),
    who_can_ask: 'owner_only',
    ...overrides,
  };
}

function makeFolder(
  overrides: Partial<BotFolderView> & {
    readonly id: string;
    readonly name: string;
  },
): BotFolderView {
  return {
    created_at: minutesAgo(200),
    position: 0,
    revision: 1,
    updated_at: minutesAgo(200),
    ...overrides,
  };
}

function makeSession(
  overrides: Partial<Session> & {
    readonly id: string;
    readonly bot_id: string;
  },
): Session {
  return {
    active_run: null,
    archived_at: null,
    bot_name: 'Bot',
    branch: null,
    cli_resume_command: null,
    context: {
      breakdown: null,
      prev_tokens: 800,
      tokens: 1_000,
      window: 200_000,
    },
    created_at: minutesAgo(60),
    effective_config: {
      effort: 'medium',
      fallback_model: null,
      fast: false,
      model: 'Claude Sonnet 5.5',
      permission_mode: 'accept_edits',
    },
    ephemeral: false,
    forked_at_node_id: null,
    forked_from_session_id: null,
    harness_id: 'claude',
    harness_ref_valid: true,
    last_message_preview: 'Latest assistant message',
    last_read_seq: 1,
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
    title: 'Session title',
    unread_count: 0,
    updated_at: minutesAgo(5),
    work_item_count: 0,
    worktree_id: null,
    ...overrides,
  };
}

function makeWorkItem(
  overrides: Partial<WorkItemView> & {
    readonly id: string;
    readonly owner_bot_id: string;
  },
): WorkItemView {
  return {
    active_ask: null,
    closed_at: null,
    created_at: minutesAgo(30),
    description: '',
    done_means: '',
    github_pr_snapshot: null,
    origin_bot_id: null,
    origin_bot_name: null,
    owner_bot_name: 'Lead',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    priority: 'p1',
    progress: {
      cancelled: 0,
      done: 0,
      in_progress: 0,
      needs_you: 1,
      total: 0,
      waiting: 0,
    },
    project_id: null,
    revision: 1,
    session_id: null,
    source: null,
    status: 'needs_you',
    swarm_task_id: null,
    title: 'Work item title',
    updated_at: minutesAgo(5),
    waiting_note: null,
    waiting_since: minutesAgo(25),
    worktree_branch: null,
    worktree_id: null,
    ...overrides,
  };
}

function makeInbox(
  overrides: Partial<InboxItem> & {
    readonly id: string;
    readonly bot_id: string;
  },
): InboxItem {
  return {
    created_at: minutesAgo(15),
    kind: 'cmd',
    payload: {},
    resolution: null,
    resolved_at: null,
    revision: 1,
    session_id: null,
    state: 'pending',
    summary: 'Approve shell command',
    title: 'Run pnpm test',
    ...overrides,
  };
}

describe('all-bots-canvas-mappers (Node)', () => {
  it('maps connection phases and validates Deck work item IDs & folder names', () => {
    expect(mapConnectionPhaseToCanvasState('live', true)).toBe('connected');
    expect(mapConnectionPhaseToCanvasState('connecting', false)).toBe(
      'connected',
    );
    expect(mapConnectionPhaseToCanvasState('connecting', true)).toBe(
      'reconnecting',
    );
    expect(mapConnectionPhaseToCanvasState('offline', true)).toBe('offline');

    expect(isDeckWorkItemId('wi_001')).toBe(true);
    expect(isDeckWorkItemId('inb_001')).toBe(false);
    expect(isDeckWorkItemId('INB-abc')).toBe(false);
    expect(isDeckWorkItemId('   ')).toBe(false);
    expect(isDeckWorkItemId(null)).toBe(false);

    expect(validateBotFolderName('  Core Team  ')).toEqual({
      ok: true,
      name: 'Core Team',
    });
    expect(validateBotFolderName('   ')).toEqual({
      ok: false,
      reason: 'empty',
    });
    expect(validateBotFolderName('a'.repeat(65))).toEqual({
      ok: false,
      reason: 'too_long',
    });
  });

  it('maps attention items into shortcuts, full Deck queue order, and per-item targets while excluding archived bots and inb_* IDs from Deck queue', () => {
    const botLead = makeBot({
      id: 'bot-lead',
      name: '@主控',
      avatar_ref: 'preset:lead',
    });
    const botArchived = makeBot({
      id: 'bot-archived',
      name: 'Archived',
      archived_at: minutesAgo(50),
    });
    const homeSession = makeSession({
      id: 'sess-home',
      bot_id: 'bot-lead',
      session_kind: 'home',
      title: '',
    });
    const cmdSession = makeSession({
      id: 'sess-cmd',
      bot_id: 'bot-lead',
      session_kind: 'project',
      title: 'Deploy script',
    });

    const wi1 = makeWorkItem({
      id: 'wi-1',
      owner_bot_id: 'bot-lead',
      title: 'Publish release?',
      session_id: 'sess-home',
      active_ask: {
        comment_id: 'c-1',
        created_at: minutesAgo(40),
        inbox_item_id: 'inb_1',
        multi_select: false,
        options: [],
        question: 'Confirm release window?',
        recommended: null,
        state: 'open',
      },
      waiting_since: minutesAgo(40),
    });
    const wi2 = makeWorkItem({
      id: 'wi-2',
      owner_bot_id: 'bot-lead',
      title: 'Enable nightly backup?',
      waiting_since: minutesAgo(20),
    });
    const cmdInbox = makeInbox({
      id: 'inb_cmd_9',
      bot_id: 'bot-lead',
      kind: 'cmd',
      session_id: 'sess-cmd',
      title: 'Allow git push',
    });

    const attentionItems: AttentionItem[] = [
      {
        id: 'work_item:wi-1',
        kind: 'work_item',
        inboxKind: 'choice',
        deckTargetId: 'wi-1',
        botId: 'bot-lead',
        botName: '@主控',
        sessionId: 'sess-home',
        workItemId: 'wi-1',
        inboxId: 'inb_1',
        title: wi1.title,
        summary: '',
        waitingSince: minutesAgo(40),
        workItem: wi1,
        inboxItem: null,
        linkedInboxItems: [],
      },
      {
        id: 'work_item:wi-archived',
        kind: 'work_item',
        inboxKind: 'choice',
        deckTargetId: 'wi-archived',
        botId: 'bot-archived',
        botName: 'Archived',
        sessionId: null,
        workItemId: 'wi-archived',
        inboxId: null,
        title: 'Should be skipped',
        summary: '',
        waitingSince: minutesAgo(35),
        workItem: makeWorkItem({
          id: 'wi-archived',
          owner_bot_id: 'bot-archived',
        }),
        inboxItem: null,
        linkedInboxItems: [],
      },
      {
        id: 'work_item:wi-2',
        kind: 'work_item',
        inboxKind: 'choice',
        deckTargetId: 'wi-2',
        botId: 'bot-lead',
        botName: '主控',
        sessionId: null,
        workItemId: 'wi-2',
        inboxId: null,
        title: wi2.title,
        summary: '',
        waitingSince: minutesAgo(20),
        workItem: wi2,
        inboxItem: null,
        linkedInboxItems: [],
      },
      {
        id: 'inbox:inb_cmd_9',
        kind: 'inbox',
        inboxKind: 'cmd',
        deckTargetId: 'inbox:inb_cmd_9',
        botId: 'bot-lead',
        botName: null,
        sessionId: 'sess-cmd',
        workItemId: null,
        inboxId: 'inb_cmd_9',
        title: 'Allow git push',
        summary: 'Approve shell command',
        waitingSince: minutesAgo(10),
        workItem: null,
        inboxItem: cmdInbox,
        linkedInboxItems: [cmdInbox],
      },
    ];

    const result = mapAttentionToShortcuts({
      attentionItems,
      botsById: new Map([
        [botLead.id, botLead],
        [botArchived.id, botArchived],
      ]),
      sessionsById: new Map([
        [homeSession.id, homeSession],
        [cmdSession.id, cmdSession],
      ]),
      homeSessionLabel: 'Home',
    });

    expect(result.shortcuts.map((s) => s.itemId)).toEqual([
      'wi-1',
      'wi-2',
      'inbox:inb_cmd_9',
    ]);
    expect(result.shortcuts[0]?.title).toBe('Confirm release window?');
    expect(result.shortcuts[0]?.botName).toBe('主控');
    expect(result.shortcuts[0]?.sessionTitle).toBe('Home');
    expect(result.deckQueueOrder).toEqual(['wi-1', 'wi-2']);
    expect(result.targetByShortcutId.get('wi-1')).toEqual({
      kind: 'deck',
      workItemId: 'wi-1',
    });
    expect(result.targetByShortcutId.get('inbox:inb_cmd_9')).toEqual({
      kind: 'session',
      sessionId: 'sess-cmd',
    });
  });

  it('maps SessionView into SessionThumbnailItem with asking/running/unread/quiet states and skips btw/ephemeral/archived sessions', () => {
    const attentionMap = new Map<string, AttentionItem>([
      [
        's-ask',
        {
          id: 'work_item:wi-ask',
          kind: 'work_item',
          inboxKind: 'choice',
          deckTargetId: 'wi-ask',
          botId: 'bot-1',
          botName: 'Dev',
          sessionId: 's-ask',
          workItemId: 'wi-ask',
          inboxId: null,
          title: 'Pick transport?',
          summary: '',
          waitingSince: minutesAgo(12),
          workItem: null,
          inboxItem: null,
          linkedInboxItems: [],
        },
      ],
    ]);

    expect(
      mapSessionToThumbnailItem(
        makeSession({ id: 's-btw', bot_id: 'bot-1', session_kind: 'btw' }),
        attentionMap,
      ),
    ).toBeNull();
    expect(
      mapSessionToThumbnailItem(
        makeSession({ id: 's-eph', bot_id: 'bot-1', ephemeral: true }),
        attentionMap,
      ),
    ).toBeNull();
    expect(
      mapSessionToThumbnailItem(
        makeSession({
          id: 's-arch',
          bot_id: 'bot-1',
          archived_at: minutesAgo(2),
        }),
        attentionMap,
      ),
    ).toBeNull();

    const askingThumb = mapSessionToThumbnailItem(
      makeSession({
        id: 's-ask',
        bot_id: 'bot-1',
        session_kind: 'delegation',
        origin_bot_id: 'bot-lead',
        origin_bot_name: '@主控',
        unread_count: 3,
      }),
      attentionMap,
    );
    expect(askingThumb?.state).toBe('asking');
    expect(askingThumb?.pendingQuestionTitle).toBe('Pick transport?');
    expect(askingThumb?.originBotName).toBe('主控');

    const runningThumb = mapSessionToThumbnailItem(
      makeSession({
        id: 's-run',
        bot_id: 'bot-1',
        active_run: {
          id: 'run-1',
          status: 'running',
          current_activity: 'Running vitest',
          started_at: minutesAgo(1),
        },
      }),
      attentionMap,
    );
    expect(runningThumb?.state).toBe('running');
    expect(runningThumb?.runningActivityLabel).toBe('Running vitest');

    const unreadThumb = mapSessionToThumbnailItem(
      makeSession({
        id: 's-unread',
        bot_id: 'bot-1',
        unread_count: 2,
        muted: false,
      }),
      attentionMap,
    );
    expect(unreadThumb?.state).toBe('unread');

    const mutedUnreadThumb = mapSessionToThumbnailItem(
      makeSession({
        id: 's-muted',
        bot_id: 'bot-1',
        unread_count: 2,
        muted: true,
      }),
      attentionMap,
    );
    expect(mutedUnreadThumb?.state).toBe('quiet');
  });

  it('builds folder groups preserving empty user folders, ungrouped fallback for orphaned folder_ids, and authoritative session counts', () => {
    const folders: BotFolderView[] = [
      makeFolder({ id: 'fld-ops', name: 'Ops', position: 2 }),
      makeFolder({ id: 'fld-rd', name: 'Engineering', position: 1 }),
      makeFolder({ id: 'fld-empty', name: 'Staging', position: 3 }),
    ];

    const bots: Bot[] = [
      makeBot({
        id: 'bot-ungrouped',
        name: '@Lead',
        folder_id: null,
        runtime_summary: {
          active_run_count: 0,
          last_active_at: minutesAgo(1),
          next_scheduled_at: null,
          pending_inbox_count: 0,
          session_count: 9,
          unread_session_count: 0,
        },
      }),
      makeBot({
        id: 'bot-orphan-folder',
        name: 'Orphan',
        folder_id: 'fld-deleted',
      }),
      makeBot({
        id: 'bot-rd',
        name: 'Backend',
        folder_id: 'fld-rd',
        role: 'Go control plane',
        paused: true,
      }),
      makeBot({
        id: 'bot-archived',
        name: 'OldBot',
        folder_id: 'fld-ops',
        archived_at: minutesAgo(100),
      }),
    ];

    const sessions: Session[] = [
      makeSession({
        id: 's-lead-1',
        bot_id: 'bot-ungrouped',
        session_kind: 'home',
        title: 'Home',
      }),
      makeSession({
        id: 's-rd-1',
        bot_id: 'bot-rd',
        title: 'API audit',
      }),
    ];

    const built = buildAllBotsFolderGroups({
      bots,
      folders,
      sessions,
      attentionItems: [],
      attentionLoaded: true,
    });

    expect(built.totalBotCount).toBe(3);
    expect(built.groups.map((g) => g.id)).toEqual([
      UNGROUPED_FOLDER_ID,
      'fld-rd',
      'fld-ops',
      'fld-empty',
    ]);
    expect(built.groups[0]?.bots.map((b) => b.id)).toEqual([
      'bot-ungrouped',
      'bot-orphan-folder',
    ]);
    expect(built.groups[0]?.bots[0]?.name).toBe('Lead');
    expect(built.groups[0]?.bots[0]?.totalSessionCount).toBe(9);
    expect(built.groups[1]?.bots[0]?.paused).toBe(true);
    expect(built.groups[1]?.bots[0]?.summary).toBe('Go control plane');
    expect(mapBotFoldersToOptions(folders).map((f) => f.id)).toEqual([
      'fld-rd',
      'fld-ops',
      'fld-empty',
    ]);
  });

  it('filters groups and attention items across bot name, folder name, session content, and supports keyboard focus stepping', () => {
    const folders: BotFolderView[] = [
      makeFolder({ id: 'fld-rd', name: 'Engineering', position: 1 }),
      makeFolder({ id: 'fld-ops', name: 'Operations', position: 2 }),
    ];
    const bots: Bot[] = [
      makeBot({ id: 'bot-lead', name: 'Lead', folder_id: null }),
      makeBot({ id: 'bot-be', name: 'Backend', folder_id: 'fld-rd' }),
      makeBot({ id: 'bot-ops', name: 'SRE', folder_id: 'fld-ops' }),
    ];
    const sessions: Session[] = [
      makeSession({
        id: 's-be-onebot',
        bot_id: 'bot-be',
        title: 'OneBot Connector',
        last_message_preview: 'Split webhook transport',
      }),
    ];

    const built = buildAllBotsFolderGroups({
      bots,
      folders,
      sessions,
      attentionItems: [],
      attentionLoaded: true,
    });

    const shortcuts = [
      {
        itemId: 'wi-be',
        title: 'Choose OneBot default mode?',
        botId: 'bot-be',
        botName: 'Backend',
        waitingSince: minutesAgo(10),
      },
      {
        itemId: 'wi-ops',
        title: 'Rotate backup key?',
        botId: 'bot-ops',
        botName: 'SRE',
        waitingSince: minutesAgo(20),
      },
    ];

    const bySession = filterAllBotsCanvasData({
      groups: built.groups,
      attentionItems: shortcuts,
      query: 'webhook',
    });
    expect(bySession.matchedBotCount).toBe(1);
    expect(bySession.groups.map((g) => g.id)).toEqual(['fld-rd']);
    expect(bySession.attentionItems.map((i) => i.itemId)).toEqual(['wi-be']);

    const byFolder = filterAllBotsCanvasData({
      groups: built.groups,
      attentionItems: shortcuts,
      query: 'operations',
    });
    expect(byFolder.matchedBotCount).toBe(1);
    expect(byFolder.groups[0]?.bots.map((b) => b.id)).toEqual(['bot-ops']);

    const noHit = filterAllBotsCanvasData({
      groups: built.groups,
      attentionItems: shortcuts,
      query: 'nonexistent-xyz',
    });
    expect(noHit.matchedBotCount).toBe(0);
    expect(noHit.groups).toEqual([]);
    expect(noHit.hasQuery).toBe(true);

    // 折叠 fld-rd 后，可见 Bot 顺序为 [bot-lead, bot-ops]
    const visibleIds = collectVisibleOrderedBotIds(
      built.groups,
      new Set(['fld-rd']),
    );
    expect(visibleIds).toEqual(['bot-lead', 'bot-ops']);

    expect(stepFocusedBotId(visibleIds, null, 'next')).toBe('bot-lead');
    expect(stepFocusedBotId(visibleIds, null, 'prev')).toBe('bot-ops');
    expect(stepFocusedBotId(visibleIds, 'bot-lead', 'next')).toBe('bot-ops');
    expect(stepFocusedBotId(visibleIds, 'bot-ops', 'next')).toBe('bot-lead');
    expect(stepFocusedBotId(visibleIds, 'bot-lead', 'prev')).toBe('bot-ops');
    expect(stepFocusedBotId([], 'bot-lead', 'next')).toBeNull();
  });

  it('sanitizes bot avatar_ref across both mapAttentionToShortcuts and buildAllBotsFolderGroups against SVG XSS, javascript:, blob:, cleartext HTTP, credentials, and >2MiB payloads', () => {
    const oversizedBase64 = `data:image/png;base64,${'A'.repeat(2_900_000)}`;
    const safeCases: readonly { readonly id: string; readonly ref: string }[] =
      [
        { id: 'safe-preset', ref: 'preset:lead' },
        { id: 'safe-png', ref: 'data:image/png;base64,iVBORw0KGgo=' },
        { id: 'safe-jpeg', ref: 'data:image/jpeg;base64,/9j/4AAQ=' },
        { id: 'safe-webp', ref: 'data:image/webp;base64,UklGRh4A' },
        { id: 'safe-gif', ref: 'data:image/gif;base64,R0lGODlh' },
        { id: 'safe-https', ref: 'https://avatars.example.com/bot.png' },
        { id: 'safe-loopback', ref: 'http://127.0.0.1:18421/avatar.png' },
        { id: 'safe-localhost', ref: 'http://localhost:8080/avatar.webp' },
        { id: 'safe-relative', ref: '/assets/bots/lead.png' },
      ];
    const blockedCases: readonly {
      readonly id: string;
      readonly ref: string;
    }[] = [
      { id: 'bad-svg-b64', ref: 'data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=' },
      { id: 'bad-svg-raw', ref: 'data:image/svg+xml,<svg onload=alert(1)>' },
      { id: 'bad-js', ref: 'javascript:alert(1)' },
      { id: 'bad-blob', ref: 'blob:https://example.com/1234' },
      { id: 'bad-file', ref: 'file:///etc/passwd' },
      { id: 'bad-http', ref: 'http://evil.example/avatar.png' },
      { id: 'bad-creds', ref: 'https://user:pass@evil.example/avatar.png' },
      { id: 'bad-traversal', ref: '/assets/../secret.png' },
      { id: 'bad-rel-svg', ref: '/assets/xss.svg' },
      { id: 'bad-oversized', ref: oversizedBase64 },
    ];

    const bots: Bot[] = [
      ...safeCases.map((entry) =>
        makeBot({ id: entry.id, name: entry.id, avatar_ref: entry.ref }),
      ),
      ...blockedCases.map((entry) =>
        makeBot({ id: entry.id, name: entry.id, avatar_ref: entry.ref }),
      ),
    ];
    const botsById = new Map(bots.map((bot) => [bot.id, bot]));
    const attentionItems: AttentionItem[] = bots.map((bot, idx) => ({
      id: `work_item:wi-${bot.id}`,
      kind: 'work_item',
      inboxKind: 'choice',
      deckTargetId: `wi-${bot.id}`,
      botId: bot.id,
      botName: bot.name,
      sessionId: null,
      workItemId: `wi-${bot.id}`,
      inboxId: null,
      title: `Question ${idx}`,
      summary: '',
      waitingSince: minutesAgo(60 - idx),
      workItem: makeWorkItem({ id: `wi-${bot.id}`, owner_bot_id: bot.id }),
      inboxItem: null,
      linkedInboxItems: [],
    }));

    const built = buildAllBotsFolderGroups({
      bots,
      folders: [],
      sessions: [],
      attentionItems,
      attentionLoaded: true,
    });
    const laneById = new Map(
      built.groups.flatMap((g) => g.bots).map((lane) => [lane.id, lane]),
    );

    const mappedAttention = mapAttentionToShortcuts({
      attentionItems,
      botsById,
      sessionsById: new Map(),
      homeSessionLabel: 'Home',
    });
    const shortcutByBotId = new Map(
      mappedAttention.shortcuts.map((item) => [item.botId, item]),
    );

    for (const entry of safeCases) {
      expect(laneById.get(entry.id)?.avatar).toBe(entry.ref);
      expect(shortcutByBotId.get(entry.id)?.botAvatar).toBe(entry.ref);
    }
    for (const entry of blockedCases) {
      expect(laneById.get(entry.id)?.avatar).toBeNull();
      expect(shortcutByBotId.get(entry.id)?.botAvatar).toBeNull();
    }
  });

  it('stays prototype-safe when bot, folder, session, or work item IDs use __proto__, constructor, or toString', () => {
    const folders: BotFolderView[] = [
      makeFolder({ id: '__proto__', name: 'Proto Folder', position: 0 }),
      makeFolder({ id: 'constructor', name: 'Ctor Folder', position: 1 }),
      makeFolder({ id: 'toString', name: 'ToString Folder', position: 2 }),
    ];
    const bots: Bot[] = [
      makeBot({
        id: '__proto__',
        name: 'Proto Bot',
        folder_id: '__proto__',
        avatar_ref: 'preset:lead',
      }),
      makeBot({
        id: 'constructor',
        name: 'Ctor Bot',
        folder_id: 'constructor',
      }),
      makeBot({
        id: 'toString',
        name: 'ToString Bot',
        folder_id: 'toString',
      }),
    ];
    const sessions: Session[] = [
      makeSession({
        id: '__proto__',
        bot_id: '__proto__',
        title: 'Proto Session',
      }),
      makeSession({
        id: 'constructor',
        bot_id: 'constructor',
        title: 'Ctor Session',
      }),
      makeSession({
        id: 'toString',
        bot_id: 'toString',
        title: 'ToString Session',
      }),
    ];
    const attentionItems: AttentionItem[] = [
      {
        id: 'work_item:__proto__',
        kind: 'work_item',
        inboxKind: 'choice',
        deckTargetId: '__proto__',
        botId: '__proto__',
        botName: 'Proto Bot',
        sessionId: '__proto__',
        workItemId: '__proto__',
        inboxId: null,
        title: 'Proto decision',
        summary: '',
        waitingSince: minutesAgo(30),
        workItem: makeWorkItem({
          id: '__proto__',
          owner_bot_id: '__proto__',
          session_id: '__proto__',
          title: 'Proto decision',
        }),
        inboxItem: null,
        linkedInboxItems: [],
      },
      {
        id: 'work_item:constructor',
        kind: 'work_item',
        inboxKind: 'choice',
        deckTargetId: 'constructor',
        botId: 'constructor',
        botName: 'Ctor Bot',
        sessionId: 'constructor',
        workItemId: 'constructor',
        inboxId: null,
        title: 'Ctor decision',
        summary: '',
        waitingSince: minutesAgo(20),
        workItem: makeWorkItem({
          id: 'constructor',
          owner_bot_id: 'constructor',
          session_id: 'constructor',
          title: 'Ctor decision',
        }),
        inboxItem: null,
        linkedInboxItems: [],
      },
      {
        id: 'work_item:toString',
        kind: 'work_item',
        inboxKind: 'choice',
        deckTargetId: 'toString',
        botId: 'toString',
        botName: 'ToString Bot',
        sessionId: 'toString',
        workItemId: 'toString',
        inboxId: null,
        title: 'ToString decision',
        summary: '',
        waitingSince: minutesAgo(10),
        workItem: makeWorkItem({
          id: 'toString',
          owner_bot_id: 'toString',
          session_id: 'toString',
          title: 'ToString decision',
        }),
        inboxItem: null,
        linkedInboxItems: [],
      },
    ];

    const built = buildAllBotsFolderGroups({
      bots,
      folders,
      sessions,
      attentionItems,
      attentionLoaded: true,
    });
    expect(built.totalBotCount).toBe(3);
    expect(built.groups.map((g) => g.id)).toEqual([
      '__proto__',
      'constructor',
      'toString',
    ]);
    expect(built.groups[0]?.bots[0]?.sessions[0]?.state).toBe('asking');
    expect(built.groups[1]?.bots[0]?.sessions[0]?.state).toBe('asking');
    expect(built.groups[2]?.bots[0]?.sessions[0]?.state).toBe('asking');

    const mapped = mapAttentionToShortcuts({
      attentionItems,
      botsById: new Map(bots.map((b) => [b.id, b])),
      sessionsById: new Map(sessions.map((s) => [s.id, s])),
      homeSessionLabel: 'Home',
    });
    expect(mapped.deckQueueOrder).toEqual([
      '__proto__',
      'constructor',
      'toString',
    ]);

    const filtered = filterAllBotsCanvasData({
      groups: built.groups,
      attentionItems: mapped.shortcuts,
      query: 'toString',
    });
    expect(filtered.matchedBotCount).toBe(1);
    expect(filtered.groups[0]?.id).toBe('toString');

    const visibleIds = collectVisibleOrderedBotIds(
      built.groups,
      new Set(['constructor']),
    );
    expect(visibleIds).toEqual(['__proto__', 'toString']);
    expect(stepFocusedBotId(visibleIds, '__proto__', 'next')).toBe('toString');
    expect(Object.prototype).not.toHaveProperty('polluted');
  });
});
