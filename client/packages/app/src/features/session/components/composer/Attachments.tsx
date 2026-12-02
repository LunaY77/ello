import { FileText, Paperclip, X } from 'lucide-react';
import { useState } from 'react';

import { ImageLightboxModal } from '@/components/image-lightbox/ImageLightboxModal';
import { useI18n } from '@/hooks/use-i18n';
import type { Attachment } from '@/store/ui';

/** 输入框上方：要附上的图片缩略图与文件名，支持点击全窗 Lightbox 放大预览及逐个移除。 */
export function Attachments({
  items,
  error,
  onRemove,
}: {
  items: readonly Attachment[];
  error: string | null;
  onRemove: (id: string) => void;
}) {
  const { t } = useI18n();
  const [lightbox, setLightbox] = useState<{
    src: string;
    name: string;
  } | null>(null);

  if (!items.length && !error) return null;

  return (
    <>
      <div className="flex flex-col gap-1 px-3 pt-3">
        {items.length > 0 && (
          <div className="flex flex-wrap items-center gap-2">
            {items.map((item) => (
              <div key={item.id} className="group/attachment relative">
                {item.kind === 'image' ? (
                  <button
                    type="button"
                    aria-label={`${t('browser.previewImage')}: ${item.name}`}
                    data-testid="composer-attachment-image-btn"
                    onClick={() => {
                      setLightbox({ src: item.url, name: item.name });
                    }}
                    className="block overflow-hidden rounded-md border border-border/70 bg-background transition-opacity duration-[120ms] hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <img
                      src={item.url}
                      alt={item.name}
                      className="size-12 object-cover"
                    />
                  </button>
                ) : (
                  <div className="flex h-12 max-w-48 items-center gap-1.5 rounded-md border border-border px-2 text-xs text-muted-foreground">
                    <FileText aria-hidden className="size-4 shrink-0" />
                    <span className="truncate">{item.name}</span>
                  </div>
                )}
                <button
                  type="button"
                  aria-label={t('composer.removeToken', { label: item.name })}
                  onClick={() => {
                    onRemove(item.id);
                  }}
                  className="absolute -top-1.5 -right-1.5 flex size-5 items-center justify-center rounded-full border border-border bg-popover text-muted-foreground shadow-sm transition-colors duration-[120ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <X className="size-3" />
                </button>
              </div>
            ))}
          </div>
        )}
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>

      <ImageLightboxModal
        src={lightbox?.src ?? null}
        fileName={lightbox?.name}
        onClose={() => {
          setLightbox(null);
        }}
      />
    </>
  );
}

/** 独立附件按钮，供需要紧凑触发器的场景复用。 */
export function AddAttachmentButton({ onClick }: { onClick: () => void }) {
  const { t } = useI18n();
  return (
    <button
      type="button"
      aria-label={t('composer.attachFiles')}
      title={t('composer.attachFiles')}
      onClick={onClick}
      className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
    >
      <Paperclip className="size-3.5" />
    </button>
  );
}
