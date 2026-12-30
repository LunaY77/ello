import { ChevronRight } from 'lucide-react';
import { Fragment, memo, useId, useMemo, useState } from 'react';

import {
  buildLiveFocusWindow,
  categoryActionKey,
  formatTimelineDuration,
  isTimelineToolExpandable,
  type ProcessTimelineModel,
  type TimelineNode,
} from '../../model/process-timeline';

import { Markdown } from './Markdown';
import {
  LightweightThoughtFlat,
  LiveActiveThoughtWindow,
  TimelineThoughtRow,
} from './ProcessTimelineThought';
import { TimelineToolBatchView, TimelineToolRow } from './ProcessTimelineTools';
import type { ProcessNoiseLevel } from './transcript-state';

import './process-timeline.css';

import { Breathing } from '@/components/status';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import { useExpanded, useWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface ProcessTimelineProps {
  sessionId: string;
  timelineKey: string;
  model: ProcessTimelineModel;
  noiseLevel?: ProcessNoiseLevel;
  /** 当前会话存在挂起命令审批时为 true：停止蓝点动画并展示静态琥珀挂起状态。 */
  awaitingApproval?: boolean;
  /** 挂起命令审批创建时间（ISO 字符串），用于展示 `已挂起 Xm Xs`。 */
  awaitingApprovalSince?: string | null;
  /** 可选：指定初始展开的思考节点 ID（供 Storybook 状态矩阵与测试使用）。 */
  defaultExpandedThoughtIds?: readonly string[];
}

function Sep() {
  return (
    <span aria-hidden="true" className="ello-tl-sep">
      ·
    </span>
  );
}

/**
 * 统一 Agent 过程感时间线（状态 A–D 1:1 落地，流式态与落盘态 100% 同构）：
 * - 状态 A（运行中活态聚焦窗）：唯一蓝色呼吸点 + `正在执行 · 耗时 · N 次调用` + `展开全部 >` / `仅看当前`，
 *   自动收拢更早步骤为 1 行摘要 + 最近 1 条旁白 + 3-4 行活跃思考微窗 + 最近 4 条工具；
 * - 状态 B（长任务完成默认折叠）：无框单行总览条，中间自愈探测失败默认折叠并在单行提示低调红字失败数；
 * - 状态 C（长任务展开时间线）：沿 1px 竖轴按真实时序交错呈现思考 / 局部工具批 / 阶段旁白 + 底部 `^ 收起过程`；
 * - 状态 D（轻量任务 ≤3 步无失败无旁白）：单行语义直出，展开扁平 1 层无多余嵌套。
 */
export const ProcessTimeline = memo(function ProcessTimeline({
  sessionId,
  timelineKey,
  model,
  noiseLevel = 'show_all',
  awaitingApproval = false,
  awaitingApprovalSince = null,
  defaultExpandedThoughtIds,
}: ProcessTimelineProps) {
  const { t, pick } = useI18n();
  const railId = useId();
  const storeKey = `${sessionId}/timeline:${timelineKey}`;
  const storedExpanded = useExpanded(storeKey);
  const setExpanded = useWorkbenchActions().setExpanded;

  const isAwaitingApproval = model.live && awaitingApproval;
  const shouldTick =
    (model.live && model.durationMs === null && model.startedAt !== null) ||
    isAwaitingApproval;
  const now = useNow(shouldTick, 1000);

  const resolvedDurationMs = useMemo(() => {
    if (model.durationMs !== null && Number.isFinite(model.durationMs)) {
      return Math.max(0, model.durationMs);
    }
    if (model.live && model.startedAt) {
      const started = Date.parse(model.startedAt);
      if (Number.isFinite(started)) {
        return Math.max(0, now - started);
      }
    }
    return null;
  }, [model.durationMs, model.live, model.startedAt, now]);

  const pausedDurationText = useMemo(() => {
    if (!isAwaitingApproval) return null;
    const anchor = awaitingApprovalSince ?? model.startedAt;
    if (!anchor) return null;
    const parsed = Date.parse(anchor);
    if (!Number.isFinite(parsed)) return null;
    return formatTimelineDuration(Math.max(0, now - parsed));
  }, [awaitingApprovalSince, isAwaitingApproval, model.startedAt, now]);

  const liveFocus = useMemo(
    () => (model.live ? buildLiveFocusWindow(model.nodes) : null),
    [model.live, model.nodes],
  );

  const isLive = model.live;
  const liveExpandedAll = storedExpanded === true;
  const isCompletedOpen =
    noiseLevel === 'hide_successful'
      ? storedExpanded === true
      : (storedExpanded ?? model.defaultOpen);
  const isRailVisible = isLive || isCompletedOpen;

  // 历史折叠轮次冷启动时不挂载隐藏 DOM（Operate 首屏零动画且轻量化），打开后保留容器做平滑 200ms/150ms 过渡
  const [everOpened, setEverOpened] = useState(isRailVisible);
  if (isRailVisible && !everOpened) {
    setEverOpened(true);
  }

  if (model.nodes.length === 0) return null;

  const abnormalHasExpandable = model.abnormalTools.some(
    isTimelineToolExpandable,
  );
  const durationText =
    resolvedDurationMs !== null
      ? formatTimelineDuration(resolvedDurationMs)
      : null;

  // 降噪档位 3：Zen —— 隐藏全部常规过程时间线，仅直出异常工具行（审批与 RunErrorCard 在主信息流永不隐藏）
  if (noiseLevel === 'zen') {
    if (model.abnormalTools.length === 0) return null;
    return (
      <div data-testid="process-trace-critical" className="flex flex-col gap-1">
        {model.abnormalTools.map((tool) => (
          <TimelineToolRow
            key={tool.id}
            sessionId={sessionId}
            tool={tool}
            showChevronSlot={abnormalHasExpandable}
            pausedForApproval={isAwaitingApproval}
          />
        ))}
      </div>
    );
  }

  // 降噪档位 2：Hide successful（主会话默认）——
  // - 活态常规运行期且无挂起审批时：仅直出异常工具行，常规步骤隐藏由底部单行 ActivityLine 承接；
  // - 活态处于 awaiting_approval 挂起态时：切至下方静态琥珀状态行；
  // - 完成后：常规成功步骤折叠为可展开单行摘要 `已完成 N 步操作 · 耗时 Xs`，报错自动展开。
  if (noiseLevel === 'hide_successful' && !isAwaitingApproval) {
    if (isLive) {
      if (model.abnormalTools.length === 0) return null;
      return (
        <div
          data-testid="process-trace-filtered"
          className="ello-tl-block gap-1.5"
        >
          <div className="flex flex-col gap-1">
            {model.abnormalTools.map((tool) => (
              <TimelineToolRow
                key={tool.id}
                sessionId={sessionId}
                tool={tool}
                showChevronSlot={abnormalHasExpandable}
              />
            ))}
          </div>
        </div>
      );
    }

    const routineCount =
      model.toolCount > 0 ? model.toolCount : model.routineStepCount;
    const summaryLabel = durationText
      ? pick({
          zh: `已完成 ${routineCount} 步操作 · 耗时 ${durationText}`,
          en:
            routineCount === 1
              ? `Completed 1 step · ${durationText}`
              : `Completed ${routineCount} steps · ${durationText}`,
        })
      : pick({
          zh: `已完成 ${routineCount} 步操作`,
          en:
            routineCount === 1
              ? 'Completed 1 step'
              : `Completed ${routineCount} steps`,
        });

    if (model.abnormalTools.length === 0 && model.routineStepCount === 0) {
      return null;
    }

    return (
      <div
        data-testid={
          model.abnormalTools.length > 0
            ? 'process-trace-filtered'
            : 'process-trace-hidden-note'
        }
        data-timeline-state={isCompletedOpen ? 'expanded' : 'folded'}
        className="ello-tl-block gap-1.5"
      >
        {model.abnormalTools.length > 0 && (
          <div className="flex flex-col gap-1">
            {model.abnormalTools.map((tool) => (
              <TimelineToolRow
                key={tool.id}
                sessionId={sessionId}
                tool={tool}
                showChevronSlot={abnormalHasExpandable}
              />
            ))}
          </div>
        )}
        {model.routineStepCount > 0 && (
          <>
            <button
              type="button"
              data-testid="process-trace-expand-summary"
              data-folded={isCompletedOpen ? 'false' : 'true'}
              aria-expanded={isCompletedOpen}
              aria-controls={railId}
              onClick={() => {
                setExpanded(storeKey, !isCompletedOpen);
              }}
              className="ello-press-subtle inline-flex w-fit max-w-full cursor-pointer items-center gap-1.5 rounded-sm border border-border-subtle bg-card px-2.5 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent-subtle hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  'ello-tl-chevron size-3 shrink-0',
                  isCompletedOpen && 'rotate-90',
                )}
              />
              <span className="truncate tabular-nums">{summaryLabel}</span>
            </button>
            {everOpened && (
              <div
                id={railId}
                data-collapsed={isCompletedOpen ? 'false' : 'true'}
                inert={!isCompletedOpen}
                className="ello-tl-collapsible"
              >
                <div className="ello-tl-collapsible-inner">
                  <div className="ello-tl-rail">
                    <FullTimelineNodes
                      sessionId={sessionId}
                      timelineKey={timelineKey}
                      nodes={model.nodes}
                      live={false}
                      defaultExpandedThoughtIds={defaultExpandedThoughtIds}
                    />
                  </div>
                </div>
              </div>
            )}
          </>
        )}
      </div>
    );
  }

  // ---------------------------------------------------------------------------
  // 状态 A：运行中 / 显式 awaiting_approval 挂起态
  // ---------------------------------------------------------------------------
  if (isLive && liveFocus) {
    const canToggleAll =
      liveFocus.earlierSummary !== null || model.nodes.length > 1;
    const callCountText =
      model.toolCount > 0
        ? model.toolCount === 1
          ? t('timeline.callCountOne')
          : t('timeline.callCount', { n: model.toolCount })
        : null;
    const thoughtCountText =
      model.toolCount === 0 && model.thoughtCount > 0
        ? model.thoughtCount === 1
          ? t('timeline.thoughtCountOne')
          : t('timeline.thoughtCount', { n: model.thoughtCount })
        : null;
    const awaitingHeaderText = pausedDurationText
      ? pick({
          zh: `等待你批准命令（已挂起 ${pausedDurationText}）`,
          en: `Waiting for your approval (paused ${pausedDurationText})`,
        })
      : pick({
          zh: '等待你批准命令',
          en: 'Waiting for your approval',
        });

    return (
      <div
        data-testid="process-trace"
        data-timeline-state={isAwaitingApproval ? 'awaiting_approval' : 'live'}
        data-live-mode={liveExpandedAll ? 'all' : 'focus'}
        className="ello-tl-block"
      >
        <div className="ello-tl-header ello-tl-header--live">
          <span
            data-testid="timeline-live-dot-slot"
            className="inline-flex w-[13px] shrink-0 items-center justify-center"
          >
            {isAwaitingApproval ? (
              <span
                aria-hidden="true"
                data-testid="timeline-awaiting-amber-dot"
                className="size-[7px] rounded-full bg-warning-dot"
              />
            ) : (
              <Breathing />
            )}
          </span>
          <span
            className={cn(
              'ello-tl-header-title',
              isAwaitingApproval && 'text-warning tabular-nums',
            )}
          >
            {isAwaitingApproval ? awaitingHeaderText : t('timeline.working')}
          </span>
          {!isAwaitingApproval && durationText && (
            <>
              <Sep />
              <span className="font-mono tabular-nums">{durationText}</span>
            </>
          )}
          {callCountText && (
            <>
              <Sep />
              <span className="tabular-nums">{callCountText}</span>
            </>
          )}
          {thoughtCountText && (
            <>
              <Sep />
              <span className="tabular-nums">{thoughtCountText}</span>
            </>
          )}
          {model.failedCount > 0 && (
            <>
              <Sep />
              <span className="font-medium text-destructive tabular-nums">
                {t('timeline.failedCount', { n: model.failedCount })}
              </span>
            </>
          )}
          {canToggleAll && (
            <button
              type="button"
              data-testid="timeline-live-toggle"
              aria-expanded={liveExpandedAll}
              onClick={() => {
                setExpanded(storeKey, !liveExpandedAll);
              }}
              className="ello-tl-live-toggle ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>
                {liveExpandedAll
                  ? t('timeline.focusCurrent')
                  : t('timeline.showAll')}
              </span>
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  'ello-tl-chevron size-[11px]',
                  liveExpandedAll && '-rotate-90',
                )}
              />
            </button>
          )}
        </div>

        <div className="ello-tl-rail">
          {liveExpandedAll ? (
            <FullTimelineNodes
              sessionId={sessionId}
              timelineKey={timelineKey}
              nodes={model.nodes}
              live
              pausedForApproval={isAwaitingApproval}
              defaultExpandedThoughtIds={defaultExpandedThoughtIds}
            />
          ) : (
            <>
              {liveFocus.earlierSummary && (
                <div className="ello-tl-node">
                  <button
                    type="button"
                    data-testid="timeline-earlier-steps"
                    onClick={() => {
                      setExpanded(storeKey, true);
                    }}
                    className="ello-tl-earlier-row ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <ChevronRight
                      aria-hidden="true"
                      className="ello-tl-chevron size-[11px]"
                    />
                    <span className="tabular-nums">
                      {t('timeline.earlierSteps', {
                        n: liveFocus.earlierSummary.stepCount,
                      })}
                    </span>
                    {liveFocus.earlierSummary.thoughtCount > 0 && (
                      <>
                        <Sep />
                        <span className="tabular-nums">
                          {liveFocus.earlierSummary.thoughtCount === 1
                            ? t('timeline.thoughtCountOne')
                            : t('timeline.thoughtCount', {
                                n: liveFocus.earlierSummary.thoughtCount,
                              })}
                        </span>
                      </>
                    )}
                    {liveFocus.earlierSummary.toolCount > 0 && (
                      <>
                        <Sep />
                        <span className="tabular-nums">
                          {liveFocus.earlierSummary.toolCount === 1
                            ? t('timeline.callCountOne')
                            : t('timeline.callCount', {
                                n: liveFocus.earlierSummary.toolCount,
                              })}
                        </span>
                      </>
                    )}
                    {liveFocus.earlierSummary.failedCount > 0 && (
                      <>
                        <Sep />
                        <span className="font-medium text-destructive tabular-nums">
                          {t('timeline.failedCount', {
                            n: liveFocus.earlierSummary.failedCount,
                          })}
                        </span>
                      </>
                    )}
                  </button>
                </div>
              )}

              {liveFocus.recentCommentary && (
                <div
                  key={liveFocus.recentCommentary.id}
                  data-node-tone="commentary"
                  className="ello-tl-node ello-tl-node--live-enter"
                >
                  <div
                    data-testid="timeline-commentary-node"
                    className="ello-tl-commentary"
                  >
                    <Markdown
                      text={liveFocus.recentCommentary.text}
                      streaming={false}
                      sessionId={sessionId}
                    />
                  </div>
                </div>
              )}

              {liveFocus.activeThought && (
                <div
                  key={liveFocus.activeThought.id}
                  className="ello-tl-node ello-tl-node--live-enter"
                >
                  <LiveActiveThoughtWindow
                    node={liveFocus.activeThought}
                    streaming={
                      !isAwaitingApproval && liveFocus.activeThoughtStreaming
                    }
                  />
                </div>
              )}

              {liveFocus.activeTools.length > 0 && (
                <div
                  data-node-tone={
                    liveFocus.activeToolsHasRunning && !isAwaitingApproval
                      ? 'active'
                      : liveFocus.activeToolsHasFailed
                        ? 'error'
                        : undefined
                  }
                  className="ello-tl-node ello-tl-node--live-enter"
                >
                  <div className="ello-tl-tool-batch">
                    {(() => {
                      const activeToolsHaveExpandable =
                        liveFocus.activeTools.some(isTimelineToolExpandable);
                      return liveFocus.activeTools.map((tool) => (
                        <TimelineToolRow
                          key={tool.id}
                          sessionId={sessionId}
                          tool={tool}
                          showChevronSlot={activeToolsHaveExpandable}
                          pausedForApproval={isAwaitingApproval}
                        />
                      ));
                    })()}
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      </div>
    );
  }

  // ---------------------------------------------------------------------------
  // 状态 D：轻量任务态（≤3 步、无失败、无阶段旁白）
  // ---------------------------------------------------------------------------
  if (model.isLightweight) {
    const thoughtDur = model.primaryThoughtDurationMs ?? resolvedDurationMs;
    const parts: string[] = [];
    if (model.thoughtCount > 0) {
      parts.push(
        thoughtDur !== null
          ? t('timeline.thoughtFor', {
              duration: formatTimelineDuration(thoughtDur),
            })
          : t('timeline.thoughtDone'),
      );
    }
    for (const item of model.lightweightCategories) {
      parts.push(
        t(categoryActionKey(item.category, item.count), { n: item.count }),
      );
    }
    if (model.thoughtCount === 0 && durationText) {
      parts.push(durationText);
    }

    return (
      <div
        data-testid="process-trace"
        data-timeline-state={
          isCompletedOpen ? 'lightweight-expanded' : 'lightweight-folded'
        }
        className="ello-tl-block"
      >
        <button
          type="button"
          data-folded={isCompletedOpen ? 'false' : 'true'}
          aria-expanded={isCompletedOpen}
          aria-controls={railId}
          onClick={() => {
            setExpanded(storeKey, !isCompletedOpen);
          }}
          className="ello-tl-header ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronRight
            aria-hidden="true"
            className={cn(
              'ello-tl-chevron size-[13px]',
              isCompletedOpen && 'rotate-90',
            )}
          />
          {parts.map((part, idx) => (
            <Fragment key={idx}>
              {idx > 0 && <Sep />}
              <span
                className={cn(
                  'tabular-nums',
                  idx === 0 && 'ello-tl-header-title',
                )}
              >
                {part}
              </span>
            </Fragment>
          ))}
        </button>

        {everOpened && (
          <div
            id={railId}
            data-collapsed={isCompletedOpen ? 'false' : 'true'}
            inert={!isCompletedOpen}
            className="ello-tl-collapsible"
          >
            <div className="ello-tl-collapsible-inner">
              <div className="ello-tl-rail ello-tl-rail--compact">
                {model.nodes.map((node) => {
                  if (node.kind === 'thought') {
                    return (
                      <div key={node.id} className="ello-tl-node">
                        <LightweightThoughtFlat node={node} />
                      </div>
                    );
                  }
                  if (node.kind === 'tool-batch') {
                    return (
                      <div key={node.id} className="ello-tl-node">
                        <TimelineToolBatchView
                          sessionId={sessionId}
                          timelineKey={timelineKey}
                          batch={node}
                          flat
                        />
                      </div>
                    );
                  }
                  return null;
                })}
              </div>
            </div>
          </div>
        )}
      </div>
    );
  }

  // ---------------------------------------------------------------------------
  // 状态 B & C：长任务完成（默认折叠单行总览条 / 展开完整时间线）
  // ---------------------------------------------------------------------------
  const thoughtSummary =
    model.thoughtCount > 0
      ? model.thoughtCount === 1
        ? t('timeline.thoughtCountOne')
        : t('timeline.thoughtCount', { n: model.thoughtCount })
      : null;
  const callSummary =
    model.toolCount > 0
      ? model.toolCount === 1
        ? t('timeline.callCountOne')
        : t('timeline.callCount', { n: model.toolCount })
      : null;

  return (
    <div
      data-testid="process-trace"
      data-timeline-state={isCompletedOpen ? 'expanded' : 'folded'}
      className="ello-tl-block"
    >
      <button
        type="button"
        data-folded={isCompletedOpen ? 'false' : 'true'}
        aria-expanded={isCompletedOpen}
        aria-controls={railId}
        onClick={() => {
          setExpanded(storeKey, !isCompletedOpen);
        }}
        className="ello-tl-header ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden="true"
          className={cn(
            'ello-tl-chevron size-[13px]',
            isCompletedOpen && 'rotate-90',
          )}
        />
        <span className="ello-tl-header-title">{t('timeline.worked')}</span>
        {durationText && (
          <>
            <Sep />
            <span className="font-mono tabular-nums">{durationText}</span>
          </>
        )}
        {thoughtSummary && (
          <>
            <Sep />
            <span className="tabular-nums">{thoughtSummary}</span>
          </>
        )}
        {callSummary && (
          <>
            <Sep />
            <span className="tabular-nums">{callSummary}</span>
          </>
        )}
        {model.failedCount > 0 && (
          <>
            <Sep />
            <span className="font-medium text-destructive tabular-nums">
              {t('timeline.failedCount', { n: model.failedCount })}
            </span>
          </>
        )}
      </button>

      {everOpened && (
        <div
          id={railId}
          data-collapsed={isCompletedOpen ? 'false' : 'true'}
          inert={!isCompletedOpen}
          className="ello-tl-collapsible"
        >
          <div className="ello-tl-collapsible-inner">
            <div className="ello-tl-rail">
              <FullTimelineNodes
                sessionId={sessionId}
                timelineKey={timelineKey}
                nodes={model.nodes}
                live={false}
                defaultExpandedThoughtIds={defaultExpandedThoughtIds}
              />
              {model.nodes.length > 4 && (
                <div data-no-dot="true" className="ello-tl-node">
                  <button
                    type="button"
                    data-testid="timeline-footer-collapse"
                    onClick={() => {
                      setExpanded(storeKey, false);
                    }}
                    className="ello-tl-footer-collapse ello-press-subtle focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <ChevronRight
                      aria-hidden="true"
                      className="ello-tl-chevron size-[11px] -rotate-90"
                    />
                    <span>{t('timeline.collapseProcess')}</span>
                  </button>
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
});

/** 完整时间线节点列表（状态 C 展开态 & 状态 A 点击“展开全部”态共享）。 */
function FullTimelineNodes({
  sessionId,
  timelineKey,
  nodes,
  live,
  pausedForApproval = false,
  defaultExpandedThoughtIds,
}: {
  sessionId: string;
  timelineKey: string;
  nodes: readonly TimelineNode[];
  live: boolean;
  pausedForApproval?: boolean;
  defaultExpandedThoughtIds?: readonly string[];
}) {
  const expandedThoughtSet = useMemo(
    () => new Set(defaultExpandedThoughtIds ?? []),
    [defaultExpandedThoughtIds],
  );
  return (
    <>
      {nodes.map((node) => {
        if (node.kind === 'thought') {
          return (
            <div
              key={node.id}
              className={cn('ello-tl-node', live && 'ello-tl-node--live-enter')}
            >
              <TimelineThoughtRow
                sessionId={sessionId}
                node={node}
                defaultOpen={expandedThoughtSet.has(node.id)}
              />
            </div>
          );
        }
        if (node.kind === 'commentary') {
          return (
            <div
              key={node.id}
              data-node-tone="commentary"
              className={cn('ello-tl-node', live && 'ello-tl-node--live-enter')}
            >
              <div
                data-testid="timeline-commentary-node"
                className="ello-tl-commentary"
              >
                <Markdown
                  text={node.text}
                  streaming={false}
                  sessionId={sessionId}
                />
              </div>
            </div>
          );
        }
        const tone =
          node.runningCount > 0 && !pausedForApproval
            ? 'active'
            : node.failedCount > 0
              ? 'error'
              : undefined;
        return (
          <div
            key={node.id}
            data-node-tone={tone}
            className={cn('ello-tl-node', live && 'ello-tl-node--live-enter')}
          >
            <TimelineToolBatchView
              sessionId={sessionId}
              timelineKey={timelineKey}
              batch={node}
              pausedForApproval={pausedForApproval}
            />
          </div>
        );
      })}
    </>
  );
}
