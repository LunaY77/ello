import { useEffect, useMemo, useState } from 'react';

import { AddDeviceModal } from './AddDeviceModal';
import { DevicesPanel } from './DevicesPanel';
import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { useConnection, type HostVisualStatus } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  DesktopHostInfo,
  DeviceView,
  PairingCodeResponse,
} from '@/lib/api';
import {
  HOST_HEALTHZ_TIMEOUT_MS,
  probeHostHealthz,
} from '@/lib/api/domains/system';
import { useConnectionPhase, useHealth } from '@/store/connection';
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
}

/**
 * `Settings → 服务连接`。
 * - 页面标题下方零灰色副标题，全部分组严格零控件下方灰色解释段落；
 * - 三大分组：`当前主脑`（右上角 `添加主机`）、`已配对设备与执行节点`（`+ 添加设备` 弹窗）、`已保存主机`（一键 `切换`）。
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
}: ConnectionSectionProps) {
  const { locale, pick } = useI18n();
  const { boot, switchProfile, openAddHost, disconnect } = useConnection();
  const health = useHealth();
  const phase = useConnectionPhase();
  const storedProfiles = useHostProfiles();
  const activeProfile = useActiveHostProfile();
  const [addDeviceOpen, setAddDeviceOpen] = useState(defaultAddDeviceOpen);
  const [probedStatusById, setProbedStatusById] = useState<
    Readonly<Record<string, HostVisualStatus>>
  >({});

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

  // 进入连接设置页时对所有非当前激活且未由外部覆盖的主机并发轻探 GET /healthz（1.5s 超时）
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

  if (boot.kind === 'loading') {
    return (
      <div className="flex flex-col gap-4">
        <SettingsSectionHeader
          title={pick({ zh: '服务连接', en: 'Connection' })}
        />
        <SettingsGroup title={pick({ zh: '当前主脑', en: 'Active host' })}>
          <div className="flex flex-col gap-2.5 p-4" aria-busy="true">
            <Skeleton className="h-4 w-44" />
            <Skeleton className="h-4 w-64" />
          </div>
        </SettingsGroup>
      </div>
    );
  }

  if (boot.kind !== 'ready') {
    return (
      <div className="flex flex-col gap-4">
        <SettingsSectionHeader
          title={pick({ zh: '服务连接', en: 'Connection' })}
        />
        <SettingsGroup title={pick({ zh: '当前主脑', en: 'Active host' })}>
          <SettingsRow
            title={pick({ zh: '连接状态', en: 'State' })}
            control={
              <span className="inline-flex h-[22px] items-center gap-1.5 rounded-[5px] bg-muted px-2 text-[11.5px] font-medium text-muted-foreground">
                <span
                  aria-hidden="true"
                  className="size-[7px] shrink-0 rounded-full bg-[var(--input)]"
                />
                <span>{pick({ zh: '未连接', en: 'Disconnected' })}</span>
              </span>
            }
          />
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
        title={pick({ zh: '服务连接', en: 'Connection' })}
      />

      {/* 分组 1：当前主脑 */}
      <SettingsGroup
        title={pick({ zh: '当前主脑', en: 'Active host' })}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="connection-add-host-btn"
            onClick={handleOpenAddHost}
            className="h-7 rounded-[6px] px-2.5 text-[12px]"
          >
            {pick({ zh: '添加主机', en: 'Add host' })}
          </Button>
        }
      >
        <SettingsRow
          title={pick({ zh: '主脑名称', en: 'Host name' })}
          control={
            <div className="flex items-center gap-2">
              <span className="truncate text-[13px] font-medium text-foreground">
                {activeHostName}
              </span>
              <span
                data-testid="connection-active-status"
                className="inline-flex h-[22px] shrink-0 items-center gap-1.5 rounded-[5px] bg-muted px-2 text-[11.5px] font-medium text-foreground"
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
            <span className="max-w-full min-w-0 text-left font-mono text-[12px] [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
              {connection.baseUrl}
            </span>
          }
        />
        <SettingsRow
          title={pick({ zh: '凭据来源', en: 'Credential' })}
          control={
            <div className="flex items-center gap-2">
              <span className="inline-flex h-5 items-center rounded-[5px] border border-border bg-secondary px-1.5 text-[11px] font-medium text-muted-foreground">
                {credentialSourceLabel}
              </span>
              {currentDeviceId && (
                <span className="font-mono text-[11.5px] text-muted-foreground">
                  {currentDeviceId}
                </span>
              )}
            </div>
          }
        />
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
                  <span className="truncate text-[13px] font-medium text-foreground">
                    {profile.name}
                  </span>
                  <span className="truncate font-mono text-[11.5px] text-muted-foreground">
                    {formatHostPort(profile.baseUrl)}
                  </span>
                </div>

                <div className="flex shrink-0 items-center gap-2">
                  <span
                    className={cn(
                      'text-[11px]',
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
                      className="inline-flex h-5 items-center rounded-[5px] border border-border bg-accent px-1.5 text-[11px] font-medium text-foreground"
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
                      className="h-6 rounded-[5px] px-2.5 text-[12px]"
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

      {/* 场景 4：「添加设备」QR 配对码弹窗 */}
      <AddDeviceModal
        open={addDeviceOpen}
        onOpenChange={setAddDeviceOpen}
        initialCodeOverride={initialCodeOverride}
        remainingSecondsOverride={remainingSecondsOverride}
      />
    </div>
  );
}
