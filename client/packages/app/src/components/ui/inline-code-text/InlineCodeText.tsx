import { Fragment } from 'react';

import { cn } from '@/utils/cn';

export interface InlineCodeSegment {
  readonly kind: 'text' | 'code';
  readonly value: string;
}

/**
 * 线性 O(N) 解析行内反引号 `` `...` `` 片段：
 * - 零正则回溯、零 `dangerouslySetInnerHTML`；
 * - 仅配对非空且不含换行的单反引号区段，未闭合反引号安全保留原文。
 */
export function splitInlineCodeSegments(text: string): InlineCodeSegment[] {
  if (!text || !text.includes('`')) {
    return text ? [{ kind: 'text', value: text }] : [];
  }

  const segments: InlineCodeSegment[] = [];
  let cursor = 0;
  let plainStart = 0;

  while (cursor < text.length) {
    if (text[cursor] !== '`') {
      cursor += 1;
      continue;
    }

    const closeIdx = text.indexOf('`', cursor + 1);
    if (closeIdx === -1) {
      break;
    }

    const inner = text.slice(cursor + 1, closeIdx);
    if (inner.length === 0 || inner.includes('\n')) {
      cursor += 1;
      continue;
    }

    if (cursor > plainStart) {
      segments.push({ kind: 'text', value: text.slice(plainStart, cursor) });
    }
    segments.push({ kind: 'code', value: inner });
    cursor = closeIdx + 1;
    plainStart = cursor;
  }

  if (plainStart < text.length) {
    segments.push({ kind: 'text', value: text.slice(plainStart) });
  }
  return segments;
}

const CODE_SIZE_CLASSES = {
  base: 'text-base',
  sm: 'text-sm',
  xs: 'text-xs',
} as const;

export interface InlineCodeTextProps {
  readonly text: string;
  /** 行内代码严格复用整像素字号档位（`base`=14px / `sm`=13px / `xs`=12px）。 */
  readonly codeSize?: keyof typeof CODE_SIZE_CLASSES;
  readonly codeClassName?: string;
}

/**
 * 将标题与同源卡片文案中的行内反引号 `` `code` `` 渲染为整词换行的 `<code>` 节点：
 * 强制 `word-break: normal; overflow-wrap: break-word`，杜绝裸露反引号或劈断英文标识符。
 */
export function InlineCodeText({
  text,
  codeSize = 'sm',
  codeClassName,
}: InlineCodeTextProps) {
  const segments = splitInlineCodeSegments(text);
  return (
    <>
      {segments.map((seg, index) =>
        seg.kind === 'code' ? (
          <code
            key={index}
            className={cn(
              'mx-[1px] rounded-[var(--radius-sm)] border border-border bg-paper-inset px-1.5 py-[0.5px] font-mono font-medium [overflow-wrap:break-word] [word-break:normal] text-foreground',
              CODE_SIZE_CLASSES[codeSize],
              codeClassName,
            )}
          >
            {seg.value}
          </code>
        ) : (
          <Fragment key={index}>{seg.value}</Fragment>
        ),
      )}
    </>
  );
}
