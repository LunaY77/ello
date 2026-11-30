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
import { useShell, useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { WorkbenchConnector } from '@/lib/api';

const CONNECTOR_PRESETS: readonly {
  id: string;
  name: string;
  mark: string;
}[] = [
  { id: 'slack', name: 'Slack', mark: 'SL' },
  { id: 'discord', name: 'Discord', mark: 'DC' },
  { id: 'telegram', name: 'Telegram', mark: 'TG' },
  { id: 'webhook', name: 'Webhook', mark: 'WH' },
];

export interface ConnectorsViewProps {
  /** Story / 演示用：默认展开首个连接器的连接配置。 */
  defaultExpandFirst?: boolean;
}

/** 连接器管理页：管理 QQ、飞书及其他渠道的连接配置与 Bot 路由权限。 */
export function ConnectorsView({
  defaultExpandFirst = false,
}: ConnectorsViewProps) {
  const { t, pick } = useI18n();
  const shell = useShell();
  const { data: workbench, isLoading, refresh } = useWorkbench();
  const [adding, setAdding] = useState(false);

  const connectors = workbench?.connectors ?? [];
  const bots = workbench?.bots ?? [];

  const handleAddConnector = async (preset: {
    id: string;
    name: string;
    mark: string;
  }) => {
    if (!shell || adding) return;
    setAdding(true);
    try {
      const existing = connectors.some((item) => item.id === preset.id);
      await shell.api.addConnector({
        id: existing ? undefined : preset.id,
        name: preset.name,
        mark: preset.mark,
      });
      await refresh();
      toast.success(t('conn.added'));
    } catch {
      toast.error(
        pick({ zh: '添加连接器失败，请重试', en: 'Failed to add connector' }),
      );
    } finally {
      setAdding(false);
    }
  };

  const handleUpdateConnector = async (
    id: string,
    patch: Partial<WorkbenchConnector>,
    toastMessage?: string,
  ) => {
    if (!shell) return;
    try {
      await shell.api.updateConnector(id, patch);
      await refresh();
      if (toastMessage) toast.success(toastMessage);
    } catch {
      toast.error(
        pick({ zh: '更新连接器失败', en: 'Failed to update connector' }),
      );
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-y-auto bg-background">
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 px-6 py-8">
        <header className="flex items-center justify-between gap-4">
          <h1 className="text-xl font-semibold tracking-tight text-foreground">
            {t('nav.connectors')}
          </h1>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={adding}
              >
                <Plus className="size-4" />
                <span>{t('conn.add')}</span>
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-44">
              {CONNECTOR_PRESETS.map((preset) => (
                <DropdownMenuItem
                  key={preset.id}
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
        </header>

        {isLoading && connectors.length === 0 && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            {pick({ zh: '正在加载连接器…', en: 'Loading connectors…' })}
          </div>
        )}

        {!isLoading && connectors.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-border bg-card/40 px-6 py-14 text-center">
            <Plug className="size-6 text-muted-foreground/70" />
            <p className="text-sm font-medium text-muted-foreground">
              {pick({ zh: '还没有连接器', en: 'No connectors yet' })}
            </p>
          </div>
        )}

        {connectors.length > 0 && (
          <div className="flex flex-col gap-4">
            {connectors.map((connector, index) => (
              <ConnectorCard
                key={connector.id}
                connector={connector}
                bots={bots}
                defaultExpanded={defaultExpandFirst && index === 0}
                onUpdate={(id, patch, toastMessage) => {
                  void handleUpdateConnector(id, patch, toastMessage);
                }}
              />
            ))}
          </div>
        )}

        <p className="text-xs leading-relaxed text-muted-foreground">
          {t('conn.foot')}
        </p>
      </div>
    </div>
  );
}
