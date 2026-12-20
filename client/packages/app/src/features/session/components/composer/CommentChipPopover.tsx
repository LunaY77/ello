import { FileCode2, MessageSquareText, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import { baseName } from '../../model/session-meta';

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { CodeComment } from '@/lib/api';
import { formatCommentCount } from '@/lib/i18n';
import { getPrefsActions } from '@/store/prefs';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchState,
  useWorkbenchActions,
} from '@/store/workbench';

export interface CommentChipPopoverProps {
  comments: readonly CodeComment[];
  modifiedLinesByFile?: Readonly<Record<string, readonly number[]>>;
  onJump?: (comment: CodeComment) => void;
  onDelete?: (comment: CodeComment) => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultOpen?: boolean;
}

/** 输入区顶部同步批注 Chip：按文件分组展示代码批注，支持跳转定位与移除。 */
export function CommentChipPopover({
  comments,
  modifiedLinesByFile = {},
  onJump,
  onDelete,
  defaultOpen = false,
}: CommentChipPopoverProps) {
  const { locale, t } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const setCodeFlash = useWorkbenchActions().setCodeFlash;
  const openPanelTab = useWorkbenchActions().openPanelTab;
  const openToolTab = useWorkbenchActions().openToolTab;

  const groups = useMemo(() => {
    const order: string[] = [];
    const byFile = new Map<string, CodeComment[]>();
    for (const comment of comments) {
      let bucket = byFile.get(comment.file_path);
      if (!bucket) {
        bucket = [];
        byFile.set(comment.file_path, bucket);
        order.push(comment.file_path);
      }
      bucket.push(comment);
    }
    return order.map((file) => ({ file, items: byFile.get(file) ?? [] }));
  }, [comments]);

  if (comments.length === 0) return null;

  const chipLabel = formatCommentCount(locale, comments.length);

  const handleJump = (comment: CodeComment) => {
    setOpen(false);
    if (onJump) {
      onJump(comment);
      return;
    }
    setCodeFlash({
      file: comment.file_path,
      start: comment.start_line,
      end: comment.end_line,
    });
    const wbState = getWorkbenchState();
    const targetBotId =
      extractBotIdFromSpaceKey(wbState.activeSpaceKey) ??
      extractBotIdFromSpaceKey(wbState.lastBotSpaceKey);
    if (targetBotId) {
      openToolTab(
        targetBotId,
        {
          kind: 'file',
          title: baseName(comment.file_path),
          filePath: comment.file_path,
          sessionId: comment.session_id || undefined,
          worktreeId: comment.worktree_id || undefined,
          viewMode: 'source',
          revealLine: comment.start_line,
        },
        'secondary',
      );
      return;
    }
    getPrefsActions().setRightPanelOpen(true);
    openPanelTab({
      id: `file:${comment.file_path}`,
      kind: 'code',
      file: comment.file_path,
    });
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="inline-flex h-6 items-center gap-1 rounded-full border border-primary/25 bg-primary/10 px-2 text-xs font-medium text-primary transition-colors hover:bg-primary/15 focus-visible:outline-2 focus-visible:outline-ring"
        >
          <MessageSquareText aria-hidden className="size-3 shrink-0" />
          <span className="tabular-nums">{chipLabel}</span>
        </button>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="start"
        className="w-[320px] max-w-[calc(100vw-2rem)] p-0"
      >
        <div className="max-h-72 divide-y divide-border overflow-y-auto">
          {groups.map(({ file, items }) => {
            const modified = modifiedLinesByFile[file] ?? [];
            return (
              <div key={file} className="p-2">
                <div className="mb-1.5 flex items-center justify-between gap-2 px-1">
                  <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-foreground">
                    <FileCode2
                      aria-hidden
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span className="truncate font-mono" title={file}>
                      {baseName(file)}
                    </span>
                  </span>
                  <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-2xs font-medium text-muted-foreground tabular-nums">
                    {items.length}
                  </span>
                </div>
                <div className="flex flex-col gap-1">
                  {items.map((comment) => {
                    const range =
                      comment.start_line === comment.end_line
                        ? `L${comment.start_line}`
                        : `L${comment.start_line}-${comment.end_line}`;
                    const overlapsModified = modified.some(
                      (line) =>
                        line >= comment.start_line && line <= comment.end_line,
                    );
                    return (
                      <div
                        key={comment.id}
                        className="flex items-start gap-1 rounded-md p-1 transition-colors hover:bg-accent/60"
                      >
                        <button
                          type="button"
                          aria-label={`${t('cmt.jumpTo')} ${range}`}
                          onClick={() => {
                            handleJump(comment);
                          }}
                          className="flex min-w-0 flex-1 flex-col gap-0.5 rounded-sm px-1 py-0.5 text-left focus-visible:outline-2 focus-visible:outline-ring"
                        >
                          <span className="flex items-center gap-1.5">
                            <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                              {range}
                            </span>
                            {overlapsModified && (
                              <span className="rounded-sm bg-primary/10 px-1 py-0.25 text-2xs font-medium text-primary">
                                {t('cmt.agentEdits')}
                              </span>
                            )}
                          </span>
                          <span className="line-clamp-2 text-xs leading-snug text-foreground">
                            {comment.body}
                          </span>
                        </button>
                        {onDelete && (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <button
                                type="button"
                                aria-label={t('cmt.remove')}
                                onClick={() => {
                                  onDelete(comment);
                                }}
                                className="flex size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <X aria-hidden className="size-3.5" />
                              </button>
                            </TooltipTrigger>
                            <TooltipContent>{t('cmt.remove')}</TooltipContent>
                          </Tooltip>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}
