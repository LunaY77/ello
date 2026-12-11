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
  splitMermaidBlocks,
} from './markdown-preview-helpers';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { useWorktreeFile, useWorktreeGitDiff } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { SpaceFileViewMode } from '@/store/workbench';
import { cn } from '@/utils/cn';

const STREAMDOWN_PLUGINS = { code, cjk };
const SHIKI_THEMES: ['github-light', 'github-dark'] = [
  'github-light',
  'github-dark',
];

interface ParsedFlowEdge {
  from: string;
  to: string;
  label?: string;
}

function parseSimpleMermaidFlow(source: string): {
  nodes: string[];
  edges: ParsedFlowEdge[];
} {
  const nodes: string[] = [];
  const nodeSet = new Set<string>();
  const edges: ParsedFlowEdge[] = [];
  const addNode = (name: string) => {
    const clean = name.trim().replace(/^["'[]+|["'\]]+$/g, '');
    if (!clean) return '';
    if (!nodeSet.has(clean)) {
      nodeSet.add(clean);
      nodes.push(clean);
    }
    return clean;
  };
  for (const rawLine of source.split('\n')) {
    const line = rawLine.trim();
    if (
      !line ||
      line.startsWith('%%') ||
      /^(flowchart|graph|sequenceDiagram|subgraph|end)\b/i.test(line)
    ) {
      continue;
    }
    const arrowMatch =
      /^([^\s\-=]+(?:\[[^\]]+\])?)\s*(?:-->|-->>|->>|->)\s*(?:\|([^|]+)\|\s*)?([^\s;]+(?:\[[^\]]+\])?)/.exec(
        line,
      );
    if (arrowMatch?.[1] && arrowMatch[3]) {
      const from = addNode(
        arrowMatch[1].replace(/\[[^\]]+\]/, (m) => m.slice(1, -1)),
      );
      const to = addNode(
        arrowMatch[3].replace(/\[[^\]]+\]/, (m) => m.slice(1, -1)),
      );
      if (from && to) {
        edges.push({ from, to, label: arrowMatch[2]?.trim() });
      }
    }
  }
  return { nodes, edges };
}

function MermaidInteractiveCanvas({
  source,
  zoom,
  pan,
  onWheel,
  onPointerDown,
  onPointerMove,
  onPointerUp,
}: {
  source: string;
  zoom: number;
  pan: { x: number; y: number };
  onWheel: (e: ReactWheelEvent<HTMLDivElement>) => void;
  onPointerDown: (e: ReactPointerEvent<HTMLDivElement>) => void;
  onPointerMove: (e: ReactPointerEvent<HTMLDivElement>) => void;
  onPointerUp: () => void;
}) {
  const parsed = useMemo(() => parseSimpleMermaidFlow(source), [source]);

  return (
    <div
      data-testid="mermaid-viewport"
      onWheel={onWheel}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerUp}
      className="relative min-h-[180px] cursor-grab overflow-hidden rounded-b-lg bg-background/60 select-none active:cursor-grabbing"
    >
      <div
        style={{
          transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})`,
          transformOrigin: 'center center',
        }}
        className="flex min-h-[180px] items-center justify-center p-4 transition-transform duration-75"
      >
        {parsed.nodes.length > 0 ? (
          <svg
            role="img"
            aria-label="Mermaid diagram"
            viewBox={`0 0 ${Math.max(360, parsed.nodes.length * 148)} 140`}
            className="h-auto max-w-full overflow-visible"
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
              const fromIdx = parsed.nodes.indexOf(edge.from);
              const toIdx = parsed.nodes.indexOf(edge.to);
              if (fromIdx < 0 || toIdx < 0) return null;
              const x1 = 24 + fromIdx * 148 + 116;
              const x2 = 24 + toIdx * 148;
              const y = 70;
              return (
                <g key={`${edge.from}-${edge.to}-${idx}`}>
                  <line
                    x1={x1}
                    y1={y}
                    x2={x2}
                    y2={y}
                    strokeWidth={1.5}
                    className="stroke-muted-foreground"
                    markerEnd="url(#ello-mermaid-arrow)"
                  />
                  {edge.label && (
                    <text
                      x={(x1 + x2) / 2}
                      y={y - 8}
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
              const x = 24 + idx * 148;
              const y = 48;
              return (
                <g key={node}>
                  <rect
                    x={x}
                    y={y}
                    width={116}
                    height={44}
                    rx={8}
                    className="fill-card stroke-border"
                    strokeWidth={1.25}
                  />
                  <text
                    x={x + 58}
                    y={y + 26}
                    textAnchor="middle"
                    className="fill-foreground text-[11px] font-medium"
                  >
                    {node.length > 16 ? `${node.slice(0, 15)}…` : node}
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
        className="my-3 rounded-lg border border-border bg-card"
      >
        <div className="flex h-8 items-center justify-between border-b border-border px-2.5 text-2xs text-muted-foreground">
          <span className="font-mono font-medium text-foreground">Mermaid</span>
          <div className="flex items-center gap-1">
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
        <DialogContent className="max-w-4xl">
          <DialogHeader>
            <DialogTitle className="flex items-center justify-between pr-8 text-sm">
              <span>
                {pick({
                  zh: 'Mermaid 图表全屏视图',
                  en: 'Mermaid Diagram Fullscreen',
                })}
              </span>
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
            </DialogTitle>
          </DialogHeader>
          <MermaidInteractiveCanvas
            source={source}
            zoom={zoom}
            pan={pan}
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
export function MarkdownRichPreview({
  filePath,
  worktreeId,
  viewMode,
  onViewModeChange,
  sourceSlot,
  contentOverride,
  diffOverride,
}: MarkdownRichPreviewProps) {
  const { pick } = useI18n();
  const [tocOpen, setTocOpen] = useState(true);
  const [copied, setCopied] = useState(false);

  const fileQuery = useWorktreeFile(
    contentOverride === undefined ? (worktreeId ?? null) : null,
    filePath,
  );
  const diffQuery = useWorktreeGitDiff(
    diffOverride === undefined ? (worktreeId ?? null) : null,
    { path: filePath, include_hunks: true },
    diffOverride === undefined && viewMode === 'diff' && Boolean(worktreeId),
  );

  const markdownContent = contentOverride ?? fileQuery.data?.content ?? '';
  const tocItems = useMemo(
    () => extractMarkdownToc(markdownContent),
    [markdownContent],
  );
  const segments = useMemo(
    () => splitMermaidBlocks(markdownContent),
    [markdownContent],
  );

  const diffLines = useMemo(() => {
    if (diffOverride !== undefined) {
      return diffOverride.split('\n');
    }
    const files = diffQuery.data?.files ?? [];
    const target = files[0];
    if (!target) return [];
    const out: string[] = [];
    for (const hunk of target.hunks ?? []) {
      if (hunk.header) out.push(hunk.header);
      for (const line of hunk.lines ?? []) {
        const prefix =
          line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' ';
        out.push(`${prefix}${line.text}`);
      }
    }
    return out;
  }, [diffOverride, diffQuery.data?.files]);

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
      data-testid="markdown-rich-preview"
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
                setTocOpen((v) => !v);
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
        <div className="min-h-0 flex-1 overflow-auto p-3 font-mono text-xs">
          {diffLines.length === 0 ? (
            <div className="flex h-full items-center justify-center text-muted-foreground">
              {pick({
                zh: '当前文件无未提交差异',
                en: 'No uncommitted diff for this file',
              })}
            </div>
          ) : (
            <div className="overflow-hidden rounded-md border border-border">
              {diffLines.map((line, index) => {
                const isAdd = line.startsWith('+') && !line.startsWith('+++');
                const isDel = line.startsWith('-') && !line.startsWith('---');
                return (
                  <div
                    key={index}
                    className={cn(
                      'px-3 py-0.5 whitespace-pre',
                      isAdd && 'bg-diff-add-bg text-diff-add-fg',
                      isDel && 'bg-diff-del-bg text-diff-del-fg',
                      !isAdd && !isDel && 'text-muted-foreground',
                    )}
                  >
                    {line || ' '}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      ) : (
        <div className="flex min-h-0 flex-1 overflow-hidden">
          <div className="min-w-0 flex-1 overflow-y-auto px-6 py-5">
            {fileQuery.isLoading && contentOverride === undefined ? (
              <div className="text-xs text-muted-foreground">
                {pick({ zh: '正在加载文档…', en: 'Loading document…' })}
              </div>
            ) : !markdownContent ? (
              <div className="text-xs text-muted-foreground">
                {pick({ zh: '文档为空', en: 'Document is empty' })}
              </div>
            ) : (
              <article className="mx-auto max-w-[72ch] text-sm leading-relaxed text-foreground">
                {segments.map((seg, idx) =>
                  seg.kind === 'mermaid' ? (
                    <MermaidDiagramCard key={`m-${idx}`} source={seg.content} />
                  ) : (
                    <Streamdown
                      key={`md-${idx}`}
                      className="ello-markdown"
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

          {/* 可折叠吸顶大纲（TOC） */}
          {tocOpen && tocItems.length > 0 && (
            <aside
              data-testid="markdown-toc"
              aria-label={pick({ zh: '文档大纲', en: 'Table of contents' })}
              className="w-[184px] shrink-0 overflow-y-auto border-l border-border bg-card/50 px-3 py-3"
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
                        const target = document.getElementById(item.id);
                        target?.scrollIntoView({ behavior: 'smooth' });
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
