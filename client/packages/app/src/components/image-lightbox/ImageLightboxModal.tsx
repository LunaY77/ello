import { X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';

import { useI18n } from '@/hooks/use-i18n';
import { getUiState } from '@/store/ui';

export interface ImageLightboxModalProps {
  src: string | null;
  alt?: string;
  fileName?: string;
  onClose: () => void;
}

/**
 * 全窗图片放大预览 Lightbox：
 * - 打开时自动递增 `useUiStore.nativeBrowserOccludedCount`，通知 Electron 原生 `WebContentsView` 立即隐藏避让，
 *   关闭或卸载时成对递减恢复，杜绝原生浏览器视图遮挡预览图；
 * - 支持点击遮罩或按 `Esc` 关闭，并自动回显图片原始分辨率与文件名。
 */
export function ImageLightboxModal({
  src,
  alt,
  fileName,
  onClose,
}: ImageLightboxModalProps) {
  const { t } = useI18n();
  const [dimensions, setDimensions] = useState<{
    src: string;
    width: number;
    height: number;
  } | null>(null);

  const open = Boolean(src);

  // 成对维护原生浏览器遮罩引用计数
  useEffect(() => {
    if (!open) return;
    getUiState().pushNativeBrowserOcclusion();
    return () => {
      getUiState().popNativeBrowserOcclusion();
    };
  }, [open]);

  // Escape 关闭
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown, true);
    return () => {
      window.removeEventListener('keydown', onKeyDown, true);
    };
  }, [open, onClose]);

  if (!src || typeof document === 'undefined') return null;

  const activeDims =
    dimensions && dimensions.src === src
      ? { width: dimensions.width, height: dimensions.height }
      : null;

  const displayTitle = fileName?.trim() || alt?.trim() || '';

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={t('browser.imageLightboxTitle')}
      data-testid="image-lightbox-modal"
      onClick={onClose}
      className="fixed inset-0 z-50 flex flex-col items-center justify-center bg-background/85 p-6 backdrop-blur-md"
    >
      {/* Top floating header bar */}
      <div
        onClick={(event) => {
          event.stopPropagation();
        }}
        className="pointer-events-auto absolute inset-x-0 top-0 flex items-center justify-between gap-3 px-5 py-3.5"
      >
        <div className="flex min-w-0 items-center gap-2 rounded-full border border-border bg-card/90 px-3 py-1 text-xs text-foreground shadow-sm">
          {displayTitle ? (
            <span className="max-w-[50vw] truncate font-medium">
              {displayTitle}
            </span>
          ) : (
            <span className="font-medium">
              {t('browser.imageLightboxTitle')}
            </span>
          )}
          {activeDims ? (
            <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
              {activeDims.width} × {activeDims.height}
            </span>
          ) : null}
        </div>

        <button
          type="button"
          aria-label={t('common.close')}
          data-testid="image-lightbox-close"
          onClick={onClose}
          className="inline-flex size-8 shrink-0 items-center justify-center rounded-full border border-border bg-card/90 text-foreground shadow-sm transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
        >
          <X aria-hidden className="size-4" />
        </button>
      </div>

      {/* Centered full-res image */}
      <div
        onClick={(event) => {
          event.stopPropagation();
        }}
        className="flex max-h-[84vh] max-w-[90vw] items-center justify-center"
      >
        <img
          src={src}
          alt={displayTitle || t('browser.imageLightboxTitle')}
          onLoad={(event) => {
            const img = event.currentTarget;
            if (img.naturalWidth > 0 && img.naturalHeight > 0) {
              setDimensions({
                src,
                width: img.naturalWidth,
                height: img.naturalHeight,
              });
            }
          }}
          className="max-h-[82vh] max-w-[88vw] rounded-xl border border-border bg-card object-contain shadow-2xl"
        />
      </div>
    </div>,
    document.body,
  );
}
