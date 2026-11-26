import type { MessageBody } from '@/lib/api';
import type { Attachment } from '@/store/types';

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

/** 待发消息 -> 请求体：图片作为图片内容，其余附件作为文件。 */
export async function messageBody(
  clientId: string,
  text: string,
  attachments: readonly Attachment[],
): Promise<MessageBody> {
  const images = await Promise.all(
    attachments
      .filter((item) => item.kind === 'image')
      .map(async (item) => ({
        media_type: item.mediaType,
        data: await readAttachmentBase64(item),
      })),
  );
  const files = await Promise.all(
    attachments
      .filter((item) => item.kind === 'file')
      .map(async (item) => ({
        name: item.name,
        data: await readAttachmentBase64(item),
      })),
  );
  return {
    client_id: clientId,
    text,
    ...(images.length ? { images } : {}),
    ...(files.length ? { files } : {}),
  };
}
