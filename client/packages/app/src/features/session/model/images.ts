import type { UserInput } from '@ello/client';

import type { Attachment } from '@/store/ui';

export const IMAGE_TYPES = [
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
] as const;
export const IMAGE_MAX_BYTES = 3.75 * 1024 * 1024;

/** 校验一张图片：类型与大小（3.75 MB 以内）；不符合时返回错误文案。 */
export function checkImage(file: {
  type: string;
  size: number;
  name: string;
}): string | null {
  if (!(IMAGE_TYPES as readonly string[]).includes(file.type))
    return `不支持的图片类型：${file.name}（只接受 PNG、JPEG、GIF、WebP）`;
  if (file.size > IMAGE_MAX_BYTES) return `图片超过 3.75 MB：${file.name}`;
  return null;
}

export function readImage(file: File): Promise<Attachment> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () =>
      resolve({
        id: crypto.randomUUID(),
        name: file.name || '图片',
        url: String(reader.result),
        bytes: file.size,
      });
    reader.onerror = () => reject(reader.error ?? new Error('读取图片失败'));
    reader.readAsDataURL(file);
  });
}

export function inputImages(content: UserInput): string[] {
  if (typeof content === 'string') return [];
  return content.flatMap((part) =>
    part.type === 'image_url'
      ? [
          typeof part.image_url === 'string'
            ? part.image_url
            : part.image_url.url,
        ]
      : [],
  );
}
