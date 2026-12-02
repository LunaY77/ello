import {
  AlertCircle,
  BookMarked,
  Check,
  ChevronRight,
  Minus,
  Plus,
  RefreshCw,
  RotateCcw,
  Shield,
} from 'lucide-react';
import { useId, useState } from 'react';

import type { MemoryTidyRun, MemoryTidyUndoScope } from './transcript-state';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { useI18n } from '@/hooks/use-i18n';
import { formatMessageTime } from '@/lib/i18n';
import { cn } from '@/utils/cn';

export interface MemoryTidyReceiptProps {
  run: MemoryTidyRun;
  /** 可选默认打开审计弹窗（用于 Storybook 展示或深度链接）。 */
  defaultOpen?: boolean;
  /** 正在执行撤回。 */
  undoing?: boolean;
  /** 撤回请求失败时的错误提示。 */
  undoError?: string | null;
  /** 一键撤回回调：`index_only` 或 `full`。 */
  onUndo?: (tidyId: string, scope: MemoryTidyUndoScope) => void | Promise<void>;
}

function formatDurationMs(ms: number): string {
  if (ms < 1000) return `${Math.max(1, Math.round(ms))}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

/**
 * Bot Home Chat 内的轻量无框 `Tidied memory` 回执与可审计撤回弹窗（FE-P0-9）：
 * - 对话流内仅占一行无框系统回执 `Tidied memory · Review N changes`；
 * - 点击打开审计弹窗，透明展示扫描会话数、耗时、结构化变更（adds/updates/deletes/skipped）、
 *   可选 MEMORY.md diff，以及 `↩ Undo tidy-up`（`index_only` / `full`）。
 */
export function MemoryTidyReceipt({
  run,
  defaultOpen = false,
  undoing = false,
  undoError = null,
  onUndo,
}: MemoryTidyReceiptProps) {
  const { locale, t } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const [scope, setScope] = useState<MemoryTidyUndoScope>('index_only');
  const [diffOpen, setDiffOpen] = useState(false);
  const [localUndoing, setLocalUndoing] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const diffId = useId();
  const scopeIndexId = useId();
  const scopeFullId = useId();

  const busy = undoing || localUndoing;
  const activeError = undoError ?? localError ?? run.errorMessage ?? null;
  const isRunning = run.status === 'running';
  const isUndone = run.status === 'undone';
  const isEmpty = !isRunning && !isUndone && run.changesCount === 0;

  const receiptLabel = isRunning
    ? t('tidy.receiptRunning')
    : isUndone
      ? t('tidy.receiptUndone')
      : isEmpty
        ? t('tidy.receiptEmpty')
        : run.changesCount === 1
          ? t('tidy.receiptOne')
          : t('tidy.receipt', { n: run.changesCount });

  const handleUndo = async () => {
    if (!onUndo || busy || isUndone || isRunning || isEmpty) return;
    setLocalError(null);
    setLocalUndoing(true);
    try {
      await onUndo(run.id, scope);
    } catch (error: unknown) {
      setLocalError(
        error instanceof Error ? error.message : t('tidy.undoFailed'),
      );
    } finally {
      setLocalUndoing(false);
    }
  };

  const {
    adds,
    updates,
    deletes,
    skipped,
    memory_md_diff: mdDiff,
  } = run.diffSummary;

  return (
    <div
      data-testid="memory-tidy-receipt"
      className="flex flex-col items-start gap-1"
    >
      <button
        type="button"
        disabled={isRunning}
        onClick={() => {
          setOpen(true);
        }}
        className={cn(
          '-ml-1 inline-flex max-w-full items-center gap-1.5 rounded-sm px-1 py-0.5 text-left text-xs transition-colors duration-[150ms] focus-visible:outline-2 focus-visible:outline-ring',
          isRunning
            ? 'cursor-default text-muted-foreground'
            : 'text-muted-foreground hover:text-foreground',
        )}
      >
        {isRunning ? (
          <Breathing label={t('tidy.receiptRunning')} />
        ) : isUndone ? (
          <RotateCcw aria-hidden className="size-3.5 shrink-0" />
        ) : run.status === 'error' ? (
          <AlertCircle
            aria-hidden
            className="size-3.5 shrink-0 text-destructive"
          />
        ) : (
          <BookMarked aria-hidden className="size-3.5 shrink-0" />
        )}
        <span className="truncate">{receiptLabel}</span>
        {!isRunning && (
          <ChevronRight
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground/70"
          />
        )}
      </button>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-h-[85vh] grid-cols-1 overflow-x-hidden overflow-y-auto sm:max-w-[560px]">
          <DialogHeader className="min-w-0">
            <DialogTitle className="flex min-w-0 items-center gap-2 pr-8 text-base font-semibold">
              <BookMarked
                aria-hidden
                className="size-4 shrink-0 text-muted-foreground"
              />
              <span className="min-w-0 truncate">{t('tidy.modalTitle')}</span>
              <span className="ml-auto shrink-0 text-xs font-normal text-muted-foreground tabular-nums">
                {formatMessageTime(locale, run.createdAt)}
              </span>
            </DialogTitle>
            <DialogDescription className="sr-only">
              {receiptLabel}
            </DialogDescription>
          </DialogHeader>

          {/* Compact telemetry row */}
          <div className="flex min-w-0 flex-wrap items-center gap-x-6 gap-y-2 border-y border-border py-2.5 text-xs">
            <div className="flex items-baseline gap-1.5">
              <span className="text-muted-foreground">
                {t('tidy.scannedSessions')}
              </span>
              <span className="font-medium text-foreground tabular-nums">
                {run.sessionsScanned}
              </span>
            </div>
            <div className="flex items-baseline gap-1.5">
              <span className="text-muted-foreground">{t('tidy.elapsed')}</span>
              <span className="font-mono font-medium text-foreground tabular-nums">
                {formatDurationMs(run.durationMs)}
              </span>
            </div>
            <div className="flex items-baseline gap-1.5">
              <span className="text-muted-foreground">
                {t('tidy.changesCount')}
              </span>
              <span className="font-medium text-foreground tabular-nums">
                {run.changesCount}
              </span>
            </div>
            {isUndone && (
              <span className="ml-auto inline-flex items-center gap-1 text-2xs font-medium text-muted-foreground">
                <Check aria-hidden className="size-3 text-success" />
                {t('tidy.receiptUndone')}
              </span>
            )}
          </div>

          {activeError && (
            <div
              role="alert"
              className="flex min-w-0 items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
            >
              <AlertCircle aria-hidden className="mt-0.5 size-3.5 shrink-0" />
              <span className="min-w-0 break-words">{activeError}</span>
            </div>
          )}

          {isEmpty ? (
            <p className="py-4 text-center text-sm text-muted-foreground">
              {t('tidy.modalEmptyDesc')}
            </p>
          ) : (
            <div className="min-w-0 space-y-3.5 text-xs">
              {adds.length > 0 && (
                <section aria-label={t('tidy.sectionAdds')} className="min-w-0">
                  <h3 className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-diff-add-fg">
                    <Plus aria-hidden className="size-3.5 shrink-0" />
                    <span>
                      {t('tidy.sectionAdds')} ({adds.length})
                    </span>
                  </h3>
                  <ul className="min-w-0 space-y-1.5">
                    {adds.map((item) => (
                      <li
                        key={item.uri}
                        className="min-w-0 overflow-hidden rounded-md bg-diff-add-bg/60 px-2.5 py-1.5"
                      >
                        <div
                          title={item.uri}
                          className="min-w-0 truncate font-mono text-2xs text-diff-add-fg"
                        >
                          {item.uri}
                        </div>
                        <p className="mt-0.5 break-words text-foreground">
                          {item.summary}
                        </p>
                      </li>
                    ))}
                  </ul>
                </section>
              )}

              {updates.length > 0 && (
                <section
                  aria-label={t('tidy.sectionUpdates')}
                  className="min-w-0"
                >
                  <h3 className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-foreground">
                    <RefreshCw
                      aria-hidden
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span>
                      {t('tidy.sectionUpdates')} ({updates.length})
                    </span>
                  </h3>
                  <ul className="min-w-0 space-y-1.5">
                    {updates.map((item) => (
                      <li
                        key={item.uri}
                        className="min-w-0 overflow-hidden rounded-md border border-border bg-secondary/40 px-2.5 py-1.5"
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            title={item.uri}
                            className="min-w-0 flex-1 truncate font-mono text-2xs text-foreground"
                          >
                            {item.uri}
                          </span>
                          <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                            {item.before_rev.slice(-6)} →{' '}
                            {item.after_rev.slice(-6)}
                          </span>
                        </div>
                        <p className="mt-0.5 break-words text-muted-foreground">
                          {item.summary}
                        </p>
                      </li>
                    ))}
                  </ul>
                </section>
              )}

              {deletes.length > 0 && (
                <section
                  aria-label={t('tidy.sectionDeletes')}
                  className="min-w-0"
                >
                  <h3 className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-diff-del-fg">
                    <Minus aria-hidden className="size-3.5 shrink-0" />
                    <span>
                      {t('tidy.sectionDeletes')} ({deletes.length})
                    </span>
                  </h3>
                  <ul className="min-w-0 space-y-1.5">
                    {deletes.map((item) => (
                      <li
                        key={item.uri}
                        className="min-w-0 overflow-hidden rounded-md bg-diff-del-bg/60 px-2.5 py-1.5"
                      >
                        <div
                          title={item.uri}
                          className="min-w-0 truncate font-mono text-2xs text-diff-del-fg"
                        >
                          {item.uri}
                        </div>
                        <p className="mt-0.5 break-words text-foreground">
                          {item.summary}
                        </p>
                      </li>
                    ))}
                  </ul>
                </section>
              )}

              {skipped.length > 0 && (
                <section
                  aria-label={t('tidy.sectionSkipped')}
                  className="min-w-0"
                >
                  <h3 className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <Shield aria-hidden className="size-3.5 shrink-0" />
                    <span>
                      {t('tidy.sectionSkipped')} ({skipped.length})
                    </span>
                  </h3>
                  <ul className="min-w-0 space-y-1">
                    {skipped.map((item) => (
                      <li
                        key={item.uri}
                        className="flex min-w-0 items-center gap-2 overflow-hidden rounded-md border border-border/70 px-2.5 py-1.5 text-muted-foreground"
                      >
                        <span
                          title={item.uri}
                          className="min-w-0 flex-1 truncate font-mono text-2xs text-foreground"
                        >
                          {item.uri}
                        </span>
                        <span className="shrink-0 text-2xs">
                          {item.reason_code === 'manual_maintenance'
                            ? t('tidy.manualProtected')
                            : item.detail || item.reason_code}
                        </span>
                      </li>
                    ))}
                  </ul>
                </section>
              )}

              {mdDiff && (
                <div className="min-w-0">
                  <button
                    type="button"
                    aria-expanded={diffOpen}
                    aria-controls={diffId}
                    onClick={() => {
                      setDiffOpen((prev) => !prev);
                    }}
                    className="inline-flex items-center gap-1 rounded-sm text-xs text-muted-foreground transition-colors duration-[150ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <ChevronRight
                      aria-hidden
                      className={cn(
                        'size-3 transition-transform duration-[150ms]',
                        diffOpen && 'rotate-90',
                      )}
                    />
                    <span>{t('tidy.memoryDiff')}</span>
                  </button>
                  <div
                    id={diffId}
                    hidden={!diffOpen}
                    className="mt-1.5 max-h-48 min-w-0 overflow-auto rounded-md border border-border bg-card p-2 font-mono text-2xs leading-relaxed"
                  >
                    {diffOpen &&
                      mdDiff.split('\n').map((line, index) => (
                        <div
                          key={index}
                          className={cn(
                            'px-1 break-all whitespace-pre-wrap',
                            line.startsWith('+') &&
                              'bg-diff-add-bg text-diff-add-fg',
                            line.startsWith('-') &&
                              'bg-diff-del-bg text-diff-del-fg',
                            line.startsWith('@@') && 'text-muted-foreground',
                          )}
                        >
                          {line}
                        </div>
                      ))}
                  </div>
                </div>
              )}

              {!isUndone && onUndo && (
                <div className="min-w-0 border-t border-border pt-3">
                  <div className="mb-2 text-xs font-medium text-foreground">
                    {t('tidy.undoScopeLabel')}
                  </div>
                  <RadioGroup
                    value={scope}
                    onValueChange={(value) => {
                      if (value === 'index_only' || value === 'full') {
                        setScope(value);
                      }
                    }}
                    className="gap-2"
                  >
                    <label
                      htmlFor={scopeIndexId}
                      className={cn(
                        'flex min-w-0 cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2 transition-colors duration-[150ms]',
                        scope === 'index_only'
                          ? 'border-ring bg-secondary/50'
                          : 'border-border hover:bg-secondary/30',
                      )}
                    >
                      <RadioGroupItem
                        id={scopeIndexId}
                        value="index_only"
                        className="mt-0.5 shrink-0"
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block font-medium text-foreground">
                          {t('tidy.scopeIndexOnly')}
                        </span>
                        <span className="mt-0.5 block text-2xs break-words text-muted-foreground">
                          {t('tidy.scopeIndexOnlyDesc')}
                        </span>
                      </span>
                    </label>
                    <label
                      htmlFor={scopeFullId}
                      className={cn(
                        'flex min-w-0 cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2 transition-colors duration-[150ms]',
                        scope === 'full'
                          ? 'border-ring bg-secondary/50'
                          : 'border-border hover:bg-secondary/30',
                      )}
                    >
                      <RadioGroupItem
                        id={scopeFullId}
                        value="full"
                        className="mt-0.5 shrink-0"
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block font-medium text-foreground">
                          {t('tidy.scopeFull')}
                        </span>
                        <span className="mt-0.5 block text-2xs break-words text-muted-foreground">
                          {t('tidy.scopeFullDesc')}
                        </span>
                      </span>
                    </label>
                  </RadioGroup>
                </div>
              )}
            </div>
          )}

          <div className="flex min-w-0 flex-col-reverse gap-2 pt-1 sm:flex-row sm:justify-end">
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setOpen(false);
              }}
            >
              {t('common.close')}
            </Button>
            {!isEmpty && !isUndone && onUndo && (
              <Button
                type="button"
                variant="default"
                disabled={busy}
                onClick={() => {
                  void handleUndo();
                }}
              >
                <RotateCcw aria-hidden className="size-3.5" />
                <span>{busy ? t('tidy.undoing') : t('tidy.undoAction')}</span>
              </Button>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
