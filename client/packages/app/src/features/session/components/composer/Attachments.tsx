import { FileText, Paperclip, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import { ImageLightboxModal } from '@/components/image-lightbox/ImageLightboxModal';
import { useI18n } from '@/hooks/use-i18n';
import { buildLiveImageIndexMap } from '@/lib/composer';
import type { Attachment } from '@/store/composer-drafts';

/**
 * C14 顶部附件条：
 * - 图片（`56×56px` + 左下角 `#N` 微胶囊 + 右上角 `size-4` `×`）与普通文件（`h-14`）混排底边严格齐平；
 * - 点击图片开 `ImageLightboxModal`（对称维护 `nativeBrowserOccludedCount` 含 unmount 清理）；
 * - 失效图片引用发送阻断时提供一键「移除全部失效引用」动作。
 */
export function Attachments({
  items,
  error,
  onRemove,
  onRemoveAllMissingImages,
}: {
  items: readonly Attachment[];
  error: string | null;
  onRemove: (id: string) => void;
  onRemoveAllMissingImages?: () => void;
}) {
  const { t } = useI18n();
  const [lightbox, setLightbox] = useState<{
    src: string;
    name: string;
  } | null>(null);

  const imageIndexMap = useMemo(() => buildLiveImageIndexMap(items), [items]);

  if (!items.length && !error) return null;

  return (
    <>
      <div className="flex flex-col gap-1.5 px-3 pt-3">
        {items.length > 0 && (
          <div
            data-testid="composer-attachments-strip"
            className="flex flex-wrap items-center gap-2"
          >
            {items.map((item) => {
              const imageIdx =
                item.kind === 'image' ? imageIndexMap.get(item.id) : undefined;
              return (
                <div
                  key={item.id}
                  className="ello-enter-chip group/attachment relative"
                >
                  {item.kind === 'image' ? (
                    <button
                      type="button"
                      aria-label={
                        imageIdx !== undefined
                          ? `${t('browser.previewImage')} #${imageIdx}: ${item.name}`
                          : `${t('browser.previewImage')}: ${item.name}`
                      }
                      data-testid="composer-attachment-image-btn"
                      data-attachment-id={item.id}
                      onClick={() => {
                        setLightbox({ src: item.url, name: item.name });
                      }}
                      className="relative block size-14 overflow-hidden rounded-[8px] border border-border bg-background transition-[transform,opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
                    >
                      <img
                        src={item.url}
                        alt={item.name}
                        className="size-full object-cover"
                      />
                      {imageIdx !== undefined && (
                        <span
                          aria-hidden="true"
                          data-testid="composer-attachment-image-index"
                          className="pointer-events-none absolute bottom-1 left-1 inline-flex h-4 items-center rounded-[4px] bg-background/85 px-1 font-mono text-[10px] leading-none font-medium text-foreground tabular-nums backdrop-blur-xs"
                        >
                          #{imageIdx}
                        </span>
                      )}
                    </button>
                  ) : (
                    <div
                      data-testid="composer-attachment-file-card"
                      data-attachment-id={item.id}
                      className="flex h-14 max-w-[180px] items-center gap-2 rounded-[8px] border border-border bg-secondary/50 px-2.5 text-xs text-muted-foreground"
                    >
                      <FileText aria-hidden className="size-4 shrink-0" />
                      <span className="truncate">{item.name}</span>
                    </div>
                  )}
                  <button
                    type="button"
                    aria-label={t('composer.removeToken', { label: item.name })}
                    data-testid={`composer-attachment-remove-${item.id}`}
                    onClick={() => {
                      onRemove(item.id);
                    }}
                    className="absolute -top-1.5 -right-1.5 flex size-4 items-center justify-center rounded-full border border-border bg-popover text-muted-foreground transition-[transform,color] duration-[120ms] ease-[var(--ease-out)] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
                  >
                    <X aria-hidden className="size-2.5" />
                  </button>
                </div>
              );
            })}
          </div>
        )}
        {error && (
          <div
            role="alert"
            className="flex flex-wrap items-center gap-2 text-xs text-destructive"
          >
            <span>{error}</span>
            {onRemoveAllMissingImages && (
              <button
                type="button"
                data-testid="composer-remove-all-missing-images"
                onClick={onRemoveAllMissingImages}
                className="rounded-sm border border-border bg-card px-1.5 py-0.5 text-[11px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                {t('composer.removeAllMissingImages')}
              </button>
            )}
          </div>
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
      className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-[transform,background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
    >
      <Paperclip className="size-3.5" />
    </button>
  );
}
