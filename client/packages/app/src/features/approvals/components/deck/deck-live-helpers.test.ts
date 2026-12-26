import { describe, expect, it } from 'vitest';

import type { AttentionItem } from '../../model/use-attention';

import {
  buildDecisionIdempotencyFingerprint,
  buildLiveDeckItem,
  isCommandApprovalInboxKind,
  isDeckConflictError,
  isIdempotencyConflictError,
  isSafeExternalUrl,
  loadPersistedDeckDrafts,
  mapAttentionItemToDeckSummary,
  mapCommentsToDeckActivities,
  mapRecordLinesToDeckMessages,
  mapWorkItemResources,
  removePersistedDeckDraft,
  resetPersistedDeckDrafts,
  savePersistedDeckDraft,
} from './deck-live-helpers';
import { createEmptyDeckDraft, readDeckDraft } from './deck-types';

import {
  ApiError,
  type Bot,
  type InboxItem,
  type RecordLine,
  type WorkItemCommentView,
  type WorkItemDetailView,
} from '@/lib/api';
import { createDefaultBots } from '@/testing/fake-seed';

const SEEDED_BOT = createDefaultBots('2026-12-20T00:00:00.000Z')[0];
if (!SEEDED_BOT) {
  throw new Error('Expected at least one seeded bot');
}
const BOT_ALPHA: Bot = {
  ...SEEDED_BOT,
  id: 'bot_alpha',
  name: '@Dev Lead',
  avatar_ref: 'avatar-alpha',
};

function makeDetail(
  overrides: Partial<WorkItemDetailView> = {},
): WorkItemDetailView {
  return {
    id: 'wi_main',
    owner_bot_id: BOT_ALPHA.id,
    owner_bot_name: '@Dev Lead',
    parent_item_id: null,
    depth: 0,
    title: '上线全局一叠与任务控制面',
    description: '完整接线',
    done_means: '双端门禁与 L1/L3 冒烟全绿',
    status: 'needs_you',
    priority: 'p0',
    project_id: 'proj_1',
    worktree_id: 'wt_1',
    session_id: 'sess_1',
    swarm_task_id: null,
    swarm_id: 'swm_01ABC',
    pending_inbox_count: 1,
    pending_inbox_ids: ['inb_choice_1'],
    blocked_by_item_ids: ['wi_upstream'],
    progress: {
      total: 1,
      done: 0,
      cancelled: 0,
      in_progress: 1,
      needs_you: 0,
      waiting: 0,
    },
    revision: 3,
    created_at: '2026-12-22T08:00:00.000Z',
    updated_at: '2026-12-22T09:00:00.000Z',
    waiting_since: '2026-12-22T08:30:00.000Z',
    children: [
      {
        id: 'wi_child_1',
        owner_bot_id: BOT_ALPHA.id,
        owner_bot_name: 'Dev Lead',
        parent_item_id: 'wi_main',
        depth: 1,
        title: '补齐一叠集成测试',
        description: '',
        done_means: '',
        status: 'in_progress',
        priority: 'p1',
        project_id: 'proj_1',
        worktree_id: null,
        session_id: 'sess_1',
        swarm_task_id: null,
        pending_inbox_count: 0,
        pending_inbox_ids: [],
        blocked_by_item_ids: [],
        progress: {
          total: 0,
          done: 0,
          cancelled: 0,
          in_progress: 0,
          needs_you: 0,
          waiting: 0,
        },
        revision: 1,
        created_at: '2026-12-22T08:10:00.000Z',
        updated_at: '2026-12-22T08:10:00.000Z',
      },
    ],
    dependencies: [
      {
        item_id: 'wi_main',
        depends_on_item_id: 'wi_upstream',
        created_at: '2026-12-22T08:01:00.000Z',
        title: '后端原子附件契约',
        status: 'done',
      },
    ],
    dependents: [
      {
        item_id: 'wi_downstream',
        depends_on_item_id: 'wi_main',
        created_at: '2026-12-22T08:02:00.000Z',
        title: 'Bot 空间集成收口',
        status: 'waiting',
      },
    ],
    links: [
      {
        id: 'lnk_pr',
        item_id: 'wi_main',
        link_kind: 'github_pr',
        target_ref: 'https://github.com/LunaY77/ello/pull/418',
        label: 'PR #418',
        created_at: '2026-12-22T08:05:00.000Z',
      },
    ],
    github_pr_snapshot: {
      kind: 'pr',
      host: 'github.com',
      owner: 'LunaY77',
      repo: 'ello',
      number: 418,
      title: 'feat: global deck',
      state: 'open',
      ci_status: 'passed',
      ci_summary: 'All checks green',
      mergeable: 'mergeable',
      unresolved_threads: 0,
      url: 'https://github.com/LunaY77/ello/pull/418',
      synced_at: '2026-12-22T08:40:00.000Z',
    },
    ...overrides,
  };
}

describe('deck-live-helpers', () => {
  it('maps PR snapshot, safe external URL, and swarm_id fallback chip cleanly', () => {
    const res = mapWorkItemResources(makeDetail(), 'zh-CN');
    expect(res.swarmLinks).toEqual([]);
    expect(res.attachments).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          id: 'pr-418',
          name: 'PR #418',
          kind: 'pr',
          statusLabel: 'CI ✓',
          href: 'https://github.com/LunaY77/ello/pull/418',
        }),
        expect.objectContaining({
          id: 'swarm-swm_01ABC',
          kind: 'swarm',
        }),
      ]),
    );

    const basePr = makeDetail().github_pr_snapshot;
    if (!basePr) throw new Error('Expected seeded PR snapshot');
    const draftRes = mapWorkItemResources(
      makeDetail({
        github_pr_snapshot: {
          ...basePr,
          state: 'draft',
          ci_status: 'neutral',
        },
      }),
      'en',
    );
    expect(
      draftRes.attachments.find((a) => a.id === 'pr-418')?.statusLabel,
    ).toBe('Draft');
  });

  it('identifies command/security inbox kinds and excludes cmd-only attention items from Deck queue', () => {
    expect(isCommandApprovalInboxKind('cmd')).toBe(true);
    expect(isCommandApprovalInboxKind('browser_write')).toBe(true);
    expect(isCommandApprovalInboxKind('computer_foreground')).toBe(true);
    expect(isCommandApprovalInboxKind('choice')).toBe(false);

    const botsById = new Map([[BOT_ALPHA.id, BOT_ALPHA]]);
    const cmdInbox: InboxItem = {
      id: 'inb_cmd_1',
      kind: 'cmd',
      state: 'pending',
      bot_id: BOT_ALPHA.id,
      session_id: 'sess_1',
      run_id: 'run_1',
      title: 'bash',
      summary: '',
      payload: {},
      resolution: null,
      created_at: '2026-12-22T08:00:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };
    const cmdOnlyEntry: AttentionItem = {
      id: 'att_cmd',
      kind: 'work_item',
      botId: BOT_ALPHA.id,
      botName: 'Dev Lead',
      sessionId: 'sess_1',
      title: 'Run bash',
      summary: '',
      waitingSince: '2026-12-22T08:00:00.000Z',
      workItemId: 'wi_cmd',
      inboxId: cmdInbox.id,
      workItem: makeDetail({ id: 'wi_cmd', active_ask: null }),
      inboxItem: cmdInbox,
      linkedInboxItems: [cmdInbox],
    };
    expect(mapAttentionItemToDeckSummary(cmdOnlyEntry, botsById)).toBeNull();
  });

  it('maps session records to pure Deck transcript messages with folded process summary and clickable needs_you_anchor', () => {
    const records: RecordLine[] = [
      {
        seq: 12,
        node_id: 'nd_12',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-22T08:12:00.000Z',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [{ type: 'output_text', text: '请确认发布策略。' }],
          },
          meta: { run_id: 'run_1', at: '2026-12-22T08:12:00.000Z' },
        },
      },
      {
        seq: 10,
        node_id: 'nd_10',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-22T08:10:00.000Z',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '准备发版' }],
          },
          meta: { run_id: 'run_1', at: '2026-12-22T08:10:00.000Z' },
        },
      },
      {
        seq: 10.5,
        node_id: 'nd_read',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-22T08:10:30.000Z',
        data: {
          item: {
            type: 'function_call',
            call_id: 'c_read',
            name: 'read_file',
            arguments: '{"path":"README.md"}',
          },
          meta: { run_id: 'run_1', at: '2026-12-22T08:10:30.000Z' },
        },
      },
      {
        seq: 11,
        node_id: 'nd_11',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-22T08:11:00.000Z',
        data: {
          item: {
            type: 'function_call',
            call_id: 'c_1',
            name: 'ask_user',
            arguments: JSON.stringify({ question: '是否立即切流？' }),
          },
          meta: { run_id: 'run_1', at: '2026-12-22T08:11:00.000Z' },
        },
      },
    ];

    const msgs = mapRecordLinesToDeckMessages(
      records,
      'zh-CN',
      {
        sessionId: 'sess_1',
        nodeId: 'nd_11',
        seq: 11,
        reachable: true,
      },
      '是否立即切流？',
    );
    expect(msgs.map((m) => [m.seq, m.role])).toEqual([
      [10, 'user'],
      [10.5, 'process'],
      [11, 'needs_you_anchor'],
      [12, 'assistant'],
    ]);
    expect(msgs[1]?.content).toBe('读取了 1 个文件');
    expect(msgs[2]?.content).toBe('是否立即切流？');

    // Completed / non-pending task (pendingQuestionPrompt = null) must NEVER render a dead needs_you_anchor
    const doneMsgs = mapRecordLinesToDeckMessages(
      records,
      'zh-CN',
      {
        sessionId: 'sess_1',
        nodeId: 'nd_11',
        seq: 11,
        reachable: true,
      },
      null,
    );
    expect(doneMsgs.some((m) => m.role === 'needs_you_anchor')).toBe(false);

    // Multi-round ask_user in a pending task: only the single active/latest ask_user renders needs_you_anchor
    const multiAskRecords: RecordLine[] = [
      ...records,
      {
        seq: 15,
        node_id: 'nd_15',
        kind: 'item',
        run_id: 'run_2',
        created_at: '2026-12-22T08:15:00.000Z',
        data: {
          item: {
            type: 'function_call',
            call_id: 'c_2',
            name: 'ask_user',
            arguments: JSON.stringify({ question: '确认第二轮灰度比例？' }),
          },
          meta: { run_id: 'run_2', at: '2026-12-22T08:15:00.000Z' },
        },
      },
    ];
    const multiPendingMsgs = mapRecordLinesToDeckMessages(
      multiAskRecords,
      'zh-CN',
      null,
      '确认第二轮灰度比例？',
    );
    const anchorStrips = multiPendingMsgs.filter(
      (m) => m.role === 'needs_you_anchor',
    );
    expect(anchorStrips).toHaveLength(1);
    expect(anchorStrips[0]?.seq).toBe(15);
    expect(anchorStrips[0]?.content).toBe('确认第二轮灰度比例？');
  });

  it('builds flat live DeckItem stripping @ prefix, folding answered historical asks without duplicating replies, handling attachment-only replies, and omitting decision form for command-only approvals', () => {
    const botsById = new Map([[BOT_ALPHA.id, BOT_ALPHA]]);
    const comments: WorkItemCommentView[] = [
      {
        id: 'cmt_old_ask',
        item_id: 'wi_main',
        author_kind: 'bot',
        author_bot_id: BOT_ALPHA.id,
        kind: 'ask',
        body: '先确认打包平台？',
        attachments: [],
        created_at: '2026-12-22T08:15:00.000Z',
      },
      {
        id: 'cmt_old_reply',
        item_id: 'wi_main',
        author_kind: 'user',
        author_bot_id: null,
        kind: 'comment',
        reply_to_comment_id: 'cmt_old_ask',
        body: '先打 macOS arm64',
        attachments: [],
        created_at: '2026-12-22T08:20:00.000Z',
      },
      {
        id: 'cmt_att_ask',
        item_id: 'wi_main',
        author_kind: 'bot',
        author_bot_id: BOT_ALPHA.id,
        kind: 'ask',
        body: '请上传验收截图',
        attachments: [],
        created_at: '2026-12-22T08:22:00.000Z',
      },
      {
        id: 'cmt_att_reply',
        item_id: 'wi_main',
        author_kind: 'user',
        author_bot_id: null,
        kind: 'comment',
        reply_to_comment_id: 'cmt_att_ask',
        body: '',
        attachments: ['/v1/items/wi_main/attachments/confirm-shot.png'],
        created_at: '2026-12-22T08:25:00.000Z',
      },
      {
        id: 'cmt_1',
        item_id: 'wi_main',
        author_kind: 'bot',
        author_bot_id: BOT_ALPHA.id,
        kind: 'ask',
        body: '请选择默认方案',
        attachments: [],
        created_at: '2026-12-22T08:30:00.000Z',
      },
      {
        id: 'cmt_2',
        item_id: 'wi_main',
        author_kind: 'user',
        author_bot_id: null,
        kind: 'comment',
        body: '先补一条备注',
        attachments: ['/v1/items/wi_main/attachments/proof.png'],
        created_at: '2026-12-22T08:35:00.000Z',
      },
    ];
    const choiceInbox: InboxItem = {
      id: 'inb_choice_1',
      kind: 'choice',
      state: 'pending',
      bot_id: BOT_ALPHA.id,
      session_id: 'sess_1',
      run_id: 'run_1',
      title: '选择默认方案？',
      summary: '',
      payload: {
        question: '选择默认方案？',
        options: [
          { id: 'opt_a', label: '方案 A', recommended: true },
          { id: 'opt_b', label: '方案 B' },
        ],
      },
      resolution: null,
      created_at: '2026-12-22T08:30:00.000Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    };

    const activities = mapCommentsToDeckActivities(
      comments,
      botsById,
      'zh-CN',
      'cmt_1',
    );
    // Consumed replies (cmt_old_reply, cmt_att_reply) are folded into their asks and NOT rendered twice
    expect(activities.map((a) => a.id)).toEqual([
      'cmt_old_ask',
      'cmt_att_ask',
      'cmt_1',
      'cmt_2',
    ]);
    expect(activities[0]?.foldedAskQuestion).toBe('先确认打包平台？');
    expect(activities[0]?.foldedAnswerText).toBe('先打 macOS arm64');
    expect(activities[0]?.cardTone).toBe('quiet');
    // Attachment-only reply falls back cleanly to attachment filename (never repeating the question text)
    expect(activities[1]?.foldedAskQuestion).toBe('请上传验收截图');
    expect(activities[1]?.foldedAnswerText).toBe('confirm-shot.png');
    expect(activities[1]?.cardTone).toBe('quiet');
    expect(activities[2]?.authorName).toBe('Dev Lead');
    expect(activities[2]?.foldedAskQuestion).toBeNull();
    expect(activities[2]?.cardTone).toBe('substantive');
    expect(activities[3]?.text).toContain('proof.png');

    const deckItem = buildLiveDeckItem({
      item: makeDetail(),
      comments,
      activeChoiceInbox: choiceInbox,
      hasCommandApprovalOnly: false,
      botsById,
      sourceExcerpt: null,
      locale: 'zh-CN',
      clockNow: Date.parse('2026-12-22T09:00:00.000Z'),
    });
    expect(deckItem.bot.name).toBe('Dev Lead');
    expect(deckItem.question?.options?.map((o) => o.id)).toEqual([
      'opt_a',
      'opt_b',
    ]);
    expect(deckItem.question?.notes?.[0]?.text).toContain('先补一条备注');

    const cmdGuarded = buildLiveDeckItem({
      item: makeDetail(),
      comments,
      activeChoiceInbox: null,
      hasCommandApprovalOnly: true,
      botsById,
      sourceExcerpt: null,
      locale: 'zh-CN',
      clockNow: Date.parse('2026-12-22T09:00:00.000Z'),
    });
    expect(cmdGuarded.question).toBeNull();
  });

  it('persists and clears item:<id> drafts in memory/storage across item switches', () => {
    resetPersistedDeckDrafts();
    const saved = savePersistedDeckDraft('wi_persist_1', {
      ...createEmptyDeckDraft(),
      text: '保留的决策草稿',
      selectedOptionIds: ['opt_a'],
    });
    expect(readDeckDraft(saved, 'wi_persist_1').text).toBe('保留的决策草稿');
    expect(
      readDeckDraft(loadPersistedDeckDrafts(), 'wi_persist_1')
        .selectedOptionIds,
    ).toEqual(['opt_a']);

    const afterRemove = removePersistedDeckDraft('wi_persist_1');
    expect(readDeckDraft(afterRemove, 'wi_persist_1').text).toBe('');
    resetPersistedDeckDrafts();
  });

  it('distinguishes 409 common.idempotency_conflict from already-resolved conflicts and includes revision in structured fingerprint', () => {
    const idemConflict = new ApiError(
      409,
      'common.idempotency_conflict',
      'Body mismatch',
    );
    const alreadyResolved = new ApiError(
      409,
      'collab.already_resolved',
      'Already resolved',
    );
    const conflictCodeError = new ApiError(
      409,
      'common.revision_conflict',
      'Conflict',
    );

    expect(isIdempotencyConflictError(idemConflict)).toBe(true);
    expect(isDeckConflictError(idemConflict)).toBe(false);
    expect(isDeckConflictError(alreadyResolved)).toBe(true);
    expect(isDeckConflictError(conflictCodeError)).toBe(true);

    const fpRev1 = buildDecisionIdempotencyFingerprint([
      'decide',
      'wi_1',
      'inb_1',
      1,
      ['opt_a'],
      'note:with:colons',
      [],
    ]);
    const fpRev2 = buildDecisionIdempotencyFingerprint([
      'decide',
      'wi_1',
      'inb_1',
      2,
      ['opt_a'],
      'note:with:colons',
      [],
    ]);
    expect(fpRev1).not.toBe(fpRev2);
  });

  it('validates safe http/https URLs strictly via URL parsing', () => {
    expect(isSafeExternalUrl('https://github.com/LunaY77/ello/pull/419')).toBe(
      'https://github.com/LunaY77/ello/pull/419',
    );
    expect(isSafeExternalUrl('http://127.0.0.1:8080/health')).toBe(
      'http://127.0.0.1:8080/health',
    );
    expect(isSafeExternalUrl('javascript:alert(1)')).toBeUndefined();
    expect(
      isSafeExternalUrl('data:text/html,<script>1</script>'),
    ).toBeUndefined();
    expect(isSafeExternalUrl('file:///etc/passwd')).toBeUndefined();
    expect(isSafeExternalUrl('https://not a valid url')).toBeUndefined();
  });

  it('sanitizes malformed or unsafe attachment entries when loading persisted drafts', () => {
    const fakeStorage = new Map<string, string>();
    const prevWindow = (globalThis as { window?: unknown }).window;
    (globalThis as { window?: unknown }).window = {
      sessionStorage: {
        getItem: (k: string) => fakeStorage.get(k) ?? null,
        setItem: (k: string, v: string) => {
          fakeStorage.set(k, v);
        },
        removeItem: (k: string) => {
          fakeStorage.delete(k);
        },
      },
    };
    try {
      fakeStorage.set(
        'ello.deck.drafts.v1',
        JSON.stringify({
          'item:wi_san': {
            mode: 'decide',
            text: 'draft',
            selectedOptionIds: ['opt_1', 42],
            attachments: [
              {
                id: 'att_good',
                name: 'proof.png',
                kind: 'file',
                uri: '/v1/items/wi_san/attachments/proof.png',
              },
              {
                id: 'att_bad_uri',
                name: 'xss.png',
                kind: 'link',
                uri: 'javascript:alert(1)',
                href: 'javascript:alert(1)',
              },
              { id: '', name: 'missing-id.png' },
              'not-an-object',
            ],
            followUpText: 'hi',
            followUpAttachments: [null, { id: 'f1', name: 'log.txt' }],
          },
          'non-item-key': { text: 'ignored' },
        }),
      );
      const loaded = loadPersistedDeckDrafts();
      expect(Object.keys(loaded)).toEqual(['item:wi_san']);
      const draft = readDeckDraft(loaded, 'wi_san');
      expect(draft.selectedOptionIds).toEqual(['opt_1']);
      expect(draft.attachments).toEqual([
        {
          id: 'att_good',
          name: 'proof.png',
          kind: 'file',
          removable: true,
          uri: '/v1/items/wi_san/attachments/proof.png',
        },
        {
          id: 'att_bad_uri',
          name: 'xss.png',
          kind: 'link',
          removable: true,
        },
      ]);
      expect(draft.followUpAttachments).toEqual([
        { id: 'f1', name: 'log.txt', kind: 'file', removable: true },
      ]);
      resetPersistedDeckDrafts();
    } finally {
      if (prevWindow === undefined) {
        delete (globalThis as { window?: unknown }).window;
      } else {
        (globalThis as { window?: unknown }).window = prevWindow;
      }
    }
  });

  it('localizes Deck header waitLabel for both zh-CN and en across live items and attention summaries', () => {
    const botsById = new Map<string, Bot>([[BOT_ALPHA.id, BOT_ALPHA]]);
    const nowMs = Date.parse('2026-12-23T10:02:00.000Z');
    const twoMinAgoIso = '2026-12-23T10:00:00.000Z';
    const justNowIso = '2026-12-23T10:01:45.000Z';

    const runningItem = makeDetail({
      id: 'wi_running',
      status: 'in_progress',
      active_ask: null,
      updated_at: twoMinAgoIso,
    });
    const zhRunning = buildLiveDeckItem({
      item: runningItem,
      comments: [],
      activeChoiceInbox: null,
      hasCommandApprovalOnly: false,
      botsById,
      sourceExcerpt: null,
      locale: 'zh-CN',
      clockNow: nowMs,
    });
    const enRunning = buildLiveDeckItem({
      item: runningItem,
      comments: [],
      activeChoiceInbox: null,
      hasCommandApprovalOnly: false,
      botsById,
      sourceExcerpt: null,
      locale: 'en',
      clockNow: nowMs,
    });
    expect(zhRunning.waitLabel).toBe('2 分钟前');
    expect(enRunning.waitLabel).toBe('2m');

    const recentDoneItem = makeDetail({
      id: 'wi_done',
      status: 'done',
      active_ask: null,
      updated_at: justNowIso,
    });
    expect(
      buildLiveDeckItem({
        item: recentDoneItem,
        comments: [],
        activeChoiceInbox: null,
        hasCommandApprovalOnly: false,
        botsById,
        sourceExcerpt: null,
        locale: 'zh-CN',
        clockNow: nowMs,
      }).waitLabel,
    ).toBe('刚刚');
    expect(
      buildLiveDeckItem({
        item: recentDoneItem,
        comments: [],
        activeChoiceInbox: null,
        hasCommandApprovalOnly: false,
        botsById,
        sourceExcerpt: null,
        locale: 'en',
        clockNow: nowMs,
      }).waitLabel,
    ).toBe('now');

    const summaryEntry: AttentionItem = {
      id: 'att_loc',
      kind: 'work_item',
      botId: BOT_ALPHA.id,
      botName: 'Dev Lead',
      sessionId: 'sess_1',
      title: 'Confirm release',
      summary: '',
      waitingSince: new Date(Date.now() - 10_000).toISOString(),
      workItemId: 'wi_att_loc',
      inboxId: null,
      workItem: makeDetail({ id: 'wi_att_loc' }),
      inboxItem: null,
      linkedInboxItems: [],
    };
    expect(
      mapAttentionItemToDeckSummary(summaryEntry, botsById, 'zh-CN')?.waitLabel,
    ).toBe('刚刚');
    expect(
      mapAttentionItemToDeckSummary(summaryEntry, botsById, 'en')?.waitLabel,
    ).toBe('now');
  });

  it('filters work-item lifecycle notices and wake headers by source_kind/structured meta without swallowing normal user messages, and strips <event> protocol extra lines', () => {
    const records: RecordLine[] = [
      {
        seq: 1,
        node_id: 'nd_act_1',
        kind: 'system.notice',
        created_at: '2026-12-24T03:00:00.000Z',
        data: {
          code: 'session.activity',
          text: '[UAT 专项] 长会话默认落底: Created (Planned)',
          metadata: {
            domain: 'work_item',
            verb: 'item_updated',
            entity_id: 'wi_uat_1',
            state: 'planned',
            subject_label: '[UAT 专项] 长会话默认落底',
            summary: 'Created (Planned)',
          },
        },
      },
      {
        seq: 2,
        node_id: 'nd_tool_item',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-24T03:00:30.000Z',
        data: {
          item: {
            type: 'function_call',
            call_id: 'call_item_set',
            name: 'item_set_status',
            arguments: '{"status":"in_progress"}',
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:00:30.000Z' },
        },
      },
      {
        seq: 3,
        node_id: 'nd_wake_1',
        kind: 'item',
        run_id: 'run_1',
        source_kind: 'work_item_comment',
        created_at: '2026-12-24T03:01:00.000Z',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_comment] item=wi_uat_1 comment_id=cmt_1\n请继续推进',
              },
            ],
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:01:00.000Z' },
        },
      },
      {
        seq: 4,
        node_id: 'nd_wake_2',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-24T03:01:10.000Z',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_ask_answered] item=wi_uat_1 comment_id=cmt_2 status=in_progress\nQuestion: 选哪版？',
              },
            ],
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:01:10.000Z' },
        },
      },
      {
        seq: 5,
        node_id: 'nd_real_user',
        kind: 'item',
        run_id: 'run_1',
        source_kind: 'app',
        created_at: '2026-12-24T03:01:20.000Z',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: [
                  '<event kind="owner.message" channel="app" time="2026-12-24T03:01:20Z" reply="expected">',
                  '把真实原话展示出来',
                  '[file] /tmp/report.png (report.png, 2048 bytes)',
                  '[earlier message from you, sent 03:00] 之前的背景',
                  '</event>',
                ].join('\n'),
              },
            ],
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:01:20.000Z' },
        },
      },
      {
        seq: 5.5,
        node_id: 'nd_user_typed_bracket',
        kind: 'item',
        run_id: 'run_1',
        source_kind: 'app',
        created_at: '2026-12-24T03:01:25.000Z',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '<event kind="owner.message" channel="app">\n[work_item_comment] 用户手打协议示例不应被误吞\n</event>',
              },
            ],
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:01:25.000Z' },
        },
      },
      {
        seq: 5.6,
        node_id: 'nd_user_unstructured_bracket',
        kind: 'item',
        run_id: 'run_1',
        source_kind: null,
        created_at: '2026-12-24T03:01:26.000Z',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_ask_answered] 无协议元字段的普通文本',
              },
            ],
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:01:26.000Z' },
        },
      },
      {
        seq: 6,
        node_id: 'nd_real_assistant',
        kind: 'item',
        run_id: 'run_1',
        created_at: '2026-12-24T03:01:30.000Z',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [{ type: 'output_text', text: '好的，已整理完成。' }],
          },
          meta: { run_id: 'run_1', at: '2026-12-24T03:01:30.000Z' },
        },
      },
    ];

    const zhMessages = mapRecordLinesToDeckMessages(records, 'zh-CN');
    expect(zhMessages.map((m) => [m.seq, m.role, m.content])).toEqual([
      [5, 'user', '把真实原话展示出来'],
      [5.5, 'user', '[work_item_comment] 用户手打协议示例不应被误吞'],
      [5.6, 'user', '[work_item_ask_answered] 无协议元字段的普通文本'],
      [6, 'assistant', '好的，已整理完成。'],
    ]);

    const enMessages = mapRecordLinesToDeckMessages(records, 'en');
    expect(enMessages.map((m) => [m.seq, m.role])).toEqual([
      [5, 'user'],
      [5.5, 'user'],
      [5.6, 'user'],
      [6, 'assistant'],
    ]);
  });
});
