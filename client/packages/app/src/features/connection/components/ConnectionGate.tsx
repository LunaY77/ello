import { Loader2, PlugZap, ServerCrash } from 'lucide-react';
import { useState, type ReactNode } from 'react';

import { useConnection } from '../model/context';
import { useRetryCountdown } from '../model/use-retry-countdown';

import { ConnectScreen } from './ConnectScreen';

import { Button } from '@/components/ui/button';
import { useDelayed } from '@/hooks/use-delayed';
import { useI18n } from '@/hooks/use-i18n';
import { describeError, type ErrorView } from '@/lib/errors';
import { type ConnectionView, useConnectionView } from '@/store/connection';
import {
  deriveDefaultHostName,
  useActiveHostProfile,
  useHostProfiles,
  type SavedConnection,
  type SavedHostProfile,
} from '@/store/prefs';

function formatHostPort(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    return parsed.host || rawUrl;
  } catch {
    return rawUrl;
  }
}

/**
 * 连上之前的每一种情况都有一个明确的页面，不留白屏：
 * - 没有连接 / 添加主机 -> `ConnectScreen`；
 * - 首次连接中 -> 加载态；
 * - 连不上 / 服务停机（503）-> 单色离线重试页；
 * - Token 被吊销 / 401 -> 纯单色 `.security-surface` 吊销卡（零大面积红/琥珀铺底）。
 * 连通过一次之后再断线，只在主界面显示横幅（`ConnectionBanner`），不换掉已有内容。
 */
export function ConnectionGate({ children }: { children: ReactNode }) {
  const { pick } = useI18n();
  const { boot } = useConnection();
  const connection = useConnectionView();
  const slow = useDelayed(
    boot.kind === 'loading' ||
      (boot.kind === 'ready' && connection.phase === 'connecting'),
  );
  const connectingLabel = pick({ zh: '正在连接…', en: 'Connecting…' });
  if (boot.kind === 'setup')
    return (
      <ConnectScreen
        error={boot.error}
        previous={boot.previous}
        canGoBack={boot.canGoBack}
        replaceProfileId={boot.replaceProfileId}
        initialPairingUri={boot.initialPairingUri}
        pairingUriNonce={boot.pairingUriNonce}
      />
    );
  if (boot.kind === 'loading')
    return <StateScreen busy={slow} title={slow ? connectingLabel : ''} />;
  if (connection.phase === 'unauthorized')
    return (
      <RevokedUnauthorizedCard
        connection={boot.connection}
        error={connection.error}
      />
    );
  if (connection.everLive) return <>{children}</>;
  if (connection.phase === 'offline')
    return (
      <Offline connection={connection} address={boot.connection.baseUrl} />
    );
  return (
    <StateScreen
      busy={slow}
      title={slow ? connectingLabel : ''}
      detail={slow ? boot.connection.baseUrl : undefined}
    />
  );
}

function StateScreen({
  icon,
  busy,
  title,
  detail,
  error,
  actions,
}: {
  icon?: ReactNode;
  busy?: boolean;
  title: string;
  detail?: ReactNode;
  error?: ErrorView | null;
  actions?: ReactNode;
}) {
  return (
    <div
      role={error ? 'alert' : 'status'}
      className="app-drag-region flex h-dvh flex-col items-center justify-center gap-3 bg-background p-6 text-center"
    >
      {busy ? (
        <Loader2
          aria-hidden="true"
          className="size-6 animate-spin text-muted-foreground"
        />
      ) : (
        icon && (
          <span className="text-muted-foreground [&_svg]:size-6">{icon}</span>
        )
      )}
      {title && <h1 className="text-lg font-medium">{title}</h1>}
      {detail && (
        <p className="max-w-md text-sm break-words text-muted-foreground">
          {detail}
        </p>
      )}
      {error?.detail && error.detail !== error.text && (
        <p className="max-w-md font-mono text-2xs break-words text-muted-foreground">
          {error.code ? `${error.code} · ` : ''}
          {error.detail}
        </p>
      )}
      {actions && <div className="app-no-drag mt-2 flex gap-2">{actions}</div>}
    </div>
  );
}

function Offline({
  connection,
  address,
}: {
  connection: ConnectionView;
  address: string;
}) {
  const { pick } = useI18n();
  const { boot, disconnect } = useConnection();
  const [busy, setBusy] = useState(false);
  const seconds = useRetryCountdown(connection.nextRetryAt, connection.retryIn);
  const retry = () => {
    if (boot.kind === 'ready') boot.session.retryNow();
  };
  const changeConnection = async () => {
    setBusy(true);
    try {
      await disconnect();
    } finally {
      setBusy(false);
    }
  };
  const unavailable = connection.reason === 'unavailable';
  return (
    <StateScreen
      icon={unavailable ? <ServerCrash /> : <PlugZap />}
      title={
        unavailable
          ? pick({
              zh: '服务暂时不可用',
              en: 'Service temporarily unavailable',
            })
          : pick({ zh: '无法连接服务', en: 'Unable to connect' })
      }
      detail={
        <>
          {unavailable
            ? pick({
                zh: '服务正在停止或重启。',
                en: 'The service is stopping or restarting.',
              })
            : pick({
                zh: `${address} 没有响应：服务可能未运行，或者地址不对。`,
                en: `${address} did not respond. The service may not be running, or the address may be incorrect.`,
              })}
          {seconds > 0 &&
            pick({
              zh: ` 第 ${connection.attempt} 次重试，${seconds} 秒后再试。`,
              en: ` Attempt ${connection.attempt}, retrying in ${seconds}s.`,
            })}
        </>
      }
      error={connection.error}
      actions={
        <>
          <Button onClick={retry} disabled={busy}>
            {pick({ zh: '立即重试', en: 'Retry now' })}
          </Button>
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => void changeConnection()}
          >
            {pick({ zh: '更改连接', en: 'Change connection' })}
          </Button>
        </>
      }
    />
  );
}

export interface RevokedUnauthorizedCardProps {
  connection: SavedConnection;
  error?: ErrorView | null;
  /** 仅用于 Storybook/测试覆盖其余可切换主机列表。 */
  otherProfilesOverride?: readonly SavedHostProfile[];
}

/**
 * 纯单色 `.security-surface` 401 吊销卡（零红/琥珀底色铺底、零灰字解释段落）。
 */
export function RevokedUnauthorizedCard({
  connection,
  otherProfilesOverride,
}: RevokedUnauthorizedCardProps) {
  const { locale, pick } = useI18n();
  const { switchProfile, openAddHost, disconnect } = useConnection();
  const activeProfile = useActiveHostProfile();
  const allProfiles = useHostProfiles();
  const [busy, setBusy] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [actionError, setActionError] = useState<ErrorView | null>(null);

  const currentProfileId = connection.profileId ?? activeProfile?.id;
  const otherProfiles =
    otherProfilesOverride ??
    allProfiles.filter((p) => p.id !== currentProfileId);

  const hostName =
    connection.name ??
    activeProfile?.name ??
    deriveDefaultHostName(connection.source, connection.baseUrl, locale);
  const hostAddr = formatHostPort(connection.baseUrl);
  const deviceName =
    connection.deviceName ??
    activeProfile?.deviceName ??
    (connection.source === 'local'
      ? pick({ zh: '本机服务', en: 'Local service' })
      : pick({ zh: '桌面客户端', en: 'Desktop client' }));
  const deviceId = connection.deviceId ?? activeProfile?.deviceId;

  const handleRepair = async () => {
    setBusy(true);
    setActionError(null);
    try {
      if (openAddHost) {
        openAddHost(
          currentProfileId ? { replaceProfileId: currentProfileId } : undefined,
        );
      } else {
        await disconnect(true);
      }
    } catch (reason) {
      setActionError(describeError(reason, locale));
    } finally {
      setBusy(false);
    }
  };

  const handleSwitchOther = async () => {
    setActionError(null);
    if (otherProfiles.length === 0) {
      setBusy(true);
      try {
        await disconnect(true);
      } catch (reason) {
        setActionError(describeError(reason, locale));
      } finally {
        setBusy(false);
      }
      return;
    }
    if (otherProfiles.length === 1 && switchProfile) {
      const nextHost = otherProfiles[0];
      if (!nextHost) return;
      setBusy(true);
      try {
        await switchProfile(nextHost);
      } catch (reason) {
        setActionError(describeError(reason, locale));
      } finally {
        setBusy(false);
      }
      return;
    }
    setPickerOpen((prev) => !prev);
  };

  const handlePickProfile = async (profile: SavedHostProfile) => {
    if (!switchProfile) return;
    setBusy(true);
    setActionError(null);
    try {
      await switchProfile(profile);
    } catch (reason) {
      setActionError(describeError(reason, locale));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      role="alert"
      data-testid="revoked-401-screen"
      className="app-drag-region flex h-dvh items-center justify-center bg-background p-6"
    >
      <div className="security-surface app-no-drag flex w-full max-w-[420px] flex-col gap-4 rounded-[12px] border border-border p-5">
        <div className="flex items-center justify-between gap-2.5">
          <div className="flex min-w-0 items-center gap-[9px]">
            <span
              aria-hidden="true"
              className="size-[7px] shrink-0 rounded-full bg-[var(--destructive)]"
            />
            <h1 className="truncate text-[15px] font-semibold tracking-[-0.01em] text-foreground">
              {pick({ zh: '设备访问权限已失效', en: 'Device access revoked' })}
            </h1>
          </div>
          <span
            data-testid="revoked-401-badge"
            className="shrink-0 rounded-[5px] border border-border bg-muted px-[7px] py-[2px] font-mono text-[11px] font-medium text-muted-foreground"
          >
            401
          </span>
        </div>

        <div className="flex flex-col divide-y divide-border rounded-[8px] border border-border bg-muted px-3 py-0.5">
          <div className="flex h-[34px] items-center justify-between gap-3 text-[12.5px]">
            <span className="shrink-0 text-muted-foreground">
              {pick({ zh: '主机', en: 'Host' })}
            </span>
            <span className="flex min-w-0 items-center gap-1.5 text-foreground">
              <span className="truncate font-medium">{hostName}</span>
              <span className="shrink-0 font-mono text-[11.5px] text-muted-foreground">
                {hostAddr}
              </span>
            </span>
          </div>
          <div className="flex h-[34px] items-center justify-between gap-3 text-[12.5px]">
            <span className="shrink-0 text-muted-foreground">
              {pick({ zh: '设备', en: 'Device' })}
            </span>
            <span className="flex min-w-0 items-center gap-1.5 text-foreground">
              <span className="truncate font-medium">{deviceName}</span>
              {deviceId && (
                <span className="shrink-0 font-mono text-[11.5px] text-muted-foreground">
                  {deviceId}
                </span>
              )}
            </span>
          </div>
        </div>

        {actionError && (
          <p className="text-[12px] text-[var(--destructive)]">
            {actionError.text}
          </p>
        )}

        <div className="flex items-center gap-2">
          <Button
            type="button"
            data-testid="revoked-repair-btn"
            disabled={busy}
            onClick={() => void handleRepair()}
            className="h-[34px] flex-1 rounded-[7px]"
          >
            {busy && <Loader2 className="animate-spin" />}
            {pick({ zh: '重新配对', en: 'Pair again' })}
          </Button>
          <Button
            type="button"
            variant="outline"
            data-testid="revoked-switch-host-btn"
            disabled={busy}
            onClick={() => void handleSwitchOther()}
            className="h-[34px] flex-1 rounded-[7px]"
          >
            {otherProfiles.length > 0
              ? pick({ zh: '切换其他主机', en: 'Switch host' })
              : pick({ zh: '返回连接页', en: 'Back to connect' })}
          </Button>
        </div>

        {pickerOpen && otherProfiles.length > 1 && (
          <div
            role="listbox"
            aria-label={pick({ zh: '选择其他主机', en: 'Choose another host' })}
            className="flex flex-col divide-y divide-border rounded-[8px] border border-border bg-muted/60"
          >
            {otherProfiles.map((profile) => (
              <button
                key={profile.id}
                type="button"
                role="option"
                aria-selected={false}
                disabled={busy}
                onClick={() => void handlePickProfile(profile)}
                className="flex h-8 items-center justify-between gap-2 px-3 text-left text-[12.5px] text-foreground transition-colors first:rounded-t-[7px] last:rounded-b-[7px] hover:bg-accent"
              >
                <span className="truncate font-medium">{profile.name}</span>
                <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                  {formatHostPort(profile.baseUrl)}
                </span>
              </button>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
