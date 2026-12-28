import { ArrowLeft, ChevronRight, Loader2 } from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type SyntheticEvent,
} from 'react';

import { useConnection } from '../model/context';
import {
  defaultClientDeviceName,
  detectClientDevicePlatform,
  exchangePairingLink,
  PairingVerificationError,
  parsePairingUri,
} from '../model/pairing';

import { CollapsibleRegion } from '@/components/motion';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { useI18n } from '@/hooks/use-i18n';
import {
  ApiError,
  isAbort,
  isAllowedBaseUrl,
  isLoopbackUrl,
  normalizeBaseUrl,
  type Fetch,
} from '@/lib/api';
import {
  getLocalApiPort,
  isElectronDesktop,
  sanitizeDesktopIpcErrorMessage,
} from '@/lib/desktop';
import { describeError, type ErrorView } from '@/lib/errors';
import { pickText, type Locale, type MessageKey } from '@/lib/i18n';
import {
  DEFAULT_BASE_URL,
  deriveDefaultHostName,
  generateHostProfileId,
  HOST_PROFILE_ID_LOCAL,
  hostProfileToConnection,
  type SavedConnection,
  type SavedHostProfile,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

const KEYCHAIN_ERROR_PATTERN =
  /safestorage|encryptstring|decryptstring|keychain|钥匙串|安全加密存储/i;

/**
 * 解析「本机服务」快捷入口的目标地址：
 * 1. Electron 桌面端通过 `getLocalApiPort()` 探测到真实本机端口时，始终以探测结果为准；
 * 2. 尚未拿到探测结果或非桌面端时，仅当 `previous` 明确属于 `source: 'local'` 的回环连接才沿用其地址；
 * 3. 当 `previous` 为已配对（`paired`）或手动（`manual`）主机——即便其地址恰好为回环（例如 SSH 隧道或本机多实例）——
 *    绝不把 `previous.baseUrl` 当作本机服务快捷地址，统一回落至 `DEFAULT_BASE_URL`。
 */
function resolveLocalShortcutUrl(
  discoveredLocalUrl: string | null,
  previous: SavedConnection | null,
): string {
  if (discoveredLocalUrl) {
    return discoveredLocalUrl;
  }
  if (previous?.source === 'local') {
    const normalized = normalizeBaseUrl(previous.baseUrl);
    if (isLoopbackUrl(normalized)) {
      return normalized;
    }
  }
  return DEFAULT_BASE_URL;
}

function formatHostPort(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    return parsed.host || rawUrl;
  } catch {
    return rawUrl;
  }
}

function formatConnectError(
  reason: unknown,
  t: (key: MessageKey) => string,
  locale: Locale,
): ErrorView {
  if (reason instanceof PairingVerificationError) {
    return {
      text: reason.message,
      code: reason.reason.toUpperCase(),
      detail: null,
    };
  }
  if (reason instanceof ApiError) {
    if (reason.status === 429) {
      return {
        text: pickText(locale, {
          zh: '请求过于频繁，请稍后重试',
          en: 'Too many requests, please try again later',
        }),
        code: reason.code,
        detail: null,
      };
    }
    if (
      reason.status === 401 ||
      reason.status === 410 ||
      reason.code === 'auth.pairing_invalid'
    ) {
      return {
        text: pickText(locale, {
          zh: '配对码无效或已失效',
          en: 'Pairing code is invalid or expired',
        }),
        code: reason.code,
        detail: null,
      };
    }
  }
  const view = describeError(reason, locale);
  const cleaned = sanitizeDesktopIpcErrorMessage(view.text);
  if (KEYCHAIN_ERROR_PATTERN.test(cleaned)) {
    return {
      text: t('connect.errorKeychain'),
      code: view.code,
      detail: null,
    };
  }
  return {
    ...view,
    text: cleaned,
  };
}

/** 极简克制的 Ello 几何品牌标识（仅使用语义化设计 Token，零硬编码色值）。 */
function ElloBrandMark() {
  return (
    <span
      aria-hidden="true"
      className="inline-grid size-9 shrink-0 place-items-center rounded-[10px] border border-border bg-background text-foreground shadow-sm"
    >
      <svg
        viewBox="0 0 24 24"
        fill="none"
        className="size-[18px]"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <rect x="4" y="4" width="16" height="16" rx="4" />
        <path d="M9 9h6" />
        <path d="M9 12h4.5" />
        <path d="M9 15h6" />
      </svg>
    </span>
  );
}

export interface ConnectScreenProps {
  error: ErrorView | null;
  previous: SavedConnection | null;
  /** 从侧栏/设置「+ 添加主机」进入时为 true，顶部显示 `← 返回` 按钮。 */
  canGoBack?: boolean;
  /** 401「重新配对」时携带原主机书签 ID，配对成功后原地更新该主机位。 */
  replaceProfileId?: string;
  /** 预填配对链接初始值（供 `ello://pair?...` 协议深链、测试与 Storybook 透传）。 */
  initialPairingUri?: string;
  /** 递增序号，确保重复点击同一条 `ello://pair` 链接时仍重新预填连接页。 */
  pairingUriNonce?: number;
  /** 仅用于测试/Storybook 默认展开手动填写面板。 */
  defaultManualOpen?: boolean;
  /** 仅用于测试注入自定义配对换发 fetch。 */
  pairingFetch?: Fetch;
}

/**
 * 多主机配对接入与连接页：
 * - 零控件下方灰色解释小字，零大面积红/琥珀铺底；
 * - 主路径：本机快捷入口（仅本地可用时）+「粘贴配对链接」即时解析预览 + 128-bit challenge + Ed25519 验签入库；
 * - 次级折叠入口：「手动填写地址与 Token」（`CollapsibleRegion` CSS Grid `0fr -> 1fr`）。
 */
export function ConnectScreen({
  error: initialError,
  previous,
  canGoBack = false,
  replaceProfileId,
  initialPairingUri = '',
  pairingUriNonce,
  defaultManualOpen = false,
  pairingFetch,
}: ConnectScreenProps) {
  const { locale, t, pick } = useI18n();
  const { credentials, connect, probe, cancelAddHost } = useConnection();
  const [discoveredLocalUrl, setDiscoveredLocalUrl] = useState<string | null>(
    null,
  );
  const [pairUri, setPairUri] = useState(initialPairingUri);
  const [baseUrl, setBaseUrl] = useState(previous?.baseUrl ?? DEFAULT_BASE_URL);
  const [userEditedUrl, setUserEditedUrl] = useState(false);
  const [token, setToken] = useState('');
  const [busy, setBusy] = useState<'local' | 'pair' | 'manual' | null>(null);
  const [error, setError] = useState<ErrorView | null>(() =>
    initialError
      ? {
          ...initialError,
          text: sanitizeDesktopIpcErrorMessage(initialError.text),
        }
      : null,
  );
  const [manualOpen, setManualOpen] = useState(
    () =>
      !initialPairingUri.trim() &&
      ((defaultManualOpen && !credentials.localAvailable) ||
        (!credentials.localAvailable &&
          previous?.source === 'manual' &&
          initialError !== null)),
  );
  const probeControllerRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const userEditedUrlRef = useRef(userEditedUrl);
  userEditedUrlRef.current = userEditedUrl;
  const pairId = useId();
  const urlId = useId();
  const tokenId = useId();
  const errorId = useId();

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      probeControllerRef.current?.abort();
    };
  }, []);

  // 响应运行时到达的 `ello://pair?...` 协议深链：完整保留 e/c/fp/r/x 参数并即时触发预览核验。
  useEffect(() => {
    const nextUri = initialPairingUri.trim();
    if (!nextUri) return;
    setPairUri(nextUri);
    setError(null);
    setManualOpen(false);
  }, [initialPairingUri, pairingUriNonce]);

  useEffect(() => {
    if (!credentials.localAvailable || !isElectronDesktop()) return;
    let cancelled = false;
    void getLocalApiPort().then((port) => {
      if (cancelled || !mountedRef.current) return;
      const nextLocalUrl = `http://127.0.0.1:${port}`;
      setDiscoveredLocalUrl(nextLocalUrl);
      if (!previous && !userEditedUrlRef.current) {
        setBaseUrl(nextLocalUrl);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [credentials.localAvailable, previous]);

  const parsedPair = useMemo(() => {
    if (!pairUri.trim()) return null;
    return parsePairingUri(pairUri, undefined, locale);
  }, [locale, pairUri]);

  const pairPrecheckError =
    parsedPair && !parsedPair.ok ? parsedPair.message : null;

  const address = normalizeBaseUrl(baseUrl);
  const validAddress = isAllowedBaseUrl(address);
  const local = resolveLocalShortcutUrl(discoveredLocalUrl, previous);

  const connectLocal = async () => {
    setBusy('local');
    setError(null);
    try {
      let targetLocalUrl = local;
      if (!discoveredLocalUrl && isElectronDesktop()) {
        const port = await getLocalApiPort();
        if (!mountedRef.current) return;
        targetLocalUrl = `http://127.0.0.1:${port}`;
        setDiscoveredLocalUrl(targetLocalUrl);
      }
      await connect(
        {
          source: 'local',
          baseUrl: targetLocalUrl,
          profileId: HOST_PROFILE_ID_LOCAL,
          name: pick({ zh: '本机服务', en: 'Local service' }),
        },
        null,
      );
    } catch (reason) {
      if (!mountedRef.current) return;
      setError(formatConnectError(reason, t, locale));
      setManualOpen(true);
    } finally {
      if (mountedRef.current) setBusy(null);
    }
  };

  const submitPairing = async (event: SyntheticEvent) => {
    event.preventDefault();
    if (!parsedPair || !parsedPair.ok || busy !== null) return;
    probeControllerRef.current?.abort();
    const controller = new AbortController();
    probeControllerRef.current = controller;
    setBusy('pair');
    setError(null);
    try {
      const platform = detectClientDevicePlatform();
      const deviceName = defaultClientDeviceName(platform, locale);
      const exchanged = await exchangePairingLink({
        parsed: parsedPair.data,
        platform,
        deviceName,
        locale,
        signal: controller.signal,
        fetchImpl: pairingFetch,
      });
      if (!mountedRef.current) return;

      const profile: SavedHostProfile = {
        id: replaceProfileId ?? generateHostProfileId(),
        name:
          exchanged.server_name.trim() ||
          deriveDefaultHostName('paired', parsedPair.data.endpoint, locale),
        source: 'paired',
        baseUrl: parsedPair.data.endpoint,
        serverId: exchanged.server_id,
        serverPublicKey: exchanged.server_public_key,
        serverFingerprint: exchanged.server_fingerprint,
        deviceId: exchanged.device_id,
        deviceName,
        lastConnectedAt: new Date().toISOString(),
      };
      await connect(hostProfileToConnection(profile), exchanged.device_token);
    } catch (reason) {
      if (!mountedRef.current || isAbort(reason)) return;
      setError(formatConnectError(reason, t, locale));
    } finally {
      if (mountedRef.current) setBusy(null);
    }
  };

  const submitManual = async (event: SyntheticEvent) => {
    event.preventDefault();
    if (!validAddress || !token.trim() || busy !== null) return;
    probeControllerRef.current?.abort();
    const controller = new AbortController();
    probeControllerRef.current = controller;
    setBusy('manual');
    setError(null);
    try {
      await probe(address, token.trim(), controller.signal);
    } catch (reason) {
      if (!mountedRef.current || isAbort(reason)) return;
      setError(formatConnectError(reason, t, locale));
      setBusy(null);
      return;
    }
    try {
      await connect(
        {
          source: 'manual',
          baseUrl: address,
          ...(replaceProfileId ? { profileId: replaceProfileId } : {}),
        },
        token.trim(),
      );
    } catch (reason) {
      if (!mountedRef.current) return;
      setError(formatConnectError(reason, t, locale));
    } finally {
      if (mountedRef.current) setBusy(null);
    }
  };

  return (
    <div className="app-drag-region flex h-dvh flex-col bg-background">
      {canGoBack && cancelAddHost && (
        <header className="flex h-9 shrink-0 items-center px-3">
          <button
            type="button"
            data-testid="connect-back-btn"
            onClick={cancelAddHost}
            className="app-no-drag inline-flex h-[26px] items-center gap-1.5 rounded-[6px] px-2 text-[12px] font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring"
          >
            <ArrowLeft aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '返回', en: 'Back' })}</span>
          </button>
        </header>
      )}

      <div className="flex flex-1 items-center justify-center overflow-y-auto p-6">
        <div className="app-no-drag flex w-full max-w-[420px] flex-col gap-5 rounded-[14px] border border-border bg-card p-6 shadow-sm">
          {/* 头部：几何品牌标 + 单行标题（零副标题灰字） */}
          <div className="flex items-center gap-3">
            <ElloBrandMark />
            <h1 className="text-[18px] font-semibold tracking-tight text-foreground">
              {pick({ zh: '添加 Ello 主机', en: 'Add Ello Host' })}
            </h1>
          </div>

          {/* 本机快捷入口（仅本地服务可用时显示） */}
          {credentials.localAvailable && (
            <button
              type="button"
              data-testid="connect-local-btn"
              onClick={() => void connectLocal()}
              disabled={busy !== null}
              className="ello-press group flex h-10 w-full items-center justify-between gap-2.5 rounded-[9px] border border-border bg-background px-3 text-left transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-60"
            >
              <span className="flex min-w-0 flex-1 items-center gap-2">
                <span
                  aria-hidden="true"
                  className="size-[7px] shrink-0 rounded-full bg-[var(--success)]"
                />
                <span className="shrink-0 text-[13px] font-medium text-foreground">
                  {pick({ zh: '本机服务', en: 'Local service' })}
                </span>
                <span className="truncate font-mono text-[11.5px] text-muted-foreground">
                  {formatHostPort(local)}
                </span>
              </span>
              {busy === 'local' ? (
                <Loader2
                  aria-hidden="true"
                  className="size-3.5 shrink-0 animate-spin text-muted-foreground"
                />
              ) : (
                <ChevronRight
                  aria-hidden="true"
                  className="size-3.5 shrink-0 text-muted-foreground transition-transform duration-[120ms] group-hover:translate-x-0.5"
                />
              )}
            </button>
          )}

          {/* 主路径：粘贴配对链接 */}
          <form
            onSubmit={(event) => void submitPairing(event)}
            className="flex flex-col gap-2.5"
          >
            <Label
              htmlFor={pairId}
              className="text-[13px] font-medium text-foreground"
            >
              {pick({ zh: '粘贴配对链接', en: 'Paste pairing link' })}
            </Label>

            <Input
              id={pairId}
              data-testid="connect-pair-input"
              value={pairUri}
              onChange={(event) => {
                const nextValue = event.target.value;
                setPairUri(nextValue);
                if (nextValue.trim().length > 0 && manualOpen) {
                  setManualOpen(false);
                }
                if (error) setError(null);
              }}
              placeholder="ello://pair?v=1&..."
              autoComplete="off"
              spellCheck={false}
              aria-invalid={Boolean(pairPrecheckError) || undefined}
              aria-describedby={error ? errorId : undefined}
              className="h-[34px] rounded-[7px] font-mono text-[12px]"
            />

            {pairPrecheckError && (
              <p
                role="alert"
                data-testid="connect-pair-inline-error"
                className="text-[12px] text-[var(--destructive)]"
              >
                {pairPrecheckError}
              </p>
            )}

            {parsedPair?.ok && (
              <div
                data-testid="connect-pair-preview"
                className="flex items-center justify-between gap-2 rounded-[8px] border border-border bg-background px-2.5 py-[7px] text-[12px]"
              >
                <span className="flex min-w-0 flex-1 items-center gap-2">
                  <span
                    aria-hidden="true"
                    className="size-[7px] shrink-0 rounded-full bg-[var(--success)]"
                  />
                  <span className="truncate font-mono text-foreground">
                    {parsedPair.data.endpoint}
                  </span>
                </span>
                <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                  fp: {parsedPair.data.fingerprint}
                </span>
              </div>
            )}

            {!manualOpen && (
              <Button
                type="submit"
                variant={parsedPair?.ok ? 'default' : 'outline'}
                data-testid="connect-pair-submit"
                disabled={busy !== null || !parsedPair?.ok}
                className="mt-1 h-[34px] w-full rounded-[7px]"
              >
                {busy === 'pair' && <Loader2 className="animate-spin" />}
                {pick({ zh: '连接', en: 'Connect' })}
              </Button>
            )}
          </form>

          {/* 单色 .security-surface 异常提示条（严禁大面积红/琥珀底色） */}
          {error && (
            <div
              id={errorId}
              role="alert"
              data-testid="connect-error-banner"
              className="security-surface flex items-center gap-2 rounded-[10px] border border-border px-3 py-2.5 text-[12.5px]"
            >
              <span
                aria-hidden="true"
                className="size-[7px] shrink-0 rounded-full bg-[var(--destructive)]"
              />
              <p className="min-w-0 flex-1 break-words text-foreground">
                {error.text}
                {error.code && (
                  <span className="ml-2 font-mono text-[11px] text-muted-foreground">
                    {error.code}
                  </span>
                )}
              </p>
            </div>
          )}

          {/* 次级折叠入口：手动填写地址与 Token */}
          <div className="flex flex-col border-t border-border pt-3">
            <button
              type="button"
              data-testid="connect-manual-toggle"
              aria-expanded={manualOpen}
              onClick={() => {
                setManualOpen((prev) => !prev);
              }}
              className="inline-flex items-center gap-1.5 self-start text-[12.5px] font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
            >
              <ChevronRight
                aria-hidden="true"
                className={cn(
                  'size-3.5 transition-transform duration-[180ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                  manualOpen && 'rotate-90',
                )}
              />
              <span>
                {pick({
                  zh: '手动填写地址与 Token',
                  en: 'Enter address and token manually',
                })}
              </span>
            </button>

            <CollapsibleRegion open={manualOpen} slot="connect-manual-region">
              <form
                onSubmit={(event) => void submitManual(event)}
                className="flex flex-col gap-3 pt-3"
              >
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor={urlId} className="text-[12.5px]">
                    {pick({ zh: '服务端地址', en: 'Server URL' })}
                  </Label>
                  <Input
                    id={urlId}
                    data-testid="connect-manual-url"
                    value={baseUrl}
                    onChange={(event) => {
                      setUserEditedUrl(true);
                      setBaseUrl(event.target.value);
                    }}
                    placeholder="http://100.64.12.8:8765"
                    autoComplete="url"
                    spellCheck={false}
                    aria-invalid={baseUrl !== '' && !validAddress}
                    className="h-[34px] rounded-[7px] font-mono text-[12px]"
                  />
                </div>

                <div className="flex flex-col gap-1.5">
                  <Label htmlFor={tokenId} className="text-[12.5px]">
                    {pick({ zh: '访问 Token', en: 'Access token' })}
                  </Label>
                  <Input
                    id={tokenId}
                    data-testid="connect-manual-token"
                    type="password"
                    value={token}
                    onChange={(event) => {
                      setToken(event.target.value);
                    }}
                    placeholder="ello_dev_..."
                    autoComplete="off"
                    spellCheck={false}
                    aria-describedby={error ? errorId : undefined}
                    className="h-[34px] rounded-[7px] font-mono text-[12px]"
                  />
                </div>

                <Button
                  type="submit"
                  data-testid="connect-manual-submit"
                  disabled={busy !== null || !validAddress || !token.trim()}
                  className="h-[34px] w-full rounded-[7px]"
                >
                  {busy === 'manual' && <Loader2 className="animate-spin" />}
                  {pick({ zh: '测试并连接', en: 'Test & connect' })}
                </Button>
              </form>
            </CollapsibleRegion>
          </div>
        </div>
      </div>
    </div>
  );
}
