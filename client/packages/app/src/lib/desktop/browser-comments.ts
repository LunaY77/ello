import type { Attachment, BrowserElementComment } from '@/store/ui';

/** 从 data URL 提取 base64 载荷与估算字节数，生成可供对话提交的图片附件。 */
export function buildImageAttachmentFromDataUrl(
  dataUrl: string,
  name: string,
  idPrefix: string,
): Attachment | null {
  if (!dataUrl.startsWith('data:image/')) return null;
  const commaIdx = dataUrl.indexOf(',');
  if (commaIdx < 0) return null;
  const header = dataUrl.slice(5, commaIdx);
  const mediaType = header.split(';')[0]?.trim() || 'image/png';
  const base64 = dataUrl.slice(commaIdx + 1);
  const padding = base64.endsWith('==') ? 2 : base64.endsWith('=') ? 1 : 0;
  const bytes = Math.max(0, Math.floor((base64.length * 3) / 4) - padding);
  return {
    id: `${idPrefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
    kind: 'image',
    name,
    mediaType,
    url: dataUrl,
    data: base64,
    bytes,
  };
}

/** 提取适合展示的页面域名。 */
export function formatCommentHost(rawUrl: string): string {
  try {
    return new URL(rawUrl).host || rawUrl;
  } catch {
    return rawUrl;
  }
}

/** 为单条浏览器元素批注构造局部裁剪图附件（若存在截图）。 */
export function buildBrowserCommentAttachment(
  comment: BrowserElementComment,
): Attachment | null {
  if (!comment.screenshotDataUrl) return null;
  const safeTag =
    comment.tagName.replace(/[^a-zA-Z0-9_-]/g, '').slice(0, 20) || 'element';
  const suffix = comment.id.slice(-6);
  return buildImageAttachmentFromDataUrl(
    comment.screenshotDataUrl,
    `comment-${safeTag}-${suffix}.png`,
    'bcmt-img',
  );
}

/** 提交对话时将全部网页元素批注结构化拼装到消息文本中，绝不污染草稿输入框。 */
export function composeSubmissionWithBrowserComments(
  plainText: string,
  attachments: readonly Attachment[],
  browserComments: readonly BrowserElementComment[],
): { text: string; attachments: readonly Attachment[] } {
  if (browserComments.length === 0) {
    return { text: plainText, attachments };
  }

  const sections = browserComments.map((item, idx) => {
    const lines = [
      `[Browser Comment ${idx + 1}]`,
      `Page: ${item.url}`,
      `Selector: \`${item.cssSelector || item.tagName}\``,
    ];
    if (item.textSnippet) {
      lines.push(`Element Text: "${item.textSnippet}"`);
    }
    lines.push(`Comment: ${item.comment}`);
    return lines.join('\n');
  });

  const commentAttachments: Attachment[] = [];
  for (const item of browserComments) {
    const att = buildBrowserCommentAttachment(item);
    if (att) commentAttachments.push(att);
  }

  const trimmedUser = plainText.trim();
  const combinedText = trimmedUser
    ? `${trimmedUser}\n\n${sections.join('\n\n')}`
    : sections.join('\n\n');

  return {
    text: combinedText,
    attachments: [...attachments, ...commentAttachments],
  };
}
