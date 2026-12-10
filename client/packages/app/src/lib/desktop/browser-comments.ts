import type {
  Attachment,
  BrowserElementComment,
} from '@/store/composer-drafts';

/** 从已发送消息反解析出的单条网页元素批注（用于只读分组 Popover 还原）。 */
export interface ParsedBrowserComment {
  id: string;
  url: string;
  pageTitle: string;
  faviconUrl?: string;
  cssSelector: string;
  textSnippet: string;
  comment: string;
  /** 对应消息 `images[]` 中的 0-based 局部裁剪图索引（若有）。 */
  imageIndex?: number;
}

/** `parseAntigravityBrowserComments` 的无损解析结果。 */
export interface ParsedAntigravityBrowserComments {
  comments: readonly ParsedBrowserComment[];
  cleanUserText: string;
  consumedImageIndices: readonly number[];
}

/** 按网站隔离分组后的批注结构（供 Composer 可编辑 Popover 与已发送气泡只读 Popover 共用）。 */
export interface BrowserCommentSiteGroup<
  T extends { url: string; pageTitle: string; faviconUrl?: string },
> {
  groupKey: string;
  url: string;
  title: string;
  host: string;
  faviconUrl?: string;
  items: readonly T[];
}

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

/** 按站点归一化 URL 作为分组键（相同 origin + pathname 归入同一网站分组，不同网站严格隔离）。 */
function siteGroupKey(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    const trimmedPath = parsed.pathname.replace(/\/+$/, '') || '/';
    return `${parsed.origin}${trimmedPath}`;
  } catch {
    return rawUrl.trim().replace(/\/+$/, '');
  }
}

function defaultFaviconForUrl(rawUrl: string): string | undefined {
  try {
    const parsed = new URL(rawUrl);
    if (
      parsed.protocol === 'https:' &&
      parsed.hostname !== 'localhost' &&
      parsed.hostname !== '127.0.0.1' &&
      parsed.hostname !== '::1'
    ) {
      return `${parsed.origin}/favicon.ico`;
    }
  } catch {
    // 忽略无效 URL
  }
  return undefined;
}

/** 将多条网页批注按网站 URL 分组隔离（保留首次出现顺序），返回分组标题、favicon 与组内条目。 */
export function groupBrowserCommentsBySite<
  T extends { url: string; pageTitle: string; faviconUrl?: string },
>(comments: readonly T[]): BrowserCommentSiteGroup<T>[] {
  const order: string[] = [];
  const buckets = new Map<
    string,
    {
      url: string;
      title: string;
      host: string;
      faviconUrl?: string;
      items: T[];
    }
  >();

  for (const item of comments) {
    const key = siteGroupKey(item.url);
    let bucket = buckets.get(key);
    if (!bucket) {
      const host = formatCommentHost(item.url);
      bucket = {
        url: item.url,
        title: item.pageTitle.trim() || host,
        host,
        faviconUrl: item.faviconUrl || defaultFaviconForUrl(item.url),
        items: [],
      };
      buckets.set(key, bucket);
      order.push(key);
    } else {
      if (!bucket.faviconUrl && item.faviconUrl) {
        bucket.faviconUrl = item.faviconUrl;
      }
      if (bucket.title === bucket.host && item.pageTitle.trim()) {
        bucket.title = item.pageTitle.trim();
      }
    }
    bucket.items.push(item);
  }

  const result: BrowserCommentSiteGroup<T>[] = [];
  for (const key of order) {
    const b = buckets.get(key);
    if (!b) continue;
    result.push({
      groupKey: key,
      url: b.url,
      title: b.title,
      host: b.host,
      faviconUrl: b.faviconUrl,
      items: b.items,
    });
  }
  return result;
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

function escapeQuoted(value: string): string {
  return value
    .replace(/\\/g, '\\\\')
    .replace(/"/g, '\\"')
    .replace(/\r\n/g, '\\n')
    .replace(/\n/g, '\\n')
    .replace(/\r/g, '\\n');
}

function unescapeQuoted(value: string): string {
  let out = '';
  for (let i = 0; i < value.length; i += 1) {
    const ch = value[i] ?? '';
    if (ch === '\\' && i + 1 < value.length) {
      const next = value[i + 1] ?? '';
      if (next === 'n') {
        out += '\n';
        i += 1;
        continue;
      }
      if (next === '"' || next === '\\') {
        out += next;
        i += 1;
        continue;
      }
    }
    out += ch;
  }
  return out;
}

/**
 * 1:1 对齐 Antigravity 真实发送格式：
 * - 将全部批注局部裁剪图排在返回 `attachments` 最前面（`0..K-1`），用户手动附带的图片/整页截图紧随其后（`K..K+M-1`），
 *   确保 `>Image: <imageIndex>` 与真实图片数组索引严格 1:1 对应；
 * - 按网站 URL 分组序列化 `Comments on artifact URI: <url> (page title: "<pageTitle>")`；
 * - 绝不污染草稿输入框。
 */
export function composeSubmissionWithBrowserComments(
  plainText: string,
  attachments: readonly Attachment[],
  browserComments: readonly BrowserElementComment[],
): { text: string; attachments: readonly Attachment[] } {
  if (browserComments.length === 0) {
    return { text: plainText, attachments };
  }

  const groups = groupBrowserCommentsBySite(browserComments);
  const commentAttachments: Attachment[] = [];
  const groupBlocks: string[] = [];

  for (const group of groups) {
    const header = `Comments on artifact URI: ${group.url} (page title: "${escapeQuoted(group.title)}")`;
    const entryBlocks: string[] = [];

    for (const item of group.items) {
      const selector = (item.cssSelector || item.tagName || 'element')
        .replace(/[\r\n]+/g, ' ')
        .trim();
      const excerpt = item.textSnippet.replace(/\s+/g, ' ').trim();
      const elementLine = excerpt
        ? `>[Element: ${selector}] ${excerpt}`
        : `>[Element: ${selector}]`;

      const selectionLines = ['Selection:', elementLine];
      const att = buildBrowserCommentAttachment(item);
      if (att) {
        const imageIndex = commentAttachments.length;
        commentAttachments.push(att);
        selectionLines.push(`>Image: ${imageIndex}`);
      }

      const commentLine = `Comment: "${escapeQuoted(item.comment.trim())}"`;
      entryBlocks.push(`${selectionLines.join('\n')}\n\n${commentLine}`);
    }

    groupBlocks.push(`${header}\n\n${entryBlocks.join('\n\n')}`);
  }

  const formattedComments = groupBlocks.join('\n\n');
  const trimmedUser = plainText.trim();
  const combinedText = trimmedUser
    ? `${formattedComments}\n\n${trimmedUser}`
    : formattedComments;

  return {
    text: combinedText,
    attachments: [...commentAttachments, ...attachments],
  };
}

const ARTIFACT_HEADER_RE =
  /^Comments on artifact URI:\s+(\S+)(?:\s+\(page title:\s+"((?:\\.|[^"\\])*)"\))?$/;
const IMAGE_LINE_RE = /^>Image:\s+(\d+)$/;
const COMMENT_LINE_RE = /^Comment:\s+"((?:\\.|[^"\\])*)"$/;

/**
 * 解析 `>[Element: <cssSelector>] <optional textSnippet>`，支持选择器内部嵌套 `[attr="..."]` 方括号。
 */
function parseElementSelectionLine(
  line: string,
): { cssSelector: string; textSnippet: string } | null {
  const prefix = '>[Element: ';
  if (!line.startsWith(prefix)) return null;
  let depth = 1;
  let quote: '"' | "'" | null = null;
  let closeIdx = -1;
  for (let idx = prefix.length; idx < line.length; idx += 1) {
    const ch = line[idx];
    if (quote) {
      if (ch === '\\') {
        idx += 1;
        continue;
      }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === '[') {
      depth += 1;
    } else if (ch === ']') {
      depth -= 1;
      if (depth === 0) {
        closeIdx = idx;
        break;
      }
    }
  }
  if (closeIdx < 0) return null;
  const cssSelector = line.slice(prefix.length, closeIdx).trim();
  if (!cssSelector) return null;
  const textSnippet = line.slice(closeIdx + 1).trim();
  return { cssSelector, textSnippet };
}

/**
 * 确定性无损反解析 Antigravity 网页批注协议块：
 * 同时覆盖刚发送的乐观消息与刷新后的历史消息，提取 `{ comments, cleanUserText, consumedImageIndices }`，
 * 让已发送 `UserMessage` 气泡只渲染人类可读的 `💬 N 条网页批注` + 干净正文，绝不裸露原始协议文本。
 */
export function parseAntigravityBrowserComments(
  rawText: string,
): ParsedAntigravityBrowserComments {
  if (!rawText.includes('Comments on artifact URI:')) {
    return {
      comments: [],
      cleanUserText: rawText,
      consumedImageIndices: [],
    };
  }

  const lines = rawText.replace(/\r\n/g, '\n').split('\n');
  const comments: ParsedBrowserComment[] = [];
  const consumedIndices = new Set<number>();
  const keptLines: string[] = [];

  let i = 0;
  let parsedSeq = 0;

  while (i < lines.length) {
    const line = lines[i] ?? '';
    const headerMatch = ARTIFACT_HEADER_RE.exec(line.trim());
    if (!headerMatch) {
      keptLines.push(line);
      i += 1;
      continue;
    }

    const url = headerMatch[1] ?? '';
    const pageTitle = headerMatch[2]
      ? unescapeQuoted(headerMatch[2])
      : formatCommentHost(url);
    const faviconUrl = defaultFaviconForUrl(url);

    let cursor = i + 1;
    let matchedInGroup = 0;

    while (cursor < lines.length) {
      // 跳过块间空行
      let scan = cursor;
      while (scan < lines.length && (lines[scan] ?? '').trim() === '') {
        scan += 1;
      }
      if (scan >= lines.length) {
        cursor = scan;
        break;
      }
      if ((lines[scan] ?? '').trim() !== 'Selection:') {
        break;
      }

      const elementLine = (lines[scan + 1] ?? '').trim();
      const elMatch = parseElementSelectionLine(elementLine);
      if (!elMatch) {
        break;
      }
      const { cssSelector, textSnippet } = elMatch;

      let nextScan = scan + 2;
      let imageIndex: number | undefined;
      const imgMatch = IMAGE_LINE_RE.exec((lines[nextScan] ?? '').trim());
      if (imgMatch) {
        const parsedIdx = Number(imgMatch[1]);
        if (Number.isInteger(parsedIdx) && parsedIdx >= 0) {
          imageIndex = parsedIdx;
        }
        nextScan += 1;
      }

      while (nextScan < lines.length && (lines[nextScan] ?? '').trim() === '') {
        nextScan += 1;
      }

      const commentMatch = COMMENT_LINE_RE.exec((lines[nextScan] ?? '').trim());
      if (!commentMatch) {
        break;
      }

      const commentText = unescapeQuoted(commentMatch[1] ?? '');
      parsedSeq += 1;
      matchedInGroup += 1;
      if (imageIndex !== undefined) {
        consumedIndices.add(imageIndex);
      }
      comments.push({
        id: `parsed-bcmt-${parsedSeq}`,
        url,
        pageTitle,
        faviconUrl,
        cssSelector,
        textSnippet,
        comment: commentText,
        imageIndex,
      });

      cursor = nextScan + 1;
    }

    if (matchedInGroup > 0) {
      i = cursor;
      // 跳过协议块与后续用户正文之间的分隔空行
      while (i < lines.length && (lines[i] ?? '').trim() === '') {
        i += 1;
      }
    } else {
      keptLines.push(line);
      i += 1;
    }
  }

  // 清理因剥离协议块而残留在头尾的多余空行
  const cleanUserText = keptLines.join('\n').trim();
  const consumedImageIndices = [...consumedIndices].sort((a, b) => a - b);

  return {
    comments,
    cleanUserText,
    consumedImageIndices,
  };
}
