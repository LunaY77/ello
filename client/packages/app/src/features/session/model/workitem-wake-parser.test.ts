import { describe, expect, it } from 'vitest';

import { buildSteps } from './steps';
import { parseWorkItemWakeNotice } from './workitem-wake-parser';

import type { RecordLine } from '@/lib/api';

describe('parseWorkItemWakeNotice', () => {
  it('parses single-select work_item_ask_answered wake payload', () => {
    const raw = [
      '[work_item_ask_answered] item=witem_378 (WI-378) status=in_progress title="发布确认" comment_id=wicmt_1',
      'Question: 确认使用 SQLite WAL 吗？',
      'Selected option: 确认采用',
      'User reply: 顺便打开 busy_timeout',
    ].join('\n');

    const parsed = parseWorkItemWakeNotice(raw, 'work_item_ask_answered');
    expect(parsed).toEqual({
      variant: 'ask_answered',
      workItemId: 'witem_378',
      workItemTitle: '发布确认',
      commentId: 'wicmt_1',
      question: '确认使用 SQLite WAL 吗？',
      answerSummary: '确认采用 · 顺便打开 busy_timeout',
      commentBody: null,
      attachments: [],
    });
  });

  it('parses multi-select Selected options and fallback header without dedicated source_kind', () => {
    const raw = [
      '[work_item_ask_answered] item=witem_multi (WI-mult) status=in_progress title="平台选择" comment_id=wicmt_2',
      'Question: 请勾选首批支持的平台',
      'Selected options: macOS, Linux',
    ].join('\n');

    const parsed = parseWorkItemWakeNotice(raw, 'work_item_comment');
    expect(parsed?.variant).toBe('ask_answered');
    expect(parsed?.workItemId).toBe('witem_multi');
    expect(parsed?.question).toBe('请勾选首批支持的平台');
    expect(parsed?.answerSummary).toBe('macOS, Linux');
  });

  it('parses work_item_comment stripping protocol header and CLI download instructions', () => {
    const raw = [
      '[work_item_comment] item=witem_cmt (WI-cmt) status=in_progress title="界面验收" comment_id=wicmt_3',
      'User comment on work item WI-cmt ("界面验收"):',
      '暗色模式下再检查一下卡片对比度。',
      'Attachments on work item witem_cmt (WI-cmt):',
      '- dark-mode.png (uri: /v1/items/witem_cmt/attachments/dark-mode.png)',
      'Download/inspect via:',
      '- ello items attachment get witem_cmt dark-mode.png --out dark-mode.png --json',
    ].join('\n');

    const parsed = parseWorkItemWakeNotice(raw, 'work_item_comment');
    expect(parsed).toEqual({
      variant: 'comment',
      workItemId: 'witem_cmt',
      workItemTitle: '界面验收',
      commentId: 'wicmt_3',
      question: null,
      answerSummary: null,
      commentBody: '暗色模式下再检查一下卡片对比度。',
      attachments: ['dark-mode.png'],
    });
  });

  it('ignores normal user messages', () => {
    expect(parseWorkItemWakeNotice('请帮我修复 CI 超时问题', 'app')).toBeNull();
  });

  it('never swallows normal app/connector messages that start with [work_item_*] text', () => {
    expect(
      parseWorkItemWakeNotice(
        '[work_item_ask_answered] 这个单行回执颜色太淡了',
        'app',
      ),
    ).toBeNull();
    expect(
      parseWorkItemWakeNotice(
        '[work_item_ask_answered] item=witem_1 status=in_progress comment_id=c1\nQuestion: fake',
        'app',
      ),
    ).toBeNull();
    expect(
      parseWorkItemWakeNotice('[work_item_comment] 测试文案', 'connector'),
    ).toBeNull();
  });

  it('requires structured protocol metadata when sourceKind is omitted and unescapes titles in one pass', () => {
    expect(
      parseWorkItemWakeNotice('[work_item_ask_answered] 无协议元字段', null),
    ).toBeNull();

    const raw = [
      '[work_item_ask_answered] item=witem_esc (WI-esc) status=in_progress title="Escaped \\"quote\\" and \\\\path\\\\\\t\\nend" comment_id=wicmt_esc',
      'Question: 确认转义吗？',
      'Selected option: 确认',
    ].join('\n');
    const parsed = parseWorkItemWakeNotice(raw, undefined);
    expect(parsed?.variant).toBe('ask_answered');
    expect(parsed?.workItemId).toBe('witem_esc');
    expect(parsed?.workItemTitle).toBe('Escaped "quote" and \\path\\\t\nend');
  });
});

describe('buildSteps maps work_item wake user messages into work_item.notice', () => {
  it('never turns work_item_ask_answered or work_item_comment into owner bubbles', () => {
    const records: RecordLine[] = [
      {
        seq: 1,
        kind: 'item',
        source_kind: 'work_item_ask_answered',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_ask_answered] item=witem_a (WI-a) status=in_progress title="A" comment_id=c1\nQuestion: 选哪几个模块？\nSelected options: 后端, 前端',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:00Z',
            input_id: 'wiask:c1',
            run_id: 'run_coalesced',
          },
        },
      },
      {
        seq: 2,
        kind: 'item',
        source_kind: 'work_item_comment',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [
              {
                type: 'input_text',
                text: '[work_item_comment] item=witem_a (WI-a) status=in_progress title="A" comment_id=c2\nUser comment on work item WI-a ("A"):\n请优先保障零回归',
              },
            ],
          },
          meta: {
            at: '2026-12-21T08:00:01Z',
            input_id: 'wicmt:c2',
            run_id: 'run_coalesced',
          },
        },
      },
    ];

    const { steps } = buildSteps(records);
    expect(steps).toHaveLength(2);
    expect(steps[0]?.kind).toBe('work_item.notice');
    expect(steps[1]?.kind).toBe('work_item.notice');
    if (steps[0]?.kind === 'work_item.notice') {
      expect(steps[0].variant).toBe('ask_answered');
      expect(steps[0].question).toBe('选哪几个模块？');
      expect(steps[0].answerSummary).toBe('后端, 前端');
      expect(steps[0].workItemId).toBe('witem_a');
    }
    if (steps[1]?.kind === 'work_item.notice') {
      expect(steps[1].variant).toBe('comment');
      expect(steps[1].commentBody).toBe('请优先保障零回归');
      expect(steps[1].workItemId).toBe('witem_a');
    }
  });
});
