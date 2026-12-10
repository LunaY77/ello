import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it } from 'vitest';

import {
  fromApiReplyPolicy,
  mergeGroupMessages,
  patchBotGroupAfterSend,
  PENDING_GROUP_REPLY_TIMEOUT_MS,
  resolveWaitingBotIds,
  toApiReplyPolicy,
} from './bot-groups';

import { ChangeSyncBridge, queryKeys } from '@/features/connection';
import {
  ApiClient,
  type BotGroupListResponse,
  type BotGroupMessageListResponse,
} from '@/lib/api';
import { sanitizePrefs as sanitize } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';

describe('bot-groups API client, SSE delta sync, and legacy prefs compatibility', () => {
  it('supports full /v1/bot-groups CRUD, read status, and message endpoints via ApiClient', async () => {
    const backend = new FakeBackend();
    backend.botGroupReplyDelayMs = 0;
    const api = new ApiClient(
      {
        baseUrl: 'http://127.0.0.1:8765',
        token: backend.token,
      },
      backend.fetch,
    );

    const initial = await api.listBotGroups();
    expect(initial.items).toEqual([]);

    const created = await api.createBotGroup({
      name: 'Platform Core',
      member_bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.researcher],
    });
    expect(created.name).toBe('Platform Core');
    expect(created.reply_policy).toEqual({
      kind: 'bot',
      bot_id: SEED_BOT_IDS.devLead,
    });

    const fetched = await api.getBotGroup(created.id);
    expect(fetched.id).toBe(created.id);

    const updated = await api.updateBotGroup(created.id, {
      name: 'Platform Ops',
      muted: true,
      reply_policy: { kind: 'all' },
    });
    expect(updated.name).toBe('Platform Ops');
    expect(updated.muted).toBe(true);
    expect(updated.reply_policy).toEqual({ kind: 'all' });

    const unreadMarked = await api.markBotGroupRead(created.id, {
      unread: true,
    });
    expect(unreadMarked.unread).toBe(true);

    const sent = await api.sendBotGroupMessage(created.id, {
      content: '检查一下发版状态',
      reply_policy: { kind: 'all' },
      mentioned_bot_ids: [],
    });
    expect(sent.dispatched_bot_ids).toEqual([
      SEED_BOT_IDS.devLead,
      SEED_BOT_IDS.researcher,
    ]);

    const history = await api.listBotGroupMessages(created.id, { limit: 50 });
    expect(history.items.some((m) => m.id === sent.message.id)).toBe(true);

    await api.deleteBotGroup(created.id);
    const afterDelete = await api.listBotGroups();
    expect(afterDelete.items).toHaveLength(0);
    // Deleting a group never deletes member bots
    expect(backend.bots.some((b) => b.id === SEED_BOT_IDS.devLead)).toBe(true);
  });

  it('applies bot_group.created / updated / deleted and deduplicated bot_group.message.created via ChangeSyncBridge', async () => {
    const backend = new FakeBackend();
    const api = new ApiClient(
      {
        baseUrl: 'http://127.0.0.1:8765',
        token: backend.token,
      },
      backend.fetch,
    );
    const queryClient = new QueryClient();
    queryClient.setQueryData<BotGroupListResponse>(queryKeys.botGroups(), {
      items: [],
    });

    const ac = new AbortController();
    const bridge = new ChangeSyncBridge({
      api,
      queryClient,
      signal: ac.signal,
      healthInterval: 0,
      onUnauthorized: () => {},
    });
    bridge.start();

    try {
      // Allow SSE stream to connect
      await new Promise((r) => setTimeout(r, 20));

      const created = await api.createBotGroup({
        name: 'SSE Squad',
        member_bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.researcher],
      });

      await new Promise((r) => setTimeout(r, 20));
      const listAfterCreate = queryClient.getQueryData<BotGroupListResponse>(
        queryKeys.botGroups(),
      );
      expect(listAfterCreate?.items.some((g) => g.id === created.id)).toBe(
        true,
      );

      await api.updateBotGroup(created.id, { name: 'SSE Squad Renamed' });
      await new Promise((r) => setTimeout(r, 20));
      const listAfterUpdate = queryClient.getQueryData<BotGroupListResponse>(
        queryKeys.botGroups(),
      );
      expect(
        listAfterUpdate?.items.find((g) => g.id === created.id)?.name,
      ).toBe('SSE Squad Renamed');

      // 1. Unopened group (uncached messages): SSE must NOT create a partial 1-message cache page
      const uncachedMsg = {
        id: 'bgmsg_uncached_1',
        group_id: created.id,
        sender_kind: 'bot' as const,
        sender_bot_id: SEED_BOT_IDS.devLead,
        sender_name: 'Dev Lead',
        content: '未打开群聊的后台推送',
        reply_policy: null,
        mentioned_bot_ids: [],
        status: 'completed' as const,
        error_message: null,
        created_at: '2026-12-09T10:14:00.000Z',
      };
      backend.emitBotGroupMessage(created.id, uncachedMsg);
      await new Promise((r) => setTimeout(r, 20));
      expect(
        queryClient.getQueryData<BotGroupMessageListResponse>(
          queryKeys.botGroupMessages(created.id),
        ),
      ).toBeUndefined();

      // 2. Loaded group cache: SSE upserts and deduplicates by message.id
      queryClient.setQueryData<BotGroupMessageListResponse>(
        queryKeys.botGroupMessages(created.id),
        { items: [], next_cursor: null, has_more: false },
      );
      const sseMessage = {
        id: 'bgmsg_sse_1',
        group_id: created.id,
        sender_kind: 'bot' as const,
        sender_bot_id: SEED_BOT_IDS.devLead,
        sender_name: 'Dev Lead',
        content: 'SSE 增量消息',
        reply_policy: null,
        mentioned_bot_ids: [],
        status: 'completed' as const,
        error_message: null,
        created_at: '2026-12-09T10:15:00.000Z',
      };
      backend.emitBotGroupMessage(created.id, sseMessage);
      backend.emitBotGroupMessage(created.id, sseMessage);
      await new Promise((r) => setTimeout(r, 20));

      const msgs = queryClient.getQueryData<BotGroupMessageListResponse>(
        queryKeys.botGroupMessages(created.id),
      );
      expect(msgs?.items).toHaveLength(1);
      expect(msgs?.items[0]?.id).toBe('bgmsg_sse_1');

      await api.deleteBotGroup(created.id);
      await new Promise((r) => setTimeout(r, 20));
      const listAfterDelete = queryClient.getQueryData<BotGroupListResponse>(
        queryKeys.botGroups(),
      );
      expect(listAfterDelete?.items.some((g) => g.id === created.id)).toBe(
        false,
      );
    } finally {
      bridge.stop();
      ac.abort();
    }
  });

  it('handles reply policy mapping, message deduplication, waiting bot tracking, and legacy localStorage teamFolders safely', () => {
    const backend = new FakeBackend();
    const members = backend.bots.slice(0, 2);
    const first = members[0];
    const second = members[1];
    if (!first || !second) throw new Error('missing seed bots');

    expect(toApiReplyPolicy({ kind: 'bot', botId: first.id })).toEqual({
      kind: 'bot',
      bot_id: first.id,
    });
    expect(
      fromApiReplyPolicy({ kind: 'bot', bot_id: 'removed-bot' }, members),
    ).toEqual({ kind: 'bot', botId: first.id });

    const userMsg = {
      id: 'm1',
      group_id: 'g1',
      sender_kind: 'user' as const,
      sender_bot_id: null,
      sender_name: 'You',
      content: 'hi',
      reply_policy: null,
      mentioned_bot_ids: [],
      status: 'completed' as const,
      error_message: null,
      created_at: '2026-12-09T10:00:00.000Z',
    };
    const botReply = {
      ...userMsg,
      id: 'm2',
      sender_kind: 'bot' as const,
      sender_bot_id: first.id,
      sender_name: first.display_name,
      created_at: '2026-12-09T10:00:01.000Z',
    };
    const now = Date.parse('2026-12-09T10:00:05.000Z');
    expect(mergeGroupMessages([userMsg, botReply], [botReply])).toHaveLength(2);
    expect(
      resolveWaitingBotIds(
        {
          afterMessageId: 'm1',
          botIds: [first.id, second.id],
          startedAt: now - 5_000,
        },
        [userMsg, botReply],
        now,
      ),
    ).toEqual([second.id]);
    // Exceeding 90s timeout automatically clears waiting responders
    expect(
      resolveWaitingBotIds(
        {
          afterMessageId: 'm1',
          botIds: [first.id, second.id],
          startedAt: now - PENDING_GROUP_REPLY_TIMEOUT_MS,
        },
        [userMsg, botReply],
        now,
      ),
    ).toEqual([]);

    // patchBotGroupAfterSend never overwrites a newer SSE last_message
    const qc = new QueryClient();
    const newerGroup = backend.seedBotGroup({
      id: 'g1',
      name: 'Fresh',
      member_bot_ids: [first.id, second.id],
      last_message: {
        id: 'm_newer',
        sender_kind: 'bot',
        sender_bot_id: first.id,
        sender_name: first.display_name,
        content: 'newer sse reply',
        status: 'completed',
        created_at: '2026-12-09T10:05:00.000Z',
      },
      last_message_at: '2026-12-09T10:05:00.000Z',
    });
    qc.setQueryData(queryKeys.botGroup('g1'), newerGroup);
    qc.setQueryData(queryKeys.botGroups(), { items: [newerGroup] });
    patchBotGroupAfterSend(qc, 'g1', {
      message: userMsg,
      effective_reply_policy: { kind: 'all' },
      dispatched_bot_ids: [first.id],
    });
    const afterPatch = qc.getQueryData<typeof newerGroup>(
      queryKeys.botGroup('g1'),
    );
    expect(afterPatch?.last_message?.id).toBe('m_newer');
    expect(afterPatch?.last_message_at).toBe('2026-12-09T10:05:00.000Z');
    expect(afterPatch?.reply_policy).toEqual({ kind: 'all' });

    // Legacy localStorage prefs containing old teamFolders migrate collapsed state without crashing
    const migrated = sanitize({
      teamFolders: [
        { id: 'legacy-1', name: 'Old', botIds: [first.id], collapsed: true },
        { id: 'legacy-2', name: 'Open', botIds: [second.id], collapsed: false },
      ],
    });
    expect(migrated.collapsedGroupIds).toEqual(['legacy-1']);
  });
});
