import {
  ArrowUpRight,
  Check,
  Copy,
  RotateCcw,
  ZoomIn,
  ZoomOut,
} from 'lucide-react';
import { useCallback, useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { useI18n } from '@/hooks/use-i18n';

export interface ImageLightboxProps {
  open: boolean;
  filePath: string;
  src?: string;
  onOpenChange: (open: boolean) => void;
  onOpenInRightSplit?: (filePath: string) => void;
}

/**
 * 轻量图片 Lightbox 原地放大预览弹窗：
 * 支持缩放、复制路径与一键在右分屏打开（使用 Radix Dialog 自动与原生 WebContentsView 做好遮挡避让）。
 */
export function ImageLightbox({
  open,
  filePath,
  src,
  onOpenChange,
  onOpenInRightSplit,
}: ImageLightboxProps) {
  const { pick } = useI18n();
  const [zoom, setZoom] = useState(1);
  const [copied, setCopied] = useState(false);

  const fileName = filePath.split('/').pop() || filePath;

  const handleCopyPath = useCallback(() => {
    if (typeof navigator !== 'undefined') {
      void navigator.clipboard.writeText(filePath);
    }
    setCopied(true);
    setTimeout(() => {
      setCopied(false);
    }, 1200);
  }, [filePath]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-3xl">
        <DialogHeader>
          <DialogTitle className="flex items-center justify-between gap-2 pr-8 text-sm">
            <span title={filePath} className="truncate font-mono">
              {fileName}
            </span>
            <div className="flex shrink-0 items-center gap-1">
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={pick({ zh: '缩小图片', en: 'Zoom out' })}
                onClick={() => {
                  setZoom((z) => Math.max(0.5, Number((z - 0.25).toFixed(2))));
                }}
              >
                <ZoomOut className="size-3.5" />
              </Button>
              <span className="px-1 font-mono text-2xs text-muted-foreground tabular-nums">
                {Math.round(zoom * 100)}%
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={pick({ zh: '放大图片', en: 'Zoom in' })}
                onClick={() => {
                  setZoom((z) => Math.min(3, Number((z + 0.25).toFixed(2))));
                }}
              >
                <ZoomIn className="size-3.5" />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={pick({ zh: '重置缩放', en: 'Reset zoom' })}
                onClick={() => {
                  setZoom(1);
                }}
              >
                <RotateCcw className="size-3.5" />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={pick({ zh: '复制路径', en: 'Copy path' })}
                onClick={handleCopyPath}
              >
                {copied ? (
                  <Check className="size-3.5 text-success" />
                ) : (
                  <Copy className="size-3.5" />
                )}
              </Button>
              {onOpenInRightSplit && (
                <Button
                  type="button"
                  variant="secondary"
                  size="xs"
                  onClick={() => {
                    onOpenChange(false);
                    onOpenInRightSplit(filePath);
                  }}
                >
                  <span>
                    {pick({ zh: '在右分屏打开', en: 'Open in right split' })}
                  </span>
                  <ArrowUpRight aria-hidden className="ml-0.5 size-3" />
                </Button>
              )}
            </div>
          </DialogTitle>
        </DialogHeader>

        <div className="flex max-h-[70vh] min-h-[240px] items-center justify-center overflow-auto rounded-lg border border-border bg-muted/40 p-4">
          {src ? (
            <img
              src={src}
              alt={fileName}
              style={{ transform: `scale(${zoom})` }}
              className="max-h-[62vh] max-w-full rounded object-contain transition-transform duration-100"
            />
          ) : (
            <div className="text-center text-xs text-muted-foreground">
              <div className="font-mono text-foreground">{filePath}</div>
              <div className="mt-1">
                {pick({
                  zh: '可在右分屏查看完整文件',
                  en: 'Open in right split to inspect full file',
                })}
              </div>
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
