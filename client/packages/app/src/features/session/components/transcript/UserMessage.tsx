import { contentText, type InputEntry } from '@ello/client';
import { Copy, Undo2 } from 'lucide-react';
import { memo, useLayoutEffect, useRef, useState } from 'react';

import { inputImages } from '../../model/images';

import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { copyText } from '@/lib/clipboard';
import { cn } from '@/utils/cn';

const COLLAPSE_LINES = 12;

interface Props {
  entry: InputEntry;
  onRewind?(seq: number): void;
}

/** 用户消息：右对齐浅底气泡、保留换行、不渲染 Markdown；超过 12 行折叠。悬停或聚焦时出现复制与“从这里重新编辑”。 */
export const UserMessage = memo(function UserMessage({
  entry,
  onRewind,
}: Props) {
  const text = contentText(entry.content);
  const images = inputImages(entry.content);
  const [expanded, setExpanded] = useState(false);
  const [long, setLong] = useState(false);
  const [preview, setPreview] = useState<string | null>(null);
  const textRef = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    setLong(text.split('\n').length > COLLAPSE_LINES);
  }, [text]);
  return (
    <div className="group/user flex justify-end gap-1.5" tabIndex={-1}>
      <div className="flex shrink-0 items-start gap-0.5 pt-1 opacity-0 transition-opacity duration-[120ms] group-focus-within/user:opacity-100 group-hover/user:opacity-100">
        <IconAction label="复制" onClick={() => void copyText(text)}>
          <Copy className="size-3.5" />
        </IconAction>
        {onRewind && (
          <IconAction
            label="从这里重新编辑"
            onClick={() => onRewind(entry.seq)}
          >
            <Undo2 className="size-3.5" />
          </IconAction>
        )}
      </div>
      <div className="max-w-[80%] rounded-xl bg-muted px-3 py-2 text-sm text-foreground">
        {images.length > 0 && (
          <div className="mb-1.5 flex flex-wrap gap-1.5">
            {images.map((url, index) => (
              <button
                key={index}
                type="button"
                aria-label={`查看图片 ${index + 1}`}
                onClick={() => setPreview(url)}
                className="overflow-hidden rounded-md focus-visible:outline-2 focus-visible:outline-ring"
              >
                <img src={url} alt="" className="size-16 object-cover" />
              </button>
            ))}
          </div>
        )}
        {text && (
          <div
            ref={textRef}
            className={cn(
              'break-words whitespace-pre-wrap',
              long && !expanded && 'line-clamp-[12]',
            )}
          >
            {text}
          </div>
        )}
        {long && (
          <button
            type="button"
            onClick={() => setExpanded(!expanded)}
            className="mt-1 text-2xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
          >
            {expanded ? '收起' : '展开全部'}
          </button>
        )}
      </div>
      <Dialog
        open={preview !== null}
        onOpenChange={(open) => !open && setPreview(null)}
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

export function IconAction({
  label,
  onClick,
  children,
}: {
  label: string;
  onClick(): void;
  children: React.ReactNode;
}) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          aria-label={label}
          onClick={onClick}
          className="flex size-6 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring"
        >
          {children}
        </button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}
