import { useQuery } from '@tanstack/react-query';
import { Download, FileText, Loader2, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import { ITEM_DETAIL_COPY } from './item-detail-copy';
import {
  formatAttachmentBytes,
  isPreviewableImageAttachment,
  normalizeWorkItemAttachmentRef,
  type NormalizedWorkItemAttachmentRef,
  type PendingAttachmentItem,
  type WorkItemAttachmentPayload,
} from './item-detail-helpers';

import { ImageLightboxModal } from '@/components/image-lightbox/ImageLightboxModal';
import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';

const SAFE_RASTER_IMAGE_MIMES = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
  'image/avif',
]);

/**
 * 右栏 `ItemDetailView` 吸底回复框附件条（与主对话 `Attachments.tsx` 100% 统一视觉语言）：
 * - 图片渲染 `56×56px`（`size-14`）圆角缩略图 + 左下角 `#1`/`#2` 编号微标 + 右上角 `16px ×` 移除钮，
 *   点击打开全局 `ImageLightboxModal`（自动维护 `nativeBrowserOccludedCount` 避让原生浏览器视口）；
 * - 非图片文件渲染 `h-14 max-w-[164px]` 齐平芯片，适配 `320–420px` 窄右栏柔和折行；
 * - 上传中态展示 `size-14` 脉冲骨架块避免布局跳动。
 */
export function PendingAttachmentStrip({
  attachments,
  uploading,
  uploadingCount = 0,
  onRemove,
}: {
  attachments: readonly PendingAttachmentItem[];
  uploading: boolean;
  uploadingCount?: number;
  onRemove: (uri: string) => void;
}) {
  const { pick } = useI18n();
  const [lightbox, setLightbox] = useState<{
    src: string;
    name: string;
  } | null>(null);

  const imageIndexByUri = useMemo(() => {
    const map = new Map<string, number>();
    let seq = 0;
    for (const att of attachments) {
      if (isPreviewableImageAttachment(att) && att.previewUrl) {
        seq += 1;
        map.set(att.uri, seq);
      }
    }
    return map;
  }, [attachments]);

  const skeletonCount = uploading ? Math.max(1, uploadingCount) : 0;
  if (attachments.length === 0 && skeletonCount === 0) return null;

  return (
    <>
      <div
        data-testid="pending-attachments-strip"
        className="flex flex-wrap items-center gap-2 px-1 pt-1.5 pb-0.5"
      >
        {attachments.map((att) => {
          const imageIdx = imageIndexByUri.get(att.uri);
          const isImageThumb =
            imageIdx !== undefined && Boolean(att.previewUrl);

          return (
            <div
              key={att.uri}
              data-testid={`pending-attachment-${att.filename}`}
              className="ello-enter-chip relative inline-flex"
            >
              {isImageThumb && att.previewUrl ? (
                <button
                  type="button"
                  data-testid={`pending-attachment-image-${String(imageIdx)}`}
                  aria-label={pick({
                    zh: `预览图片 #${String(imageIdx)}: ${att.filename}`,
                    en: `Preview image #${String(imageIdx)}: ${att.filename}`,
                  })}
                  onClick={() => {
                    if (!att.previewUrl) return;
                    setLightbox({ src: att.previewUrl, name: att.filename });
                  }}
                  className="ello-press relative block size-14 cursor-pointer overflow-hidden rounded-[8px] border border-border bg-background hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <img
                    src={att.previewUrl}
                    alt={att.filename}
                    className="size-full object-cover"
                  />
                  <span
                    aria-hidden="true"
                    data-testid="pending-attachment-image-index"
                    className="pointer-events-none absolute bottom-1 left-1 inline-flex h-4 items-center rounded-[4px] bg-background/85 px-1 font-mono text-[10px] leading-none font-medium text-foreground tabular-nums backdrop-blur-xs"
                  >
                    #{imageIdx}
                  </span>
                </button>
              ) : (
                <div
                  data-testid="pending-attachment-file-chip"
                  className="flex h-14 max-w-[164px] items-center gap-2 rounded-[8px] border border-border bg-secondary/50 px-2.5"
                >
                  <FileText
                    aria-hidden
                    className="size-4 shrink-0 text-muted-foreground"
                  />
                  <div className="flex min-w-0 flex-col leading-[15px]">
                    <span
                      title={att.filename}
                      className="truncate text-[12px] font-medium text-foreground"
                    >
                      {att.filename}
                    </span>
                    <span className="text-[10.5px] text-muted-foreground tabular-nums">
                      {formatAttachmentBytes(att.sizeBytes)}
                    </span>
                  </div>
                </div>
              )}

              <button
                type="button"
                aria-label={`${pick(ITEM_DETAIL_COPY.removeAttachment)} ${att.filename}`}
                onClick={() => {
                  onRemove(att.uri);
                }}
                className="ello-press absolute -top-1.5 -right-1.5 flex size-4 cursor-pointer items-center justify-center rounded-full border border-border bg-popover text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <X aria-hidden className="size-2.5" />
              </button>
            </div>
          );
        })}

        {Array.from({ length: skeletonCount }).map((_, idx) => (
          <div
            key={`uploading-skeleton-${String(idx)}`}
            data-testid="pending-attachment-uploading-skeleton"
            aria-label={pick(ITEM_DETAIL_COPY.uploadingAttachment)}
            className="flex size-14 animate-pulse items-center justify-center rounded-[8px] border border-border bg-muted"
          >
            <Loader2
              aria-hidden
              className="size-4 animate-spin text-muted-foreground"
            />
          </div>
        ))}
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

function triggerBase64Download(
  filename: string,
  contentType: string,
  dataBase64: string,
) {
  const binary = window.atob(dataBase64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  const blob = new Blob([bytes], {
    type: contentType || 'application/octet-stream',
  });
  const url = URL.createObjectURL(blob);
  try {
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = filename;
    anchor.click();
  } finally {
    window.setTimeout(() => {
      URL.revokeObjectURL(url);
    }, 0);
  }
}

function CommentAttachmentChip({
  attachment,
}: {
  attachment: NormalizedWorkItemAttachmentRef;
}) {
  const { pick } = useI18n();
  const shell = useShell();
  const [zoomOpen, setZoomOpen] = useState(false);

  const attQuery = useQuery({
    queryKey: ['work-item-attachment-b64', attachment.uri],
    enabled: Boolean(shell),
    staleTime: 5 * 60_000,
    queryFn: async ({ signal }) => {
      if (!shell) return null;
      return shell.api.requestJson<WorkItemAttachmentPayload>(
        'GET',
        `${attachment.uri}?encoding=base64`,
        { signal },
      );
    },
  });

  const displayFilename = attQuery.data?.filename ?? attachment.filename;
  const contentType = (attQuery.data?.content_type ?? '')
    .split(';')[0]
    ?.trim()
    .toLowerCase();
  const dataBase64 = attQuery.data?.data_base64 ?? '';
  const isSafeImage = Boolean(
    dataBase64 && contentType && SAFE_RASTER_IMAGE_MIMES.has(contentType),
  );
  const looksLikeImage = isPreviewableImageAttachment({
    contentType: contentType ?? '',
    filename: displayFilename,
  });

  if (attQuery.isLoading && looksLikeImage) {
    return (
      <div
        data-testid={`comment-attachment-loading-${displayFilename}`}
        aria-label={displayFilename}
        className="flex size-14 animate-pulse items-center justify-center rounded-[8px] border border-border bg-muted"
      >
        <Loader2
          aria-hidden
          className="size-4 animate-spin text-muted-foreground"
        />
      </div>
    );
  }

  if (isSafeImage) {
    const dataUrl = `data:${contentType};base64,${dataBase64}`;
    return (
      <>
        <button
          type="button"
          data-testid={`comment-attachment-image-${displayFilename}`}
          aria-label={pick({
            zh: `预览图片: ${displayFilename}`,
            en: `Preview image: ${displayFilename}`,
          })}
          onClick={() => {
            setZoomOpen(true);
          }}
          className="ello-press relative block size-14 cursor-pointer overflow-hidden rounded-[8px] border border-border bg-background transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring"
        >
          <img
            src={dataUrl}
            alt={displayFilename}
            className="size-full object-cover"
          />
        </button>

        <ImageLightboxModal
          src={zoomOpen ? dataUrl : null}
          fileName={displayFilename}
          onClose={() => {
            setZoomOpen(false);
          }}
        />
      </>
    );
  }

  return (
    <button
      type="button"
      disabled={!dataBase64}
      data-testid={`comment-attachment-file-${displayFilename}`}
      aria-label={`${pick(ITEM_DETAIL_COPY.downloadAttachment)} ${displayFilename}`}
      onClick={() => {
        if (!dataBase64) return;
        triggerBase64Download(
          displayFilename,
          contentType || 'application/octet-stream',
          dataBase64,
        );
      }}
      className="inline-flex h-7 max-w-full items-center gap-1.5 rounded-[7px] border border-border bg-secondary px-2 text-[11.5px] text-foreground transition-colors hover:bg-accent disabled:cursor-default disabled:opacity-65"
    >
      <FileText
        aria-hidden
        className="size-3.5 shrink-0 text-muted-foreground"
      />
      <span className="max-w-[180px] truncate">{displayFilename}</span>
      <Download aria-hidden className="size-3 shrink-0 text-muted-foreground" />
    </button>
  );
}

export function CommentAttachmentsList({
  itemId,
  attachments,
}: {
  itemId?: string;
  attachments?: readonly string[];
}) {
  const shell = useShell();
  const allowedOrigin = shell?.api.baseUrl;
  const seen = new Set<string>();
  const resolved: NormalizedWorkItemAttachmentRef[] = [];
  for (const raw of attachments ?? []) {
    const entry = normalizeWorkItemAttachmentRef(raw, itemId, allowedOrigin);
    if (!entry || seen.has(entry.uri)) continue;
    seen.add(entry.uri);
    resolved.push(entry);
  }
  if (resolved.length === 0) return null;

  return (
    <div
      data-testid="comment-attachments-list"
      className="mt-2 flex flex-wrap items-center gap-2"
    >
      {resolved.map((attachment) => (
        <CommentAttachmentChip key={attachment.uri} attachment={attachment} />
      ))}
    </div>
  );
}
