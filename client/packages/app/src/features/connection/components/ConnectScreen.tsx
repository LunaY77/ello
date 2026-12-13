import { AlertCircle, ChevronRight, Laptop, Loader2 } from 'lucide-react';
import { useEffect, useId, useRef, useState, type SyntheticEvent } from 'react';

import { useConnection } from '../model/context';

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
} from '@/lib/api';
import {
  getLocalApiPort,
  isElectronDesktop,
  sanitizeDesktopIpcErrorMessage,
} from '@/lib/desktop';
import { describeError, type ErrorView } from '@/lib/errors';
import type { MessageKey } from '@/lib/i18n';
import { isMac } from '@/lib/platform';
import { DEFAULT_BASE_URL, type SavedConnection } from '@/store/prefs';
import { cn } from '@/utils/cn';

const KEYCHAIN_ERROR_PATTERN =
  /safestorage|encryptstring|decryptstring|keychain|钥匙串|安全加密存储/i;

function localAddress(address: string, discoveredLocalUrl: string): string {
  return isLoopbackUrl(address) ? address : discoveredLocalUrl;
}

function formatConnectError(
  reason: unknown,
  t: (key: MessageKey) => string,
): ErrorView {
  const view = describeError(reason);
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
      aria-hidden
      className="inline-grid size-9 shrink-0 place-items-center rounded-xl border border-border bg-card text-foreground shadow-sm"
    >
      <svg
        viewBox="0 0 24 24"
        fill="none"
        className="size-4.5"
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

/**
 * 连接页：桌面版先给本机直连入口（macOS 显示「使用这台 Mac 上的 Ello」，Windows/Linux 显示「使用这台电脑上的 Ello」，
 * 自动发现 `$ELLO_HOME/config.toml` 本机端口并读 Token），
 * 读不到时回落到手工填写；Web 版只有手工填写。手工填写时先经 `/v1/health` 试探（Electron 下走主进程代理绕过 CORS）。
 */
export function ConnectScreen({
  error: initialError,
  previous,
}: {
  error: ErrorView | null;
  previous: SavedConnection | null;
}) {
  const { t } = useI18n();
  const { credentials, connect, probe } = useConnection();
  const [discoveredLocalUrl, setDiscoveredLocalUrl] =
    useState(DEFAULT_BASE_URL);
  const [baseUrl, setBaseUrl] = useState(previous?.baseUrl ?? DEFAULT_BASE_URL);
  const [userEditedUrl, setUserEditedUrl] = useState(false);
  const [token, setToken] = useState('');
  const [busy, setBusy] = useState<'local' | 'manual' | null>(null);
  const [error, setError] = useState<ErrorView | null>(() =>
    initialError
      ? {
          ...initialError,
          text: sanitizeDesktopIpcErrorMessage(initialError.text),
        }
      : null,
  );
  const [manual, setManual] = useState(
    !credentials.localAvailable ||
      previous?.source === 'manual' ||
      initialError !== null,
  );
  const probeControllerRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const userEditedUrlRef = useRef(userEditedUrl);
  userEditedUrlRef.current = userEditedUrl;
  const urlId = useId();
  const tokenId = useId();
  const errorId = useId();
  const urlHintId = useId();

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      probeControllerRef.current?.abort();
    };
  }, []);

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

  const address = normalizeBaseUrl(baseUrl);
  const validAddress = isAllowedBaseUrl(address);
  const local = localAddress(address, discoveredLocalUrl);

  const connectLocal = async () => {
    setBusy('local');
    setError(null);
    try {
      await connect({ source: 'local', baseUrl: local }, null);
    } catch (reason) {
      if (!mountedRef.current) return;
      setError(formatConnectError(reason, t));
      setManual(true);
    } finally {
      if (mountedRef.current) setBusy(null);
    }
  };

  const submit = async (event: SyntheticEvent) => {
    event.preventDefault();
    if (!validAddress || !token.trim()) return;
    probeControllerRef.current?.abort();
    const controller = new AbortController();
    probeControllerRef.current = controller;
    setBusy('manual');
    setError(null);
    try {
      await probe(address, token.trim(), controller.signal);
    } catch (reason) {
      if (!mountedRef.current || isAbort(reason)) return;
      if (reason instanceof ApiError && reason.unauthorized) {
        setError(formatConnectError(reason, t));
        setBusy(null);
        return;
      }
      // 非 401 错误（网络失败、超时、503）同样向用户显式提示，不再静默吞掉。
      setError(formatConnectError(reason, t));
      setBusy(null);
      return;
    }
    try {
      await connect({ source: 'manual', baseUrl: address }, token.trim());
    } catch (reason) {
      if (!mountedRef.current) return;
      setError(formatConnectError(reason, t));
    } finally {
      if (mountedRef.current) setBusy(null);
    }
  };

  return (
    <div className="app-drag-region flex h-dvh items-center justify-center overflow-y-auto bg-background p-6">
      <div className="app-no-drag flex w-full max-w-[calc(420rem/14)] flex-col gap-6 rounded-2xl border border-border bg-card p-6 shadow-sm">
        <div className="flex items-start gap-3.5">
          <ElloBrandMark />
          <div className="flex min-w-0 flex-col gap-1">
            <h1 className="text-xl font-medium tracking-tight text-foreground">
              {t('connect.title')}
            </h1>
            <p className="text-sm leading-relaxed text-muted-foreground">
              {t('connect.subtitle')}
            </p>
          </div>
        </div>

        {credentials.localAvailable && (
          <button
            type="button"
            onClick={() => void connectLocal()}
            disabled={busy !== null}
            className="group flex items-center gap-3 rounded-xl border border-border bg-background px-4 py-3.5 text-left transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-60"
          >
            <span className="inline-grid size-8 shrink-0 place-items-center rounded-lg bg-muted text-muted-foreground transition-colors group-hover:text-foreground">
              {busy === 'local' ? (
                <Loader2 aria-hidden className="size-4 animate-spin" />
              ) : (
                <Laptop aria-hidden className="size-4" />
              )}
            </span>
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="text-sm font-medium text-foreground">
                {t(isMac() ? 'connect.localTitleMac' : 'connect.localTitle')}
              </span>
              <span className="truncate font-mono text-xs text-muted-foreground">
                {t('connect.localDesc', { url: local })}
              </span>
            </span>
            <ChevronRight
              aria-hidden
              className="size-4 shrink-0 text-muted-foreground transition-transform duration-[120ms] group-hover:translate-x-0.5"
            />
          </button>
        )}

        {error && (
          <div
            id={errorId}
            role="alert"
            className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2.5 text-sm text-destructive"
          >
            <AlertCircle aria-hidden className="mt-0.5 size-4 shrink-0" />
            <p className="min-w-0 flex-1 break-words">
              {error.text}
              {error.code && (
                <span className="ml-2 font-mono text-2xs text-muted-foreground">
                  {error.code}
                </span>
              )}
            </p>
          </div>
        )}

        {credentials.localAvailable && !manual ? (
          <button
            type="button"
            onClick={() => {
              setManual(true);
            }}
            className="self-start text-sm text-link underline-offset-4 hover:underline"
          >
            {t('connect.remoteToggle')}
          </button>
        ) : (
          <form
            onSubmit={(event) => void submit(event)}
            className="flex flex-col gap-4 border-t border-border pt-4"
          >
            <div className="flex flex-col gap-2">
              <Label htmlFor={urlId}>{t('connect.addressLabel')}</Label>
              <Input
                id={urlId}
                value={baseUrl}
                onChange={(event) => {
                  setUserEditedUrl(true);
                  setBaseUrl(event.target.value);
                }}
                placeholder={discoveredLocalUrl}
                autoComplete="url"
                spellCheck={false}
                aria-invalid={baseUrl !== '' && !validAddress}
                aria-describedby={urlHintId}
              />
              <p
                id={urlHintId}
                className={cn(
                  'text-xs',
                  baseUrl !== '' && !validAddress
                    ? 'text-destructive'
                    : 'text-muted-foreground',
                )}
              >
                {t('connect.addressHint')}
              </p>
            </div>
            <div className="flex flex-col gap-2">
              <Label htmlFor={tokenId}>{t('connect.tokenLabel')}</Label>
              <Input
                id={tokenId}
                type="password"
                value={token}
                onChange={(event) => {
                  setToken(event.target.value);
                }}
                autoComplete="off"
                spellCheck={false}
                aria-describedby={error ? errorId : undefined}
              />
              <p className="text-xs text-muted-foreground">
                {t('connect.tokenHintPrefix')}{' '}
                <code className="rounded bg-muted px-1 py-0.5 font-mono text-foreground">
                  ello token
                </code>{' '}
                {t('connect.tokenHintSuffix')}
              </p>
            </div>
            <Button
              type="submit"
              disabled={busy !== null || !validAddress || !token.trim()}
            >
              {busy === 'manual' && <Loader2 className="animate-spin" />}
              {t('connect.submit')}
            </Button>
          </form>
        )}
      </div>
    </div>
  );
}
