import {
  AlertCircle,
  ArrowUp,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronUp,
  CornerDownRight,
  FileText,
  GitBranch,
  Loader2,
  Square,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';

import {
  formatDelegationElapsed,
  formatDiffStatBadge,
  isImeComposingKeyboardEvent,
  normalizeDelegationStatus,
  stripLeadingAtPrefix,
} from './live-delegation-helpers';
import type {
  DelegatedSessionPeekPaneProps,
  DelegationStatus,
} from './live-delegation-types';

import { BotAvatar } from '@/components/bot-avatar';
import { useRedesignI18n } from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

function PeekStatusBadge({
  status,
  elapsedText,
}: {
  status: DelegationStatus;
  elapsedText: string;
}) {
  const { pick } = useRedesignI18n();

  if (status === 'running') {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-running tabular-nums">
        <Loader2
          aria-hidden="true"
          className="size-3 shrink-0 animate-progress-spin"
        />
        <span>
          {pick({
            zh: `运行中 · ${elapsedText}`,
            en: `Running · ${elapsedText}`,
          })}
        </span>
      </span>
    );
  }

  if (status === 'needs_you') {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-warning tabular-nums">
        <span
          aria-hidden="true"
          className="size-1.5 shrink-0 rounded-full bg-warning-dot"
        />
        <span>
          {pick({
            zh: `等待确认 · ${elapsedText}`,
            en: `Needs you · ${elapsedText}`,
          })}
        </span>
      </span>
    );
  }

  if (status === 'failed') {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-destructive tabular-nums">
        <AlertCircle aria-hidden="true" className="size-3 shrink-0" />
        <span>
          {pick({
            zh: `执行失败 · ${elapsedText}`,
            en: `Failed · ${elapsedText}`,
          })}
        </span>
      </span>
    );
  }

  return (
    <span className="inline-flex shrink-0 items-center gap-1.5 font-medium text-success tabular-nums">
      <Check aria-hidden="true" className="size-3 shrink-0" strokeWidth={2.4} />
      <span>
        {pick({
          zh: `已完成 · ${elapsedText}`,
          en: `Done · ${elapsedText}`,
        })}
      </span>
    </span>
  );
}

/**
 * 右侧分屏实时围观面板（`DelegatedSessionPeekPane`）：
 * - 用户在主会话底部清单点选某队友「分屏围观」后于右侧并排滑出，绝不离开主控对话；
 * - 顶部呈现归属队友头像 + 纯名 + 任务标题 +「完整会话 ↗」与「×」关闭钮，支持传入 `peers` 快速切台；
 * - 中区实时展示委派来源折叠条（仅纯文本无主控头像）、已完成工具步骤、助手实时叙述、待确认决策卡
 *   （中性底面 + `6px` 琥珀微点，零大面积琥珀铺底）、实时终端流块与 Diff 改动统计；
 * - 底部提供独立纯净输入框，支持对被委派队友直接发消息或运行中 `↳ 插队` / `■ 停止`。
 */
export function DelegatedSessionPeekPane({
  delegation,
  peers,
  onSelectPeer,
  onOpenFullSession,
  onClose,
  onSendSteer,
  onStopDelegation,
  onResolveDecision,
  onReviewDecision,
  resolvingDecision = false,
  sendingSteer = false,
  stopping = false,
  className,
}: DelegatedSessionPeekPaneProps) {
  const { pick } = useRedesignI18n();
  const [expandedBriefIds, setExpandedBriefIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [draftByDelegationId, setDraftByDelegationId] = useState<
    Map<string, string>
  >(() => new Map());
  const switcherRef = useRef<HTMLDivElement>(null);
  const [switcherFade, setSwitcherFade] = useState<{
    left: boolean;
    right: boolean;
  }>({ left: false, right: false });

  const syncSwitcherFade = useCallback(() => {
    const el = switcherRef.current;
    if (!el) return;
    const maxScrollLeft = el.scrollWidth - el.clientWidth;
    const nextLeft = el.scrollLeft > 2;
    const nextRight = maxScrollLeft > 2 && el.scrollLeft < maxScrollLeft - 2;
    setSwitcherFade((prev) =>
      prev.left === nextLeft && prev.right === nextRight
        ? prev
        : { left: nextLeft, right: nextRight },
    );
  }, []);

  useEffect(() => {
    const el = switcherRef.current;
    if (!el) return;
    syncSwitcherFade();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      syncSwitcherFade();
    });
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, [peers?.length, syncSwitcherFade]);

  const briefExpanded = expandedBriefIds.has(delegation.id);
  const draft = draftByDelegationId.get(delegation.id) ?? '';

  const status = normalizeDelegationStatus(delegation.status);
  const pureBotName =
    stripLeadingAtPrefix(delegation.botName) ||
    pick({ zh: '协作者', en: 'Teammate' });
  const pureOriginName =
    stripLeadingAtPrefix(delegation.originBotName) ||
    pick({ zh: '主控', en: 'Lead' });
  const elapsedText = formatDelegationElapsed(delegation.elapsedSeconds);
  const trimmedDraft = draft.trim();
  const diffBadge = delegation.diffStats
    ? formatDiffStatBadge(delegation.diffStats)
    : null;

  const diffFilesSummary = (() => {
    const stats = delegation.diffStats;
    if (!stats) return null;
    if (stats.summaryLabel) return stats.summaryLabel;
    if (
      typeof stats.filesChangedCount === 'number' &&
      Number.isFinite(stats.filesChangedCount) &&
      stats.filesChangedCount > 0
    ) {
      const count = Math.floor(stats.filesChangedCount);
      return count === 1
        ? pick({ zh: '1 个文件已修改', en: '1 file changed' })
        : pick({
            zh: `${count} 个文件已修改`,
            en: `${count} files changed`,
          });
    }
    return null;
  })();

  const steerPlaceholder = pick({
    zh: `给 ${pureBotName} 补充一句或纠偏…`,
    en: `Steer or message ${pureBotName}…`,
  });

  const handleSubmitSteer = () => {
    if (!trimmedDraft || sendingSteer) return;
    onSendSteer?.(delegation, trimmedDraft);
    setDraftByDelegationId((prev) => {
      const next = new Map(prev);
      next.delete(delegation.id);
      return next;
    });
  };

  const handleInputKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (isImeComposingKeyboardEvent(event)) return;
    if (event.repeat) return;
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault();
      handleSubmitSteer();
    }
  };

  const fullSessionLabel = pick({ zh: '完整会话', en: 'Full chat' });
  const closeLabel = pick({ zh: '关闭分屏围观', en: 'Close live peek' });
  const stopLabel = pick({
    zh: `停止 ${pureBotName}`,
    en: `Stop ${pureBotName}`,
  });

  return (
    <section
      aria-label={pick({
        zh: `${pureBotName} 实时围观面板`,
        en: `${pureBotName} live peek panel`,
      })}
      data-testid="delegated-session-peek-pane"
      data-delegation-id={delegation.id}
      data-delegation-status={status}
      className={cn(
        'flex h-full min-h-0 min-w-0 flex-col overflow-hidden rounded-[var(--radius-paper)] border border-border-subtle bg-paper text-foreground shadow-paper-lift',
        className,
      )}
    >
      {/* 顶栏：归属队友头像 + 纯名 + 任务标题 + 完整会话 ↗ + × 关闭 */}
      <header className="flex min-h-10 shrink-0 items-center gap-2 border-b border-border-subtle px-3 py-1.5">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <BotAvatar
            botId={delegation.botId}
            avatar={delegation.botAvatar}
            name={pureBotName}
            size="xs"
          />
          <span
            data-testid="peek-pane-bot-name"
            className="shrink-0 text-xs font-semibold text-foreground"
          >
            {pureBotName}
          </span>
          <span
            aria-hidden="true"
            className="shrink-0 text-2xs text-muted-foreground"
          >
            ·
          </span>
          <span className="min-w-0 truncate text-xs text-foreground">
            {delegation.title}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          {onOpenFullSession && (
            <button
              type="button"
              data-testid="peek-pane-full-session-btn"
              onClick={() => {
                onOpenFullSession(delegation);
              }}
              className="ello-press inline-flex h-6.5 cursor-pointer items-center gap-1 rounded-sm px-2 text-2xs font-medium whitespace-nowrap text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>{fullSessionLabel}</span>
              <ArrowUpRight aria-hidden="true" className="size-3" />
            </button>
          )}
          {onClose && (
            <button
              type="button"
              data-testid="peek-pane-close-btn"
              aria-label={closeLabel}
              title={closeLabel}
              onClick={onClose}
              className="ello-press inline-grid size-6.5 cursor-pointer place-items-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <X aria-hidden="true" className="size-3.5" />
            </button>
          )}
        </div>
      </header>

      {/* 可选多队友快速切台条（传入 2+ 路委派且提供切换回调时显示，窄宽时两侧平滑渐隐避免半截硬裁） */}
      {peers && peers.length > 1 && onSelectPeer && (
        <div className="relative shrink-0 border-b border-border-subtle bg-card">
          <div
            ref={switcherRef}
            role="group"
            aria-label={pick({
              zh: '切换围观队友',
              en: 'Switch peeked teammate',
            })}
            data-testid="peek-pane-peer-switcher"
            onScroll={syncSwitcherFade}
            className="flex items-center gap-1.5 overflow-x-auto px-3 py-1.5"
          >
            {peers.map((peer) => {
              const peerStatus = normalizeDelegationStatus(peer.status);
              const peerName =
                stripLeadingAtPrefix(peer.botName) ||
                pick({ zh: '协作者', en: 'Teammate' });
              const selected = peer.id === delegation.id;
              return (
                <button
                  key={peer.id}
                  type="button"
                  aria-pressed={selected}
                  data-testid={`peek-pane-switch-${peer.id}`}
                  onClick={() => {
                    onSelectPeer(peer);
                  }}
                  className={cn(
                    'ello-press-subtle inline-flex h-7 shrink-0 cursor-pointer items-center gap-1.5 rounded-md border px-2 text-2xs font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                    selected
                      ? 'border-border bg-paper text-foreground shadow-sm'
                      : 'border-transparent bg-transparent text-muted-foreground hover:bg-accent/70 hover:text-foreground',
                  )}
                >
                  <BotAvatar
                    botId={peer.botId}
                    avatar={peer.botAvatar}
                    name={peerName}
                    size="2xs"
                  />
                  <span>{peerName}</span>
                  {peerStatus === 'running' ? (
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 rounded-full bg-running"
                    />
                  ) : peerStatus === 'needs_you' ? (
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 rounded-full bg-warning-dot"
                    />
                  ) : peerStatus === 'failed' ? (
                    <span
                      aria-hidden="true"
                      className="size-1.5 shrink-0 rounded-full bg-destructive"
                    />
                  ) : (
                    <Check
                      aria-hidden="true"
                      className="size-3 shrink-0 text-success"
                      strokeWidth={2.4}
                    />
                  )}
                </button>
              );
            })}
          </div>
          {switcherFade.left && (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-y-0 left-0 w-6 bg-gradient-to-r from-card to-transparent"
            />
          )}
          {switcherFade.right && (
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-y-0 right-0 w-6 bg-gradient-to-l from-card to-transparent"
            />
          )}
        </div>
      )}

      {/* 上下文元信息条：委派来源纯文本 + 分支标签 + 状态与等宽耗时 */}
      <div className="flex min-h-9 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-border-subtle px-3.5 py-1.5 text-2xs text-muted-foreground">
        <span className="shrink-0">
          {pick({
            zh: `来自 ${pureOriginName} 的委派`,
            en: `Delegated by ${pureOriginName}`,
          })}
        </span>
        {delegation.branch && (
          <span className="inline-flex max-w-[240px] min-w-0 items-center gap-1 rounded-xs bg-paper-inset px-1.5 py-0.5 font-mono text-2xs text-muted-foreground">
            <GitBranch aria-hidden="true" className="size-3 shrink-0" />
            <span className="min-w-0 truncate">{delegation.branch}</span>
          </span>
        )}
        <div className="ml-auto">
          <PeekStatusBadge status={status} elapsedText={elapsedText} />
        </div>
      </div>

      {/* 中间实时可滚动工作流区域 */}
      <div
        data-testid="peek-pane-stream"
        className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain px-4 py-3.5"
      >
        {/* 顶部折叠委派来源简报（零来源头像，点击可展开/收起全文） */}
        {delegation.brief && (
          <button
            type="button"
            data-testid="peek-pane-brief-toggle"
            aria-expanded={briefExpanded}
            onClick={() => {
              setExpandedBriefIds((prev) => {
                const next = new Set(prev);
                if (next.has(delegation.id)) {
                  next.delete(delegation.id);
                } else {
                  next.add(delegation.id);
                }
                return next;
              });
            }}
            className="flex w-full min-w-0 cursor-pointer items-start gap-2 rounded-md border border-border-subtle bg-card px-2.5 py-2 text-left text-xs text-muted-foreground transition-colors hover:bg-accent/50 focus-visible:outline-2 focus-visible:outline-ring"
          >
            <FileText
              aria-hidden="true"
              className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
            />
            <span
              className={cn(
                'min-w-0 flex-1',
                briefExpanded ? 'break-words whitespace-pre-wrap' : 'truncate',
              )}
            >
              {pick({
                zh: `来自 ${pureOriginName} · ${delegation.brief}`,
                en: `From ${pureOriginName} · ${delegation.brief}`,
              })}
            </span>
            <span aria-hidden="true" className="mt-0.5 shrink-0">
              {briefExpanded ? (
                <ChevronUp className="size-3.5" />
              ) : (
                <ChevronDown className="size-3.5" />
              )}
            </span>
          </button>
        )}

        {/* 工具步骤折叠摘要行 */}
        {delegation.steps && delegation.steps.length > 0 && (
          <div className="flex flex-col gap-2">
            {delegation.steps.map((step) => {
              const stepStatus = step.status ?? 'completed';
              return (
                <div
                  key={step.id}
                  className="flex min-w-0 items-center gap-2 text-xs text-muted-foreground"
                >
                  {stepStatus === 'running' ? (
                    <Loader2
                      aria-hidden="true"
                      className="size-3.5 shrink-0 animate-progress-spin text-running"
                    />
                  ) : stepStatus === 'failed' ? (
                    <AlertCircle
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-destructive"
                    />
                  ) : (
                    <Check
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-success"
                      strokeWidth={2.4}
                    />
                  )}
                  <span className="min-w-0 flex-1 truncate">{step.label}</span>
                  {step.fileName && (
                    <span className="inline-flex max-w-[40%] min-w-0 shrink items-center gap-1 rounded-xs border border-border bg-card px-1.5 py-0.5 font-mono text-2xs text-foreground">
                      <FileText
                        aria-hidden="true"
                        className="size-3 shrink-0"
                      />
                      <span className="min-w-0 truncate">{step.fileName}</span>
                    </span>
                  )}
                  {step.durationLabel && (
                    <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                      {step.durationLabel}
                    </span>
                  )}
                </div>
              );
            })}
          </div>
        )}

        {/* 助手实时叙述文本 */}
        {delegation.narration && (
          <p className="text-sm leading-relaxed break-words text-foreground">
            {delegation.narration}
          </p>
        )}

        {/* 待确认内联决策卡（严格中性底面 + 6px 琥珀点，零 >20px 琥珀铺底） */}
        {status === 'needs_you' && delegation.pendingDecision && (
          <div
            data-testid="peek-pane-decision-card"
            className="overflow-hidden rounded-lg border border-[color-mix(in_srgb,var(--warning-dot)_36%,var(--border))] bg-card"
          >
            <div className="flex items-center gap-2 border-b border-border-subtle px-3 py-2 text-xs">
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
              <span className="font-semibold text-warning">
                {pick({ zh: '等你处理', en: 'Needs you' })}
              </span>
              <span className="ml-auto font-mono text-2xs text-warning tabular-nums">
                {elapsedText}
              </span>
            </div>
            <div className="flex flex-col gap-2 p-3">
              <p className="text-sm font-semibold break-words text-foreground">
                {delegation.pendingDecision.question}
              </p>
              <div className="flex flex-col gap-1.5">
                {delegation.pendingDecision.options.map((option, idx) => (
                  <button
                    key={option.id}
                    type="button"
                    disabled={resolvingDecision}
                    data-testid={`peek-pane-decision-option-${option.id}`}
                    onClick={() => {
                      onResolveDecision?.(delegation, option);
                    }}
                    className="ello-press flex min-h-8 w-full cursor-pointer items-center gap-2 rounded-md border border-border bg-paper px-2.5 py-1.5 text-left text-xs text-foreground transition-colors hover:border-[color-mix(in_srgb,var(--foreground)_32%,var(--border))] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <span className="inline-grid size-4.5 shrink-0 place-items-center rounded-xs border border-border bg-paper-inset font-mono text-2xs text-muted-foreground">
                      {option.shortcutKey ?? String(idx + 1)}
                    </span>
                    <span className="min-w-0 flex-1 break-words">
                      {option.label}
                    </span>
                    {option.recommended && (
                      <span className="shrink-0 text-2xs font-medium text-link">
                        {pick({ zh: '★ 推荐', en: '★ Recommended' })}
                      </span>
                    )}
                  </button>
                ))}
              </div>
            </div>
          </div>
        )}

        {/* 当处于 needs_you 但未透传内联选项时的兜底处理卡片 */}
        {status === 'needs_you' && !delegation.pendingDecision && (
          <div
            data-testid="peek-pane-decision-fallback"
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[color-mix(in_srgb,var(--warning-dot)_36%,var(--border))] bg-card px-3 py-2.5"
          >
            <div className="flex min-w-0 items-center gap-2">
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
              <span className="min-w-0 truncate text-xs font-medium text-foreground">
                {delegation.currentActivity}
              </span>
            </div>
            {onReviewDecision && (
              <button
                type="button"
                data-testid="peek-pane-review-btn"
                onClick={() => {
                  onReviewDecision(delegation);
                }}
                className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center rounded-sm bg-primary px-2.5 text-2xs font-medium text-primary-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                {pick({ zh: '前往处理', en: 'Review now' })}
              </button>
            )}
          </div>
        )}

        {/* 运行中终端 / 工具流输出块与改动统计 */}
        {(delegation.liveCommand ||
          (delegation.liveOutputLines &&
            delegation.liveOutputLines.length > 0)) && (
          <div
            data-testid="peek-pane-live-terminal"
            className="overflow-hidden rounded-lg border border-border bg-paper-inset"
          >
            {delegation.liveCommand && (
              <div className="flex min-h-8 items-center gap-2 border-b border-border-subtle bg-card px-2.5 py-1.5 font-mono text-2xs text-foreground">
                {status === 'running' ? (
                  <Loader2
                    aria-hidden="true"
                    className="size-3 shrink-0 animate-progress-spin text-running"
                  />
                ) : status === 'failed' ? (
                  <AlertCircle
                    aria-hidden="true"
                    className="size-3 shrink-0 text-destructive"
                  />
                ) : (
                  <Check
                    aria-hidden="true"
                    className="size-3 shrink-0 text-success"
                    strokeWidth={2.4}
                  />
                )}
                <span className="min-w-0 flex-1 truncate">
                  {delegation.liveCommand}
                </span>
                <span className="shrink-0 text-muted-foreground tabular-nums">
                  {elapsedText}
                </span>
              </div>
            )}

            {delegation.liveOutputLines &&
              delegation.liveOutputLines.length > 0 && (
                <div
                  tabIndex={0}
                  role="region"
                  aria-label={pick({
                    zh: `${pureBotName} 实时终端输出`,
                    en: `${pureBotName} live terminal output`,
                  })}
                  data-testid="peek-pane-live-terminal-output"
                  className="flex flex-col gap-0.5 overflow-x-auto px-3 py-2 font-mono text-2xs leading-relaxed focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
                >
                  {delegation.liveOutputLines.map((line) => {
                    const lineClass =
                      line.tone === 'muted'
                        ? 'text-muted-foreground'
                        : line.tone === 'success'
                          ? 'text-success'
                          : line.tone === 'running'
                            ? 'text-running'
                            : line.tone === 'error'
                              ? 'text-destructive'
                              : 'text-foreground';
                    return (
                      <span
                        key={line.id}
                        className={cn('whitespace-pre', lineClass)}
                      >
                        {line.text}
                      </span>
                    );
                  })}
                </div>
              )}

            {(diffBadge || diffFilesSummary) && (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle px-3 py-1.5 text-2xs text-muted-foreground">
                {diffBadge && (
                  <span className="inline-flex items-center gap-1.5 font-mono font-medium tabular-nums">
                    <span className="text-diff-add-fg">
                      {diffBadge.addText}
                    </span>
                    {diffBadge.delText && (
                      <span className="text-diff-del-fg">
                        {diffBadge.delText}
                      </span>
                    )}
                  </span>
                )}
                {diffFilesSummary && <span>{diffFilesSummary}</span>}
              </div>
            )}
          </div>
        )}

        {/* 已发出的纠偏 / 补充消息气泡 */}
        {delegation.steerMessages && delegation.steerMessages.length > 0 && (
          <div
            data-testid="peek-pane-steer-messages"
            className="flex flex-col gap-2"
          >
            {delegation.steerMessages.map((msg) => (
              <div
                key={msg.id}
                className="max-w-[86%] self-end rounded-xl rounded-br-xs bg-paper-inset px-3 py-1.5 text-sm break-words text-foreground"
              >
                {msg.text}
              </div>
            ))}
          </div>
        )}
      </div>

      {/* 底部独立纯净输入框：支持直接给被委派队友纠偏插队，无需退回主会话 */}
      <div className="shrink-0 border-t border-border-subtle px-3.5 pt-2 pb-3">
        <div className="flex items-center gap-1.5 rounded-lg border border-border bg-card py-1.5 pr-1.5 pl-3 transition-colors focus-within:border-ring">
          <input
            type="text"
            data-testid="peek-pane-steer-input"
            value={draft}
            onChange={(event) => {
              const nextValue = event.target.value;
              setDraftByDelegationId((prev) => {
                const next = new Map(prev);
                next.set(delegation.id, nextValue);
                return next;
              });
            }}
            onKeyDown={handleInputKeyDown}
            placeholder={steerPlaceholder}
            aria-label={steerPlaceholder}
            className="min-w-0 flex-1 bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground"
          />

          {status === 'running' ? (
            <>
              <button
                type="button"
                data-testid="peek-pane-steer-btn"
                disabled={!trimmedDraft || sendingSteer}
                onClick={handleSubmitSteer}
                className="ello-press inline-flex h-6.5 shrink-0 cursor-pointer items-center gap-1 rounded-sm bg-[color-mix(in_srgb,var(--running)_84%,var(--foreground))] px-2 text-2xs font-medium whitespace-nowrap text-primary-foreground transition-colors hover:bg-running focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45 dark:bg-running dark:text-background"
              >
                <CornerDownRight aria-hidden="true" className="size-3" />
                <span>{pick({ zh: '插队', en: 'Steer' })}</span>
              </button>
              <button
                type="button"
                data-testid="peek-pane-stop-btn"
                disabled={stopping}
                aria-label={stopLabel}
                title={stopLabel}
                onClick={() => {
                  onStopDelegation?.(delegation);
                }}
                className="ello-press inline-grid size-6.5 shrink-0 cursor-pointer place-items-center rounded-sm bg-[color-mix(in_srgb,var(--destructive)_12%,transparent)] text-destructive transition-colors hover:bg-[color-mix(in_srgb,var(--destructive)_20%,transparent)] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45"
              >
                <Square aria-hidden="true" className="size-2.5 fill-current" />
              </button>
            </>
          ) : (
            <button
              type="button"
              data-testid="peek-pane-send-btn"
              disabled={!trimmedDraft || sendingSteer}
              aria-label={pick({ zh: '发送消息', en: 'Send message' })}
              onClick={handleSubmitSteer}
              className="ello-press inline-grid size-6.5 shrink-0 cursor-pointer place-items-center rounded-sm bg-primary text-primary-foreground transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45"
            >
              <ArrowUp
                aria-hidden="true"
                className="size-3.5"
                strokeWidth={2.2}
              />
            </button>
          )}
        </div>
      </div>
    </section>
  );
}
