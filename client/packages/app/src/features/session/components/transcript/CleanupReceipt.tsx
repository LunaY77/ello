import { ChevronRight, Sparkles, TriangleAlert } from 'lucide-react';
import { memo, useId, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface CleanupProcessVerdict {
  label: string;
  terminalId?: string;
  ports?: number[];
  stopped: boolean;
  detail?: string;
}

export interface CleanupReceiptProps {
  processes: readonly CleanupProcessVerdict[];
  onForceKill?: (terminalId: string) => void;
}

/**
 * 自动清场灰字系统回执条（RFC-1D §3.8）：
 * 安静单行灰字回执（可展开看详情）；若存在顽固未退进程，以克制琥珀微点提示并提供一键「强制终止」。
 */
export const CleanupReceipt = memo(function CleanupReceipt({
  processes,
  onForceKill,
}: CleanupReceiptProps) {
  const { pick } = useI18n();
  const [open, setOpen] = useState(false);
  const detailId = useId();

  if (processes.length === 0) return null;

  const stoppedCount = processes.filter((p) => p.stopped).length;
  const stubborn = processes.filter((p) => !p.stopped);
  const freedPorts = Array.from(
    new Set(processes.filter((p) => p.stopped).flatMap((p) => p.ports ?? [])),
  );
  const names = processes
    .map((p) => p.label)
    .filter(Boolean)
    .slice(0, 3)
    .join(' / ');

  const summary =
    stubborn.length > 0
      ? pick({
          zh: `自动清场：已停止 ${stoppedCount} 个进程，仍有 ${stubborn.length} 个未退出`,
          en: `Cleanup: stopped ${stoppedCount} process(es), ${stubborn.length} still running`,
        })
      : freedPorts.length > 0
        ? pick({
            zh: `已自动清场：停止 ${stoppedCount} 个临时进程${names ? `（${names}）` : ''}，释放端口 ${freedPorts.join('、')}`,
            en: `Cleaned up ${stoppedCount} temporary process(es)${names ? ` (${names})` : ''}, freed ports ${freedPorts.join(', ')}`,
          })
        : pick({
            zh: `已自动清场：停止 ${stoppedCount} 个临时进程${names ? `（${names}）` : ''}`,
            en: `Cleaned up ${stoppedCount} temporary process(es)${names ? ` (${names})` : ''}`,
          });

  return (
    <div
      data-testid="cleanup-receipt"
      className="my-1.5 flex flex-col items-center gap-1"
    >
      <div className="flex max-w-full flex-wrap items-center justify-center gap-1.5">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={detailId}
          onClick={() => {
            setOpen((prev) => !prev);
          }}
          className="inline-flex max-w-full cursor-pointer items-center gap-1.5 rounded-full border border-border px-3 py-0.5 text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          {stubborn.length > 0 ? (
            <TriangleAlert
              aria-hidden
              className="size-3 shrink-0 text-warning"
            />
          ) : (
            <Sparkles aria-hidden className="size-3 shrink-0" />
          )}
          <span className="truncate">{summary}</span>
          <ChevronRight
            aria-hidden
            className={cn(
              'size-3 shrink-0 transition-transform duration-[120ms]',
              open && 'rotate-90',
            )}
          />
        </button>

        {stubborn.length > 0 &&
          onForceKill &&
          stubborn.map((item) => {
            const tid = item.terminalId;
            if (!tid) return null;
            return (
              <Button
                key={tid}
                type="button"
                variant="outline"
                size="xs"
                onClick={() => {
                  onForceKill(tid);
                }}
              >
                {pick({ zh: '强制终止', en: 'Force kill' })}
              </Button>
            );
          })}
      </div>

      {open && (
        <div
          id={detailId}
          className="w-full max-w-[520px] rounded-md border border-border bg-muted/50 px-3 py-2 text-2xs text-muted-foreground"
        >
          <ul className="space-y-1">
            {processes.map((item, idx) => (
              <li
                key={item.terminalId ?? `${item.label}-${idx}`}
                className="flex items-center justify-between gap-2"
              >
                <span className="flex items-center gap-1.5 truncate text-foreground">
                  <span
                    aria-hidden
                    className={cn(
                      'size-1.5 shrink-0 rounded-full',
                      item.stopped ? 'bg-success' : 'bg-warning-dot',
                    )}
                  />
                  <span className="truncate font-mono">{item.label}</span>
                </span>
                <span className="shrink-0 font-mono tabular-nums">
                  {item.ports?.length ? `:${item.ports.join(', :')}` : ''}
                  {item.detail ? ` · ${item.detail}` : ''}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
});
