import { Laptop, Loader2 } from 'lucide-react';
import { useEffect, useId, useRef, useState, type SyntheticEvent } from 'react';

import { useConnection } from '../model/context';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  ApiError,
  isAbort,
  isAllowedBaseUrl,
  isLoopbackUrl,
  normalizeBaseUrl,
} from '@/lib/api';
import { describeError, type ErrorView } from '@/lib/errors';
import { DEFAULT_BASE_URL, type SavedConnection } from '@/store/prefs';
import { cn } from '@/utils/cn';

function localAddress(address: string): string {
  return isLoopbackUrl(address) ? address : DEFAULT_BASE_URL;
}

/**
 * 连接页：桌面版先给“使用这台 Mac 上的 Ello”（读本机服务的 Token），读不到时回落到手工填写；
 * Web 版只有手工填写。手工填写时先用 `/v1/health` 试一次（5s 超时 + 卸载取消），失败时提示原因。
 */
export function ConnectScreen({
  error: initialError,
  previous,
}: {
  error: ErrorView | null;
  previous: SavedConnection | null;
}) {
  const { credentials, connect, probe } = useConnection();
  const [baseUrl, setBaseUrl] = useState(previous?.baseUrl ?? DEFAULT_BASE_URL);
  const [token, setToken] = useState('');
  const [busy, setBusy] = useState<'local' | 'manual' | null>(null);
  const [error, setError] = useState<ErrorView | null>(initialError);
  const [manual, setManual] = useState(
    !credentials.localAvailable ||
      previous?.source === 'manual' ||
      initialError !== null,
  );
  const probeControllerRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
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

  const address = normalizeBaseUrl(baseUrl);
  const validAddress = isAllowedBaseUrl(address);
  const local = localAddress(address);

  const connectLocal = async () => {
    setBusy('local');
    setError(null);
    try {
      await connect({ source: 'local', baseUrl: local }, null);
    } catch (reason) {
      if (!mountedRef.current) return;
      setError(describeError(reason));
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
        setError(describeError(reason));
        setBusy(null);
        return;
      }
      // 非 401 错误（网络失败、超时、503）同样向用户显式提示，不再静默吞掉。
      setError(describeError(reason));
      setBusy(null);
      return;
    }
    try {
      await connect({ source: 'manual', baseUrl: address }, token.trim());
    } catch (reason) {
      if (!mountedRef.current) return;
      setError(describeError(reason));
    } finally {
      if (mountedRef.current) setBusy(null);
    }
  };

  return (
    <div className="flex h-dvh items-center justify-center overflow-y-auto bg-background p-6">
      <div className="flex w-full max-w-[calc(400rem/14)] flex-col gap-6">
        <div className="flex flex-col gap-1">
          <h1 className="text-xl font-medium">连接 Ello</h1>
          <p className="text-sm text-muted-foreground">
            App 经 Ello 服务的 HTTP API 读写，本机和远端用同一种方式连接。
          </p>
        </div>
        {credentials.localAvailable && (
          <button
            type="button"
            onClick={() => void connectLocal()}
            disabled={busy !== null}
            className="flex items-center gap-3 rounded-xl border border-input bg-card px-4 py-3 text-left transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-60"
          >
            {busy === 'local' ? (
              <Loader2
                aria-hidden
                className="size-5 animate-spin text-muted-foreground"
              />
            ) : (
              <Laptop aria-hidden className="size-5 text-muted-foreground" />
            )}
            <span className="flex flex-col">
              <span className="text-sm font-medium">
                使用这台 Mac 上的 Ello
              </span>
              <span className="text-xs text-muted-foreground">
                读取本机服务的 Token，连接 {local}
              </span>
            </span>
          </button>
        )}
        {error && (
          <p id={errorId} role="alert" className="text-sm text-destructive">
            {error.text}
            {error.code && (
              <span className="ml-2 font-mono text-2xs text-muted-foreground">
                {error.code}
              </span>
            )}
          </p>
        )}
        {credentials.localAvailable && !manual ? (
          <button
            type="button"
            onClick={() => {
              setManual(true);
            }}
            className="self-start text-sm text-link underline-offset-4 hover:underline"
          >
            连接远端的 Ello…
          </button>
        ) : (
          <form
            onSubmit={(event) => void submit(event)}
            className="flex flex-col gap-4"
          >
            <div className="flex flex-col gap-2">
              <Label htmlFor={urlId}>地址</Label>
              <Input
                id={urlId}
                value={baseUrl}
                onChange={(event) => {
                  setBaseUrl(event.target.value);
                }}
                placeholder={DEFAULT_BASE_URL}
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
                本机用 http://127.0.0.1:端口，远端必须是 https://。
              </p>
            </div>
            <div className="flex flex-col gap-2">
              <Label htmlFor={tokenId}>Token</Label>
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
                在服务所在的机器上运行{' '}
                <code className="font-mono">ello token</code> 获取。
              </p>
            </div>
            <Button
              type="submit"
              disabled={busy !== null || !validAddress || !token.trim()}
            >
              {busy === 'manual' && <Loader2 className="animate-spin" />}
              连接
            </Button>
          </form>
        )}
      </div>
    </div>
  );
}
