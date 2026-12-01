import {
  ChevronDown,
  ChevronRight,
  FileDiff,
  MessageSquare,
  Plus,
  Send,
  X,
} from 'lucide-react';
import { Fragment, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { baseName } from '../model/syntax-highlight';

import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

interface DiffReviewNote {
  key: string;
  file: string;
  line: number;
  text: string;
}

export interface WorkspaceDiffPanelProps {
  sessionId: string | null;
}

/** 工作区代码变更审查面板：支持折叠文件、行级评审批注、一键清空与发送到对话。 */
export function WorkspaceDiffPanel({ sessionId }: WorkspaceDiffPanelProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: workbench, isLoading } = useWorkbench();

  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [notes, setNotes] = useState<DiffReviewNote[]>([]);
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [draftText, setDraftText] = useState('');
  const [sending, setSending] = useState(false);

  const editorRef = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    if (editingKey) {
      editorRef.current?.focus({ preventScroll: true });
    }
  }, [editingKey]);

  const diffs = useMemo(() => workbench?.diffs ?? [], [workbench]);
  const totals = useMemo(() => {
    let added = 0;
    let deleted = 0;
    for (const diff of diffs) {
      added += diff.added;
      deleted += diff.deleted;
    }
    return { added, deleted };
  }, [diffs]);

  const noteByKey = useMemo(() => {
    const map = new Map<string, DiffReviewNote>();
    for (const note of notes) {
      map.set(note.key, note);
    }
    return map;
  }, [notes]);

  const toggleFile = (filePath: string) => {
    setCollapsed((prev) => ({ ...prev, [filePath]: !prev[filePath] }));
  };

  const openNoteEditor = (key: string) => {
    const existing = noteByKey.get(key);
    setEditingKey(key);
    setDraftText(existing?.text ?? '');
  };

  const saveNote = (key: string, file: string, line: number) => {
    const trimmed = draftText.trim();
    if (!trimmed) return;
    setNotes((prev) => {
      const filtered = prev.filter((item) => item.key !== key);
      return [...filtered, { key, file, line, text: trimmed }];
    });
    setEditingKey(null);
    setDraftText('');
  };

  const removeNote = (key: string) => {
    setNotes((prev) => prev.filter((item) => item.key !== key));
  };

  const handleSendToChat = async () => {
    if (notes.length === 0 || sending) return;
    const formatted = notes
      .map((item) => `- \`${item.file}:L${item.line}\` ${item.text}`)
      .join('\n');

    setSending(true);
    try {
      if (sessionId && shell) {
        await shell.send(sessionId, formatted);
      } else {
        useUiStore.getState().addComposerChip('__new__', {
          id: `diff-review:${Date.now()}`,
          type: 'note',
          label: `${notes.length} ${t('diff.notesCount')}`,
        });
      }
      setNotes([]);
      setEditingKey(null);
      toast.success(t('diff.sentToChat'));
    } catch {
      toast.error(
        pick({ zh: '发送评审意见失败', en: 'Failed to send review notes' }),
      );
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      {/* Summary bar */}
      <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border px-3 text-xs">
        <span className="font-medium text-foreground tabular-nums">
          {diffs.length} {t('diff.files')}
        </span>
        <span className="font-mono font-medium text-diff-add-fg tabular-nums">
          +{totals.added}
        </span>
        <span className="font-mono font-medium text-diff-del-fg tabular-nums">
          -{totals.deleted}
        </span>
      </div>

      {/* Diff blocks */}
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3">
        {isLoading && diffs.length === 0 && (
          <div className="py-8 text-center text-xs text-muted-foreground">
            {pick({ zh: '正在加载变更…', en: 'Loading changes…' })}
          </div>
        )}

        {!isLoading && diffs.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-2 py-12 text-center text-xs text-muted-foreground">
            <FileDiff className="size-5 opacity-60" />
            <span>
              {pick({ zh: '当前工作区没有变更', en: 'No workspace changes' })}
            </span>
          </div>
        )}

        {diffs.map((diffFile, fileIdx) => {
          const isOpen = !collapsed[diffFile.file];
          return (
            <section
              key={diffFile.file}
              className="overflow-hidden rounded-lg border border-border bg-card"
            >
              <button
                type="button"
                aria-expanded={isOpen}
                onClick={() => {
                  toggleFile(diffFile.file);
                }}
                className="flex w-full items-center gap-2 bg-muted/50 px-3 py-2 text-left text-xs transition-colors hover:bg-muted"
              >
                {isOpen ? (
                  <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
                ) : (
                  <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
                )}
                <span className="min-w-0 flex-1 truncate font-mono font-medium text-foreground">
                  {diffFile.file}
                </span>
                <span className="font-mono text-diff-add-fg tabular-nums">
                  +{diffFile.added}
                </span>
                <span className="font-mono text-diff-del-fg tabular-nums">
                  -{diffFile.deleted}
                </span>
              </button>

              {isOpen && (
                <div className="divide-y divide-border/30 overflow-x-auto font-mono text-xs">
                  {diffFile.lines.map((line, lineIdx) => {
                    const key = `${fileIdx}:${lineIdx}`;
                    const lineNum = line.newLine ?? line.oldLine ?? 0;
                    const note = noteByKey.get(key);
                    const isEditing = editingKey === key;

                    return (
                      <Fragment key={key}>
                        <div
                          className={cn(
                            'group flex min-h-5 items-stretch leading-5',
                            line.kind === 'add' &&
                              'bg-diff-add-bg text-diff-add-fg',
                            line.kind === 'del' &&
                              'bg-diff-del-bg text-diff-del-fg',
                            line.kind === 'hunk' &&
                              'bg-muted/60 text-muted-foreground',
                            line.kind === 'ctx' && 'text-foreground',
                          )}
                        >
                          <div className="flex w-6 shrink-0 items-center justify-center">
                            {line.kind !== 'hunk' && (
                              <button
                                type="button"
                                aria-label={`${t('diff.addNote')} L${lineNum}`}
                                onClick={() => {
                                  openNoteEditor(key);
                                }}
                                className="flex size-4 items-center justify-center rounded-sm bg-primary text-primary-foreground opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
                              >
                                <Plus className="size-3" />
                              </button>
                            )}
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

                        {note && !isEditing && (
                          <div className="m-2 rounded-md border border-border bg-background p-2.5 font-sans text-xs">
                            <div className="mb-1 flex items-center gap-1.5 whitespace-nowrap">
                              <MessageSquare className="size-3.5 shrink-0 text-primary" />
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
                                  removeNote(note.key);
                                }}
                              >
                                <X className="size-3" />
                              </Button>
                            </div>
                            <p className="whitespace-pre-wrap text-foreground">
                              {note.text}
                            </p>
                          </div>
                        )}

                        {isEditing && (
                          <div className="m-2 rounded-md border border-primary/40 bg-background p-2.5 font-sans text-xs shadow-sm">
                            <Textarea
                              ref={editorRef}
                              value={draftText}
                              onChange={(event) => {
                                setDraftText(event.target.value);
                              }}
                              onKeyDown={(event) => {
                                if (
                                  (event.metaKey || event.ctrlKey) &&
                                  event.key === 'Enter'
                                ) {
                                  event.preventDefault();
                                  saveNote(key, diffFile.file, lineNum);
                                } else if (event.key === 'Escape') {
                                  event.preventDefault();
                                  setEditingKey(null);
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
                                onClick={() => {
                                  setEditingKey(null);
                                }}
                              >
                                {t('common.cancel')}
                              </Button>
                              <Button
                                type="button"
                                size="xs"
                                disabled={!draftText.trim()}
                                onClick={() => {
                                  saveNote(key, diffFile.file, lineNum);
                                }}
                              >
                                {t('common.save')}
                              </Button>
                            </div>
                          </div>
                        )}
                      </Fragment>
                    );
                  })}
                </div>
              )}
            </section>
          );
        })}
      </div>

      {/* Bottom sticky review bar */}
      {notes.length > 0 && (
        <div className="flex shrink-0 items-center gap-2 border-t border-border bg-card px-3 py-2 text-xs">
          <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-primary/15 px-1.5 font-medium text-primary tabular-nums">
            {notes.length}
          </span>
          <span className="flex-1 text-muted-foreground">
            {t('diff.notesCount')}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={sending}
            onClick={() => {
              setNotes([]);
              setEditingKey(null);
            }}
          >
            {t('common.clearAll')}
          </Button>
          <Button
            type="button"
            size="xs"
            disabled={sending}
            onClick={() => {
              void handleSendToChat();
            }}
          >
            <Send className="size-3" />
            <span>{t('diff.sendToChat')}</span>
          </Button>
        </div>
      )}
    </div>
  );
}
