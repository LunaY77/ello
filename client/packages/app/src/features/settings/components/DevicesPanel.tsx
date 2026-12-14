import { useQueryClient } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { useMemo, useState } from 'react';
import { toast } from 'sonner';

import { SettingsGroup } from './SettingsParts';

import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useConnection,
  useDevices,
  useHosts,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  DesktopHostInfo,
  DeviceListResponse,
  DevicePlatform,
  DeviceView,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { useActiveHostProfile } from '@/store/prefs';
import { cn } from '@/utils/cn';

const MAX_VISIBLE_CAPABILITIES = 3;

/** 兼容 Wave 2 未来在 `GET /v1/hosts` 增量扩展的可选字段，零破坏读取。 */
type HostInfoCompat = DesktopHostInfo & {
  name?: string | null;
  display_name?: string | null;
  device_id?: string | null;
  online?: boolean;
};

interface ExecutionNodeRowModel {
  key: string;
  deviceId: string | null;
  name: string;
  online: boolean;
  capabilities: readonly string[];
  lastHeartbeatAt: string | null;
}

function platformLabel(platform: DevicePlatform): string {
  switch (platform) {
    case 'macos':
      return 'macOS';
    case 'windows':
      return 'Windows';
    case 'linux':
      return 'Linux';
    case 'android':
      return 'Android';
    case 'web':
      return 'Web';
    default:
      return platform;
  }
}

function formatRelativeTime(
  iso: string | null | undefined,
  locale: string,
  nowMs: number,
): string {
  if (!iso) return locale === 'en' ? 'Never' : '离线';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 10) return locale === 'en' ? 'Just now' : '刚刚';
  if (diffSec < 60) {
    return locale === 'en' ? `${diffSec}s ago` : `${diffSec} 秒前`;
  }
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) {
    return locale === 'en' ? `${mins}m ago` : `${mins} 分钟前`;
  }
  const hours = Math.floor(mins / 60);
  if (hours < 24) {
    return locale === 'en' ? `${hours}h ago` : `${hours} 小时前`;
  }
  const days = Math.floor(hours / 24);
  return locale === 'en' ? `${days}d ago` : `${days} 天前`;
}

export interface DevicesPanelProps {
  onAddDevice: () => void;
  /** 仅用于 Storybook/测试覆盖已配对设备清单。 */
  devicesOverride?: readonly DeviceView[];
  /** 仅用于 Storybook/测试覆盖在线执行宿主清单。 */
  hostsOverride?: readonly DesktopHostInfo[];
  /** 仅用于 Storybook/测试覆盖当前本机 `device_id`。 */
  currentDeviceIdOverride?: string | null;
  /** 仅用于 Storybook/测试固定相对时间基准毫秒戳。 */
  nowMsOverride?: number;
}

/**
 * RFC-3A Wave 3 场景 3：「已配对设备与执行节点」实时管理分组。
 *
 * - 聚合 `GET /v1/devices` 与 `GET /v1/hosts`，配合 Global SSE `device.*` / `host_bridge.*` 自动刷新；
 * - 执行节点区：展示 `7px` 在线点、节点名、紧凑等宽能力标签（超 3 个折叠 `+N` 挂 Tooltip）、最近心跳与 `吊销` 按钮；
 * - 客户端设备区：展示平台胶囊、最近活跃与 `吊销` 按钮，本机连接标注 `当前` 徽标严防自删。
 */
export function DevicesPanel({
  onAddDevice,
  devicesOverride,
  hostsOverride,
  currentDeviceIdOverride,
  nowMsOverride,
}: DevicesPanelProps) {
  const { locale, pick } = useI18n();
  const shell = useShell();
  const { boot } = useConnection();
  const activeProfile = useActiveHostProfile();
  const queryClient = useQueryClient();

  const devicesQuery = useDevices();
  const hostsQuery = useHosts();
  const [revokingIds, setRevokingIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );

  const devices = devicesOverride ?? devicesQuery.devices;
  const hosts = (hostsOverride ??
    hostsQuery.hosts) as readonly HostInfoCompat[];
  const nowMs = nowMsOverride ?? Date.now();

  const currentDeviceId =
    currentDeviceIdOverride !== undefined
      ? currentDeviceIdOverride
      : (activeProfile?.deviceId ??
        (boot.kind === 'ready' ? (boot.connection.deviceId ?? null) : null));

  const { executionNodes, clientDevices } = useMemo(() => {
    const activeDevices = devices.filter((d) => !d.revoked_at);
    const hostByHostId = new Map<string, HostInfoCompat>();
    const hostByDeviceId = new Map<string, HostInfoCompat>();
    for (const host of hosts) {
      hostByHostId.set(host.host_id, host);
      if (host.device_id) {
        hostByDeviceId.set(host.device_id, host);
      }
    }

    const matchedHostIds = new Set<string>();
    const nodes: ExecutionNodeRowModel[] = [];
    const clients: DeviceView[] = [];

    for (const device of activeDevices) {
      if (device.role === 'execution_node') {
        const liveHost =
          (device.host_id ? hostByHostId.get(device.host_id) : undefined) ??
          hostByDeviceId.get(device.id);
        if (liveHost) matchedHostIds.add(liveHost.host_id);
        const mergedCaps = Array.from(
          new Set<string>([
            ...(liveHost?.capabilities ?? []),
            ...device.capabilities,
          ]),
        );
        nodes.push({
          key: device.id,
          deviceId: device.id,
          name: device.name,
          online: liveHost
            ? (liveHost.online ?? liveHost.healthy)
            : device.online,
          capabilities: mergedCaps,
          lastHeartbeatAt:
            liveHost?.last_heartbeat_at ?? device.last_seen_at ?? null,
        });
      } else {
        clients.push(device);
      }
    }

    // 补充通过 local_admin 直接连入 HostBridge、尚无 DeviceView 记录的在线执行宿主
    for (const host of hosts) {
      if (matchedHostIds.has(host.host_id)) continue;
      nodes.push({
        key: `host:${host.host_id}`,
        deviceId: host.device_id ?? null,
        name: host.display_name || host.name || host.host_id,
        online: host.online ?? host.healthy,
        capabilities: host.capabilities,
        lastHeartbeatAt: host.last_heartbeat_at,
      });
    }

    // 当前客户端置顶，其余按在线优先排序
    clients.sort((a, b) => {
      const aCur = a.id === currentDeviceId ? 1 : 0;
      const bCur = b.id === currentDeviceId ? 1 : 0;
      if (aCur !== bCur) return bCur - aCur;
      if (a.online !== b.online) return a.online ? -1 : 1;
      return a.name.localeCompare(b.name);
    });

    return { executionNodes: nodes, clientDevices: clients };
  }, [currentDeviceId, devices, hosts]);

  const handleRevoke = async (deviceId: string, displayName: string) => {
    if (!shell || revokingIds.has(deviceId)) return;
    setRevokingIds((prev) => new Set(prev).add(deviceId));
    const prevCache = queryClient.getQueryData<DeviceListResponse>(
      queryKeys.devices(),
    );
    // 乐观移除，失败自动回滚
    if (prevCache) {
      queryClient.setQueryData<DeviceListResponse>(queryKeys.devices(), {
        items: prevCache.items.filter((item) => item.id !== deviceId),
      });
    }
    try {
      await shell.api.revokeDevice(deviceId);
      void queryClient.invalidateQueries({ queryKey: queryKeys.devices() });
      void queryClient.invalidateQueries({ queryKey: queryKeys.hosts() });
      toast.success(
        pick({
          zh: `已吊销 ${displayName}`,
          en: `Revoked ${displayName}`,
        }),
      );
    } catch (reason) {
      if (prevCache) {
        queryClient.setQueryData(queryKeys.devices(), prevCache);
      }
      toast.error(describeError(reason).text);
    } finally {
      setRevokingIds((prev) => {
        const next = new Set(prev);
        next.delete(deviceId);
        return next;
      });
    }
  };

  const isLoading =
    devicesOverride === undefined &&
    devicesQuery.isLoading &&
    devices.length === 0;

  return (
    <SettingsGroup
      title={pick({
        zh: '已配对设备与执行节点',
        en: 'Paired devices & execution nodes',
      })}
      actions={
        <Button
          type="button"
          size="sm"
          data-testid="devices-add-btn"
          onClick={onAddDevice}
          className="h-7 gap-1 rounded-[6px] px-2.5 text-[12px]"
        >
          <Plus aria-hidden="true" className="size-3.5" />
          <span>{pick({ zh: '添加设备', en: 'Add device' })}</span>
        </Button>
      }
    >
      {isLoading ? (
        <div className="flex flex-col gap-2.5 p-4" aria-busy="true">
          <Skeleton className="h-4 w-40" />
          <Skeleton className="h-4 w-64" />
        </div>
      ) : (
        <div
          data-testid="devices-panel-card"
          className="overflow-hidden rounded-[10px]"
        >
          {/* 执行节点子段 */}
          <div className="flex h-[30px] items-center justify-between border-b border-border/75 bg-muted/55 px-4 text-[11px] font-semibold text-muted-foreground">
            <span>{pick({ zh: '执行节点', en: 'Execution nodes' })}</span>
            <span className="font-mono tabular-nums">
              {executionNodes.length}
            </span>
          </div>

          {executionNodes.length === 0 ? (
            <div className="flex h-[44px] items-center px-4 text-[12.5px] text-muted-foreground">
              {pick({ zh: '暂无执行节点', en: 'No execution nodes' })}
            </div>
          ) : (
            <ul
              aria-label={pick({ zh: '执行节点', en: 'Execution nodes' })}
              className="divide-y divide-border/70"
            >
              {executionNodes.map((node) => {
                const visibleCaps = node.capabilities.slice(
                  0,
                  MAX_VISIBLE_CAPABILITIES,
                );
                const overflowCaps = node.capabilities.slice(
                  MAX_VISIBLE_CAPABILITIES,
                );
                const revoking = node.deviceId
                  ? revokingIds.has(node.deviceId)
                  : false;

                return (
                  <li
                    key={node.key}
                    data-testid={`device-node-row-${node.key}`}
                    className="flex h-[44px] items-center justify-between gap-3 px-4 transition-colors hover:bg-accent/45"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-[9px]">
                      <span
                        aria-hidden="true"
                        data-online={node.online ? 'true' : 'false'}
                        className={cn(
                          'size-[7px] shrink-0 rounded-full',
                          node.online
                            ? 'bg-[var(--success)]'
                            : 'bg-muted-foreground/55',
                        )}
                      />
                      <span className="shrink-0 text-[13px] font-medium whitespace-nowrap text-foreground">
                        {node.name}
                      </span>
                      {visibleCaps.length > 0 && (
                        <div className="flex min-w-0 items-center gap-[5px] overflow-hidden">
                          {visibleCaps.map((cap) => (
                            <span
                              key={cap}
                              className="inline-flex h-5 shrink-0 items-center rounded-[5px] border border-border bg-secondary px-1.5 font-mono text-[10.5px] leading-none whitespace-nowrap text-muted-foreground"
                            >
                              {cap}
                            </span>
                          ))}
                          {overflowCaps.length > 0 && (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <span
                                  data-testid={`device-caps-overflow-${node.key}`}
                                  className="inline-flex h-5 shrink-0 cursor-default items-center rounded-[5px] border border-border bg-secondary px-1.5 font-mono text-[10.5px] leading-none whitespace-nowrap text-muted-foreground"
                                >
                                  +{overflowCaps.length}
                                </span>
                              </TooltipTrigger>
                              <TooltipContent side="top">
                                <span className="font-mono text-[11px]">
                                  {overflowCaps.join(', ')}
                                </span>
                              </TooltipContent>
                            </Tooltip>
                          )}
                        </div>
                      )}
                    </div>

                    <div className="flex shrink-0 items-center gap-3">
                      <span className="min-w-[52px] text-right text-[12px] whitespace-nowrap text-muted-foreground tabular-nums">
                        {formatRelativeTime(
                          node.lastHeartbeatAt,
                          locale,
                          nowMs,
                        )}
                      </span>
                      <div className="flex w-[52px] shrink-0 justify-end">
                        {node.deviceId ? (
                          <button
                            type="button"
                            data-testid={`device-revoke-btn-${node.deviceId}`}
                            disabled={revoking}
                            onClick={() => {
                              if (node.deviceId) {
                                void handleRevoke(node.deviceId, node.name);
                              }
                            }}
                            className="ello-press inline-flex h-6 items-center justify-center rounded-[5px] border border-transparent px-2 text-[12px] font-medium whitespace-nowrap text-muted-foreground transition-colors hover:border-[var(--destructive)]/25 hover:bg-[var(--destructive)]/10 hover:text-[var(--destructive)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring disabled:opacity-45"
                          >
                            {pick({ zh: '吊销', en: 'Revoke' })}
                          </button>
                        ) : (
                          <span className="inline-flex h-5 items-center rounded-[5px] border border-border bg-secondary px-1.5 text-[11px] font-medium text-muted-foreground">
                            {pick({ zh: '本机', en: 'Local' })}
                          </span>
                        )}
                      </div>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}

          {/* 客户端设备子段 */}
          <div className="flex h-[30px] items-center justify-between border-t border-b border-border/75 bg-muted/55 px-4 text-[11px] font-semibold text-muted-foreground">
            <span>{pick({ zh: '客户端设备', en: 'Client devices' })}</span>
            <span className="font-mono tabular-nums">
              {clientDevices.length}
            </span>
          </div>

          {clientDevices.length === 0 ? (
            <div className="flex h-[44px] items-center px-4 text-[12.5px] text-muted-foreground">
              {pick({ zh: '暂无已配对客户端', en: 'No paired clients' })}
            </div>
          ) : (
            <ul
              aria-label={pick({ zh: '客户端设备', en: 'Client devices' })}
              className="divide-y divide-border/70"
            >
              {clientDevices.map((device) => {
                const isCurrent =
                  currentDeviceId !== null && device.id === currentDeviceId;
                const isOnline = device.online || isCurrent;
                const revoking = revokingIds.has(device.id);

                return (
                  <li
                    key={device.id}
                    data-testid={`device-client-row-${device.id}`}
                    className="flex h-[44px] items-center justify-between gap-3 px-4 transition-colors hover:bg-accent/45"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-[9px]">
                      <span
                        aria-hidden="true"
                        data-online={isOnline ? 'true' : 'false'}
                        className={cn(
                          'size-[7px] shrink-0 rounded-full',
                          isOnline
                            ? 'bg-[var(--success)]'
                            : 'bg-muted-foreground/55',
                        )}
                      />
                      <span className="truncate text-[13px] font-medium whitespace-nowrap text-foreground">
                        {device.name}
                      </span>
                      <span className="inline-flex h-5 shrink-0 items-center rounded-[5px] border border-border bg-secondary px-1.5 text-[11px] leading-none font-medium whitespace-nowrap text-muted-foreground">
                        {platformLabel(device.platform)}
                      </span>
                    </div>

                    <div className="flex shrink-0 items-center gap-3">
                      <span className="min-w-[52px] text-right text-[12px] whitespace-nowrap text-muted-foreground tabular-nums">
                        {formatRelativeTime(device.last_seen_at, locale, nowMs)}
                      </span>
                      <div className="flex w-[52px] shrink-0 justify-end">
                        {isCurrent ? (
                          <span
                            data-testid={`device-current-badge-${device.id}`}
                            className="inline-flex h-5 items-center rounded-[5px] border border-border bg-accent px-1.5 text-[11px] font-medium whitespace-nowrap text-foreground"
                          >
                            {pick({ zh: '当前', en: 'Current' })}
                          </span>
                        ) : (
                          <button
                            type="button"
                            data-testid={`device-revoke-btn-${device.id}`}
                            disabled={revoking}
                            onClick={() => {
                              void handleRevoke(device.id, device.name);
                            }}
                            className="ello-press inline-flex h-6 items-center justify-center rounded-[5px] border border-transparent px-2 text-[12px] font-medium whitespace-nowrap text-muted-foreground transition-colors hover:border-[var(--destructive)]/25 hover:bg-[var(--destructive)]/10 hover:text-[var(--destructive)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring disabled:opacity-45"
                          >
                            {pick({ zh: '吊销', en: 'Revoke' })}
                          </button>
                        )}
                      </div>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}
    </SettingsGroup>
  );
}
