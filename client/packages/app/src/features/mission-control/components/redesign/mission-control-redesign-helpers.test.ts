import { describe, expect, it } from 'vitest';

import {
  buildMissionControlSections,
  filterWorkItemTreeByBots,
} from '../../model/work-item-helpers';

import {
  buildMissionControlDeckQueue,
  collectScopedDeckItems,
  collectSearchMatchedItems,
  computeBotLiveStats,
  filterBotsForMissionControl,
  findMostUrgentNeedsYouTarget,
  getMissionControlDeckDisplayProgress,
  getOwnChildren,
  matchesWorkItemSearchQuery,
  resolveDeckItemForWorkItem,
  resolveRestoreRowKey,
  toDeckItemStatus,
} from './mission-control-redesign-helpers';
import type {
  MissionControlRedesignBot,
  MissionControlRedesignItem,
} from './mission-control-redesign-types';

import type { DeckItem } from '@/features/approvals';
import type { WorkItemProgressSummary, WorkItemStatus } from '@/lib/api';

const EMPTY_PROGRESS: WorkItemProgressSummary = {
  total: 0,
  done: 0,
  cancelled: 0,
  needs_you: 0,
  in_progress: 0,
  waiting: 0,
};

function makeItem(
  overrides: Partial<MissionControlRedesignItem> & {
    id: string;
    title: string;
    status: WorkItemStatus;
    owner_bot_id: string;
    owner_bot_name: string;
  },
): MissionControlRedesignItem {
  return {
    blocked_by_item_ids: [],
    created_at: '2026-12-23T08:00:00.000Z',
    depth: overrides.parent_item_id ? 1 : 0,
    description: '',
    done_means: '',
    pending_inbox_count: overrides.status === 'needs_you' ? 1 : 0,
    pending_inbox_ids:
      overrides.status === 'needs_you' ? [`inbox-${overrides.id}`] : [],
    priority: 'p1',
    progress: EMPTY_PROGRESS,
    revision: 1,
    updated_at: '2026-12-23T09:00:00.000Z',
    ...overrides,
  };
}

const BOTS: readonly MissionControlRedesignBot[] = [
  {
    id: 'bot-lead',
    name: '@主控',
    avatar_ref: 'preset:lead',
    enabled: true,
    paused: false,
  },
  {
    id: 'bot-be',
    name: '后端',
    avatar_ref: 'preset:backend',
    enabled: true,
    paused: false,
  },
  {
    id: 'bot-fe',
    name: '前端',
    avatar_ref: 'preset:frontend',
    enabled: true,
    paused: false,
  },
  {
    id: 'bot-idle',
    name: '文档',
    avatar_ref: 'preset:studio',
    enabled: true,
    paused: false,
  },
  { id: 'bot-paused-active', name: '旧迁移', enabled: true, paused: true },
  { id: 'bot-paused-idle', name: '已停用', enabled: false, paused: true },
];

describe('mission-control-redesign-helpers (pure Node)', () => {
  it('locks Deck queue in visible order, deduplicates projected + child rows, and excludes command_approval', () => {
    const item104 = makeItem({
      id: 'wi-104',
      title: '12 月发布范围',
      status: 'needs_you',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '主控',
      waiting_since: '2026-12-23T09:00:00.000Z',
    });
    const item101 = makeItem({
      id: 'wi-101',
      title: '连接器 v2 重构',
      status: 'in_progress',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '主控',
      progress: { ...EMPTY_PROGRESS, total: 2, needs_you: 1, in_progress: 1 },
    });
    const child112 = makeItem({
      id: 'wi-112',
      title: 'OneBot 默认用哪种连接？',
      status: 'needs_you',
      parent_item_id: 'wi-101',
      parent_title: '连接器 v2 重构',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
      origin_bot_id: 'bot-lead',
      origin_bot_name: '主控',
      waiting_since: '2026-12-23T09:20:00.000Z',
    });
    const cmdApproval = makeItem({
      id: 'wi-cmd',
      kind: 'command_approval',
      title: 'rm -rf build/',
      status: 'needs_you',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
    });
    const item109 = makeItem({
      id: 'wi-109',
      title: '连接器空状态选哪一版？',
      status: 'needs_you',
      owner_bot_id: 'bot-fe',
      owner_bot_name: '前端',
      waiting_since: '2026-12-23T09:10:00.000Z',
    });

    const childrenByParent = { 'wi-101': [child112] };
    const { sections, visibleRows } = buildMissionControlSections({
      rootItems: [item104, cmdApproval, item109, item101],
      expandedParentIds: new Set(['wi-101']),
      childrenByParent,
      doneExpanded: false,
      doneRootItems: [],
      scope: 'active',
      isSearchMode: false,
      needsYouChildren: [child112],
    });

    // Confirm child112 appears both as projected (needs_you) and as child (under wi-101)
    expect(sections.map((s) => s.bucket)).toEqual([
      'needs_you',
      'in_progress',
      'waiting',
      'planned',
    ]);
    expect(visibleRows.filter((r) => r.item.id === 'wi-112')).toHaveLength(2);
    expect(
      visibleRows.find((r) => r.rowKey === 'projected:wi-112')?.parentTitle,
    ).toBe('连接器 v2 重构');

    const botsById = new Map(BOTS.map((b) => [b.id, b]));
    const deckMap = new Map<string, DeckItem>();
    for (const it of [item104, cmdApproval, item109, item101, child112]) {
      deckMap.set(
        it.id,
        resolveDeckItemForWorkItem(it, {
          botsById,
          childrenByParent,
          locale: 'zh-CN',
        }),
      );
    }

    // 1. Clicking needs_you locks visible needs_you order, deduplicates wi-112, excludes command_approval
    const queue = buildMissionControlDeckQueue(visibleRows, deckMap, 'wi-104');
    expect(queue.lockedOrder).toEqual(['wi-112', 'wi-104', 'wi-109']);
    expect(queue.currentItemId).toBe('wi-104');

    // 2. Clicking command_approval never opens Deck
    const blockedQueue = buildMissionControlDeckQueue(
      visibleRows,
      deckMap,
      'wi-cmd',
    );
    expect(blockedQueue.currentItemId).toBeNull();
    expect(blockedQueue.lockedOrder).toEqual([]);

    // 3. Clicking non-needs_you places it at index 0 followed by visible needs_you items
    const nonUrgentQueue = buildMissionControlDeckQueue(
      visibleRows,
      deckMap,
      'wi-101',
    );
    expect(nonUrgentQueue.lockedOrder).toEqual([
      'wi-101',
      'wi-112',
      'wi-104',
      'wi-109',
    ]);
    expect(nonUrgentQueue.currentItemId).toBe('wi-101');

    // 4. Reviewing a non-needs_you item alone hides queue counter and yields 0 remaining
    const soloQueue = buildMissionControlDeckQueue(
      visibleRows.filter((r) => r.item.id === 'wi-101'),
      deckMap,
      'wi-101',
    );
    const soloProgress = getMissionControlDeckDisplayProgress(
      soloQueue,
      [...deckMap.values()].filter((d) => d.id === 'wi-101'),
    );
    expect(soloProgress.queueIndex).toBeUndefined();
    expect(soloProgress.queueTotal).toBeUndefined();
    expect(soloProgress.remainingNeedsYouCount).toBe(0);
    expect(soloProgress.nextItemPreview).toBeNull();
  });

  it('filters bots preserving paused bots with active items or selection and excludes idle bots from active strip', () => {
    const items: MissionControlRedesignItem[] = [
      makeItem({
        id: 'wi-1',
        title: 'Task A',
        status: 'needs_you',
        owner_bot_id: 'bot-paused-active',
        owner_bot_name: '旧迁移',
      }),
      makeItem({
        id: 'wi-2',
        title: 'Task B',
        status: 'in_progress',
        owner_bot_id: 'bot-be',
        owner_bot_name: '后端',
      }),
      makeItem({
        id: 'wi-3',
        title: 'Task C',
        status: 'done',
        owner_bot_id: 'bot-paused-idle',
        owner_bot_name: '已停用',
      }),
    ];

    const visibleDefault = filterBotsForMissionControl(
      BOTS,
      items,
      new Set<string>(),
    );
    expect(visibleDefault.map((b) => b.id)).toContain('bot-paused-active');
    expect(visibleDefault.map((b) => b.id)).not.toContain('bot-paused-idle');

    // Explicitly selected paused idle bot is still kept
    const visibleWithSelected = filterBotsForMissionControl(
      BOTS,
      items,
      new Set(['bot-paused-idle']),
    );
    expect(visibleWithSelected.map((b) => b.id)).toContain('bot-paused-idle');

    const { activeBots, otherBots } = computeBotLiveStats(
      visibleDefault,
      items,
    );
    expect(activeBots.map((s) => s.bot.id)).toEqual([
      'bot-paused-active',
      'bot-be',
    ]);
    // Pure names strip leading '@'
    expect(otherBots.find((s) => s.bot.id === 'bot-lead')?.pureName).toBe(
      '主控',
    );
    // Idle bot never appears in activeBots
    expect(activeBots.some((s) => s.bot.id === 'bot-idle')).toBe(false);
  });

  it('supports multi-token search across title, #id, pure bot name, and PR number with dedup', () => {
    const root = makeItem({
      id: 'wi-101',
      title: '连接器 v2 重构',
      status: 'in_progress',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '@主控',
    });
    const child = makeItem({
      id: 'wi-112',
      title: 'OneBot 默认用哪种连接？',
      status: 'needs_you',
      parent_item_id: 'wi-101',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
      github_pr_snapshot: {
        ci_status: 'passed',
        ci_summary: 'Checks passed',
        host: 'github.com',
        kind: 'pr',
        mergeable: 'mergeable',
        number: 402,
        owner: 'LunaY77',
        repo: 'ello',
        state: 'open',
        synced_at: '2026-12-23T09:00:00.000Z',
        title: 'OneBot adapter',
        unresolved_threads: 0,
        url: 'https://github.com/LunaY77/ello/pull/402',
      },
    });
    const done = makeItem({
      id: 'wi-099',
      title: '历史归档任务',
      status: 'done',
      owner_bot_id: 'bot-fe',
      owner_bot_name: '前端',
    });

    expect(matchesWorkItemSearchQuery(root, '主控 连接器')).toBe(true);
    expect(matchesWorkItemSearchQuery(child, '#402 后端')).toBe(true);
    expect(matchesWorkItemSearchQuery(child, 'nonexistent')).toBe(false);

    // Child appears in both childrenByParent and needsYouChildren -> deduplicated
    const matched = collectSearchMatchedItems(
      [root],
      { 'wi-101': [child] },
      [done],
      [child],
      'OneBot',
    );
    expect(matched.map((m) => m.id)).toEqual(['wi-112']);
  });

  it('finds longest-waiting openable needs_you target for Cmd+Shift+U and skips command_approval', () => {
    const cmdApproval = makeItem({
      id: 'wi-cmd',
      kind: 'command_approval',
      title: 'Approve shell command',
      status: 'needs_you',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
      waiting_since: '2026-12-23T06:00:00.000Z',
    });
    const newerRoot = makeItem({
      id: 'wi-109',
      title: 'Newer root',
      status: 'needs_you',
      owner_bot_id: 'bot-fe',
      owner_bot_name: '前端',
      waiting_since: '2026-12-23T09:30:00.000Z',
    });
    const oldestChild = makeItem({
      id: 'wi-112',
      title: 'Oldest child',
      status: 'needs_you',
      parent_item_id: 'wi-101',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
      waiting_since: '2026-12-23T08:15:00.000Z',
    });

    const target = findMostUrgentNeedsYouTarget(
      [cmdApproval, newerRoot, oldestChild],
      new Map(),
    );
    expect(target?.urgentItem.id).toBe('wi-112');
    expect(target?.rowKey).toBe('projected:wi-112');
    expect(target?.orderedActionableIds).toEqual(['wi-112', 'wi-109']);
  });

  it('restores exact row key after closing Deck across same row, bucket transition, or filtered removal', () => {
    const itemA = makeItem({
      id: 'wi-a',
      title: 'Item A',
      status: 'in_progress',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '主控',
    });
    const itemB = makeItem({
      id: 'wi-b',
      title: 'Item B',
      status: 'needs_you',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
    });
    const childB = makeItem({
      id: 'wi-b',
      title: 'Item B',
      status: 'needs_you',
      parent_item_id: 'wi-a',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
    });

    const { visibleRows } = buildMissionControlSections({
      rootItems: [itemA],
      expandedParentIds: new Set(['wi-a']),
      childrenByParent: { 'wi-a': [childB] },
      doneExpanded: false,
      doneRootItems: [],
      scope: 'active',
      isSearchMode: false,
      needsYouChildren: [childB],
    });

    // 1. Clicking child row and closing immediately keeps exact child rowKey
    expect(
      resolveRestoreRowKey(visibleRows, 'wi-b', 'child:wi-a:wi-b', 2),
    ).toBe('child:wi-a:wi-b');

    // 2. Advancing to wi-b from wi-a resolves to wi-b's top visible row
    expect(resolveRestoreRowKey(visibleRows, 'wi-b', 'item:wi-a', 1)).toBe(
      'projected:wi-b',
    );

    // 3. When wi-b is answered and removed from visibleRows, falls back to clamped neighbor index
    const afterFiltered = visibleRows.filter((r) => r.item.id !== itemB.id);
    expect(
      resolveRestoreRowKey(afterFiltered, 'wi-b', 'projected:wi-b', 5),
    ).toBe('item:wi-a');
  });

  it('maps planned status cleanly for Deck and preserves multi-select union tree filtering', () => {
    const planned = makeItem({
      id: 'wi-plan',
      title: 'Planned task',
      status: 'planned',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '@主控',
    });
    const child = makeItem({
      id: 'wi-sub',
      title: 'Delegated subtask',
      status: 'in_progress',
      parent_item_id: 'wi-plan',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
    });

    expect(toDeckItemStatus(planned)).toBe('waiting');
    const resolved = resolveDeckItemForWorkItem(planned, {
      botsById: new Map(BOTS.map((b) => [b.id, b])),
      childrenByParent: { 'wi-plan': [child] },
      locale: 'en',
    });
    expect(resolved.bot.name).toBe('主控');
    expect(resolved.status).toBe('waiting');
    expect(resolved.subtasks).toHaveLength(1);

    const { matchedRoots, autoExpandParentIds } = filterWorkItemTreeByBots(
      [planned],
      { 'wi-plan': [child] },
      new Set(['bot-be']),
    );
    expect(matchedRoots.map((r) => r.id)).toEqual(['wi-plan']);
    expect(autoExpandParentIds.has('wi-plan')).toBe(true);
  });

  it('scopes Deck reconciliation strictly to filtered visible rows without leaking filtered-out bots', () => {
    const itemLead = makeItem({
      id: 'wi-lead',
      title: 'Lead decision',
      status: 'needs_you',
      owner_bot_id: 'bot-lead',
      owner_bot_name: '主控',
      waiting_since: '2026-12-23T08:00:00.000Z',
    });
    const itemBe = makeItem({
      id: 'wi-be',
      title: 'Backend decision',
      status: 'needs_you',
      owner_bot_id: 'bot-be',
      owner_bot_name: '后端',
      waiting_since: '2026-12-23T08:10:00.000Z',
    });
    const itemFe = makeItem({
      id: 'wi-fe',
      title: 'Frontend decision',
      status: 'needs_you',
      owner_bot_id: 'bot-fe',
      owner_bot_name: '前端',
      waiting_since: '2026-12-23T08:20:00.000Z',
    });

    const botsById = new Map(BOTS.map((b) => [b.id, b]));
    const deckMap = new Map<string, DeckItem>();
    for (const it of [itemLead, itemBe, itemFe]) {
      deckMap.set(
        it.id,
        resolveDeckItemForWorkItem(it, {
          botsById,
          childrenByParent: {},
          locale: 'en',
        }),
      );
    }

    // Filtered down to bot-fe only (visibleRows contains only wi-fe)
    const { visibleRows } = buildMissionControlSections({
      rootItems: [itemFe],
      expandedParentIds: new Set(),
      childrenByParent: {},
      doneExpanded: false,
      doneRootItems: [],
      scope: 'active',
      isSearchMode: false,
    });

    const queue = buildMissionControlDeckQueue(visibleRows, deckMap, 'wi-fe');
    expect(queue.lockedOrder).toEqual(['wi-fe']);

    const scopedItems = collectScopedDeckItems(visibleRows, deckMap, queue);
    expect(scopedItems.map((d) => d.id)).toEqual(['wi-fe']);

    const progress = getMissionControlDeckDisplayProgress(queue, scopedItems);
    expect(progress.queueIndex).toBe(1);
    expect(progress.queueTotal).toBe(1);
    expect(progress.remainingNeedsYouCount).toBe(0);
    expect(progress.nextItemPreview).toBeNull();
  });

  it('handles prototype-chain item IDs (constructor / hasOwnProperty / toString) without TypeError', () => {
    const botsById = new Map(BOTS.map((b) => [b.id, b]));
    const protoIds = ['constructor', 'hasOwnProperty', 'toString', 'valueOf'];

    for (const id of protoIds) {
      const item = makeItem({
        id,
        title: `Prototype key ${id}`,
        status: 'needs_you',
        owner_bot_id: 'bot-lead',
        owner_bot_name: '主控',
      });
      expect(getOwnChildren({}, id)).toEqual([]);
      const resolved = resolveDeckItemForWorkItem(item, {
        deckItemsById: {},
        botsById,
        childrenByParent: {},
        locale: 'en',
      });
      expect(resolved.id).toBe(id);
      expect(resolved.subtasks).toBeUndefined();
    }
  });
});
