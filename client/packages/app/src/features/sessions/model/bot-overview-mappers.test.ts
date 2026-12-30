import { describe, expect, it } from 'vitest';

import {
  buildBotOverviewDeckQueueOrder,
  filterOverviewWorkItems,
  mapBotToOverviewProfile,
  mapSessionsToThumbnails,
  mapWorkItemsToOverview,
  mapWorkItemStatusToOverview,
  mergeBotWorkItems,
  parseBotOverviewTab,
  resolveSessionThumbnailState,
  sanitizeOverviewAvatarRef,
} from './bot-overview-mappers';

import type { AttentionItem } from '@/features/approvals';
import type { Bot, InboxItem, Session, WorkItemView } from '@/lib/api';

const BASE_TIME = '2026-12-22T12:00:00.000Z';

function makeBot(partial: Partial<Bot> & { id: string; name: string }): Bot {
  return {
    allowed_skills: [],
    archived_at: null,
    avatar_ref: null,
    color: 'indigo',
    created_at: BASE_TIME,
    default_effort: 'medium',
    default_fast: false,
    default_harness_id: 'claude',
    default_model: 'Claude Sonnet 4.5',
    default_permission_mode: 'accept_edits',
    enabled: true,
    fallback_model: null,
    folder_id: null,
    folder_position: 0,
    home_session_id: null,
    icon: 'code',
    mem_tidy_config: { enabled: true, cron: '0 3 * * *', stale_days: 30 },
    muted: false,
    notify_prefs: {
      ask: true,
      done: false,
      fail: true,
    },
    paused: false,
    project_ids: [],
    projects: [],
    revision: 1,
    role: '后端工程',
    runtime_summary: {
      active_run_count: 0,
      last_active_at: null,
      next_scheduled_at: null,
      pending_inbox_count: 0,
      session_count: 0,
      unread_session_count: 0,
    },
    soul_revision: 'rev-1',
    updated_at: BASE_TIME,
    who_can_ask: 'owner_only',
    ...partial,
  };
}

function makeSession(
  partial: Partial<Session> & { id: string; bot_id: string },
): Session {
  return {
    active_run: null,
    archived_at: null,
    bot_name: 'Backend',
    branch: null,
    cli_resume_command: null,
    context: {
      tokens: 1_000,
      prev_tokens: 800,
      window: 200_000,
      breakdown: {
        autocompact_buffer: 0,
        free_space: 199_000,
        memory_files: 100,
        messages: 300,
        precision: 'exact',
        skills: 100,
        system_prompt: 300,
        system_tools: 200,
      },
    },
    created_at: BASE_TIME,
    effective_config: {
      effort: 'medium',
      fallback_model: null,
      fast: false,
      model: 'GPT-5.5 Codex',
      permission_mode: 'accept_edits',
    },
    ephemeral: false,
    forked_at_node_id: null,
    forked_from_session_id: null,
    harness_id: 'codex',
    harness_ref_valid: true,
    last_message_preview: '',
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
    title: partial.id,
    unread_count: 0,
    updated_at: BASE_TIME,
    work_item_count: 0,
    worktree_id: null,
    ...partial,
  };
}

function makeWorkItem(
  partial: Partial<WorkItemView> & { id: string; owner_bot_id: string },
): WorkItemView {
  return {
    active_ask: null,
    closed_at: null,
    created_at: BASE_TIME,
    description: '',
    done_means: '',
    github_pr_snapshot: null,
    origin_bot_id: null,
    origin_bot_name: null,
    owner_bot_name: 'Backend',
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    priority: 'p2',
    progress: {
      total: 0,
      done: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
      cancelled: 0,
    },
    project_id: null,
    revision: 1,
    session_id: null,
    source: null,
    status: 'in_progress',
    swarm_task_id: null,
    title: partial.id,
    updated_at: BASE_TIME,
    waiting_note: null,
    waiting_since: null,
    worktree_branch: null,
    worktree_id: null,
    ...partial,
  };
}

function makeInbox(
  partial: Partial<InboxItem> & { id: string; bot_id: string },
): InboxItem {
  return {
    args_hash: null,
    call_id: null,
    created_at: BASE_TIME,
    decided_via: null,
    expires_at: null,
    kind: 'choice',
    outcome: null,
    payload: {},
    resolution: null,
    resolved_at: null,
    revision: 1,
    run_id: null,
    session_id: null,
    state: 'pending',
    summary: '',
    title: 'Decision',
    ...partial,
  };
}

describe('bot-overview-mappers', () => {
  it('parses URL tab query safely with chats fallback', () => {
    expect(parseBotOverviewTab('chats')).toBe('chats');
    expect(parseBotOverviewTab('items')).toBe('items');
    expect(parseBotOverviewTab('memory')).toBe('memory');
    expect(parseBotOverviewTab('soul')).toBe('memory');
    expect(parseBotOverviewTab('about')).toBe('about');
    expect(parseBotOverviewTab('config')).toBe('about');
    expect(parseBotOverviewTab('ITEMS')).toBe('items');
    expect(parseBotOverviewTab('unknown')).toBe('chats');
    expect(parseBotOverviewTab(null)).toBe('chats');
  });

  it('maps Bot detail to pure BotOverviewProfile without leading @', () => {
    const profile = mapBotToOverviewProfile(
      makeBot({
        id: 'bot-1',
        name: '  @@后端主程  ',
        role: '  Go 存储引擎  ',
        avatar_ref: 'preset:turtle',
        paused: true,
      }),
    );

    expect(profile).toEqual({
      id: 'bot-1',
      name: '后端主程',
      role: 'Go 存储引擎',
      avatar: 'preset:turtle',
      paused: true,
    });
  });

  it('resolves session states with asking > running > unread > quiet and forces archived to quiet', () => {
    const pendingInbox = makeInbox({
      id: 'inb_1',
      bot_id: 'bot-1',
      session_id: 's-ask',
      payload: { question: '选择默认连接协议？', item_id: 'witem_42' },
    });
    const askingSession = makeSession({
      id: 's-ask',
      bot_id: 'bot-1',
      active_run: {
        id: 'run-1',
        status: 'running',
        current_activity: '运行测试',
      },
      unread_count: 3,
    });

    const asking = resolveSessionThumbnailState(askingSession, {
      pendingInboxBySessionId: new Map([['s-ask', [pendingInbox]]]),
    });
    expect(asking).toEqual({
      state: 'asking',
      pendingQuestionTitle: '选择默认连接协议？',
      pendingWorkItemId: 'witem_42',
      runningActivityLabel: null,
    });

    // 归档态强制降级为 quiet，绝不进入活跃缩略图
    expect(
      resolveSessionThumbnailState(askingSession, {
        pendingInboxBySessionId: new Map([['s-ask', [pendingInbox]]]),
        archived: true,
      }),
    ).toEqual({
      state: 'quiet',
      pendingQuestionTitle: null,
      pendingWorkItemId: null,
      runningActivityLabel: null,
    });

    const running = resolveSessionThumbnailState(
      makeSession({
        id: 's-run',
        bot_id: 'bot-1',
        active_run: {
          id: 'run-2',
          status: 'running',
          current_activity: '运行 go test -race',
        },
        unread_count: 2,
      }),
    );
    expect(running.state).toBe('running');
    expect(running.runningActivityLabel).toBe('运行 go test -race');

    const unread = resolveSessionThumbnailState(
      makeSession({ id: 's-unread', bot_id: 'bot-1', unread_count: 1 }),
    );
    expect(unread.state).toBe('unread');

    // 静音会话不显示未读活跃态
    const mutedUnread = resolveSessionThumbnailState(
      makeSession({
        id: 's-muted',
        bot_id: 'bot-1',
        unread_count: 5,
        muted: true,
      }),
    );
    expect(mutedUnread.state).toBe('quiet');
  });

  it('filters sessions by botId, excludes btw, applies optimistic patches, and resolves delegation origin cleanly', () => {
    const leadBot = makeBot({
      id: 'bot-lead',
      name: '@主控',
      avatar_ref: 'preset:lead',
    });
    const sessions: Session[] = [
      makeSession({
        id: 's-other-bot',
        bot_id: 'bot-lead',
        bot_name: '@主控',
        title: '主控对话',
      }),
      makeSession({
        id: 's-btw',
        bot_id: 'bot-1',
        session_kind: 'btw',
        title: '旁聊',
      }),
      makeSession({
        id: 's-delegated',
        bot_id: 'bot-1',
        session_kind: 'delegation',
        parent_session_id: 's-other-bot',
        title: '原标题',
        last_message_preview: '## 已完成 `3` 项**验证**',
      }),
      makeSession({
        id: 's-deleted',
        bot_id: 'bot-1',
        title: '待删除',
      }),
      makeSession({
        id: 's-archive-opt',
        bot_id: 'bot-1',
        title: '待归档',
        unread_count: 2,
      }),
    ];

    const mapped = mapSessionsToThumbnails({
      botId: 'bot-1',
      sessions,
      botsById: new Map([[leadBot.id, leadBot]]),
      optimisticPatches: {
        's-delegated': { title: '乐观新标题' },
        's-deleted': { deleted: true },
        's-archive-opt': { archived: true },
      },
    });

    expect(mapped.map((item) => item.id)).toEqual([
      's-delegated',
      's-archive-opt',
    ]);
    expect(mapped[0]).toMatchObject({
      id: 's-delegated',
      title: '乐观新标题',
      originBotId: 'bot-lead',
      originBotName: '主控',
      originBotAvatar: 'preset:lead',
      lastMessagePreview: '已完成 3 项验证',
    });
    expect(mapped[1]).toMatchObject({
      id: 's-archive-opt',
      archived: true,
      state: 'quiet',
    });
  });

  it('merges owned and participated work items with revision deduplication and excludes unrelated bots', () => {
    const owned = [
      makeWorkItem({
        id: 'wi-1',
        owner_bot_id: 'bot-1',
        revision: 1,
        status: 'in_progress',
      }),
      makeWorkItem({
        id: 'wi-unrelated',
        owner_bot_id: 'bot-other',
        origin_bot_id: 'bot-third',
      }),
    ];
    const origin = [
      makeWorkItem({
        id: 'wi-2',
        owner_bot_id: 'bot-other',
        origin_bot_id: 'bot-1',
        status: 'waiting',
      }),
    ];
    const attention = [
      makeWorkItem({
        id: 'wi-1',
        owner_bot_id: 'bot-1',
        revision: 2,
        status: 'needs_you',
        active_ask: {
          comment_id: 'c-1',
          created_at: BASE_TIME,
          inbox_item_id: 'inb-1',
          multi_select: false,
          options: [],
          question: '是否切换端口？',
          state: 'pending',
        },
      }),
    ];

    const merged = mergeBotWorkItems('bot-1', owned, origin, attention);
    expect(merged.map((w) => w.id).sort()).toEqual(['wi-1', 'wi-2']);
    const wi1 = merged.find((w) => w.id === 'wi-1');
    expect(wi1?.revision).toBe(2);
    expect(wi1?.status).toBe('needs_you');
  });

  it('maps 6 backend work item statuses into 4 overview buckets and enriches with session/attention metadata', () => {
    expect(mapWorkItemStatusToOverview('needs_you')).toBe('needs_you');
    expect(mapWorkItemStatusToOverview('in_progress', 1)).toBe('needs_you');
    expect(mapWorkItemStatusToOverview('in_progress', 0, true)).toBe(
      'needs_you',
    );
    expect(mapWorkItemStatusToOverview('in_progress')).toBe('in_progress');
    expect(mapWorkItemStatusToOverview('waiting')).toBe('waiting');
    expect(mapWorkItemStatusToOverview('planned')).toBe('waiting');
    expect(mapWorkItemStatusToOverview('done')).toBe('done');
    expect(mapWorkItemStatusToOverview('cancelled')).toBe('cancelled');

    const session = makeSession({
      id: 's-1',
      bot_id: 'bot-1',
      title: '连接器拆分会话',
    });
    const wi = makeWorkItem({
      id: 'wi-ask',
      owner_bot_id: 'bot-1',
      status: 'needs_you',
      session_id: 's-1',
      waiting_since: '2026-12-22T09:00:00.000Z',
      title: '确认连接方式',
    });
    const attentionItem: AttentionItem = {
      id: 'work_item:wi-ask',
      kind: 'work_item',
      inboxKind: 'choice',
      deckTargetId: 'wi-ask',
      botId: 'bot-1',
      botName: 'Backend',
      sessionId: 's-1',
      workItemId: 'wi-ask',
      inboxId: 'inb-1',
      title: '确认连接方式',
      summary: '等待确认',
      waitingSince: '2026-12-22T09:00:00.000Z',
      workItem: wi,
      inboxItem: makeInbox({
        id: 'inb-1',
        bot_id: 'bot-1',
        payload: { question: '正向还是反向 WS？' },
      }),
      linkedInboxItems: [],
    };

    const mapped = mapWorkItemsToOverview([wi], {
      sessionsById: new Map([[session.id, session]]),
      attentionItems: [attentionItem],
    });
    expect(mapped[0]).toMatchObject({
      id: 'wi-ask',
      status: 'needs_you',
      sessionTitle: '连接器拆分会话',
      pendingQuestionTitle: '正向还是反向 WS？',
      waitingSince: '2026-12-22T09:00:00.000Z',
    });
  });

  it('filters overview work items by status and builds deterministic locked Deck queue orders', () => {
    const items = [
      {
        id: 'wi-needs-newer',
        title: '较晚提问',
        status: 'needs_you' as const,
        waitingSince: '2026-12-22T11:00:00.000Z',
        updatedAt: '2026-12-22T11:30:00.000Z',
      },
      {
        id: 'wi-needs-oldest',
        title: '等最久提问',
        status: 'needs_you' as const,
        waitingSince: '2026-12-22T08:00:00.000Z',
        updatedAt: '2026-12-22T11:50:00.000Z',
      },
      {
        id: 'wi-prog',
        title: '进行中',
        status: 'in_progress' as const,
        updatedAt: '2026-12-22T11:00:00.000Z',
      },
      {
        id: 'wi-done',
        title: '已完成',
        status: 'done' as const,
        updatedAt: '2026-12-21T10:00:00.000Z',
      },
    ];

    expect(filterOverviewWorkItems(items, 'all')).toHaveLength(4);
    expect(
      filterOverviewWorkItems(items, 'needs_you').map((i) => i.id),
    ).toEqual(['wi-needs-newer', 'wi-needs-oldest']);
    expect(filterOverviewWorkItems(items, 'done').map((i) => i.id)).toEqual([
      'wi-done',
    ]);

    // 点击 needs_you 项时，锁序队列按权威 waitingSince 升序（等最久排最前）
    expect(buildBotOverviewDeckQueueOrder('wi-needs-newer', items)).toEqual([
      'wi-needs-oldest',
      'wi-needs-newer',
    ]);

    // 点击非 needs_you 项时，点击项置首，后接其余可见项
    expect(buildBotOverviewDeckQueueOrder('wi-prog', items)).toEqual([
      'wi-prog',
      'wi-needs-oldest',
      'wi-needs-newer',
      'wi-done',
    ]);

    // 拦截 inb_* 非工作项 ID
    expect(buildBotOverviewDeckQueueOrder('inb_123', items)).toEqual([]);
  });

  it('sanitizes avatar_ref strictly against SVG XSS, javascript:, credentialed URLs, and cleartext public http', () => {
    // 合法白名单
    expect(sanitizeOverviewAvatarRef('preset:turtle')).toBe('preset:turtle');
    expect(
      sanitizeOverviewAvatarRef('data:image/png;base64,iVBORw0KGgo='),
    ).toBe('data:image/png;base64,iVBORw0KGgo=');
    expect(sanitizeOverviewAvatarRef('/avatars/team/bot-1.webp')).toBe(
      '/avatars/team/bot-1.webp',
    );
    expect(sanitizeOverviewAvatarRef('https://cdn.example.com/a.png')).toBe(
      'https://cdn.example.com/a.png',
    );
    expect(sanitizeOverviewAvatarRef('http://127.0.0.1:8765/a.png')).toBe(
      'http://127.0.0.1:8765/a.png',
    );
    expect(sanitizeOverviewAvatarRef('http://localhost:3000/a.jpg')).toBe(
      'http://localhost:3000/a.jpg',
    );
    expect(sanitizeOverviewAvatarRef('http://[::1]:8765/a.gif')).toBe(
      'http://[::1]:8765/a.gif',
    );

    // 恶意与越界载荷全部拦截归 null
    expect(
      sanitizeOverviewAvatarRef('data:image/svg+xml;base64,PHN2Zy8+'),
    ).toBeNull();
    expect(
      sanitizeOverviewAvatarRef('data:image/svg+xml,<svg onload=alert(1)/>'),
    ).toBeNull();
    expect(sanitizeOverviewAvatarRef('javascript:alert(1)')).toBeNull();
    expect(sanitizeOverviewAvatarRef('blob:https://example.com/1')).toBeNull();
    expect(
      sanitizeOverviewAvatarRef('http://evil.example.com/a.png'),
    ).toBeNull();
    expect(
      sanitizeOverviewAvatarRef('https://user:pass@cdn.example.com/a.png'),
    ).toBeNull();
    expect(sanitizeOverviewAvatarRef('//evil.example.com/a.png')).toBeNull();
    expect(sanitizeOverviewAvatarRef('https:///@evil.com/a.png')).toBeNull();
    expect(sanitizeOverviewAvatarRef('http:///localhost/a.png')).toBeNull();
    expect(
      sanitizeOverviewAvatarRef('https://@cdn.example.com/a.png'),
    ).toBeNull();
    expect(
      sanitizeOverviewAvatarRef('https://example.com/a.png);background:red'),
    ).toBeNull();
    expect(sanitizeOverviewAvatarRef('/avatars/../secret.png')).toBeNull();
    expect(sanitizeOverviewAvatarRef('preset:lead\n')).toBeNull();
    expect(sanitizeOverviewAvatarRef('PRESET:LEAD')).toBe('preset:lead');

    // 验证 mapBotToOverviewProfile 与 mapSessionsToThumbnails 同步清洗
    const unsafeBot = makeBot({
      id: 'bot-xss',
      name: 'Unsafe',
      avatar_ref: 'data:image/svg+xml;base64,PHN2Zy8+',
    });
    expect(mapBotToOverviewProfile(unsafeBot).avatar).toBeNull();

    const mapped = mapSessionsToThumbnails({
      botId: 'bot-target',
      sessions: [
        makeSession({
          id: 's-from-xss',
          bot_id: 'bot-target',
          origin_bot_id: unsafeBot.id,
          origin_bot_name: unsafeBot.name,
        }),
      ],
      botsById: new Map([[unsafeBot.id, unsafeBot]]),
    });
    expect(mapped[0]?.originBotAvatar).toBeNull();
  });

  it('handles prototype-chain keys (toString, constructor, __proto__) safely in optimisticPatches', () => {
    const protoSessions: Session[] = [
      makeSession({ id: 'toString', bot_id: 'constructor', title: 'S1' }),
      makeSession({ id: 'constructor', bot_id: 'constructor', title: 'S2' }),
      makeSession({ id: '__proto__', bot_id: 'constructor', title: 'S3' }),
    ];

    // 普通空对象不应误命中 Object.prototype 属性
    const withEmptyRecord = mapSessionsToThumbnails({
      botId: 'constructor',
      sessions: protoSessions,
      optimisticPatches: {},
    });
    expect(withEmptyRecord.map((s) => ({ id: s.id, title: s.title }))).toEqual([
      { id: 'toString', title: 'S1' },
      { id: 'constructor', title: 'S2' },
      { id: '__proto__', title: 'S3' },
    ]);

    // Map 形式的原型键补丁精确生效
    const patchMap = new Map([
      ['toString', { title: 'Updated S1' }],
      ['__proto__', { archived: true }],
    ]);
    const withMap = mapSessionsToThumbnails({
      botId: 'constructor',
      sessions: protoSessions,
      optimisticPatches: patchMap,
    });
    expect(withMap[0]).toMatchObject({ id: 'toString', title: 'Updated S1' });
    expect(withMap[1]).toMatchObject({ id: 'constructor', title: 'S2' });
    expect(withMap[2]).toMatchObject({
      id: '__proto__',
      archived: true,
      state: 'quiet',
    });
  });
});
