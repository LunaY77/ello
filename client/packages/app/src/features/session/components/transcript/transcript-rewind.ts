import type { Step } from '../../model/steps';

import type { RewindReceipt } from './transcript-state';

import type { ConnectionSession } from '@/features/connection';
import type { RestoreResponse } from '@/lib/api';
import {
  apiSegmentsToComposerSegments,
  type ComposerSegment,
} from '@/lib/composer';
import type { Attachment } from '@/store/composer-drafts';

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
  prefillAttachments: readonly Attachment[];
  prefillSegments?: readonly ComposerSegment[];
}

function parsePrefillAttachments(
  rawList: readonly Record<string, unknown>[],
): Attachment[] {
  const out: Attachment[] = [];
  for (const raw of rawList) {
    const id = typeof raw.id === 'string' && raw.id ? raw.id : '';
    const url =
      (typeof raw.url === 'string' && raw.url) ||
      (typeof raw.data_url === 'string' && raw.data_url) ||
      (typeof raw.image_url === 'string' && raw.image_url) ||
      '';
    if (!id || !url) continue;
    const mediaType =
      typeof raw.media_type === 'string'
        ? raw.media_type
        : typeof raw.mediaType === 'string'
          ? raw.mediaType
          : 'image/png';
    const kind: 'image' | 'file' =
      raw.kind === 'file' || !mediaType.startsWith('image/') ? 'file' : 'image';
    const name =
      typeof raw.name === 'string' && raw.name
        ? raw.name
        : kind === 'image'
          ? 'image.png'
          : id;
    const bytes = typeof raw.bytes === 'number' ? raw.bytes : 0;
    out.push({ id, kind, name, mediaType, url, bytes });
  }
  return out;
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
 * 执行双模式安全 Rewind（非破坏性 DAG 回退）：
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
  const prefillAttachments = parsePrefillAttachments(
    response.prefill_attachments,
  );
  const prefillSegments =
    response.prefill_segments && response.prefill_segments.length > 0
      ? apiSegmentsToComposerSegments(response.prefill_segments)
      : undefined;
  const prefillFiles: readonly string[] =
    prefillAttachments.length > 0
      ? []
      : response.prefill_attachments.length > 0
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
    prefillAttachments,
    prefillSegments,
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
