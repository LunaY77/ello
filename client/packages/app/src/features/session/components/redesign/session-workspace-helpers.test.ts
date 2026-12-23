import { describe, expect, it } from 'vitest';

import {
  DEFAULT_SESSION_SPLIT_RATIO,
  appendUserMessageToTimeline,
  applyCommandApprovalDecision,
  applyDecisionSubmission,
  countNeedsYouTasks,
  countPendingDecisions,
  createQueuedComposerItem,
  formatPureBotName,
  hasPendingCommandApproval,
  isRawWorkItemProtocolText,
  isWorkbenchTabOpen,
  normalizeTimelineItems,
  openOrFocusWorkbenchTab,
  parseRawWorkItemProtocolText,
  toggleSplitWorkbenchLayout,
} from './session-workspace-helpers';
import type { SessionTimelineItem } from './session-workspace-types';

import type { SessionTaskEntry } from '@/features/approvals';
import {
  createSinglePaneLayout,
  isSingleSessionOnly,
} from '@/store/workbench-layout';

const MAIN_TAB = 'session:main';
const BTW_TAB = 'btw:migration';

describe('session-workspace-helpers (Node pure logic)', () => {
  it('strips leading @ prefixes from Bot display names', () => {
    expect(formatPureBotName('@主控')).toBe('主控');
    expect(formatPureBotName('@@ReleaseLead ')).toBe('ReleaseLead');
    expect(formatPureBotName('后端')).toBe('后端');
  });

  it('normalizes raw [work_item_ask_answered] protocol strings into borderless receipts instead of user bubbles', () => {
    const raw =
      '[work_item_ask_answered item="wi-42" question="设置页改版放 12 月还是 1 月？" answer="挪到 1 月"]';
    expect(isRawWorkItemProtocolText(raw)).toBe(true);
    expect(parseRawWorkItemProtocolText(raw)).toEqual({
      tag: 'work_item_ask_answered',
      workItemId: 'wi-42',
      question: '设置页改版放 12 月还是 1 月？',
      answerSummary: '挪到 1 月',
    });

    const items: SessionTimelineItem[] = [
      { kind: 'user_message', id: 'u1', content: raw },
      { kind: 'user_message', id: 'u2', content: '请继续合并 PR' },
    ];

    const normalized = normalizeTimelineItems(items, 'zh-CN');
    expect(normalized[0]).toEqual({
      kind: 'work_item_answer_receipt',
      id: 'u1',
      workItemId: 'wi-42',
      question: '设置页改版放 12 月还是 1 月？',
      answerSummary: '挪到 1 月',
    });
    expect(normalized[1]).toEqual(items[1]);
  });

  it('converges Scheme A decision card on decide and immediately decrements linked SessionTasksBar needs_you count', () => {
    const items: SessionTimelineItem[] = [
      {
        kind: 'in_session_decision',
        id: 'dec-1',
        taskId: 't-1',
        question: { zh: '放 12 月还是 1 月？', en: 'Dec or Jan?' },
        state: 'pending',
        options: [
          {
            id: 'jan',
            label: { zh: '挪到 1 月', en: 'Move to Jan' },
            recommended: true,
          },
          { id: 'dec', label: { zh: '仍放 12 月', en: 'Keep in Dec' } },
        ],
      },
    ];
    const tasks: SessionTaskEntry[] = [
      { id: 't-1', title: '12 月发布范围', status: 'needs_you' },
      { id: 't-2', title: '连接器拆分', status: 'in_progress' },
    ];

    expect(countPendingDecisions(items)).toBe(1);
    expect(countNeedsYouTasks(tasks)).toBe(1);

    // Note-only mode keeps pending state and needs_you count intact
    const noteRes = applyDecisionSubmission({
      items,
      tasks,
      decisionId: 'dec-1',
      payload: {
        mode: 'note',
        selectedOptionIds: [],
        text: '先看下迁移冲突',
        attachments: [],
      },
      locale: 'zh-CN',
    });
    expect(countPendingDecisions(noteRes.items)).toBe(1);
    expect(countNeedsYouTasks(noteRes.tasks)).toBe(1);
    const noteItem = noteRes.items[0];
    expect(
      noteItem?.kind === 'in_session_decision' && noteItem.notes?.length,
    ).toBe(1);

    // Decide mode converges card to answered and moves linked task out of needs_you
    const decideRes = applyDecisionSubmission({
      items: noteRes.items,
      tasks: noteRes.tasks,
      decisionId: 'dec-1',
      payload: {
        mode: 'decide',
        selectedOptionIds: ['jan'],
        text: '',
        attachments: [],
      },
      locale: 'zh-CN',
    });
    expect(countPendingDecisions(decideRes.items)).toBe(0);
    expect(countNeedsYouTasks(decideRes.tasks)).toBe(0);
    expect(decideRes.resolvedAnswer).toBe('挪到 1 月');
    expect(decideRes.tasks[0]?.status).toBe('in_progress');
    const resolvedItem = decideRes.items[0];
    expect(
      resolvedItem?.kind === 'in_session_decision' && resolvedItem.state,
    ).toBe('answered');
  });

  it('tracks pending command approvals to gate decision 1-9 shortcuts and updates on resolution', () => {
    const items: SessionTimelineItem[] = [
      {
        kind: 'command_approval',
        id: 'c-1',
        approval: {
          id: 'app-1',
          command: 'git push --force-with-lease',
          cwd: '~/repo',
          status: 'pending',
        },
      },
    ];
    expect(hasPendingCommandApproval(items)).toBe(true);

    const resolved = applyCommandApprovalDecision(
      items,
      'app-1',
      'approved_once',
    );
    expect(hasPendingCommandApproval(resolved)).toBe(false);
  });

  it('appends user messages and queued items cleanly without empty entries', () => {
    const empty = appendUserMessageToTimeline([], '   ');
    expect(empty).toHaveLength(0);

    const appended = appendUserMessageToTimeline(
      [],
      '核对 00009 迁移脚本',
      ['layout-math.ts'],
      'u-custom',
    );
    expect(appended).toEqual([
      {
        kind: 'user_message',
        id: 'u-custom',
        content: '核对 00009 迁移脚本',
        chips: ['layout-math.ts'],
      },
    ]);

    const queued = createQueuedComposerItem({
      id: 'q-1',
      text: '下一轮顺便跑单测',
      deliveryMode: 'queue',
      createdAt: 1_700_000_000_000,
    });
    expect(queued.deliveryMode).toBe('queue');
    expect(queued.plainText).toBe('下一轮顺便跑单测');
    expect(queued.segments).toEqual([
      { type: 'text', text: '下一轮顺便跑单测' },
    ]);
  });

  it('toggles cleanly between single-pane and 57/43 split workbench layouts', () => {
    const single = createSinglePaneLayout(MAIN_TAB);
    expect(isSingleSessionOnly(single)).toBe(true);
    expect(isWorkbenchTabOpen(single, BTW_TAB)).toBe(false);

    const split = toggleSplitWorkbenchLayout({
      layout: single,
      mainSessionTabId: MAIN_TAB,
      defaultSideTabId: BTW_TAB,
      viewport: { width: 1200, height: 720 },
    });
    expect(split.type).toBe('split');
    if (split.type === 'split') {
      expect(split.ratio).toBe(DEFAULT_SESSION_SPLIT_RATIO);
    }
    expect(isWorkbenchTabOpen(split, BTW_TAB)).toBe(true);

    const backToSingle = toggleSplitWorkbenchLayout({
      layout: split,
      mainSessionTabId: MAIN_TAB,
      defaultSideTabId: BTW_TAB,
      viewport: { width: 1200, height: 720 },
    });
    expect(isSingleSessionOnly(backToSingle)).toBe(true);

    const reopened = openOrFocusWorkbenchTab({
      layout: backToSingle,
      mainSessionTabId: MAIN_TAB,
      targetTabId: BTW_TAB,
      viewport: { width: 1200, height: 720 },
    });
    expect(isWorkbenchTabOpen(reopened, BTW_TAB)).toBe(true);
  });
});
