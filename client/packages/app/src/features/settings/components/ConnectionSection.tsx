import { ChevronDown, ChevronRight } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import { AddDeviceModal } from './AddDeviceModal';
import { DevicesPanel } from './DevicesPanel';
import {
  CollapsibleSettingsList,
  SettingsGroup,
  SettingsInlineError,
  SettingsRow,
  SettingsSectionHeader,
  SettingsStatusBadge,
  type SettingsStatusTone,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  useConnection,
  useObservabilityStatus,
  type HostVisualStatus,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  DesktopHostInfo,
  DeviceView,
  Health,
  PairingCodeResponse,
} from '@/lib/api';
import {
  HOST_HEALTHZ_TIMEOUT_MS,
  probeHostHealthz,
} from '@/lib/api/domains/system';
import { isElectronDesktop } from '@/lib/desktop';
import { healthReasons, openReason, type HealthReason } from '@/lib/health';
import { useConnectionPhase, useHealth } from '@/store/connection';
import { getOverlaysActions } from '@/store/overlays';
import {
  deriveDefaultHostName,
  HOST_PROFILE_ID_LOCAL,
  useActiveHostProfile,
  useHostProfiles,
  type SavedHostProfile,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

function formatHostPort(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    return parsed.host || rawUrl;
  } catch {
    return rawUrl;
  }
}

function dotClass(status: HostVisualStatus): string {
  if (status === 'live') return 'bg-[var(--success)]';
  if (status === 'connecting' || status === 'probing') {
    return 'bg-[var(--input)]';
  }
  return 'bg-[var(--destructive)]';
}

export interface ConnectionSectionProps {
  /** 仅用于 Storybook/测试覆盖已配对设备清单。 */
  devicesOverride?: readonly DeviceView[];
  /** 仅用于 Storybook/测试覆盖在线执行宿主清单。 */
  hostsOverride?: readonly DesktopHostInfo[];
  /** 仅用于 Storybook/测试覆盖已保存主机列表。 */
  profilesOverride?: readonly SavedHostProfile[];
  /** 仅用于 Storybook/测试覆盖当前本机 `device_id`。 */
  currentDeviceIdOverride?: string | null;
  /** 仅用于 Storybook/测试覆盖每个主机状态圆点。 */
  statusByProfileId?: Readonly<Record<string, HostVisualStatus>>;
  /** 仅用于测试注入自定义 `/healthz` 探测 `fetch`。 */
  probeFetchOverride?: typeof fetch;
  /** 仅用于 Storybook/测试固定相对时间基准毫秒戳。 */
  nowMsOverride?: number;
  /** 仅用于 Storybook 默认打开「添加设备」弹窗。 */
  defaultAddDeviceOpen?: boolean;
  /** 仅用于 Storybook 注入静态配对码。 */
  initialCodeOverride?: PairingCodeResponse | null;
  /** 仅用于 Storybook 锁定倒计时秒数。 */
  remainingSecondsOverride?: number;
  /** 默认展开服务诊断面板（如从诊断提醒跳转进入时）。 */
  defaultDiagnosticsExpanded?: boolean;
}

/**
 * `Settings → 连接与诊断`：
 * - 页面标题下方零灰色副标题，全部分组零控件下方灰色解释段落；
 * - 三大分组：`当前主脑`（含默认折叠的服务健康与诊断指标，异常时自动展开高亮）、
 *   `已配对设备与执行节点`（`+ 添加设备` 弹窗）、`已保存主机`（一键 `切换`）。
 */
export function ConnectionSection({
  devicesOverride,
  hostsOverride,
  profilesOverride,
  currentDeviceIdOverride,
  statusByProfileId,
  probeFetchOverride,
  nowMsOverride,
  defaultAddDeviceOpen = false,
  initialCodeOverride,
  remainingSecondsOverride,
  defaultDiagnosticsExpanded = false,
}: ConnectionSectionProps) {
  const { locale, pick } = useI18n();
  const { boot, switchProfile, openAddHost, disconnect } = useConnection();
  const health = useHealth();
  const phase = useConnectionPhase();
  const storedProfiles = useHostProfiles();
  const activeProfile = useActiveHostProfile();
  const { query, sectionMatched } = useSettingsSearch();

  const [addDeviceOpen, setAddDeviceOpen] = useState(defaultAddDeviceOpen);
  const [probedStatusById, setProbedStatusById] = useState<
    Readonly<Record<string, HostVisualStatus>>
  >({});
  const [diagToggleOverride, setDiagToggleOverride] = useState<boolean | null>(
    defaultDiagnosticsExpanded ? true : null,
  );
  const [retryingObs, setRetryingObs] = useState(false);

  useEffect(() => {
    if (defaultDiagnosticsExpanded) {
      setDiagToggleOverride(true);
    }
  }, [defaultDiagnosticsExpanded]);

  const {
    data: obs,
    isError: obsError,
    refetch: refetchObs,
  } = useObservabilityStatus(phase === 'live');

  const reasons = useMemo(
    () => (health ? healthReasons(health) : []),
    [health],
  );
  const hasDiagnosticIssue =
    phase !== 'live' || (health !== null && health.status !== 'ok') || obsError;
  const searchMatchesDiagnostics =
    query.trim().length > 0 &&
    !sectionMatched &&
    matchesSettingsQuery(
      query,
      'status health diagnostics wal db sqlite observability langfuse version active runs 服务状态 健康 诊断 数据库 版本 可观测性',
    );
  const diagnosticsOpen =
    diagToggleOverride !== null
      ? diagToggleOverride
      : hasDiagnosticIssue || searchMatchesDiagnostics;

  const profiles = useMemo<readonly SavedHostProfile[]>(() => {
    if (profilesOverride) return profilesOverride;
    if (storedProfiles.length > 0) return storedProfiles;
    if (boot.kind === 'ready') {
      const conn = boot.connection;
      return [
        {
          id:
            conn.profileId ??
            (conn.source === 'local' ? HOST_PROFILE_ID_LOCAL : 'host_active'),
          name:
            conn.name ??
            deriveDefaultHostName(conn.source, conn.baseUrl, locale),
          source: conn.source,
          baseUrl: conn.baseUrl,
          ...(conn.deviceId ? { deviceId: conn.deviceId } : {}),
        },
      ];
    }
    return [];
  }, [boot, locale, profilesOverride, storedProfiles]);

  const resolvedActiveHostId =
    boot.kind === 'ready'
      ? (activeProfile?.id ??
        boot.connection.profileId ??
        profiles[0]?.id ??
        HOST_PROFILE_ID_LOCAL)
      : null;

  useEffect(() => {
    if (boot.kind !== 'ready' || !resolvedActiveHostId) return;
    const targets = profiles.filter(
      (p) =>
        p.id !== resolvedActiveHostId &&
        statusByProfileId?.[p.id] === undefined,
    );
    if (targets.length === 0) return;

    const controller = new AbortController();
    setProbedStatusById((prev) => {
      const next: Record<string, HostVisualStatus> = { ...prev };
      for (const target of targets) {
        next[target.id] = 'probing';
      }
      return next;
    });

    for (const target of targets) {
      void probeHostHealthz(target.baseUrl, {
        timeoutMs: HOST_HEALTHZ_TIMEOUT_MS,
        signal: controller.signal,
        fetchFn: probeFetchOverride,
      }).then((ok) => {
        if (controller.signal.aborted) return;
        setProbedStatusById((prev) => ({
          ...prev,
          [target.id]: ok ? 'live' : 'offline',
        }));
      });
    }

    return () => {
      controller.abort();
    };
  }, [
    boot.kind,
    probeFetchOverride,
    profiles,
    resolvedActiveHostId,
    statusByProfileId,
  ]);

  const handleRetryObs = async () => {
    if (retryingObs) return;
    setRetryingObs(true);
    try {
      await refetchObs();
    } finally {
      setRetryingObs(false);
    }
  };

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

  const diagnosticsPanel = (
    <div
      data-testid="connection-diagnostics-block"
      data-issue={hasDiagnosticIssue ? 'true' : 'false'}
      className={cn(hasDiagnosticIssue && 'bg-destructive/[0.04]')}
    >
      <button
        type="button"
        aria-expanded={diagnosticsOpen}
        data-testid="connection-diagnostics-toggle"
        onClick={() => {
          setDiagToggleOverride(!diagnosticsOpen);
        }}
        className="flex min-h-[44px] w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-ring"
      >
        <span className="flex min-w-0 items-center gap-2 text-sm font-medium text-foreground">
          {diagnosticsOpen ? (
            <ChevronDown
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          ) : (
            <ChevronRight
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          )}
          <span>
            {pick({ zh: '服务健康与诊断', en: 'Health & diagnostics' })}
          </span>
        </span>
        <SettingsStatusBadge tone={verdictTone}>
          {verdictLabel}
          {reasons.length > 0 ? ` · ${reasons.length}` : ''}
        </SettingsStatusBadge>
      </button>

      {diagnosticsOpen && (
        <div
          data-testid="connection-diagnostics-panel"
          className="divide-y divide-border/60 border-t border-border/60 bg-muted/20"
        >
          {!health ? (
            <SettingsRow
              title={
                phase === 'live'
                  ? pick({
                      zh: '正在读取服务状态…',
                      en: 'Loading service status…',
                    })
                  : pick({
                      zh: '当前未连接到服务',
                      en: 'Not connected to the service',
                    })
              }
              control={
                <SettingsStatusBadge tone={verdictTone}>
                  {verdictLabel}
                </SettingsStatusBadge>
              }
            />
          ) : (
            <>
              {health.status !== 'ok' && (
                <DiagnosticReasonsBlock reasons={reasons} />
              )}

              <SettingsRow
                title={pick({ zh: '版本', en: 'Version' })}
                control={
                  <span className="max-w-full min-w-0 font-mono text-xs [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
                    {health.version}
                  </span>
                }
              />
              <SettingsRow
                title={pick({ zh: 'API 协议', en: 'API schema' })}
                control={
                  <span className="font-mono text-xs text-foreground tabular-nums">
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
                  <span className="font-mono text-sm font-medium text-foreground tabular-nums">
                    {health.active_runs}
                  </span>
                }
              />
              <SettingsRow
                title={pick({ zh: '在线连接器', en: 'Connected connectors' })}
                control={
                  <span className="font-mono text-sm font-medium text-foreground tabular-nums">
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
                  <span className="max-w-full min-w-0 font-mono text-xs [overflow-wrap:anywhere] text-foreground tabular-nums sm:max-w-[360px] sm:text-right">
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
                    <span className="max-w-full min-w-0 font-mono text-xs [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
                      {langfuseUrl}
                    </span>
                  }
                />
              )}
              {obsError && (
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
              )}
            </>
          )}
        </div>
      )}
    </div>
  );

  if (boot.kind === 'loading') {
    return (
      <div className="flex flex-col gap-4">
        <SettingsSectionHeader
          title={pick({ zh: '连接与诊断', en: 'Connection & Diagnostics' })}
        />
        <SettingsGroup title={pick({ zh: '当前主脑', en: 'Active host' })}>
          <div className="flex flex-col gap-2.5 p-4" aria-busy="true">
            <Skeleton className="h-4 w-44" />
            <Skeleton className="h-4 w-64" />
          </div>
          {diagnosticsPanel}
        </SettingsGroup>
      </div>
    );
  }

  if (boot.kind !== 'ready') {
    return (
      <div className="flex flex-col gap-4">
        <SettingsSectionHeader
          title={pick({ zh: '连接与诊断', en: 'Connection & Diagnostics' })}
        />
        <SettingsGroup title={pick({ zh: '当前主脑', en: 'Active host' })}>
          <SettingsRow
            title={pick({ zh: '连接状态', en: 'State' })}
            control={
              <span className="inline-flex h-[22px] items-center gap-1.5 rounded-[var(--radius-xs)] bg-muted px-2 text-2xs font-medium text-muted-foreground">
                <span
                  aria-hidden="true"
                  className="size-[7px] shrink-0 rounded-full bg-[var(--input)]"
                />
                <span>{pick({ zh: '未连接', en: 'Disconnected' })}</span>
              </span>
            }
          />
          {diagnosticsPanel}
        </SettingsGroup>
      </div>
    );
  }

  const { connection } = boot;
  const activeHostId =
    activeProfile?.id ??
    connection.profileId ??
    profiles[0]?.id ??
    HOST_PROFILE_ID_LOCAL;
  const activeHostName =
    activeProfile?.name ??
    connection.name ??
    deriveDefaultHostName(connection.source, connection.baseUrl, locale);
  const currentDeviceId =
    currentDeviceIdOverride !== undefined
      ? currentDeviceIdOverride
      : (activeProfile?.deviceId ?? connection.deviceId ?? null);

  const activeStatus: HostVisualStatus =
    phase === 'live' && (!health || health.status === 'ok')
      ? 'live'
      : phase === 'connecting'
        ? 'connecting'
        : 'offline';

  const activeStatusLabel =
    activeStatus === 'live'
      ? pick({ zh: '在线', en: 'Online' })
      : activeStatus === 'connecting'
        ? pick({ zh: '连接中', en: 'Connecting' })
        : pick({ zh: '离线', en: 'Offline' });

  const credentialSourceLabel =
    connection.source === 'paired'
      ? pick({ zh: '设备令牌', en: 'Device token' })
      : connection.source === 'local'
        ? pick({ zh: '本机服务', en: 'Local token' })
        : pick({ zh: '手动令牌', en: 'Manual token' });

  const handleOpenAddHost = () => {
    if (openAddHost) {
      openAddHost();
    } else {
      void disconnect(false);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <SettingsSectionHeader
        title={pick({ zh: '连接与诊断', en: 'Connection & Diagnostics' })}
      />

      {/* 分组 1：当前主脑（含可折叠服务健康与诊断指标） */}
      <SettingsGroup
        title={pick({ zh: '当前主脑', en: 'Active host' })}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="connection-add-host-btn"
            onClick={handleOpenAddHost}
            className="h-7 rounded-[var(--radius-sm)] px-2.5 text-xs"
          >
            {pick({ zh: '添加主机', en: 'Add host' })}
          </Button>
        }
      >
        <SettingsRow
          title={pick({ zh: '主脑名称', en: 'Host name' })}
          control={
            <div className="flex items-center gap-2">
              <span className="truncate text-sm font-medium text-foreground">
                {activeHostName}
              </span>
              <span
                data-testid="connection-active-status"
                className="inline-flex h-[22px] shrink-0 items-center gap-1.5 rounded-[var(--radius-xs)] bg-muted px-2 text-2xs font-medium text-foreground"
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    'size-[7px] shrink-0 rounded-full',
                    dotClass(activeStatus),
                  )}
                />
                <span>{activeStatusLabel}</span>
              </span>
            </div>
          }
        />
        <SettingsRow
          title={pick({ zh: '服务地址', en: 'Endpoint' })}
          control={
            <span className="max-w-full min-w-0 text-left font-mono text-xs [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
              {connection.baseUrl}
            </span>
          }
        />
        <SettingsRow
          title={pick({ zh: '凭据来源', en: 'Credential' })}
          control={
            <div className="flex items-center gap-2">
              <span className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-border bg-secondary px-1.5 text-2xs font-medium text-muted-foreground">
                {credentialSourceLabel}
              </span>
              {currentDeviceId && (
                <span className="font-mono text-2xs text-muted-foreground">
                  {currentDeviceId}
                </span>
              )}
            </div>
          }
        />
        {diagnosticsPanel}
      </SettingsGroup>

      {/* 分组 2：已配对设备与执行节点 */}
      <DevicesPanel
        onAddDevice={() => {
          setAddDeviceOpen(true);
        }}
        devicesOverride={devicesOverride}
        hostsOverride={hostsOverride}
        currentDeviceIdOverride={currentDeviceId}
        nowMsOverride={nowMsOverride}
      />

      {/* 分组 3：已保存主机 */}
      <SettingsGroup title={pick({ zh: '已保存主机', en: 'Saved hosts' })}>
        <ul
          aria-label={pick({ zh: '已保存主机', en: 'Saved hosts' })}
          className="divide-y divide-border/70"
        >
          {profiles.map((profile) => {
            const isCurrent = profile.id === activeHostId;
            const rowStatus: HostVisualStatus =
              statusByProfileId?.[profile.id] ??
              (isCurrent
                ? activeStatus
                : (probedStatusById[profile.id] ?? 'probing'));
            const rowStatusLabel =
              rowStatus === 'live'
                ? pick({ zh: '在线', en: 'Online' })
                : rowStatus === 'probing'
                  ? pick({ zh: '探测中', en: 'Probing' })
                  : rowStatus === 'connecting'
                    ? pick({ zh: '连接中', en: 'Connecting' })
                    : pick({ zh: '离线', en: 'Offline' });
            return (
              <li
                key={profile.id}
                data-testid={`saved-host-row-${profile.id}`}
                className="flex h-[44px] items-center justify-between gap-3 px-4 transition-colors hover:bg-accent/45"
              >
                <div className="flex min-w-0 flex-1 items-center gap-[9px]">
                  <span
                    aria-hidden="true"
                    data-host-status={rowStatus}
                    className={cn(
                      'size-[7px] shrink-0 rounded-full',
                      dotClass(rowStatus),
                    )}
                  />
                  <span className="truncate text-sm font-medium text-foreground">
                    {profile.name}
                  </span>
                  <span className="truncate font-mono text-2xs text-muted-foreground">
                    {formatHostPort(profile.baseUrl)}
                  </span>
                </div>

                <div className="flex shrink-0 items-center gap-2">
                  <span
                    className={cn(
                      'text-2xs',
                      rowStatus === 'offline'
                        ? 'text-[var(--destructive)]'
                        : 'text-muted-foreground',
                    )}
                  >
                    {rowStatusLabel}
                  </span>
                  {isCurrent ? (
                    <span
                      data-testid={`saved-host-current-${profile.id}`}
                      className="inline-flex h-5 items-center rounded-[var(--radius-xs)] border border-border bg-accent px-1.5 text-2xs font-medium text-foreground"
                    >
                      {pick({ zh: '当前', en: 'Current' })}
                    </span>
                  ) : (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      data-testid={`saved-host-switch-${profile.id}`}
                      onClick={() => {
                        if (switchProfile) {
                          void switchProfile(profile);
                        }
                      }}
                      className="h-6 rounded-[var(--radius-xs)] px-2.5 text-xs"
                    >
                      {pick({ zh: '切换', en: 'Switch' })}
                    </Button>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
      </SettingsGroup>

      {/* 「添加设备」QR 配对码弹窗 */}
      <AddDeviceModal
        open={addDeviceOpen}
        onOpenChange={setAddDeviceOpen}
        initialCodeOverride={initialCodeOverride}
        remainingSecondsOverride={remainingSecondsOverride}
      />
    </div>
  );
}

function DiagnosticReasonsBlock({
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
            <div className="flex flex-col gap-1.5 px-4 py-3 text-xs">
              <div className="flex items-center justify-between gap-2">
                <p className="font-medium text-foreground">{reason.short}</p>
                <SettingsStatusBadge tone="error">
                  {pick({ zh: '异常', en: 'Issue' })}
                </SettingsStatusBadge>
              </div>
              <p className="[overflow-wrap:anywhere] text-foreground/90">
                {reason.detail}
              </p>
              <p className="text-2xs text-muted-foreground">{reason.todo}</p>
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
                      : pick({ zh: '去引擎与模型', en: 'Open engines' })}
                  </Button>
                </div>
              )}
            </div>
          )}
        />
      ) : (
        <div className="px-4 py-3 text-xs text-muted-foreground">
          {pick({
            zh: '服务报告了异常，但未返回具体原因。',
            en: 'No detailed diagnostic reasons were reported.',
          })}
        </div>
      )}
    </section>
  );
}

export type { Health };
