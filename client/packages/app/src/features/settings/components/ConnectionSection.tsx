import { useEffect, useId, useState } from 'react';
import { toast } from 'sonner';

import { validateConnectionUrl } from './connection-validation';
import {
  SettingsGroup,
  SettingsInlineError,
  SettingsRow,
  SettingsSectionHeader,
  SettingsStatusBadge,
  type SettingsStatusTone,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Skeleton } from '@/components/ui/skeleton';
import { useConnection } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { describeError } from '@/lib/errors';
import { isMac } from '@/lib/platform';
import { useConnectionPhase, useHealth } from '@/store/connection';

/** C31 · 服务连接：统一迁入 SettingsGroup，含 3 档中性微标、URL/Token `aria-invalid` 校验与宽锁 `loading` 重试。 */
export function ConnectionSection() {
  const { pick } = useI18n();
  const { boot, connect, probe, disconnect } = useConnection();
  const health = useHealth();
  const phase = useConnectionPhase();

  const initialUrl = boot.kind === 'ready' ? boot.connection.baseUrl : '';
  const [urlDraft, setUrlDraft] = useState(initialUrl);
  const [tokenDraft, setTokenDraft] = useState('');
  const [urlError, setUrlError] = useState<string | null>(null);
  const [tokenError, setTokenError] = useState<string | null>(null);
  const [testing, setTesting] = useState(false);
  const [testError, setTestError] = useState<string | null>(null);
  const [testPassed, setTestPassed] = useState(false);

  const urlInputId = useId();
  const tokenInputId = useId();

  useEffect(() => {
    if (boot.kind === 'ready') {
      setUrlDraft(boot.connection.baseUrl);
    }
  }, [boot]);

  if (boot.kind === 'loading') {
    return (
      <div className="flex flex-col gap-5">
        <SettingsSectionHeader
          title={pick({ zh: '服务连接', en: 'Connection' })}
          description={pick({
            zh: '正在读取当前控制面连接与凭据状态…',
            en: 'Loading active control-plane connection details…',
          })}
        />
        <SettingsGroup title={pick({ zh: '连接状态', en: 'Status' })}>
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
      <div className="flex flex-col gap-5">
        <SettingsSectionHeader
          title={pick({ zh: '服务连接', en: 'Connection' })}
          description={pick({
            zh: '尚未建立控制面连接。',
            en: 'Not connected to a control-plane service.',
          })}
        />
        <SettingsGroup title={pick({ zh: '连接状态', en: 'Status' })}>
          <SettingsRow
            title={pick({ zh: '当前状态', en: 'State' })}
            control={
              <SettingsStatusBadge tone="neutral">
                {pick({ zh: '未配置', en: 'Not configured' })}
              </SettingsStatusBadge>
            }
          />
        </SettingsGroup>
      </div>
    );
  }

  const { connection } = boot;
  const local = connection.source === 'local';

  const statusTone: SettingsStatusTone =
    phase === 'live' && (!health || health.status === 'ok')
      ? 'ready'
      : phase === 'connecting'
        ? 'neutral'
        : 'error';
  const statusLabel =
    statusTone === 'ready'
      ? pick({ zh: '已就绪 · Online', en: 'Online' })
      : statusTone === 'neutral'
        ? pick({ zh: '连接中', en: 'Connecting' })
        : pick({ zh: '异常 / 离线', en: 'Offline' });

  const runProbeAndConnect = async () => {
    if (testing) return;
    const nextUrlError = validateConnectionUrl(urlDraft);
    const trimmedToken = tokenDraft.trim();
    const nextTokenError = !trimmedToken ? '请填写访问 Token' : null;
    setUrlError(nextUrlError);
    setTokenError(nextTokenError);
    setTestPassed(false);
    if (nextUrlError || nextTokenError) return;

    setTesting(true);
    setTestError(null);
    const normalizedUrl = urlDraft.trim().replace(/\/+$/, '');
    try {
      await probe(normalizedUrl, trimmedToken);
      await connect({ source: 'manual', baseUrl: normalizedUrl }, trimmedToken);
      setTestPassed(true);
      toast.success(
        pick({ zh: '连接验证通过并已切换', en: 'Connected successfully' }),
      );
    } catch (error) {
      const message = describeError(error).text;
      setTestError(message);
    } finally {
      setTesting(false);
    }
  };

  return (
    <div className="flex flex-col gap-5">
      <SettingsSectionHeader
        title={pick({ zh: '服务连接', en: 'Connection' })}
        description={pick({
          zh: '查看当前连接的 Ello 控制面端点、凭据来源，或测试并切换至其他服务端地址。',
          en: 'Inspect the active Ello control-plane endpoint, credential source, or verify a new server address.',
        })}
      />

      <SettingsGroup title={pick({ zh: '当前服务', en: 'Active service' })}>
        <SettingsRow
          title={pick({ zh: '连接状态', en: 'Status' })}
          description={
            health
              ? pick({
                  zh: `健康度 ${health.status} · 活跃运行 ${health.active_runs}`,
                  en: `Health ${health.status} · ${health.active_runs} active runs`,
                })
              : pick({
                  zh: '等待控制面健康检查响应',
                  en: 'Waiting for control-plane health response',
                })
          }
          control={
            <SettingsStatusBadge tone={statusTone}>
              {statusLabel}
            </SettingsStatusBadge>
          }
        />
        <SettingsRow
          title={pick({ zh: '地址', en: 'Endpoint' })}
          control={
            <span className="max-w-full min-w-0 text-left font-mono text-[12px] [overflow-wrap:anywhere] break-all text-foreground sm:max-w-[360px] sm:text-right">
              {connection.baseUrl}
            </span>
          }
        />
        <SettingsRow
          title="Token"
          control={
            <span className="max-w-full min-w-0 text-[12px] [overflow-wrap:anywhere] text-muted-foreground">
              {local
                ? pick({
                    zh: isMac()
                      ? '每次启动从这台 Mac 上的 Ello 读取'
                      : '每次启动从这台电脑上的 Ello 读取',
                    en: 'Loaded automatically from local Ello on startup',
                  })
                : pick({
                    zh: '手工填写，保存在本机',
                    en: 'Entered manually and stored locally',
                  })}
            </span>
          }
        />
        {health && (
          <SettingsRow
            title={pick({ zh: '服务版本', en: 'Server version' })}
            control={
              <span className="max-w-full min-w-0 font-mono text-[12px] [overflow-wrap:anywhere] break-all text-foreground tabular-nums sm:max-w-[360px] sm:text-right">
                {health.version} (API v{health.api_schema_version})
              </span>
            }
          />
        )}
      </SettingsGroup>

      <SettingsGroup
        title={pick({ zh: '测试或切换端点', en: 'Verify or switch endpoint' })}
        actions={
          testPassed ? (
            <span
              role="status"
              className="text-[11px] font-medium text-muted-foreground"
            >
              {pick({ zh: '连接已验证', en: 'Verified' })}
            </span>
          ) : undefined
        }
      >
        <div className="flex flex-col gap-3 px-4 py-3">
          <div className="flex flex-col gap-1">
            <label
              htmlFor={urlInputId}
              className="text-[12px] font-medium text-foreground"
            >
              {pick({ zh: '服务端地址', en: 'Server URL' })}
            </label>
            <Input
              id={urlInputId}
              type="url"
              value={urlDraft}
              aria-invalid={Boolean(urlError) || undefined}
              placeholder="http://127.0.0.1:8765"
              className="h-7 font-mono text-[12px]"
              onChange={(event) => {
                setUrlDraft(event.target.value);
                if (urlError) {
                  setUrlError(validateConnectionUrl(event.target.value));
                }
              }}
            />
            {urlError && (
              <p role="alert" className="text-[11px] text-[var(--destructive)]">
                {urlError}
              </p>
            )}
          </div>

          <div className="flex flex-col gap-1">
            <label
              htmlFor={tokenInputId}
              className="text-[12px] font-medium text-foreground"
            >
              {pick({ zh: '访问 Token', en: 'Access token' })}
            </label>
            <Input
              id={tokenInputId}
              type="password"
              value={tokenDraft}
              aria-invalid={Boolean(tokenError) || undefined}
              placeholder={pick({
                zh: '输入手动连接 Token',
                en: 'Enter access token',
              })}
              className="h-7 font-mono text-[12px]"
              onChange={(event) => {
                setTokenDraft(event.target.value);
                if (tokenError && event.target.value.trim()) {
                  setTokenError(null);
                }
              }}
            />
            {tokenError && (
              <p role="alert" className="text-[11px] text-[var(--destructive)]">
                {tokenError}
              </p>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-2 pt-0.5">
            <Button
              type="button"
              variant="outline"
              size="sm"
              loading={testing}
              onClick={() => {
                void runProbeAndConnect();
              }}
            >
              {pick({ zh: '测试并连接', en: 'Test & connect' })}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                void disconnect();
              }}
            >
              {pick({ zh: '更改连接', en: 'Change connection' })}
            </Button>
            {!local && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => {
                  void disconnect(true);
                }}
              >
                {pick({
                  zh: '断开并清除 Token',
                  en: 'Disconnect & clear token',
                })}
              </Button>
            )}
          </div>
        </div>

        {testError && (
          <SettingsInlineError
            message={pick({
              zh: '连接测试失败',
              en: 'Connection test failed',
            })}
            detail={testError}
            retrying={testing}
            retryLabel={pick({ zh: '重试', en: 'Retry' })}
            onRetry={() => {
              void runProbeAndConnect();
            }}
          />
        )}
      </SettingsGroup>
    </div>
  );
}
