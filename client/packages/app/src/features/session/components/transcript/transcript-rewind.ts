import type { Step } from '../../model/steps';

import type { RewindReceipt } from './transcript-state';

import type { ConnectionSession } from '@/features/connection';
import type { RestoreResponse } from '@/lib/api';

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

/**
 * 计算该用户消息节点之后是否发生过磁盘文件变更（`has_file_changes_after`）。
 * 优先使用服务端记录直出标记，否则按后续活跃链工具步骤中成功的 `edit`/`write` 判定。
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
 * 执行双模式安全 Rewind（v2 非破坏性 DAG 回退）：
 * 发送 `POST /v1/sessions/{sid}/rewind`，服务端原样返回 `rewind_id` 与回填草稿，UI 零 records 持有。
 */
export async function executeSafeRewind(
  shell: Pick<ConnectionSession, 'api'>,
  params: SafeRewindParams,
): Promise<SafeRewindResult> {
  const response = await shell.api.rewindSession(params.sessionId, {
    before_node_id: params.beforeNodeId,
    revert_files: params.revertFiles,
  });

  const prefillText = response.prefill_text || params.prefillText;
  const prefillFiles: readonly string[] =
    response.prefill_attachments.length > 0
      ? response.prefill_attachments
          .map((att) =>
            typeof att.name === 'string'
              ? att.name
              : typeof att.id === 'string'
                ? att.id
                : '',
          )
          .filter((name) => name.length > 0)
      : params.prefillFiles;

  const targetExcerpt =
    prefillText.replace(/\s+/g, ' ').trim().slice(0, 80) || params.beforeNodeId;

  return {
    receipt: {
      rewindId: response.rewind_id,
      sessionId: params.sessionId,
      discardedCount: Math.max(
        response.discarded_count,
        params.discardedCount,
        1,
      ),
      diskChangesKept: response.disk_changes_kept,
      rewoundAt: new Date().toISOString(),
      targetExcerpt,
    },
    prefillText,
    prefillFiles,
  };
}

/**
 * 服务端原子 Restore（`POST /v1/sessions/{sid}/restore`）：
 * 仅提交 `{ rewind_id }`，由服务端从 `session_rewinds` 快照表恢复 head 指针与可选文件。
 */
export async function restoreRewindById(
  shell: Pick<ConnectionSession, 'api'>,
  sessionId: string,
  rewindId: string,
): Promise<RestoreResponse> {
  return shell.api.restoreRewind(sessionId, { rewind_id: rewindId });
}
