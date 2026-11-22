import type { MessageBody } from '@/lib/api';
import type { Attachment } from '@/store/ui';

/** data URL 的 base64 部分。 */
function base64(url: string): string {
  const comma = url.indexOf(',');
  return comma >= 0 ? url.slice(comma + 1) : url;
}

/** 待发消息 -> 请求体：图片作为图片内容，其余附件作为文件。 */
export function messageBody(
  clientId: string,
  text: string,
  attachments: readonly Attachment[],
): MessageBody {
  const images = attachments
    .filter((item) => item.kind === 'image')
    .map((item) => ({ media_type: item.mediaType, data: base64(item.url) }));
  const files = attachments
    .filter((item) => item.kind === 'file')
    .map((item) => ({ name: item.name, data: base64(item.url) }));
  return {
    client_id: clientId,
    text,
    ...(images.length ? { images } : {}),
    ...(files.length ? { files } : {}),
  };
}
