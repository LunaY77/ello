import { useQueryClient } from '@tanstack/react-query';
import { Check, Copy, Loader2, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { encodeQrMatrix, queryKeys, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type { DeviceRole, PairingCodeResponse } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

const DEFAULT_PAIRING_TTL_SECONDS = 300;

function formatCountdown(seconds: number): string {
  const safe = Math.max(0, Math.floor(seconds));
  const mins = Math.floor(safe / 60);
  const secs = safe % 60;
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
}

function secondsUntil(expiresAtIso: string): number {
  const ts = Date.parse(expiresAtIso);
  if (!Number.isFinite(ts)) return DEFAULT_PAIRING_TTL_SECONDS;
  return Math.max(0, Math.ceil((ts - Date.now()) / 1000));
}

export interface AddDeviceModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** 仅用于测试/Storybook 指定初始角色。 */
  initialRole?: DeviceRole;
  /** 仅用于 Storybook 注入静态配对码响应，免后端请求。 */
  initialCodeOverride?: PairingCodeResponse | null;
  /** 仅用于 Storybook 锁定倒计时秒数，确保截图视觉确定性。 */
  remainingSecondsOverride?: number;
}

/**
 * RFC-3A Wave 3 场景 4：「添加设备」一次性配对码弹窗。
 *
 * - 对称调用 `useNativeBrowserOcclusion(open)` 避让 Electron 原生 `WebContentsView`；
 * - 零控件下方灰色解释段落；
 * - 双主题固定纯白底板高对比 SVG QR 码（纯本地零依赖 ISO/IEC 18004 编码）；
 * - 切换角色、点「作废」或关闭未消费弹窗时自动调用 `DELETE /v1/pairing/codes/{pair_id}`；
 * - 监听 Global SSE `device.created` 自动确认消费成功并刷新设备清单。
 */
export function AddDeviceModal({
  open,
  onOpenChange,
  initialRole = 'ui_client',
  initialCodeOverride,
  remainingSecondsOverride,
}: AddDeviceModalProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();

  const [role, setRole] = useState<DeviceRole>(initialRole);
  const [label, setLabel] = useState('');
  const [code, setCode] = useState<PairingCodeResponse | null>(
    initialCodeOverride ?? null,
  );
  const [loading, setLoading] = useState(false);
  const [issueError, setIssueError] = useState<string | null>(null);
  const [remainingSeconds, setRemainingSeconds] = useState<number>(() =>
    remainingSecondsOverride !== undefined
      ? remainingSecondsOverride
      : initialCodeOverride
        ? secondsUntil(initialCodeOverride.expires_at)
        : DEFAULT_PAIRING_TTL_SECONDS,
  );
  const [copied, setCopied] = useState(false);
  const [pairedDeviceName, setPairedDeviceName] = useState<string | null>(null);

  const activePairIdRef = useRef<string | null>(
    initialCodeOverride?.pair_id ?? null,
  );
  const activeRoleRef = useRef<DeviceRole>(role);
  activeRoleRef.current = role;
  const consumedRef = useRef(false);
  const copyTimerRef = useRef<number | null>(null);
  const issuedLabelRef = useRef('');
  const issueSeqRef = useRef(0);

  useNativeBrowserOcclusion(open);

  const revokeQuietly = useCallback(
    (pairId: string | null) => {
      if (!pairId || !shell || initialCodeOverride !== undefined) return;
      if (activePairIdRef.current === pairId) {
        activePairIdRef.current = null;
      }
      void shell.api.revokePairingCode(pairId).catch(() => undefined);
    },
    [initialCodeOverride, shell],
  );

  const issueCode = useCallback(
    async (targetRole: DeviceRole, targetLabel: string) => {
      if (initialCodeOverride !== undefined) {
        setCode(initialCodeOverride);
        activePairIdRef.current = initialCodeOverride?.pair_id ?? null;
        return;
      }
      if (!shell) return;

      const prevPairId = !consumedRef.current ? activePairIdRef.current : null;
      if (prevPairId) {
        revokeQuietly(prevPairId);
      }

      const seq = issueSeqRef.current + 1;
      issueSeqRef.current = seq;
      consumedRef.current = false;
      setPairedDeviceName(null);
      setLoading(true);
      setIssueError(null);
      const trimmedLabel = targetLabel.trim();
      issuedLabelRef.current = trimmedLabel;

      try {
        const created = await shell.api.createPairingCode({
          role: targetRole,
          label: trimmedLabel || null,
          transport_hint: 'direct',
          ttl_seconds: DEFAULT_PAIRING_TTL_SECONDS,
        });
        if (issueSeqRef.current !== seq) {
          // 已被更新的角色切换或关闭动作取代，立即作废过时配对码
          void shell.api
            .revokePairingCode(created.pair_id)
            .catch(() => undefined);
          return;
        }
        activePairIdRef.current = created.pair_id;
        setCode(created);
        setRemainingSeconds(
          remainingSecondsOverride ?? secondsUntil(created.expires_at),
        );
      } catch (reason) {
        if (issueSeqRef.current !== seq) return;
        setCode(null);
        setIssueError(describeError(reason).text);
      } finally {
        if (issueSeqRef.current === seq) {
          setLoading(false);
        }
      }
    },
    [initialCodeOverride, remainingSecondsOverride, revokeQuietly, shell],
  );

  // 打开弹窗时自动签发初始配对码；关闭时自动清理未消费配对码
  useEffect(() => {
    if (!open) {
      if (!consumedRef.current && activePairIdRef.current) {
        revokeQuietly(activePairIdRef.current);
      }
      issueSeqRef.current += 1;
      return;
    }
    setRole(initialRole);
    setLabel('');
    setCopied(false);
    setPairedDeviceName(null);
    void issueCode(initialRole, '');
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, [open, initialRole, issueCode, revokeQuietly]);

  // 组件卸载兜底作废未消费配对码
  useEffect(() => {
    return () => {
      if (!consumedRef.current && activePairIdRef.current) {
        revokeQuietly(activePairIdRef.current);
      }
    };
  }, [revokeQuietly]);

  // 1s 倒计时刷新
  useEffect(() => {
    if (
      !open ||
      !code ||
      pairedDeviceName !== null ||
      remainingSecondsOverride !== undefined
    ) {
      return;
    }
    const tick = () => {
      setRemainingSeconds(secondsUntil(code.expires_at));
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => {
      window.clearInterval(timer);
    };
  }, [open, code, pairedDeviceName, remainingSecondsOverride]);

  // 监听 Global SSE `device.created`：新设备完成配对后自动切为成功态并刷新设备列表
  useEffect(() => {
    if (!open || !shell || initialCodeOverride !== undefined) return;
    return shell.onChanges((payload) => {
      if (payload === 'reset') return;
      const currentPairId = activePairIdRef.current;
      if (!currentPairId || consumedRef.current) return;

      for (const delta of payload) {
        if (delta.entity !== 'device' || delta.op !== 'created') continue;
        const rawPairId =
          typeof delta.payload.pair_id === 'string'
            ? delta.payload.pair_id
            : typeof delta.payload.pairing_session_id === 'string'
              ? delta.payload.pairing_session_id
              : null;
        const deltaRole =
          typeof delta.payload.role === 'string' ? delta.payload.role : null;
        const matches =
          rawPairId !== null
            ? rawPairId === currentPairId
            : deltaRole === activeRoleRef.current;
        if (!matches) continue;

        consumedRef.current = true;
        activePairIdRef.current = null;
        const name =
          typeof delta.payload.name === 'string' && delta.payload.name.trim()
            ? delta.payload.name.trim()
            : delta.entity_id;
        setPairedDeviceName(name);
        void queryClient.invalidateQueries({ queryKey: queryKeys.devices() });
        void queryClient.invalidateQueries({ queryKey: queryKeys.hosts() });
        break;
      }
    });
  }, [open, shell, queryClient, initialCodeOverride]);

  const qrMatrix = useMemo(() => {
    if (!code?.uri) return null;
    try {
      return encodeQrMatrix(code.uri);
    } catch {
      return null;
    }
  }, [code?.uri]);

  const isExpired =
    pairedDeviceName === null && code !== null && remainingSeconds <= 0;
  const isWarning = !isExpired && remainingSeconds > 0 && remainingSeconds < 30;

  const handleRoleSwitch = (nextRole: DeviceRole) => {
    if (nextRole === role) return;
    setRole(nextRole);
    setCopied(false);
    void issueCode(nextRole, label);
  };

  const handleCommitLabel = () => {
    if (!open || pairedDeviceName !== null) return;
    if (label.trim() === issuedLabelRef.current) return;
    void issueCode(role, label);
  };

  const handleCopy = async () => {
    if (!code?.uri) return;
    try {
      await copyText(code.uri);
      setCopied(true);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        setCopied(false);
        copyTimerRef.current = null;
      }, 1500);
    } catch {
      toast.error(pick({ zh: '复制失败', en: 'Copy failed' }));
    }
  };

  const handleRevokeAndClose = () => {
    if (!consumedRef.current && activePairIdRef.current) {
      revokeQuietly(activePairIdRef.current);
    }
    onOpenChange(false);
  };

  const handleOpenChange = (nextOpen: boolean) => {
    if (!nextOpen && !consumedRef.current && activePairIdRef.current) {
      revokeQuietly(activePairIdRef.current);
    }
    onOpenChange(nextOpen);
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        aria-describedby={undefined}
        data-testid="add-device-modal"
        className="w-full max-w-[396px] min-w-0 grid-cols-[minmax(0,1fr)] gap-3.5 overflow-hidden rounded-[14px] border-border bg-popover p-5 shadow-lg sm:max-w-[396px]"
      >
        {/* 顶栏：标题（零副标题灰字） */}
        <DialogTitle className="min-w-0 pr-6 text-[15px] font-semibold tracking-[-0.01em] text-foreground">
          {pick({ zh: '添加设备', en: 'Add device' })}
        </DialogTitle>

        {/* 角色双选项分段控件：客户端 | 执行节点 */}
        <div
          role="group"
          aria-label={pick({ zh: '设备角色', en: 'Device role' })}
          className="grid w-full min-w-0 grid-cols-2 gap-0.5 rounded-[8px] border border-border bg-muted p-0.5"
        >
          <button
            type="button"
            data-testid="add-device-role-client"
            aria-pressed={role === 'ui_client'}
            onClick={() => {
              handleRoleSwitch('ui_client');
            }}
            className={cn(
              'flex h-7 min-w-0 items-center justify-center rounded-[6px] text-[12.5px] font-medium transition-[background-color,color,box-shadow] duration-[140ms] focus-visible:outline-2 focus-visible:outline-offset-[-1px] focus-visible:outline-ring',
              role === 'ui_client'
                ? 'bg-popover text-foreground shadow-sm dark:bg-accent'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {pick({ zh: '客户端', en: 'Client' })}
          </button>
          <button
            type="button"
            data-testid="add-device-role-node"
            aria-pressed={role === 'execution_node'}
            onClick={() => {
              handleRoleSwitch('execution_node');
            }}
            className={cn(
              'flex h-7 min-w-0 items-center justify-center rounded-[6px] text-[12.5px] font-medium transition-[background-color,color,box-shadow] duration-[140ms] focus-visible:outline-2 focus-visible:outline-offset-[-1px] focus-visible:outline-ring',
              role === 'execution_node'
                ? 'bg-popover text-foreground shadow-sm dark:bg-accent'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {pick({ zh: '执行节点', en: 'Execution node' })}
          </button>
        </div>

        {/* 可选设备名称输入框（直接以 placeholder 承载语境，零下方灰字） */}
        <Input
          data-testid="add-device-label-input"
          aria-label={
            role === 'ui_client'
              ? pick({ zh: '设备名称', en: 'Device name' })
              : pick({ zh: '节点名称', en: 'Node name' })
          }
          value={label}
          onChange={(event) => {
            setLabel(event.target.value);
          }}
          onBlur={handleCommitLabel}
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault();
              handleCommitLabel();
            }
          }}
          placeholder={
            role === 'ui_client'
              ? pick({
                  zh: '设备名称（可选，如 Pixel 9）',
                  en: 'Device name (optional, e.g. Pixel 9)',
                })
              : pick({
                  zh: '节点名称（可选，如 MacBook Pro）',
                  en: 'Node name (optional, e.g. MacBook Pro)',
                })
          }
          className="h-[34px] w-full min-w-0 rounded-[7px] text-[13px]"
        />

        {/* QR 码与配对链接舞台 */}
        {pairedDeviceName !== null ? (
          <div
            data-testid="add-device-paired-success"
            className="security-surface flex w-full min-w-0 flex-col items-center gap-2 overflow-hidden rounded-[10px] border border-border px-4 py-8 text-center"
          >
            <div className="flex items-center gap-2 text-[14px] font-semibold text-foreground">
              <span
                aria-hidden="true"
                className="size-[7px] shrink-0 rounded-full bg-[var(--success)]"
              />
              <span>{pick({ zh: '已配对成功', en: 'Device paired' })}</span>
            </div>
            <span className="max-w-full truncate font-mono text-[12px] text-muted-foreground">
              {pairedDeviceName}
            </span>
          </div>
        ) : (
          <div
            data-testid="add-device-qr-stage"
            className="flex w-full min-w-0 flex-col items-center gap-3 overflow-hidden rounded-[10px] border border-border bg-card p-3.5"
          >
            {/* 双主题固定纯白底板高对比 QR 码（10px 静区 + 锐利 SVG 路径） */}
            <div
              data-testid="add-device-qr-frame"
              className="relative flex size-[196px] shrink-0 items-center justify-center rounded-[10px] border border-border bg-white p-[10px]"
            >
              {loading ? (
                <Loader2
                  aria-label={pick({ zh: '正在生成配对码', en: 'Generating' })}
                  className="size-6 animate-spin text-black"
                />
              ) : issueError ? (
                <div className="flex flex-col items-center gap-2 px-2 text-center">
                  <span className="text-[12px] text-black">{issueError}</span>
                  <Button
                    type="button"
                    size="sm"
                    onClick={() => {
                      void issueCode(role, label);
                    }}
                  >
                    {pick({ zh: '重试', en: 'Retry' })}
                  </Button>
                </div>
              ) : qrMatrix ? (
                <svg
                  data-testid="add-device-qr-svg"
                  viewBox={`0 0 ${qrMatrix.size} ${qrMatrix.size}`}
                  shapeRendering="crispEdges"
                  role="img"
                  aria-label={pick({
                    zh: '设备配对二维码',
                    en: 'Pairing QR code',
                  })}
                  className={cn('block size-full', isExpired && 'opacity-20')}
                >
                  <path d={qrMatrix.svgPath} className="fill-black" />
                </svg>
              ) : null}

              {isExpired && !loading && (
                <div className="absolute inset-0 flex items-center justify-center rounded-[9px] bg-background/85">
                  <Button
                    type="button"
                    size="sm"
                    data-testid="add-device-regenerate-btn"
                    onClick={() => {
                      void issueCode(role, label);
                    }}
                    className="h-8 gap-1.5 rounded-[7px]"
                  >
                    <RefreshCw aria-hidden="true" className="size-3.5" />
                    {pick({ zh: '重新生成', en: 'Regenerate' })}
                  </Button>
                </div>
              )}
            </div>

            {/* 一行式复制条 */}
            <div
              data-testid="add-device-uri-bar"
              className="flex h-[34px] w-full min-w-0 items-center justify-between gap-2 overflow-hidden rounded-[8px] border border-border bg-background pr-1 pl-2.5"
            >
              <span
                data-testid="add-device-uri-text"
                title={code?.uri}
                className="block w-0 min-w-0 flex-1 truncate font-mono text-[11.5px] text-muted-foreground select-all"
              >
                {code?.uri ?? 'ello://pair?v=1&...'}
              </span>
              <button
                type="button"
                data-testid="add-device-copy-btn"
                disabled={!code?.uri || isExpired}
                onClick={() => {
                  void handleCopy();
                }}
                className="ello-press inline-flex h-[24px] shrink-0 items-center gap-1 rounded-[5px] border border-border bg-transparent px-2 text-[12px] font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring disabled:opacity-45"
              >
                {copied ? (
                  <>
                    <Check aria-hidden="true" className="size-3" />
                    <span>{pick({ zh: '已复制', en: 'Copied' })}</span>
                  </>
                ) : (
                  <>
                    <Copy aria-hidden="true" className="size-3" />
                    <span>{pick({ zh: '复制', en: 'Copy' })}</span>
                  </>
                )}
              </button>
            </div>
          </div>
        )}

        {/* 底栏：左侧 tabular-nums 倒计时徽标，右侧「作废」+「完成」 */}
        <div
          data-testid="add-device-footer"
          className="flex w-full min-w-0 items-center justify-between gap-2 pt-0.5"
        >
          <div className="flex items-center gap-2">
            {pairedDeviceName === null && (
              <span
                data-testid="add-device-countdown"
                className="inline-flex h-6 items-center gap-1.5 rounded-[6px] border border-border bg-secondary px-2 font-mono text-[12px] font-medium text-foreground tabular-nums"
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    'size-[7px] shrink-0 rounded-full',
                    isExpired
                      ? 'bg-[var(--destructive)]'
                      : isWarning
                        ? 'bg-[var(--warning-dot)]'
                        : 'bg-[var(--success)]',
                  )}
                />
                <span>
                  {isExpired
                    ? pick({ zh: '已过期', en: 'Expired' })
                    : formatCountdown(remainingSeconds)}
                </span>
              </span>
            )}
          </div>

          <div className="flex items-center gap-2">
            {pairedDeviceName === null && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="add-device-revoke-btn"
                onClick={handleRevokeAndClose}
                className="h-7 rounded-[6px] px-2.5 text-[12px]"
              >
                {pick({ zh: '作废', en: 'Revoke' })}
              </Button>
            )}
            <Button
              type="button"
              size="sm"
              data-testid="add-device-done-btn"
              onClick={() => {
                handleOpenChange(false);
              }}
              className="h-7 rounded-[6px] px-3 text-[12px]"
            >
              {pick({ zh: '完成', en: 'Done' })}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
