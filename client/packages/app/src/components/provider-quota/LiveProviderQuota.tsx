import { useCallback, type ReactNode } from 'react';

import type {
  QuotaDisplayMode,
  ServiceDiagnosticNotice,
} from './provider-quota-types';
import { ProviderQuotaPopover } from './ProviderQuotaPopover';
import type { ProviderQuotaHostInfo } from './ProviderQuotaTrigger';
import {
  ProviderQuotaApiContext,
  useLiveProviderQuota,
  type ProviderQuotaApiClient,
} from './use-live-provider-quota';

import { navigateTo } from '@/lib/navigation';
import { getOverlaysActions } from '@/store/overlays';

const DEFAULT_DISPLAY_MODE_STORAGE_KEY = 'ello.provider-quota.display-mode';
const SETTINGS_USAGE_HREF = '/settings?section=usage';

export interface ProviderQuotaApiProviderProps {
  /** 控制面 `ApiClient` 实例（连接未就绪时传 `null`）。 */
  api: ProviderQuotaApiClient | null;
  children: ReactNode;
}

/**
 * 为子树内的 `LiveProviderQuota` / `useLiveProviderQuota` 提供共享 `ApiClient` 实例，
 * 便于应用外壳在顶层一次性注入 `shell?.api ?? null`。
 */
export function ProviderQuotaApiProvider({
  api,
  children,
}: ProviderQuotaApiProviderProps) {
  return (
    <ProviderQuotaApiContext.Provider value={api}>
      {children}
    </ProviderQuotaApiContext.Provider>
  );
}

export interface LiveProviderQuotaProps {
  /** 控制面 `ApiClient` 实例（可选；未传时读取 `ProviderQuotaApiProvider` 或本地连接配置）。 */
  api?: ProviderQuotaApiClient | null;
  /** 侧栏折叠态开关：`true` 渲染 72px 紧凑触发器并向右上方弹出，`false` 渲染 272px 摘要行并向正上方弹出。 */
  collapsed?: boolean;
  /** 当前活跃会话使用的供应商 / Harness ID（健康态默认展示焦点并在浮层置顶）。 */
  activeProviderId?: string | null;
  /** 是否启用实时接口拉取，默认 `true`。 */
  enabled?: boolean;
  /** 受控 Popover 开关态。 */
  open?: boolean;
  /** 非受控初始开关态。 */
  defaultOpen?: boolean;
  /** Popover 开关态变化回调（供侧栏悬停临时展开时锁定侧栏不自动收回）。 */
  onOpenChange?: (open: boolean) => void;
  /** 受控读数视角（默认由用户选择在本地持久化）。 */
  displayMode?: QuotaDisplayMode;
  /** 非受控初始读数视角，默认 `remaining`。 */
  initialDisplayMode?: QuotaDisplayMode;
  /** 读数视角切换回调。 */
  onDisplayModeChange?: (mode: QuotaDisplayMode) => void;
  /** 读数视角本地持久化键；传空字符串禁用持久化。 */
  persistModeKey?: string;
  /** 是否同时渲染底部主机/工具行；默认 `false` 仅渲染纯额度触发按钮。 */
  includeFooterChrome?: boolean;
  /** 展开态按需出现的服务降级 / 断线诊断条（仅 `includeFooterChrome` 时生效）。 */
  diagnostic?: ServiceDiagnosticNotice | null;
  /** 主机状态信息（仅 `includeFooterChrome` 时生效）。 */
  host?: ProviderQuotaHostInfo;
  /** 免打扰开关态。 */
  dndEnabled?: boolean;
  /** 当前暗色状态。 */
  isDarkTheme?: boolean;
  onToggleDnd?: () => void;
  onToggleTheme?: () => void;
  onOpenSettings?: () => void;
  /** 点击底栏「完整用量」跳转回调（缺省自动导航至 `/settings?section=usage`）。 */
  onOpenSettingsUsage?: () => void;
  /** 点击底栏「管理供应商」或登录/切号兜底设置跳转回调（缺省打开设置中的引擎管理页）。 */
  onOpenProviderSettings?: (providerId?: string) => void;
  /** 自定义登录回调（仍会按需触发 AGY 后端登录流）。 */
  onSignIn?: (providerId: string) => void;
  /** 自定义切号回调（仍会按需触发 AGY 后端切号流）。 */
  onSwitchAccount?: (providerId: string) => void;
  /** 供单测注入固定时间戳。 */
  nowMsOverride?: number;
  triggerClassName?: string;
  className?: string;
}

/**
 * 接线真实 Go 后端的多供应商额度入口组件：
 * - Antigravity（AGY）实时消费 `GET /v1/harnesses/agy/quota` 与 `GET /v1/harnesses/agy/auth/status`；
 * - 其余已安装引擎（Claude / Codex / OpenCode / Native 等）消费 `GET /v1/harnesses` 与 `GET /v1/usage?window=24h` 真实计量；
 * - 支持折叠/展开侧栏两种形态，内置 Radix Popover 与 `useNativeBrowserOcclusion` 打开/关闭/卸载严格对称避让。
 */
export function LiveProviderQuota({
  api,
  collapsed = false,
  activeProviderId = null,
  enabled = true,
  open,
  defaultOpen,
  onOpenChange,
  displayMode,
  initialDisplayMode = 'remaining',
  onDisplayModeChange,
  persistModeKey = DEFAULT_DISPLAY_MODE_STORAGE_KEY,
  includeFooterChrome = false,
  diagnostic = null,
  host,
  dndEnabled,
  isDarkTheme,
  onToggleDnd,
  onToggleTheme,
  onOpenSettings,
  onOpenSettingsUsage,
  onOpenProviderSettings,
  onSignIn,
  onSwitchAccount,
  nowMsOverride,
  triggerClassName,
  className,
}: LiveProviderQuotaProps) {
  const {
    providers,
    activeProviderId: resolvedActiveProviderId,
    refreshing,
    refreshAll,
    retryProvider,
    signInProvider,
    switchProviderAccount,
  } = useLiveProviderQuota({
    api,
    activeProviderId,
    enabled,
  });

  const handleOpenSettingsUsage = useCallback(() => {
    if (onOpenSettingsUsage) {
      onOpenSettingsUsage();
      return;
    }
    getOverlaysActions().closeOverlays();
    navigateTo(SETTINGS_USAGE_HREF);
  }, [onOpenSettingsUsage]);

  const handleOpenProviderSettings = useCallback(
    (providerId?: string) => {
      if (onOpenProviderSettings) {
        onOpenProviderSettings(providerId);
        return;
      }
      getOverlaysActions().openSettings('engines');
    },
    [onOpenProviderSettings],
  );

  const handleSignIn = useCallback(
    (providerId: string) => {
      void signInProvider(providerId);
      if (onSignIn) {
        onSignIn(providerId);
      } else {
        handleOpenProviderSettings(providerId);
      }
    },
    [handleOpenProviderSettings, onSignIn, signInProvider],
  );

  const handleSwitchAccount = useCallback(
    (providerId: string) => {
      void switchProviderAccount(providerId);
      if (onSwitchAccount) {
        onSwitchAccount(providerId);
      } else {
        handleOpenProviderSettings(providerId);
      }
    },
    [handleOpenProviderSettings, onSwitchAccount, switchProviderAccount],
  );

  const handleRefreshAll = useCallback(() => {
    void refreshAll();
  }, [refreshAll]);

  const handleRetry = useCallback(
    (providerId: string) => {
      void retryProvider(providerId);
    },
    [retryProvider],
  );

  return (
    <ProviderQuotaPopover
      variant={collapsed ? 'collapsed' : 'expanded'}
      open={open}
      defaultOpen={defaultOpen}
      onOpenChange={onOpenChange}
      includeFooterChrome={includeFooterChrome}
      diagnostic={diagnostic}
      host={host}
      dndEnabled={dndEnabled}
      isDarkTheme={isDarkTheme}
      onToggleDnd={onToggleDnd}
      onToggleTheme={onToggleTheme}
      onOpenSettings={onOpenSettings}
      providers={providers}
      activeProviderId={resolvedActiveProviderId}
      displayMode={displayMode}
      initialDisplayMode={initialDisplayMode}
      onDisplayModeChange={onDisplayModeChange}
      persistModeKey={persistModeKey || undefined}
      refreshing={refreshing}
      nowMsOverride={nowMsOverride}
      onRefreshAll={handleRefreshAll}
      onSignIn={handleSignIn}
      onSwitchAccount={handleSwitchAccount}
      onRetry={handleRetry}
      onOpenUsage={handleOpenSettingsUsage}
      onManageProviders={() => {
        handleOpenProviderSettings();
      }}
      triggerClassName={triggerClassName}
      className={className}
    />
  );
}
