import { describe, expect, it } from 'vitest';

import {
  extractBrowserHandoffAttribution,
  formatDownloadBytes,
  isDownloadHandoffEvent,
  resolveHandoffReasonLabel,
} from './browser-types';
import {
  classifySystemEventTone,
  extractCommentAsk,
  extractCommentReplyQuote,
  findOpenAskComment,
  formatAttachmentBytes,
  groupActivityComments,
  isLegalManualStatusTransition,
  isPreviewableImageAttachment,
  localizeSystemCommentBody,
  parseWorkItemAttachmentUri,
} from './item-detail-helpers';

import type { WorkItemComment } from '@/lib/api';

describe('item-detail-helpers (pure domain logic)', () => {
  it('extracts structured comment.ask across open, answered, superseded, and voided states', () => {
    const askPayload: NonNullable<WorkItemComment['ask']> = {
      comment_id: 'wicmt_ask_1',
      inbox_item_id: 'inb_1',
      question: '选择哪个存储后端？',
      options: [
        {
          id: 'opt_1',
          label: 'SQLite WAL',
          description: '本地嵌入式零运维',
          recommended: true,
        },
        {
          id: 'opt_2',
          label: 'PostgreSQL',
          recommended: false,
        },
      ],
      recommended: 'opt_1',
      state: 'open',
      multi_select: false,
      created_at: '2026-12-20T00:00:00.000Z',
    };
    const baseComment: WorkItemComment = {
      id: 'wicmt_ask_1',
      item_id: 'witem_1',
      author_kind: 'bot',
      author_bot_id: 'bot_1',
      kind: 'ask',
      body: '上下文说明',
      ask: askPayload,
      created_at: '2026-12-20T00:00:00.000Z',
    };

    const openAsk = extractCommentAsk(baseComment, new Set());
    expect(openAsk).toMatchObject({
      commentId: 'wicmt_ask_1',
      inboxItemId: 'inb_1',
      question: '选择哪个存储后端？',
      state: 'open',
      answered: false,
    });
    expect(openAsk?.options[0]?.description).toBe('本地嵌入式零运维');

    // Optimistic answeredIds flips open -> answered
    const optimisticAnswered = extractCommentAsk(
      baseComment,
      new Set(['wicmt_ask_1']),
    );
    expect(optimisticAnswered?.state).toBe('answered');
    expect(optimisticAnswered?.answered).toBe(true);

    // Superseded and voided states are preserved faithfully
    const superseded = extractCommentAsk(
      {
        ...baseComment,
        ask: { ...askPayload, state: 'superseded' },
      },
      new Set(),
    );
    expect(superseded?.state).toBe('superseded');
    expect(superseded?.answered).toBe(false);
  });

  it('extracts native reply_to_comment_id + reply_to_question and falls back to active_ask before comments load', () => {
    const answerComment: WorkItemComment = {
      id: 'wicmt_ans_1',
      item_id: 'witem_1',
      author_kind: 'user',
      kind: 'answer',
      body: 'SQLite WAL',
      reply_to_comment_id: 'wicmt_ask_1',
      reply_to_question: '选择哪个存储后端？',
      created_at: '2026-12-20T00:01:00.000Z',
    };
    expect(extractCommentReplyQuote(answerComment)).toEqual({
      replyToCommentId: 'wicmt_ask_1',
      replyToLabel: '选择哪个存储后端？',
    });

    const fallbackTarget = findOpenAskComment([], new Set(), {
      comment_id: 'wicmt_live_open',
      inbox_item_id: 'inb_live',
      question: '请输入自定义发布标签',
      options: [],
      state: 'open',
      multi_select: false,
      created_at: '2026-12-20T00:00:00.000Z',
    });
    expect(fallbackTarget?.commentId).toBe('wicmt_live_open');
    expect(fallbackTarget?.ask.options).toEqual([]);
  });

  it('enforces manual status transition legality (no orphan needs_you, terminal only reopens to in_progress)', () => {
    expect(
      isLegalManualStatusTransition('in_progress', 'needs_you', false),
    ).toBe(false);
    expect(
      isLegalManualStatusTransition('in_progress', 'needs_you', true),
    ).toBe(true);
    expect(isLegalManualStatusTransition('done', 'planned', false)).toBe(false);
    expect(isLegalManualStatusTransition('done', 'waiting', false)).toBe(false);
    expect(isLegalManualStatusTransition('done', 'in_progress', false)).toBe(
      true,
    );
    expect(
      isLegalManualStatusTransition('cancelled', 'in_progress', false),
    ).toBe(true);
  });

  it('parses valid work item attachment URIs safely', () => {
    expect(
      parseWorkItemAttachmentUri(
        '/v1/items/witem_123/attachments/screen%201.png',
      ),
    ).toEqual({
      itemId: 'witem_123',
      filename: 'screen 1.png',
    });
    expect(parseWorkItemAttachmentUri('https://evil.example/a.png')).toBeNull();
  });

  it('folds consecutive superseded/voided asks into superseded-run groups while keeping open asks standalone', () => {
    const mkAsk = (
      id: string,
      state: 'open' | 'answered' | 'superseded' | 'voided',
    ): WorkItemComment => ({
      id,
      item_id: 'witem_1',
      author_kind: 'bot',
      author_bot_id: 'bot_1',
      kind: 'ask',
      body: `body ${id}`,
      ask: {
        comment_id: id,
        inbox_item_id: `inb_${id}`,
        question: `问题 ${id}`,
        options: [],
        state,
        multi_select: false,
        created_at: '2026-12-20T00:00:00.000Z',
      },
      created_at: '2026-12-20T00:00:00.000Z',
    });

    const grouped = groupActivityComments(
      [
        mkAsk('a1', 'superseded'),
        mkAsk('a2', 'superseded'),
        mkAsk('a3', 'voided'),
        mkAsk('a4', 'open'),
      ],
      new Set(),
    );
    expect(grouped).toHaveLength(2);
    expect(grouped[0]?.kind).toBe('superseded-ask-run');
    if (grouped[0]?.kind === 'superseded-ask-run') {
      expect(grouped[0].items.map((i) => i.comment.id)).toEqual([
        'a1',
        'a2',
        'a3',
      ]);
    }
    expect(grouped[1]?.kind).toBe('comment');
  });

  it('identifies previewable image attachments and formats byte sizes cleanly', () => {
    expect(
      isPreviewableImageAttachment({
        filename: 'shot.png',
        contentType: 'image/png',
      }),
    ).toBe(true);
    expect(
      isPreviewableImageAttachment({
        filename: 'diagram.webp',
        contentType: 'application/octet-stream',
      }),
    ).toBe(true);
    expect(
      isPreviewableImageAttachment({
        filename: 'report.pdf',
        contentType: 'application/pdf',
      }),
    ).toBe(false);
    expect(formatAttachmentBytes(1024 * 1024 * 1.4)).toBe('1.4 MB');
    expect(formatAttachmentBytes(420)).toBe('420 B');
  });

  it('maps browser handoff attribution and never exposes raw internal English rule codes', () => {
    const attr = extractBrowserHandoffAttribution({
      category: 'payment',
      reason_label: 'RULE_PAYMENT_INTERCEPT_V2',
      trigger_action: 'click',
      initiated_by_bot_name: '@coder',
      domain: 'billing.stripe.com',
    });
    expect(attr.initiated_by_bot_name).toBe('coder');
    expect(
      resolveHandoffReasonLabel(
        {
          browser_tab_id: 'btab_1',
          reason: 'payment',
          origin: 'https://billing.stripe.com',
          ...attr,
        },
        'zh',
      ),
    ).toBe('命中支付确认规则');

    expect(
      isDownloadHandoffEvent({
        browser_tab_id: 'btab_1',
        reason: 'permission',
        origin: 'https://github.com',
        category: 'download',
        filename: 'report-2026.csv',
        size_bytes: 1_468_006,
      }),
    ).toBe(true);
    expect(formatDownloadBytes(1_468_006)).toBe('1.4 MB');
  });

  it('localizes historical English and canonical Chinese system lifecycle events cleanly across zh and en locales', () => {
    expect(
      localizeSystemCommentBody('Reopened work item to In progress', 'zh'),
    ).toBe('已重新开启为进行中');
    expect(
      localizeSystemCommentBody(
        'Answered question; moved back to In progress',
        'zh',
      ),
    ).toBe('已回答提问，恢复为进行中');
    expect(
      localizeSystemCommentBody(
        'Dismissed question; moved back to In progress',
        'zh',
      ),
    ).toBe('已忽略提问，恢复为进行中');
    expect(
      localizeSystemCommentBody('Ask cancelled (cancelled_by_bot).', 'zh'),
    ).toBe('提问已取消');
    expect(
      localizeSystemCommentBody('Ask cancelled (no longer needed).', 'zh'),
    ).toBe('提问已取消：no longer needed');
    expect(
      localizeSystemCommentBody(
        'Force-closed work item (gate override): emergency bypass',
        'zh',
      ),
    ).toBe('状态变更为 已完成（强制覆盖门禁）：emergency bypass');

    expect(localizeSystemCommentBody('状态由 已规划 变更为 进行中', 'en')).toBe(
      'Status changed from Planned to In progress',
    );
    expect(
      localizeSystemCommentBody('负责人由 Lead 变更为 Developer', 'en'),
    ).toBe('Owner changed from Lead to Developer');
    expect(localizeSystemCommentBody('已共享给 Reviewer（只读）', 'en')).toBe(
      'Shared with Reviewer (read)',
    );
    expect(
      localizeSystemCommentBody(
        'PR 监听触发（LunaY77/ello#369）：CI 检查已通过',
        'en',
      ),
    ).toBe('PR watch triggered (LunaY77/ello#369): CI checks passed');

    expect(classifySystemEventTone('状态变更为 已完成')).toBe('positive');
    expect(classifySystemEventTone('子任务失败（Dev）：构建验证')).toBe(
      'danger',
    );
    expect(classifySystemEventTone('状态变更为 等待中：等待评审')).toBe(
      'warning',
    );
    expect(classifySystemEventTone('开始监听 PR LunaY77/ello#369')).toBe(
      'accent',
    );
    expect(classifySystemEventTone('负责人由 Alpha 变更为 Beta')).toBe(
      'neutral',
    );
  });

  it('folds consecutive >4 pure system events into system-event-run while always keeping the latest 2 directly visible', () => {
    const mkSys = (id: string, body: string): WorkItemComment => ({
      id,
      item_id: 'witem_sys',
      author_kind: 'system',
      kind: 'status_change',
      body,
      created_at: `2026-12-21T00:0${id.slice(-1)}:00.000Z`,
    });
    const mkUser = (id: string): WorkItemComment => ({
      id,
      item_id: 'witem_sys',
      author_kind: 'user',
      kind: 'comment',
      body: `user ${id}`,
      created_at: '2026-12-21T00:10:00.000Z',
    });

    // Exactly 4 consecutive system events -> NOT folded.
    const four = groupActivityComments(
      [
        mkSys('s1', '状态由 已规划 变更为 进行中'),
        mkSys('s2', '负责人由 Alpha 变更为 Beta'),
        mkSys('s3', '已共享给 Gamma（只读）'),
        mkSys('s4', '已关联 PR：LunaY77/ello#369'),
      ],
      new Set(),
    );
    expect(four).toHaveLength(4);
    expect(four.every((e) => e.kind === 'comment')).toBe(true);

    // 6 consecutive system events -> 1 collapsed group of 4 + 2 directly visible tail items.
    const six = groupActivityComments(
      [
        mkSys('s1', '状态由 已规划 变更为 进行中'),
        mkSys('s2', '负责人由 Alpha 变更为 Beta'),
        mkSys('s3', '已共享给 Gamma（只读）'),
        mkSys('s4', '已关联 PR：LunaY77/ello#369'),
        mkSys('s5', '开始监听 PR LunaY77/ello#369'),
        mkSys('s6', 'PR 监听触发（LunaY77/ello#369）：CI 检查已通过'),
      ],
      new Set(),
    );
    expect(six).toHaveLength(3);
    expect(six[0]?.kind).toBe('system-event-run');
    if (six[0]?.kind === 'system-event-run') {
      expect(six[0].items.map((c) => c.id)).toEqual(['s1', 's2', 's3', 's4']);
    }
    expect(six[1]?.kind === 'comment' && six[1].comment.id).toBe('s5');
    expect(six[2]?.kind === 'comment' && six[2].comment.id).toBe('s6');

    // Interleaved user comment breaks runs so two runs of 3 stay unfolded.
    const interleaved = groupActivityComments(
      [
        mkSys('s1', 'e1'),
        mkSys('s2', 'e2'),
        mkSys('s3', 'e3'),
        mkUser('u1'),
        mkSys('s4', 'e4'),
        mkSys('s5', 'e5'),
        mkSys('s6', 'e6'),
      ],
      new Set(),
    );
    expect(interleaved).toHaveLength(7);
    expect(interleaved.every((e) => e.kind === 'comment')).toBe(true);
  });
});
