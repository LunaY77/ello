import { ImageIcon, X } from 'lucide-react';

import type { Attachment } from '@/store/ui';
import { cn } from '@/utils/cn';

export function Attachments({
  images,
  error,
  unsupported,
  onRemove,
}: {
  images: readonly Attachment[];
  error: string | null;
  unsupported: boolean;
  onRemove(id: string): void;
}) {
  if (!images.length && !error) return null;
  return (
    <div className="flex flex-col gap-1 px-3 pt-3">
      {images.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {images.map((image) => (
            <div key={image.id} className="group/image relative">
              <img
                src={image.url}
                alt={image.name}
                className={cn(
                  'size-12 rounded-md object-cover',
                  unsupported && 'opacity-50 outline-2 outline-destructive',
                )}
              />
              <button
                type="button"
                aria-label={`移除图片 ${image.name}`}
                onClick={() => onRemove(image.id)}
                className="absolute -top-1.5 -right-1.5 flex size-5 items-center justify-center rounded-full border border-border bg-popover text-muted-foreground shadow-sm hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <X className="size-3" />
              </button>
            </div>
          ))}
        </div>
      )}
      {(error || unsupported) && (
        <p role="alert" className="text-xs text-destructive">
          {error ?? '当前模型不支持图片，请移除图片或切换模型'}
        </p>
      )}
    </div>
  );
}

export function AddImageButton({
  disabled,
  reason,
  onClick,
}: {
  disabled: boolean;
  reason: string | null;
  onClick(): void;
}) {
  return (
    <button
      type="button"
      aria-label="添加图片"
      title={reason ?? '添加图片'}
      disabled={disabled}
      onClick={onClick}
      className="flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-40"
    >
      <ImageIcon className="size-3.5" />
    </button>
  );
}
