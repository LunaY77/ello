import {
  Check,
  CheckCircle2,
  Copy,
  ExternalLink,
  Loader2,
  RefreshCw,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';

import { HarnessIcon } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { queryKeys, useAgyAuthStatus, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  AgyAuthFlowStatus,
  AgySignInIntent,
  AgySignInPhase,
} from '@/lib/api';
import { desktopOpenExternalUrl } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

type PickFn = (labels: { zh: string; en: string }) => string;

const ACTIVE_PHASES = new Set<AgySignInPhase>([
  'starting',
  'waiting',
  'verifying',
]);

/** 将后端或 OAuth 原始失败信号归一化为清晰双语提示。 */
function formatSignInError(raw: string, pick: PickFn): string {
  const lowered = raw.toLowerCase();
  if (lowered.includes('subscription_required')) {
    return pick({
      zh: '当前 Google 账号没有有效的 Antigravity 订阅，请确认订阅状态后重试。',
      en: 'This Google account has no active Antigravity subscription.',
    });
  }
  if (lowered.includes('invalid_grant')) {
    return pick({
      zh: '授权码无效或已过期，请重新发起 Google 登录。',
      en: 'Authorization code is invalid or expired. Start sign-in again.',
    });
  }
  if (
    lowered.includes('tos_violation') ||
    lowered.includes('harness_tos_suspended')
  ) {
    return pick({
      zh: 'Antigravity 触发服务条款熔断，请检查账号状态或在引擎设置中复位熔断器。',
      en: 'Antigravity tripped the ToS safety breaker. Check your account or reset the breaker in Engines.',
    });
  }
  if (lowered.includes('access_denied')) {
    return pick({
      zh: 'Google 授权已被拒绝或取消。',
      en: 'Google authorization was denied or cancelled.',
    });
  }
  return raw;
}

/** 格式化登录流剩余有效期（`mm:ss`）；已过期或无法解析时返回 `null`。 */
function formatRemainingCountdown(
  expiresAt: string | null | undefined,
  nowMs: number,
): string | null {
  if (!expiresAt) return null;
  const targetMs = Date.parse(expiresAt);
  if (!Number.isFinite(targetMs)) return null;
  const remainingSec = Math.max(0, Math.ceil((targetMs - nowMs) / 1000));
  if (remainingSec <= 0) return '0:00';
  const mins = Math.floor(remainingSec / 60);
  const secs = remainingSec % 60;
  return `${mins}:${String(secs).padStart(2, '0')}`;
}

export interface AgySignInCardProps {
  /** 登录意图：首次登录（`sign_in`）或切换宿主账号（`change_account`）。 */
  intent?: AgySignInIntent;
  /** 初始/受控登录流状态（用于 Storybook、单测或已启动的外部登录流回显）。 */
  initialFlow?: AgyAuthFlowStatus | null;
  /** 挂载后若尚无活跃流程则立即自动发起 `POST /v1/harnesses/agy/auth/login`。 */
  autoStart?: boolean;
  /** 紧凑布局（用于嵌入会话内 `ResumeBanner`）。 */
  compact?: boolean;
  /** 登录流成功到达 `signedIn` 终态时回调（同一 `flow_id` 仅触发一次）。 */
  onSignedIn?: () => void;
  /** 用户取消或关闭登录卡片时回调。 */
  onCancel?: () => void;
  /** 可选覆盖：发起登录流（默认调用 `shell.api.startAgyAuthLogin`）。 */
  onStartLogin?: (intent: AgySignInIntent) => Promise<AgyAuthFlowStatus>;
  /** 可选覆盖：提交授权码或回调链接（默认调用 `shell.api.completeAgyAuthLogin`）。 */
  onCompleteLogin?: (
    flowId: string,
    codeOrUrl: string,
  ) => Promise<AgyAuthFlowStatus>;
  /** 可选覆盖：取消登录流（默认调用 `shell.api.cancelAgyAuthLogin`）。 */
  onCancelLogin?: (flowId: string) => Promise<AgyAuthFlowStatus | null>;
  /** 可选覆盖：打开外部浏览器（默认调用 `desktopOpenExternalUrl`）。 */
  onOpenBrowser?: (url: string) => void | Promise<void>;
  /** 可选覆盖：复制 OAuth 链接（默认写入剪贴板）。 */
  onCopyUrl?: (url: string) => void | Promise<void>;
  /** 供 Storybook / 单测注入固定时间戳，保证倒计时快照稳定。 */
  nowMsOverride?: number;
  className?: string;
}

/**
 * 可复用的 Antigravity 客户端内 Google 登录引导卡片（RFC-1C §2.3）：
 *
 * 状态机流转：`idle -> starting -> waiting -> verifying -> signedIn | failed | expired | cancelled`。
 * - 通过 `POST /v1/harnesses/agy/auth/login` 托管官方 `agy acp --login` 子进程，零自建 OAuth 密钥；
 * - 支持自动回调完成（通过 `useAgyAuthStatus` 2s 轮询 + Channel 1 SSE 失效联动）与手动粘贴授权码/回调 URL 两条路径；
 * - 严格遵循 DESIGN.md 中性克制红线：无大面积橙黄底色，无表单项下方灰字解释副标题，100% 语义 CSS Token。
 */
export function AgySignInCard({
  intent = 'sign_in',
  initialFlow = null,
  autoStart = false,
  compact = false,
  onSignedIn,
  onCancel,
  onStartLogin,
  onCompleteLogin,
  onCancelLogin,
  onOpenBrowser,
  onCopyUrl,
  nowMsOverride,
  className,
}: AgySignInCardProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const useLiveStatus = shell !== null && initialFlow === null;
  const authStatusQuery = useAgyAuthStatus(useLiveStatus);

  const [localFlow, setLocalFlow] = useState<AgyAuthFlowStatus | null>(
    initialFlow,
  );
  const [codeInput, setCodeInput] = useState('');
  const [starting, setStarting] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [copied, setCopied] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState<number>(() => nowMsOverride ?? Date.now());

  const notifiedFlowIdRef = useRef<string | null>(null);
  const autoStartedRef = useRef(false);
  const copyTimerRef = useRef<number | null>(null);

  // 合并服务端实时快照与本地状态：
  // 严禁复用服务端残留的旧终态流（cancelled / signedIn / failed / expired），
  // 仅当服务端快照与本卡片本次启动的 flow_id 一致，或本卡片尚无本地流且服务端正处于活跃态时才采纳。
  const remoteFlow = useLiveStatus
    ? (authStatusQuery.data?.flow ?? null)
    : null;
  const eligibleRemoteFlow =
    remoteFlow &&
    ((localFlow !== null && remoteFlow.flow_id === localFlow.flow_id) ||
      (localFlow === null && ACTIVE_PHASES.has(remoteFlow.phase)))
      ? remoteFlow
      : null;

  const flow: AgyAuthFlowStatus | null = (() => {
    if (initialFlow !== null && localFlow === initialFlow) return initialFlow;
    if (eligibleRemoteFlow) return eligibleRemoteFlow;
    return localFlow;
  })();

  const phase: AgySignInPhase | 'idle' = flow?.phase ?? 'idle';
  const isActive = flow !== null && ACTIVE_PHASES.has(flow.phase);

  // 挂载时若附着到外部已启动的活跃登录流（如从左下角浮层发起），立即锁定其 flow_id 以便追踪后续终态
  useEffect(() => {
    if (
      localFlow === null &&
      remoteFlow !== null &&
      ACTIVE_PHASES.has(remoteFlow.phase)
    ) {
      setLocalFlow(remoteFlow);
    }
  }, [localFlow, remoteFlow]);

  // 卸载时清理剪贴板复制提示定时器，防止未卸载组件更新状态
  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, []);

  // 同步外部受控 initialFlow 变更（Storybook Controls 切换时生效）
  useEffect(() => {
    setLocalFlow(initialFlow);
  }, [initialFlow]);

  // 倒计时每秒跳动（仅活跃流且未固定 nowMsOverride 时启用）
  useEffect(() => {
    if (nowMsOverride !== undefined) {
      setNowMs(nowMsOverride);
      return;
    }
    if (!isActive || !flow.expires_at) return;
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1_000);
    return () => {
      window.clearInterval(timer);
    };
  }, [flow?.expires_at, isActive, nowMsOverride]);

  // 登录成功终态只针对本卡片发起/附着的有效流程通知一次，并失效相关服务端查询缓存
  useEffect(() => {
    const ownedByCard =
      flow !== null &&
      (localFlow?.flow_id === flow.flow_id ||
        initialFlow?.flow_id === flow.flow_id);
    if (
      ownedByCard &&
      flow.phase === 'signedIn' &&
      notifiedFlowIdRef.current !== flow.flow_id
    ) {
      notifiedFlowIdRef.current = flow.flow_id;
      if (shell) {
        void shell.queryClient.invalidateQueries({
          queryKey: queryKeys.harnesses(),
        });
        void shell.queryClient.invalidateQueries({
          queryKey: queryKeys.agyAuth(),
        });
        void shell.queryClient.invalidateQueries({
          queryKey: queryKeys.agyQuota(),
        });
        void shell.queryClient.invalidateQueries({ queryKey: ['usage'] });
      }
      onSignedIn?.();
    }
  }, [flow, initialFlow?.flow_id, localFlow?.flow_id, onSignedIn, shell]);

  const handleStart = useCallback(async () => {
    if (starting) return;
    setStarting(true);
    setActionError(null);
    setCodeInput('');
    try {
      const next = onStartLogin
        ? await onStartLogin(intent)
        : shell
          ? await shell.api.startAgyAuthLogin({ intent })
          : null;
      if (!next) {
        setActionError(
          pick({
            zh: '未连接服务，无法启动 Google 登录。',
            en: 'Not connected to the server.',
          }),
        );
        return;
      }
      setLocalFlow(next);
      if (shell) {
        void shell.queryClient.invalidateQueries({
          queryKey: queryKeys.agyAuth(),
        });
      }
    } catch (error: unknown) {
      const msg = describeError(error).text;
      setActionError(formatSignInError(msg, pick));
    } finally {
      setStarting(false);
    }
  }, [intent, onStartLogin, pick, shell, starting]);

  // 按需自动发起登录流（例如从 ResumeBanner 或 EnginesSection 按钮点开时）
  useEffect(() => {
    if (!autoStart || autoStartedRef.current) return;
    if (flow !== null) {
      autoStartedRef.current = true;
      return;
    }
    if (!shell && !onStartLogin) return;
    autoStartedRef.current = true;
    void handleStart();
  }, [autoStart, flow, handleStart, onStartLogin, shell]);

  const handleOpenBrowser = useCallback(async () => {
    const url = flow?.url;
    if (!url) return;
    setActionError(null);
    if (onOpenBrowser) {
      await onOpenBrowser(url);
      return;
    }
    const outcome = await desktopOpenExternalUrl(url);
    if (outcome === 'rejected') {
      setActionError(
        pick({
          zh: '无法拉起系统浏览器，请复制链接手动打开。',
          en: 'Unable to open browser. Copy the link instead.',
        }),
      );
    }
  }, [flow?.url, onOpenBrowser, pick]);

  const handleCopyUrl = useCallback(async () => {
    const url = flow?.url;
    if (!url) return;
    try {
      if (onCopyUrl) {
        await onCopyUrl(url);
      } else if (typeof navigator !== 'undefined') {
        await navigator.clipboard.writeText(url);
      }
      setCopied(true);
      toast.success(
        pick({ zh: '已复制 Google 登录链接', en: 'Sign-in link copied' }),
      );
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1_800);
    } catch {
      setActionError(
        pick({
          zh: '复制失败，请手动选中链接复制。',
          en: 'Failed to copy link.',
        }),
      );
    }
  }, [flow?.url, onCopyUrl, pick]);

  const handleComplete = async (event: { preventDefault: () => void }) => {
    event.preventDefault();
    if (!flow || submitting) return;
    const trimmed = codeInput.trim();
    if (!trimmed) {
      setActionError(
        pick({
          zh: '请粘贴授权码或回调链接。',
          en: 'Paste the authorization code or callback URL.',
        }),
      );
      return;
    }
    setSubmitting(true);
    setActionError(null);
    try {
      const next = onCompleteLogin
        ? await onCompleteLogin(flow.flow_id, trimmed)
        : shell
          ? await shell.api.completeAgyAuthLogin({
              flow_id: flow.flow_id,
              code_or_url: trimmed,
            })
          : null;
      if (!next) return;
      setLocalFlow(next);
      if (shell) {
        void shell.queryClient.invalidateQueries({
          queryKey: queryKeys.agyAuth(),
        });
      }
    } catch (error: unknown) {
      const msg = describeError(error).text;
      setActionError(formatSignInError(msg, pick));
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async () => {
    if (cancelling) return;
    setActionError(null);
    if (flow && ACTIVE_PHASES.has(flow.phase)) {
      setCancelling(true);
      try {
        const next = onCancelLogin
          ? await onCancelLogin(flow.flow_id)
          : shell
            ? await shell.api.cancelAgyAuthLogin({ flow_id: flow.flow_id })
            : null;
        if (next) {
          setLocalFlow(next);
        }
        if (shell) {
          void shell.queryClient.invalidateQueries({
            queryKey: queryKeys.agyAuth(),
          });
        }
      } catch (error: unknown) {
        setActionError(describeError(error).text);
      } finally {
        setCancelling(false);
      }
    }
    onCancel?.();
  };

  const countdown =
    isActive && flow.expires_at
      ? formatRemainingCountdown(flow.expires_at, nowMs)
      : null;

  const heading =
    intent === 'change_account'
      ? pick({ zh: '切换 Google 账号', en: 'Switch Google account' })
      : pick({
          zh: 'Antigravity Google 登录',
          en: 'Antigravity Google sign-in',
        });

  const errorMessage =
    actionError ?? (flow?.error ? formatSignInError(flow.error, pick) : null);

  return (
    <div
      data-testid="agy-sign-in-card"
      data-phase={phase}
      className={cn(
        'rounded-[8px] border border-border bg-card text-xs text-foreground',
        compact ? 'p-3' : 'p-3.5',
        className,
      )}
    >
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <HarnessIcon engine="agy" size={15} />
          <span className="truncate font-medium text-foreground">
            {heading}
          </span>
          {phase === 'waiting' && (
            <span className="inline-flex h-5 shrink-0 items-center gap-1.5 rounded-[5px] bg-muted/70 px-1.5 text-[11px] font-medium text-foreground">
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-[var(--running)]"
              />
              <span>
                {pick({ zh: '等待授权', en: 'Waiting' })}
                {countdown ? ` · ${countdown}` : ''}
              </span>
            </span>
          )}
          {phase === 'starting' && (
            <span className="inline-flex h-5 shrink-0 items-center gap-1 rounded-[5px] bg-muted/70 px-1.5 text-[11px] text-muted-foreground">
              <Loader2 aria-hidden="true" className="size-3 animate-spin" />
              <span>{pick({ zh: '启动中', en: 'Starting' })}</span>
            </span>
          )}
          {phase === 'verifying' && (
            <span className="inline-flex h-5 shrink-0 items-center gap-1 rounded-[5px] bg-muted/70 px-1.5 text-[11px] text-foreground">
              <Loader2 aria-hidden="true" className="size-3 animate-spin" />
              <span>{pick({ zh: '验证中', en: 'Verifying' })}</span>
            </span>
          )}
          {phase === 'signedIn' && (
            <span className="inline-flex h-5 shrink-0 items-center gap-1 rounded-[5px] bg-muted/70 px-1.5 text-[11px] font-medium text-foreground">
              <CheckCircle2
                aria-hidden="true"
                className="size-3 text-[var(--success)]"
              />
              <span>{pick({ zh: '已登录', en: 'Signed in' })}</span>
            </span>
          )}
          {(phase === 'failed' || phase === 'expired') && (
            <span className="inline-flex h-5 shrink-0 items-center gap-1.5 rounded-[5px] bg-muted/70 px-1.5 text-[11px] font-medium text-[var(--destructive)]">
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-[var(--destructive)]"
              />
              <span>
                {phase === 'expired'
                  ? pick({ zh: '已超时', en: 'Expired' })
                  : pick({ zh: '登录失败', en: 'Failed' })}
              </span>
            </span>
          )}
          {phase === 'cancelled' && (
            <span className="inline-flex h-5 shrink-0 items-center gap-1.5 rounded-[5px] bg-muted/70 px-1.5 text-[11px] text-muted-foreground">
              <span>{pick({ zh: '已取消', en: 'Cancelled' })}</span>
            </span>
          )}
        </div>

        {onCancel && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={cancelling}
            aria-label={pick({ zh: '关闭登录卡片', en: 'Close sign-in card' })}
            onClick={() => {
              void handleCancel();
            }}
            className="size-6 p-0 text-muted-foreground hover:text-foreground"
          >
            <X aria-hidden="true" className="size-3.5" />
          </Button>
        )}
      </div>

      {/* Body by phase */}
      {phase === 'idle' && (
        <div className="mt-2.5 flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            loading={starting}
            data-testid="agy-signin-start-btn"
            onClick={() => {
              void handleStart();
            }}
          >
            <span>
              {intent === 'change_account'
                ? pick({ zh: '切换 Google 账号', en: 'Switch Google account' })
                : pick({ zh: '使用 Google 登录', en: 'Sign in with Google' })}
            </span>
          </Button>
          {onCancel && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                void handleCancel();
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
          )}
        </div>
      )}

      {phase === 'starting' && (
        <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-muted-foreground">
            <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
            <span>
              {pick({
                zh: '正在生成 Google 授权链接…',
                en: 'Preparing Google authorization link…',
              })}
            </span>
          </div>
          <Button
            type="button"
            variant="outline"
            size="xs"
            loading={cancelling}
            onClick={() => {
              void handleCancel();
            }}
          >
            {pick({ zh: '取消', en: 'Cancel' })}
          </Button>
        </div>
      )}

      {phase === 'waiting' && flow && (
        <div className="mt-2.5 flex flex-col gap-2.5">
          {flow.url && (
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                size="xs"
                data-testid="agy-signin-open-browser"
                onClick={() => {
                  void handleOpenBrowser();
                }}
              >
                <ExternalLink aria-hidden="true" className="size-3" />
                <span>
                  {pick({ zh: '在浏览器中打开', en: 'Open in browser' })}
                </span>
              </Button>
              <Button
                type="button"
                variant="outline"
                size="xs"
                data-testid="agy-signin-copy-url"
                onClick={() => {
                  void handleCopyUrl();
                }}
              >
                {copied ? (
                  <Check aria-hidden="true" className="size-3 text-success" />
                ) : (
                  <Copy aria-hidden="true" className="size-3" />
                )}
                <span>
                  {copied
                    ? pick({ zh: '已复制链接', en: 'Copied' })
                    : pick({ zh: '复制授权链接', en: 'Copy link' })}
                </span>
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                loading={cancelling}
                data-testid="agy-signin-cancel"
                onClick={() => {
                  void handleCancel();
                }}
              >
                {pick({ zh: '取消', en: 'Cancel' })}
              </Button>
            </div>
          )}

          <form
            onSubmit={(event) => {
              void handleComplete(event);
            }}
            className="flex flex-wrap items-center gap-2"
          >
            <input
              type="text"
              value={codeInput}
              disabled={submitting}
              aria-label={pick({
                zh: '授权码或回调链接',
                en: 'Authorization code or callback URL',
              })}
              aria-invalid={Boolean(actionError)}
              data-testid="agy-signin-code-input"
              placeholder={pick({
                zh: '粘贴授权码或回调链接…',
                en: 'Paste authorization code or callback URL…',
              })}
              onChange={(event) => {
                setCodeInput(event.target.value);
                if (actionError) setActionError(null);
              }}
              className="h-7 min-w-[180px] flex-1 rounded-[6px] border border-input bg-background px-2.5 font-mono text-[11px] text-foreground outline-none placeholder:font-sans placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30"
            />
            <Button
              type="submit"
              variant="outline"
              size="xs"
              loading={submitting}
              data-testid="agy-signin-submit-code"
              className="h-7 shrink-0 px-2.5"
            >
              {pick({ zh: '提交授权码', en: 'Verify code' })}
            </Button>
          </form>
        </div>
      )}

      {phase === 'verifying' && (
        <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-muted-foreground">
            <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
            <span>
              {pick({
                zh: '正在校验 Google 授权凭证…',
                en: 'Verifying Google authorization…',
              })}
            </span>
          </div>
          <Button
            type="button"
            variant="outline"
            size="xs"
            loading={cancelling}
            onClick={() => {
              void handleCancel();
            }}
          >
            {pick({ zh: '取消', en: 'Cancel' })}
          </Button>
        </div>
      )}

      {phase === 'signedIn' && (
        <div className="mt-2 flex items-center gap-1.5 text-foreground">
          <CheckCircle2
            aria-hidden="true"
            className="size-3.5 shrink-0 text-[var(--success)]"
          />
          <span>
            {pick({
              zh: 'Google 账号授权成功，Antigravity 已就绪。',
              en: 'Google account connected. Antigravity is ready.',
            })}
          </span>
        </div>
      )}

      {(phase === 'failed' || phase === 'expired' || phase === 'cancelled') && (
        <div className="mt-2.5 flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="xs"
            loading={starting}
            data-testid="agy-signin-retry"
            onClick={() => {
              void handleStart();
            }}
          >
            <RefreshCw aria-hidden="true" className="size-3" />
            <span>{pick({ zh: '重新登录', en: 'Try again' })}</span>
          </Button>
          {onCancel && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() => {
                void handleCancel();
              }}
            >
              {pick({ zh: '关闭', en: 'Dismiss' })}
            </Button>
          )}
        </div>
      )}

      {errorMessage && (
        <p
          role="alert"
          data-testid="agy-signin-error"
          className="mt-2 text-[11px] leading-relaxed [overflow-wrap:anywhere] text-[var(--destructive)]"
        >
          {errorMessage}
        </p>
      )}
    </div>
  );
}
