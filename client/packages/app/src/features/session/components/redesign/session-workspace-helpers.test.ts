import { describe, expect, it } from 'vitest';

import {
  DEFAULT_SESSION_SPLIT_RATIO,
  appendUserMessageToTimeline,
  applyCommandApprovalDecision,
  applyDecisionSubmission,
  countNeedsYouTasks,
  countPendingDecisions,
  createQueuedComposerItem,
  createSafeRecord,
  formatComposerReverseDeliveryHint,
  formatPureBotName,
  getOwnRecordValue,
  hasPendingCommandApproval,
  isImeComposingKeyboardEvent,
  isRawWorkItemProtocolText,
  isWorkbenchTabOpen,
  normalizeTimelineItems,
  openOrFocusWorkbenchTab,
  parseRawWorkItemProtocolText,
  resolveComposerEnterDelivery,
  setOwnRecordValue,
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

  it('reuses real workitem-wake-parser for backend [work_item_ask_answered] and [work_item_comment] without swallowing normal app messages', () => {
    const rawBackendAsk = [
      '[work_item_ask_answered] item=witem_378 (WI-378) status=in_progress title="发布确认" comment_id=wicmt_1',
      'Question: 确认使用 SQLite WAL 吗？',
      'Selected option: 确认采用',
      'User reply: 顺便打开 busy_timeout',
    ].join('\n');

    expect(
      isRawWorkItemProtocolText(rawBackendAsk, 'work_item_ask_answered'),
    ).toBe(true);
    const parsedAsk = parseRawWorkItemProtocolText(
      rawBackendAsk,
      'work_item_ask_answered',
    );
    expect(parsedAsk).toEqual({
      variant: 'ask_answered',
      workItemId: 'witem_378',
      workItemTitle: '发布确认',
      commentId: 'wicmt_1',
      question: '确认使用 SQLite WAL 吗？',
      answerSummary: '确认采用 · 顺便打开 busy_timeout',
      commentBody: null,
      attachments: [],
    });

    const rawBackendComment = [
      '[work_item_comment] item=witem_cmt (WI-cmt) status=in_progress title="界面验收" comment_id=wicmt_3',
      'User comment on work item WI-cmt ("界面验收"):',
      '暗色模式下再检查一下卡片对比度。',
      'Attachments on work item witem_cmt (WI-cmt):',
      '- dark-mode.png (uri: /v1/items/witem_cmt/attachments/dark-mode.png)',
      'Download/inspect via:',
      '- ello items attachment get witem_cmt dark-mode.png --out dark-mode.png --json',
    ].join('\n');

    const items: SessionTimelineItem[] = [
      {
        kind: 'user_message',
        id: 'u-ask',
        sourceKind: 'work_item_ask_answered',
        content: rawBackendAsk,
      },
      {
        kind: 'user_message',
        id: 'u-cmt',
        sourceKind: 'work_item_comment',
        content: rawBackendComment,
      },
      // Normal user message explicitly typed in app must NEVER be swallowed even with protocol prefix
      {
        kind: 'user_message',
        id: 'u-app-raw',
        sourceKind: 'app',
        content:
          '[work_item_ask_answered] item=witem_fake status=in_progress comment_id=c1\nQuestion: user quote',
      },
      // Unstructured header without sourceKind must NOT be swallowed
      {
        kind: 'user_message',
        id: 'u-unstructured',
        content: '[work_item_ask_answered] 无结构化协议头',
      },
      // Missing question & title uses locale-aware fallback (zh-CN)
      {
        kind: 'user_message',
        id: 'u-fallback',
        sourceKind: 'work_item_ask_answered',
        content: '[work_item_ask_answered] item=witem_empty status=in_progress',
      },
    ];

    const normalizedZh = normalizeTimelineItems(items, 'zh-CN');
    expect(normalizedZh[0]).toEqual({
      kind: 'work_item_answer_receipt',
      id: 'u-ask',
      variant: 'ask_answered',
      workItemId: 'witem_378',
      question: '确认使用 SQLite WAL 吗？',
      answerSummary: '确认采用 · 顺便打开 busy_timeout',
      attachments: [],
    });
    expect(normalizedZh[1]).toEqual({
      kind: 'work_item_answer_receipt',
      id: 'u-cmt',
      variant: 'comment',
      workItemId: 'witem_cmt',
      question: '暗色模式下再检查一下卡片对比度。',
      answerSummary: 'dark-mode.png',
      attachments: ['dark-mode.png'],
    });
    expect(normalizedZh[2]).toEqual(items[2]);
    expect(normalizedZh[3]).toEqual(items[3]);
    expect(normalizedZh[4]).toEqual({
      kind: 'work_item_answer_receipt',
      id: 'u-fallback',
      variant: 'ask_answered',
      workItemId: 'witem_empty',
      question: '工作项提问',
      answerSummary: null,
      attachments: [],
    });

    const fallbackItem = items[4];
    expect(fallbackItem).toBeDefined();
    const normalizedEn = normalizeTimelineItems(
      fallbackItem ? [fallbackItem] : [],
      'en',
    );
    expect(normalizedEn[0]).toEqual({
      kind: 'work_item_answer_receipt',
      id: 'u-fallback',
      variant: 'ask_answered',
      workItemId: 'witem_empty',
      question: 'Work item question',
      answerSummary: null,
      attachments: [],
    });
  });

  it('guards tab and tabContents records against Object.prototype key collisions', () => {
    const empty = createSafeRecord<{ label: string }>();
    expect(getOwnRecordValue(empty, 'toString')).toBeUndefined();
    expect(getOwnRecordValue(empty, 'constructor')).toBeUndefined();
    expect(getOwnRecordValue(empty, 'valueOf')).toBeUndefined();
    expect(getOwnRecordValue(empty, '__proto__')).toBeUndefined();

    const withProtoKeys = setOwnRecordValue(
      setOwnRecordValue(empty, 'toString', { label: 'Tab toString' }),
      'constructor',
      { label: 'Tab constructor' },
    );
    expect(getOwnRecordValue(withProtoKeys, 'toString')).toEqual({
      label: 'Tab toString',
    });
    expect(getOwnRecordValue(withProtoKeys, 'constructor')).toEqual({
      label: 'Tab constructor',
    });

    const withDunderProto = setOwnRecordValue(withProtoKeys, '__proto__', {
      label: 'Tab proto',
    });
    expect(getOwnRecordValue(withDunderProto, '__proto__')).toEqual({
      label: 'Tab proto',
    });
    expect(Object.getPrototypeOf(withDunderProto)).toBeNull();
  });

  it('guards non-pending decisions and only downgrades a taskId when all pending decisions on that task are answered', () => {
    const items: SessionTimelineItem[] = [
      {
        kind: 'in_session_decision',
        id: 'dec-1',
        taskId: 't-shared',
        question: { zh: '问题 A？', en: 'Question A?' },
        state: 'pending',
        options: [
          {
            id: 'opt-a',
            label: { zh: '方案 A', en: 'Option A' },
            recommended: true,
          },
        ],
      },
      {
        kind: 'in_session_decision',
        id: 'dec-2',
        taskId: 't-shared',
        question: { zh: '问题 B？', en: 'Question B?' },
        state: 'pending',
        options: [{ id: 'opt-b', label: { zh: '方案 B', en: 'Option B' } }],
      },
      {
        kind: 'in_session_decision',
        id: 'dec-voided',
        taskId: 't-shared',
        question: { zh: '作废问题', en: 'Voided question' },
        state: 'voided',
        options: [],
      },
    ];
    const tasks: SessionTaskEntry[] = [
      { id: 't-shared', title: '12 月发布范围', status: 'needs_you' },
      { id: 't-other', title: '连接器拆分', status: 'in_progress' },
    ];

    // Non-pending decision must be ignored completely (cannot overwrite voided state)
    const ignored = applyDecisionSubmission({
      items,
      tasks,
      decisionId: 'dec-voided',
      payload: {
        mode: 'decide',
        selectedOptionIds: [],
        text: '试图覆写',
        attachments: [],
      },
      locale: 'zh-CN',
    });
    expect(ignored.resolvedAnswer).toBeNull();
    expect(
      ignored.items[2]?.kind === 'in_session_decision' &&
        ignored.items[2].state,
    ).toBe('voided');
    expect(countNeedsYouTasks(ignored.tasks)).toBe(1);

    // Note-only keeps pending count and needs_you intact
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
    expect(countPendingDecisions(noteRes.items)).toBe(2);
    expect(countNeedsYouTasks(noteRes.tasks)).toBe(1);

    // Answering dec-1 while dec-2 on the SAME taskId is still pending must keep t-shared as needs_you
    const afterFirst = applyDecisionSubmission({
      items: noteRes.items,
      tasks: noteRes.tasks,
      decisionId: 'dec-1',
      payload: {
        mode: 'decide',
        selectedOptionIds: ['opt-a'],
        text: '',
        attachments: [],
      },
      locale: 'zh-CN',
    });
    expect(countPendingDecisions(afterFirst.items)).toBe(1);
    expect(afterFirst.resolvedAnswer).toBe('方案 A');
    expect(afterFirst.tasks[0]?.status).toBe('needs_you');
    expect(countNeedsYouTasks(afterFirst.tasks)).toBe(1);

    // Answering dec-2 clears the last pending decision on t-shared -> task now downgrades to in_progress
    const afterSecond = applyDecisionSubmission({
      items: afterFirst.items,
      tasks: afterFirst.tasks,
      decisionId: 'dec-2',
      payload: {
        mode: 'decide',
        selectedOptionIds: ['opt-b'],
        text: '',
        attachments: [],
      },
      locale: 'zh-CN',
    });
    expect(countPendingDecisions(afterSecond.items)).toBe(0);
    expect(afterSecond.tasks[0]?.status).toBe('in_progress');
    expect(countNeedsYouTasks(afterSecond.tasks)).toBe(0);
  });

  it('detects IME composing events across standard isComposing, Process key, and WebKit keyCode 229', () => {
    expect(
      isImeComposingKeyboardEvent({ isComposing: true, key: 'Enter' }),
    ).toBe(true);
    expect(
      isImeComposingKeyboardEvent({
        isComposing: false,
        key: 'Process',
      }),
    ).toBe(true);
    expect(
      isImeComposingKeyboardEvent({
        key: 'Enter',
        keyCode: 229,
      } as unknown as KeyboardEvent),
    ).toBe(true);
    expect(
      isImeComposingKeyboardEvent({
        key: 'Enter',
        nativeEvent: { key: 'Enter', keyCode: 229 } as unknown as KeyboardEvent,
      }),
    ).toBe(true);
    expect(
      isImeComposingKeyboardEvent({ isComposing: false, key: 'Enter' }),
    ).toBe(false);
  });

  it('resolves enter / cmd-enter delivery modes and dynamic reverse footer hints accurately', () => {
    // cmd-enter + running + supportsLiveSteer: Cmd+Enter MUST submit in active followUpMode (not inverted!)
    expect(
      resolveComposerEnterDelivery({
        sendKeyMode: 'cmd-enter',
        running: true,
        supportsLiveSteer: true,
        followUpMode: 'steer',
        mac: true,
        metaKey: true,
        ctrlKey: false,
        altKey: false,
        shiftKey: false,
      }),
    ).toBe('steer');
    expect(
      resolveComposerEnterDelivery({
        sendKeyMode: 'cmd-enter',
        running: true,
        supportsLiveSteer: true,
        followUpMode: 'queue',
        mac: true,
        metaKey: true,
        ctrlKey: false,
        altKey: false,
        shiftKey: false,
      }),
    ).toBe('queue');

    // cmd-enter + running + Opt+Cmd+Enter inverts steer <-> queue
    expect(
      resolveComposerEnterDelivery({
        sendKeyMode: 'cmd-enter',
        running: true,
        supportsLiveSteer: true,
        followUpMode: 'steer',
        mac: true,
        metaKey: true,
        ctrlKey: false,
        altKey: true,
        shiftKey: false,
      }),
    ).toBe('queue');
    expect(
      resolveComposerEnterDelivery({
        sendKeyMode: 'cmd-enter',
        running: true,
        supportsLiveSteer: true,
        followUpMode: 'queue',
        mac: true,
        metaKey: true,
        ctrlKey: false,
        altKey: true,
        shiftKey: false,
      }),
    ).toBe('steer');

    // enter + running + Cmd+Enter inverts steer <-> queue
    expect(
      resolveComposerEnterDelivery({
        sendKeyMode: 'enter',
        running: true,
        supportsLiveSteer: true,
        followUpMode: 'queue',
        mac: true,
        metaKey: true,
        ctrlKey: false,
        altKey: false,
        shiftKey: false,
      }),
    ).toBe('steer');

    // Dynamic reverse hints reflect both sendKeyMode and current followUpMode
    expect(
      formatComposerReverseDeliveryHint({
        sendKeyMode: 'enter',
        followUpMode: 'steer',
        mac: true,
        locale: 'zh-CN',
      }),
    ).toBe('⌘↩ 排队');
    expect(
      formatComposerReverseDeliveryHint({
        sendKeyMode: 'enter',
        followUpMode: 'queue',
        mac: true,
        locale: 'zh-CN',
      }),
    ).toBe('⌘↩ 插队');
    expect(
      formatComposerReverseDeliveryHint({
        sendKeyMode: 'cmd-enter',
        followUpMode: 'queue',
        mac: true,
        locale: 'en',
      }),
    ).toBe('⌥⌘↩ Steer');
    expect(
      formatComposerReverseDeliveryHint({
        sendKeyMode: 'cmd-enter',
        followUpMode: 'steer',
        mac: false,
        locale: 'en',
      }),
    ).toBe('Alt+Ctrl+↩ Queue');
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

  it('appends user messages (marked sourceKind app) and queued items cleanly without empty entries', () => {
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
        sourceKind: 'app',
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
