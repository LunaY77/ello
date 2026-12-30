import { Check, Pencil, ShieldAlert } from 'lucide-react';
import { useMemo } from 'react';

import { actionView, BASH_DEFAULT_TIMEOUT } from '../../model/action';
import {
  extractMemoryCandidateFromInbox,
  formatMemorySourceTrustLabel,
} from '../../model/memory-candidate';
import {
  extractSoulEditProposalFromInbox,
  parseUnifiedDiffLines,
} from '../../model/soul-edit';
import { approvalArgumentsOf, approvalToolOf } from '../../model/status';

import { stripLeadingAtPrefix, type DeckItem } from './deck-types';

import { BotAvatar } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import type { InboxItem } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface DeckInboxBodyProps {
  readonly item: DeckItem;
  readonly inboxItem: InboxItem;
  /** `memory_candidate` 内联编辑开关态与正文草稿（点击底栏「晋升写入记忆 ↵」时随 `decision: 'edit_accept'` 提交）。 */
  readonly memoryEditing?: boolean;
  readonly memoryDraftBody?: string;
  readonly onMemoryEditingChange?: (editing: boolean) => void;
  readonly onMemoryDraftBodyChange?: (body: string) => void;
}

function readStr(
  obj: Record<string, unknown> | null | undefined,
  key: string,
): string | null {
  if (!obj || !Object.hasOwn(obj, key)) return null;
  const val = obj[key];
  return typeof val === 'string' && val.trim().length > 0 ? val.trim() : null;
}

function readStrArray(
  obj: Record<string, unknown> | null | undefined,
  key: string,
): string[] {
  if (!obj || !Object.hasOwn(obj, key)) return [];
  const val = obj[key];
  if (!Array.isArray(val)) return [];
  return val
    .filter((entry): entry is string => typeof entry === 'string')
    .map((s) => s.trim())
    .filter(Boolean);
}

function formatPermModeLabel(rawPerm: string | null, isEn: boolean): string {
  switch (rawPerm) {
    case 'inherit':
    case null:
    case '':
      return isEn ? 'Inherit global default' : '继承全局默认权限';
    case 'ask':
      return isEn ? 'Ask every time' : '每次询问';
    case 'accept_edits':
      return isEn ? 'Accept edits' : '自动改文件';
    case 'smart_auto':
      return isEn ? 'Smart auto' : '智能自动';
    case 'full_access':
      return isEn ? 'Full access' : '完全权限';
    default:
      return rawPerm;
  }
}

/**
 * 全局一叠左栏中部滚动区承接 5 类非 `choice` 阻塞卡（`cmd`、`bot_offer`、`soul_edit`、`memory_candidate`、`fail`）：
 * - 严禁在卡片正文半腰摆放任何主/次决策按钮（全部统一锚定于左栏 Sticky 底栏右下角）；
 * - 严禁修改 `ApprovalCallCard.tsx`，`cmd` 在本组件内以 `.security-surface` 中性纯底独立呈现；
 * - 全部 Diff 行强制 `whitespace-pre-wrap break-words` 软折行，行内代码整词自然换行。
 */
export function DeckInboxBody({
  item,
  inboxItem,
  memoryEditing = false,
  memoryDraftBody,
  onMemoryEditingChange,
  onMemoryDraftBodyChange,
}: DeckInboxBodyProps) {
  const { locale, pick } = useI18n();
  const isEn = locale === 'en';
  const payload = useMemo(
    () =>
      typeof inboxItem.payload === 'object'
        ? (inboxItem.payload as Record<string, unknown>)
        : {},
    [inboxItem.payload],
  );

  // ---- C2: cmd（高危命令人工授权） ----
  if (inboxItem.kind === 'cmd') {
    const toolName = approvalToolOf(inboxItem) || 'bash';
    const rawArgs = approvalArgumentsOf(inboxItem);
    const parsedAction = actionView(toolName, rawArgs, locale);
    const commandText =
      (parsedAction.kind === 'bash' ? parsedAction.command : null) ??
      readStr(payload, 'command') ??
      readStr(payload, 'cmd') ??
      (rawArgs || inboxItem.summary || inboxItem.title);
    const timeoutSec =
      parsedAction.kind === 'bash' && parsedAction.timeout !== null
        ? parsedAction.timeout
        : BASH_DEFAULT_TIMEOUT;
    const cwd = readStr(payload, 'cwd') ?? readStr(payload, 'workdir');
    const riskNote =
      readStr(payload, 'risk_note') ??
      readStr(payload, 'reason') ??
      (inboxItem.summary && inboxItem.summary !== commandText
        ? inboxItem.summary
        : null);

    return (
      <div className="flex min-w-0 flex-col gap-3.5">
        <div
          data-testid="deck-security-card"
          data-security-surface="true"
          className="security-surface overflow-hidden rounded-[var(--radius-paper)] border border-[var(--sec-border)] bg-[var(--sec-surface)] text-[var(--sec-fg)]"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-3.5 py-2.5">
            <span className="inline-flex items-center gap-2 text-xs font-semibold text-[var(--sec-fg)]">
              <span
                aria-hidden="true"
                className="size-[7px] shrink-0 rounded-full bg-warning-dot"
              />
              <span>
                {pick({
                  zh: '高危命令人工授权',
                  en: 'High-risk command authorization',
                })}
              </span>
            </span>
            <span className="text-xs text-[var(--sec-muted)] tabular-nums">
              {pick({
                zh: `批准后执行超时上限 ${timeoutSec}s`,
                en: `Timeout limit ${timeoutSec}s after approval`,
              })}
            </span>
          </div>

          <pre
            data-testid="deck-cmd-block"
            className="m-3 overflow-x-auto rounded-[var(--radius-sm)] border border-border-subtle bg-[var(--sec-code-bg)] px-3 py-2.5 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap text-[var(--sec-fg)]"
          >
            {commandText}
          </pre>

          {cwd || riskNote ? (
            <div className="flex flex-col gap-1 px-3.5 pb-3 text-xs text-[var(--sec-muted)]">
              {cwd ? (
                <div className="break-words">
                  <span>{pick({ zh: '工作目录：', en: 'Working dir: ' })}</span>
                  <code className="rounded-[var(--radius-sm)] bg-muted px-1.5 py-0.5 font-mono text-xs [overflow-wrap:break-word] [word-break:normal] text-foreground">
                    {cwd}
                  </code>
                </div>
              ) : null}
              {riskNote ? (
                <div className="break-words">
                  <span>{pick({ zh: '影响范围：', en: 'Impact: ' })}</span>
                  <span>{riskNote}</span>
                </div>
              ) : null}
            </div>
          ) : null}
        </div>

        <dl className="grid grid-cols-[64px_minmax(0,1fr)] gap-2 border-t border-border-subtle pt-2.5 text-xs">
          <dt className="text-muted-foreground">
            {pick({ zh: '权限策略', en: 'Policy' })}
          </dt>
          <dd className="min-w-0 break-words text-foreground">
            {pick({
              zh: '该操作属于需人工确认的写盘或命令执行动作，挂起等待你放行。',
              en: 'This action requires human approval before execution.',
            })}
          </dd>
        </dl>
      </div>
    );
  }

  // ---- C3: bot_offer（新建 Bot 提议） ----
  if (inboxItem.kind === 'bot_offer') {
    const proposal =
      typeof payload.proposal === 'object' && payload.proposal !== null
        ? (payload.proposal as Record<string, unknown>)
        : payload;
    const proposedName = stripLeadingAtPrefix(
      readStr(proposal, 'name') ?? readStr(payload, 'name') ?? inboxItem.title,
    );
    const proposedRole =
      readStr(proposal, 'role') ??
      readStr(payload, 'role') ??
      inboxItem.summary;
    const proposedAvatar =
      readStr(proposal, 'avatar_ref') ?? readStr(payload, 'avatar_ref');
    const proposedFolder =
      readStr(proposal, 'folder_name') ??
      readStr(payload, 'folder_name') ??
      pick({ zh: '未分组', en: 'Ungrouped' });
    const proposedModel =
      readStr(proposal, 'default_model') ??
      readStr(proposal, 'default_harness_id') ??
      pick({ zh: '默认模型', en: 'Default model' });
    const proposedPerm = formatPermModeLabel(
      readStr(proposal, 'default_permission_mode'),
      isEn,
    );
    const skills = readStrArray(proposal, 'allowed_skills');
    const purpose =
      readStr(payload, 'reason') ??
      readStr(proposal, 'initial_soul') ??
      inboxItem.summary;

    return (
      <div className="flex min-w-0 flex-col gap-3.5">
        <div
          data-testid="deck-bot-offer-card"
          className="flex flex-col gap-3 rounded-[var(--radius-paper)] border border-border bg-card p-3.5"
        >
          <div className="flex items-center gap-3">
            <BotAvatar
              botId={proposedName || inboxItem.id}
              avatar={proposedAvatar}
              name={proposedName}
              size="md"
              className="size-10 shrink-0 rounded-[var(--radius-paper)]"
            />
            <div className="min-w-0 flex-1">
              <div className="truncate text-base font-semibold text-foreground">
                {proposedName}
              </div>
              {proposedRole ? (
                <div className="truncate text-xs text-muted-foreground">
                  {proposedRole}
                </div>
              ) : null}
            </div>
          </div>

          <dl className="flex flex-col gap-2 border-t border-border-subtle pt-2.5 text-xs">
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '所属分组', en: 'Folder' })}
              </dt>
              <dd className="font-medium text-foreground">{proposedFolder}</dd>
            </div>
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '推理模型', en: 'Model' })}
              </dt>
              <dd className="font-medium text-foreground">{proposedModel}</dd>
            </div>
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '执行权限', en: 'Permission' })}
              </dt>
              <dd className="font-medium text-foreground">{proposedPerm}</dd>
            </div>
            {skills.length > 0 ? (
              <div className="flex items-center justify-between gap-3">
                <dt className="text-muted-foreground">
                  {pick({ zh: '预装技能', en: 'Skills' })}
                </dt>
                <dd className="truncate font-mono text-xs font-medium text-foreground">
                  {skills.join(' · ')}
                </dd>
              </div>
            ) : null}
          </dl>
        </div>

        {purpose ? (
          <dl className="grid grid-cols-[64px_minmax(0,1fr)] gap-2 border-t border-border-subtle pt-2.5 text-xs">
            <dt className="text-muted-foreground">
              {pick({ zh: '建制目的', en: 'Purpose' })}
            </dt>
            <dd className="min-w-0 break-words whitespace-pre-wrap text-foreground">
              {purpose}
            </dd>
          </dl>
        ) : null}
      </div>
    );
  }

  // ---- C4: soul_edit（人设更新提案 + 软折行 Unified Diff） ----
  if (inboxItem.kind === 'soul_edit') {
    const proposal = extractSoulEditProposalFromInbox(inboxItem);
    const diffLines = parseUnifiedDiffLines(proposal.unifiedDiff);

    return (
      <div className="flex min-w-0 flex-col gap-3">
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          <span>
            {pick({ zh: '变更文件：', en: 'Target file: ' })}
            <code className="rounded-[var(--radius-sm)] bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
              SOUL.md
            </code>
          </span>
          <span className="inline-flex h-5 items-center rounded-full bg-[var(--success-pill-bg)] px-2 font-mono text-xs font-medium text-success tabular-nums">
            +{proposal.addedLines} / -{proposal.removedLines}
          </span>
        </div>

        {proposal.reason ? (
          <p className="m-0 text-xs leading-relaxed break-words text-muted-foreground">
            {proposal.reason}
          </p>
        ) : null}

        <div
          data-testid="deck-soul-diff-box"
          className="overflow-hidden rounded-[var(--radius-sm)] border border-border bg-[var(--sec-code-bg)] py-1 font-mono text-xs leading-relaxed tabular-nums"
        >
          {diffLines.length === 0 ? (
            <div className="px-3 py-2 text-muted-foreground">
              {pick({ zh: '暂无差异内容', en: 'No diff content' })}
            </div>
          ) : (
            diffLines.map((line, index) => {
              if (line.kind === 'hunk') {
                return (
                  <div
                    key={`h-${index}`}
                    className="bg-muted/50 px-2.5 py-0.5 text-2xs break-words whitespace-pre-wrap text-muted-foreground"
                  >
                    {line.text}
                  </div>
                );
              }
              const lineNum =
                line.kind === 'del'
                  ? line.oldLine
                  : (line.newLine ?? line.oldLine);
              return (
                <div
                  key={`l-${index}`}
                  data-diff-kind={line.kind}
                  className={cn(
                    'flex min-w-0 items-baseline',
                    line.kind === 'add' &&
                      'bg-[var(--diff-add-bg)] text-[var(--diff-add-fg)]',
                    line.kind === 'del' &&
                      'bg-[var(--diff-del-bg)] text-[var(--diff-del-fg)]',
                    line.kind === 'context' && 'text-muted-foreground',
                  )}
                >
                  <span
                    aria-hidden="true"
                    className="w-8 shrink-0 px-1.5 text-right text-2xs select-none"
                  >
                    {lineNum ?? ''}
                  </span>
                  <span
                    aria-hidden="true"
                    className="w-4 shrink-0 text-center select-none"
                  >
                    {line.marker}
                  </span>
                  <span className="min-w-0 flex-1 pr-2.5 break-words whitespace-pre-wrap">
                    {line.text}
                  </span>
                </div>
              );
            })
          )}
        </div>

        <dl className="grid grid-cols-[64px_minmax(0,1fr)] gap-2 border-t border-border-subtle pt-2.5 text-xs">
          <dt className="text-muted-foreground">
            {pick({ zh: '并发保护', en: 'Concurrency' })}
          </dt>
          <dd className="min-w-0 break-words text-foreground">
            {pick({
              zh: '乐观锁版本校验通过，应用后立即写入人设并生效。',
              en: 'Optimistic revision check active; applies immediately upon approval.',
            })}
          </dd>
        </dl>
      </div>
    );
  }

  // ---- C5: memory_candidate（长期记忆晋升提案） ----
  if (inboxItem.kind === 'memory_candidate') {
    const candidate = extractMemoryCandidateFromInbox(inboxItem, {
      botName: item.bot.name,
    });
    const trust = formatMemorySourceTrustLabel(candidate.source);
    const scopeLabel =
      candidate.scope === 'project'
        ? pick({
            zh: `项目记忆${candidate.projectName ? ` (${candidate.projectName})` : ''}`,
            en: `Project memory${candidate.projectName ? ` (${candidate.projectName})` : ''}`,
          })
        : pick({
            zh: `Bot 记忆 (${candidate.botName})`,
            en: `Bot memory (${candidate.botName})`,
          });
    const bodyValue = memoryDraftBody ?? candidate.proposedBody;

    return (
      <div className="flex min-w-0 flex-col gap-3.5">
        <div
          data-testid="deck-memory-card"
          className="flex flex-col gap-2.5 rounded-[var(--radius-paper)] border border-border bg-card p-3.5"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <code className="rounded-[var(--radius-sm)] bg-muted px-2 py-0.5 font-mono text-sm font-semibold [overflow-wrap:break-word] [word-break:normal] text-foreground">
              {candidate.topicName.endsWith('.md')
                ? candidate.topicName
                : `${candidate.topicName}.md`}
            </code>
            <span
              className={cn(
                'inline-flex h-5 items-center gap-1 rounded-full px-2 text-xs font-medium',
                trust.untrusted
                  ? 'bg-[var(--destructive-pill-bg)] text-destructive'
                  : 'bg-[var(--success-pill-bg)] text-success',
              )}
            >
              {trust.untrusted ? (
                <ShieldAlert aria-hidden="true" className="size-3 shrink-0" />
              ) : (
                <Check aria-hidden="true" className="size-3 shrink-0" />
              )}
              <span>
                {trust.untrusted
                  ? pick(trust.label)
                  : pick({
                      zh: '四道防毒化护栏通过',
                      en: 'Poisoning guardrails passed',
                    })}
              </span>
            </span>
          </div>

          <dl className="flex flex-col gap-1.5 border-y border-border-subtle py-2 text-xs">
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '作用域', en: 'Scope' })}
              </dt>
              <dd className="font-medium text-foreground">{scopeLabel}</dd>
            </div>
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '记忆类型', en: 'Type' })}
              </dt>
              <dd className="font-medium text-foreground">
                {candidate.memoryType}
              </dd>
            </div>
          </dl>

          {memoryEditing ? (
            <textarea
              data-testid="deck-memory-editor"
              aria-label={pick({
                zh: '编辑待晋升记忆正文',
                en: 'Edit memory candidate body',
              })}
              rows={5}
              value={bodyValue}
              onChange={(event) => {
                onMemoryDraftBodyChange?.(event.target.value);
              }}
              className="w-full resize-y rounded-[var(--radius-sm)] border border-border bg-paper px-3 py-2 font-mono text-xs leading-relaxed text-foreground outline-none focus:border-ring"
            />
          ) : (
            <div
              data-testid="deck-memory-preview"
              className="rounded-[var(--radius-sm)] border border-border-subtle bg-paper px-3 py-2.5 text-sm leading-relaxed break-words whitespace-pre-wrap text-foreground"
            >
              {candidate.proposedBody}
            </div>
          )}

          <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
            <span className="inline-flex items-center gap-1.5">
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-success"
              />
              <span>
                {pick({
                  zh: '写入后自动同步 FTS5 索引并按需增量注入',
                  en: 'Synced to FTS5 index for on-demand delta recall',
                })}
              </span>
            </span>
            {onMemoryEditingChange ? (
              <button
                type="button"
                data-testid="deck-memory-edit-toggle"
                onClick={() => {
                  onMemoryEditingChange(!memoryEditing);
                }}
                className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] px-1.5 py-0.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
              >
                <Pencil aria-hidden="true" className="size-3" />
                <span>
                  {memoryEditing
                    ? pick({ zh: '完成编辑', en: 'Done editing' })
                    : pick({ zh: '微调正文', en: 'Edit text' })}
                </span>
              </button>
            ) : null}
          </div>
        </div>

        <dl className="grid grid-cols-[64px_minmax(0,1fr)] gap-2 border-t border-border-subtle pt-2.5 text-xs">
          <dt className="text-muted-foreground">
            {pick({ zh: '护栏结论', en: 'Guardrails' })}
          </dt>
          <dd className="min-w-0 break-words text-foreground">
            {pick({
              zh: '非一次性指令 · 无敏感凭据 · FTS5 语义去重通过。',
              en: 'Non-ephemeral · no secret credentials · FTS5 dedup passed.',
            })}
          </dd>
        </dl>
      </div>
    );
  }

  // ---- C6: fail（执行/自动化异常确认） ----
  const errorCode =
    readStr(payload, 'error_code') ??
    readStr(payload, 'code') ??
    'harness.execution_failed';
  const httpStatus = readStr(payload, 'http_status');
  const ruleName =
    readStr(payload, 'automation_name') ??
    readStr(payload, 'rule_name') ??
    item.title;
  const failSummary =
    readStr(payload, 'error') ??
    readStr(payload, 'detail') ??
    readStr(payload, 'message') ??
    inboxItem.summary;
  const recoveryHint =
    readStr(payload, 'recovery_hint') ??
    pick({
      zh: '点击右下角「重试运行」可立即补跑本轮任务，或「标记已知晓」关闭本次告警。',
      en: 'Use Retry run below to rerun immediately, or Acknowledge to dismiss this alert.',
    });

  return (
    <div className="flex min-w-0 flex-col gap-3.5">
      <div
        data-testid="deck-fail-card"
        data-security-surface="true"
        className="security-surface overflow-hidden rounded-[var(--radius-paper)] border border-[var(--sec-border)] bg-[var(--sec-surface)] text-[var(--sec-fg)]"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-3.5 py-2.5">
          <span className="inline-flex items-center gap-2 text-xs font-semibold text-[var(--sec-fg)]">
            <span
              aria-hidden="true"
              className="size-[7px] shrink-0 rounded-full bg-destructive"
            />
            <span>
              {pick({
                zh: '自动化 / 执行失败',
                en: 'Execution failure',
              })}
            </span>
          </span>
          {httpStatus ? (
            <span className="inline-flex h-5 items-center rounded-[var(--radius-sm)] bg-[var(--destructive-pill-bg)] px-2 font-mono text-xs font-medium text-destructive">
              {httpStatus}
            </span>
          ) : null}
        </div>

        <div className="flex flex-col gap-2.5 p-3.5">
          <dl className="flex flex-col gap-1.5 text-xs">
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '错误码', en: 'Error code' })}
              </dt>
              <dd>
                <code className="rounded-[var(--radius-sm)] bg-muted px-1.5 py-0.5 font-mono text-xs [overflow-wrap:break-word] [word-break:normal] text-foreground">
                  {errorCode}
                </code>
              </dd>
            </div>
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted-foreground">
                {pick({ zh: '关联规则', en: 'Rule' })}
              </dt>
              <dd className="truncate font-medium text-foreground">
                {ruleName}
              </dd>
            </div>
          </dl>

          {failSummary ? (
            <div className="rounded-[var(--radius-sm)] border border-border-subtle bg-[var(--sec-code-bg)] px-3 py-2.5 text-sm leading-relaxed break-words whitespace-pre-wrap text-[var(--sec-fg)]">
              {failSummary}
            </div>
          ) : null}
        </div>
      </div>

      <dl className="grid grid-cols-[64px_minmax(0,1fr)] gap-2 border-t border-border-subtle pt-2.5 text-xs">
        <dt className="text-muted-foreground">
          {pick({ zh: '恢复建议', en: 'Recovery' })}
        </dt>
        <dd className="min-w-0 break-words text-foreground">{recoveryHint}</dd>
      </dl>
    </div>
  );
}
