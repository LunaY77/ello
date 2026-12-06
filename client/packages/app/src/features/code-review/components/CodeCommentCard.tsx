import { MessageSquare, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { formatLineRange } from '../model/syntax-highlight';

import { Button } from '@/components/ui/button';
import { Textarea } from '@/components/ui/textarea';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { CodeComment } from '@/lib/api';
import { isMac } from '@/lib/platform';

interface SavedCommentCardProps {
  comment: CodeComment;
  onDelete: (id: string) => void;
  deleting?: boolean;
}

/** 已保存的内联代码批注卡片（纯字符串 `body`，无实体 LocalizedText）。 */
export function SavedCommentCard({
  comment,
  onDelete,
  deleting = false,
}: SavedCommentCardProps) {
  const { t } = useI18n();
  const range = formatLineRange(comment.start_line, comment.end_line);

  return (
    <div
      data-note-id={comment.id}
      className="mx-3 my-2 rounded-lg border border-border bg-popover p-3 font-sans text-xs shadow-sm"
    >
      <div className="mb-1.5 flex items-center gap-1.5 whitespace-nowrap">
        <MessageSquare className="size-3.5 shrink-0 text-primary" />
        <span className="font-medium text-foreground">{t('cmt.verb')}</span>
        <span className="font-mono text-2xs text-muted-foreground tabular-nums">
          L{range}
        </span>
        <span className="flex-1" />
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              disabled={deleting}
              aria-label={t('cmt.remove')}
              onClick={() => {
                onDelete(comment.id);
              }}
            >
              <X className="size-3.5" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{t('cmt.remove')}</TooltipContent>
        </Tooltip>
      </div>
      <p className="leading-relaxed whitespace-pre-wrap text-foreground">
        {comment.body}
      </p>
    </div>
  );
}

interface InlineCommentEditorProps {
  startLine: number;
  endLine: number;
  submitting: boolean;
  onSave: (text: string) => void;
  onCancel: () => void;
}

/** 行内批注输入卡片：标题强制单行不换行，即使目录树展开也保持紧凑。 */
export function InlineCommentEditor({
  startLine,
  endLine,
  submitting,
  onSave,
  onCancel,
}: InlineCommentEditorProps) {
  const { t } = useI18n();
  const [text, setText] = useState('');
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const range = formatLineRange(startLine, endLine);
  const submitShortcut = isMac() ? '⌘↵' : 'Ctrl+↵';

  useEffect(() => {
    textareaRef.current?.focus({ preventScroll: true });
  }, []);

  const handleSubmit = () => {
    const trimmed = text.trim();
    if (!trimmed || submitting) return;
    onSave(trimmed);
  };

  return (
    <div
      data-note-editor="true"
      className="mx-3 my-2 rounded-lg border border-border bg-popover p-3 font-sans text-xs shadow-md"
    >
      <div className="mb-2 flex items-center gap-1.5 whitespace-nowrap">
        <MessageSquare className="size-3.5 shrink-0 text-primary" />
        <span className="font-medium text-foreground">{t('cmt.verb')}</span>
        <span className="font-mono text-2xs text-muted-foreground tabular-nums">
          L{range}
        </span>
      </div>
      <Textarea
        ref={textareaRef}
        value={text}
        onChange={(event) => {
          setText(event.target.value);
        }}
        onKeyDown={(event) => {
          if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
            event.preventDefault();
            handleSubmit();
          } else if (event.key === 'Escape') {
            event.preventDefault();
            onCancel();
          }
        }}
        aria-label={t('cmt.notePh')}
        placeholder={t('cmt.notePh')}
        rows={3}
        className="min-h-16 resize-y text-xs"
      />
      <div className="mt-2 flex items-center justify-end gap-1.5">
        <Button
          type="button"
          variant="ghost"
          size="xs"
          disabled={submitting}
          onClick={onCancel}
        >
          {t('common.cancel')}
        </Button>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              size="xs"
              disabled={!text.trim() || submitting}
              onClick={handleSubmit}
            >
              {t('common.save')}
            </Button>
          </TooltipTrigger>
          <TooltipContent>
            {t('common.save')} {submitShortcut}
          </TooltipContent>
        </Tooltip>
      </div>
    </div>
  );
}
