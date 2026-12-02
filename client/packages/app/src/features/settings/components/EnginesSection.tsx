import {
  Bot,
  Cpu,
  Loader2,
  RefreshCw,
  Sparkles,
  TerminalSquare,
} from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { queryKeys, useHarnesses, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_ORDER, type HarnessId } from '@/lib/api';
import { HARNESS_UI_META } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

function HarnessIcon({ id }: { id: HarnessId }) {
  if (id === 'claude') return <Sparkles className="size-4 text-primary" />;
  if (id === 'agy') return <Cpu className="size-4 text-bot-cerulean" />;
  if (id === 'codex')
    return <TerminalSquare className="size-4 text-bot-jade" />;
  return <Bot className="size-4 text-bot-iris" />;
}

/** 设置 · 引擎管理：动态消费 `GET /v1/harnesses` 并通过 `POST /v1/harnesses/probe` 刷新探测。 */
export function EnginesSection() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { byId, refetch } = useHarnesses();
  const [checking, setChecking] = useState(false);
  const [checked, setChecked] = useState(false);

  const handleCheckUpdates = async () => {
    if (!shell || checking) return;
    setChecking(true);
    setChecked(false);
    try {
      const probed = await shell.api.probeHarnesses();
      shell.queryClient.setQueryData(queryKeys.harnesses(), probed);
      await refetch();
      setChecked(true);
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setChecking(false);
    }
  };

  return (
    <div className="flex flex-col gap-5 text-sm">
      <h2 className="text-base font-medium text-foreground">
        {t('settings.engines')}
      </h2>

      <div
        role="list"
        aria-label={t('settings.engines')}
        className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-card"
      >
        {HARNESS_ORDER.map((id) => {
          const info = byId.get(id);
          const meta = HARNESS_UI_META[id];
          const isBuiltin = id === 'native';
          const ready = info ? info.installed && info.healthy : isBuiltin;
          const modelCount = info ? info.models.length : 0;

          return (
            <div
              key={id}
              role="listitem"
              className="flex items-center gap-3 px-4 py-3"
            >
              <span
                aria-hidden="true"
                className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted"
              >
                <HarnessIcon id={id} />
              </span>
              <div className="min-w-0 flex-1">
                <div className="font-medium text-foreground">
                  {pick(meta.label)}
                </div>
                <div className="font-mono text-xs text-muted-foreground">
                  {info?.cli_version ??
                    (isBuiltin
                      ? pick({ zh: '内置内核', en: 'Built-in runtime' })
                      : pick({ zh: '未检测到 CLI', en: 'CLI not detected' }))}
                  {modelCount > 0 ? ` · ${modelCount} models` : ''}
                  {info?.upgrade_available && info.latest_version
                    ? ` · ↑ ${info.latest_version}`
                    : ''}
                </div>
              </div>
              <span
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-2xs font-medium',
                  ready
                    ? 'bg-diff-add-bg text-diff-add-fg'
                    : 'bg-muted text-muted-foreground',
                )}
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    'size-1.5 rounded-full',
                    ready ? 'bg-success' : 'bg-muted-foreground/60',
                  )}
                />
                <span>
                  {isBuiltin
                    ? pick({ zh: '内置', en: 'Built-in' })
                    : ready
                      ? pick({ zh: '已就绪', en: 'Ready' })
                      : info?.installed
                        ? pick({ zh: '异常', en: 'Unhealthy' })
                        : pick({ zh: '未安装', en: 'Not installed' })}
                </span>
              </span>
            </div>
          );
        })}
      </div>

      <div className="flex items-center gap-3">
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={checking}
          onClick={() => {
            void handleCheckUpdates();
          }}
        >
          {checking ? (
            <Loader2 className="size-3.5 animate-spin" />
          ) : (
            <RefreshCw className="size-3.5" />
          )}
          <span>{pick({ zh: '重新探测引擎', en: 'Probe engines' })}</span>
        </Button>
        {checked && (
          <span role="status" className="text-xs text-muted-foreground">
            {pick({ zh: '探测完成', en: 'Probe complete' })}
          </span>
        )}
      </div>
    </div>
  );
}
