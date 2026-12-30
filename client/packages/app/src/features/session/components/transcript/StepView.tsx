import { memo } from 'react';

import type { DelegationStep, Step } from '../../model/steps';
import { ToolRound } from '../tools/ToolRound';

import { ApprovalReceipt } from './ApprovalReceipt';
import { AssistantActions } from './AssistantActions';
import {
  CompactionPill,
  EventCard,
  HandoffReceiptCard,
  PrunePill,
  ResumeNote,
  RunEnd,
  TitlePill,
} from './Blocks';
import { BotCreateOfferCard } from './BotCreateOfferCard';
import { CleanupReceipt } from './CleanupReceipt';
import {
  DelegationCancel,
  DelegationCard,
  DelegationMore,
  DelegationReceipt,
  DelegationStreamRow,
  SessionActivityStreamRow,
} from './Delegation';
import { DeliverablePillsBar } from './DeliverablePillsBar';
import { Markdown } from './Markdown';
import { TimelineThoughtRow } from './ProcessTimelineThought';
import type { ProcessNoiseLevel, ReplyQuote } from './transcript-state';
import { UserMessage } from './UserMessage';
import { WorkItemAnswerNoticeRow } from './WorkItemAnswerNoticeRow';

import { Breathing } from '@/components/status';
import { SoulEditProposalCard } from '@/features/approvals';
import { SideQuestionFoldRow } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import type { SessionBranchGroup } from '@/lib/api';
import { cn } from '@/utils/cn';
import { clock } from '@/utils/format';

export const StepView = memo(function StepView({
  step,
  sessionId,
  open: _open,
  noiseLevel = 'show_all',
  highlighted = false,
  replyQuote,
  onRequestRewind,
  onEditAndFork,
  onRetryRun,
  nativeRewindSupported = true,
  running = false,
  branchGroup,
  onSelectBranch,
  onReply,
  onJumpToStep,
  onInspectSideChat,
  browserCommentsOpen,
  onBrowserCommentsOpenChange,
}: {
  step: Step;
  sessionId: string;
  open: boolean;
  noiseLevel?: ProcessNoiseLevel;
  highlighted?: boolean;
  replyQuote?: ReplyQuote;
  onRequestRewind?: (step: Extract<Step, { kind: 'owner' }>) => void;
  onEditAndFork?: (step: Extract<Step, { kind: 'owner' }>) => void;
  onRetryRun?: () => void;
  nativeRewindSupported?: boolean;
  running?: boolean;
  branchGroup?: SessionBranchGroup;
  onSelectBranch?: (sessionId: string) => void;
  onReply?: (quote: ReplyQuote) => void;
  onJumpToStep?: (stepKey: string) => void;
  onInspectSideChat?: (sideChatId: string) => void;
  browserCommentsOpen?: boolean;
  onBrowserCommentsOpenChange?: (open: boolean) => void;
}) {
  switch (step.kind) {
    case 'owner':
      return (
        <div data-step-key={step.key}>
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
            replyQuote={replyQuote}
            onJumpToQuote={onJumpToStep}
            at={step.at}
            browserCommentsOpen={browserCommentsOpen}
            onBrowserCommentsOpenChange={onBrowserCommentsOpenChange}
            nativeRewindSupported={nativeRewindSupported}
            running={running}
            branchGroup={branchGroup}
            onSelectBranch={onSelectBranch}
            onRewind={
              onRequestRewind
                ? () => {
                    onRequestRewind(step);
                  }
                : undefined
            }
            onEditAndFork={
              onEditAndFork
                ? () => {
                    onEditAndFork(step);
                  }
                : undefined
            }
          />
        </div>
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
      if (step.input.kind === 'delegation.task') {
        const inc = step.input.incomingDelegation;
        if (inc?.batchItems && inc.batchItems.length > 1) {
          return (
            <div data-testid="mail-batch-group" className="flex flex-col gap-1">
              {inc.batchItems.map((item, idx) => {
                const batchStep: DelegationStep = {
                  kind: 'delegation',
                  key: `${step.key}:batch:${idx}`,
                  turn: false,
                  direction: 'incoming',
                  agent: item.originBotHandle,
                  originBotId: item.fromBotId,
                  originBotHandle: item.originBotHandle,
                  originSessionId: item.originSessionId,
                  childSessionId: null,
                  at: step.at,
                  drawerTitle: item.subject,
                  detailBody: item.body,
                  error: null,
                  rounds: [
                    {
                      callId: `${step.key}:batch:${idx}`,
                      task: item.summary || item.subject || item.body,
                      queuedBehind: null,
                      done: null,
                      error: null,
                      approval: null,
                      args: '{}',
                    },
                  ],
                };
                return (
                  <DelegationStreamRow key={batchStep.key} step={batchStep} />
                );
              })}
            </div>
          );
        }
        const originBotHandle =
          inc?.originBotHandle ??
          step.input.attrs.origin_bot_handle ??
          step.input.attrs.from ??
          'Ello';
        const originSessionId =
          inc?.originSessionId ??
          step.input.attrs.origin_session_id ??
          step.input.attrs.parent_session_id ??
          null;
        const incomingStep: DelegationStep = {
          kind: 'delegation',
          key: step.key,
          turn: false,
          direction: 'incoming',
          agent: originBotHandle,
          originBotId: inc?.fromBotId ?? null,
          originBotHandle,
          originSessionId,
          childSessionId: null,
          at: step.at,
          drawerTitle: inc?.subject ?? null,
          detailBody: step.input.body,
          error: null,
          rounds: [
            {
              callId: step.key,
              task: inc?.summary ?? inc?.subject ?? step.input.body,
              queuedBehind: null,
              done: null,
              error: null,
              approval: null,
              args: '{}',
            },
          ],
        };
        return <DelegationStreamRow step={incomingStep} />;
      }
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
        <TimelineThoughtRow
          sessionId={sessionId}
          node={{
            kind: 'thought',
            id: step.key,
            text: step.text,
            durationMs: null,
            streaming: false,
          }}
        />
      );
    case 'text': {
      return (
        <div
          data-step-key={step.key}
          className={cn(
            'rounded-lg transition-[background-color,box-shadow] duration-[200ms]',
            highlighted && 'bg-accent/55 px-2 py-1 ring-1 ring-ring/50',
          )}
        >
          <div
            className={cn(
              'w-full max-w-full min-w-0 text-[14px] leading-[1.68] text-foreground',
              step.refusal && 'text-muted-foreground italic',
            )}
          >
            <Markdown
              text={step.text}
              streaming={false}
              sessionId={sessionId}
            />
          </div>
          {step.deliverables && step.deliverables.length > 0 && (
            <DeliverablePillsBar
              items={step.deliverables}
              sessionId={sessionId}
            />
          )}
          <AssistantActions
            sessionId={sessionId}
            stepKey={step.key}
            seq={step.seq}
            nodeId={step.nodeId}
            text={step.text}
            at={step.at}
            onReply={onReply}
          />
        </div>
      );
    }
    case 'tools':
      return (
        <ToolRound
          sessionId={sessionId}
          roundKey={step.key}
          calls={step.calls}
        />
      );
    case 'run.started':
      return null;
    case 'run.ended':
      if (noiseLevel === 'zen' && step.status === 'completed') return null;
      return <RunEnd step={step} onRetryRun={onRetryRun} />;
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
    case 'handoff.notice':
      return <HandoffReceiptCard step={step} />;
    case 'side_chat.merged':
      return (
        <SideQuestionFoldRow
          data={{
            id: step.sideChatId,
            tabId: `fork:${sessionId}:${step.sideChatId}`,
            question: step.title,
            status: 'merged',
            conclusionSummary: step.summary,
            turnCount: step.turnCount,
          }}
          onOpen={(row) => {
            onInspectSideChat?.(row.id);
          }}
        />
      );
    case 'bot.create_offer':
      return <BotCreateOfferCard step={step} sessionId={sessionId} />;
    case 'bot.soul_proposal':
      return (
        <SoulEditProposalCard proposal={step.proposal} sessionId={sessionId} />
      );
    case 'cleanup.receipt':
      return <CleanupReceipt processes={step.processes} />;
    case 'session.activity':
      return <SessionActivityStreamRow step={step} />;
    case 'work_item.notice':
      return <WorkItemAnswerNoticeRow step={step} />;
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
  awaitingApproval = false,
  awaitingApprovalSince = null,
}: {
  startedAt: string | null;
  waiting: boolean;
  streaming: boolean;
  awaitingApproval?: boolean;
  awaitingApprovalSince?: string | null;
}) {
  const { pick } = useI18n();
  const now = useNow();
  const anchor = awaitingApproval
    ? (awaitingApprovalSince ?? startedAt)
    : startedAt;
  const started = anchor ? Date.parse(anchor) : null;
  if (awaitingApproval) {
    const pausedMs =
      started !== null && Number.isFinite(started)
        ? Math.max(0, now - started)
        : null;
    const pausedText = pausedMs !== null ? clock(pausedMs) : null;
    return (
      <div
        data-testid="activity-line-awaiting-approval"
        className="mt-3 flex items-center gap-2 text-xs text-warning"
      >
        <span
          aria-hidden
          className="size-[7px] shrink-0 rounded-full bg-warning-dot"
        />
        <span className="tabular-nums">
          {pausedText
            ? pick({
                zh: `等待你批准命令（已挂起 ${pausedText}）`,
                en: `Waiting for command approval (paused ${pausedText})`,
              })
            : pick({
                zh: '等待你批准命令',
                en: 'Waiting for command approval',
              })}
        </span>
      </div>
    );
  }
  return (
    <div
      aria-hidden
      className="mt-3 flex items-center gap-2 text-xs text-muted-foreground"
    >
      <Breathing />
      <span>
        {streaming
          ? pick({ zh: '正在输出', en: 'Streaming' })
          : waiting
            ? pick({ zh: '准备运行', en: 'Starting' })
            : pick({ zh: '运行中', en: 'Running' })}
      </span>
      {started !== null && Number.isFinite(started) && (
        <>
          <span>·</span>
          <span className="tabular-nums">{clock(now - started)}</span>
        </>
      )}
    </div>
  );
}
