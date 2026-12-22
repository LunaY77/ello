import { pickText, type Locale } from '@/lib/i18n';
import type { Attachment } from '@/store/composer-drafts';

export const IMAGE_TYPES = [
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
] as const;
/** 单张图片上限（契约 §4.2）。 */
export const IMAGE_MAX_BYTES = 3.75 * 1024 * 1024;
/**
 * 一条消息的附件总量上限。请求体上限 25 MB（契约 §10.1），base64 会大三分之一，
 * 再给文字和 JSON 留余量。
 */
export const TOTAL_MAX_BYTES = 18 * 1024 * 1024;

const MB = (bytes: number) => `${(bytes / 1024 / 1024).toFixed(2)} MB`;

/** 校验一个要附上的文件；不符合时返回错误文案。图片以外的文件按普通文件附上。 */
export function checkAttachment(
  file: { type: string; size: number; name: string },
  existing: readonly Attachment[],
  locale: Locale = 'zh-CN',
): string | null {
  if (isImage(file.type) && file.size > IMAGE_MAX_BYTES) {
    return pickText(locale, {
      zh: `图片超过 ${MB(IMAGE_MAX_BYTES)}：${file.name}`,
      en: `Image exceeds ${MB(IMAGE_MAX_BYTES)}: ${file.name}`,
    });
  }
  const total = existing.reduce((sum, item) => sum + item.bytes, 0) + file.size;
  if (total > TOTAL_MAX_BYTES) {
    return pickText(locale, {
      zh: `附件加起来超过 ${MB(TOTAL_MAX_BYTES)}：${file.name}`,
      en: `Total attachments exceed ${MB(TOTAL_MAX_BYTES)}: ${file.name}`,
    });
  }
  return null;
}

export function isImage(type: string): boolean {
  return (IMAGE_TYPES as readonly string[]).includes(type);
}

/** 读成 data URL，发送时再取出 base64。 */
export function readAttachment(
  file: File,
  locale: Locale = 'zh-CN',
): Promise<Attachment> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    const readFailed = pickText(locale, {
      zh: '读取文件失败',
      en: 'Failed to read file',
    });
    reader.onload = () => {
      if (typeof reader.result !== 'string') {
        reject(new Error(readFailed));
        return;
      }
      resolve({
        id: crypto.randomUUID(),
        kind: isImage(file.type) ? 'image' : 'file',
        name:
          file.name ||
          (isImage(file.type)
            ? pickText(locale, { zh: '图片', en: 'Image' })
            : pickText(locale, { zh: '文件', en: 'File' })),
        mediaType: file.type || 'application/octet-stream',
        url: reader.result,
        bytes: file.size,
      });
    };
    reader.onerror = () => {
      reject(reader.error ?? new Error(readFailed));
    };
    reader.readAsDataURL(file);
  });
}
