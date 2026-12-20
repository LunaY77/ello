import { useQuery } from '@tanstack/react-query';
import { Download, FileText, Paperclip, X } from 'lucide-react';
import { useState } from 'react';
import { createPortal } from 'react-dom';

import { ITEM_DETAIL_COPY } from './item-detail-copy';
import {
  parseWorkItemAttachmentUri,
  type PendingAttachmentItem,
  type WorkItemAttachmentPayload,
} from './item-detail-helpers';

import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';

const SAFE_RASTER_IMAGE_MIMES = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
  'image/avif',
]);

export function PendingAttachmentStrip({
  attachments,
  uploading,
  onRemove,
}: {
  attachments: readonly PendingAttachmentItem[];
  uploading: boolean;
  onRemove: (uri: string) => void;
}) {
  const { pick } = useI18n();
  if (attachments.length === 0 && !uploading) return null;

  return (
    <div
      data-testid="pending-attachments-strip"
      className="flex flex-wrap items-center gap-1.5 px-1 pt-0.5"
    >
      {attachments.map((att) => (
        <span
          key={att.uri}
          data-testid={`pending-attachment-${att.filename}`}
          className="inline-flex h-6 max-w-full items-center gap-1 rounded-[6px] border border-border bg-secondary pr-1 pl-2 text-[11px] text-foreground"
        >
          <Paperclip
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
          <span className="max-w-[160px] truncate">{att.filename}</span>
          <button
            type="button"
            aria-label={`${pick(ITEM_DETAIL_COPY.removeAttachment)} ${att.filename}`}
            onClick={() => {
              onRemove(att.uri);
            }}
            className="inline-flex size-4 shrink-0 items-center justify-center rounded hover:bg-accent"
          >
            <X aria-hidden className="size-2.5" />
          </button>
        </span>
      ))}
      {uploading ? (
        <span className="text-[11px] text-muted-foreground">
          {pick(ITEM_DETAIL_COPY.uploadingAttachment)}
        </span>
      ) : null}
    </div>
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

function CommentAttachmentChip({ uri }: { uri: string }) {
  const { pick } = useI18n();
  const shell = useShell();
  const [zoomOpen, setZoomOpen] = useState(false);
  const parsed = parseWorkItemAttachmentUri(uri);

  const attQuery = useQuery({
    queryKey: ['work-item-attachment-b64', uri],
    enabled: Boolean(shell && parsed),
    staleTime: 5 * 60_000,
    queryFn: async ({ signal }) => {
      if (!shell || !parsed) return null;
      return shell.api.requestJson<WorkItemAttachmentPayload>(
        'GET',
        `/v1/items/${encodeURIComponent(parsed.itemId)}/attachments/${encodeURIComponent(parsed.filename)}?encoding=base64`,
        { signal },
      );
    },
  });

  const displayFilename =
    attQuery.data?.filename ?? parsed?.filename ?? uri.split('/').pop() ?? uri;
  const contentType = (attQuery.data?.content_type ?? '')
    .split(';')[0]
    ?.trim()
    .toLowerCase();
  const dataBase64 = attQuery.data?.data_base64 ?? '';
  const isSafeImage = Boolean(
    dataBase64 && contentType && SAFE_RASTER_IMAGE_MIMES.has(contentType),
  );

  if (isSafeImage) {
    const dataUrl = `data:${contentType};base64,${dataBase64}`;
    return (
      <>
        <button
          type="button"
          data-testid={`comment-attachment-image-${displayFilename}`}
          onClick={() => {
            setZoomOpen(true);
          }}
          className="overflow-hidden rounded-[8px] border border-border bg-secondary transition-opacity hover:opacity-90 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
        >
          <img
            src={dataUrl}
            alt={displayFilename}
            className="max-h-[132px] max-w-[200px] object-cover"
          />
        </button>

        {zoomOpen && typeof document !== 'undefined'
          ? createPortal(
              <div
                role="dialog"
                aria-modal="true"
                aria-label={displayFilename}
                data-testid="attachment-lightbox"
                onClick={() => {
                  setZoomOpen(false);
                }}
                onKeyDown={(event) => {
                  if (event.key === 'Escape') {
                    event.preventDefault();
                    event.stopPropagation();
                    setZoomOpen(false);
                  }
                }}
                tabIndex={-1}
                className="fixed inset-0 z-50 flex items-center justify-center bg-background/85 p-6 backdrop-blur-xs"
              >
                <div
                  onClick={(event) => {
                    event.stopPropagation();
                  }}
                  className="relative max-h-full max-w-full rounded-[12px] border border-border bg-popover p-2 shadow-popover"
                >
                  <button
                    type="button"
                    aria-label={pick(ITEM_DETAIL_COPY.closePreview)}
                    onClick={() => {
                      setZoomOpen(false);
                    }}
                    className="absolute top-3 right-3 inline-flex size-7 items-center justify-center rounded-full border border-border bg-card text-foreground hover:bg-accent"
                  >
                    <X aria-hidden className="size-3.5" />
                  </button>
                  <img
                    src={dataUrl}
                    alt={displayFilename}
                    className="max-h-[80vh] max-w-[85vw] rounded-[8px] object-contain"
                  />
                </div>
              </div>,
              document.body,
            )
          : null}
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
  attachments,
}: {
  attachments?: readonly string[];
}) {
  const validUris = (attachments ?? []).filter(
    (u) => typeof u === 'string' && u.trim().startsWith('/v1/items/'),
  );
  if (validUris.length === 0) return null;

  return (
    <div
      data-testid="comment-attachments-list"
      className="mt-2 flex flex-wrap items-center gap-1.5"
    >
      {validUris.map((uri) => (
        <CommentAttachmentChip key={uri} uri={uri} />
      ))}
    </div>
  );
}
