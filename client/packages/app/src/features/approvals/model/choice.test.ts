import { describe, expect, it } from 'vitest';

import {
  extractChoiceContext,
  extractChoiceQuestionTitle,
  extractLinkedWorkItemId,
  extractResolvedChoiceDetail,
  formatChoiceAnswerLabel,
  formatSelectedChoiceSummary,
  isChoiceMultiSelect,
  isChoiceNoteAllowed,
  parseChoiceOptions,
  resolveChoiceSemanticState,
} from './choice';
import { approvalStatusText, uncertainText, viaText } from './status';
import { alreadyAnsweredText } from './use-answer';

import type { InboxItem } from '@/lib/api';

function makeChoiceApproval(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb_01TESTCHOICE',
    kind: 'choice',
    state: 'pending',
    bot_id: 'bot_1',
    session_id: 's_1',
    run_id: 'run_1',
    title: '接下来体验哪个功能？',
    summary: '',
    payload: {
      options: [
        { id: 'terminal', label: '内置终端', recommended: false },
        { id: 'browser', label: '受管浏览器', recommended: true },
        { id: 'mail', label: '跨 Bot 邮件协作', recommended: false },
      ],
    },
    resolution: null,
    created_at: '2026-12-19T00:00:00Z',
    resolved_at: null,
    expires_at: null,
    revision: 1,
    ...overrides,
  };
}

describe('choice inbox helpers', () => {
  it('extracts only real work_item IDs and never accepts missing or inb_* IDs', () => {
    expect(extractLinkedWorkItemId({})).toBeNull();
    expect(extractLinkedWorkItemId({ item_id: '' })).toBeNull();
    expect(extractLinkedWorkItemId({ item_id: '   ' })).toBeNull();
    expect(extractLinkedWorkItemId({ item_id: 'inb_01ABC' })).toBeNull();
    expect(extractLinkedWorkItemId({ item_id: 'inb-choice-1' })).toBeNull();
    expect(extractLinkedWorkItemId({ item_id: 'item-choice-42' })).toBe(
      'item-choice-42',
    );
    expect(extractLinkedWorkItemId({ item_id: ' wi_01XYZ ' })).toBe('wi_01XYZ');
    expect(extractLinkedWorkItemId({ work_item_id: ' witem_01AUTO ' })).toBe(
      'witem_01AUTO',
    );
  });

  it('parses structured and string choice options and feature flags', () => {
    expect(
      parseChoiceOptions({
        options: [
          { id: 'a', label: '方案 A', recommended: true },
          '方案 B',
          { id: 'a', label: '重复忽略' },
        ],
      }),
    ).toEqual([
      { id: 'a', label: '方案 A', description: null, recommended: true },
      { id: '方案 B', label: '方案 B', description: null, recommended: false },
    ]);

    expect(isChoiceMultiSelect({})).toBe(false);
    expect(isChoiceMultiSelect({ multi_select: true })).toBe(true);
    expect(isChoiceNoteAllowed({})).toBe(true);
    expect(isChoiceNoteAllowed({ allow_note: false })).toBe(false);
  });

  it('formats resolved choice labels from selected_option_ids and optional note', () => {
    const item = makeChoiceApproval({
      state: 'resolved',
      resolution: {
        kind: 'choice',
        decision: 'selected',
        selected_option_ids: ['browser'],
        note: '先演示截图',
      },
    });
    expect(formatChoiceAnswerLabel(item, 'resolved')).toBe(
      '受管浏览器 · 先演示截图',
    );

    const pending = makeChoiceApproval({ state: 'pending' });
    expect(formatChoiceAnswerLabel(pending, 'pending')).toBeNull();
    expect(extractResolvedChoiceDetail(item, 'resolved')).toEqual({
      answer: '受管浏览器',
      note: '先演示截图',
    });
    expect(extractResolvedChoiceDetail(pending, 'pending')).toBeNull();

    // Deduplicates identical note matching the selected option label (no "受管浏览器 · 受管浏览器")
    const dupNoteItem = makeChoiceApproval({
      state: 'resolved',
      resolution: {
        kind: 'choice',
        decision: 'selected',
        selected_option_ids: ['browser'],
        note: '受管浏览器',
      },
    });
    expect(extractResolvedChoiceDetail(dupNoteItem, 'resolved')).toEqual({
      answer: '受管浏览器',
      note: null,
    });
    expect(formatChoiceAnswerLabel(dupNoteItem, 'resolved')).toBe('受管浏览器');
  });

  it('extracts optional choice context only when non-empty and distinct from title', () => {
    const withContext = makeChoiceApproval({
      title: '是否放行发布？',
      summary: '全部 48 项冒烟测试通过',
      payload: { context: '构建产物已就绪' },
    });
    expect(extractChoiceContext(withContext, '是否放行发布？')).toBe(
      '构建产物已就绪',
    );

    const withSummaryOnly = makeChoiceApproval({
      title: '是否放行发布？',
      summary: '全部 48 项冒烟测试通过',
      payload: {},
    });
    expect(extractChoiceContext(withSummaryOnly, '是否放行发布？')).toBe(
      '全部 48 项冒烟测试通过',
    );

    const duplicateSummary = makeChoiceApproval({
      title: '是否放行发布？',
      summary: '是否放行发布？',
      payload: {},
    });
    expect(extractChoiceContext(duplicateSummary, '是否放行发布？')).toBeNull();

    const longQuestion =
      '当并行多端发布流水线同时完成 macOS ARM64 DMG、Windows NSIS 与 Storybook 930 态双主题回归后，是否立即放行正式版本并归档当前热环境与构建缓存目录？';
    const truncated = `${longQuestion.slice(0, 60)}...`;
    const truncatedItem = makeChoiceApproval({
      title: truncated,
      summary: truncated,
      payload: { question: longQuestion },
    });
    expect(extractChoiceQuestionTitle(truncatedItem)).toBe(longQuestion);
    expect(extractChoiceContext(truncatedItem, longQuestion)).toBeNull();
  });

  it('maps choice semantic states cleanly and never renders contradictory "已忽略" answers for superseded/voided items', () => {
    const pending = makeChoiceApproval({ state: 'pending' });
    expect(resolveChoiceSemanticState(pending, 'pending')).toBe('pending');

    const answered = makeChoiceApproval({
      state: 'resolved',
      resolution: {
        kind: 'choice',
        decision: 'selected',
        selected_option_ids: ['terminal'],
      },
    });
    expect(resolveChoiceSemanticState(answered, 'resolved')).toBe('answered');
    expect(formatChoiceAnswerLabel(answered, 'resolved')).toBe('内置终端');

    const superseded = makeChoiceApproval({
      state: 'ignored',
      outcome: 'dismissed',
      resolution: {
        kind: 'choice',
        decision: 'dismissed',
        reason: 'superseded_by_new_ask',
      },
    });
    expect(resolveChoiceSemanticState(superseded, 'ignored')).toBe(
      'superseded',
    );
    expect(extractResolvedChoiceDetail(superseded, 'ignored')).toBeNull();
    expect(formatChoiceAnswerLabel(superseded, 'ignored')).toBeNull();

    const cancelled = makeChoiceApproval({
      state: 'cancelled',
      outcome: 'dismissed',
      resolution: { outcome: 'dismissed', reason: 'cancelled_by_bot' },
    });
    expect(resolveChoiceSemanticState(cancelled, 'cancelled')).toBe('voided');
    expect(extractResolvedChoiceDetail(cancelled, 'cancelled')).toBeNull();
    expect(formatChoiceAnswerLabel(cancelled, 'cancelled')).toBeNull();

    const supersededState = makeChoiceApproval({
      state: 'superseded',
      outcome: 'dismissed',
    });
    expect(resolveChoiceSemanticState(supersededState, 'superseded')).toBe(
      'superseded',
    );

    const voided = makeChoiceApproval({
      state: 'expired',
      outcome: null,
      resolution: null,
    });
    expect(resolveChoiceSemanticState(voided, 'expired')).toBe('voided');
    expect(extractResolvedChoiceDetail(voided, 'expired')).toBeNull();
    expect(formatChoiceAnswerLabel(voided, 'expired')).toBeNull();
  });

  it('localizes multi-select separators, fallback choice status, and approval status helpers in en', () => {
    const cjk = /[\u4e00-\u9fff]/;
    const opts = [
      { id: 'a', label: 'Option A', recommended: false },
      { id: 'b', label: 'Option B', recommended: true },
    ];
    expect(formatSelectedChoiceSummary(['a', 'b'], opts, 'note', 'zh-CN')).toBe(
      'Option A、Option B · note',
    );
    expect(formatSelectedChoiceSummary(['a', 'b'], opts, 'note', 'en')).toBe(
      'Option A, Option B · note',
    );

    const bareResolved = makeChoiceApproval({
      state: 'resolved',
      resolution: {},
    });
    expect(formatChoiceAnswerLabel(bareResolved, 'resolved', 'en')).toBe(
      'Handled',
    );

    for (const status of [
      'pending',
      'resolved',
      'rejected',
      'ignored',
      'expired',
    ] as const) {
      expect(approvalStatusText(status, 'en')).not.toMatch(cjk);
    }
    expect(viaText({ decided_via: 'feishu' }, 'zh-CN')).toBe('在飞书批复');
    expect(viaText({ decided_via: 'feishu' }, 'en')).toBe('Decided via Feishu');
    expect(viaText({ decided_via: 'app' }, 'en')).toBe('Decided via App');
    expect(uncertainText('en')).not.toMatch(cjk);
    expect(alreadyAnsweredText('en')).toBe('Handled elsewhere');
  });
});
