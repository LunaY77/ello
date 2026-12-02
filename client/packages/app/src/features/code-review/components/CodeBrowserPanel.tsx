import {
  ChevronRight,
  FileCode2,
  FolderTree,
  MessageSquare,
  Quote,
  RefreshCw,
  Search,
} from 'lucide-react';
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { toast } from 'sonner';

import {
  baseName,
  formatLineRange,
  tokenizeLine,
  type TokenKind,
} from '../model/syntax-highlight';

import { InlineCommentEditor, SavedCommentCard } from './CodeCommentCard';
import { CodeTreeDrawer, type CodeDrawerMode } from './CodeTreeDrawer';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { CodeComment } from '@/lib/api';
import { isMac } from '@/lib/platform';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const TOKEN_CLASSES: Record<TokenKind, string> = {
  plain: 'text-foreground',
  kw: 'text-hl-kw',
  str: 'text-hl-str',
  fn: 'text-hl-fn',
  cls: 'text-hl-cls',
  com: 'text-hl-com italic',
  num: 'text-hl-num',
};

interface LineSelection {
  anchor: number;
  focus: number;
}

interface EditingRange {
  start: number;
  end: number;
}

export interface CodeBrowserPanelProps {
  file: string;
  sessionId: string | null;
}

/** 代码浏览器：左侧代码区（自由拖拽选行 + Shift 扩展 + 浮动批注/引用条）+ 右侧可折叠目录树。 */
export function CodeBrowserPanel({ file, sessionId }: CodeBrowserPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: workbench, isLoading, refresh } = useWorkbench();

  const codeTreeOpen = useUiStore((state) => state.codeTreeOpen);
  const toggleCodeTree = useUiStore((state) => state.toggleCodeTree);
  const setCodeTreeOpen = useUiStore((state) => state.setCodeTreeOpen);
  const openPanelTab = useUiStore((state) => state.openPanelTab);
  const codeFlash = useUiStore((state) => state.codeFlash);
  const setCodeFlash = useUiStore((state) => state.setCodeFlash);

  const [drawerMode, setDrawerMode] = useState<CodeDrawerMode>('files');

  const [selection, setSelection] = useState<LineSelection | null>(null);
  const [isDragging, setIsDragging] = useState(false);
  const [editing, setEditing] = useState<EditingRange | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [flashingRange, setFlashingRange] = useState<{
    start: number;
    end: number;
  } | null>(null);

  const dragAnchorRef = useRef<number | null>(null);
  const scrollContainerRef = useRef<HTMLDivElement>(null);

  const workspaceFile = workbench?.files[file] ?? null;
  const activeSessionKey = sessionId ?? '__new__';
  const modKey = isMac() ? '⌘' : 'Ctrl+';

  // 切换文件时重置选区与编辑态。
  useEffect(() => {
    setSelection(null);
    setEditing(null);
    setIsDragging(false);
    dragAnchorRef.current = null;
  }, [file]);

  // 拖拽结束监听（挂载在 window 避免指针移出代码区后卡住）。
  useEffect(() => {
    if (!isDragging) return;
    const handlePointerUp = () => {
      setIsDragging(false);
      dragAnchorRef.current = null;
    };
    window.addEventListener('pointerup', handlePointerUp);
    window.addEventListener('pointercancel', handlePointerUp);
    return () => {
      window.removeEventListener('pointerup', handlePointerUp);
      window.removeEventListener('pointercancel', handlePointerUp);
    };
  }, [isDragging]);

  // 从 Composer 批注卡片跳转过来时滚动并闪烁高亮对应代码行。
  useEffect(() => {
    if (!codeFlash || codeFlash.file !== file) return;
    const range = {
      start: Math.min(codeFlash.start, codeFlash.end),
      end: Math.max(codeFlash.start, codeFlash.end),
    };
    setFlashingRange(range);
    setCodeFlash(null);

    const container = scrollContainerRef.current;
    const row = container?.querySelector<HTMLElement>(
      `.code-line[data-line="${range.start}"]`,
    );
    if (row && typeof row.scrollIntoView === 'function') {
      row.scrollIntoView({ block: 'center', behavior: 'smooth' });
    }

    const timer = window.setTimeout(() => {
      setFlashingRange(null);
    }, 1400);
    return () => {
      window.clearTimeout(timer);
    };
  }, [codeFlash, file, setCodeFlash]);

  const lines = useMemo(() => {
    if (!workspaceFile) return [];
    return workspaceFile.source.replace(/\n$/, '').split('\n');
  }, [workspaceFile]);

  const modifiedSet = useMemo(
    () => new Set(workspaceFile?.modifiedLines ?? []),
    [workspaceFile],
  );

  const commentsByEndLine = useMemo(() => {
    const map = new Map<number, CodeComment[]>();
    if (!workbench) return map;
    for (const comment of workbench.comments) {
      if (comment.file !== file) continue;
      if (comment.sessionId !== activeSessionKey) continue;
      const bucket = map.get(comment.endLine) ?? [];
      bucket.push(comment);
      map.set(comment.endLine, bucket);
    }
    return map;
  }, [workbench, file, activeSessionKey]);

  const selBounds = useMemo(() => {
    if (!selection) return null;
    return {
      lo: Math.min(selection.anchor, selection.focus),
      hi: Math.max(selection.anchor, selection.focus),
    };
  }, [selection]);

  const handleQuoteSelection = useCallback(() => {
    if (!selBounds) return;
    const range = formatLineRange(selBounds.lo, selBounds.hi);
    useUiStore.getState().addComposerChip(activeSessionKey, {
      id: `file:${file}#L${range}`,
      type: 'file',
      label: `@${baseName(file)}#L${range}`,
    });
    setSelection(null);
    toast.success(t('cmt.quoted'));
  }, [activeSessionKey, file, selBounds, t]);

  const handleStartComment = useCallback(() => {
    if (!selBounds) return;
    setEditing({ start: selBounds.lo, end: selBounds.hi });
  }, [selBounds]);

  const handleSaveComment = useCallback(
    async (text: string) => {
      if (!editing || !shell || submitting) return;
      setSubmitting(true);
      try {
        await shell.api.addCodeComment({
          sessionId: activeSessionKey,
          file,
          startLine: editing.start,
          endLine: editing.end,
          text,
        });
        await refresh();
        setEditing(null);
        setSelection(null);
        toast.success(t('cmt.saved'));
      } catch {
        toast.error(
          pick({ zh: '保存批注失败，请重试', en: 'Failed to save comment' }),
        );
      } finally {
        setSubmitting(false);
      }
    },
    [activeSessionKey, editing, file, pick, refresh, shell, submitting, t],
  );

  const handleDeleteComment = useCallback(
    async (id: string) => {
      if (!shell || deletingId) return;
      setDeletingId(id);
      try {
        await shell.api.deleteCodeComment(id);
        await refresh();
      } catch {
        toast.error(
          pick({ zh: '删除批注失败，请重试', en: 'Failed to delete comment' }),
        );
      } finally {
        setDeletingId(null);
      }
    },
    [deletingId, pick, refresh, shell],
  );

  const handleLinePointerDown = (
    event: React.PointerEvent<HTMLDivElement>,
    lineNum: number,
  ) => {
    if (event.button !== 0) return;
    event.preventDefault();
    if (event.shiftKey && selection) {
      setSelection({ anchor: selection.anchor, focus: lineNum });
      setEditing(null);
      return;
    }
    if (
      !event.shiftKey &&
      selection &&
      selection.anchor === lineNum &&
      selection.focus === lineNum
    ) {
      setSelection(null);
      setEditing(null);
      return;
    }
    dragAnchorRef.current = lineNum;
    setIsDragging(true);
    setEditing(null);
    setSelection({ anchor: lineNum, focus: lineNum });
  };

  const handleLinePointerEnter = (lineNum: number) => {
    if (!isDragging || dragAnchorRef.current === null) return;
    setSelection({ anchor: dragAnchorRef.current, focus: lineNum });
  };

  const breadcrumbParts = useMemo(() => ['ello', ...file.split('/')], [file]);
  const showFloatingPill =
    !isDragging && selBounds !== null && editing === null;
  const pillAnchorLine = selBounds
    ? selBounds.lo <= 2
      ? selBounds.hi
      : selBounds.lo
    : null;
  const pillPlacedBelow = selBounds !== null && selBounds.lo <= 2;

  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      {/* Top breadcrumb & toolbar */}
      <div className="flex h-10 shrink-0 items-center gap-1.5 border-b border-border px-3">
        <nav
          aria-label={file}
          title={breadcrumbParts.join(' › ')}
          className="flex min-w-0 flex-1 items-center gap-1 overflow-hidden text-xs text-muted-foreground"
        >
          {breadcrumbParts.map((part, idx) => {
            const isLast = idx === breadcrumbParts.length - 1;
            return (
              <Fragment key={`${part}-${idx}`}>
                {idx > 0 && (
                  <ChevronRight className="size-3 shrink-0 opacity-60" />
                )}
                <span
                  className={cn(
                    'truncate',
                    isLast && 'font-mono font-medium text-foreground',
                  )}
                >
                  {part}
                </span>
              </Fragment>
            );
          })}
        </nav>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={t('code.refresh')}
              onClick={() => {
                void refresh();
              }}
            >
              <RefreshCw className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('code.refresh')}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant={
                codeTreeOpen && drawerMode === 'contents'
                  ? 'secondary'
                  : 'ghost'
              }
              size="icon-sm"
              aria-pressed={codeTreeOpen && drawerMode === 'contents'}
              aria-label={t('code.tabContents')}
              onClick={() => {
                if (codeTreeOpen && drawerMode === 'contents') {
                  setCodeTreeOpen(false);
                } else {
                  setDrawerMode('contents');
                  setCodeTreeOpen(true);
                }
              }}
            >
              <Search className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('code.tabContents')}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant={codeTreeOpen ? 'secondary' : 'ghost'}
              size="icon-sm"
              aria-pressed={codeTreeOpen}
              aria-label={t('code.toggleTree')}
              onClick={() => {
                if (!codeTreeOpen) setDrawerMode('files');
                toggleCodeTree();
              }}
            >
              <FolderTree className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('code.toggleTree')}</TooltipContent>
        </Tooltip>
      </div>

      {/* Main split: LEFT code viewer, RIGHT collapsible file tree */}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        <div
          ref={scrollContainerRef}
          role="region"
          aria-label={baseName(file)}
          tabIndex={0}
          onKeyDown={(event) => {
            if (!selBounds || editing) return;
            if (event.key === 'Escape') {
              event.preventDefault();
              setSelection(null);
            } else if (
              !event.metaKey &&
              !event.ctrlKey &&
              !event.altKey &&
              event.key.toLowerCase() === 'c'
            ) {
              event.preventDefault();
              handleStartComment();
            } else if (
              (event.metaKey || event.ctrlKey) &&
              event.key.toLowerCase() === 'l'
            ) {
              event.preventDefault();
              handleQuoteSelection();
            }
          }}
          className="relative min-w-0 flex-1 overflow-auto py-2 font-mono text-xs outline-none select-none"
        >
          {isLoading && !workspaceFile && (
            <div className="px-4 py-8 text-center font-sans text-xs text-muted-foreground">
              {pick({ zh: '正在加载文件…', en: 'Loading file…' })}
            </div>
          )}

          {!isLoading && !workspaceFile && (
            <div className="flex flex-col items-center justify-center gap-2 px-4 py-12 text-center font-sans text-xs text-muted-foreground">
              <FileCode2 className="size-5 opacity-60" />
              <span>
                {pick({ zh: '未找到文件内容', en: 'File not found' })}
              </span>
            </div>
          )}

          {workspaceFile &&
            lines.map((lineText, index) => {
              const lineNum = index + 1;
              const isModified = modifiedSet.has(lineNum);
              const isSelected =
                selBounds !== null &&
                lineNum >= selBounds.lo &&
                lineNum <= selBounds.hi;
              const isFlashing =
                flashingRange !== null &&
                lineNum >= flashingRange.start &&
                lineNum <= flashingRange.end;
              const lineComments = commentsByEndLine.get(lineNum) ?? [];
              const tokens = tokenizeLine(lineText, workspaceFile.language);
              const renderPillHere =
                showFloatingPill && pillAnchorLine === lineNum;

              return (
                <Fragment key={lineNum}>
                  <div
                    data-line={lineNum}
                    data-selected={isSelected ? 'true' : undefined}
                    data-flashing={isFlashing ? 'true' : undefined}
                    onPointerDown={(event) => {
                      handleLinePointerDown(event, lineNum);
                    }}
                    onPointerEnter={() => {
                      handleLinePointerEnter(lineNum);
                    }}
                    className={cn(
                      'code-line group relative flex min-h-5 cursor-pointer items-stretch pr-4 leading-5 transition-colors',
                      isSelected && 'bg-primary/15',
                      !isSelected && isFlashing && 'bg-primary/25',
                      !isSelected && !isFlashing && 'hover:bg-accent/50',
                    )}
                  >
                    {/* Modified line gutter marker */}
                    <span
                      aria-hidden="true"
                      className={cn(
                        'w-1 shrink-0',
                        isModified ? 'bg-success' : 'bg-transparent',
                      )}
                    />
                    {/* Line number */}
                    <span className="w-10 shrink-0 pr-3 text-right text-muted-foreground tabular-nums">
                      {lineNum}
                    </span>
                    {/* Highlighted code text */}
                    <span className="min-w-0 flex-1 whitespace-pre">
                      {tokens.map((token, tokenIdx) => (
                        <span
                          key={tokenIdx}
                          className={TOKEN_CLASSES[token.kind]}
                        >
                          {token.text}
                        </span>
                      ))}
                    </span>

                    {/* Floating glass pill anchored to selection */}
                    {renderPillHere && (
                      <div
                        role="toolbar"
                        aria-label={`L${formatLineRange(selBounds.lo, selBounds.hi)}`}
                        onPointerDown={(event) => {
                          event.stopPropagation();
                        }}
                        className={cn(
                          'absolute left-14 z-20 inline-flex items-center gap-0.5 rounded-full border border-border bg-popover/95 px-1.5 py-0.5 font-sans text-xs shadow-md backdrop-blur-md',
                          pillPlacedBelow
                            ? 'top-full mt-1'
                            : 'bottom-full mb-1',
                        )}
                      >
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <button
                              type="button"
                              onClick={handleStartComment}
                              className="inline-flex h-6 items-center gap-1 rounded-full px-2 font-medium whitespace-nowrap text-popover-foreground transition-colors hover:bg-accent"
                            >
                              <MessageSquare className="size-3.5 text-primary" />
                              <span>{t('cmt.verb')}</span>
                            </button>
                          </TooltipTrigger>
                          <TooltipContent>{t('cmt.verb')} C</TooltipContent>
                        </Tooltip>
                        <span
                          aria-hidden="true"
                          className="h-3.5 w-px bg-border"
                        />
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <button
                              type="button"
                              onClick={handleQuoteSelection}
                              className="inline-flex h-6 items-center gap-1 rounded-full px-2 font-medium whitespace-nowrap text-popover-foreground transition-colors hover:bg-accent"
                            >
                              <Quote className="size-3.5 text-muted-foreground" />
                              <span>{t('cmt.quote')}</span>
                            </button>
                          </TooltipTrigger>
                          <TooltipContent>
                            {t('cmt.quote')} {modKey}L
                          </TooltipContent>
                        </Tooltip>
                      </div>
                    )}
                  </div>

                  {/* Saved inline comments attached to this line */}
                  {lineComments.map((comment) => (
                    <SavedCommentCard
                      key={comment.id}
                      comment={comment}
                      deleting={deletingId === comment.id}
                      onDelete={(id) => {
                        void handleDeleteComment(id);
                      }}
                    />
                  ))}

                  {/* Inline editor card below last selected line */}
                  {editing && editing.end === lineNum && (
                    <InlineCommentEditor
                      startLine={editing.start}
                      endLine={editing.end}
                      submitting={submitting}
                      onSave={(text) => {
                        void handleSaveComment(text);
                      }}
                      onCancel={() => {
                        setEditing(null);
                      }}
                    />
                  )}
                </Fragment>
              );
            })}
        </div>

        {/* Collapsible RIGHT file tree + rg Contents search */}
        {codeTreeOpen && workbench && (
          <CodeTreeDrawer
            tree={workbench.tree}
            files={workbench.files}
            activeFile={file}
            mode={drawerMode}
            onModeChange={setDrawerMode}
            onSelectFile={(path) => {
              openPanelTab({
                id: `file:${path}`,
                kind: 'code',
                file: path,
              });
            }}
            onSelectMatch={(path, line) => {
              openPanelTab({
                id: `file:${path}`,
                kind: 'code',
                file: path,
              });
              setCodeFlash({ file: path, start: line, end: line });
            }}
          />
        )}
      </div>
    </div>
  );
}
