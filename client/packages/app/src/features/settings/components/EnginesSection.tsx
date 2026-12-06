import { Bot, Cpu, RefreshCw, Sparkles, TerminalSquare } from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  SettingsGroup,
  SettingsInlineError,
  SettingsSectionHeader,
  SettingsStatusBadge,
  type SettingsStatusTone,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { queryKeys, useHarnesses, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_ORDER, type HarnessId } from '@/lib/api';
import { HARNESS_UI_META } from '@/lib/composer';
import { describeError } from '@/lib/errors';

function HarnessIcon({ id }: { id: HarnessId }) {
  if (id === 'claude')
    return <Sparkles className="size-4 text-muted-foreground" />;
  if (id === 'agy') return <Cpu className="size-4 text-muted-foreground" />;
  if (id === 'codex')
    return <TerminalSquare className="size-4 text-muted-foreground" />;
  return <Bot className="size-4 text-muted-foreground" />;
}

/** C31 · 引擎管理：统一迁入 SettingsGroup，动态消费 `GET /v1/harnesses` 并支持 `POST /v1/harnesses/probe` 探测与宽锁重试。 */
export function EnginesSection() {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { byId, isError, refetch } = useHarnesses();
  const { query, sectionMatched } = useSettingsSearch();
  const [checking, setChecking] = useState(false);
  const [checked, setChecked] = useState(false);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [retryingLoad, setRetryingLoad] = useState(false);

  const handleCheckUpdates = async () => {
    if (!shell || checking) return;
    setChecking(true);
    setChecked(false);
    setProbeError(null);
    try {
      const probed = await shell.api.probeHarnesses();
      shell.queryClient.setQueryData(queryKeys.harnesses(), probed);
      await refetch();
      setChecked(true);
    } catch (error) {
      const message = describeError(error).text;
      setProbeError(message);
      toast.error(message);
    } finally {
      setChecking(false);
    }
  };

  const handleRetryLoad = async () => {
    if (retryingLoad) return;
    setRetryingLoad(true);
    try {
      await refetch();
    } finally {
      setRetryingLoad(false);
    }
  };

  const visibleHarnesses =
    query.trim().length > 0 && !sectionMatched
      ? HARNESS_ORDER.filter((id) => {
          const info = byId.get(id);
          const meta = HARNESS_UI_META[id];
          return matchesSettingsQuery(
            query,
            id,
            meta.label.zh,
            meta.label.en,
            info?.cli_version,
            'engines harness cli 引擎',
          );
        })
      : HARNESS_ORDER;

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={t('settings.engines')}
        description={pick({
          zh: '查看本机可用的推理引擎与 CLI 运行时状态，按需重新探测可用模型。',
          en: 'Inspect available execution harnesses and local CLI runtimes, or re-probe installed models.',
        })}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            loading={checking}
            onClick={() => {
              void handleCheckUpdates();
            }}
          >
            <RefreshCw aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '重新探测引擎', en: 'Probe engines' })}</span>
          </Button>
        }
      />

      {isError && (
        <SettingsGroup title={pick({ zh: '读取失败', en: 'Load failed' })}>
          <SettingsInlineError
            message={pick({
              zh: '读取引擎列表失败。',
              en: 'Failed to load engine list.',
            })}
            retrying={retryingLoad}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void handleRetryLoad();
            }}
          />
        </SettingsGroup>
      )}

      {probeError && (
        <SettingsGroup title={pick({ zh: '探测异常', en: 'Probe error' })}>
          <SettingsInlineError
            message={pick({
              zh: '重新探测引擎失败',
              en: 'Engine probe failed',
            })}
            detail={probeError}
            retrying={checking}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void handleCheckUpdates();
            }}
          />
        </SettingsGroup>
      )}

      <SettingsGroup
        title={pick({ zh: '已注册引擎', en: 'Registered engines' })}
        actions={
          checked ? (
            <span
              role="status"
              className="text-[11px] font-medium text-muted-foreground"
            >
              {pick({ zh: '探测完成', en: 'Probe complete' })}
            </span>
          ) : undefined
        }
      >
        {visibleHarnesses.length > 0 ? (
          <ul
            aria-label={t('settings.engines')}
            className="divide-y divide-border/70"
          >
            {visibleHarnesses.map((id) => {
              const info = byId.get(id);
              const meta = HARNESS_UI_META[id];
              const isBuiltin = id === 'native';
              const unhealthy = Boolean(
                info && info.installed && !info.healthy,
              );
              const ready = isBuiltin
                ? !unhealthy
                : Boolean(info && info.installed && info.healthy);
              const modelCount = info ? info.models.length : 0;

              const badgeTone: SettingsStatusTone = unhealthy
                ? 'error'
                : ready
                  ? 'ready'
                  : 'neutral';
              const badgeLabel = unhealthy
                ? pick({ zh: '异常', en: 'Unhealthy' })
                : isBuiltin
                  ? pick({ zh: '已就绪 · 内置', en: 'Ready · Built-in' })
                  : ready
                    ? pick({ zh: '已就绪', en: 'Ready' })
                    : pick({ zh: '未配置', en: 'Not installed' });

              return (
                <li
                  key={id}
                  className="flex min-h-[52px] items-center justify-between gap-3 px-4 py-2.5"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <span
                      aria-hidden="true"
                      className="flex size-7 shrink-0 items-center justify-center rounded-[6px] border border-border bg-muted/40"
                    >
                      <HarnessIcon id={id} />
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-[13px] font-medium text-foreground">
                        {pick(meta.label)}
                      </div>
                      <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
                        {info?.cli_version ??
                          (isBuiltin
                            ? pick({ zh: '内置内核', en: 'Built-in runtime' })
                            : pick({
                                zh: '未检测到 CLI',
                                en: 'CLI not detected',
                              }))}
                        {modelCount > 0 ? ` · ${modelCount} models` : ''}
                        {info?.upgrade_available && info.latest_version
                          ? ` · ↑ ${info.latest_version}`
                          : ''}
                      </div>
                    </div>
                  </div>
                  <SettingsStatusBadge tone={badgeTone}>
                    {badgeLabel}
                  </SettingsStatusBadge>
                </li>
              );
            })}
          </ul>
        ) : null}
      </SettingsGroup>
    </div>
  );
}
