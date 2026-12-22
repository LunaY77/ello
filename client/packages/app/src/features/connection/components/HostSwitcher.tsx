import { Check, ChevronsUpDown, Plus } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';

import { useConnection } from '../model/context';

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import {
  HOST_HEALTHZ_TIMEOUT_MS,
  probeHostHealthz,
} from '@/lib/api/domains/system';
import { useConnectionPhase } from '@/store/connection';
import {
  deriveDefaultHostName,
  HOST_PROFILE_ID_LOCAL,
  useActiveHostProfileId,
  useHostProfiles,
  type SavedHostProfile,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

export type HostVisualStatus = 'live' | 'connecting' | 'probing' | 'offline';

export interface HostSwitcherProps {
  /** 仅用于 Storybook/测试默认展开弹出面板。 */
  defaultOpen?: boolean;
  /** 仅用于 Storybook/测试覆盖已保存主机列表。 */
  profilesOverride?: readonly SavedHostProfile[];
  /** 仅用于 Storybook/测试覆盖激活主机 ID。 */
  activeProfileIdOverride?: string | null;
  /** 仅用于 Storybook/测试覆盖每个主机的展示态（`live` / `connecting` / `probing` / `offline`）。 */
  statusByProfileId?: Readonly<Record<string, HostVisualStatus>>;
  /** 仅用于测试注入自定义 `/healthz` 探测 `fetch`。 */
  probeFetchOverride?: typeof fetch;
  className?: string;
}

function statusDotClass(status: HostVisualStatus): string {
  if (status === 'live') return 'bg-[var(--success)]';
  if (status === 'connecting' || status === 'probing') {
    return 'bg-[var(--input)]';
  }
  return 'bg-[var(--destructive)]';
}

/**
 * 左侧栏底部紧凑一行式多主机选择器：
 * - 固定 `32px` 触发行：`7px` 三态状态圆点 + 单行截断主机名 + `ChevronsUpDown`；
 * - 向上弹出 `w-[244px]` 列表（`origin-bottom-left`），单击任意非当前主机立即切换并销毁旧 `QueryClient`；
 * - 打开/关闭对称调用 `useNativeBrowserOcclusion` 避让 Electron 原生 `WebContentsView`。
 */
export function HostSwitcher({
  defaultOpen = false,
  profilesOverride,
  activeProfileIdOverride,
  statusByProfileId,
  probeFetchOverride,
  className,
}: HostSwitcherProps) {
  const { locale, pick } = useI18n();
  const { boot, switchProfile, openAddHost, disconnect } = useConnection();
  const phase = useConnectionPhase();
  const storedProfiles = useHostProfiles();
  const storedActiveId = useActiveHostProfileId();
  const [open, setOpen] = useState(defaultOpen);
  const [probedStatusById, setProbedStatusById] = useState<
    Readonly<Record<string, HostVisualStatus>>
  >({});

  useNativeBrowserOcclusion(open);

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
          ...(conn.serverId ? { serverId: conn.serverId } : {}),
          ...(conn.deviceId ? { deviceId: conn.deviceId } : {}),
        },
      ];
    }
    return [];
  }, [boot, locale, profilesOverride, storedProfiles]);

  const activeId =
    activeProfileIdOverride !== undefined
      ? activeProfileIdOverride
      : (storedActiveId ?? profiles[0]?.id ?? null);

  const activeProfile =
    profiles.find((p) => p.id === activeId) ?? profiles[0] ?? null;

  // 展开主机菜单时对所有非当前激活且未由外部覆盖的主机并发轻探 GET /healthz（1.5s 超时），彻底清除假绿点
  useEffect(() => {
    if (!open || !activeProfile) return;
    const targets = profiles.filter(
      (p) =>
        p.id !== activeProfile.id && statusByProfileId?.[p.id] === undefined,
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
  }, [activeProfile, open, probeFetchOverride, profiles, statusByProfileId]);

  const activeVisualStatus: HostVisualStatus = useMemo(() => {
    const override = activeProfile
      ? statusByProfileId?.[activeProfile.id]
      : undefined;
    if (override) return override;
    if (phase === 'live') return 'live';
    if (phase === 'connecting') return 'connecting';
    return 'offline';
  }, [activeProfile, phase, statusByProfileId]);

  const statusWord = (status: HostVisualStatus): string => {
    if (status === 'live') return pick({ zh: '在线', en: 'Online' });
    if (status === 'probing') return pick({ zh: '探测中', en: 'Probing' });
    if (status === 'connecting')
      return pick({ zh: '连接中', en: 'Connecting' });
    return pick({ zh: '离线', en: 'Offline' });
  };

  if (!activeProfile) return null;

  const handleSelectProfile = (profile: SavedHostProfile) => {
    setOpen(false);
    if (profile.id === activeProfile.id) return;
    if (switchProfile) {
      void switchProfile(profile);
    }
  };

  const handleAddHost = () => {
    setOpen(false);
    if (openAddHost) {
      openAddHost();
    } else {
      void disconnect(false);
    }
  };

  return (
    <div
      data-slot="sidebar-host-switcher"
      className={cn(
        'shrink-0 border-t border-border bg-sidebar p-1.5',
        className,
      )}
    >
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <button
            type="button"
            data-testid="sidebar-host-switcher-trigger"
            aria-label={pick({
              zh: `切换主机，当前 ${activeProfile.name}`,
              en: `Switch host, active ${activeProfile.name}`,
            })}
            className="ello-press flex h-8 w-full items-center justify-between gap-2 rounded-[7px] px-2 text-left text-[12.5px] font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring"
          >
            <span className="flex min-w-0 flex-1 items-center gap-2">
              <span
                aria-hidden="true"
                data-host-status={activeVisualStatus}
                className={cn(
                  'size-[7px] shrink-0 rounded-full',
                  statusDotClass(activeVisualStatus),
                )}
              />
              <span className="truncate">{activeProfile.name}</span>
            </span>
            <ChevronsUpDown
              aria-hidden="true"
              className="size-[13px] shrink-0 text-muted-foreground"
            />
          </button>
        </PopoverTrigger>

        <PopoverContent
          side="top"
          align="start"
          sideOffset={4}
          data-testid="sidebar-host-switcher-popover"
          className="w-[244px] origin-bottom-left rounded-[10px] border border-border bg-popover p-1 shadow-md"
        >
          <div
            role="listbox"
            aria-label={pick({ zh: '已保存主机', en: 'Saved hosts' })}
            className="flex flex-col gap-0.5"
          >
            {profiles.map((profile) => {
              const isActive = profile.id === activeProfile.id;
              const rowStatus: HostVisualStatus =
                statusByProfileId?.[profile.id] ??
                (isActive
                  ? activeVisualStatus
                  : (probedStatusById[profile.id] ?? 'probing'));
              return (
                <button
                  key={profile.id}
                  type="button"
                  role="option"
                  aria-selected={isActive}
                  data-testid={`host-switcher-item-${profile.id}`}
                  onClick={() => {
                    handleSelectProfile(profile);
                  }}
                  className={cn(
                    'flex h-8 w-full items-center justify-between gap-2 rounded-[6px] px-2 text-left text-[12.5px] transition-colors focus-visible:outline-2 focus-visible:outline-offset-[-1px] focus-visible:outline-ring',
                    isActive
                      ? 'bg-accent font-medium text-foreground'
                      : 'text-foreground hover:bg-accent/60',
                  )}
                >
                  <span className="flex min-w-0 flex-1 items-center gap-2">
                    <span
                      aria-hidden="true"
                      className={cn(
                        'size-[7px] shrink-0 rounded-full',
                        statusDotClass(rowStatus),
                      )}
                    />
                    <span className="truncate">{profile.name}</span>
                  </span>
                  <span className="flex shrink-0 items-center gap-1.5">
                    <span
                      className={cn(
                        'text-[11px]',
                        rowStatus === 'offline'
                          ? 'text-[var(--destructive)]'
                          : 'text-muted-foreground',
                      )}
                    >
                      {statusWord(rowStatus)}
                    </span>
                    <span className="inline-flex w-3.5 items-center justify-center">
                      {isActive && (
                        <Check
                          aria-hidden="true"
                          className="size-3.5 text-foreground"
                        />
                      )}
                    </span>
                  </span>
                </button>
              );
            })}
          </div>

          <div className="my-1 border-t border-border" />

          <button
            type="button"
            data-testid="host-switcher-add-btn"
            onClick={handleAddHost}
            className="flex h-[30px] w-full items-center gap-2 rounded-[6px] px-2 text-left text-[12.5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-[-1px] focus-visible:outline-ring"
          >
            <Plus aria-hidden="true" className="size-3.5 shrink-0" />
            <span>{pick({ zh: '添加主机', en: 'Add host' })}</span>
          </button>
        </PopoverContent>
      </Popover>
    </div>
  );
}
