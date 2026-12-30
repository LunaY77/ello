import { useQuery } from '@tanstack/react-query';
import {
  Activity,
  AlertTriangle,
  Check,
  ChevronDown,
  Plug,
  Power,
  Trash2,
  UserPlus,
} from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';

import { GitHubConnectorPanel } from './GitHubConnectorPanel';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import {
  queryKeys,
  useConnectorWhitelist,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  isBotColorToken,
  isBotIconName,
  type Bot,
  type Connector,
  type GitHubConnectorStatusView,
  type PeerKind,
  type UpdateConnectorInput,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';

function stripAtPrefix(raw: string | null | undefined): string {
  if (!raw) return '';
  return raw.trim().replace(/^@+/, '');
}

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
  onDelete?: () => Promise<void> | void;
}

/** 单个连接器卡片：状态、常驻自检与删除确认、按渠道补全配置输入、只写不回显密钥、白名单成员 CRUD 与 Bot 路由权限。 */
export function ConnectorCard({
  connector,
  bots,
  defaultExpanded = false,
  onUpdate,
  onToggleBotAcl,
  onLifecycle,
  onDelete,
}: ConnectorCardProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const [cfgOpen, setCfgOpen] = useState(defaultExpanded);
  const [appIdDraft, setAppIdDraft] = useState(connector.app_id ?? '');
  const [secretDraft, setSecretDraft] = useState('');
  const [encryptKeyDraft, setEncryptKeyDraft] = useState('');
  const [peerIdDraft, setPeerIdDraft] = useState('');
  const [peerNameDraft, setPeerNameDraft] = useState('');
  const [peerKindDraft, setPeerKindDraft] = useState<PeerKind>('dm');
  const [addingPeer, setAddingPeer] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const cancelDeleteRef = useRef<HTMLButtonElement>(null);
  const syncedGithubConnectedRef = useRef(false);

  const { members: whitelistMembers, refetch: refetchWhitelist } =
    useConnectorWhitelist(connector.id, cfgOpen);

  // 与 GitHubConnectorPanel 共用同一 TanStack Query 缓存键，避免重复探测并同步顶部状态徽章
  const githubStatusQuery = useQuery<GitHubConnectorStatusView>({
    queryKey: ['connectors', connector.id, 'github', 'status'],
    queryFn: ({ signal }) => {
      if (!shell) {
        throw new Error('Shell unavailable');
      }
      return shell.api.getGitHubConnectorStatus(connector.id, signal);
    },
    enabled: Boolean(shell) && connector.kind === 'github',
    staleTime: 30_000,
  });

  useEffect(() => {
    setAppIdDraft(connector.app_id ?? '');
  }, [connector.app_id]);

  const githubAuthReady =
    connector.kind === 'github' &&
    Boolean(githubStatusQuery.data?.ok) &&
    !githubStatusQuery.data?.error &&
    (githubStatusQuery.data?.auth_mode === 'gh_cli' ||
      Boolean(githubStatusQuery.data?.active_user));

  // 当 GitHub CLI 状态探测就绪且后端已同步写入 connection_state="connected" 时，刷新一次连接器缓存保持一致
  useEffect(() => {
    if (
      shell &&
      connector.kind === 'github' &&
      githubAuthReady &&
      connector.connection_state !== 'connected' &&
      !syncedGithubConnectedRef.current
    ) {
      syncedGithubConnectedRef.current = true;
      void shell.queryClient.invalidateQueries({ queryKey: ['connectors'] });
    }
  }, [connector.connection_state, connector.kind, githubAuthReady, shell]);
  const isAdapterRunning = connector.connection_state === 'connected';
  const isConnected =
    isAdapterRunning ||
    (connector.connection_state !== 'connecting' && githubAuthReady);
  const isError = connector.connection_state === 'error' && !githubAuthReady;
  const allowedBotIds = connector.allowed_bot_ids;
  const defaultBotObj = bots.find((b) => b.id === connector.default_bot_id);
  const defaultBotName = defaultBotObj?.name ?? connector.default_bot_id ?? '—';

  const activeGithubUser = githubStatusQuery.data?.active_user?.trim() || null;

  const subtitle =
    connector.kind === 'github'
      ? connector.transport_mode === 'reverse'
        ? activeGithubUser
          ? `${activeGithubUser} · Webhook`
          : 'GitHub · Webhook'
        : activeGithubUser
          ? pick({
              zh: `gh CLI · ${activeGithubUser} · 轮询监听`,
              en: `gh CLI · ${activeGithubUser} · Polling`,
            })
          : pick({
              zh: 'gh CLI · 轮询监听',
              en: 'gh CLI · Polling',
            })
      : connector.kind === 'feishu'
        ? `${t('conn.longConn')}${connector.app_id ? ` · ${connector.app_id}` : ''}`
        : connector.endpoint || t('conn.longConn');

  const rawGithubAuthMode =
    connector.kind === 'github' ? connector.config.auth_mode : null;
  const githubAuthMode =
    connector.kind === 'github'
      ? typeof rawGithubAuthMode === 'string'
        ? rawGithubAuthMode
        : 'gh_cli'
      : null;

  const showAppIdField =
    connector.kind === 'feishu' ||
    githubAuthMode === 'github_app' ||
    Boolean(connector.app_id);
  const showGithubWebhookSecretField =
    connector.kind === 'github' &&
    (githubAuthMode === 'pat' || githubAuthMode === 'github_app');

  const secretFieldLabel =
    connector.kind === 'github'
      ? githubAuthMode === 'github_app'
        ? pick({ zh: 'App 私钥 (PEM)', en: 'App private key (PEM)' })
        : githubAuthMode === 'pat'
          ? pick({ zh: 'Personal Access Token', en: 'Personal Access Token' })
          : pick({ zh: 'Webhook Secret', en: 'Webhook secret' })
      : pick({ zh: '应用密钥', en: 'App secret' });

  const commitAppId = () => {
    const trimmed = appIdDraft.trim();
    if (!trimmed || trimmed === (connector.app_id ?? '')) return;
    onUpdate(
      { app_id: trimmed },
      pick({ zh: '已更新 App ID', en: 'App ID updated' }),
    );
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

  const commitEncryptKey = () => {
    const trimmed = encryptKeyDraft.trim();
    if (!trimmed) return;
    onUpdate(
      { encrypt_key: trimmed },
      pick({
        zh: '已更新 Webhook Secret（只写不回显）',
        en: 'Webhook secret updated (write-only)',
      }),
    );
    setEncryptKeyDraft('');
  };

  const handleConfirmDelete = async () => {
    if (!onDelete || deleting) return;
    setDeleting(true);
    try {
      await onDelete();
      setDeleteOpen(false);
    } finally {
      setDeleting(false);
    }
  };

  const handleAddWhitelist = async () => {
    const peerId = peerIdDraft.trim();
    if (!shell || !peerId || addingPeer) return;
    setAddingPeer(true);
    try {
      await shell.api.addConnectorWhitelist(connector.id, {
        peer_id: peerId,
        display_name: peerNameDraft.trim() || peerId,
        peer_kind: peerKindDraft,
        note: '',
      });
      setPeerIdDraft('');
      setPeerNameDraft('');
      setPeerKindDraft('dm');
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
    connector.kind === 'github'
      ? 'bg-secondary text-foreground border border-border'
      : connector.kind === 'feishu'
        ? 'bg-diff-add-bg text-diff-add-fg'
        : 'bg-muted text-muted-foreground';

  return (
    <article
      aria-labelledby={`cc-${connector.id}`}
      className="overflow-hidden rounded-xl border border-border bg-card shadow-sm"
    >
      {/* Card header */}
      <div className="flex flex-wrap items-center gap-2.5 px-4 py-3.5 sm:flex-nowrap">
        <span
          aria-hidden="true"
          data-testid="connector-mark-badge"
          className={cn(
            'inline-flex h-9 min-w-9 shrink-0 items-center justify-center rounded-lg text-xs font-semibold whitespace-nowrap',
            connector.mark && connector.mark.trim().length > 2
              ? 'px-2.5'
              : 'w-9',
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
          data-testid="connector-status-badge"
          className={cn(
            'inline-flex shrink-0 items-center gap-1.5 rounded-full px-2 py-0.5 text-2xs font-medium whitespace-nowrap',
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

        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={() => {
              onLifecycle('probe');
            }}
            className="gap-1"
            title={pick({ zh: '测试连接', en: 'Test connection' })}
          >
            <Activity className="size-3.5" />
            <span>{pick({ zh: '测试连接', en: 'Probe' })}</span>
          </Button>

          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={() => {
              onLifecycle(isAdapterRunning ? 'stop' : 'start');
            }}
            aria-label={
              isAdapterRunning
                ? pick({ zh: '断开连接器', en: 'Disconnect' })
                : pick({ zh: '启动连接器', en: 'Connect' })
            }
            title={
              isAdapterRunning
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

          {onDelete && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({
                zh: `删除连接器 ${connector.name}`,
                en: `Delete connector ${connector.name}`,
              })}
              title={pick({ zh: '删除连接器', en: 'Delete connector' })}
              onClick={() => {
                setDeleteOpen(true);
              }}
              className="text-muted-foreground hover:text-destructive"
            >
              <Trash2 className="size-3.5" />
            </Button>
          )}
        </div>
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
        </div>
      )}

      {/* GitHub dedicated diagnostic, Bot ACL policy & audit log panel */}
      {connector.kind === 'github' && (
        <GitHubConnectorPanel connector={connector} bots={bots} />
      )}

      {/* Expandable connection configuration + write-only secret + whitelist CRUD */}
      {cfgOpen && (
        <div className="flex flex-col gap-3 border-t border-border bg-muted/30 px-4 py-3 text-xs">
          <div className="grid grid-cols-1 gap-x-4 gap-y-2.5 sm:grid-cols-[128px_1fr] sm:items-center">
            {connector.kind === 'github' && (
              <>
                <span className="text-muted-foreground">
                  {pick({ zh: '事件接入模式', en: 'Event transport' })}
                </span>
                <div>
                  <div
                    role="group"
                    aria-label={pick({
                      zh: 'GitHub 事件接入模式',
                      en: 'GitHub event transport',
                    })}
                    className="inline-flex rounded-md border border-border bg-background p-0.5"
                  >
                    <button
                      type="button"
                      aria-pressed={connector.transport_mode !== 'reverse'}
                      onClick={() => {
                        onUpdate({ transport_mode: 'polling' });
                      }}
                      className={cn(
                        'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                        connector.transport_mode !== 'reverse'
                          ? 'bg-accent text-accent-foreground'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {pick({ zh: '轮询监听', en: 'Polling' })}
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
                      Webhook
                    </button>
                  </div>
                </div>
              </>
            )}
            {showAppIdField && (
              <>
                <label
                  htmlFor={`appid-${connector.id}`}
                  className="text-muted-foreground"
                >
                  {t('conn.appId')}
                </label>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    id={`appid-${connector.id}`}
                    value={appIdDraft}
                    placeholder={
                      connector.kind === 'feishu'
                        ? 'cli_xxxxxxxxxxxxxxxx'
                        : pick({ zh: '输入 App ID', en: 'Enter App ID' })
                    }
                    onChange={(event) => {
                      setAppIdDraft(event.target.value);
                    }}
                    onBlur={commitAppId}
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

            <label
              htmlFor={`sec-${connector.id}`}
              className="text-muted-foreground"
            >
              {secretFieldLabel}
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

            {showGithubWebhookSecretField && (
              <>
                <label
                  htmlFor={`whsec-${connector.id}`}
                  className="text-muted-foreground"
                >
                  {pick({ zh: 'Webhook Secret', en: 'Webhook secret' })}
                </label>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    id={`whsec-${connector.id}`}
                    type="password"
                    value={encryptKeyDraft}
                    placeholder={
                      connector.has_encrypt_key
                        ? '••••••••'
                        : pick({
                            zh: '未设置 Webhook Secret',
                            en: 'Not configured',
                          })
                    }
                    onChange={(event) => {
                      setEncryptKeyDraft(event.target.value);
                    }}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter') commitEncryptKey();
                    }}
                    className="h-8 max-w-xs font-mono text-xs"
                  />
                  {encryptKeyDraft.trim().length > 0 && (
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      onClick={commitEncryptKey}
                    >
                      {pick({ zh: '保存密钥', en: 'Save secret' })}
                    </Button>
                  )}
                  {connector.has_encrypt_key && (
                    <span className="text-2xs text-muted-foreground">
                      ({connector.encrypt_key_source})
                    </span>
                  )}
                </div>
              </>
            )}

            <span className="text-muted-foreground">{t('conn.whitelist')}</span>
            <span className="text-foreground tabular-nums">
              {connector.whitelist_count} {t('conn.people')}
            </span>
          </div>

          {/* Whitelist member CRUD */}
          <div className="space-y-2 border-t border-border/60 pt-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <div
                role="group"
                aria-label={pick({
                  zh: '白名单会话类型',
                  en: 'Whitelist peer kind',
                })}
                className="inline-flex h-7 items-center rounded-md border border-border bg-background p-0.5"
              >
                <button
                  type="button"
                  aria-pressed={peerKindDraft === 'dm'}
                  onClick={() => {
                    setPeerKindDraft('dm');
                  }}
                  className={cn(
                    'rounded-sm px-2 py-0.5 text-2xs font-medium transition-colors',
                    peerKindDraft === 'dm'
                      ? 'bg-accent text-accent-foreground'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {pick({ zh: '单聊', en: 'DM' })}
                </button>
                <button
                  type="button"
                  aria-pressed={peerKindDraft === 'group'}
                  onClick={() => {
                    setPeerKindDraft('group');
                  }}
                  className={cn(
                    'rounded-sm px-2 py-0.5 text-2xs font-medium transition-colors',
                    peerKindDraft === 'group'
                      ? 'bg-accent text-accent-foreground'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {pick({ zh: '群聊', en: 'Group' })}
                </button>
              </div>
              <Input
                value={peerIdDraft}
                onChange={(e) => {
                  setPeerIdDraft(e.target.value);
                }}
                placeholder={
                  connector.kind === 'github'
                    ? pick({
                        zh: 'gh_uid:<数字 ID>',
                        en: 'gh_uid:<numeric ID>',
                      })
                    : peerKindDraft === 'group'
                      ? pick({
                          zh: 'oc_<飞书群 chat_id>',
                          en: 'Group ID (oc_xxx)',
                        })
                      : pick({
                          zh: 'ou_<飞书 open_id>',
                          en: 'Peer ID (ou_xxx)',
                        })
                }
                aria-label={pick({
                  zh: '白名单联系人 ID',
                  en: 'Whitelist peer ID',
                })}
                className="h-7 min-w-[200px] flex-1 font-mono text-xs sm:max-w-[260px]"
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
                className="h-7 min-w-[140px] flex-1 text-xs sm:max-w-[180px]"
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
                    <span className="rounded-[var(--radius-sm)] bg-muted px-1 py-px text-2xs font-medium text-muted-foreground">
                      {member.peer_kind === 'group'
                        ? pick({ zh: '群聊', en: 'Group' })
                        : pick({ zh: '单聊', en: 'DM' })}
                    </span>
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

      {/* Allowed bots compact switch list (non-GitHub connectors; GitHub uses dedicated Bot ACL policy section) */}
      {connector.kind !== 'github' && (
        <section
          aria-label={t('conn.allowBots')}
          data-testid="connector-bot-acl-section"
          className="border-t border-border px-4 py-3 text-xs"
        >
          <div className="mb-2 text-xs font-medium text-muted-foreground">
            {t('conn.allowBots')}
          </div>
          <div className="divide-y divide-border/70 overflow-hidden rounded-[var(--radius-md)] border border-border bg-card">
            {bots.length === 0 ? (
              <div className="px-3 py-4 text-center text-xs text-muted-foreground">
                {pick({ zh: '暂无可授权的 Bot', en: 'No bots available' })}
              </div>
            ) : (
              bots.map((bot) => {
                const pureName = stripAtPrefix(bot.name) || bot.id;
                const active = allowedBotIds.includes(bot.id);
                const roleLabel = bot.role.trim();
                return (
                  <div
                    key={bot.id}
                    data-testid={`connector-bot-acl-row-${bot.id}`}
                    className="flex h-10 items-center justify-between gap-3 px-3"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-2.5">
                      <BotAvatar
                        botId={bot.id}
                        icon={isBotIconName(bot.icon) ? bot.icon : undefined}
                        color={
                          isBotColorToken(bot.color) ? bot.color : 'indigo'
                        }
                        avatar={bot.avatar_ref}
                        name={pureName}
                        size="xs"
                        className="size-[22px] shrink-0"
                      />
                      <span className="max-w-[180px] shrink-0 truncate text-sm font-medium text-foreground">
                        {pureName}
                      </span>
                      {roleLabel && roleLabel !== pureName ? (
                        <span
                          title={roleLabel}
                          className="inline-block h-[18px] max-w-[200px] min-w-0 truncate rounded-[var(--radius-sm)] bg-secondary px-1.5 align-middle text-2xs leading-[18px] text-muted-foreground"
                        >
                          {roleLabel}
                        </span>
                      ) : null}
                    </div>
                    <Switch
                      checked={active}
                      aria-label={pick({
                        zh: `允许 ${pureName} 使用 ${connector.name}`,
                        en: `Allow ${pureName} to use ${connector.name}`,
                      })}
                      data-testid={`connector-bot-acl-switch-${bot.id}`}
                      onCheckedChange={() => {
                        onToggleBotAcl(bot.id, active);
                      }}
                    />
                  </div>
                );
              })
            )}
          </div>
        </section>
      )}

      {/* Default reply bot selector — chat messaging connectors (e.g. Feishu) only */}
      {connector.kind === 'feishu' && (
        <div
          data-testid="connector-default-bot-row"
          className="grid grid-cols-1 gap-2 border-t border-border px-4 py-3 text-xs sm:grid-cols-[140px_1fr] sm:items-center"
        >
          <span className="text-muted-foreground">{t('conn.defaultBot')}</span>
          <div>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  aria-label={`${connector.name} ${t('conn.defaultBot')} ${defaultBotName}`}
                  className="h-7 gap-2 font-sans text-xs"
                >
                  <span>{defaultBotName}</span>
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
                        `${t('conn.defaultSet')} ${bot.name}`,
                      );
                    }}
                    className="justify-between font-sans text-xs"
                  >
                    <span>{bot.name}</span>
                    {connector.default_bot_id === bot.id && (
                      <Check className="size-3.5 text-primary" />
                    )}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
      )}

      {/* Delete connector confirmation dialog */}
      <Dialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <DialogContent
          className="max-w-[420px]"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            cancelDeleteRef.current?.focus();
          }}
        >
          <DialogHeader>
            <DialogTitle>
              {pick({ zh: '删除连接器', en: 'Delete connector' })}
            </DialogTitle>
            <DialogDescription className="text-xs">
              {pick({
                zh: `确认永久删除连接器「${connector.name}」？删除后将立即断开其外部渠道桥接并移除白名单配置。`,
                en: `Permanently delete connector "${connector.name}"? Its bridge and whitelist entries will be removed immediately.`,
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              ref={cancelDeleteRef}
              type="button"
              variant="outline"
              size="sm"
              disabled={deleting}
              onClick={() => {
                setDeleteOpen(false);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              loading={deleting}
              onClick={() => {
                void handleConfirmDelete();
              }}
            >
              {pick({ zh: '确认删除', en: 'Delete' })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </article>
  );
}
