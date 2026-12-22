import { useState } from 'react';

import {
  CollapsibleSettingsList,
  SettingsGroup,
  SettingsInlineError,
  SettingsRow,
  SettingsSectionHeader,
  SettingsStatusBadge,
  WhereToChange,
  type SettingsStatusTone,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { useObservabilityStatus } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Health } from '@/lib/api';
import { isElectronDesktop } from '@/lib/desktop';
import { healthReasons, openReason, type HealthReason } from '@/lib/health';
import { useConnectionPhase, useHealth } from '@/store/connection';
import { getOverlaysActions } from '@/store/overlays';

/** C31 · 服务状态：统一迁入 SettingsGroup，含 3 档中性状态微标、诊断明细超 5 行截断与宽锁重试。 */
export function StatusSection() {
  const { pick } = useI18n();
  const health = useHealth();
  const phase = useConnectionPhase();
  const {
    data: obs,
    isError: obsError,
    refetch: refetchObs,
  } = useObservabilityStatus(phase === 'live');
  const [retryingObs, setRetryingObs] = useState(false);

  const handleRetryObs = async () => {
    if (retryingObs) return;
    setRetryingObs(true);
    try {
      await refetchObs();
    } finally {
      setRetryingObs(false);
    }
  };

  const reasons = health ? healthReasons(health) : [];

  const verdictTone: SettingsStatusTone = !health
    ? phase === 'live'
      ? 'neutral'
      : 'error'
    : health.status === 'ok'
      ? 'ready'
      : 'error';
  const verdictLabel = !health
    ? phase === 'live'
      ? pick({ zh: '读取中', en: 'Loading' })
      : pick({ zh: '未连接', en: 'Offline' })
    : health.status === 'ok'
      ? pick({ zh: '一切正常', en: 'Healthy' })
      : health.status === 'draining'
        ? pick({ zh: '服务正在停止', en: 'Draining' })
        : pick({ zh: '服务异常', en: 'Degraded' });

  const langfuseUrl =
    obs?.langfuse_base_url ?? health?.observability.langfuse_base_url ?? null;

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: '服务状态', en: 'Service status' })}
        description={pick({
          zh: 'Ello 控制面运行状态、活跃任务计数与可观测性导出健康度。',
          en: 'Control-plane health, active runs, and observability export telemetry.',
        })}
      />

      {!health ? (
        <SettingsGroup title={pick({ zh: '连接诊断', en: 'Diagnostics' })}>
          <SettingsRow
            title={
              phase === 'live'
                ? pick({
                    zh: '正在读取服务状态…',
                    en: 'Loading service status…',
                  })
                : pick({
                    zh: '现在没有连上服务，读不到它的状态。',
                    en: 'Not connected to the service; status is unavailable.',
                  })
            }
            control={
              <SettingsStatusBadge tone={verdictTone}>
                {verdictLabel}
              </SettingsStatusBadge>
            }
          />
        </SettingsGroup>
      ) : (
        <>
          <SettingsGroup title={pick({ zh: '整体健康度', en: 'Health' })}>
            <SettingsRow
              title={pick({ zh: '控制面状态', en: 'Control plane' })}
              description={
                health.status === 'ok'
                  ? pick({
                      zh: '所有核心检查项均通过。',
                      en: 'All core health checks are passing.',
                    })
                  : reasons.length === 0
                    ? pick({
                        zh: '服务报告了异常，但没有说明是哪一项。',
                        en: 'The server reported a degraded state without detailed reasons.',
                      })
                    : pick({
                        zh: `检测到 ${reasons.length} 项需要关注的诊断异常。`,
                        en: `${reasons.length} diagnostic issues require attention.`,
                      })
              }
              control={
                <SettingsStatusBadge tone={verdictTone}>
                  {verdictLabel}
                </SettingsStatusBadge>
              }
            />
          </SettingsGroup>

          {health.status !== 'ok' && (
            <DiagnosticReasonsSection reasons={reasons} />
          )}

          <SettingsGroup title={pick({ zh: '运行指标', en: 'Metrics' })}>
            <SettingsRow
              title={pick({ zh: '版本', en: 'Version' })}
              control={
                <span className="max-w-full min-w-0 font-mono text-[12px] [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
                  {health.version}
                </span>
              }
            />
            <SettingsRow
              title={pick({ zh: 'API 协议', en: 'API schema' })}
              control={
                <span className="font-mono text-[12px] text-foreground tabular-nums">
                  v{health.api_schema_version}
                </span>
              }
            />
            <SettingsRow
              title={pick({ zh: '数据库', en: 'Database' })}
              control={
                <SettingsStatusBadge tone={health.db_ok ? 'ready' : 'error'}>
                  {health.db_ok
                    ? pick({ zh: '正常 (WAL)', en: 'Healthy (WAL)' })
                    : pick({ zh: '异常', en: 'Error' })}
                </SettingsStatusBadge>
              }
            />
            <SettingsRow
              title={pick({ zh: '进行中的任务', en: 'Active runs' })}
              control={
                <span className="font-mono text-[13px] font-medium text-foreground tabular-nums">
                  {health.active_runs}
                </span>
              }
            />
            <SettingsRow
              title={pick({ zh: '在线连接器', en: 'Connected connectors' })}
              control={
                <span className="font-mono text-[13px] font-medium text-foreground tabular-nums">
                  {health.connectors_connected}
                </span>
              }
            />
            <SettingsRow
              title={pick({ zh: '桌面 Host', en: 'Desktop host' })}
              control={
                <SettingsStatusBadge
                  tone={health.desktop_host_online ? 'ready' : 'neutral'}
                >
                  {health.desktop_host_online
                    ? pick({ zh: '在线', en: 'Online' })
                    : isElectronDesktop()
                      ? pick({
                          zh: 'Electron 桌面壳已运行 · 远端 Host Bridge 未连接',
                          en: 'Electron desktop active · Host Bridge disconnected',
                        })
                      : pick({ zh: '纯 Web 模式', en: 'Web mode' })}
                </SettingsStatusBadge>
              }
            />
            <SettingsRow
              title={pick({ zh: '可观测性导出', en: 'Observability export' })}
              control={
                <span className="max-w-full min-w-0 font-mono text-[12px] [overflow-wrap:anywhere] text-foreground tabular-nums sm:max-w-[360px] sm:text-right">
                  {obs
                    ? `${obs.exporter} (${obs.export_health.exported_spans} spans / ${obs.export_health.failed_exports} failed)`
                    : `${health.observability.exporter} (${health.observability.exported_spans} spans)`}
                </span>
              }
            />
            {langfuseUrl && (
              <SettingsRow
                title={pick({ zh: 'Langfuse 端点', en: 'Langfuse endpoint' })}
                control={
                  <span className="max-w-full min-w-0 font-mono text-[12px] [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
                    {langfuseUrl}
                  </span>
                }
              />
            )}
          </SettingsGroup>

          {obsError && (
            <SettingsGroup
              title={pick({ zh: '可观测性查询失败', en: 'Telemetry error' })}
            >
              <SettingsInlineError
                message={pick({
                  zh: '读取可观测性详情失败。',
                  en: 'Failed to fetch observability details.',
                })}
                retrying={retryingObs}
                retryLabel={pick({ zh: '重试', en: 'Retry' })}
                onRetry={() => {
                  void handleRetryObs();
                }}
              />
            </SettingsGroup>
          )}
        </>
      )}

      <WhereToChange>
        {pick({
          zh: '服务引导与可观测性配置由当前连接的控制面服务端统一托管。',
          en: 'Bootstrap and observability settings are managed by the connected control-plane server.',
        })}
      </WhereToChange>
    </div>
  );
}

function DiagnosticReasonsSection({
  reasons,
}: {
  reasons: readonly HealthReason[];
}) {
  const { pick } = useI18n();

  return (
    <section
      aria-label={pick({ zh: '异常项', en: 'Issues' })}
      className="flex flex-col"
    >
      <SettingsGroup
        title={
          <span className="inline-flex items-center gap-1.5">
            <span>{pick({ zh: '异常项', en: 'Issues' })}</span>
            <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
              {reasons.length}
            </span>
          </span>
        }
      >
        {reasons.length > 0 ? (
          <CollapsibleSettingsList
            items={reasons}
            limit={5}
            ariaLabel={pick({ zh: '异常诊断明细', en: 'Diagnostic issues' })}
            testIdPrefix="status-reasons"
            getKey={(reason) => reason.id}
            expandLabel={(remaining) =>
              pick({
                zh: `展开其余 ${remaining} 项`,
                en: `Show ${remaining} more`,
              })
            }
            collapseLabel={pick({ zh: '收起', en: 'Show less' })}
            renderItem={(reason) => (
              <div className="flex flex-col gap-1.5 px-4 py-3 text-[12px]">
                <div className="flex items-center justify-between gap-2">
                  <p className="font-medium text-foreground">{reason.short}</p>
                  <SettingsStatusBadge tone="error">
                    {pick({ zh: '异常', en: 'Issue' })}
                  </SettingsStatusBadge>
                </div>
                <p className="[overflow-wrap:anywhere] text-foreground/90">
                  {reason.detail}
                </p>
                <p className="text-[11px] text-muted-foreground">
                  {reason.todo}
                </p>
                {!(
                  reason.target.kind === 'settings' &&
                  reason.target.tab === 'status'
                ) && (
                  <div className="pt-0.5">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={() => {
                        const overlays = getOverlaysActions();
                        openReason(reason.target, {
                          openSettings: overlays.openSettings,
                          closeDialogs: () => {
                            overlays.openDialog(null);
                          },
                        });
                      }}
                    >
                      {reason.target.kind === 'messages'
                        ? pick({ zh: '去主页', en: 'Go home' })
                        : pick({ zh: '去模型配置', en: 'Open models' })}
                    </Button>
                  </div>
                )}
              </div>
            )}
          />
        ) : (
          <div className="px-4 py-3 text-[12px] text-muted-foreground">
            {pick({
              zh: '服务报告了异常，但没有说明是哪一项。',
              en: 'No detailed diagnostic reasons were reported.',
            })}
          </div>
        )}
      </SettingsGroup>
    </section>
  );
}

export type { Health };
