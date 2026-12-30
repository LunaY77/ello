import { useQueryClient } from '@tanstack/react-query';
import { Check, Pencil, ShieldAlert, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { toast } from 'sonner';

import {
  formatMemorySourceTrustLabel,
  type MemoryCandidateAction,
  type MemoryCandidateData,
  type MemoryCandidateStatus,
} from '../model/memory-candidate';

import { Button } from '@/components/ui/button';
import { queryKeys, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { createIdempotencyKey } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

export interface MemoryCandidateCardProps {
  readonly candidate: MemoryCandidateData;
  /** 可选外部审批回调（用于测试或受控容器）；缺省直接调用 `POST /v1/inbox/:id/resolve`。 */
  readonly onResolve?: (
    action: MemoryCandidateAction,
    editedBody?: string,
  ) => Promise<void> | void;
  /** 可选审批成功后的通知回调（供父级局部刷新）。 */
  readonly onResolved?: (action: MemoryCandidateAction) => void;
  readonly className?: string;
}

/**
 * `memory_candidate` 待审批记忆草稿卡：
 * - 遵循 `.security-surface` 中性底 + `7px` `bg-warning-dot`（零大面积琥珀铺底）；
 * - 展示目标作用域（Bot / Project）、来源可信度标识、主题 slug 与候选正文预览；
 * - 支持「批准写入（`accept`） / 编辑并批准（`edit_accept`） / 拒绝（`reject`）」，
 *   提交成功后实时刷新 Inbox、Bot 记忆、项目记忆与 `MEMORY.md` 派生索引。
 */
export function MemoryCandidateCard({
  candidate,
  onResolve,
  onResolved,
  className,
}: MemoryCandidateCardProps) {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const [optimisticStatus, setOptimisticStatus] =
    useState<MemoryCandidateStatus | null>(null);
  const [editing, setEditing] = useState(false);
  const [draftBody, setDraftBody] = useState(candidate.proposedBody);
  const [submitting, setSubmitting] = useState<MemoryCandidateAction | null>(
    null,
  );

  useEffect(() => {
    setOptimisticStatus(null);
    setDraftBody(candidate.proposedBody);
    setEditing(false);
  }, [candidate.inboxItemId, candidate.proposedBody, candidate.status]);

  const effectiveStatus: MemoryCandidateStatus =
    optimisticStatus ?? candidate.status;
  const sourceTrust = formatMemorySourceTrustLabel(candidate.source);
  const scopeLabel =
    candidate.scope === 'project'
      ? pick({
          zh: `项目 · ${candidate.projectName ?? candidate.projectId ?? ''}`,
          en: `Project · ${candidate.projectName ?? candidate.projectId ?? ''}`,
        })
      : pick({
          zh: `Bot · ${candidate.botName}`,
          en: `Bot · ${candidate.botName}`,
        });

  const invalidateRelated = async () => {
    const tasks: Promise<unknown>[] = [
      queryClient.invalidateQueries({ queryKey: ['inbox'] }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botMemory(candidate.botId),
      }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botMemoryIndex(candidate.botId),
      }),
      queryClient.invalidateQueries({
        queryKey: queryKeys.botDetail(candidate.botId),
      }),
    ];
    if (candidate.projectId) {
      tasks.push(
        queryClient.invalidateQueries({
          queryKey: ['project', candidate.projectId, 'memory'],
        }),
      );
    }
    await Promise.all(tasks);
  };

  const canSubmit = Boolean(onResolve || shell);

  const handleAction = async (action: MemoryCandidateAction) => {
    if (submitting || !canSubmit) return;
    const cleanEdited = draftBody.trim();
    if (action === 'edit_accept' && !cleanEdited) {
      toast.error(
        pick({
          zh: '编辑后的记忆正文不能为空',
          en: 'Edited memory body cannot be empty',
        }),
      );
      return;
    }

    setSubmitting(action);
    try {
      if (onResolve) {
        await onResolve(
          action,
          action === 'edit_accept' ? cleanEdited : undefined,
        );
      } else if (shell) {
        await shell.api.requestJson(
          'POST',
          `/v1/inbox/${encodeURIComponent(candidate.inboxItemId)}/resolve`,
          {
            body: {
              kind: 'memory_candidate',
              decision: action,
              decided_via: 'app',
              ...(action === 'edit_accept' ? { edited_body: cleanEdited } : {}),
              ...(candidate.revision !== undefined
                ? { expected_revision: candidate.revision }
                : {}),
              ...(candidate.argsHash
                ? { expected_args_hash: candidate.argsHash }
                : {}),
            },
            headers: { 'Idempotency-Key': createIdempotencyKey() },
          },
        );
      }

      setOptimisticStatus(action === 'reject' ? 'rejected' : 'approved');
      setEditing(false);
      await invalidateRelated();
      onResolved?.(action);
      toast.success(
        action === 'reject'
          ? pick({
              zh: `已拒绝记忆草稿 ${candidate.topicName}`,
              en: `Rejected memory candidate ${candidate.topicName}`,
            })
          : pick({
              zh: `已写入记忆主题 ${candidate.topicName}`,
              en: `Approved memory topic ${candidate.topicName}`,
            }),
      );
    } catch (error: unknown) {
      toast.error(describeError(error, locale).text);
    } finally {
      setSubmitting(null);
    }
  };

  if (effectiveStatus !== 'pending') {
    const approved = effectiveStatus === 'approved';
    const summaryText = approved
      ? pick({
          zh: `已批准写入记忆 ${candidate.topicName}`,
          en: `Approved memory topic ${candidate.topicName}`,
        })
      : pick({
          zh: `已拒绝记忆草稿 ${candidate.topicName}`,
          en: `Rejected memory candidate ${candidate.topicName}`,
        });
    return (
      <section
        aria-label={summaryText}
        data-testid={`memory-candidate-resolved-${candidate.inboxItemId}`}
        data-candidate-status={effectiveStatus}
        className={cn(
          'ello-enter-morph flex h-8 items-center gap-2 rounded-[var(--radius-md)] bg-foreground/[0.03] px-3 text-xs text-foreground',
          className,
        )}
      >
        {approved ? (
          <Check
            aria-hidden="true"
            className="size-3.5 shrink-0 text-success"
          />
        ) : (
          <X
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
          />
        )}
        <span className="min-w-0 flex-1 truncate font-medium">
          {summaryText}
        </span>
      </section>
    );
  }

  return (
    <section
      aria-label={pick({
        zh: `待审批记忆草稿：${candidate.topicName}`,
        en: `Pending memory candidate: ${candidate.topicName}`,
      })}
      data-testid={`memory-candidate-card-${candidate.inboxItemId}`}
      data-security-surface="true"
      data-candidate-status="pending"
      className={cn(
        'security-surface rounded-[var(--radius-md)] border border-[var(--sec-border)] bg-[var(--sec-surface)] px-4 py-3 text-[var(--sec-fg)] shadow-[var(--sec-shadow)]',
        className,
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <span
            aria-hidden="true"
            className="size-2 shrink-0 rounded-full bg-warning-dot"
          />
          <span className="text-sm font-semibold text-[var(--sec-fg)]">
            {candidate.description}
          </span>
          <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-border bg-secondary px-1.5 font-mono text-2xs font-medium text-foreground">
            {candidate.topicName}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <span
            data-testid={`memory-candidate-scope-${candidate.inboxItemId}`}
            className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-border bg-paper-inset px-1.5 text-2xs font-medium text-muted-foreground"
          >
            {scopeLabel}
          </span>
          <span
            data-testid={`memory-candidate-source-${candidate.inboxItemId}`}
            className={cn(
              'inline-flex h-5 items-center gap-1 rounded-[var(--radius-xs)] border px-1.5 text-2xs font-medium',
              sourceTrust.untrusted
                ? 'border-destructive/30 bg-destructive/10 text-destructive'
                : 'border-border bg-paper-inset text-muted-foreground',
            )}
          >
            {sourceTrust.untrusted ? (
              <ShieldAlert aria-hidden="true" className="size-3 shrink-0" />
            ) : null}
            <span>{pick(sourceTrust.label)}</span>
          </span>
        </div>
      </div>

      {editing ? (
        <div className="mt-2.5">
          <textarea
            data-testid={`memory-candidate-editor-${candidate.inboxItemId}`}
            aria-label={pick({
              zh: '编辑候选记忆正文',
              en: 'Edit memory candidate body',
            })}
            rows={5}
            value={draftBody}
            onChange={(event) => {
              setDraftBody(event.target.value);
            }}
            className="min-h-24 w-full resize-y rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 py-2 font-mono text-xs leading-relaxed text-foreground outline-none focus:border-ring"
          />
        </div>
      ) : (
        <pre
          data-testid={`memory-candidate-preview-${candidate.inboxItemId}`}
          className="mt-2.5 max-h-40 overflow-y-auto rounded-[var(--radius-sm)] border border-border/80 bg-[var(--sec-code-bg)] px-3 py-2 font-mono text-xs leading-relaxed whitespace-pre-wrap text-foreground"
        >
          {candidate.proposedBody}
        </pre>
      )}

      <div className="mt-3 flex flex-wrap items-center justify-end gap-2">
        <Button
          type="button"
          variant="outline"
          size="xs"
          disabled={submitting !== null || !canSubmit}
          loading={submitting === 'reject'}
          data-testid={`memory-candidate-reject-${candidate.inboxItemId}`}
          onClick={() => {
            void handleAction('reject');
          }}
        >
          {pick({ zh: '拒绝', en: 'Reject' })}
        </Button>

        {editing ? (
          <>
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={submitting !== null}
              onClick={() => {
                setDraftBody(candidate.proposedBody);
                setEditing(false);
              }}
            >
              {pick({ zh: '取消编辑', en: 'Cancel edit' })}
            </Button>
            <Button
              type="button"
              variant="default"
              size="xs"
              disabled={submitting !== null || !canSubmit}
              loading={submitting === 'edit_accept'}
              data-testid={`memory-candidate-save-approve-${candidate.inboxItemId}`}
              onClick={() => {
                void handleAction('edit_accept');
              }}
              className="bg-[var(--sec-primary-bg)] text-[var(--sec-primary-fg)] hover:opacity-90"
            >
              {pick({ zh: '保存并批准写入', en: 'Save & approve' })}
            </Button>
          </>
        ) : (
          <>
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={submitting !== null || !canSubmit}
              data-testid={`memory-candidate-edit-${candidate.inboxItemId}`}
              onClick={() => {
                setEditing(true);
              }}
            >
              <Pencil aria-hidden="true" className="size-3" />
              <span>{pick({ zh: '编辑并批准', en: 'Edit & approve' })}</span>
            </Button>
            <Button
              type="button"
              variant="default"
              size="xs"
              disabled={submitting !== null || !canSubmit}
              loading={submitting === 'accept'}
              data-testid={`memory-candidate-approve-${candidate.inboxItemId}`}
              onClick={() => {
                void handleAction('accept');
              }}
              className="bg-[var(--sec-primary-bg)] text-[var(--sec-primary-fg)] hover:opacity-90"
            >
              {pick({ zh: '批准写入', en: 'Approve' })}
            </Button>
          </>
        )}
      </div>
    </section>
  );
}
