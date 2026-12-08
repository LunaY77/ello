import { Check, ChevronRight } from 'lucide-react';
import { useId, useRef, useState, type KeyboardEvent } from 'react';

import { Button } from '@/components/ui/button';
import { cn } from '@/utils/cn';

export interface NeedsYouOption {
  id: string;
  label: string;
  description?: string;
  recommended?: boolean;
}

export interface NeedsYouDecisionCardProps {
  id: string;
  question: string;
  context?: string;
  options: readonly NeedsYouOption[];
  /** 已决议时永久内联收拢为单行 min-h-7 可展开记录。 */
  resolvedOptionId?: string | null;
  resolvedVia?: string | null;
  resolvedAt?: string | null;
  /** 正在提交中，锁定提交按钮宽度防连点。 */
  submitting?: boolean;
  /** 允许用户补充简短说明（用于验证内部输入框不被 1–9 快捷键劫持）。 */
  allowNote?: boolean;
  /** 提交所选决策项。 */
  onSubmit: (optionId: string, note?: string) => void | Promise<void>;
  /** Esc 折叠/失焦回调。 */
  onDismiss?: () => void;
}

/**
 * C20 `NeedsYou` 精工中性宿主隔离决策卡（R5.3）：
 * - 外层强制包裹 `.security-surface`，消费 `--sec-*` 中性变量抗外部主题篡改（彻底去橙黄底与粗橙框）；
 * - 未选中选项无边框柔和中性底，选中项 1.5px 纯中性内描边 + 反转锐利 Check（Dark 下显式约束 stroke）；
 * - `onKeyDown` 严格绑定在决策卡自身的 `tabIndex={-1}` 聚焦容器上（绝不挂 `window.addEventListener`），
 *   首行守卫过滤 `input/textarea/select/[contenteditable="true"]` 与 IME/修饰键；
 *   `1–9` 仅高亮预选、`↑/↓` 移动、`Enter` 提交、`Esc` 折叠失焦。
 */
export function NeedsYouDecisionCard({
  id,
  question,
  context,
  options,
  resolvedOptionId = null,
  resolvedVia = null,
  resolvedAt = null,
  submitting = false,
  allowNote = false,
  onSubmit,
  onDismiss,
}: NeedsYouDecisionCardProps) {
  const cardRef = useRef<HTMLElement>(null);
  const detailsId = useId();
  const visibleOptions = options.slice(0, 9);
  const defaultIdx = Math.max(
    0,
    visibleOptions.findIndex((o) => o.recommended),
  );
  const [selectedIndex, setSelectedIndex] = useState<number>(defaultIdx);
  const [note, setNote] = useState('');
  const [localResolvedId, setLocalResolvedId] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);

  const effectiveResolvedId = resolvedOptionId ?? localResolvedId;
  const resolvedOption = effectiveResolvedId
    ? visibleOptions.find((o) => o.id === effectiveResolvedId)
    : undefined;

  const handleConfirm = async (indexToSubmit: number) => {
    const chosen = visibleOptions[indexToSubmit];
    if (!chosen || submitting) return;
    await onSubmit(chosen.id, note.trim() || undefined);
    if (resolvedOptionId === null) {
      setLocalResolvedId(chosen.id);
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    const el = event.target as HTMLElement | null;
    if (
      !el ||
      el.closest('input, textarea, select, [contenteditable="true"]')
    ) {
      return;
    }
    if (
      event.nativeEvent.isComposing ||
      event.metaKey ||
      event.ctrlKey ||
      event.altKey
    ) {
      return;
    }
    if (effectiveResolvedId || submitting) return;

    if (event.key >= '1' && event.key <= '9') {
      const idx = Number.parseInt(event.key, 10) - 1;
      if (idx >= 0 && idx < visibleOptions.length) {
        event.preventDefault();
        setSelectedIndex(idx);
      }
      return;
    }
    if (event.key === 'ArrowDown') {
      if (visibleOptions.length > 0) {
        event.preventDefault();
        setSelectedIndex((prev) => (prev + 1) % visibleOptions.length);
      }
      return;
    }
    if (event.key === 'ArrowUp') {
      if (visibleOptions.length > 0) {
        event.preventDefault();
        setSelectedIndex(
          (prev) => (prev - 1 + visibleOptions.length) % visibleOptions.length,
        );
      }
      return;
    }
    if (event.key === 'Enter') {
      if (selectedIndex >= 0 && selectedIndex < visibleOptions.length) {
        event.preventDefault();
        void handleConfirm(selectedIndex);
      }
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      cardRef.current?.blur();
      onDismiss?.();
    }
  };

  // 已决态：永久内联收拢为单行 min-h-7 无框可展开记录
  if (effectiveResolvedId) {
    return (
      <section
        aria-label={`决策已确认 #${id}`}
        data-testid="needs-you-resolved-inline"
        className="@container flex flex-col gap-1 py-0.5"
      >
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={detailsId}
          onClick={() => {
            setExpanded((prev) => !prev);
          }}
          className="flex min-h-7 w-full min-w-0 items-center gap-1.5 rounded-[6px] px-1.5 py-0.5 text-left text-xs text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.032] focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronRight
            aria-hidden
            className={cn(
              'size-2.5 shrink-0 transition-transform duration-[140ms]',
              expanded && 'rotate-90',
            )}
          />
          <Check
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
          <span className="min-w-0 flex-1 truncate font-medium text-foreground">
            {question}
          </span>
          <span className="hidden max-w-[200px] shrink-0 truncate rounded-[5px] bg-foreground/[0.04] px-1.5 py-0.5 font-mono text-[11px] text-foreground @[440px]:inline-block">
            {resolvedOption?.label ?? effectiveResolvedId}
          </span>
          {(resolvedVia || resolvedAt) && (
            <span className="ml-auto flex shrink-0 items-center gap-2 font-mono text-[11px] text-muted-foreground tabular-nums">
              {resolvedVia && <span>{resolvedVia}</span>}
              {resolvedAt && <span>{resolvedAt}</span>}
            </span>
          )}
        </button>
        <div
          id={detailsId}
          hidden={!expanded}
          className="ml-6 rounded-[7px] bg-foreground/[0.032] px-3 py-2 text-xs text-muted-foreground dark:bg-foreground/[0.04]"
        >
          {expanded && (
            <div className="space-y-1">
              {context && <p>{context}</p>}
              <p className="text-foreground">
                已选择：{resolvedOption?.label ?? effectiveResolvedId}
              </p>
              {note.trim() && <p>补充说明：{note.trim()}</p>}
            </div>
          )}
        </div>
      </section>
    );
  }

  return (
    <section
      ref={cardRef}
      tabIndex={-1}
      aria-label={question}
      data-testid="needs-you-decision-card"
      data-security-surface="true"
      onKeyDown={handleKeyDown}
      className="security-surface my-1 flex flex-col gap-3 rounded-[10px] border border-[var(--sec-border)] bg-[var(--sec-surface)] px-4 py-3.5 text-[var(--sec-fg)] shadow-[var(--sec-shadow)] outline-none focus-visible:ring-2 focus-visible:ring-[var(--sec-selected-ring)]"
    >
      <div className="flex items-start justify-between gap-2.5">
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <span
            aria-hidden
            title="需要你的决策"
            className="inline-flex h-5 w-4 shrink-0 items-center justify-center"
          >
            <span className="size-[7px] rounded-full bg-[var(--sec-dot-amber)]" />
          </span>
          <div className="min-w-0 flex-1">
            <div className="text-[13.5px] leading-[1.4] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] break-words text-[var(--sec-fg)]">
              {question}
            </div>
            {context && (
              <p className="mt-0.5 text-[12px] leading-[1.5] [overflow-wrap:anywhere] break-words text-[var(--sec-muted)]">
                {context}
              </p>
            )}
          </div>
        </div>
        <span className="inline-flex h-5 shrink-0 items-center rounded-[5px] border border-[var(--sec-border)] bg-[var(--sec-code-bg)] px-1.5 text-[11px] font-medium text-[var(--sec-muted)]">
          待决策
        </span>
      </div>

      <div
        role="radiogroup"
        aria-label={question}
        className="flex flex-col gap-1.5"
      >
        {visibleOptions.map((option, index) => {
          const selected = index === selectedIndex;
          return (
            <button
              key={option.id}
              type="button"
              role="radio"
              aria-checked={selected}
              data-testid={`needs-you-option-${index + 1}`}
              disabled={submitting}
              onClick={() => {
                setSelectedIndex(index);
              }}
              className={cn(
                'flex w-full items-start gap-2.5 rounded-[8px] px-3 py-2.5 text-left text-xs transition-[box-shadow,transform] duration-[120ms] focus-visible:ring-2 focus-visible:ring-[var(--sec-selected-ring)] focus-visible:outline-none active:scale-[0.992]',
                selected
                  ? 'bg-[var(--sec-selected-bg)] ring-[1.5px] ring-[var(--sec-selected-ring)] ring-inset'
                  : 'bg-[var(--sec-option-bg)] hover:bg-[var(--sec-option-hover)]',
              )}
            >
              <span
                aria-hidden
                data-testid={`needs-you-badge-${index + 1}`}
                className={cn(
                  'mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-[5px] font-mono text-[11px] font-semibold transition-colors duration-[120ms]',
                  selected
                    ? 'bg-[var(--sec-primary-bg)] text-[var(--sec-primary-fg)]'
                    : 'bg-[var(--sec-bg)] text-[var(--sec-muted)] ring-1 ring-[var(--sec-border)] ring-inset',
                )}
              >
                {selected ? (
                  <Check
                    className="size-3 [stroke:var(--sec-primary-fg)]"
                    strokeWidth={3}
                  />
                ) : (
                  index + 1
                )}
              </span>
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-1.5 text-[12.5px] leading-[1.4] font-medium [overflow-wrap:anywhere] break-words text-[var(--sec-fg)]">
                  <span>{option.label}</span>
                  {option.recommended && (
                    <span className="inline-flex h-4 shrink-0 items-center rounded-[4px] bg-[var(--sec-code-bg)] px-1.5 text-[10px] font-medium text-[var(--sec-muted)] ring-1 ring-[var(--sec-border)] ring-inset">
                      推荐
                    </span>
                  )}
                </span>
                {option.description && (
                  <span className="mt-0.5 block text-[11.5px] leading-[1.45] [overflow-wrap:anywhere] break-words text-[var(--sec-muted)]">
                    {option.description}
                  </span>
                )}
              </span>
            </button>
          );
        })}
      </div>

      {allowNote && (
        <input
          type="text"
          value={note}
          onChange={(event) => {
            setNote(event.target.value);
          }}
          placeholder="可选：补充说明…"
          aria-label="补充说明"
          data-testid="needs-you-note-input"
          className="h-8 w-full rounded-[7px] border border-[var(--sec-border)] bg-[var(--sec-code-bg)] px-2.5 text-xs text-[var(--sec-fg)] transition-colors duration-[140ms] placeholder:text-[var(--sec-muted)] focus:border-[var(--sec-selected-ring)] focus:bg-[var(--sec-bg)] focus:outline-none"
        />
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
        <span className="text-[11.5px] text-[var(--sec-muted)]">
          1–{visibleOptions.length} 预选 · ↑↓ 切换 · Enter 确认 · Esc 失焦
        </span>
        <Button
          type="button"
          size="sm"
          loading={submitting}
          disabled={submitting || visibleOptions.length === 0}
          data-testid="needs-you-confirm-btn"
          onClick={() => {
            void handleConfirm(selectedIndex);
          }}
          className="ml-auto h-[30px] rounded-[7px] bg-[var(--sec-primary-bg)] px-3 text-[12px] font-medium text-[var(--sec-primary-fg)] transition-[opacity,transform] duration-[120ms] hover:opacity-90 active:scale-[0.97]"
        >
          确认选择 ↵
        </Button>
      </div>
    </section>
  );
}
