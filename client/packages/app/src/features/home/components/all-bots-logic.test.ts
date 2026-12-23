import { describe, expect, it } from 'vitest';

import {
  countAttentionItemsByBot,
  deriveBotLaneStatus,
  findDuplicateAttentionItemIds,
  selectAttentionShortcuts,
  selectLanePreviewSessions,
  shouldEagerlyMountLane,
  sortFolderGroups,
  summarizeCollapsedFolder,
  UNGROUPED_FOLDER_ID,
  type AllBotsAttentionShortcut,
  type AllBotsFolderGroup,
  type AllBotsLaneModel,
} from './all-bots-types';

import type { SessionThumbnailItem } from '@/features/sessions';

const FIXED_NOW = Date.parse('2026-12-22T12:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(FIXED_NOW - minutes * 60_000).toISOString();

function makeSession(
  overrides: Partial<SessionThumbnailItem> & { readonly id: string },
): SessionThumbnailItem {
  return {
    title: overrides.id,
    kind: 'project',
    state: 'quiet',
    updatedAt: minutesAgo(10),
    ...overrides,
  };
}

describe('all-bots pure logic (Node)', () => {
  it('sorts attention shortcuts longest-waiting first, preserves multiple distinct items for the same bot, caps at 6, and strips @ prefixes', () => {
    const items: AllBotsAttentionShortcut[] = [
      {
        itemId: 'item-recent',
        title: '最近 3 分钟问题',
        botId: 'bot-lead',
        botName: '@主控',
        waitingSince: minutesAgo(3),
      },
      {
        itemId: 'item-oldest',
        title: '等待最久 55 分钟',
        botId: 'bot-lead',
        botName: '@主控',
        waitingSince: minutesAgo(55),
      },
      {
        itemId: 'item-mid-1',
        title: '等待 40 分钟',
        botId: 'bot-backend',
        botName: '后端',
        waitingSince: minutesAgo(40),
      },
      {
        itemId: 'item-mid-2',
        title: '等待 32 分钟',
        botId: 'bot-frontend',
        botName: '前端',
        waitingSince: minutesAgo(32),
      },
      {
        itemId: 'item-mid-3',
        title: '等待 25 分钟',
        botId: 'bot-designer',
        botName: '设计',
        waitingSince: minutesAgo(25),
      },
      {
        itemId: 'item-mid-4',
        title: '等待 18 分钟',
        botId: 'bot-ops',
        botName: '运维',
        waitingSince: minutesAgo(18),
      },
      {
        itemId: 'item-mid-5',
        title: '等待 12 分钟',
        botId: 'bot-acceptance',
        botName: '验收',
        waitingSince: minutesAgo(12),
      },
      {
        itemId: 'item-mid-6',
        title: '等待 6 分钟',
        botId: 'bot-researcher',
        botName: '调研',
        waitingSince: minutesAgo(6),
      },
    ];

    expect(findDuplicateAttentionItemIds(items)).toEqual([]);

    const selection = selectAttentionShortcuts(items);
    expect(selection.totalCount).toBe(8);
    expect(selection.visibleItems).toHaveLength(6);
    expect(selection.overflowCount).toBe(2);
    expect(selection.hasOverflow).toBe(true);

    // 等待最久排前
    expect(selection.visibleItems.map((entry) => entry.itemId)).toEqual([
      'item-oldest',
      'item-mid-1',
      'item-mid-2',
      'item-mid-3',
      'item-mid-4',
      'item-mid-5',
    ]);
    // 自动剥离前导 @
    expect(selection.visibleItems[0]?.botName).toBe('主控');

    // 同 Bot 两条不同 itemId 均保留（当都在前 6 时）
    const sameBotTwoItems = selectAttentionShortcuts([
      {
        itemId: 'lead-a',
        title: '决策 A',
        botId: 'bot-lead',
        botName: '@主控',
        waitingSince: minutesAgo(30),
      },
      {
        itemId: 'lead-b',
        title: '决策 B',
        botId: 'bot-lead',
        botName: '@主控',
        waitingSince: minutesAgo(10),
      },
    ]);
    expect(sameBotTwoItems.visibleItems.map((x) => x.itemId)).toEqual([
      'lead-a',
      'lead-b',
    ]);
    expect(
      countAttentionItemsByBot(sameBotTwoItems.visibleItems).get('bot-lead'),
    ).toBe(2);
  });

  it('detects and deduplicates accidental duplicate itemIds safely and honors server totalAttentionCount', () => {
    const withDup: AllBotsAttentionShortcut[] = [
      {
        itemId: 'dup-1',
        title: '第一次出现',
        botId: 'bot-a',
        botName: 'A',
        waitingSince: minutesAgo(20),
      },
      {
        itemId: 'dup-1',
        title: '重复项应被忽略',
        botId: 'bot-a',
        botName: 'A',
        waitingSince: minutesAgo(5),
      },
    ];

    expect(findDuplicateAttentionItemIds(withDup)).toEqual(['dup-1']);
    const res = selectAttentionShortcuts(withDup, 9);
    expect(res.visibleItems).toHaveLength(1);
    expect(res.visibleItems[0]?.title).toBe('第一次出现');
    expect(res.totalCount).toBe(9);
    expect(res.overflowCount).toBe(8);
  });

  it('selects up to 3 lane preview sessions by asking > unread > running > quiet and computes exact overflowCount', () => {
    const sessions: SessionThumbnailItem[] = [
      makeSession({ id: 'q-old', state: 'quiet', updatedAt: minutesAgo(60) }),
      makeSession({
        id: 'archived-asking',
        state: 'asking',
        archived: true,
        updatedAt: minutesAgo(1),
      }),
      makeSession({ id: 'run-1', state: 'running', updatedAt: minutesAgo(4) }),
      makeSession({
        id: 'unread-1',
        state: 'unread',
        updatedAt: minutesAgo(8),
      }),
      makeSession({ id: 'ask-1', state: 'asking', updatedAt: minutesAgo(15) }),
      makeSession({
        id: 'home-quiet',
        kind: 'home',
        state: 'quiet',
        updatedAt: minutesAgo(2),
      }),
    ];

    const preview = selectLanePreviewSessions(sessions);
    expect(preview.visibleSessions.map((s) => s.id)).toEqual([
      'ask-1',
      'unread-1',
      'run-1',
    ]);
    // 排除 1 个 archived 后共 5 条，展示 3 条，精确溢出 2 条
    expect(preview.totalSessionCount).toBe(5);
    expect(preview.overflowCount).toBe(2);

    // 若服务端返回更大 totalSessionCount（例如仅下发 2 条预览但总共有 10 条），精确计算 10 - 2 = 8
    const serverTotalPreview = selectLanePreviewSessions(
      sessions.slice(0, 2),
      10,
    );
    expect(serverTotalPreview.visibleSessions).toHaveLength(1);
    expect(serverTotalPreview.overflowCount).toBe(9);

    // 若传入异常较小 totalSessionCount，绝不出现负数
    const firstSession = sessions[0];
    expect(firstSession).toBeDefined();
    if (firstSession) {
      const clamped = selectLanePreviewSessions([firstSession], 0);
      expect(clamped.overflowCount).toBe(0);
    }
  });

  it('keeps all bots intact in their original folders (ungrouped first, ordered folders next) and drops empty groups by default while allowing opt-in preserveEmptyFolders', () => {
    const botLead: AllBotsLaneModel = {
      id: 'bot-lead',
      name: '主控',
      sessions: [makeSession({ id: 's-ask', state: 'asking' })],
    };
    const botBackend: AllBotsLaneModel = {
      id: 'bot-backend',
      name: '后端',
      sessions: [makeSession({ id: 's-ask-2', state: 'asking' })],
    };
    const botOps: AllBotsLaneModel = {
      id: 'bot-ops',
      name: '运维',
      sessions: [],
    };

    const groups: AllBotsFolderGroup[] = [
      { id: 'folder-ops', name: '运维', order: 2, bots: [botOps] },
      { id: 'folder-empty', name: '空目录', order: 0, bots: [] },
      { id: 'folder-rd', name: '产品研发', order: 1, bots: [botBackend] },
      {
        id: UNGROUPED_FOLDER_ID,
        name: '',
        isUngrouped: true,
        bots: [botLead],
      },
    ];

    const sorted = sortFolderGroups(groups);
    expect(sorted.map((g) => g.id)).toEqual([
      UNGROUPED_FOLDER_ID,
      'folder-rd',
      'folder-ops',
    ]);
    // 带 asking 的 Bot 完整留在原分组内，零抽离
    expect(sorted[0]?.bots.map((b) => b.id)).toEqual(['bot-lead']);
    expect(sorted[1]?.bots.map((b) => b.id)).toEqual(['bot-backend']);

    // 开启 preserveEmptyFolders 时保留空用户文件夹，未分组仍置顶
    const withEmpty = sortFolderGroups(groups, { preserveEmptyFolders: true });
    expect(withEmpty.map((g) => g.id)).toEqual([
      UNGROUPED_FOLDER_ID,
      'folder-empty',
      'folder-rd',
      'folder-ops',
    ]);

    // 折叠文件夹统计与状态推导
    const attentionMap = new Map([['bot-backend', 2]]);
    expect(deriveBotLaneStatus(botBackend, 2)).toBe('needs_you');
    expect(deriveBotLaneStatus({ ...botOps, paused: true }, 0)).toBe('none');

    const rdFolder = sorted[1];
    expect(rdFolder).toBeDefined();
    if (rdFolder) {
      const collapsed = summarizeCollapsedFolder(rdFolder, attentionMap);
      expect(collapsed.botCount).toBe(1);
      expect(collapsed.attentionCount).toBe(2);
      expect(collapsed.extraBotCount).toBe(0);
    }
  });

  it('enforces needs_you > failed > running > none priority and clamps non-finite/negative attention counts safely', () => {
    const failedBotWithNoAttention: AllBotsLaneModel = {
      id: 'bot-failed-clean',
      name: '后端',
      status: 'failed',
      sessions: [makeSession({ id: 's-quiet', state: 'quiet' })],
    };

    // 纯失败态且无待处理时返回 failed
    expect(deriveBotLaneStatus(failedBotWithNoAttention, 0)).toBe('failed');

    // 失败态 Bot 同时存在待处理项（来自快捷区、bot.attentionCount 或 asking 会话）时，严禁遮蔽 P0 needs_you
    expect(deriveBotLaneStatus(failedBotWithNoAttention, 1)).toBe('needs_you');
    expect(
      deriveBotLaneStatus(
        { ...failedBotWithNoAttention, attentionCount: 2 },
        0,
      ),
    ).toBe('needs_you');
    expect(
      deriveBotLaneStatus(
        {
          ...failedBotWithNoAttention,
          sessions: [makeSession({ id: 's-asking', state: 'asking' })],
        },
        0,
      ),
    ).toBe('needs_you');

    // NaN / Infinity / 负数 attentionCount 严格夹逼归 0，不污染状态推导与折叠态计数
    const malformedGroup: AllBotsFolderGroup = {
      id: 'folder-malformed',
      name: '异常数值防御',
      bots: [
        {
          id: 'bot-nan',
          name: 'BotNaN',
          attentionCount: Number.NaN,
          sessions: [],
        },
        {
          id: 'bot-neg',
          name: 'BotNeg',
          attentionCount: -7,
          sessions: [],
        },
        {
          id: 'bot-inf',
          name: 'BotInf',
          attentionCount: Number.POSITIVE_INFINITY,
          sessions: [makeSession({ id: 's-valid-ask', state: 'asking' })],
        },
      ],
    };

    const [botNan, botNeg, botInf] = malformedGroup.bots;
    expect(botNan).toBeDefined();
    expect(botNeg).toBeDefined();
    expect(botInf).toBeDefined();
    if (botNan && botNeg && botInf) {
      expect(deriveBotLaneStatus(botNan, Number.NaN)).toBe('none');
      expect(deriveBotLaneStatus(botNeg, -3)).toBe('none');
      expect(deriveBotLaneStatus(botInf, Number.POSITIVE_INFINITY)).toBe(
        'needs_you',
      );
    }

    const summary = summarizeCollapsedFolder(
      malformedGroup,
      new Map([
        ['bot-nan', Number.NaN],
        ['bot-neg', -4],
      ]),
    );
    expect(summary.attentionCount).toBe(1);
    expect(Number.isFinite(summary.attentionCount)).toBe(true);
  });

  it('evaluates eager lane mounting thresholds safely including disabled and non-finite bounds', () => {
    expect(shouldEagerlyMountLane(0)).toBe(true);
    expect(shouldEagerlyMountLane(5, { initialEagerCount: 6 })).toBe(true);
    expect(shouldEagerlyMountLane(6, { initialEagerCount: 6 })).toBe(false);
    expect(shouldEagerlyMountLane(19, { enabled: false })).toBe(true);
    // 非法或 <= 0 上限自动回退安全下界
    expect(shouldEagerlyMountLane(0, { initialEagerCount: 0 })).toBe(true);
    expect(shouldEagerlyMountLane(1, { initialEagerCount: 0 })).toBe(false);
    expect(shouldEagerlyMountLane(5, { initialEagerCount: Number.NaN })).toBe(
      true,
    );
    expect(shouldEagerlyMountLane(6, { initialEagerCount: Number.NaN })).toBe(
      false,
    );
  });
});
