import type {
  DeliveryMode,
  MessageIngressRequest,
  MessageSegment,
} from '@/lib/api';
import type { Attachment } from '@/store/composer-drafts';

function base64FromDataUrl(url: string): string {
  const comma = url.indexOf(',');
  return comma >= 0 ? url.slice(comma + 1) : url;
}

async function readAttachmentBase64(item: Attachment): Promise<string> {
  if (item.data !== undefined) return item.data;
  if (item.url.startsWith('blob:')) {
    const response = await fetch(item.url);
    const buffer = await response.arrayBuffer();
    const bytes = new Uint8Array(buffer);
    let binary = '';
    for (let i = 0; i < bytes.length; i += 1) {
      binary += String.fromCharCode(bytes[i] as number);
    }
    return btoa(binary);
  }
  return base64FromDataUrl(item.url);
}

export interface OutgoingMessageOptions {
  deliveryMode?: DeliveryMode;
  replyToNodeId?: string | null;
  segments?: MessageSegment[] | null;
  codeCommentIds?: string[];
}

/** 待发消息 -> `MessageIngressRequest` 请求体（支持多模态 `parts`、保序 `segments`、单次队列模式与 Reply 引用锚点）。 */
export async function messageBody(
  text: string,
  attachments: readonly Attachment[],
  options: OutgoingMessageOptions = {},
): Promise<MessageIngressRequest> {
  const parts: Record<string, unknown>[] = [];
  if (text.length > 0) {
    parts.push({ type: 'input_text', text });
  }
  for (const item of attachments) {
    if (item.kind === 'image') {
      const data = await readAttachmentBase64(item);
      parts.push({
        type: 'input_image',
        image_url: `data:${item.mediaType};base64,${data}`,
        filename: item.name,
      });
    } else {
      const data = await readAttachmentBase64(item);
      parts.push({
        type: 'input_file',
        filename: item.name,
        media_type: item.mediaType,
        data,
      });
    }
  }
  if (options.codeCommentIds && options.codeCommentIds.length > 0) {
    parts.push({
      type: 'code_comment_batch',
      comment_ids: options.codeCommentIds,
    });
  }

  return {
    delivery_mode: options.deliveryMode ?? 'auto',
    reply_to_node_id: options.replyToNodeId ?? null,
    parts: parts.length > 0 ? parts : [{ type: 'input_text', text }],
    ...(options.segments && options.segments.length > 0
      ? { segments: options.segments }
      : {}),
  };
}
