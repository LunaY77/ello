import {
  Check,
  ChevronDown,
  ChevronRight,
  MessageSquare,
  Plus,
  Undo2,
  X,
} from 'lucide-react';
import { Fragment, useMemo, type RefObject } from 'react';

import {
  flattenDiffFileLines,
  pairSplitLines,
  type DiffViewMode,
} from '../model/diff-scopes';
import { baseName } from '../model/syntax-highlight';

import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import { useI18n } from '@/hooks/use-i18n';
import type { DiffFileEntry } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface DiffReviewNote {
  key: string;
  file: string;
  line: number;
  text: string;
}

export interface DiffFileCardProps {
  diffFile: DiffFileEntry;
  fileIdx: number;
  viewMode: DiffViewMode;
  isOpen: boolean;
  isStaged: boolean;
  activeHunkKey?: string | null;
  noteByKey: ReadonlyMap<string, DiffReviewNote>;
  editingKey: string | null;
  draftText: string;
  editorRef: RefObject<HTMLTextAreaElement | null>;
  onToggleOpen: () => void;
  onToggleStage: () => void;
  onRequestDiscard?: () => void;
  onOpenNoteEditor: (key: string) => void;
  onDraftChange: (value: string) => void;
  onSaveNote: (key: string, file: string, line: number) => void;
  onCancelEdit: () => void;
  onRemoveNote: (key: string) => void;
}

/**
 * C25 · 单文件 Diff 卡片（沿用 diff@9.0.0 结构）：
 * - 动态 ch 行号槽宽：`Math.max(3, String(maxLineNo).length)`
 * - 代码列 `whitespace-pre` + 横向可滚（Stacked 与 Split 双视图均不裁切）
 * - Hunk 头带 `data-diff-hunk` 属性供面板级局部 `n`/`p` 跳转
 * - 文件级 Stage/Unstage 与 Discard（弹确认框防误删），严禁塞入 P1 Hunk 级操作
 */
export function DiffFileCard({
  diffFile,
  fileIdx,
  viewMode,
  isOpen,
  isStaged,
  activeHunkKey = null,
  noteByKey,
  editingKey,
  draftText,
  editorRef,
  onToggleOpen,
  onToggleStage,
  onRequestDiscard,
  onOpenNoteEditor,
  onDraftChange,
  onSaveNote,
  onCancelEdit,
  onRemoveNote,
}: DiffFileCardProps) {
  const { t, pick } = useI18n();
  const lines = useMemo(() => flattenDiffFileLines(diffFile), [diffFile]);

  const maxLineNo = useMemo(() => {
    let max = 0;
    for (const line of lines) {
      if (line.oldLine && line.oldLine > max) max = line.oldLine;
      if (line.newLine && line.newLine > max) max = line.newLine;
    }
    return max;
  }, [lines]);

  const gutterCh = Math.max(3, String(maxLineNo || 1).length);
  const gutterStyle = useMemo(
    () => ({ width: `${gutterCh + 1.5}ch` }),
    [gutterCh],
  );

  const renderNoteOrEditor = (key: string, lineNum: number) => {
    const note = noteByKey.get(key);
    const isEditing = editingKey === key;

    return (
      <>
        {note && !isEditing ? (
          <div className="m-2 rounded-md border border-border bg-background p-2.5 font-sans text-xs">
            <div className="mb-1 flex items-center gap-1.5 whitespace-nowrap">
              <MessageSquare
                aria-hidden
                className="size-3.5 shrink-0 text-primary"
              />
              <span className="font-mono font-medium text-foreground">
                {baseName(note.file)}
              </span>
              <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                L{note.line}
              </span>
              <span className="flex-1" />
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t('cmt.remove')}
                onClick={() => {
                  onRemoveNote(note.key);
                }}
              >
                <X className="size-3" />
              </Button>
            </div>
            <p className="whitespace-pre-wrap text-foreground">{note.text}</p>
          </div>
        ) : null}

        {isEditing ? (
          <div className="m-2 rounded-md border border-primary/40 bg-background p-2.5 font-sans text-xs">
            <Textarea
              ref={editorRef}
              value={draftText}
              onChange={(event) => {
                onDraftChange(event.target.value);
              }}
              onKeyDown={(event) => {
                if (
                  (event.metaKey || event.ctrlKey) &&
                  event.key === 'Enter' &&
                  !event.nativeEvent.isComposing
                ) {
                  event.preventDefault();
                  onSaveNote(key, diffFile.path, lineNum);
                } else if (event.key === 'Escape') {
                  event.preventDefault();
                  onCancelEdit();
                }
              }}
              aria-label={t('diff.reviewPh')}
              placeholder={t('diff.reviewPh')}
              rows={2}
              className="min-h-14 text-xs"
            />
            <div className="mt-2 flex justify-end gap-1.5">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={onCancelEdit}
              >
                {t('common.cancel')}
              </Button>
              <Button
                type="button"
                size="xs"
                disabled={!draftText.trim()}
                onClick={() => {
                  onSaveNote(key, diffFile.path, lineNum);
                }}
              >
                {t('common.save')}
              </Button>
            </div>
          </div>
        ) : null}
      </>
    );
  };

  let hunkSeq = -1;

  return (
    <section
      data-diff-file={diffFile.path}
      className="overflow-hidden rounded-lg border border-border bg-card"
    >
      <div className="flex items-center gap-1.5 bg-muted/50 px-2.5 py-1.5 text-xs">
        <button
          type="button"
          aria-expanded={isOpen}
          onClick={onToggleOpen}
          className="flex min-w-0 flex-1 items-center gap-1.5 rounded-sm py-0.5 text-left transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          {isOpen ? (
            <ChevronDown
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          ) : (
            <ChevronRight
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          )}
          <span className="min-w-0 flex-1 truncate font-mono font-medium text-foreground">
            {diffFile.path}
          </span>
          <span className="shrink-0 font-mono text-diff-add-fg tabular-nums">
            +{diffFile.added}
          </span>
          <span className="shrink-0 font-mono text-diff-del-fg tabular-nums">
            -{diffFile.deleted}
          </span>
        </button>

        <Button
          type="button"
          variant={isStaged ? 'secondary' : 'ghost'}
          size="xs"
          aria-pressed={isStaged}
          onClick={onToggleStage}
          className="h-6 shrink-0 gap-1 px-2 text-2xs"
        >
          {isStaged ? (
            <Check aria-hidden className="size-3 text-success" />
          ) : null}
          <span>{t(isStaged ? 'diff.staged' : 'diff.stage')}</span>
        </Button>

        {onRequestDiscard ? (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={pick({
              zh: `丢弃 ${diffFile.path} 的更改`,
              en: `Discard changes in ${diffFile.path}`,
            })}
            title={pick({ zh: '丢弃更改', en: 'Discard changes' })}
            onClick={onRequestDiscard}
            className="text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
          >
            <Undo2 aria-hidden className="size-3" />
          </Button>
        ) : null}
      </div>

      {isOpen ? (
        diffFile.is_binary ? (
          <div className="px-3 py-4 text-center text-xs text-muted-foreground">
            {pick({
              zh: '二进制文件，无法预览行级 Diff',
              en: 'Binary file — inline diff unavailable',
            })}
          </div>
        ) : viewMode === 'stacked' ? (
          <div
            data-diff-layout="stacked"
            data-gutter-ch={gutterCh}
            tabIndex={0}
            className="divide-y divide-border/30 overflow-x-auto font-mono text-xs outline-none focus-visible:ring-1 focus-visible:ring-ring"
          >
            {lines.map((line, lineIdx) => {
              const key = `${fileIdx}:${lineIdx}`;
              const lineNum = line.newLine ?? line.oldLine ?? 0;
              const isHunk = line.kind === 'hunk';
              if (isHunk) hunkSeq += 1;
              const hunkKey = isHunk
                ? `${diffFile.path}::hunk:${hunkSeq}`
                : null;
              const isActiveHunk =
                hunkKey !== null && activeHunkKey === hunkKey;

              return (
                <Fragment key={key}>
                  <div
                    data-diff-hunk={hunkKey ?? undefined}
                    data-active-hunk={isActiveHunk ? 'true' : undefined}
                    className={cn(
                      'group flex min-h-5 min-w-max items-stretch leading-5',
                      line.kind === 'add' && 'bg-diff-add-bg text-diff-add-fg',
                      line.kind === 'del' && 'bg-diff-del-bg text-diff-del-fg',
                      line.kind === 'hunk' &&
                        'bg-muted/60 text-muted-foreground',
                      isActiveHunk && 'ring-1 ring-ring ring-inset',
                      line.kind === 'ctx' && 'text-foreground',
                    )}
                  >
                    <div className="flex w-6 shrink-0 items-center justify-center">
                      {!isHunk ? (
                        <button
                          type="button"
                          aria-label={`${t('diff.addNote')} L${lineNum}`}
                          onClick={() => {
                            onOpenNoteEditor(key);
                          }}
                          className="flex size-4 items-center justify-center rounded-sm bg-primary text-primary-foreground opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
                        >
                          <Plus className="size-3" />
                        </button>
                      ) : null}
                    </div>
                    <span
                      style={gutterStyle}
                      className={cn(
                        'shrink-0 pr-2 text-right tabular-nums select-none',
                        line.kind === 'add'
                          ? 'text-diff-add-fg'
                          : line.kind === 'del'
                            ? 'text-diff-del-fg'
                            : 'text-muted-foreground',
                      )}
                    >
                      {line.oldLine ?? ''}
                    </span>
                    <span
                      style={gutterStyle}
                      className={cn(
                        'shrink-0 pr-2 text-right tabular-nums select-none',
                        line.kind === 'add'
                          ? 'text-diff-add-fg'
                          : line.kind === 'del'
                            ? 'text-diff-del-fg'
                            : 'text-muted-foreground',
                      )}
                    >
                      {line.newLine ?? ''}
                    </span>
                    <span className="min-w-0 flex-1 pr-3 whitespace-pre">
                      {line.kind === 'add'
                        ? `+${line.text}`
                        : line.kind === 'del'
                          ? `-${line.text}`
                          : line.text}
                    </span>
                  </div>
                  {renderNoteOrEditor(key, lineNum)}
                </Fragment>
              );
            })}
          </div>
        ) : (
          <div
            data-diff-layout="split"
            data-gutter-ch={gutterCh}
            tabIndex={0}
            className="overflow-x-auto font-mono text-xs outline-none focus-visible:ring-1 focus-visible:ring-ring"
          >
            <div
              data-diff-split-grid="true"
              className="grid w-max min-w-full grid-cols-[minmax(260px,max-content)_minmax(260px,max-content)]"
            >
              {pairSplitLines(lines, fileIdx).map((row) => {
                if (row.kind === 'hunk') {
                  hunkSeq += 1;
                  const hunkKey = `${diffFile.path}::hunk:${hunkSeq}`;
                  const isActiveHunk = activeHunkKey === hunkKey;
                  return (
                    <div
                      key={row.key}
                      data-diff-hunk={hunkKey}
                      data-active-hunk={isActiveHunk ? 'true' : undefined}
                      className={cn(
                        'col-span-2 border-b border-border/30 bg-muted/60 px-3 py-0.5 whitespace-nowrap text-muted-foreground',
                        isActiveHunk && 'ring-1 ring-ring ring-inset',
                      )}
                    >
                      {row.hunkText}
                    </div>
                  );
                }
                const hasNoteOrEditor =
                  noteByKey.has(row.key) || editingKey === row.key;
                return (
                  <Fragment key={row.key}>
                    <div
                      data-diff-split-col="left"
                      className={cn(
                        'flex min-h-5 min-w-0 items-stretch overflow-hidden border-r border-b border-border/30 border-r-border/50 leading-5',
                        row.left?.kind === 'del'
                          ? 'bg-diff-del-bg text-diff-del-fg'
                          : row.left
                            ? 'text-foreground'
                            : 'bg-muted/25',
                      )}
                    >
                      <span
                        style={gutterStyle}
                        className="shrink-0 pr-2 text-right text-muted-foreground tabular-nums select-none"
                      >
                        {row.left?.oldLine ?? ''}
                      </span>
                      <span className="min-w-0 flex-1 pr-3 whitespace-pre">
                        {row.left
                          ? row.left.kind === 'del'
                            ? `-${row.left.text}`
                            : row.left.text
                          : ''}
                      </span>
                    </div>

                    <div
                      data-diff-split-col="right"
                      className={cn(
                        'group flex min-h-5 min-w-0 items-stretch overflow-hidden border-b border-border/30 leading-5',
                        row.right?.kind === 'add'
                          ? 'bg-diff-add-bg text-diff-add-fg'
                          : row.right
                            ? 'text-foreground'
                            : 'bg-muted/25',
                      )}
                    >
                      <div className="flex w-5 shrink-0 items-center justify-center">
                        <button
                          type="button"
                          aria-label={`${t('diff.addNote')} L${row.lineNum}`}
                          onClick={() => {
                            onOpenNoteEditor(row.key);
                          }}
                          className="flex size-4 items-center justify-center rounded-sm bg-primary text-primary-foreground opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
                        >
                          <Plus className="size-3" />
                        </button>
                      </div>
                      <span
                        style={gutterStyle}
                        className="shrink-0 pr-2 text-right text-muted-foreground tabular-nums select-none"
                      >
                        {row.right?.newLine ?? ''}
                      </span>
                      <span className="min-w-0 flex-1 pr-3 whitespace-pre">
                        {row.right
                          ? row.right.kind === 'add'
                            ? `+${row.right.text}`
                            : row.right.text
                          : ''}
                      </span>
                    </div>

                    {hasNoteOrEditor ? (
                      <div className="col-span-2 border-b border-border/30">
                        {renderNoteOrEditor(row.key, row.lineNum)}
                      </div>
                    ) : null}
                  </Fragment>
                );
              })}
            </div>
          </div>
        )
      ) : null}
    </section>
  );
}
