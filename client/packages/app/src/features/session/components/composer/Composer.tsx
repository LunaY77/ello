import { useQueryClient } from '@tanstack/react-query';
import { ArrowUp, Square } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import {
  buildSuggestItems,
  findComposerTrigger,
  type ComposerTriggerMatch,
  type InlineSlashCommand,
  type SuggestItem,
} from '../../model/composer-suggest';
import { formatContextK } from '../../model/context-stats';
import { checkAttachment, readAttachment } from '../../model/images';
import { baseName, resolveSessionContext } from '../../model/session-meta';

import { Attachments } from './Attachments';
import { CommentChipPopover } from './CommentChipPopover';
import {
  AttachMenu,
  PermissionMenu,
  ReferenceChip,
  type SlashCommand,
} from './ComposerMenus';
import { ComposerSuggestPopover } from './ComposerSuggestPopover';
import { ContextPopover } from './ContextPopover';
import { ModelPickerPopover, type ModelSelection } from './ModelPickerPopover';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { queryKeys, useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { CodeComment, SessionPermissionMode } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { getPrefsState } from '@/store/prefs';
import {
  draftKey,
  EMPTY_DRAFT,
  getUiState,
  useUiStore,
  type Attachment,
  type ComposerChip,
  type Draft,
} from '@/store/ui';
import { cn } from '@/utils/cn';

const EMPTY_CHIPS: readonly ComposerChip[] = [];

export interface ComposerProps {
  /** 新会话为 null。 */
  sessionId: string | null;
  /** 这个会话里用户说过的话，旧的在前；空输入框里按 ↑ 浏览。 */
  history?: readonly string[];
  /** 任务执行中：新消息将并入当前任务，输入框照常可用；右侧显示停止按钮。 */
  running?: boolean;
  placeholder?: string;
  /** 上一条还没有结果、这时不能再发（新会话的第一句）：发送按钮不可用，输入框照常可用。 */
  busy?: boolean;
  /** 分屏副面板中使用：不绑定全局 `#composer` ID，避免重复 ID。 */
  isSplitPane?: boolean;
  /** 停止当前运行的可选回调（缺省调用 `shell.cancelSession(sessionId)`）。 */
  onStop?: () => void;
  /** 交出一条消息。草稿随即清空，消息的去向（待发、失败、重发）由对话视图显示。 */
  onSubmit: (text: string, attachments: readonly Attachment[]) => void;
}

/** 升级版输入区：顶部同步批注与引用芯片、自动增高输入框、底部单行工具栏。 */
export function Composer({
  sessionId,
  history = [],
  running = false,
  placeholder,
  busy = false,
  isSplitPane = false,
  onStop,
  onSubmit,
}: ComposerProps) {
  const key = draftKey(sessionId);
  const shell = useShell();
  const queryClient = useQueryClient();
  const { t, pick } = useI18n();
  const { data: workbench, refresh: refreshWorkbench } = useWorkbench();

  const draft = useUiStore((state) => state.drafts[key] ?? EMPTY_DRAFT);
  const setDraft = useUiStore((state) => state.setDraft);
  const clearDraft = useUiStore((state) => state.clearDraft);
  const chips = useUiStore((state) => state.composerChips[key] ?? EMPTY_CHIPS);
  const addComposerChip = useUiStore((state) => state.addComposerChip);
  const removeComposerChip = useUiStore((state) => state.removeComposerChip);
  const clearComposerChips = useUiStore((state) => state.clearComposerChips);

  const textarea = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const browsing = useRef<{ index: number; saved: string } | null>(null);
  const mountedRef = useRef(true);
  const dragDepthRef = useRef(0);
  const compactingRef = useRef(false);

  const [error, setError] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [focused, setFocused] = useState(false);
  const [compacting, setCompacting] = useState(false);
  const [localModelOverride, setLocalModelOverride] =
    useState<ModelSelection | null>(null);
  const [localPermOverride, setLocalPermOverride] =
    useState<SessionPermissionMode | null>(null);
  const [trigger, setTrigger] = useState<ComposerTriggerMatch | null>(null);
  const [suggestIndex, setSuggestIndex] = useState(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setLocalModelOverride(null);
    setLocalPermOverride(null);
  }, [sessionId]);

  const ctx = useMemo(
    () => resolveSessionContext(workbench, sessionId),
    [workbench, sessionId],
  );
  const sessionComments = useMemo(
    () =>
      sessionId && workbench
        ? workbench.comments.filter((item) => item.sessionId === sessionId)
        : [],
    [sessionId, workbench],
  );

  const activeModel = localModelOverride?.model ?? ctx.model;
  const activeEffort = localModelOverride?.effort ?? ctx.effort;
  const activeFast = localModelOverride?.fast ?? ctx.fast;
  const activePerm = localPermOverride ?? ctx.perm;

  const hasContent = draft.text.trim() !== '' || draft.attachments.length > 0;
  const canSend = hasContent && !busy;

  // 切换会话时把焦点放回主输入框。
  useEffect(() => {
    if (!isSplitPane) textarea.current?.focus();
    browsing.current = null;
  }, [key, isSplitPane]);

  // 高度随内容增长，最高 40vh（由 CSS 限制）。
  useEffect(() => {
    const node = textarea.current;
    if (!node) return;
    node.style.height = 'auto';
    node.style.height = `${node.scrollHeight}px`;
  }, [draft.text]);

  const updateDraft = (updater: (current: Draft) => Draft) => {
    const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
    setDraft(key, updater(current));
  };

  const setText = (text: string) => {
    updateDraft((current) => ({ ...current, text }));
  };

  const submit = () => {
    if (!canSend) return;
    const latest = getUiState().drafts[key] ?? EMPTY_DRAFT;
    onSubmit(latest.text, latest.attachments);
    clearDraft(key);
    clearComposerChips(key, true);
    setError(null);
    browsing.current = null;
  };

  const addFiles = async (files: readonly File[]) => {
    if (!files.length) return;
    const isMounted = () => mountedRef.current;
    for (const file of files) {
      if (!isMounted()) return;
      const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
      const problem = checkAttachment(file, current.attachments);
      if (problem) {
        setError(problem);
        continue;
      }
      try {
        const added = await readAttachment(file);
        if (!isMounted()) return;
        updateDraft((latest) => ({
          ...latest,
          attachments: [...latest.attachments, added],
        }));
        setError(null);
      } catch {
        if (!isMounted()) return;
        setError(`读取失败：${file.name}`);
      }
    }
  };

  const handleModelChange = (next: ModelSelection) => {
    setLocalModelOverride(next);
    if (!shell || !sessionId) return;
    void shell.api
      .updateSessionMeta(sessionId, {
        model: next.model,
        effort: next.effort,
        fast: next.fast,
      })
      .then(() => refreshWorkbench())
      .catch((err: unknown) => {
        toast.error(describeError(err).text);
      });
  };

  const handlePermChange = (next: SessionPermissionMode) => {
    setLocalPermOverride(next);
    if (!shell || !sessionId) return;
    void shell.api
      .updateSessionMeta(sessionId, { perm: next })
      .then(() => refreshWorkbench())
      .catch((err: unknown) => {
        toast.error(describeError(err).text);
      });
  };

  const handleCompact = async () => {
    if (!shell || !sessionId || running || compactingRef.current) return;
    compactingRef.current = true;
    setCompacting(true);
    try {
      const result = await shell.api.compactSession(sessionId);
      const freed = Math.max(0, result.before - result.after);
      const fresh = await shell.api.records(sessionId, { limit: 200 });
      queryClient.setQueryData(queryKeys.transcript(sessionId), fresh);
      await refreshWorkbench();
      toast.success(t('ctx.compacted', { amount: formatContextK(freed) }));
    } catch (err: unknown) {
      toast.error(describeError(err).text);
    } finally {
      compactingRef.current = false;
      if (mountedRef.current) setCompacting(false);
    }
  };

  const handleDeleteComment = (comment: CodeComment) => {
    if (!shell) return;
    void shell.api
      .deleteCodeComment(comment.id)
      .then(async () => {
        await refreshWorkbench();
        toast.success(t('cmt.remove'), {
          action: {
            label: t('common.undo'),
            onClick: () => {
              void shell.api
                .addCodeComment({
                  sessionId: comment.sessionId,
                  file: comment.file,
                  startLine: comment.startLine,
                  endLine: comment.endLine,
                  text: pick(comment.text),
                })
                .then(() => refreshWorkbench())
                .catch((err: unknown) => {
                  toast.error(describeError(err).text);
                });
            },
          },
        });
      })
      .catch((err: unknown) => {
        toast.error(describeError(err).text);
      });
  };

  const workspaceFiles = useMemo(
    () => workbench?.files ?? {},
    [workbench?.files],
  );
  const suggestItems = useMemo(
    () =>
      trigger
        ? buildSuggestItems(
            trigger.kind,
            trigger.query,
            workbench?.bots ?? [],
            workspaceFiles,
          )
        : [],
    [trigger, workbench?.bots, workspaceFiles],
  );
  const safeSuggestIndex =
    suggestItems.length > 0 ? suggestIndex % suggestItems.length : 0;

  const executeSlashCommand = (
    cmd: SlashCommand | InlineSlashCommand,
    replaceRange?: { start: number; end: number },
  ) => {
    const clearRange = () => {
      if (!replaceRange) return;
      const before = draft.text.slice(0, replaceRange.start);
      const after = draft.text.slice(replaceRange.end);
      setText(`${before}${after}`.replace(/^\s+/, ''));
    };

    if (cmd === '/compact' && sessionId && shell && !running) {
      clearRange();
      void handleCompact();
      return;
    }
    if (cmd === '/diff') {
      clearRange();
      getPrefsState().setRightPanelOpen(true);
      getUiState().openPanelTab({ id: 'diff', kind: 'diff' });
      return;
    }
    if (cmd === '/terminal') {
      clearRange();
      getPrefsState().setRightPanelOpen(true);
      getUiState().openPanelTab({ id: 'terminal', kind: 'terminal' });
      return;
    }
    if (cmd === '/soul') {
      clearRange();
      getPrefsState().setRightPanelOpen(true);
      if (ctx.bot) {
        getUiState().openPanelTab({
          id: `soul:${ctx.bot.id}`,
          kind: 'soul',
          botId: ctx.bot.id,
        });
      }
      return;
    }
    if (cmd === '/btw') {
      clearRange();
      getPrefsState().setRightPanelOpen(true);
      const forkId = `fork:${sessionId ?? 'new'}:${Date.now().toString(36)}`;
      getUiState().openPanelTab({
        id: forkId,
        kind: 'fork',
        sourceSessionId: sessionId ?? undefined,
        botId: ctx.bot?.id,
        title: t('panel.tabFork'),
      });
      return;
    }

    const nextText = replaceRange
      ? `${draft.text.slice(0, replaceRange.start)}${cmd} ${draft.text.slice(replaceRange.end)}`
      : `${cmd} `;
    setText(nextText);
    requestAnimationFrame(() => {
      const node = textarea.current;
      if (!node) return;
      node.focus();
      const pos = replaceRange
        ? replaceRange.start + cmd.length + 1
        : node.value.length;
      node.setSelectionRange(pos, pos);
    });
  };

  const handleSlashCommand = (cmd: SlashCommand) => {
    setTrigger(null);
    executeSlashCommand(cmd);
  };

  const handleSelectSuggest = (item: SuggestItem) => {
    const activeTrigger = trigger;
    setTrigger(null);
    setSuggestIndex(0);
    if (item.kind === 'command') {
      executeSlashCommand(item.command, activeTrigger ?? undefined);
      return;
    }
    if (activeTrigger) {
      const before = draft.text.slice(0, activeTrigger.start);
      const after = draft.text.slice(activeTrigger.end);
      setText(`${before}${after}`.replace(/^\s+/, ''));
    }
    if (item.kind === 'bot') {
      addComposerChip(key, {
        id: `bot:${item.bot.id}`,
        type: 'bot',
        label: `@${item.bot.id}`,
        botId: item.bot.id,
      });
    } else {
      addComposerChip(key, {
        id: `file:${item.path}`,
        type: 'file',
        label: `@${baseName(item.path)}`,
      });
    }
    requestAnimationFrame(() => textarea.current?.focus());
  };

  const handleStop = () => {
    if (onStop) {
      onStop();
      return;
    }
    if (!shell || !sessionId) return;
    void shell.cancelSession(sessionId).catch((err: unknown) => {
      toast.error(describeError(err).text);
    });
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.nativeEvent.isComposing || event.key === 'Process') return;

    if (trigger) {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        if (suggestItems.length > 0) {
          setSuggestIndex((prev) => (prev + 1) % suggestItems.length);
        }
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        if (suggestItems.length > 0) {
          setSuggestIndex(
            (prev) => (prev - 1 + suggestItems.length) % suggestItems.length,
          );
        }
        return;
      }
      if ((event.key === 'Enter' && !event.shiftKey) || event.key === 'Tab') {
        const picked = suggestItems[safeSuggestIndex];
        if (picked) {
          event.preventDefault();
          handleSelectSuggest(picked);
          return;
        }
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        setTrigger(null);
        return;
      }
    }

    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault();
      submit();
      return;
    }
    // 输入历史：输入框为空或正在浏览时 ↑/↓。
    if (
      (event.key === 'ArrowUp' || event.key === 'ArrowDown') &&
      !event.shiftKey &&
      history.length > 0
    ) {
      const state = browsing.current;
      if (!state && (draft.text !== '' || event.key === 'ArrowDown')) return;
      event.preventDefault();
      const index = state
        ? state.index + (event.key === 'ArrowUp' ? -1 : 1)
        : history.length - 1;
      if (index >= history.length) {
        setText(state?.saved ?? '');
        browsing.current = null;
        return;
      }
      const clamped = Math.max(0, index);
      const entry = history[clamped];
      if (entry === undefined) return;
      browsing.current = { index: clamped, saved: state?.saved ?? draft.text };
      setText(entry);
    }
  };

  const showTopTray = sessionComments.length > 0 || chips.length > 0;

  return (
    <div className="mx-auto w-full max-w-[calc(720rem/14+48rem/14)] px-6 pb-4">
      <div
        className={cn(
          'relative rounded-xl border bg-card shadow-sm transition-[border-color,box-shadow] duration-[120ms]',
          focused ? 'border-ring shadow-md' : 'border-input',
          dragging && 'border-dashed border-ring',
        )}
        onDragEnter={(event) => {
          if (event.dataTransfer.types.includes('Files')) {
            dragDepthRef.current += 1;
            setDragging(true);
          }
        }}
        onDragOver={(event) => {
          if (event.dataTransfer.types.includes('Files')) {
            event.preventDefault();
            setDragging(true);
          }
        }}
        onDragLeave={() => {
          dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
          if (dragDepthRef.current === 0) setDragging(false);
        }}
        onDrop={(event) => {
          event.preventDefault();
          dragDepthRef.current = 0;
          setDragging(false);
          void addFiles([...event.dataTransfer.files]);
        }}
      >
        {trigger && (
          <ComposerSuggestPopover
            kind={trigger.kind}
            items={suggestItems}
            activeIndex={safeSuggestIndex}
            placement="top"
            onHover={setSuggestIndex}
            onSelect={handleSelectSuggest}
          />
        )}

        {showTopTray && (
          <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5">
            {sessionId && sessionComments.length > 0 && (
              <CommentChipPopover
                comments={sessionComments}
                files={workspaceFiles}
                onDelete={shell ? handleDeleteComment : undefined}
              />
            )}
            {chips.map((chip) => (
              <ReferenceChip
                key={chip.id}
                chip={chip}
                bot={
                  chip.botId
                    ? workbench?.bots.find((b) => b.id === chip.botId)
                    : null
                }
                onRemove={() => {
                  removeComposerChip(key, chip.id);
                }}
              />
            ))}
          </div>
        )}

        <Attachments
          items={draft.attachments}
          error={error}
          onRemove={(id) => {
            updateDraft((latest) => ({
              ...latest,
              attachments: latest.attachments.filter((item) => item.id !== id),
            }));
          }}
        />

        <div className="px-3 pt-2 pb-1">
          <textarea
            ref={textarea}
            id={isSplitPane ? undefined : 'composer'}
            aria-label="消息"
            rows={1}
            value={draft.text}
            placeholder={placeholder ?? t('composer.replyPh')}
            onChange={(event) => {
              browsing.current = null;
              const next = event.target.value;
              setText(next);
              const match = findComposerTrigger(
                next,
                event.target.selectionStart,
              );
              setTrigger(match);
              if (match) setSuggestIndex(0);
            }}
            onKeyDown={onKeyDown}
            onFocus={() => {
              setFocused(true);
            }}
            onBlur={() => {
              setFocused(false);
              setTrigger(null);
            }}
            onPaste={(event) => {
              const files = [...event.clipboardData.files];
              if (files.length) {
                event.preventDefault();
                void addFiles(files);
              }
            }}
            className="max-h-[40vh] min-h-[calc(22rem/14)] w-full resize-none bg-transparent py-1 text-base leading-[1.57] outline-none placeholder:text-muted-foreground"
          />
        </div>

        <div className="flex items-center gap-1 px-2 pb-2">
          <AttachMenu
            files={workspaceFiles}
            onAddFile={(path) => {
              addComposerChip(key, {
                id: `file:${path}`,
                type: 'file',
                label: `@${baseName(path)}`,
              });
            }}
            onUploadImage={() => {
              fileInput.current?.click();
            }}
            onAddLink={() => {
              addComposerChip(key, {
                id: 'link:docs.anthropic.com/agents',
                type: 'link',
                label: 'docs.anthropic.com/agents',
              });
            }}
            onCommand={handleSlashCommand}
          />
          <input
            ref={fileInput}
            type="file"
            multiple
            hidden
            data-testid="composer-file"
            onChange={(event) => {
              void addFiles([...(event.target.files ?? [])]);
              event.target.value = '';
            }}
          />

          {sessionId !== null && (
            <ModelPickerPopover
              engine={ctx.engine}
              model={activeModel}
              effort={activeEffort}
              fast={activeFast}
              onChange={handleModelChange}
            />
          )}

          <span className="flex-1" />

          {sessionId !== null && (
            <ContextPopover
              ctxTokens={ctx.ctxTokens}
              ctxPrevTokens={ctx.ctxPrevTokens}
              running={running}
              compacting={compacting}
              onCompact={
                shell
                  ? () => {
                      void handleCompact();
                    }
                  : undefined
              }
            />
          )}

          <PermissionMenu perm={activePerm} onChange={handlePermChange} />

          {running ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('composer.stop')}
                  onClick={handleStop}
                  className="flex size-7 shrink-0 items-center justify-center rounded-md bg-foreground text-background transition-colors duration-[120ms] hover:bg-foreground/90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
                >
                  <Square aria-hidden className="size-3 fill-current" />
                </button>
              </TooltipTrigger>
              <TooltipContent>{t('composer.stop')}</TooltipContent>
            </Tooltip>
          ) : (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  aria-label={t('composer.send')}
                  disabled={!canSend}
                  onClick={submit}
                  className={cn(
                    'flex size-7 shrink-0 items-center justify-center rounded-md transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring',
                    canSend
                      ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                      : 'bg-muted text-muted-foreground',
                  )}
                >
                  <ArrowUp aria-hidden className="size-4" />
                </button>
              </TooltipTrigger>
              <TooltipContent>{t('composer.send')} ↩</TooltipContent>
            </Tooltip>
          )}
        </div>
      </div>

      {running && (
        <p className="mt-1 px-1 text-2xs text-muted-foreground">
          任务执行中 · 新消息将并入当前任务
        </p>
      )}
    </div>
  );
}
