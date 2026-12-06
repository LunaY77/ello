import { Check, ChevronRight, HelpCircle } from 'lucide-react';
import { useId, useRef, useState, type KeyboardEvent } from 'react';

import { Button } from '@/components/ui/button';
import { Kbd } from '@/components/ui/kbd';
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
  /** 已决议时永久内联收拢为单行 h-7 可展开记录。 */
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
 * C20 `NeedsYou` 宿主隔离决策卡：
 * - 外层强制包裹 `.security-surface`，消费 `--sec-*` 变量抗外部主题篡改；
 * - 每项前置物理 `<Kbd>1</Kbd>..<Kbd>9</Kbd>`；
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

  // 已决态：永久内联收拢为单行 h-7 可展开记录
  if (effectiveResolvedId) {
    return (
      <section
        aria-label={`决策已确认 #${id}`}
        data-testid="needs-you-resolved-inline"
        className="flex flex-col gap-2 py-0.5"
      >
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={detailsId}
          onClick={() => {
            setExpanded((prev) => !prev);
          }}
          className="flex h-7 w-full min-w-0 items-center gap-1.5 rounded-sm px-1 text-left text-xs text-muted-foreground transition-colors hover:bg-muted/60 focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronRight
            aria-hidden
            className={cn(
              'size-2.5 shrink-0 transition-transform duration-[120ms]',
              expanded && 'rotate-90',
            )}
          />
          <Check
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground/70"
          />
          <span className="min-w-0 flex-1 truncate text-foreground">
            {question}
          </span>
          <span className="shrink-0 truncate font-medium text-muted-foreground">
            {resolvedOption?.label ?? effectiveResolvedId}
          </span>
          {resolvedVia && (
            <span className="shrink-0 font-mono text-2xs text-muted-foreground">
              {resolvedVia}
            </span>
          )}
          {resolvedAt && (
            <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
              {resolvedAt}
            </span>
          )}
        </button>
        <div
          id={detailsId}
          hidden={!expanded}
          className="ml-6 rounded-md border border-border bg-card px-3 py-2 text-xs text-muted-foreground"
        >
          {expanded && (
            <div className="space-y-1">
              {context && <p>{context}</p>}
              <p className="text-foreground">
                已选择：{resolvedOption?.label ?? effectiveResolvedId}
              </p>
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
      className="security-surface my-1 flex flex-col gap-3 rounded-[8px] border border-[var(--sec-border-amber)] bg-[var(--sec-surface-amber)] px-3.5 py-3 text-[var(--sec-fg)] outline-none focus-visible:ring-1 focus-visible:ring-[var(--sec-border-amber)]"
    >
      <div className="flex items-start gap-2">
        <HelpCircle
          aria-hidden
          className="mt-0.5 size-4 shrink-0 text-[var(--sec-warning)]"
        />
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="text-sm font-medium [overflow-wrap:anywhere] break-words text-[var(--sec-fg)]">
            {question}
          </div>
          {context && (
            <p className="text-xs leading-relaxed [overflow-wrap:anywhere] break-words text-[var(--sec-muted)]">
              {context}
            </p>
          )}
        </div>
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
                'flex w-full items-start gap-2.5 rounded-[6px] border px-2.5 py-2 text-left text-xs transition-colors duration-[120ms] focus-visible:ring-1 focus-visible:ring-[var(--sec-border-amber)] focus-visible:outline-none',
                selected
                  ? 'border-[var(--sec-border-amber)] bg-[var(--sec-bg)] ring-1 ring-[var(--sec-border-amber)]'
                  : 'border-[var(--sec-border)] bg-[var(--sec-surface)] hover:bg-[var(--sec-bg)]',
              )}
            >
              <Kbd className="mt-0.5 shrink-0 border-[var(--sec-border)] bg-[var(--sec-surface)] text-[var(--sec-muted)] shadow-[inset_0_-1px_0_var(--sec-border)]">
                {index + 1}
              </Kbd>
              <span className="min-w-0 flex-1">
                <span className="block font-medium [overflow-wrap:anywhere] break-words text-[var(--sec-fg)]">
                  {option.label}
                </span>
                {option.description && (
                  <span className="mt-0.5 block text-[11px] [overflow-wrap:anywhere] break-words text-[var(--sec-muted)]">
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
          className="h-8 w-full rounded-[6px] border border-[var(--sec-border)] bg-[var(--sec-bg)] px-2.5 text-xs text-[var(--sec-fg)] placeholder:text-[var(--sec-muted)] focus-visible:ring-1 focus-visible:ring-[var(--sec-border-amber)] focus-visible:outline-none"
        />
      )}

      <div className="flex items-center justify-between gap-2 pt-0.5">
        <span className="text-[11px] text-[var(--sec-muted)]">
          1–{visibleOptions.length} 预选 · Enter 确认 · Esc 失焦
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
          className="bg-[var(--sec-primary-bg)] text-[var(--sec-primary-fg)] hover:bg-[var(--sec-primary-bg)]/90"
        >
          确认选择
        </Button>
      </div>
    </section>
  );
}
