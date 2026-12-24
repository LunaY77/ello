/**
 * 原会话对话流内的旁问折叠行组件（`SideQuestionFoldRow`）。
 *
 * 交互规范（对齐设计定稿 §3.4 与 `assets/10-side-question-light.png` / `11-tool-light.png`）：
 * 1. 未带回结论时（`streaming / ready / promoted`）：仅渲染轻量单行问题入口，点击立即复开/聚焦旁问面板；
 * 2. 已带回结论时（`merged`）：有结论摘要时默认展开带细边框的轻卡片，同时支持折起/展开摘要与随时再打开旁问；
 *    若结论摘要为空则不渲染冗余空折叠按钮，仅保留标题与「打开旁问」入口；
 * 3. DOM 结构严格避免 `<button>` 嵌套交互元素，确保 Light/Dark 双主题下 `axe-core` 0 违规。
 */

import { ArrowUpRight, ChevronDown, MessageCircleQuestion } from 'lucide-react';
import { useState } from 'react';

import {
  SPLIT_WORKBENCH_COPY,
  type SideQuestionFoldRowData,
} from './split-workbench-types';

import { Breathing } from '@/components/status';
import { DeckMarkdown } from '@/features/approvals';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

/**
 * 带父会话原位锚点信息的旁问折叠行扩展接口（本地声明，零触碰共享分屏类型文件）。
 */
export interface AnchoredSideQuestionFoldRowData extends SideQuestionFoldRowData {
  /** 旁问分叉自父会话的真实节点 ID（优先用于原位匹配对应轮次）。 */
  forkedAtNodeId?: string;
  /** 旁问分叉点在父会话中的单调序号（匹配轮次序号区间）。 */
  anchorSeq?: number;
  /** 源自父会话分叉消息的干净单行摘录。 */
  originSnippet?: string;
}

export interface SideQuestionFoldRowProps {
  /** 旁问折叠行数据。 */
  data: SideQuestionFoldRowData | AnchoredSideQuestionFoldRowData;
  /** 点击行或「打开旁问」按钮时的回调（用于复开或聚焦对应旁问标签）。 */
  onOpen: (data: SideQuestionFoldRowData) => void;
  /** 已带回状态下初始是否展开结论摘要（默认 `true`）。 */
  defaultExpanded?: boolean;
  /** 当前旁问面板是否正处于打开聚焦态（用于轻量边框反馈）。 */
  active?: boolean;
  className?: string;
}

/** 剥离 `<side_chat_conclusion ...>` 外壳标签，确保卡片正文始终渲染干净的 Markdown。 */
function stripSideChatConclusionEnvelope(raw: string): string {
  const trimmed = raw.trim();
  const match =
    /^<side_chat_conclusion\b[^>]*>([\s\S]*?)<\/side_chat_conclusion>$/.exec(
      trimmed,
    );
  return match?.[1] !== undefined ? match[1].trim() : trimmed;
}

/**
 * 原会话内的 `/btw` 旁问折叠行。
 */
export function SideQuestionFoldRow({
  data,
  onOpen,
  defaultExpanded = true,
  active = false,
  className,
}: SideQuestionFoldRowProps) {
  const { pick } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);

  const questionText = pick(data.question);
  const conclusionText = stripSideChatConclusionEnvelope(
    pick(data.conclusionSummary),
  );
  const isMerged = data.status === 'merged';
  const isStreaming = data.status === 'streaming';
  const isPromoted = data.status === 'promoted';
  const hasConclusion = conclusionText.length > 0;

  // 未带回结论：单行轻量按钮，点击直接复开旁问面板。
  if (!isMerged) {
    return (
      <button
        type="button"
        data-testid={`side-question-fold-row-${data.id}`}
        data-status={data.status}
        onClick={() => {
          onOpen(data);
        }}
        className={cn(
          'ello-press-subtle group inline-flex max-w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm leading-5 text-muted-foreground transition-colors duration-[150ms] ease-[var(--ease-out)]',
          'hover:bg-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
          active && 'bg-accent/55 text-foreground',
          className,
        )}
      >
        <MessageCircleQuestion
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground transition-colors duration-[150ms] ease-[var(--ease-out)] group-hover:text-foreground"
        />
        <span className="min-w-0 truncate font-medium">{questionText}</span>
        {isStreaming ? (
          <span className="inline-flex shrink-0 items-center gap-1.5 text-xs text-running">
            <Breathing />
            <span>
              {pick(SPLIT_WORKBENCH_COPY.sideQuestionFoldStreamingTag)}
            </span>
          </span>
        ) : null}
        {isPromoted ? (
          <span className="inline-flex shrink-0 items-center gap-1 text-xs text-muted-foreground">
            <span>
              {pick(SPLIT_WORKBENCH_COPY.sideQuestionFoldPromotedTag)}
            </span>
            <ArrowUpRight aria-hidden="true" className="size-3" />
          </span>
        ) : null}
      </button>
    );
  }

  // 已带回结论：细边框轻卡片；有摘要时提供独立折叠钮与再打开钮，无摘要时不渲染冗余折叠钮。
  return (
    <div
      data-testid={`side-question-fold-row-${data.id}`}
      data-status={data.status}
      data-expanded={hasConclusion && expanded ? 'true' : 'false'}
      className={cn(
        'max-w-full min-w-0 overflow-hidden rounded-lg border border-border bg-paper transition-colors duration-[150ms] ease-[var(--ease-out)]',
        active && 'border-ring',
        className,
      )}
    >
      <div className="flex items-start gap-1 px-2.5 py-2">
        {hasConclusion ? (
          <button
            type="button"
            data-testid={`side-question-toggle-${data.id}`}
            aria-expanded={expanded}
            aria-label={`${pick(SPLIT_WORKBENCH_COPY.sideQuestionFoldToggle)}: ${questionText}`}
            onClick={() => {
              setExpanded((prev) => !prev);
            }}
            className="flex min-w-0 flex-1 items-start gap-2 rounded-sm text-left text-sm leading-5 text-muted-foreground transition-colors duration-[150ms] ease-[var(--ease-out)] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <MessageCircleQuestion
              aria-hidden="true"
              className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
            />
            <span className="min-w-0 flex-1 font-medium">{questionText}</span>
            <ChevronDown
              aria-hidden="true"
              className={cn(
                'mt-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform duration-[180ms] ease-[var(--ease-out)]',
                expanded && 'rotate-180',
              )}
            />
          </button>
        ) : (
          <div className="flex min-w-0 flex-1 items-start gap-2 text-left text-sm leading-5 text-muted-foreground">
            <MessageCircleQuestion
              aria-hidden="true"
              className="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
            />
            <span className="min-w-0 flex-1 font-medium">{questionText}</span>
          </div>
        )}

        <button
          type="button"
          data-testid={`side-question-reopen-${data.id}`}
          aria-label={`${pick(SPLIT_WORKBENCH_COPY.sideQuestionFoldReopen)}: ${questionText}`}
          onClick={() => {
            onOpen(data);
          }}
          className="ello-press inline-flex h-6 shrink-0 items-center gap-1 rounded-sm px-2 text-xs font-medium text-muted-foreground transition-colors duration-[150ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <span>{pick(SPLIT_WORKBENCH_COPY.sideQuestionFoldReopen)}</span>
          <ArrowUpRight aria-hidden="true" className="size-3" />
        </button>
      </div>

      {hasConclusion && expanded ? (
        <div
          data-testid={`side-question-conclusion-${data.id}`}
          className="max-w-full min-w-0 border-t border-border/60 px-3.5 pt-2.5 pb-3 text-sm leading-relaxed [overflow-wrap:anywhere] text-foreground sm:px-8"
        >
          <DeckMarkdown content={conclusionText} surface="paper" />
        </div>
      ) : null}
    </div>
  );
}
