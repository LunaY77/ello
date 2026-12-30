import { Check } from 'lucide-react';
import { Fragment, useMemo } from 'react';

import {
  parseMarkdownDocument,
  type MarkdownBlockNode,
  type MarkdownInlineToken,
} from './bot-config-helpers';

import { cn } from '@/utils/cn';

export interface BotConfigMarkdownViewProps {
  readonly content: string;
  readonly anchorPrefix?: string;
  readonly className?: string;
}

function renderInlineTokens(tokens: readonly MarkdownInlineToken[]) {
  return tokens.map((token, idx) => {
    const key = `${token.kind}-${idx}`;
    switch (token.kind) {
      case 'code':
        return (
          <code
            key={key}
            className="rounded-[var(--radius-xs)] border border-foreground/[0.07] bg-paper-inset px-1.5 py-[1.5px] font-mono text-xs whitespace-nowrap text-foreground"
          >
            {token.text}
          </code>
        );
      case 'strong':
        return (
          <strong key={key} className="font-semibold text-foreground">
            {token.text}
          </strong>
        );
      default:
        return <Fragment key={key}>{token.text}</Fragment>;
    }
  });
}

function renderBlock(block: MarkdownBlockNode, idx: number) {
  const key = `${block.kind}-${idx}`;
  switch (block.kind) {
    case 'heading': {
      if (block.level === 1) {
        return (
          <h1
            key={key}
            className="mb-4 text-2xl leading-[1.28] font-bold tracking-[-0.025em] text-foreground"
          >
            {renderInlineTokens(block.tokens)}
          </h1>
        );
      }
      if (block.level === 2) {
        return (
          <h2
            key={key}
            id={block.id}
            className="mt-7 mb-2.5 scroll-mt-5 border-b border-border-subtle pb-1.5 text-lg leading-[1.38] font-semibold tracking-[-0.015em] text-foreground"
          >
            {renderInlineTokens(block.tokens)}
          </h2>
        );
      }
      if (block.level === 3) {
        return (
          <h3
            key={key}
            className="mt-5 mb-2 text-base font-semibold text-foreground"
          >
            {renderInlineTokens(block.tokens)}
          </h3>
        );
      }
      if (block.level === 4) {
        return (
          <h4
            key={key}
            className="mt-4 mb-1.5 text-sm font-semibold text-foreground"
          >
            {renderInlineTokens(block.tokens)}
          </h4>
        );
      }
      if (block.level === 5) {
        return (
          <h5
            key={key}
            className="mt-3.5 mb-1.5 text-xs font-semibold text-muted-foreground"
          >
            {renderInlineTokens(block.tokens)}
          </h5>
        );
      }
      return (
        <h6
          key={key}
          className="mt-3 mb-1 text-xs font-semibold text-muted-foreground"
        >
          {renderInlineTokens(block.tokens)}
        </h6>
      );
    }

    case 'paragraph':
      return (
        <p
          key={key}
          className="mb-3 text-[color-mix(in_srgb,var(--foreground)_90%,var(--paper))]"
        >
          {renderInlineTokens(block.tokens)}
        </p>
      );

    case 'blockquote':
      return (
        <blockquote
          key={key}
          className="my-3.5 border-l-2 border-border py-0.5 pl-3.5 text-muted-foreground"
        >
          <p className="m-0 text-muted-foreground">
            {renderInlineTokens(block.tokens)}
          </p>
        </blockquote>
      );

    case 'code':
      return (
        <pre
          key={key}
          tabIndex={0}
          className="my-4 overflow-x-auto rounded-[var(--radius-lg)] border border-foreground/[0.07] bg-paper-inset px-4 py-3.5 outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <code className="block font-mono text-xs leading-[1.65] whitespace-pre text-foreground">
            {block.code}
          </code>
        </pre>
      );

    case 'list': {
      const ListTag = block.ordered ? 'ol' : 'ul';
      const hasCheck = block.items.some((item) => item.checked !== undefined);
      return (
        <ListTag
          key={key}
          className={cn(
            'my-2 mb-3.5 space-y-1.5',
            hasCheck
              ? 'list-none pl-0'
              : block.ordered
                ? 'list-decimal pl-5'
                : 'list-disc pl-5',
          )}
        >
          {block.items.map((item, itemIdx) => {
            if (item.checked !== undefined) {
              return (
                <li
                  key={`${key}-item-${itemIdx}`}
                  className="flex items-start gap-2 text-[color-mix(in_srgb,var(--foreground)_90%,var(--paper))]"
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      'mt-[5px] inline-grid size-3.5 shrink-0 place-items-center rounded-[var(--radius-xs)] border border-border bg-paper-inset',
                      item.checked ? 'text-success' : 'text-transparent',
                    )}
                  >
                    <Check className="size-2.5 stroke-[2.5]" />
                  </span>
                  <span className="min-w-0 flex-1">
                    {renderInlineTokens(item.tokens)}
                  </span>
                </li>
              );
            }
            return (
              <li
                key={`${key}-item-${itemIdx}`}
                className="pl-0.5 text-[color-mix(in_srgb,var(--foreground)_90%,var(--paper))]"
              >
                {renderInlineTokens(item.tokens)}
              </li>
            );
          })}
        </ListTag>
      );
    }

    case 'table':
      return (
        <div
          key={key}
          tabIndex={0}
          className="my-4 overflow-x-auto rounded-[var(--radius-sm)] outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <table className="w-full border-collapse text-sm">
            <thead>
              <tr>
                {block.headers.map((cell, cIdx) => (
                  <th
                    key={`${key}-th-${cIdx}`}
                    className={cn(
                      'border-b border-border px-2.5 py-2 text-left text-2xs font-semibold text-muted-foreground',
                      cIdx === 0 && 'w-24 whitespace-nowrap',
                    )}
                  >
                    {renderInlineTokens(cell)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((row, rIdx) => (
                <tr key={`${key}-tr-${rIdx}`}>
                  {row.map((cell, cIdx) => (
                    <td
                      key={`${key}-td-${rIdx}-${cIdx}`}
                      className={cn(
                        'border-b border-border-subtle px-2.5 py-2 align-top text-[color-mix(in_srgb,var(--foreground)_90%,var(--paper))]',
                        rIdx === block.rows.length - 1 && 'border-b-0',
                        cIdx === 0 && 'w-24 whitespace-nowrap',
                      )}
                    >
                      {renderInlineTokens(cell)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
  }
}

/**
 * 全幅沉浸式长文档 Markdown 预览器（`70ch` 黄金读宽，零 HTML 注入，支持表格/代码块/清单/章节锚点）。
 */
export function BotConfigMarkdownView({
  content,
  anchorPrefix = 'doc-sec',
  className,
}: BotConfigMarkdownViewProps) {
  const parsed = useMemo(
    () => parseMarkdownDocument(content, anchorPrefix),
    [content, anchorPrefix],
  );

  return (
    <article
      className={cn(
        'mx-auto max-w-[70ch] text-base leading-[1.72] text-foreground',
        className,
      )}
    >
      {parsed.blocks.map((block, idx) => renderBlock(block, idx))}
    </article>
  );
}
