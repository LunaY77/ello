import { ArrowUp } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { checkAttachment, readAttachment } from '../../model/images';

import { AddAttachmentButton, Attachments } from './Attachments';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  draftKey,
  EMPTY_DRAFT,
  getUiState,
  useUiStore,
  type Attachment,
  type Draft,
} from '@/store/ui';
import { cn } from '@/utils/cn';

interface Props {
  /** 新会话为 null。 */
  sessionId: string | null;
  /** 这个会话里主人说过的话，旧的在前；空输入框里按 ↑ 浏览。 */
  history?: readonly string[];
  /** 正在运行：新消息会并入当前运行，输入框照常可用。 */
  running?: boolean;
  placeholder?: string;
  /** 上一条还没有结果、这时不能再发（新会话的第一句）：发送按钮不可用，输入框照常可用。 */
  busy?: boolean;
  /** 交出一条消息。草稿随即清空，消息的去向（待发、失败、重发）由对话视图显示。 */
  onSubmit: (text: string, attachments: readonly Attachment[]) => void;
}

/** 输入框：文字、图片与文件附件；Enter 发送，Shift+Enter 换行。运行中也可以发。 */
export function Composer({
  sessionId,
  history = [],
  running = false,
  placeholder,
  busy = false,
  onSubmit,
}: Props) {
  const key = draftKey(sessionId);
  const draft = useUiStore((state) => state.drafts[key] ?? EMPTY_DRAFT);
  const setDraft = useUiStore((state) => state.setDraft);
  const clearDraft = useUiStore((state) => state.clearDraft);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const browsing = useRef<{ index: number; saved: string } | null>(null);
  const mountedRef = useRef(true);
  const dragDepthRef = useRef(0);
  const [error, setError] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [focused, setFocused] = useState(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const hasContent = draft.text.trim() !== '' || draft.attachments.length > 0;
  const canSend = hasContent && !busy;

  // 切换会话时把焦点放回输入框。
  useEffect(() => {
    textarea.current?.focus();
    browsing.current = null;
  }, [key]);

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

  const onKeyDown = (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.nativeEvent.isComposing || event.key === 'Process') return;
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
        <div className="flex items-end gap-2 py-2 pr-2 pl-3">
          <textarea
            ref={textarea}
            id="composer"
            aria-label="消息"
            rows={1}
            value={draft.text}
            placeholder={
              placeholder ??
              (running ? '补充一句，会并入正在进行的运行' : '和 Ello 说点什么')
            }
            onChange={(event) => {
              browsing.current = null;
              setText(event.target.value);
            }}
            onKeyDown={onKeyDown}
            onFocus={() => {
              setFocused(true);
            }}
            onBlur={() => {
              setFocused(false);
            }}
            onPaste={(event) => {
              const files = [...event.clipboardData.files];
              if (files.length) {
                event.preventDefault();
                void addFiles(files);
              }
            }}
            className="max-h-[40vh] min-h-[calc(22rem/14)] flex-1 resize-none bg-transparent py-1 text-base leading-[1.57] outline-none placeholder:text-muted-foreground"
          />
          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label="发送"
                disabled={!canSend}
                onClick={submit}
                className={cn(
                  'flex size-8 shrink-0 items-center justify-center rounded-md transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring',
                  canSend
                    ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                    : 'bg-muted text-muted-foreground',
                )}
              >
                <ArrowUp className="size-4" />
              </button>
            </TooltipTrigger>
            <TooltipContent>发送 ↩</TooltipContent>
          </Tooltip>
        </div>
      </div>
      <div className="mt-1.5 flex items-center gap-1.5 px-1">
        <AddAttachmentButton onClick={() => fileInput.current?.click()} />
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
        <span className="flex-1" />
        {running && (
          <span className="text-2xs text-muted-foreground">
            正在运行 · 新消息会并入
          </span>
        )}
      </div>
    </div>
  );
}
