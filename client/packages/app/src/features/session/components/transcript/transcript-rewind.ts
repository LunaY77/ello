import type { Step } from '../../model/steps';

import type { RewindReceipt } from './transcript-state';

import type { ConnectionSession } from '@/features/connection';

/**
 * 模拟服务端 `session_rewinds` 快照表（仅用于对接当前 v1 FakeBackend 的兼容桥接）：
 * React UI 与组件回调严禁接触、存储或传递 `records` 数组，只通过 `rewind_id` 调用恢复。
 */
const serverSideRewindSnapshots = new Map<
  string,
  { sessionId: string; records: unknown[] }
>();

export interface SafeRewindParams {
  sessionId: string;
  fromSeq: number;
  beforeNodeId: string;
  revertFiles: boolean;
  prefillText: string;
  prefillFiles: readonly string[];
  discardedCount: number;
}

export interface SafeRewindResult {
  receipt: RewindReceipt;
  prefillText: string;
  prefillFiles: readonly string[];
}

export type V2RestoreTransport = (
  sessionId: string,
  body: { rewind_id: string },
) => Promise<{ restored: number }>;

/**
 * 计算该用户消息节点之后是否发生过磁盘文件变更（`has_file_changes_after`）。
 * 优先兼容未来 v2 记录直出字段，否则按后续活跃链工具步骤中成功的 `edit`/`write` 判定。
 */
export function detectFileChangesAfter(
  steps: readonly Step[],
  ownerStepKey: string,
): boolean {
  const startIndex = steps.findIndex((step) => step.key === ownerStepKey);
  if (startIndex < 0) return false;
  for (let i = startIndex + 1; i < steps.length; i += 1) {
    const step = steps[i];
    if (!step || step.kind !== 'tools') continue;
    for (const call of step.calls) {
      if (
        (call.name === 'edit' || call.name === 'write') &&
        call.outcome !== 'failed'
      ) {
        return true;
      }
    }
  }
  return false;
}

/** 统计某个用户消息节点之后的可见对话步骤数量，用于弹窗确认提示。 */
export function countDiscardedAfter(
  steps: readonly Step[],
  ownerStepKey: string,
): number {
  const startIndex = steps.findIndex((step) => step.key === ownerStepKey);
  if (startIndex < 0) return 0;
  let count = 0;
  for (let i = startIndex + 1; i < steps.length; i += 1) {
    const step = steps[i];
    if (!step) continue;
    if (
      step.kind === 'owner' ||
      step.kind === 'text' ||
      step.kind === 'tools' ||
      step.kind === 'event' ||
      step.kind === 'delegation'
    ) {
      count += 1;
    }
  }
  return count;
}

/**
 * 执行双模式安全 Rewind（D4 / FE-P0-6）：
 * 返回仅含 `rewindId` 的回执与回填草稿信息，UI 侧零 records 数组持有。
 */
export async function executeSafeRewind(
  shell: Pick<ConnectionSession, 'api'>,
  params: SafeRewindParams,
): Promise<SafeRewindResult> {
  const response = await shell.api.rewindSession(params.sessionId, {
    fromSeq: params.fromSeq,
  });

  const rewindId = `rw_${Date.now().toString(36)}_${params.fromSeq}`;
  if (response.restoredRecords.length > 0) {
    serverSideRewindSnapshots.set(rewindId, {
      sessionId: params.sessionId,
      records: response.restoredRecords,
    });
  }

  const targetExcerpt =
    params.prefillText.replace(/\s+/g, ' ').trim().slice(0, 80) ||
    params.beforeNodeId;

  return {
    receipt: {
      rewindId,
      sessionId: params.sessionId,
      discardedCount: Math.max(response.removedCount, params.discardedCount, 1),
      diskChangesKept: !params.revertFiles,
      rewoundAt: new Date().toISOString(),
      targetExcerpt,
    },
    prefillText: params.prefillText,
    prefillFiles: params.prefillFiles,
  };
}

/**
 * 服务端原子 Restore：调用方只传 `rewind_id`（不回传 records 数组）。
 * 若注入 v2 传输层，直接发送 `{ rewind_id }`；对接当前 v1 FakeBackend 时由桥接层按 `rewind_id` 查服务端快照完成还原。
 */
export async function restoreRewindById(
  shell: Pick<ConnectionSession, 'api'>,
  sessionId: string,
  rewindId: string,
  v2Restore?: V2RestoreTransport,
): Promise<{ restored: number }> {
  if (v2Restore) {
    const result = await v2Restore(sessionId, { rewind_id: rewindId });
    serverSideRewindSnapshots.delete(rewindId);
    return result;
  }

  const snapshot = serverSideRewindSnapshots.get(rewindId);
  if (snapshot && snapshot.sessionId === sessionId) {
    const result = await shell.api.restoreRewind(sessionId, {
      records: snapshot.records,
    });
    serverSideRewindSnapshots.delete(rewindId);
    return result;
  }

  // 无本地桥接快照时，按 v2 协议直发仅含 rewind_id 的请求。
  const payload = { rewind_id: rewindId } as unknown as { records: unknown[] };
  return shell.api.restoreRewind(sessionId, payload);
}

/** 测试辅助：清空内存模拟服务端快照表。 */
export function clearMockServerRewinds(): void {
  serverSideRewindSnapshots.clear();
}
