import {
  Virtualizer as PierreVirtualizer,
  type DiffLineAnnotation,
  type FileDiffMetadata,
  type HunkData,
  type SelectedLineRange,
} from '@pierre/diffs';
import {
  FileDiff,
  VirtualizerContext,
  WorkerPoolContext,
  type FileDiffOptions,
} from '@pierre/diffs/react';
import {
  Columns2,
  FileCode2,
  Minus,
  Plus,
  RotateCcw,
  Rows2,
} from 'lucide-react';
import {
  Component,
  Fragment,
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ErrorInfo,
  type ReactNode,
} from 'react';

import {
  buildDiffCacheKeyPrefix,
  buildFallbackHunkLines,
  buildFallbackSplitRows,
  computeDiffStats,
  computeGutterCh,
  countDiffRenderedLines,
  ELLO_PIERRE_UNSAFE_CSS,
  formatHunkHeader,
  hashDiffContent,
  hunksToUnifiedPatch,
  LARGE_DIFF_VIRTUALIZE_THRESHOLD,
  parsePatchToSimpleHunks,
  safeParsePierreFileDiff,
  singleHunkToPatch,
  type FallbackDiffLine,
  type SimpleDiffHunk,
} from './diff-model';
import {
  ELLO_DIFF_SHIKI_THEMES,
  isPierreDiffsRuntimeSupported,
  useDiffWorkerPool,
} from './diff-worker-pool';
import { useDomTheme } from './use-dom-theme';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export type DiffViewMode = 'unified' | 'split';

/** 允许切换并排（Split）视图的最小代码区宽度（px）；窄于此宽度自动隐藏并排按钮并回退统一视图。 */
export const SPLIT_DIFF_MIN_WIDTH_PX = 760;

export interface DiffHunkActions {
  /** 当前 Hunk 是否已处于暂存态（控制主操作为 Stage 还是 Unstage）。 */
  mode?: 'unstaged' | 'staged' | 'mixed';
  /** 正在执行暂存/取消暂存/丢弃的 Hunk 索引。 */
  busyHunkIndex?: number | null;
  onStageHunk?: (hunkIndex: number, patch: string) => void;
  onUnstageHunk?: (hunkIndex: number, patch: string) => void;
  onDiscardHunk?: (hunkIndex: number, patch: string) => void;
}

export interface PierreDiffViewerProps<LAnnotation = unknown> {
  /** 文件路径（用于语法语言推断、顶栏展示及补丁头生成）。 */
  path: string;
  /** 可选：重命名场景的旧文件路径。 */
  prevPath?: string | null;
  /** 结构化 Hunk 列表（与 `patch` 二选一；若两者同时传入则优先 `hunks`）。 */
  hunks?: readonly SimpleDiffHunk[];
  /** 原始 Unified Diff 补丁文本。 */
  patch?: string;
  /** 内嵌在代码浏览器或对话卡片内时隐藏重复的顶部文件路径条。 */
  compact?: boolean;
  /** 初始 Diff 布局（非受控默认 `'unified'`）。 */
  defaultDiffStyle?: DiffViewMode;
  /** 受控 Diff 布局。 */
  diffStyle?: DiffViewMode;
  onDiffStyleChange?: (style: DiffViewMode) => void;
  /** 是否显示 Unified / Split 切换按钮（非 compact 默认开启）。 */
  showViewModeToggle?: boolean;
  /** 是否允许并排视图（窄于 `SPLIT_DIFF_MIN_WIDTH_PX` 时自动隐藏并排并回退统一视图）。 */
  allowSplit?: boolean;
  /** 滚动容器高度类名（默认 `max-h-[calc(320rem/14)]`）。 */
  maxHeightClassName?: string;
  className?: string;
  testId?: string;
  /** 二进制文件提示。 */
  isBinary?: boolean;
  /** 空 Diff 占位文案。 */
  emptyLabel?: string;
  /** `@pierre/diffs` 行内批注数据（例如 `CodeCommentCard`）。 */
  lineAnnotations?: DiffLineAnnotation<LAnnotation>[];
  renderAnnotation?: (
    annotation: DiffLineAnnotation<LAnnotation>,
    fileDiff: FileDiffMetadata,
  ) => ReactNode;
  /** 降级表格视图使用的行内批注渲染器（支持 jsdom / 无 Shadow DOM 单测）。 */
  renderFallbackAnnotation?: (
    lineNumber: number,
    side: 'additions' | 'deletions',
  ) => ReactNode;
  /** 是否允许行选（用于代码审阅行内批注）。 */
  enableLineSelection?: boolean;
  selectedLines?: SelectedLineRange | null;
  onLineSelected?: (range: SelectedLineRange | null) => void;
  /** 可选：Hunk 级 Stage / Unstage / Discard 操作条。 */
  hunkActions?: DiffHunkActions;
  /** 强制渲染引擎（默认 `'auto'`，生产环境自动走 `@pierre/diffs` + Worker Pool）。 */
  forceEngine?: 'auto' | 'pierre' | 'fallback';
}

interface DiffErrorBoundaryProps {
  resetKey: string;
  fallback: ReactNode;
  children: ReactNode;
}

interface DiffErrorBoundaryState {
  hasError: boolean;
  lastResetKey: string;
}

/** 隔离 `@pierre/diffs` 运行时异常：首轮报错即切入降级表格且零二次抛错，切换 `resetKey` 后自动恢复。 */
export class DiffRenderErrorBoundary extends Component<
  DiffErrorBoundaryProps,
  DiffErrorBoundaryState
> {
  constructor(props: DiffErrorBoundaryProps) {
    super(props);
    this.state = {
      hasError: false,
      lastResetKey: props.resetKey,
    };
  }

  static getDerivedStateFromProps(
    props: DiffErrorBoundaryProps,
    state: DiffErrorBoundaryState,
  ): DiffErrorBoundaryState | null {
    if (props.resetKey !== state.lastResetKey) {
      return { hasError: false, lastResetKey: props.resetKey };
    }
    return null;
  }

  static getDerivedStateFromError(): Partial<DiffErrorBoundaryState> {
    return { hasError: true };
  }

  override componentDidCatch(_error: Error, _info: ErrorInfo): void {
    // 异常已通过 `getDerivedStateFromError` 在首轮恢复渲染切入降级表格，无需二次 setState
  }

  override render(): ReactNode {
    if (this.state.hasError) {
      return this.props.fallback;
    }
    return this.props.children;
  }
}

/** 带键盘可聚焦容器的 `@pierre/diffs` Virtualizer 包装（满足 WCAG `scrollable-region-focusable`）。 */
function FocusableVirtualizer({
  className,
  children,
}: {
  className?: string;
  children: ReactNode;
}) {
  const [instance] = useState(() =>
    typeof window !== 'undefined' ? new PierreVirtualizer() : undefined,
  );

  const containerRef = useCallback(
    (node: HTMLDivElement | null) => {
      if (!instance) return;
      if (node !== null) {
        instance.setup(node);
      } else {
        instance.cleanUp();
      }
    },
    [instance],
  );

  return (
    <VirtualizerContext.Provider value={instance}>
      <div
        ref={containerRef}
        tabIndex={0}
        data-diff-scroll-container="true"
        className={className}
      >
        <div>{children}</div>
      </div>
    </VirtualizerContext.Provider>
  );
}

/**
 * 仅在 `@pierre/diffs` 引擎激活时挂载的渲染表面：
 * 首帧通过 `useDiffWorkerPool(true)` 同步获取共享 `WorkerPoolManager`，确保 `<FileDiff>` 首次 `ref`
 * 挂载即直接绑定 Worker Pool，并以 `key` 兜底任何降级/恢复切换。
 */
function PierreFileDiffSurface<LAnnotation = unknown>({
  fileDiff,
  options,
  style,
  scrollClassName,
  shouldVirtualize,
  lineAnnotations,
  renderAnnotation,
  selectedLines,
}: {
  fileDiff: FileDiffMetadata;
  options: FileDiffOptions<LAnnotation, undefined>;
  style: CSSProperties;
  scrollClassName: string;
  shouldVirtualize: boolean;
  lineAnnotations?: DiffLineAnnotation<LAnnotation>[];
  renderAnnotation?: (
    annotation: DiffLineAnnotation<LAnnotation>,
    fileDiff: FileDiffMetadata,
  ) => ReactNode;
  selectedLines?: SelectedLineRange | null;
}) {
  const workerPool = useDiffWorkerPool(true);
  const poolBindingKey = workerPool ? 'worker-pool' : 'main-thread';

  return (
    <WorkerPoolContext.Provider value={workerPool}>
      {shouldVirtualize ? (
        <FocusableVirtualizer className={scrollClassName}>
          <FileDiff<LAnnotation>
            key={poolBindingKey}
            fileDiff={fileDiff}
            options={options}
            style={style}
            lineAnnotations={lineAnnotations}
            renderAnnotation={renderAnnotation}
            selectedLines={selectedLines}
            disableWorkerPool={workerPool === undefined}
          />
        </FocusableVirtualizer>
      ) : (
        <div
          tabIndex={0}
          data-diff-scroll-container="true"
          className={scrollClassName}
        >
          <FileDiff<LAnnotation>
            key={poolBindingKey}
            fileDiff={fileDiff}
            options={options}
            style={style}
            lineAnnotations={lineAnnotations}
            renderAnnotation={renderAnnotation}
            selectedLines={selectedLines}
            disableWorkerPool={workerPool === undefined}
          />
        </div>
      )}
    </WorkerPoolContext.Provider>
  );
}

function hasAnyHunkActionHandler(
  actions: DiffHunkActions | undefined,
): actions is DiffHunkActions {
  return Boolean(
    actions &&
    (actions.onStageHunk || actions.onUnstageHunk || actions.onDiscardHunk),
  );
}

/**
 * 变更块 `@@ ... @@` 行头右侧的悬停动作组（`+暂存 / 取消暂存 / 丢弃`）：
 * 默认隐藏以保持阅读区洁净，悬停所在行头或键盘聚焦时显现。
 */
function InlineHunkActions({
  path,
  prevPath,
  hunk,
  hunkIndex,
  actions,
}: {
  path: string;
  prevPath?: string | null;
  hunk: SimpleDiffHunk;
  hunkIndex: number;
  actions: DiffHunkActions;
}) {
  const { pick } = useI18n();
  const isBusy = actions.busyHunkIndex === hunkIndex;
  const hunkPatch = singleHunkToPatch(path, hunk, prevPath);

  return (
    <span
      data-testid={`diff-hunk-row-actions-${hunkIndex}`}
      className="inline-flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-[120ms] group-hover/hunk:opacity-100 focus-within:opacity-100"
    >
      {actions.onStageHunk && actions.mode !== 'staged' && (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={isBusy}
          aria-label={pick({
            zh: `暂存变更块 #${hunkIndex + 1}`,
            en: `Stage hunk #${hunkIndex + 1}`,
          })}
          onClick={(event) => {
            event.stopPropagation();
            actions.onStageHunk?.(hunkIndex, hunkPatch);
          }}
          className="h-5 gap-0.5 px-1.5 font-sans text-2xs text-diff-add-fg hover:bg-diff-add-bg"
        >
          <Plus aria-hidden className="size-3" />
          <span>{pick({ zh: '暂存', en: 'Stage' })}</span>
        </Button>
      )}
      {actions.onUnstageHunk && actions.mode !== 'unstaged' && (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={isBusy}
          aria-label={pick({
            zh: `取消暂存变更块 #${hunkIndex + 1}`,
            en: `Unstage hunk #${hunkIndex + 1}`,
          })}
          onClick={(event) => {
            event.stopPropagation();
            actions.onUnstageHunk?.(hunkIndex, hunkPatch);
          }}
          className="h-5 gap-0.5 px-1.5 font-sans text-2xs text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          <Minus aria-hidden className="size-3" />
          <span>{pick({ zh: '取消暂存', en: 'Unstage' })}</span>
        </Button>
      )}
      {actions.onDiscardHunk && (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={isBusy}
          aria-label={pick({
            zh: `丢弃变更块 #${hunkIndex + 1}`,
            en: `Discard hunk #${hunkIndex + 1}`,
          })}
          onClick={(event) => {
            event.stopPropagation();
            actions.onDiscardHunk?.(hunkIndex, hunkPatch);
          }}
          className="h-5 gap-0.5 px-1.5 font-sans text-2xs text-diff-del-fg hover:bg-diff-del-bg"
        >
          <RotateCcw aria-hidden className="size-3" />
          <span>{pick({ zh: '丢弃', en: 'Discard' })}</span>
        </Button>
      )}
    </span>
  );
}

/** 构造 `@pierre/diffs` 自定义 Hunk 分隔行 DOM（将 `+暂存 / 取消暂存 / 丢弃` 直接迁入 `@@ ... @@` 行头右侧，悬停/聚焦显现）。 */
function buildPierreHunkSeparatorElement(params: {
  hunkData: HunkData;
  hunk: SimpleDiffHunk | undefined;
  path: string;
  prevPath?: string | null;
  actions: DiffHunkActions;
  labels: {
    stage: string;
    unstage: string;
    discard: string;
    stageAria: (idx: number) => string;
    unstageAria: (idx: number) => string;
    discardAria: (idx: number) => string;
  };
}): HTMLElement {
  const { hunkData, hunk, path, prevPath, actions, labels } = params;
  const row = document.createElement('div');
  row.dataset.hunkHeader = 'true';
  row.dataset.hunkIndex = String(hunkData.hunkIndex);
  row.className =
    'group/hunk flex items-center justify-between gap-2 bg-muted/65 px-2.5 py-1 font-mono text-2xs text-muted-foreground select-none';

  const headerSpan = document.createElement('span');
  headerSpan.className = 'min-w-0 truncate';
  headerSpan.textContent = hunk
    ? formatHunkHeader(hunk)
    : `@@ ${hunkData.lines} @@`;
  row.appendChild(headerSpan);

  // 并排模式下只在新增侧（右侧）放操作按钮，避免左右重复
  const showActionsHere =
    hunk !== undefined &&
    (hunkData.type === 'unified' || hunkData.type === 'additions');
  if (!showActionsHere) {
    return row;
  }

  const actionsWrap = document.createElement('span');
  actionsWrap.dataset.testid = `diff-hunk-row-actions-${hunkData.hunkIndex}`;
  actionsWrap.className =
    'inline-flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-[120ms] group-hover/hunk:opacity-100 focus-within:opacity-100';

  const isBusy = actions.busyHunkIndex === hunkData.hunkIndex;
  const hunkPatch = singleHunkToPatch(path, hunk, prevPath);

  const appendBtn = (
    text: string,
    ariaLabel: string,
    extraClass: string,
    onClick: () => void,
  ) => {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.disabled = isBusy;
    btn.setAttribute('aria-label', ariaLabel);
    btn.className = `inline-flex h-5 cursor-pointer items-center gap-0.5 rounded-sm px-1.5 font-sans text-2xs font-medium transition-colors disabled:pointer-events-none disabled:opacity-50 ${extraClass}`;
    btn.textContent = text;
    btn.addEventListener('click', (event) => {
      event.stopPropagation();
      onClick();
    });
    actionsWrap.appendChild(btn);
  };

  if (actions.onStageHunk && actions.mode !== 'staged') {
    const onStage = actions.onStageHunk;
    appendBtn(
      `+${labels.stage}`,
      labels.stageAria(hunkData.hunkIndex),
      'text-diff-add-fg hover:bg-diff-add-bg',
      () => {
        onStage(hunkData.hunkIndex, hunkPatch);
      },
    );
  }
  if (actions.onUnstageHunk && actions.mode !== 'unstaged') {
    const onUnstage = actions.onUnstageHunk;
    appendBtn(
      `-${labels.unstage}`,
      labels.unstageAria(hunkData.hunkIndex),
      'text-muted-foreground hover:bg-accent hover:text-foreground',
      () => {
        onUnstage(hunkData.hunkIndex, hunkPatch);
      },
    );
  }
  if (actions.onDiscardHunk) {
    const onDiscard = actions.onDiscardHunk;
    appendBtn(
      labels.discard,
      labels.discardAria(hunkData.hunkIndex),
      'text-diff-del-fg hover:bg-diff-del-bg',
      () => {
        onDiscard(hunkData.hunkIndex, hunkPatch);
      },
    );
  }

  row.appendChild(actionsWrap);
  return row;
}

function renderLineSegments(line: FallbackDiffLine): ReactNode {
  return line.segments.map((segment, part) => (
    <span
      key={part}
      className={cn(
        segment.changed &&
          line.kind === 'add' &&
          'rounded-[2px] bg-diff-add-word px-[1px]',
        segment.changed &&
          line.kind === 'del' &&
          'rounded-[2px] bg-diff-del-word px-[1px]',
      )}
    >
      {segment.text}
    </span>
  ));
}

/** 无 Shadow DOM / jsdom / 异常时的可访问语义表格降级渲染器（完整支持 Unified & Split & 词级高亮 & 行头 Hunk 动作 & 行选与批注）。 */
function FallbackDiffTable({
  path,
  prevPath,
  hunks,
  diffStyle,
  gutterCh,
  maxHeightClassName,
  enableLineSelection,
  selectedLines,
  onLineSelected,
  renderFallbackAnnotation,
  hunkActions,
}: {
  path: string;
  prevPath?: string | null;
  hunks: readonly SimpleDiffHunk[];
  diffStyle: DiffViewMode;
  gutterCh: number;
  maxHeightClassName: string;
  enableLineSelection: boolean;
  selectedLines?: SelectedLineRange | null;
  onLineSelected?: (range: SelectedLineRange | null) => void;
  renderFallbackAnnotation?: (
    lineNumber: number,
    side: 'additions' | 'deletions',
  ) => ReactNode;
  hunkActions?: DiffHunkActions;
}) {
  const showHunkRowActions = hasAnyHunkActionHandler(hunkActions);
  const parsedHunks = useMemo(
    () => hunks.map((hunk) => ({ hunk, lines: buildFallbackHunkLines(hunk) })),
    [hunks],
  );
  const gutterWidth = `${gutterCh + 1}ch`;
  const gutterStyle = useMemo(
    () => ({ width: gutterWidth, minWidth: gutterWidth }),
    [gutterWidth],
  );
  const tableStyle = useMemo(
    () => ({ '--gutter-col-w': gutterWidth }) as CSSProperties,
    [gutterWidth],
  );

  const isLineSelected = (
    lineNo: number | null,
    side: 'additions' | 'deletions',
  ): boolean => {
    if (!selectedLines || lineNo === null) return false;
    const lo = Math.min(selectedLines.start, selectedLines.end);
    const hi = Math.max(selectedLines.start, selectedLines.end);
    if (selectedLines.side && selectedLines.side !== side) return false;
    return lineNo >= lo && lineNo <= hi;
  };

  const handleSelectLine = (
    lineNo: number | null,
    side: 'additions' | 'deletions',
    shiftKey: boolean,
  ) => {
    if (!enableLineSelection || !onLineSelected || lineNo === null) return;
    if (shiftKey && selectedLines) {
      onLineSelected({
        start: selectedLines.start,
        end: lineNo,
        side,
      });
      return;
    }
    if (
      selectedLines &&
      selectedLines.start === lineNo &&
      selectedLines.end === lineNo &&
      (selectedLines.side ?? 'additions') === side
    ) {
      onLineSelected(null);
      return;
    }
    onLineSelected({ start: lineNo, end: lineNo, side });
  };

  return (
    <div
      tabIndex={0}
      data-diff-engine="fallback"
      className={cn(
        maxHeightClassName,
        'min-h-0 flex-1 overflow-auto bg-card focus-visible:outline-2 focus-visible:outline-ring',
      )}
    >
      <table
        style={tableStyle}
        data-diff-style={diffStyle}
        className="w-max min-w-full border-collapse font-mono text-xs leading-[1.65]"
      >
        {parsedHunks.map(({ hunk, lines }, hunkIndex) => {
          const splitRows =
            diffStyle === 'split' ? buildFallbackSplitRows(lines) : null;
          return (
            <tbody key={hunkIndex}>
              <tr
                data-hunk-header="true"
                data-hunk-index={hunkIndex}
                className="group/hunk"
              >
                <td
                  colSpan={diffStyle === 'split' ? 4 : 3}
                  className="border-y border-border/60 bg-muted/65 px-2.5 py-1 font-mono text-2xs text-muted-foreground select-none"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="min-w-0 truncate">
                      {formatHunkHeader(hunk)}
                    </span>
                    {showHunkRowActions ? (
                      <InlineHunkActions
                        path={path}
                        prevPath={prevPath}
                        hunk={hunk}
                        hunkIndex={hunkIndex}
                        actions={hunkActions}
                      />
                    ) : null}
                  </div>
                </td>
              </tr>
              {splitRows
                ? splitRows.map((row, rowIndex) => {
                    const left = row.left;
                    const right = row.right;
                    const leftAnnotation =
                      left?.kind === 'del' &&
                      left.oldNo != null &&
                      renderFallbackAnnotation
                        ? renderFallbackAnnotation(left.oldNo, 'deletions')
                        : null;
                    const rightAnnotation =
                      right?.newNo != null && renderFallbackAnnotation
                        ? renderFallbackAnnotation(right.newNo, 'additions')
                        : null;
                    return (
                      <Fragment key={rowIndex}>
                        <tr data-diff-split-row="true">
                          <td
                            style={gutterStyle}
                            className={cn(
                              'px-1.5 text-right align-top tabular-nums select-none',
                              left?.kind === 'del' &&
                                'border-r border-diff-del-fg/20 bg-diff-del-gutter text-diff-del-fg',
                              left?.kind === 'context' &&
                                'border-r border-border/60 bg-card text-muted-foreground',
                              !left && 'border-r border-border/40 bg-muted/30',
                            )}
                          >
                            {left?.oldNo ?? ''}
                          </td>
                          <td
                            data-diff-line={left?.kind ?? 'empty'}
                            onClick={(event) => {
                              if (left?.kind === 'del') {
                                handleSelectLine(
                                  left.oldNo,
                                  'deletions',
                                  event.shiftKey,
                                );
                              }
                            }}
                            className={cn(
                              'w-1/2 border-r border-border/70 pr-3 pl-1.5 whitespace-pre',
                              enableLineSelection &&
                                left?.kind === 'del' &&
                                left.oldNo != null &&
                                'cursor-pointer',
                              left?.kind === 'del' &&
                                'bg-diff-del-bg text-foreground',
                              left?.kind === 'context' &&
                                'bg-card text-foreground/90',
                              !left && 'bg-muted/25',
                            )}
                          >
                            {left ? (
                              <>
                                <span
                                  className={cn(
                                    'inline-block w-[2ch] select-none',
                                    left.kind === 'del' &&
                                      'font-medium text-diff-del-fg',
                                  )}
                                >
                                  {left.kind === 'del' ? '-' : ' '}
                                </span>
                                {renderLineSegments(left)}
                              </>
                            ) : null}
                          </td>
                          <td
                            style={gutterStyle}
                            className={cn(
                              'px-1.5 text-right align-top tabular-nums select-none',
                              right?.kind === 'add' &&
                                'border-r border-diff-add-fg/20 bg-diff-add-gutter text-diff-add-fg',
                              right?.kind === 'context' &&
                                'border-r border-border/60 bg-card text-muted-foreground',
                              !right && 'border-r border-border/40 bg-muted/30',
                            )}
                          >
                            {right?.newNo ?? ''}
                          </td>
                          <td
                            data-diff-line={right?.kind ?? 'empty'}
                            onClick={(event) => {
                              if (right) {
                                handleSelectLine(
                                  right.newNo,
                                  'additions',
                                  event.shiftKey,
                                );
                              }
                            }}
                            className={cn(
                              'w-1/2 pr-3 pl-1.5 whitespace-pre',
                              enableLineSelection &&
                                right?.newNo != null &&
                                'cursor-pointer',
                              right?.kind === 'add' &&
                                'bg-diff-add-bg text-foreground',
                              right?.kind === 'context' &&
                                'bg-card text-foreground/90',
                              !right && 'bg-muted/25',
                            )}
                          >
                            {right ? (
                              <>
                                <span
                                  className={cn(
                                    'inline-block w-[2ch] select-none',
                                    right.kind === 'add' &&
                                      'font-medium text-diff-add-fg',
                                  )}
                                >
                                  {right.kind === 'add' ? '+' : ' '}
                                </span>
                                {renderLineSegments(right)}
                              </>
                            ) : null}
                          </td>
                        </tr>
                        {leftAnnotation ? (
                          <tr>
                            <td colSpan={4} className="bg-card p-0">
                              {leftAnnotation}
                            </td>
                          </tr>
                        ) : null}
                        {rightAnnotation ? (
                          <tr>
                            <td colSpan={4} className="bg-card p-0">
                              {rightAnnotation}
                            </td>
                          </tr>
                        ) : null}
                      </Fragment>
                    );
                  })
                : lines.map((line, index) => {
                    const lineSide: 'additions' | 'deletions' =
                      line.kind === 'del' ? 'deletions' : 'additions';
                    const targetLineNo =
                      line.kind === 'del' ? line.oldNo : line.newNo;
                    const selected = isLineSelected(targetLineNo, lineSide);
                    const annotation =
                      targetLineNo != null && renderFallbackAnnotation
                        ? renderFallbackAnnotation(targetLineNo, lineSide)
                        : null;
                    return (
                      <Fragment key={index}>
                        <tr
                          data-diff-line={line.kind}
                          data-line-number={targetLineNo ?? undefined}
                          data-selected={selected ? 'true' : undefined}
                          onClick={(event) => {
                            handleSelectLine(
                              targetLineNo,
                              lineSide,
                              event.shiftKey,
                            );
                          }}
                          className={cn(
                            enableLineSelection &&
                              targetLineNo != null &&
                              'cursor-pointer',
                            line.kind === 'add' && 'bg-diff-add-bg',
                            line.kind === 'del' && 'bg-diff-del-bg',
                            line.kind === 'context' && 'bg-card',
                            selected && 'ring-1 ring-primary/40 ring-inset',
                          )}
                        >
                          <td
                            style={gutterStyle}
                            className={cn(
                              'sticky left-0 z-10 px-1.5 text-right align-top tabular-nums select-none',
                              line.kind === 'add' &&
                                'border-r border-diff-add-fg/20 bg-diff-add-gutter text-diff-add-fg shadow-[inset_2px_0_0_var(--diff-add-fg)]',
                              line.kind === 'del' &&
                                'border-r border-diff-del-fg/20 bg-diff-del-gutter text-diff-del-fg shadow-[inset_2px_0_0_var(--diff-del-fg)]',
                              line.kind === 'context' &&
                                'border-r border-border/60 bg-card text-muted-foreground',
                            )}
                          >
                            {line.oldNo ?? ''}
                          </td>
                          <td
                            style={gutterStyle}
                            className={cn(
                              'sticky left-[var(--gutter-col-w)] z-10 px-1.5 text-right align-top tabular-nums select-none',
                              line.kind === 'add' &&
                                'border-r border-diff-add-fg/20 bg-diff-add-gutter text-diff-add-fg',
                              line.kind === 'del' &&
                                'border-r border-diff-del-fg/20 bg-diff-del-gutter text-diff-del-fg',
                              line.kind === 'context' &&
                                'border-r border-border/60 bg-card text-muted-foreground',
                            )}
                          >
                            {line.newNo ?? ''}
                          </td>
                          <td
                            className={cn(
                              'w-full pr-4 pl-1.5 whitespace-pre',
                              line.kind === 'add' &&
                                'bg-diff-add-bg text-foreground',
                              line.kind === 'del' &&
                                'bg-diff-del-bg text-foreground',
                              line.kind === 'context' &&
                                'bg-card text-foreground/90',
                            )}
                          >
                            <span
                              className={cn(
                                'inline-block w-[2ch] select-none',
                                line.kind === 'add' &&
                                  'font-medium text-diff-add-fg',
                                line.kind === 'del' &&
                                  'font-medium text-diff-del-fg',
                              )}
                            >
                              {line.kind === 'add'
                                ? '+'
                                : line.kind === 'del'
                                  ? '-'
                                  : ' '}
                            </span>
                            {renderLineSegments(line)}
                          </td>
                        </tr>
                        {annotation ? (
                          <tr>
                            <td colSpan={3} className="bg-card p-0">
                              {annotation}
                            </td>
                          </tr>
                        ) : null}
                      </Fragment>
                    );
                  })}
            </tbody>
          );
        })}
      </table>
    </div>
  );
}

function makeShadowCodeRegionsFocusable(node: HTMLElement): void {
  const shadow = node.shadowRoot;
  if (!shadow) return;
  const codeNodes = shadow.querySelectorAll<HTMLElement>('[data-code]');
  for (const el of codeNodes) {
    if (el.getAttribute('tabindex') === null) {
      el.tabIndex = 0;
    }
  }
}

/**
 * 统一 `@pierre/diffs` 渲染适配层：
 * - 生产浏览器与 Electron 自动接入共享 Shiki Worker Pool、大 Diff 虚拟化、Unified/Split 切换、字符级差异高亮与 Light/Dark 双主题 Token 同步；
 * - 支持行内批注（`lineAnnotations` + `renderAnnotation`）、行选与 Hunk 级 `stage/unstage/discard`；
 * - 在 Vitest `jsdom`、无 Worker/CSP 受限、二进制文件、空 Diff 或异常时安全回退且 0 `console.error`。
 */
function PierreDiffViewerInner<LAnnotation = unknown>({
  path,
  prevPath,
  hunks,
  patch,
  compact = false,
  defaultDiffStyle = 'unified',
  diffStyle: controlledDiffStyle,
  onDiffStyleChange,
  showViewModeToggle,
  allowSplit = true,
  maxHeightClassName = 'max-h-[calc(320rem/14)]',
  className,
  testId = 'diff-view',
  isBinary = false,
  emptyLabel,
  lineAnnotations,
  renderAnnotation,
  renderFallbackAnnotation,
  enableLineSelection = false,
  selectedLines,
  onLineSelected,
  hunkActions,
  forceEngine = 'auto',
}: PierreDiffViewerProps<LAnnotation>) {
  const { pick } = useI18n();
  const domTheme = useDomTheme();
  const containerRef = useRef<HTMLDivElement>(null);
  const [containerWidth, setContainerWidth] = useState(0);
  const [uncontrolledDiffStyle, setUncontrolledDiffStyle] =
    useState<DiffViewMode>(defaultDiffStyle);

  useEffect(() => {
    const el = containerRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width ?? 0;
      if (width <= 0) return;
      setContainerWidth(Math.floor(width));
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);

  const canSplit =
    allowSplit &&
    (containerWidth === 0 || containerWidth >= SPLIT_DIFF_MIN_WIDTH_PX);

  const requestedDiffStyle =
    controlledDiffStyle !== undefined
      ? controlledDiffStyle
      : uncontrolledDiffStyle;
  const activeDiffStyle: DiffViewMode = canSplit
    ? requestedDiffStyle
    : 'unified';

  const handleSetDiffStyle = useCallback(
    (next: DiffViewMode) => {
      if (controlledDiffStyle === undefined) {
        setUncontrolledDiffStyle(next);
      }
      onDiffStyleChange?.(next);
    },
    [controlledDiffStyle, onDiffStyleChange],
  );

  const effectiveHunks = useMemo(() => {
    if (hunks && hunks.length > 0) return hunks;
    if (patch && patch.trim().length > 0) {
      return parsePatchToSimpleHunks(patch);
    }
    return [];
  }, [hunks, patch]);
  const unifiedPatch = useMemo(() => {
    if (hunks && hunks.length > 0) {
      return hunksToUnifiedPatch(path, hunks, prevPath);
    }
    if (patch && patch.trim().length > 0) {
      if (/^(?:diff --git |--- )/m.test(patch)) {
        return patch;
      }
      return hunksToUnifiedPatch(path, effectiveHunks, prevPath);
    }
    return '';
  }, [effectiveHunks, hunks, patch, path, prevPath]);

  const stats = useMemo(() => {
    if (effectiveHunks.length > 0) {
      return computeDiffStats(effectiveHunks);
    }
    let added = 0;
    let removed = 0;
    for (const line of unifiedPatch.split(/\r?\n/)) {
      if (line.startsWith('+') && !line.startsWith('+++')) added += 1;
      else if (line.startsWith('-') && !line.startsWith('---')) removed += 1;
    }
    return { added, removed };
  }, [effectiveHunks, unifiedPatch]);

  const gutterCh = useMemo(
    () =>
      effectiveHunks.length > 0
        ? computeGutterCh(effectiveHunks)
        : Math.max(3, String(Math.max(1, stats.added + stats.removed)).length),
    [effectiveHunks, stats.added, stats.removed],
  );

  const renderedLineCount = useMemo(
    () =>
      effectiveHunks.length > 0
        ? countDiffRenderedLines(effectiveHunks)
        : unifiedPatch.split(/\r?\n/).length,
    [effectiveHunks, unifiedPatch],
  );

  const runtimeSupportsPierre = useMemo(() => {
    if (forceEngine === 'fallback') return false;
    if (forceEngine === 'pierre') return true;
    return isPierreDiffsRuntimeSupported();
  }, [forceEngine]);

  const diffContentHash = useMemo(
    () => hashDiffContent(unifiedPatch),
    [unifiedPatch],
  );

  const pierreFileDiff = useMemo(() => {
    if (!runtimeSupportsPierre || isBinary) return null;
    if (!unifiedPatch.trim()) return null;
    const cacheKeyPrefix = buildDiffCacheKeyPrefix(
      path,
      unifiedPatch,
      stats,
      diffContentHash,
    );
    const parsed = safeParsePierreFileDiff(unifiedPatch, cacheKeyPrefix);
    if (parsed) return parsed;
    if (!hunks && effectiveHunks.length > 0) {
      const calibratedPatch = hunksToUnifiedPatch(
        path,
        effectiveHunks,
        prevPath,
      );
      return safeParsePierreFileDiff(
        calibratedPatch,
        buildDiffCacheKeyPrefix(path, calibratedPatch, stats),
      );
    }
    return null;
  }, [
    diffContentHash,
    effectiveHunks,
    hunks,
    isBinary,
    path,
    prevPath,
    runtimeSupportsPierre,
    stats,
    unifiedPatch,
  ]);

  const usePierreEngine = pierreFileDiff !== null;
  const shouldVirtualize = renderedLineCount > LARGE_DIFF_VIRTUALIZE_THRESHOLD;

  const handlePierreLineSelected = useCallback(
    (range: SelectedLineRange | null) => {
      onLineSelected?.(range);
    },
    [onLineSelected],
  );

  const hasHunkRowActions = hasAnyHunkActionHandler(hunkActions);

  const hunkActionLabels = useMemo(
    () => ({
      stage: pick({ zh: '暂存', en: 'Stage' }),
      unstage: pick({ zh: '取消暂存', en: 'Unstage' }),
      discard: pick({ zh: '丢弃', en: 'Discard' }),
      stageAria: (idx: number) =>
        pick({ zh: `暂存变更块 #${idx + 1}`, en: `Stage hunk #${idx + 1}` }),
      unstageAria: (idx: number) =>
        pick({
          zh: `取消暂存变更块 #${idx + 1}`,
          en: `Unstage hunk #${idx + 1}`,
        }),
      discardAria: (idx: number) =>
        pick({
          zh: `丢弃变更块 #${idx + 1}`,
          en: `Discard hunk #${idx + 1}`,
        }),
    }),
    [pick],
  );

  const pierreOptions = useMemo<FileDiffOptions<LAnnotation, undefined>>(() => {
    const separatorOption: FileDiffOptions<
      LAnnotation,
      undefined
    >['hunkSeparators'] = hasHunkRowActions
      ? (hunkData: HunkData) =>
          buildPierreHunkSeparatorElement({
            hunkData,
            hunk: effectiveHunks[hunkData.hunkIndex],
            path,
            prevPath,
            actions: hunkActions,
            labels: hunkActionLabels,
          })
      : 'metadata';

    return {
      theme: ELLO_DIFF_SHIKI_THEMES,
      themeType: domTheme,
      diffStyle: activeDiffStyle,
      diffIndicators: 'classic',
      lineDiffType: 'word-alt',
      overflow: 'scroll',
      hunkSeparators: separatorOption,
      disableFileHeader: true,
      enableLineSelection,
      onLineSelected: enableLineSelection
        ? handlePierreLineSelected
        : undefined,
      unsafeCSS: ELLO_PIERRE_UNSAFE_CSS,
      onPostRender: (node) => {
        makeShadowCodeRegionsFocusable(node);
      },
    };
  }, [
    activeDiffStyle,
    domTheme,
    effectiveHunks,
    enableLineSelection,
    handlePierreLineSelected,
    hasHunkRowActions,
    hunkActionLabels,
    hunkActions,
    path,
    prevPath,
  ]);

  const pierreHostStyle = useMemo<CSSProperties>(
    () =>
      ({
        '--diffs-min-number-column-width': `${gutterCh}ch`,
      }) as CSSProperties,
    [gutterCh],
  );

  const showToggle = showViewModeToggle ?? !compact;
  const isEmpty =
    !isBinary &&
    effectiveHunks.length === 0 &&
    unifiedPatch.trim().length === 0;

  // @pierre/diffs 仅在 collapsedBefore > 0 时渲染分隔行；当第 0 个变更块从文件首行开始时，补一行齐平的 @@ 行头以承载悬停动作。
  const firstPierreHunk = pierreFileDiff?.hunks[0];
  const firstSimpleHunk = effectiveHunks[0];
  const showLeadingFirstHunkHeader =
    usePierreEngine &&
    hasHunkRowActions &&
    firstSimpleHunk !== undefined &&
    (firstPierreHunk?.collapsedBefore ?? 0) === 0;

  const fallbackNode = (
    <FallbackDiffTable
      path={path}
      prevPath={prevPath}
      hunks={effectiveHunks}
      diffStyle={activeDiffStyle}
      gutterCh={gutterCh}
      maxHeightClassName={maxHeightClassName}
      enableLineSelection={enableLineSelection}
      selectedLines={selectedLines}
      onLineSelected={onLineSelected}
      renderFallbackAnnotation={renderFallbackAnnotation}
      hunkActions={hunkActions}
    />
  );

  const scrollClassName = cn(
    maxHeightClassName,
    'min-h-0 flex-1 overflow-auto bg-card focus-visible:outline-2 focus-visible:outline-ring',
  );

  return (
    <div
      ref={containerRef}
      data-testid={testId}
      data-gutter-ch={gutterCh}
      data-diff-engine={usePierreEngine ? 'pierre' : 'fallback'}
      data-diff-style={activeDiffStyle}
      data-diff-virtualized={shouldVirtualize ? 'true' : 'false'}
      className={cn(
        'flex flex-col overflow-hidden bg-card',
        compact
          ? 'rounded-[6px] border border-border/80'
          : 'rounded-md border border-border',
        className,
      )}
    >
      {!compact && (
        <div
          data-testid="diff-standalone-header"
          className="flex items-center gap-2 border-b border-border/70 bg-muted px-2.5 py-1 font-mono text-xs"
        >
          <span className="min-w-0 flex-1 truncate select-all">{path}</span>
          <DiffStats added={stats.added} removed={stats.removed} />
          {showToggle && !isBinary && !isEmpty && (
            <div
              role="group"
              aria-label={pick({ zh: '差异视图模式', en: 'Diff layout mode' })}
              className="inline-flex h-5 shrink-0 items-center rounded-sm border border-border/80 bg-background p-0.5 font-sans text-2xs"
            >
              <button
                type="button"
                aria-pressed={activeDiffStyle === 'unified'}
                data-testid="diff-mode-unified"
                onClick={() => {
                  handleSetDiffStyle('unified');
                }}
                className={cn(
                  'inline-flex h-4 cursor-pointer items-center gap-1 rounded-[3px] px-1.5 font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                  activeDiffStyle === 'unified'
                    ? 'bg-accent text-foreground'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                <Rows2 aria-hidden className="size-3" />
                <span>{pick({ zh: '统一', en: 'Unified' })}</span>
              </button>
              {canSplit && (
                <button
                  type="button"
                  aria-pressed={activeDiffStyle === 'split'}
                  data-testid="diff-mode-split"
                  onClick={() => {
                    handleSetDiffStyle('split');
                  }}
                  className={cn(
                    'inline-flex h-4 cursor-pointer items-center gap-1 rounded-[3px] px-1.5 font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                    activeDiffStyle === 'split'
                      ? 'bg-accent text-foreground'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  <Columns2 aria-hidden className="size-3" />
                  <span>{pick({ zh: '并排', en: 'Split' })}</span>
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {showLeadingFirstHunkHeader && (
        <div
          data-hunk-header="true"
          data-hunk-index={0}
          className="group/hunk flex shrink-0 items-center justify-between gap-2 border-b border-border/60 bg-muted/65 px-2.5 py-1 font-mono text-2xs text-muted-foreground select-none"
        >
          <span className="min-w-0 truncate">
            {formatHunkHeader(firstSimpleHunk)}
          </span>
          <InlineHunkActions
            path={path}
            prevPath={prevPath}
            hunk={firstSimpleHunk}
            hunkIndex={0}
            actions={hunkActions}
          />
        </div>
      )}

      {isBinary ? (
        <div
          data-testid="diff-binary-placeholder"
          className="flex items-center justify-center gap-2 px-4 py-8 font-sans text-xs text-muted-foreground"
        >
          <FileCode2 aria-hidden className="size-4 opacity-65" />
          <span>
            {pick({
              zh: '二进制文件，无法展示文本差异',
              en: 'Binary file diff cannot be displayed as text',
            })}
          </span>
        </div>
      ) : isEmpty ? (
        <div
          data-testid="diff-empty-placeholder"
          className="flex items-center justify-center px-4 py-8 font-sans text-xs text-muted-foreground"
        >
          {emptyLabel ??
            pick({
              zh: '当前文件无差异变更',
              en: 'No diff changes for this file',
            })}
        </div>
      ) : usePierreEngine ? (
        <DiffRenderErrorBoundary
          resetKey={`${path}:${activeDiffStyle}:${domTheme}:${unifiedPatch.length}:${diffContentHash}`}
          fallback={fallbackNode}
        >
          <PierreFileDiffSurface<LAnnotation>
            fileDiff={pierreFileDiff}
            options={pierreOptions}
            style={pierreHostStyle}
            scrollClassName={scrollClassName}
            shouldVirtualize={shouldVirtualize}
            lineAnnotations={lineAnnotations}
            renderAnnotation={renderAnnotation}
            selectedLines={selectedLines}
          />
        </DiffRenderErrorBoundary>
      ) : (
        fallbackNode
      )}
    </div>
  );
}

export const PierreDiffViewer = memo(
  PierreDiffViewerInner,
) as typeof PierreDiffViewerInner;

export function DiffStats({
  added,
  removed,
}: {
  added: number;
  removed: number;
}) {
  return (
    <span className="shrink-0 font-mono text-xs tabular-nums">
      <span className="text-diff-add-fg">+{added}</span>{' '}
      <span className="text-diff-del-fg">−{removed}</span>
    </span>
  );
}
