/**
 * `10-SessionWorkspace` 主会话纸面内的对话消息流积木组件。
 *
 * 视觉与无障碍不变量：
 * 1. 所有块共享同一居中列宽（与下方 `SessionWorkspaceComposer` 严格 `0px` 左右对齐），
 *    超长不可断英文标题、文件路径与代码块通过 `min-w-0` + `[overflow-wrap:anywhere]` / `overflow-x-auto`
 *    确保 `720px` 窄屏零横向溢出；
 * 2. 用户消息气泡采用 `bg-paper-inset` 与暗色 `--paper` 清晰拉开明度阶梯，绝不融边；
 * 3. 命令授权审批条严格挂载 `.security-surface` 中性面与 `7px` `bg-warning-dot`，严禁任何高度大于 20px 的琥珀铺底；
 * 4. 严禁渲染原始 `[work_item_ask_answered]` 协议标签，统一以无框单行 `✓ 已回答 <问题…>` 回执呈现。
 */

import {
  Check,
  ChevronRight,
  CircleAlert,
  FileCode2,
  FileDiff,
  MessageSquare,
  RotateCcw,
  ShieldCheck,
  ShieldX,
  Sparkles,
  Terminal,
} from 'lucide-react';
import { useId, useState } from 'react';

import { formatPureBotName } from './session-workspace-helpers';
import {
  SESSION_WORKSPACE_COPY,
  type CodeChangeSnapshotData,
  type CommandApprovalEntry,
  type CommandApprovalStatus,
  type StarterQuickPrompt,
  type TimelineToolDetail,
} from './session-workspace-types';

import { BotAvatar } from '@/components/bot-avatar';
import { CollapsibleRegion } from '@/components/motion';
import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { LocalizedText } from '@/lib/i18n';
import { cn } from '@/utils/cn';

/** 对话流内的过程/工具调用安静单行折叠块。 */
export function ToolProcessRow({
  summary,
  running = false,
  durationLabel,
  fileChips = [],
  details = [],
  defaultExpanded = false,
}: {
  summary: string | LocalizedText;
  running?: boolean;
  durationLabel?: string;
  fileChips?: readonly string[];
  details?: readonly TimelineToolDetail[];
  defaultExpanded?: boolean;
}) {
  const { pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);
  const regionId = useId();
  const summaryText = pick(summary);
  const hasDetails = details.length > 0;

  return (
    <div data-testid="timeline-tool-process" className="w-full min-w-0">
      <div className="flex min-w-0 items-center gap-2 text-xs text-muted-foreground">
        {hasDetails ? (
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={regionId}
            onClick={() => {
              setExpanded((prev) => !prev);
            }}
            className="ello-press-subtle -ml-1 flex min-w-0 flex-1 cursor-pointer flex-wrap items-center gap-1.5 rounded-md px-1 py-0.5 text-left transition-colors duration-[120ms] hover:bg-foreground/[0.04] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {running ? (
              <Breathing />
            ) : (
              <Check
                aria-hidden="true"
                className="size-3.5 shrink-0 text-success"
                strokeWidth={2.2}
              />
            )}
            <span
              className={cn(
                'min-w-0 [overflow-wrap:anywhere] break-words',
                running ? 'font-medium text-running' : 'text-muted-foreground',
              )}
            >
              {summaryText}
            </span>
            {fileChips.map((chip) => (
              <span
                key={chip}
                title={chip}
                className="inline-flex max-w-[220px] items-center gap-1 rounded-sm border border-border bg-secondary px-1.5 py-0.5 font-mono text-2xs text-foreground"
              >
                <FileCode2
                  aria-hidden="true"
                  className="size-3 shrink-0 text-muted-foreground"
                />
                <span className="truncate">{chip}</span>
              </span>
            ))}
            <ChevronRight
              aria-hidden="true"
              className={cn(
                'size-3 shrink-0 text-muted-foreground transition-transform duration-[150ms] ease-[var(--ease-out)]',
                expanded && 'rotate-90',
              )}
            />
          </button>
        ) : (
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5 py-0.5">
            {running ? (
              <Breathing />
            ) : (
              <Check
                aria-hidden="true"
                className="size-3.5 shrink-0 text-success"
                strokeWidth={2.2}
              />
            )}
            <span
              className={cn(
                'min-w-0 [overflow-wrap:anywhere] break-words',
                running ? 'font-medium text-running' : 'text-muted-foreground',
              )}
            >
              {summaryText}
            </span>
            {fileChips.map((chip) => (
              <span
                key={chip}
                title={chip}
                className="inline-flex max-w-[220px] items-center gap-1 rounded-sm border border-border bg-secondary px-1.5 py-0.5 font-mono text-2xs text-foreground"
              >
                <FileCode2
                  aria-hidden="true"
                  className="size-3 shrink-0 text-muted-foreground"
                />
                <span className="truncate">{chip}</span>
              </span>
            ))}
          </div>
        )}

        {durationLabel ? (
          <span className="ml-auto shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
            {durationLabel}
          </span>
        ) : null}
      </div>

      {hasDetails ? (
        <CollapsibleRegion
          id={regionId}
          open={expanded}
          slot="session-tool-process-details"
        >
          <div className="mt-1.5 ml-2 flex flex-col gap-1.5 border-l border-border pl-3">
            {details.map((detail) => (
              <div
                key={detail.id}
                className="flex flex-col gap-0.5 text-xs text-muted-foreground"
              >
                <div className="flex min-w-0 items-center gap-1.5">
                  <span className="shrink-0 rounded-sm bg-secondary px-1.5 py-px font-mono text-2xs font-medium text-foreground">
                    {detail.toolName}
                  </span>
                  <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words text-foreground">
                    {pick(detail.summary)}
                  </span>
                  {detail.durationLabel ? (
                    <span className="shrink-0 font-mono text-2xs tabular-nums">
                      {detail.durationLabel}
                    </span>
                  ) : null}
                </div>
                {detail.outputPreview ? (
                  <pre
                    tabIndex={0}
                    className="mt-0.5 overflow-x-auto rounded-md border border-border-subtle bg-card px-2.5 py-1.5 font-mono text-2xs leading-relaxed text-muted-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    {pick(detail.outputPreview)}
                  </pre>
                ) : null}
              </div>
            ))}
          </div>
        </CollapsibleRegion>
      ) : null}
    </div>
  );
}

/** 无框 Assistant 回复正文（视觉主角，支持代码块横向滚动与流式运行指示）。 */
export function AssistantMessageBlock({
  paragraphs,
  codeBlock,
  streaming = false,
}: {
  paragraphs: readonly (string | LocalizedText)[];
  codeBlock?: {
    language: string;
    fileName?: string;
    code: string;
  };
  streaming?: boolean;
}) {
  const { pick } = useI18n();

  return (
    <div
      data-testid="timeline-assistant-message"
      data-streaming={streaming ? 'true' : 'false'}
      className="flex w-full min-w-0 flex-col gap-2.5 text-base leading-[1.62] text-foreground"
    >
      {paragraphs.map((paragraph, idx) => (
        <p
          key={idx}
          className="m-0 min-w-0 [overflow-wrap:anywhere] break-words whitespace-pre-wrap"
        >
          {pick(paragraph)}
        </p>
      ))}

      {codeBlock ? (
        <div className="w-full min-w-0 overflow-hidden rounded-lg border border-border bg-card">
          {codeBlock.fileName ? (
            <div className="flex min-w-0 items-center justify-between gap-2 border-b border-border-subtle px-3 py-1.5 text-2xs text-muted-foreground">
              <span
                title={codeBlock.fileName}
                className="min-w-0 truncate font-mono text-foreground"
              >
                {codeBlock.fileName}
              </span>
              <span className="shrink-0 font-mono uppercase">
                {codeBlock.language}
              </span>
            </div>
          ) : null}
          <pre
            tabIndex={0}
            className="m-0 overflow-x-auto px-3 py-2.5 font-mono text-xs leading-5 text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <code>{codeBlock.code}</code>
          </pre>
        </div>
      ) : null}

      {streaming ? (
        <div
          role="status"
          data-testid="timeline-streaming-indicator"
          className="inline-flex items-center gap-2 text-xs text-running"
        >
          <Breathing />
          <span>{pick(SESSION_WORKSPACE_COPY.streamingLabel)}</span>
        </div>
      ) : null}
    </div>
  );
}

/** 右对齐用户消息气泡（`--paper-inset` 轻抬升底色，彻底杜绝暗色纸面融边）。 */
export function UserMessageBubble({
  content,
  chips = [],
}: {
  content: string | LocalizedText;
  chips?: readonly string[];
}) {
  const { pick } = useI18n();
  const body = pick(content);

  return (
    <div
      data-testid="timeline-user-message"
      className="ml-auto flex max-w-[84%] min-w-0 flex-col items-end gap-1"
    >
      <div className="w-fit max-w-full min-w-0 rounded-[14px_14px_4px_14px] bg-paper-inset px-3.5 py-2 text-base leading-relaxed text-foreground">
        {chips.length > 0 ? (
          <div className="mb-1.5 flex flex-wrap gap-1">
            {chips.map((chip) => (
              <span
                key={chip}
                className="inline-flex max-w-full items-center gap-1 rounded-sm border border-border bg-paper px-1.5 py-0.5 font-mono text-2xs text-foreground"
              >
                <FileCode2
                  aria-hidden="true"
                  className="size-3 shrink-0 text-muted-foreground"
                />
                <span className="truncate">{chip}</span>
              </span>
            ))}
          </div>
        ) : null}
        <p className="m-0 [overflow-wrap:anywhere] break-words whitespace-pre-wrap">
          {body}
        </p>
      </div>
    </div>
  );
}

/** 对话流内的代码改动快照卡片（使用语义 Diff Token，点击可于右侧工作台打开完整代码 Diff）。 */
export function CodeChangeSnapshotCard({
  snapshot,
  onOpenWorkbenchDiff,
}: {
  snapshot: CodeChangeSnapshotData;
  onOpenWorkbenchDiff?: (tabId: string) => void;
}) {
  const { pick } = useI18n();

  return (
    <div
      data-testid={`timeline-code-snapshot-${snapshot.id}`}
      className="w-full min-w-0 overflow-hidden rounded-lg border border-border bg-card"
    >
      <div className="flex flex-wrap items-center gap-2 border-b border-border-subtle px-3 py-2 text-xs">
        <FileDiff
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span
          title={snapshot.filePath}
          className="min-w-0 flex-1 truncate font-mono font-medium text-foreground"
        >
          {snapshot.filePath}
        </span>
        <span className="shrink-0 font-mono text-2xs text-diff-add-fg tabular-nums">
          +{snapshot.additions}
        </span>
        <span className="shrink-0 font-mono text-2xs text-diff-del-fg tabular-nums">
          -{snapshot.deletions}
        </span>
        {snapshot.workbenchTabId && onOpenWorkbenchDiff ? (
          <button
            type="button"
            data-testid={`open-snapshot-diff-${snapshot.id}`}
            onClick={() => {
              if (snapshot.workbenchTabId) {
                onOpenWorkbenchDiff(snapshot.workbenchTabId);
              }
            }}
            className="ello-press inline-flex h-6 shrink-0 cursor-pointer items-center rounded-sm border border-border bg-paper px-2 text-2xs font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {pick(SESSION_WORKSPACE_COPY.openInWorkbench)}
          </button>
        ) : null}
      </div>

      {snapshot.summary ? (
        <div className="border-b border-border-subtle px-3 py-1.5 text-xs text-muted-foreground">
          {pick(snapshot.summary)}
        </div>
      ) : null}

      <div
        tabIndex={0}
        className="overflow-x-auto py-1 font-mono text-xs leading-5 focus-visible:outline-2 focus-visible:outline-ring"
      >
        {snapshot.previewLines.map((line, index) => (
          <div
            key={`${snapshot.id}-${index}`}
            className={cn(
              'flex min-w-max items-baseline px-3',
              line.kind === 'add' && 'bg-diff-add-bg text-diff-add-fg',
              line.kind === 'del' && 'bg-diff-del-bg text-diff-del-fg',
              line.kind === 'ctx' && 'text-muted-foreground',
            )}
          >
            <span className="w-7 shrink-0 pr-2 text-right text-2xs tabular-nums select-none">
              {line.lineNo}
            </span>
            <span className="w-4 shrink-0 select-none">
              {line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}
            </span>
            <span className="whitespace-pre">{line.code}</span>
          </div>
        ))}
      </div>
    </div>
  );
}

/**
 * 已答复工作项或工作项留言的无框单行回执（`✓ 已回答 <问题…>` / `工作项留言 · <正文…>`）：
 * 对齐 `WorkItemAnswerNoticeRow`，绝不把 `[work_item_ask_answered]` / `[work_item_comment]` 协议原文渲染成用户气泡。
 */
export function WorkItemAnswerReceiptRow({
  variant = 'ask_answered',
  question,
  answerSummary,
  onOpenDeck,
}: {
  variant?: 'ask_answered' | 'comment';
  question: string | LocalizedText;
  answerSummary?: string | LocalizedText | null;
  onOpenDeck?: () => void;
}) {
  const { pick } = useI18n();
  const questionText = pick(question);
  const answerText = answerSummary ? pick(answerSummary) : '';
  const isComment = variant === 'comment';
  const prefix = isComment
    ? pick(SESSION_WORKSPACE_COPY.workItemCommentPrefix)
    : pick(SESSION_WORKSPACE_COPY.answeredPrefix);
  const hoverTitle = answerText
    ? `${questionText} → ${answerText}`
    : questionText;

  return (
    <div
      data-testid={
        isComment
          ? 'work-item-comment-receipt-row'
          : 'work-item-answer-receipt-row'
      }
      className="flex w-full min-w-0"
    >
      <button
        type="button"
        title={hoverTitle}
        disabled={!onOpenDeck}
        onClick={onOpenDeck}
        className="inline-flex max-w-full min-w-0 cursor-pointer items-center gap-1.5 rounded-sm py-0.5 text-left text-sm leading-snug text-muted-foreground transition-colors duration-[120ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default"
      >
        {isComment ? (
          <MessageSquare
            aria-hidden="true"
            className="size-3.5 shrink-0 text-muted-foreground"
            strokeWidth={1.9}
          />
        ) : (
          <Check
            aria-hidden="true"
            className="size-3.5 shrink-0 text-success"
            strokeWidth={2.2}
          />
        )}
        <span className="shrink-0">{prefix}</span>
        {isComment ? (
          <span aria-hidden="true" className="shrink-0">
            ·
          </span>
        ) : null}
        <span className="min-w-0 truncate">{questionText}</span>
      </button>
    </div>
  );
}

/**
 * 会话内命令授权审批条（严格遵守 `.security-surface` 中性面与零 `> 20px` 琥珀铺底规范）：
 * - `pending` 时展示待执行命令、`cwd` 与 `[拒绝]` / `[允许一次]` / `[始终允许]`；
 * - 决策完成后原位收敛为克制单行回执，同时释放上方方案 A 决策卡的 `1–9` 键盘速选。
 */
export function CommandApprovalInlineCard({
  approval,
  onResolve,
}: {
  approval: CommandApprovalEntry;
  onResolve?: (
    approvalId: string,
    decision: Exclude<CommandApprovalStatus, 'pending'>,
  ) => void;
}) {
  const { pick } = useI18n();

  if (approval.status !== 'pending') {
    const isDenied = approval.status === 'denied';
    const receiptPrefix =
      approval.status === 'approved_always'
        ? pick(SESSION_WORKSPACE_COPY.commandAllowedAlwaysReceipt)
        : approval.status === 'approved_once'
          ? pick(SESSION_WORKSPACE_COPY.commandAllowedOnceReceipt)
          : pick(SESSION_WORKSPACE_COPY.commandDeniedReceipt);
    return (
      <div
        data-testid={`command-approval-receipt-${approval.id}`}
        data-approval-status={approval.status}
        className="ello-enter-morph flex min-h-8 w-full min-w-0 items-center gap-2 rounded-md bg-foreground/[0.03] px-3 py-1.5 text-xs text-muted-foreground"
      >
        {isDenied ? (
          <ShieldX
            aria-hidden="true"
            className="size-3.5 shrink-0 text-destructive"
          />
        ) : (
          <ShieldCheck
            aria-hidden="true"
            className="size-3.5 shrink-0 text-success"
          />
        )}
        <span className="shrink-0 font-medium text-foreground">
          {receiptPrefix}
        </span>
        <code className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
          {approval.command}
        </code>
      </div>
    );
  }

  return (
    <section
      aria-label={`${pick(SESSION_WORKSPACE_COPY.commandApprovalTitle)}: ${approval.command}`}
      data-testid={`command-approval-card-${approval.id}`}
      data-approval-status="pending"
      className="security-surface w-full min-w-0 overflow-hidden rounded-lg border border-border shadow-sm"
    >
      <div className="flex flex-wrap items-center gap-2 border-b border-border px-3.5 py-2">
        <span
          aria-hidden="true"
          className="size-[7px] shrink-0 rounded-full bg-warning-dot"
        />
        <span className="text-xs font-semibold text-foreground">
          {pick(SESSION_WORKSPACE_COPY.commandApprovalTitle)}
        </span>
        {approval.riskLevel === 'high' ? (
          <span className="inline-flex h-[18px] items-center rounded-sm bg-warning-surface px-1.5 text-2xs font-medium text-warning">
            {pick(SESSION_WORKSPACE_COPY.commandApprovalHighRisk)}
          </span>
        ) : null}
        <span className="ml-auto max-w-full truncate font-mono text-2xs text-muted-foreground">
          {approval.cwd}
        </span>
      </div>

      <div className="flex flex-col gap-2.5 px-3.5 py-3">
        <div className="flex items-start gap-2 rounded-md border border-border bg-muted px-3 py-2 font-mono text-xs text-foreground">
          <Terminal
            aria-hidden="true"
            className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
          />
          <code
            tabIndex={0}
            className="min-w-0 flex-1 overflow-x-auto whitespace-pre focus-visible:outline-2 focus-visible:outline-ring"
          >
            {approval.command}
          </code>
        </div>

        {approval.reason ? (
          <p className="m-0 text-xs text-muted-foreground">
            {pick(approval.reason)}
          </p>
        ) : null}

        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            data-testid={`command-approval-deny-${approval.id}`}
            onClick={() => {
              onResolve?.(approval.id, 'denied');
            }}
            className="text-destructive hover:bg-destructive/10 hover:text-destructive"
          >
            {pick(SESSION_WORKSPACE_COPY.commandDeny)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            data-testid={`command-approval-always-${approval.id}`}
            onClick={() => {
              onResolve?.(approval.id, 'approved_always');
            }}
          >
            {pick(SESSION_WORKSPACE_COPY.commandApproveAlways)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="default"
            data-testid={`command-approval-once-${approval.id}`}
            onClick={() => {
              onResolve?.(approval.id, 'approved_once');
            }}
          >
            {pick(SESSION_WORKSPACE_COPY.commandApproveOnce)}
          </Button>
        </div>
      </div>
    </section>
  );
}

/** 运行失败显式恢复卡（中性底面 + 左侧 2px 危险细线 + 一键重试）。 */
export function SessionRunErrorBanner({
  id,
  errorCode,
  errorMessage,
  timestamp,
  recovered = false,
  onRetry,
}: {
  id: string;
  errorCode: string;
  errorMessage: string | LocalizedText;
  timestamp?: string;
  recovered?: boolean;
  onRetry?: (id: string) => void;
}) {
  const { pick } = useI18n();

  if (recovered) {
    return (
      <div
        role="status"
        data-testid={`session-run-error-recovered-${id}`}
        className="ello-enter-morph flex min-h-8 w-full items-center gap-2 rounded-md bg-foreground/[0.03] px-3 py-1.5 text-xs text-running"
      >
        <Breathing />
        <span>{pick(SESSION_WORKSPACE_COPY.runErrorRecovered)}</span>
      </div>
    );
  }

  return (
    <div
      role="alert"
      data-testid={`session-run-error-${id}`}
      className="relative w-full min-w-0 overflow-hidden rounded-lg border border-border bg-card py-2.5 pr-3.5 pl-4 text-sm text-foreground"
    >
      <span
        aria-hidden="true"
        className="absolute inset-y-0 left-0 w-0.5 bg-destructive"
      />
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <CircleAlert
            aria-hidden="true"
            className="size-3.5 shrink-0 text-destructive"
          />
          <span className="font-medium text-foreground">
            {pick(SESSION_WORKSPACE_COPY.runErrorHeading)}
          </span>
          <code className="rounded-sm border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
            {errorCode}
          </code>
        </div>
        {timestamp ? (
          <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
            {timestamp}
          </span>
        ) : null}
      </div>

      <p className="mt-1.5 mb-0 text-sm leading-relaxed [overflow-wrap:anywhere] break-words text-muted-foreground">
        {pick(errorMessage)}
      </p>

      {onRetry ? (
        <div className="mt-2.5 flex justify-end">
          <Button
            type="button"
            size="sm"
            variant="outline"
            data-testid={`session-run-error-retry-${id}`}
            onClick={() => {
              onRetry(id);
            }}
          >
            <RotateCcw aria-hidden="true" className="size-3.5" />
            <span>{pick(SESSION_WORKSPACE_COPY.runErrorRetry)}</span>
          </Button>
        </div>
      ) : null}
    </div>
  );
}

/** 全新空白会话的克制起步区（纯 Bot 头像与纯名 + 可点击快捷指令胶囊）。 */
export function EmptySessionStarter({
  botId,
  botName,
  botAvatar,
  prompts,
  onSelectPrompt,
}: {
  botId: string;
  botName: string;
  botAvatar?: string | null;
  prompts: readonly StarterQuickPrompt[];
  onSelectPrompt: (promptText: string) => void;
}) {
  const { pick } = useI18n();
  const cleanName = formatPureBotName(botName);

  return (
    <div
      data-testid="empty-session-starter"
      className="mx-auto my-auto flex w-full max-w-[540px] flex-col items-center gap-5 py-10 text-center"
    >
      <div className="flex flex-col items-center gap-2.5">
        <BotAvatar
          botId={botId}
          avatar={botAvatar}
          name={cleanName}
          size="lg"
          className="size-12 rounded-xl"
        />
        <h2 className="m-0 text-lg font-semibold tracking-[-0.015em] text-foreground">
          {cleanName}
        </h2>
        <p className="m-0 text-sm text-muted-foreground">
          {pick(SESSION_WORKSPACE_COPY.emptyGreeting)}
        </p>
      </div>

      {prompts.length > 0 ? (
        <div
          role="group"
          aria-label={pick(SESSION_WORKSPACE_COPY.emptyPromptsLabel)}
          className="grid w-full grid-cols-1 gap-2 sm:grid-cols-2"
        >
          {prompts.map((item) => {
            const promptText = pick(item.prompt);
            return (
              <button
                key={item.id}
                type="button"
                data-testid={`starter-prompt-${item.id}`}
                onClick={() => {
                  onSelectPrompt(promptText);
                }}
                className="ello-press-subtle flex min-w-0 cursor-pointer items-center gap-2 rounded-lg border border-border bg-card px-3 py-2.5 text-left text-xs font-medium text-foreground transition-colors duration-[150ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                <Sparkles
                  aria-hidden="true"
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
                <span className="min-w-0 flex-1 truncate">
                  {pick(item.label)}
                </span>
              </button>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}
