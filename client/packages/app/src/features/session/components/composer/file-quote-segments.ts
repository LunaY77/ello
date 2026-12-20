import type { MessageSegment } from '@/lib/api';
import type { ComposerChip } from '@/store/composer-drafts';

/** 解析后的文件行号引用结构（对应后端 `MessageSegment` 的 `path` / `start_line` / `end_line` 契约）。 */
export interface ParsedFileLineRef {
  path: string;
  startLine?: number;
  endLine?: number;
}

/**
 * 匹配文件引用尾部的行号后缀：
 * - 单行：`README.md#L14`
 * - 多行（短格式与标准格式）：`README.md#L1-3`、`README.md#L1-L3`
 */
const TRAILING_LINE_REF_RE = /^(.*?)#L(\d+)(?:-L?(\d+))?$/;

/**
 * 将 `README.md#L1-3`、`README.md#L1-L3` 或 `README.md#L14` 拆解为结构化路径与起止行号。
 * 后端 `netguard.ParseElloURI` 禁止未拆解的 `#L1-3` 直接放进 `path`，必须显式传递 `start_line` / `end_line`。
 */
export function parseFileLineRef(rawRef: string): ParsedFileLineRef {
  const trimmed = rawRef.trim();
  const match = TRAILING_LINE_REF_RE.exec(trimmed);
  if (!match) {
    return { path: trimmed };
  }
  const basePath = (match[1] ?? '').trim();
  const rawStart = Number.parseInt(match[2] ?? '', 10);
  const rawEnd = match[3] ? Number.parseInt(match[3], 10) : rawStart;
  if (
    !basePath ||
    !Number.isFinite(rawStart) ||
    rawStart < 1 ||
    !Number.isFinite(rawEnd) ||
    rawEnd < 1
  ) {
    return { path: trimmed };
  }
  const startLine = Math.min(rawStart, rawEnd);
  const endLine = Math.max(rawStart, rawEnd);
  return { path: basePath, startLine, endLine };
}

/** 格式化为后端 `formatLineSuffix` 一致的规范文本引用（`@path#L14` 或 `@path#L1-L3`）。 */
export function formatCanonicalFileRef(parsed: ParsedFileLineRef): string {
  if (parsed.startLine === undefined) {
    return parsed.path;
  }
  const endLine = parsed.endLine ?? parsed.startLine;
  if (endLine === parsed.startLine) {
    return `${parsed.path}#L${parsed.startLine}`;
  }
  return `${parsed.path}#L${parsed.startLine}-L${endLine}`;
}

/** 将已解析的文件引用构造为 OpenAPI `MessageSegment`（`type: 'file'`）。 */
export function toApiFileSegment(
  parsed: ParsedFileLineRef,
): Extract<MessageSegment, { type: 'file' }> {
  if (parsed.startLine === undefined) {
    return { type: 'file', path: parsed.path };
  }
  return {
    type: 'file',
    path: parsed.path,
    start_line: parsed.startLine,
    end_line: parsed.endLine ?? parsed.startLine,
  };
}

/** 规范化任意 `MessageSegment[]`：把残留 `#L...` 在 `path` 中的文件片段统一拆解为结构化 `start_line` / `end_line`。 */
export function normalizeApiFileSegments(
  segments: readonly MessageSegment[],
): MessageSegment[] {
  return segments.map((seg): MessageSegment => {
    if (seg.type !== 'file' || seg.start_line != null) {
      return seg;
    }
    const parsed = parseFileLineRef(seg.path);
    if (parsed.startLine === undefined) {
      return seg;
    }
    return {
      ...seg,
      path: parsed.path,
      start_line: parsed.startLine,
      end_line: parsed.endLine ?? parsed.startLine,
    };
  });
}

function fileSegmentDedupKey(
  seg: Extract<MessageSegment, { type: 'file' }>,
): string {
  const start = seg.start_line ?? '';
  const end = seg.end_line ?? start;
  return `${seg.path}|${String(start)}|${String(end)}`;
}

function startsWithWhitespaceSegment(
  segments: readonly MessageSegment[],
): boolean {
  const first = segments[0];
  return first?.type === 'text' && /^\s/.test(first.text);
}

export interface ExternalChipSubmissionResult {
  /** 需要拼入纯文本前缀的引用（含规范 `@path#L1-L3` 与非文件类芯片标签）。 */
  chipTextRefs: string[];
  /** 已完成结构化拆解且在芯片与正文间补齐空白分隔段的最终 `MessageSegment[]`。 */
  apiSegments: MessageSegment[];
}

/**
 * 合并 Composer 外部引用芯片（尤其是代码面板「引用」生成的 `file:` 芯片）与编辑器主体 `MessageSegment[]`：
 * - 将 `file:README.md#L1-3` / `#L1-L3` / `#L14` 拆解为 `{ type: 'file', path, start_line, end_line }`；
 * - 多个前置文件芯片之间插入空格文本段；
 * - 前置文件芯片与后续编辑器正文之间插入 `\n\n` 文本段，防止后端 `strings.Join` 将 `@file` 与正文粘连。
 */
export function mergeExternalChipsIntoApiSegments(
  externalChips: readonly Exclude<ComposerChip, { type: 'bot' }>[],
  basePlainText: string,
  editorApiSegments: readonly MessageSegment[],
): ExternalChipSubmissionResult {
  const normalizedEditorSegments = normalizeApiFileSegments(editorApiSegments);
  const existingFileKeys = new Set<string>();
  for (const seg of normalizedEditorSegments) {
    if (seg.type === 'file') {
      existingFileKeys.add(fileSegmentDedupKey(seg));
    }
  }

  const chipTextRefs: string[] = [];
  const leadingFileSegments: Extract<MessageSegment, { type: 'file' }>[] = [];

  for (const chip of externalChips) {
    if (chip.type === 'file') {
      const rawRef = chip.id.startsWith('file:')
        ? chip.id.slice('file:'.length).trim()
        : chip.label.replace(/^@+/, '').trim();
      if (!rawRef) continue;
      const parsed = parseFileLineRef(rawRef);
      const canonicalRef = formatCanonicalFileRef(parsed);
      const tokenText = `@${canonicalRef}`;
      if (
        !basePlainText.includes(canonicalRef) &&
        !basePlainText.includes(rawRef) &&
        !chipTextRefs.includes(tokenText)
      ) {
        chipTextRefs.push(tokenText);
      }
      const apiFileSeg = toApiFileSegment(parsed);
      const dedupKey = fileSegmentDedupKey(apiFileSeg);
      if (!existingFileKeys.has(dedupKey)) {
        existingFileKeys.add(dedupKey);
        leadingFileSegments.push(apiFileSeg);
      }
    } else {
      const label = chip.label.trim();
      if (
        label &&
        !basePlainText.includes(label) &&
        !chipTextRefs.includes(label)
      ) {
        chipTextRefs.push(label);
      }
    }
  }

  if (leadingFileSegments.length === 0) {
    return {
      chipTextRefs,
      apiSegments: normalizedEditorSegments,
    };
  }

  const merged: MessageSegment[] = [];
  leadingFileSegments.forEach((seg, index) => {
    if (index > 0) {
      merged.push({ type: 'text', text: ' ' });
    }
    merged.push(seg);
  });

  if (normalizedEditorSegments.length > 0) {
    if (!startsWithWhitespaceSegment(normalizedEditorSegments)) {
      merged.push({ type: 'text', text: '\n\n' });
    }
    merged.push(...normalizedEditorSegments);
  }

  return {
    chipTextRefs,
    apiSegments: merged,
  };
}
