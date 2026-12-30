import { Plug, Plus } from 'lucide-react';
import { useState } from 'react';
import { toast } from 'sonner';

import { ConnectorCard } from './ConnectorCard';

import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import {
  queryKeys,
  useBots,
  useConnectors,
  useShell,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Connector, UpdateConnectorInput } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';

const SUPPORTED_CONNECTOR_KINDS = new Set(['github', 'feishu']);

const CONNECTOR_PRESETS: readonly {
  kind: 'github' | 'feishu';
  name: string;
  mark: string;
}[] = [
  { kind: 'github', name: 'GitHub', mark: 'GH' },
  { kind: 'feishu', name: 'Feishu', mark: 'FS' },
];

export interface ConnectorsViewProps {
  /** Story / 演示用：默认展开首个连接器的连接配置。 */
  defaultExpandFirst?: boolean;
}

/** 连接器管理页：管理多渠道热启停、只写密钥边界、白名单成员 CRUD 与 Bot 路由权限。 */
export function ConnectorsView({
  defaultExpandFirst = false,
}: ConnectorsViewProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { connectors, isLoading, refetch } = useConnectors();
  const visibleConnectors = connectors.filter((item) =>
    SUPPORTED_CONNECTOR_KINDS.has(item.kind),
  );
  const connectedCount = visibleConnectors.filter(
    (item) => item.connection_state === 'connected',
  ).length;
  const { bots } = useBots();
  const [adding, setAdding] = useState(false);

  const invalidateConnectors = async () => {
    if (!shell) return;
    await shell.queryClient.invalidateQueries({ queryKey: ['connectors'] });
    await refetch();
  };

  const handleAddConnector = async (preset: {
    kind: string;
    name: string;
    mark: string;
  }) => {
    if (!shell || adding) return;
    setAdding(true);
    try {
      await shell.api.createConnector({
        kind: preset.kind,
        name: preset.name,
        mark: preset.mark,
        default_bot_id: bots[0]?.id ?? null,
        transport_mode: preset.kind === 'github' ? 'polling' : undefined,
        enabled: true,
        auto_start: preset.kind === 'github',
      });
      await invalidateConnectors();
      toast.success(t('conn.added'));
    } catch (error) {
      toast.error(describeError(error).text);
    } finally {
      setAdding(false);
    }
  };

  const handleUpdateConnector = async (
    connector: Connector,
    patch: Partial<Omit<UpdateConnectorInput, 'expected_revision'>>,
    toastMessage?: string,
  ) => {
    if (!shell) return;
    try {
      await shell.api.updateConnector(connector.id, {
        clear_secret: false,
        clear_encrypt_key: false,
        ...patch,
        expected_revision: connector.revision,
      });
      await invalidateConnectors();
      if (toastMessage) toast.success(toastMessage);
    } catch (error) {
      if (isConflict(error)) {
        await invalidateConnectors();
        toast.error(
          pick({
            zh: '连接器已被其他端更新，已自动刷新最新状态',
            en: 'Connector changed concurrently; refreshed latest state',
          }),
        );
      } else {
        toast.error(describeError(error).text);
      }
    }
  };

  const handleToggleBotAcl = async (
    connector: Connector,
    botId: string,
    currentlyAllowed: boolean,
  ) => {
    if (!shell) return;
    try {
      if (currentlyAllowed) {
        await shell.api.revokeConnectorBotAcl(connector.id, botId);
      } else {
        await shell.api.grantConnectorBotAcl(connector.id, botId);
      }
      await shell.queryClient.invalidateQueries({
        queryKey: queryKeys.connectorBotAcl(connector.id),
      });
      await invalidateConnectors();
    } catch (error) {
      toast.error(describeError(error).text);
    }
  };

  const handleDeleteConnector = async (connector: Connector) => {
    if (!shell) return;
    try {
      await shell.api.deleteConnector(connector.id);
      await invalidateConnectors();
      toast.success(
        pick({
          zh: `已删除连接器 ${connector.name}`,
          en: `Deleted connector ${connector.name}`,
        }),
      );
    } catch (error) {
      toast.error(describeError(error).text);
    }
  };

  const handleLifecycle = async (
    connector: Connector,
    action: 'start' | 'stop' | 'probe',
  ) => {
    if (!shell) return;
    try {
      if (action === 'start') {
        await shell.api.startConnector(connector.id);
      } else if (action === 'stop') {
        await shell.api.stopConnector(connector.id);
      } else {
        const res = await shell.api.probeConnector(connector.id);
        if (res.ok) {
          toast.success(
            pick({
              zh: `${connector.name} 连通性自检通过`,
              en: `${connector.name} probe succeeded`,
            }),
          );
        } else {
          toast.error(
            res.error ??
              pick({
                zh: `${connector.name} 自检失败`,
                en: `${connector.name} probe failed`,
              }),
          );
        }
      }
      await invalidateConnectors();
    } catch (error) {
      toast.error(describeError(error).text);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-paper">
      <div className="mx-auto flex w-full max-w-[1120px] flex-col gap-5 px-6 py-5">
        <div
          data-testid="connectors-action-bar"
          className="flex flex-wrap items-center justify-between gap-2"
        >
          <div className="flex items-center gap-2">
            {connectedCount > 0 ? (
              <span
                data-testid="connectors-connected-summary"
                className="inline-flex h-6 items-center gap-1.5 rounded-full bg-diff-add-bg px-2.5 text-2xs font-medium text-diff-add-fg tabular-nums"
              >
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-success"
                />
                <span>
                  {pick({
                    zh: `${connectedCount} 项已连接`,
                    en: `${connectedCount} connected`,
                  })}
                </span>
              </span>
            ) : null}
          </div>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={adding}
              >
                <Plus className="size-3.5" />
                <span>{t('conn.add')}</span>
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-44">
              {CONNECTOR_PRESETS.map((preset) => (
                <DropdownMenuItem
                  key={preset.kind}
                  onSelect={() => {
                    void handleAddConnector(preset);
                  }}
                >
                  <Plug className="size-3.5 text-muted-foreground" />
                  <span>{preset.name}</span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>

        {isLoading && visibleConnectors.length === 0 && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            {pick({ zh: '正在加载连接器…', en: 'Loading connectors…' })}
          </div>
        )}

        {!isLoading && visibleConnectors.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-border bg-card/40 px-6 py-14 text-center">
            <Plug className="size-6 text-muted-foreground/70" />
            <p className="text-sm font-medium text-muted-foreground">
              {pick({ zh: '还没有连接器', en: 'No connectors yet' })}
            </p>
          </div>
        )}

        {visibleConnectors.length > 0 && (
          <div className="flex flex-col gap-4">
            {visibleConnectors.map((connector, index) => (
              <ConnectorCard
                key={connector.id}
                connector={connector}
                bots={bots}
                defaultExpanded={defaultExpandFirst && index === 0}
                onUpdate={(patch, toastMessage) => {
                  void handleUpdateConnector(connector, patch, toastMessage);
                }}
                onToggleBotAcl={(botId, allowed) => {
                  void handleToggleBotAcl(connector, botId, allowed);
                }}
                onLifecycle={(action) => {
                  void handleLifecycle(connector, action);
                }}
                onDelete={() => handleDeleteConnector(connector)}
              />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
