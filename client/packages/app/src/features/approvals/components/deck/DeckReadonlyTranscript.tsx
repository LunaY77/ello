import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Compass,
  CornerUpLeft,
  FileText,
  GitPullRequest,
  History,
  Link2,
  Loader2,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';

import type { DecisionAttachment } from '../decision/decision-types';

import {
  resolveAnchoredTranscriptMessageIds,
  type DeckSourceAnchor,
  type DeckSourceExcerpt,
  type DeckSourceState,
  type DeckTranscriptMessage,
} from './deck-types';
import { DeckMarkdown } from './DeckMarkdown';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface DeckReadonlyTranscriptProps {
  /** 服务端切片返回的只读原话数据（纯受控展示）。 */
  excerpt: DeckSourceExcerpt;
  /** 当前高亮目标锚点；点击左栏动态卡时动态更新，缺省沿用 `excerpt.anchor`。 */
  activeAnchor?: DeckSourceAnchor | null;
  /** 每次点击左栏动态卡递增的正整数；变化时平滑滚动并重放 1.6s `.ello-source-hit`。 */
  highlightNonce?: number;
  /** 桌面双栏态下由 `DeckDialog` 注入的顶栏右侧关闭按钮，保证与标题及操作钮 0px 垂直居中对齐。 */
  headerCloseSlot?: ReactNode;
  /** 点击「回到原话 / 打开会话」的回调（由宿主负责关闭一叠并跳转定位）。 */
  onJumpToSource?: (sessionId: string, anchor: DeckSourceAnchor | null) => void;
  /** 点击右栏待决态 `needs_you_anchor` 锚点条时的回调（聚焦左栏决策卡）。 */
  onFocusDecisionCard?: () => void;
  /** 点击顶部「加载更早」的回调。 */
  onLoadEarlier?: (sessionId: string) => void;
  /** 点击底部「加载后续」的回调。 */
  onLoadLater?: (sessionId: string) => void;
  /** 点击片段内文件/PR 芯片的回调。 */
  onOpenAttachment?: (attachment: DecisionAttachment) => void;
  className?: string;
}

function TranscriptAttachmentIcon({
  kind,
}: {
  kind?: DecisionAttachment['kind'];
}) {
  if (kind === 'pr') {
    return <GitPullRequest aria-hidden className="size-3 shrink-0" />;
  }
  if (kind === 'link') {
    return <Link2 aria-hidden className="size-3 shrink-0" />;
  }
  return <FileText aria-hidden className="size-3 shrink-0" />;
}

function TranscriptMessageRow({
  message,
  isAnchored,
  isHitActive,
  hitCycle,
  onNodeRef,
  onOpenAttachment,
  onFocusDecisionCard,
}: {
  message: DeckTranscriptMessage;
  isAnchored: boolean;
  isHitActive: boolean;
  hitCycle: 'odd' | 'even';
  onNodeRef: (id: string, node: HTMLDivElement | null) => void;
  onOpenAttachment?: (attachment: DecisionAttachment) => void;
  onFocusDecisionCard?: () => void;
}) {
  const { pick } = useI18n();
  const [processExpanded, setProcessExpanded] = useState(false);
  const isUser = message.role === 'user';
  const isProcess = message.role === 'process';
  const isNeedsYouAnchor = message.role === 'needs_you_anchor';
  const showAnchoredCardFrame = isAnchored && !isNeedsYouAnchor && !isProcess;

  return (
    <div
      ref={(node) => {
        onNodeRef(message.id, node);
      }}
      data-testid={`deck-transcript-msg-${message.id}`}
      data-transcript-node-id={message.nodeId}
      data-transcript-seq={String(message.seq)}
      data-source-anchored={isAnchored ? 'true' : 'false'}
      data-source-hit={isHitActive ? 'true' : 'false'}
      data-hit-cycle={isHitActive ? hitCycle : undefined}
      className={cn(
        'min-w-0 transition-colors duration-[140ms]',
        showAnchoredCardFrame &&
          '-mx-2 rounded-[var(--radius-lg)] border border-[var(--deck-inset-border)] bg-paper px-3 py-2.5 shadow-sm',
        isHitActive && 'ello-source-hit',
      )}
    >
      {isUser ? (
        <div className="flex flex-col items-end gap-1">
          <div className="max-w-[88%] rounded-[var(--radius-lg)] border border-[var(--deck-inset-border)] bg-paper px-3 py-2 text-sm leading-[1.55] [overflow-wrap:anywhere] break-words text-foreground">
            {message.content}
          </div>
          {message.timestampLabel && (
            <span className="font-mono text-2xs text-muted-foreground tabular-nums">
              {message.timestampLabel}
            </span>
          )}
        </div>
      ) : isProcess ? (
        <div className="flex min-w-0 flex-col gap-1">
          {message.processDetails && message.processDetails.length > 0 ? (
            <>
              <button
                type="button"
                aria-expanded={processExpanded}
                data-testid={`deck-transcript-process-${message.id}`}
                onClick={() => {
                  setProcessExpanded((prev) => !prev);
                }}
                className="inline-flex w-fit max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] py-0.5 text-left text-xs text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <ChevronRight
                  aria-hidden
                  className={cn(
                    'size-3 shrink-0 transition-transform duration-[150ms] ease-[var(--ease-out)]',
                    processExpanded && 'rotate-90',
                  )}
                />
                <span className="min-w-0 truncate">{message.content}</span>
              </button>
              {processExpanded && (
                <div className="ml-4 flex flex-wrap items-center gap-1.5 border-l border-[var(--deck-inset-border)] pl-2.5 text-2xs text-muted-foreground">
                  {message.processDetails.map((detail, idx) => (
                    <span
                      key={`${detail}-${idx}`}
                      className="rounded-[var(--radius-xs)] border border-[var(--deck-inset-border)] bg-paper px-1.5 py-0.5 font-mono"
                    >
                      {detail}
                    </span>
                  ))}
                </div>
              )}
            </>
          ) : (
            <div
              data-testid={`deck-transcript-process-${message.id}`}
              className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"
            >
              <ChevronRight aria-hidden className="size-3 shrink-0" />
              <span className="min-w-0 truncate">{message.content}</span>
            </div>
          )}
        </div>
      ) : isNeedsYouAnchor ? (
        <button
          type="button"
          data-testid={`deck-transcript-needs-you-anchor-${message.id}`}
          onClick={() => {
            onFocusDecisionCard?.();
          }}
          className="ello-press-subtle flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-[var(--radius-lg)] border border-[color-mix(in_srgb,var(--warning-dot)_34%,var(--deck-inset-border))] bg-paper px-3 py-2 text-left text-xs text-foreground transition-colors hover:bg-foreground/[0.03] focus-visible:outline-2 focus-visible:outline-ring"
        >
          <span
            aria-hidden
            className="size-1.5 shrink-0 rounded-full bg-warning-dot"
          />
          <span className="shrink-0 font-medium whitespace-nowrap text-warning">
            {pick({ zh: '等你处理', en: 'Needs you' })}
          </span>
          <span className="min-w-0 flex-1 truncate">{message.content}</span>
          {message.timestampLabel && (
            <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
              {message.timestampLabel}
            </span>
          )}
        </button>
      ) : (
        <div className="flex min-w-0 flex-col gap-2">
          {showAnchoredCardFrame ? (
            <div
              data-testid="deck-source-anchor-tag"
              className="inline-flex h-5 w-fit items-center gap-1.5 rounded-full bg-[var(--warning-pill-bg)] px-2 text-xs font-semibold text-warning"
            >
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-warning-dot"
              />
              <span>
                {pick({ zh: '提问锚点', en: 'Source anchor' })}
                {message.timestampLabel ? ` · ${message.timestampLabel}` : ''}
              </span>
            </div>
          ) : null}
          <DeckMarkdown
            content={message.content}
            surface={showAnchoredCardFrame ? 'paper' : 'inset'}
          />
          {message.attachments && message.attachments.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              {message.attachments.map((att) => (
                <button
                  key={att.id}
                  type="button"
                  onClick={() => {
                    onOpenAttachment?.(att);
                  }}
                  title={att.meta ? `${att.name} · ${att.meta}` : att.name}
                  className="ello-press-subtle inline-flex h-[24px] max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2 text-2xs text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <TranscriptAttachmentIcon kind={att.kind} />
                  <span className="min-w-0 truncate">{att.name}</span>
                  {att.meta && (
                    <span className="shrink-0 text-muted-foreground">
                      {att.meta}
                    </span>
                  )}
                </button>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * 一叠（Deck）右栏只读原话窗口（纯受控展示）：
 * - 使用 `bg-paper-inset` 底板与 `--deck-inset-border` 细边（暗/亮色均不融边）；
 * - 使用 `Map<string, HTMLElement>` ref 映射定位消息，免疫特殊字符 `msg.id` 导致的 `querySelector` 崩溃；
 * - 严格校验 `anchor.sessionId === excerpt.sessionId`，杜绝跨会话 `seq` 错位高亮或参数错配；
 * - 响应左栏「经过」点击，平滑滚动（减动效降级为 `auto`）并重放 Owner 特批 1.6s `.ello-source-hit`；
 * - 完整覆盖 `anchored` / `unanchored` / `retracted` 三态（`no_session` 由 `DeckDialog` 隐藏右栏）。
 */
export function DeckReadonlyTranscript({
  excerpt,
  activeAnchor,
  highlightNonce = 0,
  headerCloseSlot,
  onJumpToSource,
  onFocusDecisionCard,
  onLoadEarlier,
  onLoadLater,
  onOpenAttachment,
  className,
}: DeckReadonlyTranscriptProps) {
  const { pick } = useI18n();
  const scrollContainerRef = useRef<HTMLDivElement>(null);
  const messageNodesRef = useRef<Map<string, HTMLDivElement>>(new Map());
  const [stackedCollapsed, setStackedCollapsed] = useState(false);
  const [trackedHighlightNonce, setTrackedHighlightNonce] =
    useState(highlightNonce);

  if (trackedHighlightNonce !== highlightNonce) {
    setTrackedHighlightNonce(highlightNonce);
    if (highlightNonce > 0 && stackedCollapsed) {
      setStackedCollapsed(false);
    }
  }

  const registerMessageNode = useCallback(
    (id: string, node: HTMLDivElement | null) => {
      if (node) {
        messageNodesRef.current.set(id, node);
      } else {
        messageNodesRef.current.delete(id);
      }
    },
    [],
  );

  // 仅当锚点归属当前会话时生效，杜绝跨会话 seq 碰撞或 onJumpToSource 参数错配。
  const rawAnchor =
    activeAnchor !== undefined ? activeAnchor : (excerpt.anchor ?? null);
  const effectiveAnchor = useMemo(() => {
    if (!rawAnchor || !excerpt.sessionId) return null;
    if (rawAnchor.sessionId !== excerpt.sessionId) return null;
    return rawAnchor;
  }, [excerpt.sessionId, rawAnchor]);

  const effectiveState: DeckSourceState = useMemo(() => {
    if (excerpt.state === 'no_session') return 'no_session';
    if (excerpt.state === 'retracted') return 'retracted';
    if (effectiveAnchor && !effectiveAnchor.reachable) return 'retracted';
    if (excerpt.state === 'unanchored' || !effectiveAnchor) return 'unanchored';
    return 'anchored';
  }, [effectiveAnchor, excerpt.state]);

  const anchoredIds = useMemo(() => {
    if (effectiveState !== 'anchored') return [];
    return resolveAnchoredTranscriptMessageIds(
      excerpt.messages,
      effectiveAnchor,
    );
  }, [effectiveAnchor, effectiveState, excerpt.messages]);

  const anchoredIdSet = useMemo(() => new Set(anchoredIds), [anchoredIds]);
  const primaryAnchorId = anchoredIds[0] ?? null;
  const hitCycle: 'odd' | 'even' = highlightNonce % 2 === 1 ? 'odd' : 'even';

  // 点击左栏「经过」或更新锚点时经 ref 映射滚动至目标原话，遵循系统减动效偏好。
  useEffect(() => {
    if (highlightNonce <= 0 || stackedCollapsed || !primaryAnchorId) return;
    const target = messageNodesRef.current.get(primaryAnchorId);
    if (target && typeof target.scrollIntoView === 'function') {
      const prefersReducedMotion =
        typeof window !== 'undefined' &&
        typeof window.matchMedia === 'function' &&
        window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      target.scrollIntoView({
        behavior: prefersReducedMotion ? 'auto' : 'smooth',
        block: 'center',
      });
    }
  }, [highlightNonce, primaryAnchorId, stackedCollapsed]);

  // 初始打开或切换任务时：有锚点将提问锚点节点定位在右栏视口上 1/3 高亮处；无锚点停在会话末尾。
  useEffect(() => {
    const container = scrollContainerRef.current;
    if (!container || highlightNonce > 0) return;
    if (effectiveState === 'unanchored') {
      container.scrollTop = container.scrollHeight;
      return;
    }
    const targetAnchorId = anchoredIds[0];
    if (!targetAnchorId) return;
    const target = messageNodesRef.current.get(targetAnchorId);
    if (target && container.scrollHeight > container.clientHeight) {
      const upperThirdOffset = Math.round(container.clientHeight / 3);
      container.scrollTop = Math.max(0, target.offsetTop - upperThirdOffset);
    }
  }, [anchoredIds, effectiveState, excerpt.sessionId, highlightNonce]);

  if (effectiveState === 'no_session') {
    return null;
  }

  const sessionTitle =
    excerpt.sessionTitle ||
    pick({
      zh: '原会话',
      en: 'Original session',
    });

  const canJump = Boolean(excerpt.sessionId && onJumpToSource);
  const jumpButtonLabel =
    effectiveState === 'anchored'
      ? pick({ zh: '回到原话', en: 'Jump to source' })
      : pick({ zh: '打开会话', en: 'Open session' });

  const handleJump = () => {
    if (!excerpt.sessionId || !onJumpToSource) return;
    onJumpToSource(
      excerpt.sessionId,
      effectiveState === 'anchored' ? effectiveAnchor : null,
    );
  };

  return (
    <section
      data-testid="deck-readonly-transcript"
      data-source-state={effectiveState}
      data-stacked-collapsed={stackedCollapsed ? 'true' : 'false'}
      aria-label={pick({
        zh: `原话窗口：${sessionTitle}`,
        en: `Original transcript: ${sessionTitle}`,
      })}
      className={cn(
        'ello-deck-right-pane flex min-h-0 min-w-0 flex-col overflow-hidden rounded-[var(--radius-xl)] border border-[var(--deck-inset-border)] bg-paper-inset',
        className,
      )}
    >
      <header className="flex h-11 shrink-0 items-center gap-2 border-b border-[var(--deck-inset-border)] px-3.5">
        <span
          title={sessionTitle}
          className="min-w-0 flex-1 truncate text-sm font-medium text-foreground"
        >
          {sessionTitle}
        </span>

        {effectiveState === 'anchored' ? (
          <span
            data-testid="deck-transcript-anchored-badge"
            className="hidden h-5 shrink-0 items-center rounded-[var(--radius-sm)] bg-muted px-2 text-xs font-medium whitespace-nowrap text-muted-foreground sm:inline-flex"
          >
            {pick({ zh: '已锚定原话', en: 'Anchored' })}
          </span>
        ) : null}

        <button
          type="button"
          data-testid="deck-transcript-collapse-toggle"
          aria-expanded={!stackedCollapsed}
          onClick={() => {
            setStackedCollapsed((prev) => !prev);
          }}
          className="ello-deck-stacked-toggle ello-press-subtle h-[26px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2 text-2xs font-medium whitespace-nowrap text-muted-foreground transition-colors hover:bg-foreground/[0.045] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          {stackedCollapsed ? (
            <>
              <ChevronDown aria-hidden className="size-3 shrink-0" />
              <span>{pick({ zh: '展开原话', en: 'Show source' })}</span>
            </>
          ) : (
            <>
              <ChevronUp aria-hidden className="size-3 shrink-0" />
              <span>{pick({ zh: '收起原话', en: 'Hide source' })}</span>
            </>
          )}
        </button>

        {excerpt.sessionId && (
          <button
            type="button"
            disabled={!canJump}
            data-testid="deck-jump-to-source-btn"
            onClick={handleJump}
            className="ello-press inline-flex h-[26px] shrink-0 cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2.5 text-2xs font-medium whitespace-nowrap text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-50"
          >
            {effectiveState === 'anchored' ? (
              <CornerUpLeft aria-hidden className="size-3 shrink-0" />
            ) : (
              <ArrowUpRight aria-hidden className="size-3 shrink-0" />
            )}
            <span>{jumpButtonLabel}</span>
          </button>
        )}

        {headerCloseSlot}
      </header>

      {!stackedCollapsed && (
        <div
          ref={scrollContainerRef}
          tabIndex={0}
          role="region"
          aria-label={pick({
            zh: '原会话消息内容',
            en: 'Original session messages',
          })}
          data-testid="deck-transcript-scroll"
          className="relative flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 py-3.5 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
        >
          {excerpt.hasEarlier && excerpt.sessionId && (
            <div className="flex justify-center">
              <button
                type="button"
                disabled={Boolean(excerpt.loadingEarlier) || !onLoadEarlier}
                data-testid="deck-transcript-load-earlier"
                onClick={() => {
                  if (excerpt.sessionId) {
                    onLoadEarlier?.(excerpt.sessionId);
                  }
                }}
                className="ello-press-subtle inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2.5 text-2xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-55"
              >
                {excerpt.loadingEarlier ? (
                  <Loader2 aria-hidden className="size-3 animate-spin" />
                ) : (
                  <ChevronUp aria-hidden className="size-3" />
                )}
                <span>{pick({ zh: '加载更早', en: 'Load earlier' })}</span>
              </button>
            </div>
          )}

          {effectiveState === 'retracted' && (
            <div
              data-testid="deck-transcript-retracted-banner"
              className="flex items-center gap-2 rounded-[var(--radius-lg)] border border-[var(--deck-inset-border)] bg-paper px-3.5 py-3 text-sm font-medium text-foreground"
            >
              <History
                aria-hidden
                className="size-4 shrink-0 text-muted-foreground"
              />
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                {pick({
                  zh: '这段对话已撤回',
                  en: 'This conversation segment was rewound',
                })}
              </span>
            </div>
          )}

          {excerpt.messages.length > 0 ? (
            <div className="flex min-w-0 flex-col gap-3">
              {excerpt.messages.map((msg) => {
                const isAnchored = anchoredIdSet.has(msg.id);
                const isHitActive = isAnchored && highlightNonce > 0;
                return (
                  <TranscriptMessageRow
                    key={msg.id}
                    message={msg}
                    isAnchored={isAnchored}
                    isHitActive={isHitActive}
                    hitCycle={hitCycle}
                    onNodeRef={registerMessageNode}
                    onOpenAttachment={onOpenAttachment}
                    onFocusDecisionCard={onFocusDecisionCard}
                  />
                );
              })}
            </div>
          ) : effectiveState !== 'retracted' ? (
            <div className="my-auto py-8 text-center text-xs text-muted-foreground">
              {pick({
                zh: '暂无可展示的原话记录',
                en: 'No transcript messages to display',
              })}
            </div>
          ) : null}

          {excerpt.isBotTyping && (
            <div
              role="status"
              data-testid="deck-transcript-typing"
              aria-label={pick({ zh: '正在回复', en: 'Replying' })}
              className="flex items-center gap-1 py-1 text-muted-foreground"
            >
              <span className="size-1.5 animate-breathe rounded-full bg-current" />
              <span className="size-1.5 animate-breathe rounded-full bg-current" />
              <span className="size-1.5 animate-breathe rounded-full bg-current" />
            </div>
          )}

          {effectiveState === 'unanchored' && (
            <div
              data-testid="deck-transcript-unanchored-banner"
              className="mt-1 flex items-center gap-1.5 rounded-[var(--radius-md)] border border-[var(--deck-inset-border)] bg-paper px-3 py-2 text-xs text-muted-foreground"
            >
              <Compass aria-hidden className="size-3.5 shrink-0" />
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                {pick({
                  zh: '未记录原话位置，已停在会话末尾',
                  en: 'No source anchor recorded — showing the end of the session',
                })}
              </span>
            </div>
          )}

          {excerpt.hasLater && excerpt.sessionId && (
            <div className="flex justify-center">
              <button
                type="button"
                disabled={Boolean(excerpt.loadingLater) || !onLoadLater}
                data-testid="deck-transcript-load-later"
                onClick={() => {
                  if (excerpt.sessionId) {
                    onLoadLater?.(excerpt.sessionId);
                  }
                }}
                className="ello-press-subtle inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] border border-[var(--deck-inset-border)] bg-paper px-2.5 text-2xs font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-55"
              >
                {excerpt.loadingLater ? (
                  <Loader2 aria-hidden className="size-3 animate-spin" />
                ) : (
                  <ChevronDown aria-hidden className="size-3" />
                )}
                <span>{pick({ zh: '加载后续', en: 'Load later' })}</span>
              </button>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
