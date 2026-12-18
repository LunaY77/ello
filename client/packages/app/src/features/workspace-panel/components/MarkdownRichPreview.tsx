import { cjk } from '@streamdown/cjk';
import { code } from '@streamdown/code';
import {
  Check,
  Code2,
  Copy,
  Eye,
  GitCompareArrows,
  ListTree,
  Maximize2,
  Minimize2,
  RotateCcw,
  ZoomIn,
  ZoomOut,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  type WheelEvent as ReactWheelEvent,
} from 'react';
import { Streamdown } from 'streamdown';

import {
  extractMarkdownToc,
  nextMarkdownHeadingSlug,
  parseSimpleMermaidFlow,
  splitMermaidBlocks,
} from './markdown-preview-helpers';

import { apiHunksToSimpleHunks, PierreDiffViewer } from '@/components/diff';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  useResolvedWorkspaceFile,
  useWorktreeGitDiff,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { describeError } from '@/lib/errors';
import type { SpaceFileViewMode } from '@/store/workbench';
import { cn } from '@/utils/cn';

const STREAMDOWN_PLUGINS = { code, cjk };
const SHIKI_THEMES: ['github-light', 'github-dark'] = [
  'github-light',
  'github-dark',
];

const MERMAID_NODE_WIDTH = 136;
const MERMAID_NODE_HEIGHT = 44;
const MERMAID_NODE_GAP = 36;
const MERMAID_NODE_STEP = MERMAID_NODE_WIDTH + MERMAID_NODE_GAP;
const MERMAID_PAD_X = 24;

function MermaidInteractiveCanvas({
  source,
  zoom,
  pan,
  fullscreen = false,
  onWheel,
  onPointerDown,
  onPointerMove,
  onPointerUp,
}: {
  source: string;
  zoom: number;
  pan: { x: number; y: number };
  fullscreen?: boolean;
  onWheel: (e: ReactWheelEvent<HTMLDivElement>) => void;
  onPointerDown: (e: ReactPointerEvent<HTMLDivElement>) => void;
  onPointerMove: (e: ReactPointerEvent<HTMLDivElement>) => void;
  onPointerUp: () => void;
}) {
  const parsed = useMemo(() => parseSimpleMermaidFlow(source), [source]);
  const nodeIndexById = useMemo(
    () => new Map(parsed.nodes.map((node, idx) => [node.id, idx])),
    [parsed.nodes],
  );
  const svgWidth = Math.max(
    360,
    MERMAID_PAD_X * 2 +
      parsed.nodes.length * MERMAID_NODE_STEP -
      MERMAID_NODE_GAP,
  );

  return (
    <div
      data-testid="mermaid-viewport"
      data-fullscreen={fullscreen ? 'true' : 'false'}
      onWheel={onWheel}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerUp}
      className={cn(
        'relative cursor-grab overflow-hidden bg-background/60 select-none active:cursor-grabbing',
        fullscreen
          ? 'min-h-0 w-full flex-1 rounded-lg border border-border'
          : 'min-h-[180px] rounded-b-lg',
      )}
    >
      <div
        style={{
          transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
          transformOrigin: 'center center',
        }}
        className={cn(
          'flex items-center justify-center transition-transform duration-75',
          fullscreen ? 'h-full w-full p-6' : 'min-h-[180px] p-4',
        )}
      >
        {parsed.nodes.length > 0 ? (
          <svg
            role="img"
            aria-label="Mermaid diagram"
            viewBox={`0 0 ${svgWidth} 140`}
            preserveAspectRatio="xMidYMid meet"
            className={cn(
              'overflow-visible',
              fullscreen
                ? 'h-full max-h-full w-full max-w-full'
                : 'h-auto max-w-full',
            )}
          >
            <defs>
              <marker
                id="ello-mermaid-arrow"
                viewBox="0 0 10 10"
                refX="8"
                refY="5"
                markerWidth="6"
                markerHeight="6"
                orient="auto-start-reverse"
              >
                <path
                  d="M 0 1 L 10 5 L 0 9 z"
                  className="fill-muted-foreground"
                />
              </marker>
            </defs>
            {parsed.edges.map((edge, idx) => {
              const fromIdx = nodeIndexById.get(edge.from);
              const toIdx = nodeIndexById.get(edge.to);
              if (fromIdx === undefined || toIdx === undefined) return null;
              const isForwardAdjacent = toIdx === fromIdx + 1;
              const y = 70;
              const x1 =
                toIdx >= fromIdx
                  ? MERMAID_PAD_X +
                    fromIdx * MERMAID_NODE_STEP +
                    MERMAID_NODE_WIDTH
                  : MERMAID_PAD_X + fromIdx * MERMAID_NODE_STEP;
              const x2 =
                toIdx >= fromIdx
                  ? MERMAID_PAD_X + toIdx * MERMAID_NODE_STEP
                  : MERMAID_PAD_X +
                    toIdx * MERMAID_NODE_STEP +
                    MERMAID_NODE_WIDTH;
              const midX = (x1 + x2) / 2;
              const arcControlY = toIdx > fromIdx ? 18 : 124;
              return (
                <g
                  key={`${edge.from}-${edge.to}-${idx}`}
                  data-mermaid-edge={`${edge.from}->${edge.to}`}
                >
                  {isForwardAdjacent ? (
                    <line
                      x1={x1}
                      y1={y}
                      x2={x2}
                      y2={y}
                      strokeWidth={1.5}
                      className="stroke-muted-foreground"
                      markerEnd="url(#ello-mermaid-arrow)"
                    />
                  ) : (
                    <path
                      d={`M ${x1} ${y} Q ${midX} ${arcControlY} ${x2} ${y}`}
                      fill="none"
                      strokeWidth={1.5}
                      className="stroke-muted-foreground"
                      markerEnd="url(#ello-mermaid-arrow)"
                    />
                  )}
                  {edge.label && (
                    <text
                      x={midX}
                      y={isForwardAdjacent ? y - 8 : arcControlY}
                      textAnchor="middle"
                      className="fill-muted-foreground text-[10px]"
                    >
                      {edge.label}
                    </text>
                  )}
                </g>
              );
            })}
            {parsed.nodes.map((node, idx) => {
              const x = MERMAID_PAD_X + idx * MERMAID_NODE_STEP;
              const y = 48;
              const displayLabel =
                node.label.length > 18
                  ? `${node.label.slice(0, 17)}…`
                  : node.label;
              return (
                <g key={node.id} data-mermaid-node-id={node.id}>
                  <title>{node.label}</title>
                  <rect
                    x={x}
                    y={y}
                    width={MERMAID_NODE_WIDTH}
                    height={MERMAID_NODE_HEIGHT}
                    rx={8}
                    className="fill-card stroke-border"
                    strokeWidth={1.25}
                  />
                  <text
                    x={x + MERMAID_NODE_WIDTH / 2}
                    y={y + 26}
                    textAnchor="middle"
                    className="fill-foreground text-[11px] font-medium"
                  >
                    {displayLabel}
                  </text>
                </g>
              );
            })}
          </svg>
        ) : (
          <pre className="m-0 max-w-full overflow-x-auto font-mono text-xs text-foreground">
            {source}
          </pre>
        )}
      </div>
    </div>
  );
}

function MermaidDiagramCard({ source }: { source: string }) {
  const { pick } = useI18n();
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const [fullscreen, setFullscreen] = useState(false);
  const dragRef = useRef<{
    active: boolean;
    startX: number;
    startY: number;
    originX: number;
    originY: number;
  }>({ active: false, startX: 0, startY: 0, originX: 0, originY: 0 });

  const clampZoom = (next: number) => Math.min(3, Math.max(0.4, next));

  const handleWheel = useCallback((e: ReactWheelEvent<HTMLDivElement>) => {
    if (!e.ctrlKey && !e.metaKey) return;
    e.preventDefault();
    const delta = e.deltaY < 0 ? 0.15 : -0.15;
    setZoom((prev) => clampZoom(Number((prev + delta).toFixed(2))));
  }, []);

  const handlePointerDown = useCallback(
    (e: ReactPointerEvent<HTMLDivElement>) => {
      dragRef.current = {
        active: true,
        startX: e.clientX,
        startY: e.clientY,
        originX: pan.x,
        originY: pan.y,
      };
    },
    [pan.x, pan.y],
  );

  const handlePointerMove = useCallback(
    (e: ReactPointerEvent<HTMLDivElement>) => {
      if (!dragRef.current.active) return;
      setPan({
        x: dragRef.current.originX + (e.clientX - dragRef.current.startX),
        y: dragRef.current.originY + (e.clientY - dragRef.current.startY),
      });
    },
    [],
  );

  const handlePointerUp = useCallback(() => {
    dragRef.current.active = false;
  }, []);

  const resetView = useCallback(() => {
    setZoom(1);
    setPan({ x: 0, y: 0 });
  }, []);

  return (
    <>
      <div
        data-testid="mermaid-diagram-card"
        className="my-3 overflow-hidden rounded-lg border border-border bg-card"
      >
        <div className="flex min-h-8 min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-1 border-b border-border px-2 text-2xs text-muted-foreground">
          <span className="shrink-0 font-mono font-medium text-foreground">
            Mermaid
          </span>
          <div className="flex shrink-0 items-center gap-0.5">
            <span className="px-1 font-mono tabular-nums">
              {Math.round(zoom * 100)}%
            </span>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({ zh: '缩小图表', en: 'Zoom out diagram' })}
              onClick={() => {
                setZoom((z) => clampZoom(Number((z - 0.2).toFixed(2))));
              }}
            >
              <ZoomOut className="size-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({ zh: '放大图表', en: 'Zoom in diagram' })}
              onClick={() => {
                setZoom((z) => clampZoom(Number((z + 0.2).toFixed(2))));
              }}
            >
              <ZoomIn className="size-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({ zh: '重置视图', en: 'Reset diagram view' })}
              onClick={resetView}
            >
              <RotateCcw className="size-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({
                zh: '全屏查看图表',
                en: 'Fullscreen diagram',
              })}
              onClick={() => {
                setFullscreen(true);
              }}
            >
              <Maximize2 className="size-3.5" />
            </Button>
          </div>
        </div>
        <MermaidInteractiveCanvas
          source={source}
          zoom={zoom}
          pan={pan}
          onWheel={handleWheel}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerUp}
        />
      </div>

      <Dialog open={fullscreen} onOpenChange={setFullscreen}>
        <DialogContent
          data-testid="mermaid-fullscreen-dialog"
          className="flex h-[calc(100vh-32px)] w-[calc(100vw-32px)] max-w-[calc(100vw-32px)] flex-col gap-3 p-4 sm:max-w-[calc(100vw-32px)]"
        >
          <DialogHeader className="shrink-0">
            <DialogTitle className="flex items-center justify-between gap-2 pr-8 text-sm">
              <span>
                {pick({
                  zh: 'Mermaid 图表全屏视图',
                  en: 'Mermaid Diagram Fullscreen',
                })}
              </span>
              <div className="flex items-center gap-1">
                <span className="px-1 font-mono text-xs text-muted-foreground tabular-nums">
                  {Math.round(zoom * 100)}%
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={pick({ zh: '缩小图表', en: 'Zoom out diagram' })}
                  onClick={() => {
                    setZoom((z) => clampZoom(Number((z - 0.2).toFixed(2))));
                  }}
                >
                  <ZoomOut className="size-3.5" />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={pick({ zh: '放大图表', en: 'Zoom in diagram' })}
                  onClick={() => {
                    setZoom((z) => clampZoom(Number((z + 0.2).toFixed(2))));
                  }}
                >
                  <ZoomIn className="size-3.5" />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={pick({
                    zh: '重置视图',
                    en: 'Reset diagram view',
                  })}
                  onClick={resetView}
                >
                  <RotateCcw className="size-3.5" />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={() => {
                    setFullscreen(false);
                  }}
                >
                  <Minimize2 className="mr-1 size-3.5" />
                  {pick({ zh: '退出全屏', en: 'Exit fullscreen' })}
                </Button>
              </div>
            </DialogTitle>
          </DialogHeader>
          <MermaidInteractiveCanvas
            source={source}
            zoom={zoom}
            pan={pan}
            fullscreen
            onWheel={handleWheel}
            onPointerDown={handlePointerDown}
            onPointerMove={handlePointerMove}
            onPointerUp={handlePointerUp}
          />
        </DialogContent>
      </Dialog>
    </>
  );
}

export interface MarkdownRichPreviewProps {
  filePath: string;
  worktreeId?: string | null;
  viewMode: SpaceFileViewMode;
  onViewModeChange: (mode: SpaceFileViewMode) => void;
  /** 源码模式插槽（由上层路由传入 `CodeBrowserPanel`，保持单向架构）。 */
  sourceSlot?: ReactNode;
  /** 可选：缺少工作区绑定时的引导回调。 */
  onBindWorktree?: () => void;
  /** 测试/Storybook 直接注入 Markdown 内容。 */
  contentOverride?: string;
  /** 测试/Storybook 直接注入 Diff 文本。 */
  diffOverride?: string;
}

/**
 * 右分屏 Markdown 富预览标签页：
 * - 顶栏提供 `预览 | 源码 | Diff` 三态切换 + 可折叠吸顶大纲（TOC）+ 复制路径；
 * - 内置 Mermaid 滚轮/按钮缩放、拖拽平移与全屏查看；
 * - 带 `:line` 时由上层路由自动切至 `source` 模式并高亮闪烁。
 */
const NARROW_PREVIEW_BREAKPOINT_PX = 560;

export function MarkdownRichPreview({
  filePath,
  worktreeId,
  viewMode,
  onViewModeChange,
  sourceSlot,
  onBindWorktree,
  contentOverride,
  diffOverride,
}: MarkdownRichPreviewProps) {
  const { pick } = useI18n();
  const containerRef = useRef<HTMLElement>(null);
  const articleRef = useRef<HTMLElement>(null);
  const [isNarrow, setIsNarrow] = useState(false);
  const [userTocOverride, setUserTocOverride] = useState<boolean | null>(null);
  const [copied, setCopied] = useState(false);

  // 检测预览容器宽度：< 560px 窄分屏下默认收起 TOC，展开时改浮层避免挤压正文
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const syncWidth = (width: number) => {
      if (width <= 0) return;
      const nextNarrow = width < NARROW_PREVIEW_BREAKPOINT_PX;
      setIsNarrow((prev) => {
        if (prev !== nextNarrow) {
          setUserTocOverride(null);
        }
        return nextNarrow;
      });
    };
    syncWidth(el.getBoundingClientRect().width);
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver((entries) => {
      const width =
        entries[0]?.contentRect.width ?? el.getBoundingClientRect().width;
      syncWidth(width);
    });
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, []);

  const tocOpen = userTocOverride ?? !isNarrow;

  const fileQuery = useResolvedWorkspaceFile(
    contentOverride === undefined ? (worktreeId ?? null) : null,
    filePath,
    contentOverride === undefined,
  );
  const resolvedDiffWorktreeId =
    fileQuery.resolvedWorktreeId ?? worktreeId ?? null;
  const resolvedDiffPath = fileQuery.resolvedPath || filePath;
  const diffQuery = useWorktreeGitDiff(
    diffOverride === undefined ? resolvedDiffWorktreeId : null,
    { path: resolvedDiffPath, include_hunks: true },
    diffOverride === undefined &&
      viewMode === 'diff' &&
      Boolean(resolvedDiffWorktreeId) &&
      !fileQuery.isReadOnlyLocal,
  );

  const markdownContent = contentOverride ?? fileQuery.data?.content ?? '';
  const isRemotePreview = contentOverride === undefined;
  const isMissingWorktree =
    isRemotePreview &&
    !fileQuery.isReadOnlyLocal &&
    !fileQuery.resolvedWorktreeId;
  const isPreviewLoading =
    isRemotePreview &&
    !isMissingWorktree &&
    (fileQuery.isLoading ||
      (!fileQuery.isError && fileQuery.data === undefined));
  const isPreviewError =
    isRemotePreview && !isMissingWorktree && fileQuery.isError;
  const isDocumentEmpty = isRemotePreview
    ? fileQuery.data !== undefined && markdownContent === ''
    : markdownContent === '';
  const previewErrorMessage = isPreviewError
    ? fileQuery.error
      ? describeError(fileQuery.error).text
      : pick({ zh: '文档加载失败', en: 'Failed to load document' })
    : '';
  const tocItems = useMemo(
    () => extractMarkdownToc(markdownContent),
    [markdownContent],
  );
  const segments = useMemo(
    () => splitMermaidBlocks(markdownContent),
    [markdownContent],
  );

  // 为渲染后的 Markdown 标题注入与 extractMarkdownToc 一致的确定性 id/data-toc-id，确保 TOC 点击平滑跳转
  useLayoutEffect(() => {
    if (viewMode !== 'preview' || !articleRef.current) return;
    const headings = Array.from(
      articleRef.current.querySelectorAll<HTMLHeadingElement>('h1, h2, h3'),
    );
    const slugCount = new Map<string, number>();
    for (const heading of headings) {
      const id = nextMarkdownHeadingSlug(heading.textContent, slugCount);
      heading.id = id;
      heading.dataset.tocId = id;
    }
  }, [markdownContent, viewMode]);

  const handleJumpToHeading = useCallback(
    (id: string) => {
      const scopedTarget = Array.from(
        articleRef.current?.querySelectorAll<HTMLElement>('[data-toc-id]') ??
          [],
      ).find((el) => el.dataset.tocId === id);
      const target = scopedTarget ?? document.getElementById(id);
      target?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      if (isNarrow) {
        setUserTocOverride(false);
      }
    },
    [isNarrow],
  );

  const markdownDiffEntry = diffQuery.data?.files[0] ?? null;
  const markdownDiffHunks = useMemo(
    () => apiHunksToSimpleHunks(markdownDiffEntry?.hunks),
    [markdownDiffEntry?.hunks],
  );
  const hasMarkdownDiff =
    (diffOverride !== undefined && diffOverride.trim().length > 0) ||
    markdownDiffHunks.length > 0 ||
    Boolean(markdownDiffEntry?.is_binary);

  const fileName = filePath.split('/').pop() || filePath;

  const handleCopyPath = useCallback(() => {
    if (typeof navigator !== 'undefined') {
      void navigator.clipboard.writeText(filePath);
    }
    setCopied(true);
    setTimeout(() => {
      setCopied(false);
    }, 1200);
  }, [filePath]);

  return (
    <section
      ref={containerRef}
      data-testid="markdown-rich-preview"
      data-narrow={isNarrow ? 'true' : 'false'}
      aria-label={fileName}
      className="flex h-full min-h-0 flex-col bg-background"
    >
      {/* 32px 顶栏 */}
      <header className="flex h-8 shrink-0 items-center justify-between gap-2 border-b border-border bg-card px-2.5">
        <div className="flex min-w-0 items-center gap-1.5">
          <span
            title={filePath}
            className="truncate font-mono text-xs font-medium text-foreground"
          >
            {fileName}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={pick({ zh: '复制文件路径', en: 'Copy file path' })}
            onClick={handleCopyPath}
          >
            {copied ? (
              <Check className="size-3 text-success" />
            ) : (
              <Copy className="size-3 text-muted-foreground" />
            )}
          </Button>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {/* 预览 | 源码 | Diff 三态切换 */}
          <div
            role="tablist"
            aria-label={pick({ zh: '文档视图模式', en: 'Document view mode' })}
            className="inline-flex h-6 items-center rounded-md border border-border bg-muted p-0.5 text-2xs"
          >
            {(
              [
                {
                  id: 'preview',
                  label: pick({ zh: '预览', en: 'Preview' }),
                  icon: Eye,
                },
                {
                  id: 'source',
                  label: pick({ zh: '源码', en: 'Source' }),
                  icon: Code2,
                },
                {
                  id: 'diff',
                  label: 'Diff',
                  icon: GitCompareArrows,
                },
              ] as const
            ).map(({ id, label, icon: Icon }) => {
              const active = viewMode === id;
              return (
                <button
                  key={id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  data-view-mode={id}
                  onClick={() => {
                    onViewModeChange(id);
                  }}
                  className={cn(
                    'inline-flex h-5 cursor-pointer items-center gap-1 rounded-[4px] px-2 font-medium transition-colors',
                    active
                      ? 'bg-background text-foreground'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  <Icon aria-hidden className="size-3" />
                  <span>{label}</span>
                </button>
              );
            })}
          </div>

          {viewMode === 'preview' && tocItems.length > 0 && (
            <Button
              type="button"
              variant={tocOpen ? 'secondary' : 'ghost'}
              size="icon-xs"
              aria-label={pick({
                zh: '切换大纲目录',
                en: 'Toggle table of contents',
              })}
              aria-pressed={tocOpen}
              onClick={() => {
                setUserTocOverride(!tocOpen);
              }}
            >
              <ListTree className="size-3.5" />
            </Button>
          )}
        </div>
      </header>

      {/* 主内容区 */}
      {viewMode === 'source' ? (
        <div className="min-h-0 flex-1 overflow-hidden">
          {sourceSlot ?? (
            <pre className="h-full overflow-auto p-4 font-mono text-xs whitespace-pre text-foreground">
              {markdownContent}
            </pre>
          )}
        </div>
      ) : viewMode === 'diff' ? (
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden p-3">
          {!hasMarkdownDiff ? (
            <div className="flex h-full items-center justify-center font-sans text-xs text-muted-foreground">
              {pick({
                zh: '当前文件无未提交差异',
                en: 'No uncommitted diff for this file',
              })}
            </div>
          ) : (
            <PierreDiffViewer
              path={resolvedDiffPath}
              prevPath={markdownDiffEntry?.old_path}
              hunks={diffOverride === undefined ? markdownDiffHunks : undefined}
              patch={diffOverride}
              isBinary={Boolean(markdownDiffEntry?.is_binary)}
              maxHeightClassName="min-h-0 flex-1"
              className="h-full"
              testId="markdown-diff-view"
              emptyLabel={pick({
                zh: '当前文件无未提交差异',
                en: 'No uncommitted diff for this file',
              })}
            />
          )}
        </div>
      ) : (
        <div className="relative flex min-h-0 flex-1 overflow-hidden">
          <div
            className={cn(
              'min-w-0 flex-1 overflow-y-auto',
              isNarrow ? 'px-3.5 py-4' : 'px-6 py-5',
            )}
          >
            {isPreviewLoading ? (
              <div
                data-testid="markdown-preview-loading"
                className="text-xs text-muted-foreground"
              >
                {pick({ zh: '正在加载文档…', en: 'Loading document…' })}
              </div>
            ) : isMissingWorktree ? (
              <div
                data-testid="markdown-preview-no-workspace"
                className="flex flex-col items-start gap-2.5 text-xs text-muted-foreground"
              >
                <span>
                  {pick({
                    zh: '未绑定工作区，无法解析文档路径',
                    en: 'No workspace bound; unable to resolve document path',
                  })}
                </span>
                {onBindWorktree && (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    onClick={onBindWorktree}
                  >
                    {pick({ zh: '绑定工作目录', en: 'Bind workspace' })}
                  </Button>
                )}
              </div>
            ) : isPreviewError ? (
              <div
                role="alert"
                data-testid="markdown-preview-error"
                className="flex flex-col items-start gap-2.5 text-xs text-destructive"
              >
                <span>{previewErrorMessage}</span>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  onClick={() => {
                    void fileQuery.refetch();
                  }}
                >
                  {pick({ zh: '重试', en: 'Retry' })}
                </Button>
              </div>
            ) : isDocumentEmpty ? (
              <div
                data-testid="markdown-preview-empty"
                className="text-xs text-muted-foreground"
              >
                {pick({ zh: '文档为空', en: 'Document is empty' })}
              </div>
            ) : (
              <article
                ref={articleRef}
                className="mx-auto max-w-[72ch] min-w-0 text-sm leading-relaxed [overflow-wrap:anywhere] text-foreground [&_code]:[overflow-wrap:anywhere] [&_h1]:[overflow-wrap:anywhere] [&_h2]:[overflow-wrap:anywhere] [&_h3]:[overflow-wrap:anywhere]"
              >
                {segments.map((seg, idx) =>
                  seg.kind === 'mermaid' ? (
                    <MermaidDiagramCard key={`m-${idx}`} source={seg.content} />
                  ) : (
                    <Streamdown
                      key={`md-${idx}`}
                      className="ello-markdown min-w-0"
                      plugins={STREAMDOWN_PLUGINS}
                      shikiTheme={SHIKI_THEMES}
                    >
                      {seg.content}
                    </Streamdown>
                  ),
                )}
              </article>
            )}
          </div>

          {/* 宽屏吸顶侧栏 TOC；< 560px 窄分屏切换为浮层面板，绝不挤压正文宽度 */}
          {tocOpen && tocItems.length > 0 && (
            <aside
              data-testid="markdown-toc"
              data-toc-layout={isNarrow ? 'overlay' : 'sidebar'}
              aria-label={pick({ zh: '文档大纲', en: 'Table of contents' })}
              className={cn(
                'overflow-y-auto px-3 py-3',
                isNarrow
                  ? 'absolute top-2 right-2 z-20 max-h-[65%] w-[220px] max-w-[calc(100%-16px)] rounded-lg border border-border bg-popover/95 shadow-md backdrop-blur-xs'
                  : 'w-[184px] shrink-0 border-l border-border bg-card/50',
              )}
            >
              <div className="mb-2 text-2xs font-medium text-muted-foreground uppercase">
                {pick({ zh: '大纲', en: 'Outline' })}
              </div>
              <ul className="space-y-1">
                {tocItems.map((item) => (
                  <li
                    key={item.id}
                    style={{ paddingLeft: `${(item.level - 1) * 10}px` }}
                  >
                    <button
                      type="button"
                      onClick={() => {
                        handleJumpToHeading(item.id);
                      }}
                      className="w-full cursor-pointer truncate text-left text-xs text-muted-foreground transition-colors hover:text-foreground"
                    >
                      {item.text}
                    </button>
                  </li>
                ))}
              </ul>
            </aside>
          )}
        </div>
      )}
    </section>
  );
}
