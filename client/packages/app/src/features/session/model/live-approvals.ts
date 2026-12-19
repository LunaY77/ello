import type { Step } from './step-types';

import { approvalIdOf } from '@/features/approvals';
import type { InboxItem, InboxKind } from '@/lib/api';

/**
 * 需要在对话流中就地挂载决策卡片的实时 `/v1/inbox` 审批类型。
 * 忽略 `fail` / `memory_candidate` / `browser_handoff` 等非内联决策卡项，
 * 以及已被 `ToolRound` / `ProcessTrace` / `DelegationCard` 渲染过的审批。
 */
const LIVE_DECISION_INBOX_KINDS: ReadonlySet<InboxKind> = new Set<InboxKind>([
  'cmd',
  'browser_write',
  'computer_foreground',
  'choice',
]);

export interface ApprovalAnchorTurn {
  key: string;
  steps: readonly Step[];
}

export interface ApprovalPlacement {
  /** 按 `turn.key` 锚定、应紧随对应轮次之后渲染的审批/决策卡列表。 */
  afterTurn: Map<string, InboxItem[]>;
  /** 未命中任何既有轮次、按创建时序放于对话尾部的审批/决策卡列表。 */
  tail: InboxItem[];
}

/** 收集当前对话步骤中已由 `ToolRound` / `ProcessTrace` / `DelegationCard` 渲染过的审批 ID，防止重复挂载。 */
export function collectRenderedApprovalIds(
  steps: readonly Step[],
): Set<string> {
  const ids = new Set<string>();
  for (const step of steps) {
    if (step.kind === 'tools') {
      for (const call of step.calls) {
        const approvalId = approvalIdOf(call.metadata);
        if (approvalId) ids.add(approvalId);
      }
    } else if (step.kind === 'delegation') {
      for (const round of step.rounds) {
        if (round.approval?.id) ids.add(round.approval.id);
      }
    } else if (
      step.kind === 'delegation.more' ||
      step.kind === 'delegation.cancel'
    ) {
      if (step.approval?.id) ids.add(step.approval.id);
    }
  }
  return ids;
}

/**
 * 选出属于当前会话且尚未在消息流步骤中出现过的实时待审批项；
 * 对独立 `choice` 决策卡，额外保留历史已答复项（`historyItems`），确保用户在对话流原位作答后
 * 平滑收敛为安静单行 `✓ 已答复 · <问题> → <答案>` 而不凭空消失。
 */
export function selectUnrenderedSessionApprovals(
  pendingItems: readonly InboxItem[],
  sessionId: string,
  renderedIds: ReadonlySet<string>,
  historyItems: readonly InboxItem[] = [],
): InboxItem[] {
  if (!sessionId || (pendingItems.length === 0 && historyItems.length === 0)) {
    return [];
  }
  const seen = new Set<string>();
  const result: InboxItem[] = [];

  for (const item of pendingItems) {
    if (item.state !== 'pending') continue;
    if (item.session_id !== sessionId) continue;
    if (!LIVE_DECISION_INBOX_KINDS.has(item.kind)) continue;
    if (renderedIds.has(item.id) || seen.has(item.id)) continue;
    seen.add(item.id);
    result.push(item);
  }

  for (const item of historyItems) {
    if (item.kind !== 'choice' || item.state === 'pending') continue;
    if (item.session_id !== sessionId) continue;
    if (renderedIds.has(item.id) || seen.has(item.id)) continue;
    seen.add(item.id);
    result.push(item);
  }

  return result;
}

function parseTimestampMs(raw: string | null | undefined): number | null {
  if (!raw) return null;
  const parsed = Date.parse(raw);
  return Number.isFinite(parsed) ? parsed : null;
}

/**
 * 将未在步骤中出现过的会话审批/决策卡作为正式虚拟条目锚定回对话流：
 * 1. 按 `created_at` 升序稳定排序（保证多张卡片自然按创建时序排列）；
 * 2. 优先按 `approval.run_id` 精确匹配包含该运行的轮次，紧随该 `Turn` 之后渲染；
 * 3. 未命中 `run_id` 时按创建时间戳回落到对应的历史轮次（避免越过后续用户新消息掉到最底端）；
 * 4. 其余归入 `tail` 放于当前对话尾部。
 */
export function placeSessionApprovals(
  turns: readonly ApprovalAnchorTurn[],
  approvals: readonly InboxItem[],
): ApprovalPlacement {
  const afterTurn = new Map<string, InboxItem[]>();
  const tail: InboxItem[] = [];
  if (approvals.length === 0) {
    return { afterTurn, tail };
  }

  const ordered = approvals
    .map((item, idx) => ({
      item,
      idx,
      createdAtMs: parseTimestampMs(item.created_at),
    }))
    .sort((a, b) => {
      if (a.createdAtMs !== null && b.createdAtMs !== null) {
        if (a.createdAtMs !== b.createdAtMs) {
          return a.createdAtMs - b.createdAtMs;
        }
      }
      return a.idx - b.idx;
    });

  if (turns.length === 0) {
    return { afterTurn, tail: ordered.map((entry) => entry.item) };
  }

  const turnMeta = turns.map((turn) => {
    const runIds = new Set<string>();
    let minAtMs: number | null = null;
    for (const step of turn.steps) {
      if (step.kind === 'run.started' || step.kind === 'run.ended') {
        runIds.add(step.runId);
      } else if (
        (step.kind === 'reasoning' ||
          step.kind === 'tools' ||
          step.kind === 'text') &&
        step.runId
      ) {
        runIds.add(step.runId);
      }
      if ('at' in step && typeof step.at === 'string') {
        const ts = parseTimestampMs(step.at);
        if (ts !== null && (minAtMs === null || ts < minAtMs)) {
          minAtMs = ts;
        }
      }
    }
    return { key: turn.key, runIds, minAtMs };
  });

  const appendToTurn = (turnKey: string, item: InboxItem) => {
    const bucket = afterTurn.get(turnKey);
    if (bucket) bucket.push(item);
    else afterTurn.set(turnKey, [item]);
  };

  for (const { item, createdAtMs } of ordered) {
    // 1. 优先按 run_id 精确锚定
    if (item.run_id) {
      let matchedKey: string | null = null;
      for (let t = turnMeta.length - 1; t >= 0; t -= 1) {
        const meta = turnMeta[t];
        if (meta?.runIds.has(item.run_id)) {
          matchedKey = meta.key;
          break;
        }
      }
      if (matchedKey !== null) {
        appendToTurn(matchedKey, item);
        continue;
      }
    }

    // 2. 缺 run_id 时若后续已有更新轮次，按创建时间戳锚定在对应历史轮次之后
    if (createdAtMs !== null) {
      let anchorIdx = -1;
      for (let t = 0; t < turnMeta.length; t += 1) {
        const minAt = turnMeta[t]?.minAtMs;
        if (minAt !== null && minAt !== undefined && minAt <= createdAtMs) {
          anchorIdx = t;
        }
      }
      const hasNewerTurnAfterAnchor =
        anchorIdx >= 0 &&
        turnMeta
          .slice(anchorIdx + 1)
          .some((meta) => meta.minAtMs !== null && meta.minAtMs > createdAtMs);
      const anchorKey = anchorIdx >= 0 ? turnMeta[anchorIdx]?.key : undefined;
      if (hasNewerTurnAfterAnchor && anchorKey) {
        appendToTurn(anchorKey, item);
        continue;
      }
    }

    tail.push(item);
  }

  return { afterTurn, tail };
}
