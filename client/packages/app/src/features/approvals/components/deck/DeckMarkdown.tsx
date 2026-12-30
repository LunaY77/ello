import { Fragment, useMemo } from 'react';

import {
  parseDeckMarkdown,
  type DeckMarkdownBlock,
  type DeckMarkdownHeadingLevel,
  type DeckMarkdownInlineNode,
  type DeckMarkdownTableAlignment,
} from './deck-markdown';

import { cn } from '@/utils/cn';

export interface DeckMarkdownProps {
  /** 待安全渲染的助手 Markdown 原文（纯 React AST，严禁 `dangerouslySetInnerHTML`）。 */
  content: string;
  /** 所在气泡底板表面：未锚定消息在 `paper-inset` 上，已锚定消息在 `paper` 上，确保代码块/表格/行内代码零融边。 */
  surface?: 'inset' | 'paper';
  /** 紧凑正文模式（用于左栏动态正文卡，收紧段落与列表间距）。 */
  compact?: boolean;
  /** 嵌入可点击卡片内部时关闭代码块与表格容器的 `tabIndex={0}`，避免嵌套可交互元素无障碍冲突。 */
  nonInteractive?: boolean;
  className?: string;
}

function getHeadingClass(level: DeckMarkdownHeadingLevel): string {
  switch (level) {
    case 1:
      return 'text-base leading-[1.38] font-semibold tracking-[-0.01em] text-foreground';
    case 2:
      return 'text-sm leading-[1.4] font-semibold tracking-[-0.01em] text-foreground';
    case 3:
      return 'text-sm leading-[1.42] font-semibold text-foreground';
    case 4:
    case 5:
    case 6:
      return 'text-xs leading-[1.45] font-semibold text-foreground';
  }
}

function getAlignmentClass(
  alignment: DeckMarkdownTableAlignment | undefined,
): string {
  if (alignment === 'center') return 'text-center';
  if (alignment === 'right') return 'text-right';
  return 'text-left';
}

function renderInlineNodes(
  nodes: readonly DeckMarkdownInlineNode[],
  surface: 'inset' | 'paper',
) {
  const inlineCodeBg = surface === 'paper' ? 'bg-paper-inset' : 'bg-paper';
  return nodes.map((node, idx) => {
    switch (node.type) {
      case 'strong':
        return (
          <strong key={idx} className="font-semibold text-foreground">
            {renderInlineNodes(node.children, surface)}
          </strong>
        );
      case 'code': {
        const isLongUnbreakableUri =
          !/\s/.test(node.value) &&
          /^(?:ello|https?):\/\//i.test(node.value) &&
          node.value.length >= 48;
        return (
          <code
            key={idx}
            className={cn(
              'rounded-[var(--radius-xs)] border border-[var(--deck-inset-border,var(--border))] px-1 py-[0.5px] font-mono text-2xs text-foreground',
              isLongUnbreakableUri
                ? '[overflow-wrap:anywhere] break-all'
                : '[overflow-wrap:break-word] [word-break:normal]',
              inlineCodeBg,
            )}
          >
            {node.value}
          </code>
        );
      }
      case 'text':
        return <Fragment key={idx}>{node.value}</Fragment>;
    }
  });
}

function renderBlock(
  block: DeckMarkdownBlock,
  index: number,
  surface: 'inset' | 'paper',
  compact: boolean,
  nonInteractive: boolean,
) {
  switch (block.type) {
    case 'heading':
      return (
        <p
          key={index}
          data-md-heading={String(block.level)}
          className={cn(
            'm-0 min-w-0 [overflow-wrap:anywhere] break-words',
            index > 0 && 'mt-1',
            getHeadingClass(block.level),
          )}
        >
          {renderInlineNodes(block.inlines, surface)}
        </p>
      );

    case 'paragraph':
      return (
        <p
          key={index}
          className={cn(
            'm-0 min-w-0 [overflow-wrap:anywhere] break-words text-foreground',
            compact ? 'text-sm leading-[1.54]' : 'text-sm leading-[1.62]',
          )}
        >
          {block.lines.map((lineNodes, lineIdx) => (
            <Fragment key={lineIdx}>
              {lineIdx > 0 && <br />}
              {renderInlineNodes(lineNodes, surface)}
            </Fragment>
          ))}
        </p>
      );

    case 'list': {
      const ListTag = block.ordered ? 'ol' : 'ul';
      return (
        <ListTag
          key={index}
          className={cn(
            'm-0 flex min-w-0 flex-col pl-4 text-sm text-foreground',
            compact ? 'gap-0.5 leading-[1.52]' : 'gap-1 leading-[1.58]',
            block.ordered ? 'list-decimal' : 'list-disc',
          )}
        >
          {block.items.map((itemNodes, itemIdx) => (
            <li
              key={itemIdx}
              className="min-w-0 [overflow-wrap:anywhere] break-words"
            >
              {renderInlineNodes(itemNodes, surface)}
            </li>
          ))}
        </ListTag>
      );
    }

    case 'blockquote':
      return (
        <blockquote
          key={index}
          className="m-0 min-w-0 border-l-2 border-border py-0.5 pl-3 text-xs leading-[1.55] [overflow-wrap:anywhere] break-words text-muted-foreground"
        >
          {block.lines.map((lineNodes, lineIdx) => (
            <Fragment key={lineIdx}>
              {lineIdx > 0 && <br />}
              {renderInlineNodes(lineNodes, surface)}
            </Fragment>
          ))}
        </blockquote>
      );

    case 'code': {
      const codeContainerBg =
        surface === 'paper' ? 'bg-paper-inset' : 'bg-paper';
      const codeHeaderBg =
        surface === 'paper' ? 'bg-paper/70' : 'bg-paper-inset/70';
      return (
        <div
          key={index}
          data-testid="deck-md-code-block"
          data-md-surface={surface}
          data-code-lang={block.lang || undefined}
          className={cn(
            'max-w-full min-w-0 overflow-hidden rounded-[var(--radius-md)] border border-[var(--deck-inset-border,var(--border))]',
            codeContainerBg,
          )}
        >
          {block.lang && (
            <div
              className={cn(
                'border-b border-[var(--deck-inset-border,var(--border))] px-2.5 py-1 font-mono text-2xs font-medium text-muted-foreground',
                codeHeaderBg,
              )}
            >
              {block.lang}
            </div>
          )}
          <pre
            tabIndex={nonInteractive ? undefined : 0}
            className="m-0 max-w-full overflow-x-auto px-3 py-2 font-mono text-xs leading-[1.55] text-foreground focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
          >
            <code>{block.code}</code>
          </pre>
        </div>
      );
    }

    case 'table': {
      const hasRows = block.rows.length > 0;
      const tableContainerBg =
        surface === 'paper' ? 'bg-paper-inset' : 'bg-paper';
      const tableHeaderBg =
        surface === 'paper' ? 'bg-paper/75' : 'bg-paper-inset/75';
      const headerInlineSurface: 'inset' | 'paper' =
        surface === 'paper' ? 'paper' : 'inset';
      const bodyInlineSurface: 'inset' | 'paper' =
        surface === 'paper' ? 'inset' : 'paper';

      return (
        <div
          key={index}
          tabIndex={nonInteractive ? undefined : 0}
          data-testid="deck-md-table-wrap"
          data-md-surface={surface}
          className={cn(
            'max-w-full min-w-0 overflow-x-auto rounded-[var(--radius-md)] border border-[var(--deck-inset-border,var(--border))] focus-visible:outline-2 focus-visible:outline-ring',
            tableContainerBg,
          )}
        >
          <table className="w-full border-collapse text-xs leading-[1.48]">
            <thead>
              <tr
                className={cn(
                  tableHeaderBg,
                  hasRows &&
                    'border-b border-[var(--deck-inset-border,var(--border))]',
                )}
              >
                {block.headers.map((headerNodes, colIdx) => (
                  <th
                    key={colIdx}
                    scope="col"
                    className={cn(
                      'px-2.5 py-1.5 font-semibold [overflow-wrap:anywhere] break-words text-foreground',
                      getAlignmentClass(block.alignments[colIdx]),
                    )}
                  >
                    {renderInlineNodes(headerNodes, headerInlineSurface)}
                  </th>
                ))}
              </tr>
            </thead>
            {hasRows && (
              <tbody>
                {block.rows.map((row, rowIdx) => (
                  <tr
                    key={rowIdx}
                    className="border-b border-[var(--deck-inset-border,var(--border))] last:border-b-0"
                  >
                    {row.map((cellNodes, colIdx) => (
                      <td
                        key={colIdx}
                        className={cn(
                          'px-2.5 py-1.5 [overflow-wrap:anywhere] break-words text-foreground',
                          getAlignmentClass(block.alignments[colIdx]),
                        )}
                      >
                        {renderInlineNodes(cellNodes, bodyInlineSurface)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            )}
          </table>
        </div>
      );
    }
  }
}

/**
 * 「一叠（Deck）」只读助手消息与左栏动态正文的轻量安全 Markdown 渲染器：
 * - 纯 React 元素树构建，绝不调用 `dangerouslySetInnerHTML`；
 * - 全语义 Token（`bg-paper`、`bg-paper-inset`、`--deck-inset-border`），随 `surface` 反转块底色确保锚定态零融边；
 * - 全部代码块、表格与长不可断文本均配置 `min-w-0` + `overflow-x-auto` / `[overflow-wrap:anywhere]` 防窄屏横向溢出。
 */
export function DeckMarkdown({
  content,
  surface = 'inset',
  compact = false,
  nonInteractive = false,
  className,
}: DeckMarkdownProps) {
  const blocks = useMemo(() => parseDeckMarkdown(content), [content]);

  if (blocks.length === 0) {
    return null;
  }

  return (
    <div
      data-testid="deck-markdown"
      className={cn(
        'flex min-w-0 flex-col',
        compact ? 'gap-1.5' : 'gap-2',
        className,
      )}
    >
      {blocks.map((block, index) =>
        renderBlock(block, index, surface, compact, nonInteractive),
      )}
    </div>
  );
}
