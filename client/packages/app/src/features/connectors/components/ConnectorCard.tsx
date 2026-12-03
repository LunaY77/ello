import {
  AlertTriangle,
  Check,
  ChevronDown,
  Plug,
  Power,
  Trash2,
  UserPlus,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import {
  queryKeys,
  useConnectorWhitelist,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, Connector, UpdateConnectorInput } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

interface ConnectorCardProps {
  connector: Connector;
  bots: readonly Bot[];
  defaultExpanded?: boolean;
  onUpdate: (
    patch: Partial<Omit<UpdateConnectorInput, 'expected_revision'>>,
    toastMessage?: string,
  ) => void;
  onToggleBotAcl: (botId: string, currentlyAllowed: boolean) => void;
  onLifecycle: (action: 'start' | 'stop' | 'probe') => void;
}

/** 单个连接器卡片：状态、错误诊断条、只写不回显密钥输入、白名单成员 CRUD 与 Bot 路由权限。 */
export function ConnectorCard({
  connector,
  bots,
  defaultExpanded = false,
  onUpdate,
  onToggleBotAcl,
  onLifecycle,
}: ConnectorCardProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const [cfgOpen, setCfgOpen] = useState(defaultExpanded);
  const [endpointDraft, setEndpointDraft] = useState(connector.endpoint ?? '');
  const [secretDraft, setSecretDraft] = useState('');
  const [peerIdDraft, setPeerIdDraft] = useState('');
  const [peerNameDraft, setPeerNameDraft] = useState('');
  const [addingPeer, setAddingPeer] = useState(false);

  const { members: whitelistMembers, refetch: refetchWhitelist } =
    useConnectorWhitelist(connector.id, cfgOpen);

  useEffect(() => {
    setEndpointDraft(connector.endpoint ?? '');
  }, [connector.endpoint]);

  const isConnected = connector.connection_state === 'connected';
  const isError = connector.connection_state === 'error';
  const allowedBotIds = connector.allowed_bot_ids;
  const defaultBotObj = bots.find((b) => b.id === connector.default_bot_id);
  const defaultBotHandle =
    defaultBotObj?.handle ?? connector.default_bot_id ?? '—';

  const subtitle =
    connector.kind === 'qq'
      ? `OneBot v11 · ${connector.endpoint ?? ''}`
      : connector.kind === 'feishu'
        ? `${t('conn.longConn')}${connector.app_id ? ` · ${connector.app_id}` : ''}`
        : connector.endpoint || t('conn.longConn');

  const commitEndpoint = () => {
    const trimmed = endpointDraft.trim();
    if (!trimmed || trimmed === connector.endpoint) return;
    onUpdate({ endpoint: trimmed });
  };

  const commitSecret = () => {
    const trimmed = secretDraft.trim();
    if (!trimmed) return;
    onUpdate(
      { app_secret: trimmed },
      pick({
        zh: '已更新凭据（只写不回显）',
        en: 'Secret updated (write-only)',
      }),
    );
    setSecretDraft('');
  };

  const handleAddWhitelist = async () => {
    const peerId = peerIdDraft.trim();
    if (!shell || !peerId || addingPeer) return;
    setAddingPeer(true);
    try {
      await shell.api.addConnectorWhitelist(connector.id, {
        peer_id: peerId,
        display_name: peerNameDraft.trim() || peerId,
        peer_kind: 'dm',
        note: '',
      });
      setPeerIdDraft('');
      setPeerNameDraft('');
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.connectorWhitelist(connector.id),
      });
      await shell.queryClient.invalidateQueries({ queryKey: ['connectors'] });
      await refetchWhitelist();
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setAddingPeer(false);
    }
  };

  const handleRemoveWhitelist = async (peerId: string) => {
    if (!shell) return;
    try {
      await shell.api.removeConnectorWhitelist(connector.id, peerId);
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.connectorWhitelist(connector.id),
      });
      await shell.queryClient.invalidateQueries({ queryKey: ['connectors'] });
      await refetchWhitelist();
    } catch (error) {
      toast.error(describeError(error).text);
    }
  };

  const badgeTone =
    connector.kind === 'qq'
      ? 'bg-primary/10 text-link'
      : connector.kind === 'feishu'
        ? 'bg-diff-add-bg text-diff-add-fg'
        : 'bg-muted text-muted-foreground';

  return (
    <article
      aria-labelledby={`cc-${connector.id}`}
      className="overflow-hidden rounded-xl border border-border bg-card shadow-sm"
    >
      {/* Card header */}
      <div className="flex flex-wrap items-center gap-3 px-4 py-3.5 sm:flex-nowrap">
        <span
          aria-hidden="true"
          className={cn(
            'flex size-9 shrink-0 items-center justify-center rounded-lg text-xs font-semibold',
            badgeTone,
          )}
        >
          {connector.mark ? connector.mark : <Plug className="size-4" />}
        </span>

        <div className="min-w-0 flex-1">
          <div
            id={`cc-${connector.id}`}
            className="truncate text-sm font-medium text-foreground"
          >
            {connector.name}
          </div>
          <div className="truncate font-mono text-xs text-muted-foreground">
            {subtitle}
          </div>
        </div>

        <span
          className={cn(
            'inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-2xs font-medium',
            isConnected
              ? 'bg-diff-add-bg text-diff-add-fg'
              : isError
                ? 'bg-destructive/15 text-destructive'
                : 'bg-muted text-muted-foreground',
          )}
        >
          <span
            aria-hidden="true"
            className={cn(
              'size-1.5 rounded-full',
              isConnected
                ? 'bg-success'
                : isError
                  ? 'bg-destructive'
                  : 'bg-muted-foreground/60',
            )}
          />
          <span>
            {isConnected
              ? t('conn.connected')
              : connector.connection_state === 'connecting'
                ? pick({ zh: '连接中…', en: 'Connecting…' })
                : isError
                  ? pick({ zh: '连接异常', en: 'Error' })
                  : t('conn.notConnected')}
          </span>
        </span>

        <Button
          type="button"
          variant="ghost"
          size="xs"
          onClick={() => {
            onLifecycle(isConnected ? 'stop' : 'start');
          }}
          title={
            isConnected
              ? pick({ zh: '断开连接器', en: 'Disconnect' })
              : pick({ zh: '启动连接器', en: 'Connect' })
          }
        >
          <Power className="size-3.5" />
        </Button>

        <Button
          type="button"
          variant="ghost"
          size="xs"
          aria-expanded={cfgOpen}
          onClick={() => {
            setCfgOpen((prev) => !prev);
          }}
          className="gap-1"
        >
          <span>{t('conn.cfg')}</span>
          <ChevronDown
            className={cn(
              'size-3.5 transition-transform',
              cfgOpen && 'rotate-180',
            )}
          />
        </Button>
      </div>

      {/* Diagnostic error strip */}
      {connector.last_error && (
        <div
          role="alert"
          className="flex items-start gap-2 border-t border-destructive/30 bg-destructive/10 px-4 py-2 text-xs text-destructive"
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="min-w-0 flex-1 font-mono break-words">
            {connector.last_error}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={() => {
              onLifecycle('probe');
            }}
          >
            {pick({ zh: '自检', en: 'Probe' })}
          </Button>
        </div>
      )}

      {/* Expandable connection configuration + write-only secret + whitelist CRUD */}
      {cfgOpen && (
        <div className="flex flex-col gap-3 border-t border-border bg-muted/30 px-4 py-3 text-xs">
          <div className="grid grid-cols-1 gap-x-4 gap-y-2.5 sm:grid-cols-[120px_1fr] sm:items-center">
            {connector.kind === 'qq' && (
              <>
                <span className="text-muted-foreground">
                  {t('conn.wsMode')}
                </span>
                <div>
                  <div
                    role="group"
                    aria-label={t('conn.wsMode')}
                    className="inline-flex rounded-md border border-border bg-background p-0.5"
                  >
                    <button
                      type="button"
                      aria-pressed={connector.transport_mode === 'forward'}
                      onClick={() => {
                        onUpdate({ transport_mode: 'forward' });
                      }}
                      className={cn(
                        'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                        connector.transport_mode === 'forward'
                          ? 'bg-accent text-accent-foreground'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {t('conn.fwdWs')}
                    </button>
                    <button
                      type="button"
                      aria-pressed={connector.transport_mode === 'reverse'}
                      onClick={() => {
                        onUpdate({ transport_mode: 'reverse' });
                      }}
                      className={cn(
                        'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                        connector.transport_mode === 'reverse'
                          ? 'bg-accent text-accent-foreground'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {t('conn.revWs')}
                    </button>
                  </div>
                </div>

                <label
                  htmlFor={`ep-${connector.id}`}
                  className="text-muted-foreground"
                >
                  {t('conn.endpoint')}
                </label>
                <div>
                  <Input
                    id={`ep-${connector.id}`}
                    value={endpointDraft}
                    onChange={(event) => {
                      setEndpointDraft(event.target.value);
                    }}
                    onBlur={commitEndpoint}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter') {
                        event.currentTarget.blur();
                      }
                    }}
                    className="h-8 max-w-sm font-mono text-xs"
                  />
                </div>
              </>
            )}

            {connector.app_id && (
              <>
                <span className="text-muted-foreground">{t('conn.appId')}</span>
                <span className="font-mono text-foreground">
                  {connector.app_id}
                </span>
              </>
            )}

            <label
              htmlFor={`sec-${connector.id}`}
              className="text-muted-foreground"
            >
              {pick({ zh: '应用密钥', en: 'App secret' })}
            </label>
            <div className="flex flex-wrap items-center gap-2">
              <Input
                id={`sec-${connector.id}`}
                type="password"
                value={secretDraft}
                placeholder={
                  connector.has_secret
                    ? '••••••••'
                    : pick({ zh: '未设置密钥', en: 'Not configured' })
                }
                onChange={(event) => {
                  setSecretDraft(event.target.value);
                }}
                onKeyDown={(event) => {
                  if (event.key === 'Enter') commitSecret();
                }}
                className="h-8 max-w-xs font-mono text-xs"
              />
              {secretDraft.trim().length > 0 && (
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={commitSecret}
                >
                  {pick({ zh: '保存密钥', en: 'Save secret' })}
                </Button>
              )}
              {connector.has_secret && (
                <span className="text-2xs text-muted-foreground">
                  ({connector.secret_source})
                </span>
              )}
            </div>

            <span className="text-muted-foreground">{t('conn.whitelist')}</span>
            <span className="text-foreground tabular-nums">
              {connector.whitelist_count} {t('conn.people')}
            </span>
          </div>

          {/* Whitelist member CRUD */}
          <div className="space-y-2 border-t border-border/60 pt-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <Input
                value={peerIdDraft}
                onChange={(e) => {
                  setPeerIdDraft(e.target.value);
                }}
                placeholder={pick({
                  zh: '联系人 ID（如 open_id / QQ 号）',
                  en: 'Peer ID (e.g. open_id)',
                })}
                aria-label={pick({
                  zh: '白名单联系人 ID',
                  en: 'Whitelist peer ID',
                })}
                className="h-7 max-w-48 font-mono text-xs"
              />
              <Input
                value={peerNameDraft}
                onChange={(e) => {
                  setPeerNameDraft(e.target.value);
                }}
                placeholder={pick({ zh: '备注名（可选）', en: 'Display name' })}
                aria-label={pick({
                  zh: '白名单备注名',
                  en: 'Whitelist display name',
                })}
                className="h-7 max-w-36 text-xs"
              />
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={!peerIdDraft.trim() || addingPeer}
                onClick={() => {
                  void handleAddWhitelist();
                }}
              >
                <UserPlus className="size-3" />
                <span>{pick({ zh: '加入白名单', en: 'Add' })}</span>
              </Button>
            </div>
            {whitelistMembers.length > 0 && (
              <ul className="flex flex-wrap gap-1.5">
                {whitelistMembers.map((member) => (
                  <li
                    key={member.peer_id}
                    className="inline-flex items-center gap-1.5 rounded-full border border-border bg-background px-2.5 py-0.5 text-2xs"
                  >
                    <span className="font-medium text-foreground">
                      {member.display_name || member.peer_id}
                    </span>
                    <span className="font-mono text-muted-foreground">
                      {member.peer_id}
                    </span>
                    <button
                      type="button"
                      aria-label={pick({
                        zh: `移除 ${member.peer_id}`,
                        en: `Remove ${member.peer_id}`,
                      })}
                      onClick={() => {
                        void handleRemoveWhitelist(member.peer_id);
                      }}
                      className="text-muted-foreground hover:text-destructive"
                    >
                      <Trash2 className="size-3" />
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      )}

      {/* Allowed bots toggle chips */}
      <div className="grid grid-cols-1 gap-2 border-t border-border px-4 py-3 text-xs sm:grid-cols-[140px_1fr] sm:items-center">
        <span className="text-muted-foreground">{t('conn.allowBots')}</span>
        <div className="flex flex-wrap gap-1.5">
          {bots.map((bot) => {
            const active = allowedBotIds.includes(bot.id);
            return (
              <button
                key={bot.id}
                type="button"
                aria-pressed={active}
                onClick={() => {
                  onToggleBotAcl(bot.id, active);
                }}
                className={cn(
                  'inline-flex h-7 items-center gap-1 rounded-full border px-2.5 font-mono text-xs transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  active
                    ? 'border-primary/40 bg-primary/10 font-medium text-foreground'
                    : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground',
                )}
              >
                <span>@{bot.handle}</span>
                {active && <Check className="size-3 text-primary" />}
              </button>
            );
          })}
        </div>
      </div>

      {/* Default reply bot selector */}
      <div className="grid grid-cols-1 gap-2 border-t border-border px-4 py-3 text-xs sm:grid-cols-[140px_1fr] sm:items-center">
        <span className="text-muted-foreground">{t('conn.defaultBot')}</span>
        <div>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="outline"
                size="xs"
                aria-label={`${connector.name} ${t('conn.defaultBot')} @${defaultBotHandle}`}
                className="h-7 gap-2 font-mono text-xs"
              >
                <span>@{defaultBotHandle}</span>
                <ChevronDown className="size-3.5 text-muted-foreground" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="min-w-44">
              {bots.map((bot) => (
                <DropdownMenuItem
                  key={bot.id}
                  onSelect={() => {
                    onUpdate(
                      { default_bot_id: bot.id },
                      `${t('conn.defaultSet')} @${bot.handle}`,
                    );
                  }}
                  className="justify-between font-mono text-xs"
                >
                  <span>@{bot.handle}</span>
                  {connector.default_bot_id === bot.id && (
                    <Check className="size-3.5 text-primary" />
                  )}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
    </article>
  );
}
