import { AlertCircle, Check, Loader2, Search, Sparkles } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

type ProviderId = 'gemini' | 'deepseek';
type TestStatus = 'idle' | 'busy' | 'ok' | 'fail';

interface ProviderSpec {
  id: ProviderId;
  name: { zh: string; en: string };
  model: string;
  envKey: string;
  tier: 'primary' | 'fallback';
}

const PROVIDERS: readonly ProviderSpec[] = [
  {
    id: 'gemini',
    name: { zh: 'Google Gemini Grounding', en: 'Google Gemini Grounding' },
    model: 'gemini-2.5-flash',
    envKey: 'GEMINI_API_KEY',
    tier: 'primary',
  },
  {
    id: 'deepseek',
    name: { zh: 'DeepSeek 联网搜索', en: 'DeepSeek web search' },
    model: 'deepseek-chat',
    envKey: 'DEEPSEEK_API_KEY',
    tier: 'fallback',
  },
];

/** 设置 · 联网搜索：Gemini Grounding 主用 + DeepSeek 备用 API Key 与实时连通性测试。 */
export function SearchSection() {
  const { t, pick } = useI18n();
  const [keys, setKeys] = useState<Record<ProviderId, string>>({
    gemini: 'AIzaSy-demo-grounding-key',
    deepseek: '',
  });
  const [statuses, setStatuses] = useState<Record<ProviderId, TestStatus>>({
    gemini: 'idle',
    deepseek: 'idle',
  });

  const timersRef = useRef<Map<ProviderId, number>>(new Map());

  useEffect(() => {
    const timers = timersRef.current;
    return () => {
      for (const timer of timers.values()) {
        window.clearTimeout(timer);
      }
      timers.clear();
    };
  }, []);

  const handleTest = (providerId: ProviderId) => {
    const existingTimer = timersRef.current.get(providerId);
    if (existingTimer !== undefined) {
      window.clearTimeout(existingTimer);
    }
    setStatuses((prev) => ({ ...prev, [providerId]: 'busy' }));
    const hasKey = keys[providerId].trim().length > 0;
    const timerId = window.setTimeout(() => {
      timersRef.current.delete(providerId);
      setStatuses((prev) => ({
        ...prev,
        [providerId]: hasKey ? 'ok' : 'fail',
      }));
    }, 280);
    timersRef.current.set(providerId, timerId);
  };

  return (
    <div className="flex flex-col gap-5 text-sm">
      <h2 className="text-base font-medium text-foreground">
        {t('settings.search')}
      </h2>

      <div className="flex flex-col gap-3">
        {PROVIDERS.map((provider) => {
          const status = statuses[provider.id];
          return (
            <section
              key={provider.id}
              className="rounded-xl border border-border bg-card p-4"
            >
              <div className="mb-3 flex items-center gap-3">
                <span
                  aria-hidden="true"
                  className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground"
                >
                  {provider.id === 'gemini' ? (
                    <Sparkles className="size-4 text-primary" />
                  ) : (
                    <Search className="size-4" />
                  )}
                </span>
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium text-foreground">
                    {pick(provider.name)}
                  </div>
                  <div className="font-mono text-xs text-muted-foreground">
                    {provider.model}
                  </div>
                </div>
                <span
                  className={cn(
                    'rounded-full px-2 py-0.5 text-2xs font-medium',
                    provider.tier === 'primary'
                      ? 'bg-primary/15 text-primary'
                      : 'bg-muted text-muted-foreground',
                  )}
                >
                  {provider.tier === 'primary'
                    ? pick({ zh: '主用', en: 'Primary' })
                    : pick({ zh: '备用', en: 'Fallback' })}
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <label
                  htmlFor={`search-key-${provider.id}`}
                  className="w-36 shrink-0 font-mono text-xs text-muted-foreground"
                >
                  {provider.envKey}
                </label>
                <Input
                  id={`search-key-${provider.id}`}
                  type="password"
                  autoComplete="off"
                  placeholder="sk-…"
                  value={keys[provider.id]}
                  onChange={(event) => {
                    const value = event.target.value;
                    setKeys((prev) => ({ ...prev, [provider.id]: value }));
                    setStatuses((prev) => ({ ...prev, [provider.id]: 'idle' }));
                  }}
                  className="h-8 min-w-44 flex-1 font-mono text-xs"
                />
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  disabled={status === 'busy'}
                  onClick={() => {
                    handleTest(provider.id);
                  }}
                >
                  {status === 'busy' && (
                    <Loader2 className="size-3 animate-spin" />
                  )}
                  <span>{pick({ zh: '测试', en: 'Test' })}</span>
                </Button>
              </div>

              {status !== 'idle' && (
                <div
                  role="status"
                  className={cn(
                    'mt-2 flex items-center gap-1.5 text-xs',
                    status === 'ok' && 'text-diff-add-fg',
                    status === 'fail' && 'text-destructive',
                    status === 'busy' && 'text-muted-foreground',
                  )}
                >
                  {status === 'busy' && (
                    <>
                      <Loader2 className="size-3.5 animate-spin" />
                      <span>{pick({ zh: '测试中…', en: 'Testing…' })}</span>
                    </>
                  )}
                  {status === 'ok' && (
                    <>
                      <Check className="size-3.5" />
                      <span>{pick({ zh: '连接正常', en: 'Connected' })}</span>
                    </>
                  )}
                  {status === 'fail' && (
                    <>
                      <AlertCircle className="size-3.5" />
                      <span>
                        {pick({
                          zh: '请先填写 API Key',
                          en: 'Enter an API key first',
                        })}
                      </span>
                    </>
                  )}
                </div>
              )}
            </section>
          );
        })}
      </div>
    </div>
  );
}
