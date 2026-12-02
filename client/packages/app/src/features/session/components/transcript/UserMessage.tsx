import { FileText, Reply, Undo2 } from 'lucide-react';
import {
  Fragment,
  memo,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';

import { channelLabel, type EventInput } from '../../model/event-input';
import type { InputImage } from '../../model/steps';

import { CopyActionButton } from './CopyActionButton';
import type { ReplyQuote } from './transcript-state';
import {
  parseUserMessageTokens,
  type UserMessageSegment,
} from './user-message-tokens';
import { UserMessageTokenChip } from './UserMessageTokenChip';

import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { formatMessageTime } from '@/lib/i18n';
import { cn } from '@/utils/cn';

const COLLAPSE_LINES = 12;

/** 气泡里的一张图：记录里的图片按 ref 从服务取，待发消息里的图片直接用 data URL。 */
export type BubbleImage =
  | { kind: 'record'; sessionId: string; image: InputImage }
  | { kind: 'local'; url: string };

interface Props {
  text: string;
  /** 可选：外层已解析好的结构化片段（优先直接渲染，未传时自动从 `text` 解析行内芯片）。 */
  segments?: readonly UserMessageSegment[];
  images?: readonly BubbleImage[];
  /** 已存进收件目录的文件，或待发消息里的文件名。 */
  files?: readonly string[];
  /** 来自哪个渠道；App 发的不标。 */
  channel?: string;
  /** 你回复时带进来的、Ello 之前发的消息。 */
  carried?: EventInput['carried'];
  /** 通过 Reply 引用条发送时关联的被引用回复锚点（可点击回跳）。 */
  replyQuote?: ReplyQuote;
  /** 点击引用锚点回跳到原回复。 */
  onJumpToQuote?: (stepKey: string) => void;
  /** 发送时间（ISO 或 HH:MM）。 */
  at?: string;
  /** 点击回退到此处（打开双模式安全 Rewind 弹窗）。 */
  onRewind?: () => void;
  /** 气泡下方的一行状态（待发、失败）。 */
  footer?: ReactNode;
  pending?: boolean;
}

/** 你的话：右对齐浅底气泡、保留换行、行内渲染 @bot/@file//cmd/$skill/#chat 原子芯片；超过 12 行折叠；下方悬浮显示复制、时间、回退操作条。 */
export const UserMessage = memo(function UserMessage({
  text,
  segments,
  images = [],
  files = [],
  channel,
  carried = [],
  replyQuote,
  onJumpToQuote,
  at,
  onRewind,
  footer,
  pending,
}: Props) {
  const { locale, t } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const [preview, setPreview] = useState<string | null>(null);
  const long = text.split('\n').length > COLLAPSE_LINES;
  const source = channel && channel !== 'app' ? channelLabel(channel) : null;
  const showActions =
    !pending && (Boolean(text) || Boolean(at) || Boolean(onRewind));
  const renderedSegments = useMemo<readonly UserMessageSegment[]>(
    () =>
      segments && segments.length > 0 ? segments : parseUserMessageTokens(text),
    [segments, text],
  );

  return (
    <div
      data-testid="user-message"
      className="group/user flex flex-col items-end gap-1"
      tabIndex={-1}
    >
      {replyQuote && (
        <button
          type="button"
          onClick={() => {
            onJumpToQuote?.(replyQuote.stepKey);
          }}
          className="flex max-w-[80%] items-center gap-1.5 rounded-md px-1.5 py-0.5 text-left text-2xs text-muted-foreground transition-colors duration-[150ms] hover:bg-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <Reply aria-hidden className="size-3 shrink-0" />
          <span className="shrink-0 font-medium">
            {t('reply.quotedLabel')}
            {replyQuote.authorLabel ? ` ${replyQuote.authorLabel}` : ''}
          </span>
          <span className="min-w-0 truncate">{replyQuote.excerpt}</span>
        </button>
      )}
      {carried.map((item, index) => (
        <div
          key={index}
          className="flex max-w-[80%] items-start gap-1.5 text-2xs text-muted-foreground"
        >
          <Reply aria-hidden className="mt-0.5 size-3 shrink-0" />
          <span className="line-clamp-2">
            回复 Ello {item.sentAt} 的消息：{item.text}
          </span>
        </div>
      ))}
      <div className="flex w-full justify-end">
        <div
          className={cn(
            'max-w-[80%] rounded-xl bg-muted px-3 py-2 text-sm text-foreground',
            pending && 'opacity-70',
          )}
        >
          {images.length > 0 && (
            <div className="mb-1.5 flex flex-wrap gap-1.5">
              {stableImageEntries(images).map(({ key, image }, index) => (
                <Thumb
                  key={key}
                  index={index}
                  image={image}
                  onOpen={setPreview}
                />
              ))}
            </div>
          )}
          {files.length > 0 && (
            <div className="mb-1.5 flex flex-col gap-1">
              {files.map((name, index) => (
                <div
                  key={index}
                  className="flex items-center gap-1.5 text-xs text-muted-foreground"
                >
                  <FileText aria-hidden className="size-3.5 shrink-0" />
                  <span className="truncate">{name}</span>
                </div>
              ))}
            </div>
          )}
          {renderedSegments.length > 0 && (
            <div
              className={cn(
                'leading-relaxed break-words whitespace-pre-wrap',
                long && !expanded && 'line-clamp-[12]',
              )}
            >
              {renderedSegments.map((segment, index) =>
                segment.type === 'text' ? (
                  <Fragment key={index}>{segment.text}</Fragment>
                ) : (
                  <UserMessageTokenChip key={index} segment={segment} />
                ),
              )}
            </div>
          )}
          {long && (
            <button
              type="button"
              onClick={() => {
                setExpanded(!expanded);
              }}
              className="mt-1 text-2xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
            >
              {expanded ? '收起' : '展开全部'}
            </button>
          )}
        </div>
      </div>
      {showActions && (
        <div className="flex items-center justify-end gap-1 opacity-0 transition-opacity duration-[150ms] group-focus-within/user:opacity-100 group-hover/user:opacity-100">
          {text && <CopyActionButton text={text} label={t('msg.copy')} />}
          {at && (
            <span className="px-1 text-xs text-muted-foreground tabular-nums">
              {formatMessageTime(locale, at)}
            </span>
          )}
          {onRewind && (
            <IconAction label={t('msg.rewind')} onClick={onRewind}>
              <Undo2 aria-hidden className="size-3.5" />
            </IconAction>
          )}
        </div>
      )}
      {(source || footer) && (
        <div className="flex items-center gap-2 text-2xs text-muted-foreground">
          {source && <span>来自{source}</span>}
          {footer}
        </div>
      )}
      <Dialog
        open={preview !== null}
        onOpenChange={(open) => {
          if (!open) setPreview(null);
        }}
      >
        <DialogContent className="max-w-3xl p-2">
          <DialogTitle className="sr-only">图片预览</DialogTitle>
          {preview && (
            <img
              src={preview}
              alt=""
              className="max-h-[80vh] w-full rounded-lg object-contain"
            />
          )}
        </DialogContent>
      </Dialog>
    </div>
  );
});

function Thumb({
  image,
  index,
  onOpen,
}: {
  image: BubbleImage;
  index: number;
  onOpen: (url: string) => void;
}) {
  const url = useImageUrl(image);
  return (
    <button
      type="button"
      aria-label={`查看图片 ${index + 1}`}
      disabled={!url}
      onClick={() => {
        if (url) onOpen(url);
      }}
      className="size-16 overflow-hidden rounded-md bg-background focus-visible:outline-2 focus-visible:outline-ring"
    >
      {url && <img src={url} alt="" className="size-16 object-cover" />}
    </button>
  );
}

function stableImageEntries(
  images: readonly BubbleImage[],
): { key: string; image: BubbleImage }[] {
  const counts = new Map<string, number>();
  return images.map((image, index) => {
    const base =
      image.kind === 'local'
        ? `local:${image.url}`
        : `record:${image.image.ref ?? image.image.url ?? index}`;
    const seen = counts.get(base) ?? 0;
    counts.set(base, seen + 1);
    return { key: seen === 0 ? base : `${base}#${seen}`, image };
  });
}

/** 记录里的图片按 ref 取一次（服务缓存 object URL）；用 `{ key, url }` 防切换竞态。 */
function useImageUrl(image: BubbleImage): string | null {
  const shell = useShell();
  const direct = image.kind === 'local' ? image.url : (image.image.url ?? null);
  const ref = image.kind === 'record' ? image.image.ref : null;
  const sessionId = image.kind === 'record' ? image.sessionId : null;
  const refKey = !direct && ref && sessionId ? `${sessionId}:${ref}` : null;
  const [loaded, setLoaded] = useState<{ key: string; url: string } | null>(
    null,
  );
  useEffect(() => {
    if (!refKey || !ref || !sessionId || !shell) return;
    let alive = true;
    shell.imageUrl(sessionId, ref).then(
      (url) => {
        if (alive) setLoaded({ key: refKey, url });
      },
      () => undefined,
    );
    return () => {
      alive = false;
    };
  }, [refKey, ref, sessionId, shell]);
  if (direct) return direct;
  return loaded && loaded.key === refKey ? loaded.url : null;
}

function IconAction({
  label,
  onClick,
  children,
}: {
  label: string;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          aria-label={label}
          onClick={onClick}
          className="flex size-6 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring"
        >
          {children}
        </button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}
