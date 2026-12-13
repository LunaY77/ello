import type { ToolCall } from '../../model/tool-view';

export type DeliverableCategory =
  'html' | 'markdown' | 'image' | 'data' | 'code';

export interface DeliverableItem {
  path: string;
  label?: string;
  category: DeliverableCategory;
  /** 若已被 `::ello-visual` 内嵌渲染，则点击时直接聚焦对话内嵌视觉卡，避免走 `file://`。 */
  embeddedVisual?: boolean;
  /** 产物采集来源（`tool` / `scratch` / `text`）。 */
  source?: 'tool' | 'scratch' | 'text';
}

const CHAT_SCRATCH_PATH_RE = /(?:^|\/)chat-scratch\/[0-9a-f]{16,64}(?:\/|$)/i;

/** 判断路径是否属于 `$ELLO_CHAT_SCRATCH_DIR` 会话隔离临时视觉目录。 */
export function isChatScratchPath(rawPath: string): boolean {
  return CHAT_SCRATCH_PATH_RE.test(rawPath.replaceAll('\\', '/'));
}

const NOISE_SEGMENTS = new Set([
  'node_modules',
  '.git',
  '__pycache__',
  '.venv',
  'venv',
  '.pytest_cache',
  '.mypy_cache',
  '.ruff_cache',
]);

const NOISE_FILE_RE =
  /(?:\.lock|\.pyc|\.pyo|\.map|\.snap|\.tsbuildinfo|\.DS_Store)$/i;

const WRITE_TOOL_NAMES = new Set([
  'write',
  'write_file',
  'create_file',
  'edit',
  'edit_file',
  'replace_file_content',
  'multi_replace_file_content',
  'apply_patch',
]);

const TEXT_PATH_RE =
  /(?:file:\/\/[^\s)`'"]+|(?:[\w.-]+\/)+[\w.-]+\.(?:html?|mdx?|png|jpe?g|webp|gif|svg|pdf|csv|json|tsx?|jsx?|py|rs|go|css|sh))/gi;

/** 判断路径是否属于中间构建/缓存/锁文件等噪音产物。 */
export function isNoisyDeliverablePath(rawPath: string): boolean {
  const normalized = rawPath.replaceAll('\\', '/').trim();
  if (!normalized) return true;
  const segments = normalized.split('/').filter(Boolean);
  if (segments.some((seg) => NOISE_SEGMENTS.has(seg))) return true;
  if (NOISE_FILE_RE.test(normalized)) return true;
  if (segments.at(-1)?.startsWith('.')) return true;
  return false;
}

export function classifyDeliverable(filePath: string): DeliverableCategory {
  const lower = filePath.toLowerCase();
  if (/\.(html|htm)$/.test(lower)) return 'html';
  if (/\.(md|mdx)$/.test(lower)) return 'markdown';
  if (/\.(png|jpe?g|webp|gif|svg)$/.test(lower)) return 'image';
  if (/\.(pdf|csv|json|yaml|yml)$/.test(lower)) return 'data';
  return 'code';
}

const PRIORITY_BY_CATEGORY: Record<DeliverableCategory, number> = {
  html: 0,
  markdown: 1,
  image: 2,
  data: 3,
  code: 4,
};

/**
 * 将 `file://` URL 解码为本地文件系统路径：
 * - Windows 盘符 URL（如 `file:///C:/...` 或 `file://localhost/C:/...`）剥离多余前导 `/`；
 * - Windows UNC URL（如 `file://server/share/...`）保留 `//server/share/...`；
 * - POSIX URL（如 `file:///Users/...`）保留前导 `/`。
 */
function decodeFileUrlToPath(rawUrl: string): string {
  const stripWinLeadingSlash = (value: string): string => {
    const slashed = value.replaceAll('\\', '/');
    return /^\/[a-zA-Z]:(?:\/|$)/.test(slashed) ? slashed.slice(1) : slashed;
  };

  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol === 'file:') {
      let pathname = parsed.pathname;
      try {
        pathname = decodeURIComponent(pathname);
      } catch {
        // 保留原始 pathname，避免未转义 `%` 触发整体解析失败
      }
      if (parsed.hostname && parsed.hostname.toLowerCase() !== 'localhost') {
        return `//${parsed.hostname}${pathname}`;
      }
      return stripWinLeadingSlash(pathname);
    }
  } catch {
    // 回退到前缀剥离路径
  }

  let fallback = rawUrl.replace(/^file:\/\//i, '');
  if (/^localhost\//i.test(fallback)) {
    fallback = fallback.slice('localhost'.length);
  }
  try {
    fallback = decodeURIComponent(fallback);
  } catch {
    // 忽略非法百分号转义序列，按原样回退
  }
  return stripWinLeadingSlash(fallback);
}

function normalizeDeliverablePath(raw: string): string {
  let clean = raw.trim().replace(/^["'`]+|["'`.,;:)]+$/g, '');
  if (/^file:\/\//i.test(clean)) {
    clean = decodeFileUrlToPath(clean);
  }
  return clean.replaceAll('\\', '/').replace(/^\.\//, '').replace(/\/+$/, '');
}

function extractPathFromToolArgs(rawArgs: string): string | null {
  if (!rawArgs) return null;
  try {
    const parsed: unknown = JSON.parse(rawArgs);
    if (!parsed || typeof parsed !== 'object') return null;
    const rec = parsed as Record<string, unknown>;
    const candidate =
      rec.path ?? rec.file_path ?? rec.filePath ?? rec.Path ?? rec.TargetFile;
    return typeof candidate === 'string' && candidate.trim()
      ? candidate.trim()
      : null;
  } catch {
    return null;
  }
}

export interface ExtractDeliverablesInput {
  /** 后端 `message.metadata.deliverables`（优先信源）。 */
  metadataDeliverables?: readonly (string | { path: string; label?: string })[];
  /** 本轮已完成的工具调用列表（端侧兜底提取 `write`/`edit`）。 */
  toolCalls?: readonly ToolCall[];
  /** Assistant 回复正文（端侧兜底提取 `file://` 与相对路径）。 */
  text?: string;
  /** 已被 `::ello-visual` 内嵌渲染的文件名集合。 */
  embeddedVisualFiles?: ReadonlySet<string>;
}

/**
 * 采集、去噪、去重并按 `.html > .md > 图片 > .pdf/.csv/.json > 源码` 优先级排序本条消息的产物胶囊列表。
 */
export function extractDeliverables(
  input: ExtractDeliverablesInput,
): DeliverableItem[] {
  const byPath = new Map<string, DeliverableItem>();

  const register = (rawPath: string, label?: string) => {
    const normalized = normalizeDeliverablePath(rawPath);
    if (!normalized || isNoisyDeliverablePath(normalized)) return;
    if (byPath.has(normalized)) return;
    const baseName = normalized.split('/').pop() || normalized;
    const embedded = Boolean(
      input.embeddedVisualFiles?.has(baseName) ||
      input.embeddedVisualFiles?.has(normalized),
    );
    byPath.set(normalized, {
      path: normalized,
      label: label?.trim() || undefined,
      category: classifyDeliverable(normalized),
      embeddedVisual: embedded || undefined,
    });
  };

  // 1. 优先消费后端 metadata.deliverables
  if (input.metadataDeliverables) {
    for (const entry of input.metadataDeliverables) {
      if (typeof entry === 'string') {
        register(entry);
      } else if (typeof entry.path === 'string') {
        register(entry.path, entry.label);
      }
    }
  }

  // 2. 端侧兜底：已完成 write / edit 工具调用
  if (input.toolCalls) {
    for (const call of input.toolCalls) {
      if (call.outcome !== null && call.outcome !== 'success') continue;
      if (!WRITE_TOOL_NAMES.has(call.name.toLowerCase())) continue;
      const target = extractPathFromToolArgs(call.arguments);
      if (target) register(target);
    }
  }

  // 3. 端侧兜底：正文中的路径引用
  if (input.text) {
    // 剔除围栏代码块，避免误抓示例代码中的虚构路径
    const stripped = input.text.replace(/```[\s\S]*?```/g, '');
    const matches = stripped.match(TEXT_PATH_RE);
    if (matches) {
      for (const m of matches) {
        register(m);
      }
    }
  }

  return Array.from(byPath.values()).sort((a, b) => {
    const prioDiff =
      PRIORITY_BY_CATEGORY[a.category] - PRIORITY_BY_CATEGORY[b.category];
    if (prioDiff !== 0) return prioDiff;
    return a.path.localeCompare(b.path);
  });
}
