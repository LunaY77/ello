import {
  Check,
  ChevronDown,
  ChevronRight,
  MessageSquare,
  Plus,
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
  noteByKey: ReadonlyMap<string, DiffReviewNote>;
  editingKey: string | null;
  draftText: string;
  editorRef: RefObject<HTMLTextAreaElement | null>;
  onToggleOpen: () => void;
  onToggleStage: () => void;
  onOpenNoteEditor: (key: string) => void;
  onDraftChange: (value: string) => void;
  onSaveNote: (key: string, file: string, line: number) => void;
  onCancelEdit: () => void;
  onRemoveNote: (key: string) => void;
}

/** 单个文件 Diff 卡片：支持 Stacked / Split 双布局、单文件暂存与行号槽 `+` 行内批注。 */
export function DiffFileCard({
  diffFile,
  fileIdx,
  viewMode,
  isOpen,
  isStaged,
  noteByKey,
  editingKey,
  draftText,
  editorRef,
  onToggleOpen,
  onToggleStage,
  onOpenNoteEditor,
  onDraftChange,
  onSaveNote,
  onCancelEdit,
  onRemoveNote,
}: DiffFileCardProps) {
  const { t, pick } = useI18n();
  const lines = useMemo(() => flattenDiffFileLines(diffFile), [diffFile]);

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
          <div className="m-2 rounded-md border border-primary/40 bg-background p-2.5 font-sans text-xs shadow-sm">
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
          <div className="divide-y divide-border/30 overflow-x-auto font-mono text-xs">
            {lines.map((line, lineIdx) => {
              const key = `${fileIdx}:${lineIdx}`;
              const lineNum = line.newLine ?? line.oldLine ?? 0;

              return (
                <Fragment key={key}>
                  <div
                    className={cn(
                      'group flex min-h-5 items-stretch leading-5',
                      line.kind === 'add' && 'bg-diff-add-bg text-diff-add-fg',
                      line.kind === 'del' && 'bg-diff-del-bg text-diff-del-fg',
                      line.kind === 'hunk' &&
                        'bg-muted/60 text-muted-foreground',
                      line.kind === 'ctx' && 'text-foreground',
                    )}
                  >
                    <div className="flex w-6 shrink-0 items-center justify-center">
                      {line.kind !== 'hunk' ? (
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
                      className={cn(
                        'w-8 shrink-0 pr-2 text-right tabular-nums select-none',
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
                      className={cn(
                        'w-8 shrink-0 pr-2 text-right tabular-nums select-none',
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
            className="divide-y divide-border/30 overflow-x-auto font-mono text-xs"
          >
            {pairSplitLines(lines, fileIdx).map((row) => {
              if (row.kind === 'hunk') {
                return (
                  <div
                    key={row.key}
                    className="bg-muted/60 px-3 py-0.5 text-muted-foreground"
                  >
                    {row.hunkText}
                  </div>
                );
              }
              return (
                <Fragment key={row.key}>
                  <div className="group grid min-w-[520px] grid-cols-2 divide-x divide-border/50 leading-5">
                    <div
                      className={cn(
                        'flex min-h-5 items-stretch',
                        row.left?.kind === 'del'
                          ? 'bg-diff-del-bg text-diff-del-fg'
                          : row.left
                            ? 'text-foreground'
                            : 'bg-muted/25',
                      )}
                    >
                      <span className="w-8 shrink-0 pr-2 text-right text-muted-foreground tabular-nums select-none">
                        {row.left?.oldLine ?? ''}
                      </span>
                      <span className="min-w-0 flex-1 overflow-hidden pr-2 whitespace-pre">
                        {row.left
                          ? row.left.kind === 'del'
                            ? `-${row.left.text}`
                            : row.left.text
                          : ''}
                      </span>
                    </div>

                    <div
                      className={cn(
                        'flex min-h-5 items-stretch',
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
                      <span className="w-8 shrink-0 pr-2 text-right text-muted-foreground tabular-nums select-none">
                        {row.right?.newLine ?? ''}
                      </span>
                      <span className="min-w-0 flex-1 overflow-hidden pr-2 whitespace-pre">
                        {row.right
                          ? row.right.kind === 'add'
                            ? `+${row.right.text}`
                            : row.right.text
                          : ''}
                      </span>
                    </div>
                  </div>
                  {renderNoteOrEditor(row.key, row.lineNum)}
                </Fragment>
              );
            })}
          </div>
        )
      ) : null}
    </section>
  );
}
