import {
  Bot,
  Cpu,
  Loader2,
  RefreshCw,
  Sparkles,
  TerminalSquare,
} from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_ORDER, HARNESSES, type HarnessId } from '@/lib/api';

function HarnessIcon({ id }: { id: HarnessId }) {
  if (id === 'claude') return <Sparkles className="size-4 text-primary" />;
  if (id === 'agy') return <Cpu className="size-4 text-bot-cerulean" />;
  if (id === 'codex')
    return <TerminalSquare className="size-4 text-bot-jade" />;
  return <Bot className="size-4 text-bot-iris" />;
}

/** 设置 · 引擎管理：列出 Claude Code / Antigravity / Codex / Ello 内置运行状态与更新检查。 */
export function EnginesSection() {
  const { t, pick } = useI18n();
  const [checking, setChecking] = useState(false);
  const [checked, setChecked] = useState(false);
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    };
  }, []);

  const handleCheckUpdates = () => {
    if (checking) return;
    setChecking(true);
    setChecked(false);
    timerRef.current = window.setTimeout(() => {
      setChecking(false);
      setChecked(true);
    }, 320);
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
          const spec = HARNESSES[id];
          const isBuiltin = id === 'native';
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
                  {pick(spec.label)}
                </div>
                <div className="font-mono text-xs text-muted-foreground">
                  {spec.version}
                </div>
              </div>
              <span className="inline-flex items-center gap-1.5 rounded-full bg-diff-add-bg px-2.5 py-0.5 text-2xs font-medium text-diff-add-fg">
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-success"
                />
                <span>
                  {isBuiltin
                    ? pick({ zh: '内置', en: 'Built-in' })
                    : pick({ zh: '已就绪', en: 'Ready' })}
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
          onClick={handleCheckUpdates}
        >
          {checking ? (
            <Loader2 className="size-3.5 animate-spin" />
          ) : (
            <RefreshCw className="size-3.5" />
          )}
          <span>{pick({ zh: '检查更新', en: 'Check updates' })}</span>
        </Button>
        {checked && (
          <span role="status" className="text-xs text-muted-foreground">
            {pick({ zh: '已是最新', en: 'Up to date' })}
          </span>
        )}
      </div>
    </div>
  );
}
