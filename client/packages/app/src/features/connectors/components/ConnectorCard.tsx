import { Check, ChevronDown, Plug } from 'lucide-react';
import { useEffect, useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkbenchBot, WorkbenchConnector } from '@/lib/api';
import { cn } from '@/utils/cn';

interface ConnectorCardProps {
  connector: WorkbenchConnector;
  bots: readonly WorkbenchBot[];
  defaultExpanded?: boolean;
  onUpdate: (
    id: string,
    patch: Partial<WorkbenchConnector>,
    toastMessage?: string,
  ) => void;
}

/** 单个连接器卡片：展示状态、可展开连接配置、允许发消息 Bot 芯片与默认回复 Bot 菜单。 */
export function ConnectorCard({
  connector,
  bots,
  defaultExpanded = false,
  onUpdate,
}: ConnectorCardProps) {
  const { t, pick } = useI18n();
  const [cfgOpen, setCfgOpen] = useState(defaultExpanded);
  const [endpointDraft, setEndpointDraft] = useState(connector.endpoint ?? '');

  useEffect(() => {
    setEndpointDraft(connector.endpoint ?? '');
  }, [connector.endpoint]);

  const title = pick(connector.name);
  const subtitle =
    connector.kind === 'qq'
      ? `OneBot v11 · ${connector.endpoint ?? ''}`
      : connector.kind === 'feishu'
        ? `${t('conn.longConn')}${connector.appId ? ` · ${connector.appId}` : ''}`
        : t('conn.longConn');

  const commitEndpoint = () => {
    const trimmed = endpointDraft.trim();
    if (!trimmed || trimmed === connector.endpoint) return;
    onUpdate(connector.id, { endpoint: trimmed });
  };

  const toggleAllowedBot = (botId: string) => {
    const exists = connector.allowBots.includes(botId);
    const nextAllow = exists
      ? connector.allowBots.filter((item) => item !== botId)
      : [...connector.allowBots, botId];
    onUpdate(connector.id, { allowBots: nextAllow });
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
          {connector.kind === 'generic' ? (
            <Plug className="size-4" />
          ) : (
            connector.mark
          )}
        </span>

        <div className="min-w-0 flex-1">
          <div
            id={`cc-${connector.id}`}
            className="truncate text-sm font-medium text-foreground"
          >
            {title}
          </div>
          <div className="truncate font-mono text-xs text-muted-foreground">
            {subtitle}
          </div>
        </div>

        <span
          className={cn(
            'inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-2xs font-medium',
            connector.connected
              ? 'bg-diff-add-bg text-diff-add-fg'
              : 'bg-muted text-muted-foreground',
          )}
        >
          <span
            aria-hidden="true"
            className={cn(
              'size-1.5 rounded-full',
              connector.connected ? 'bg-success' : 'bg-muted-foreground/60',
            )}
          />
          <span>
            {connector.connected ? t('conn.connected') : t('conn.notConnected')}
          </span>
        </span>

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

      {/* Expandable connection configuration */}
      {cfgOpen && (
        <div className="grid grid-cols-1 gap-x-4 gap-y-2.5 border-t border-border bg-muted/30 px-4 py-3 text-xs sm:grid-cols-[120px_1fr] sm:items-center">
          {connector.kind === 'qq' ? (
            <>
              <span className="text-muted-foreground">{t('conn.wsMode')}</span>
              <div>
                <div
                  role="group"
                  aria-label={t('conn.wsMode')}
                  className="inline-flex rounded-md border border-border bg-background p-0.5"
                >
                  <button
                    type="button"
                    aria-pressed={connector.mode === 'forward'}
                    onClick={() => {
                      onUpdate(connector.id, { mode: 'forward' });
                    }}
                    className={cn(
                      'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                      connector.mode === 'forward'
                        ? 'bg-accent text-accent-foreground'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {t('conn.fwdWs')}
                  </button>
                  <button
                    type="button"
                    aria-pressed={connector.mode === 'reverse'}
                    onClick={() => {
                      onUpdate(connector.id, { mode: 'reverse' });
                    }}
                    className={cn(
                      'rounded-sm px-2.5 py-1 text-xs font-medium transition-colors',
                      connector.mode === 'reverse'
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

              <span className="text-muted-foreground">
                {t('conn.whitelist')}
              </span>
              <span className="text-foreground tabular-nums">
                {connector.whitelist} {t('conn.people')}
              </span>
            </>
          ) : (
            <>
              {connector.appId && (
                <>
                  <span className="text-muted-foreground">
                    {t('conn.appId')}
                  </span>
                  <span className="font-mono text-foreground">
                    {connector.appId}
                  </span>
                </>
              )}
              <span className="text-muted-foreground">{t('conn.wsMode')}</span>
              <span className="text-foreground">{t('conn.longConn')}</span>
              <span className="text-muted-foreground">
                {t('conn.whitelist')}
              </span>
              <span className="text-foreground tabular-nums">
                {connector.whitelist} {t('conn.people')}
              </span>
            </>
          )}
        </div>
      )}

      {/* Allowed bots toggle chips */}
      <div className="grid grid-cols-1 gap-2 border-t border-border px-4 py-3 text-xs sm:grid-cols-[140px_1fr] sm:items-center">
        <span className="text-muted-foreground">{t('conn.allowBots')}</span>
        <div className="flex flex-wrap gap-1.5">
          {bots.map((bot) => {
            const active = connector.allowBots.includes(bot.id);
            return (
              <button
                key={bot.id}
                type="button"
                aria-pressed={active}
                onClick={() => {
                  toggleAllowedBot(bot.id);
                }}
                className={cn(
                  'inline-flex h-7 items-center gap-1 rounded-full border px-2.5 font-mono text-xs transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  active
                    ? 'border-primary/40 bg-primary/10 font-medium text-foreground'
                    : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground',
                )}
              >
                <span>@{bot.id}</span>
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
                aria-label={`${title} ${t('conn.defaultBot')} @${connector.defaultBot}`}
                className="h-7 gap-2 font-mono text-xs"
              >
                <span>@{connector.defaultBot}</span>
                <ChevronDown className="size-3.5 text-muted-foreground" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="min-w-44">
              {bots.map((bot) => (
                <DropdownMenuItem
                  key={bot.id}
                  onSelect={() => {
                    onUpdate(
                      connector.id,
                      { defaultBot: bot.id },
                      `${t('conn.defaultSet')} @${bot.id}`,
                    );
                  }}
                  className="justify-between font-mono text-xs"
                >
                  <span>@{bot.id}</span>
                  {connector.defaultBot === bot.id && (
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
