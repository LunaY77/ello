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
    computer_target: 'local',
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
    patrol_config: {
      enabled: false,
      every_sec: 3600,
      precheck_cmd: null,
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
      computer_target: 'local',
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
    title: 'Session title',
    unread_count: 0,
    updated_at: minutesAgo(5),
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
    blocked_by_item_ids: [],
    closed_at: null,
    created_at: minutesAgo(30),
    depth: 0,
    description: '',
    done_means: '',
    github_pr_snapshot: null,
    origin_bot_id: null,
    origin_bot_name: null,
    owner_bot_name: 'Lead',
    parent_item_id: null,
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
});
