import { describe, expect, it } from 'vitest';

import {
  buildBotChatTree,
  CHAT_TREE_MAX_DEPTH,
  computeChatRowGeometry,
  filterChatTree,
  formatAncestorChainTitle,
} from './bot-chats-tree';

import { SEED_BOT_IDS } from '@/testing/fake-seed';
import { sessionOf } from '@/testing/record-builder';

describe('BotChatsPanel.tree (pure geometry, recursive nesting, cycles, search)', () => {
  it('computes exact R5 geometry for depth 0..5 with uniform 16px chevron slot, 26/40/54/68px icon alignment, 14/28/42px guides, and 56px capped dashed guide', () => {
    const d0Leaf = computeChatRowGeometry(0, false);
    expect(d0Leaf).toEqual({
      depth: 0,
      visualDepth: 0,
      paddingLeft: 6,
      iconLeft: 26,
      solidGuideXs: [],
      isCappedDeep: false,
      cappedDashedGuideX: null,
    });

    const d0Parent = computeChatRowGeometry(0, true);
    expect(d0Parent.iconLeft).toBe(26);

    const d1Leaf = computeChatRowGeometry(1, false);
    expect(d1Leaf).toEqual({
      depth: 1,
      visualDepth: 1,
      paddingLeft: 20,
      iconLeft: 40,
      solidGuideXs: [14],
      isCappedDeep: false,
      cappedDashedGuideX: null,
    });
    // Zero inversion: depth=1 leaf icon is strictly +14px right of depth=0 parent icon
    expect(d1Leaf.iconLeft - d0Parent.iconLeft).toBe(14);

    const d2 = computeChatRowGeometry(2, true);
    expect(d2.paddingLeft).toBe(34);
    expect(d2.iconLeft).toBe(54);
    expect(d2.solidGuideXs).toEqual([14, 28]);
    expect(d2.cappedDashedGuideX).toBeNull();

    const d3 = computeChatRowGeometry(3, true);
    expect(d3.paddingLeft).toBe(48);
    expect(d3.iconLeft).toBe(68);
    expect(d3.solidGuideXs).toEqual([14, 28, 42]);
    expect(d3.isCappedDeep).toBe(false);
    expect(d3.cappedDashedGuideX).toBeNull();

    const d4Leaf = computeChatRowGeometry(4, false);
    expect(d4Leaf).toEqual({
      depth: 4,
      visualDepth: 3,
      paddingLeft: 48,
      iconLeft: 68,
      solidGuideXs: [14, 28, 42],
      isCappedDeep: true,
      cappedDashedGuideX: 56,
    });

    // When depth >= 4 node has children, its own chevron occupies 56px slot so dashed guide is omitted
    const d4Parent = computeChatRowGeometry(4, true);
    expect(d4Parent.paddingLeft).toBe(48);
    expect(d4Parent.iconLeft).toBe(68);
    expect(d4Parent.isCappedDeep).toBe(true);
    expect(d4Parent.cappedDashedGuideX).toBeNull();

    const d5Leaf = computeChatRowGeometry(5, false);
    expect(d5Leaf.paddingLeft).toBe(48);
    expect(d5Leaf.iconLeft).toBe(68);
    expect(d5Leaf.cappedDashedGuideX).toBe(56);
  });

  it('builds a 5-level recursive tree (depth 0 -> 1 -> 2 -> 3 -> 4) with full ancestor chains and recursive activity ranking', () => {
    const home = sessionOf({
      id: 'home-1',
      bot_id: SEED_BOT_IDS.devLead,
      session_kind: 'home',
      title: 'Home',
    });
    const r0 = sessionOf({
      id: 'r0',
      bot_id: SEED_BOT_IDS.devLead,
      title: '新对话',
      updated_at: '2026-12-19T08:00:00.000Z',
    });
    const r1 = sessionOf({
      id: 'r1',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r0',
      title: 'Swarm AGY Dogfood',
      updated_at: '2026-12-19T08:01:00.000Z',
    });
    const r2 = sessionOf({
      id: 'r2',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r1',
      title: '检索策略对比与排序实验',
      updated_at: '2026-12-19T08:02:00.000Z',
    });
    const r3 = sessionOf({
      id: 'r3',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r2',
      title: '回归用例集 A 差异排查',
      active_run: {
        id: 'a'.repeat(32),
        status: 'waiting_for_user',
        started_at: '2026-12-19T08:03:00.000Z',
      },
      updated_at: '2026-12-19T08:03:00.000Z',
    });
    const r4 = sessionOf({
      id: 'r4',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r3',
      title: '超长深层嵌套验证',
      updated_at: '2026-12-19T08:04:00.000Z',
    });
    const newerIdleRoot = sessionOf({
      id: 'r-idle-new',
      bot_id: SEED_BOT_IDS.devLead,
      title: '最新闲置根会话',
      updated_at: '2026-12-19T09:00:00.000Z',
    });

    const tree = buildBotChatTree(
      [home, newerIdleRoot, r0, r1, r2, r3, r4],
      home.id,
      '新对话',
    );

    // r0 floats above newerIdleRoot because its depth=3 descendant r3 has waiting_for_user
    expect(tree.map((n) => n.session.id)).toEqual(['r0', 'r-idle-new']);

    const n0 = tree[0];
    const n1 = n0?.children[0];
    const n2 = n1?.children[0];
    const n3 = n2?.children[0];
    const n4 = n3?.children[0];

    expect(n0?.depth).toBe(0);
    expect(n1?.depth).toBe(1);
    expect(n2?.depth).toBe(2);
    expect(n3?.depth).toBe(3);
    expect(n4?.depth).toBe(4);
    expect(n4?.parentTitle).toBe('回归用例集 A 差异排查');
    expect(formatAncestorChainTitle(n4?.ancestorTitles ?? [])).toBe(
      '新对话 › Swarm AGY Dogfood › 检索策略对比与排序实验 › 回归用例集 A 差异排查',
    );
  });

  it('safely breaks self-cycles, mutual cycles, and enforces CHAT_TREE_MAX_DEPTH circuit breaker', () => {
    const selfLoop = sessionOf({
      id: 'self',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'self',
      title: 'Self Loop',
      updated_at: '2026-12-19T10:00:00.000Z',
    });
    const cycleA = sessionOf({
      id: 'cyc-a',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'cyc-b',
      title: 'Cycle A',
      updated_at: '2026-12-19T09:00:00.000Z',
    });
    const cycleB = sessionOf({
      id: 'cyc-b',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'cyc-a',
      title: 'Cycle B',
      updated_at: '2026-12-19T08:00:00.000Z',
    });

    const cycleTree = buildBotChatTree(
      [selfLoop, cycleA, cycleB],
      null,
      '新对话',
    );
    expect(cycleTree.map((n) => n.session.id)).toContain('self');
    expect(cycleTree.map((n) => n.session.id)).toContain('cyc-a');
    const cycANode = cycleTree.find((n) => n.session.id === 'cyc-a');
    expect(cycANode?.children.map((c) => c.session.id)).toEqual(['cyc-b']);
    expect(cycANode?.children[0]?.children).toEqual([]);

    // Depth 25 linear chain terminates cleanly at CHAT_TREE_MAX_DEPTH (20)
    const chain = Array.from({ length: CHAT_TREE_MAX_DEPTH + 5 }, (_, idx) =>
      sessionOf({
        id: `n-${String(idx)}`,
        bot_id: SEED_BOT_IDS.devLead,
        parent_session_id: idx === 0 ? null : `n-${String(idx - 1)}`,
        title: `Level ${String(idx)}`,
      }),
    );
    const deepTree = buildBotChatTree(chain, null, '新对话');
    let cursor = deepTree[0];
    let maxSeen = 0;
    while (cursor) {
      maxSeen = cursor.depth;
      cursor = cursor.children[0];
    }
    expect(maxSeen).toBe(CHAT_TREE_MAX_DEPTH);
  });

  it('preserves full ancestor path when filterChatTree matches a deep descendant (depth >= 2)', () => {
    const r0 = sessionOf({
      id: 'r0',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Root',
    });
    const r1 = sessionOf({
      id: 'r1',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r0',
      title: 'Level 1',
    });
    const r2Match = sessionOf({
      id: 'r2-hit',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r1',
      title: 'Needle Deep Subtask',
    });
    const r2Miss = sessionOf({
      id: 'r2-miss',
      bot_id: SEED_BOT_IDS.devLead,
      parent_session_id: 'r1',
      title: 'Unrelated Sibling',
    });
    const otherRoot = sessionOf({
      id: 'other',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Other Root',
    });

    const tree = buildBotChatTree(
      [r0, r1, r2Match, r2Miss, otherRoot],
      null,
      '新对话',
    );
    const filtered = filterChatTree(tree, (s) =>
      s.title.toLowerCase().includes('needle'),
    );

    expect(filtered.map((n) => n.session.id)).toEqual(['r0']);
    expect(filtered[0]?.children.map((n) => n.session.id)).toEqual(['r1']);
    expect(filtered[0]?.children[0]?.children.map((n) => n.session.id)).toEqual(
      ['r2-hit'],
    );
  });
});
