import { useQueryClient } from '@tanstack/react-query';
import { memo, useCallback, useRef } from 'react';
import { toast } from 'sonner';

import type { Step } from '../../model/steps';
import { ToolRound } from '../tools/ToolRound';

import { ApprovalReceipt } from './ApprovalReceipt';
import { AssistantActions } from './AssistantActions';
import {
  CompactionPill,
  EventCard,
  PrunePill,
  ResumeNote,
  RunEnd,
  RunStart,
  TitlePill,
} from './Blocks';
import {
  DelegationCancel,
  DelegationCard,
  DelegationMore,
  DelegationReceipt,
} from './Delegation';
import { Markdown } from './Markdown';
import { Thinking } from './Thinking';
import { UserMessage } from './UserMessage';

import { Breathing } from '@/components/status';
import { queryKeys, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import { describeError } from '@/lib/errors';
import { draftKey, EMPTY_DRAFT, getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

export const StepView = memo(function StepView({
  step,
  sessionId,
  open,
}: {
  step: Step;
  sessionId: string;
  open: boolean;
}) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t } = useI18n();
  const rewindingRef = useRef(false);

  const handleRewind = useCallback(async () => {
    if (!shell || step.kind !== 'owner' || rewindingRef.current) return;
    rewindingRef.current = true;
    try {
      const result = await shell.api.rewindSession(sessionId, {
        fromSeq: step.seq,
      });
      const key = draftKey(sessionId);
      const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
      getUiState().setDraft(key, { ...current, text: step.input.body });
      requestAnimationFrame(() => {
        const node = document.getElementById('composer');
        if (node instanceof HTMLTextAreaElement) {
          node.focus();
          node.setSelectionRange(node.value.length, node.value.length);
        }
      });
      const fresh = await shell.api.records(sessionId, { limit: 200 });
      await queryClient.cancelQueries({
        queryKey: queryKeys.transcript(sessionId),
      });
      queryClient.setQueryData(queryKeys.transcript(sessionId), fresh);
      void queryClient.invalidateQueries({ queryKey: queryKeys.workbench() });
      void queryClient.invalidateQueries({
        queryKey: queryKeys.session(sessionId),
      });
      toast.success(t('msg.rewound'), {
        action:
          result.restoredRecords.length > 0
            ? {
                label: t('common.undo'),
                onClick: () => {
                  void shell.api
                    .restoreRewind(sessionId, {
                      records: result.restoredRecords,
                    })
                    .then(async () => {
                      const restored = await shell.api.records(sessionId, {
                        limit: 200,
                      });
                      await queryClient.cancelQueries({
                        queryKey: queryKeys.transcript(sessionId),
                      });
                      queryClient.setQueryData(
                        queryKeys.transcript(sessionId),
                        restored,
                      );
                      void queryClient.invalidateQueries({
                        queryKey: queryKeys.workbench(),
                      });
                      void queryClient.invalidateQueries({
                        queryKey: queryKeys.session(sessionId),
                      });
                    })
                    .catch((err: unknown) => {
                      toast.error(describeError(err).text);
                    });
                },
              }
            : undefined,
      });
    } catch (error: unknown) {
      toast.error(describeError(error).text);
    } finally {
      rewindingRef.current = false;
    }
  }, [queryClient, sessionId, shell, step, t]);

  switch (step.kind) {
    case 'owner':
      return (
        <UserMessage
          text={step.input.body}
          images={step.images.map((image) => ({
            kind: 'record',
            sessionId,
            image,
          }))}
          files={step.input.files.map((file) => file.name)}
          channel={step.input.attrs.channel}
          carried={step.input.carried}
          at={step.at}
          onRewind={
            shell
              ? () => {
                  void handleRewind();
                }
              : undefined
          }
        />
      );
    case 'event':
      if (step.input.kind === 'approval.answered')
        return (
          <ApprovalReceipt
            sessionId={sessionId}
            stepKey={step.key}
            input={step.input}
            at={step.at}
          />
        );
      if (step.input.kind === 'delegation.done' && step.input.delegation)
        return (
          <DelegationReceipt
            sessionId={sessionId}
            stepKey={step.key}
            input={step.input}
            at={step.at}
          />
        );
      return (
        <EventCard
          sessionId={sessionId}
          stepKey={step.key}
          input={step.input}
          at={step.at}
        />
      );
    case 'resume':
      return <ResumeNote text={step.text} />;
    case 'reasoning':
      return (
        <Thinking sessionId={sessionId} stepKey={step.key} text={step.text} />
      );
    case 'text':
      return (
        <div data-step-key={step.key}>
          <div
            className={cn(
              'text-base leading-[1.6]',
              step.refusal && 'text-muted-foreground italic',
            )}
          >
            <Markdown text={step.text} streaming={false} />
          </div>
          <AssistantActions
            sessionId={sessionId}
            stepKey={step.key}
            seq={step.seq}
            text={step.text}
            at={step.at}
          />
        </div>
      );
    case 'tools':
      return (
        <ToolRound
          sessionId={sessionId}
          roundKey={step.key}
          calls={step.calls}
        />
      );
    case 'run.started':
      return <RunStart at={step.at} open={open} />;
    case 'run.ended':
      return <RunEnd step={step} />;
    case 'compaction':
      return (
        <CompactionPill
          tokensBefore={step.tokensBefore}
          summary={step.summary}
        />
      );
    case 'prune':
      return <PrunePill />;
    case 'title':
      return <TitlePill title={step.title} />;
    case 'delegation':
      return <DelegationCard step={step} />;
    case 'delegation.more':
      return (
        <DelegationMore
          agent={step.agent}
          task={step.task}
          childSessionId={step.childSessionId}
          error={step.error}
          approval={step.approval}
          args={step.args}
        />
      );
    case 'delegation.cancel':
      return <DelegationCancel step={step} />;
  }
});

/**
 * 运行中的一行：呼吸点与计时。`waiting` 为 true 时服务已开始任务、记录里还没有 run.started；
 * `streaming` 为 true 时上方有正在逐字输出的草稿。
 */
export function ActivityLine({
  startedAt,
  waiting,
  streaming,
}: {
  startedAt: string | null;
  waiting: boolean;
  streaming: boolean;
}) {
  const now = useNow();
  const started = startedAt ? Date.parse(startedAt) : null;
  return (
    <div
      aria-hidden
      className="mt-3 flex items-center gap-2 text-xs text-muted-foreground"
    >
      <Breathing />
      <span>{streaming ? '正在输出' : waiting ? '准备运行' : '运行中'}</span>
      {started !== null && Number.isFinite(started) && (
        <>
          <span>·</span>
          <span className="tabular-nums">{clock(now - started)}</span>
        </>
      )}
    </div>
  );
}
