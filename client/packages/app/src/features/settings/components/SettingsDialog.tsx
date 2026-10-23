import { useEffect, useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
import { Label } from '@/components/ui/label';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useConnectionEntries, useConnectionEnv } from '@/features/connection';
import { connectFailureText } from '@/lib/errors';
import { currentRoute } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { localInfo, type LocalInfo } from '@/lib/tauri';
import { useConnectionView, useConnections } from '@/store/connections';
import { FONT_SIZE, usePrefsStore, type Theme } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const THEMES: { value: Theme; label: string }[] = [
  { value: 'system', label: '跟随系统' },
  { value: 'light', label: '亮色' },
  { value: 'dark', label: '暗色' },
];

export const APP_VERSION = '0.1.0';

/** 设置：外观与连接；即改即生效，没有“保存”按钮。 */
export function SettingsDialog() {
  const open = useUiStore((state) => state.dialog === 'settings');
  const openDialog = useUiStore((state) => state.openDialog);
  const versions = useConnections((views) => {
    const route = currentRoute();
    return route
      ? (views[route.connectionId]?.handshake?.server_version ?? null)
      : null;
  });
  return (
    <Dialog
      open={open}
      onOpenChange={(value) => openDialog(value ? 'settings' : null)}
    >
      <DialogContent className="flex h-[min(calc(520rem/14),85vh)] max-w-[min(calc(760rem/14),calc(100vw-2rem))] flex-col gap-0 p-0 sm:max-w-[min(calc(760rem/14),calc(100vw-2rem))]">
        <DialogTitle className="px-6 pt-5 pb-3">设置</DialogTitle>
        <DialogDescription className="sr-only">外观与连接</DialogDescription>
        <Tabs
          defaultValue="appearance"
          orientation="vertical"
          className="flex min-h-0 flex-1 flex-row gap-0"
        >
          <TabsList className="h-full w-[calc(180rem/14)] shrink-0 flex-col items-stretch justify-start gap-0.5 rounded-none bg-transparent px-3">
            <TabsTrigger
              value="appearance"
              className="h-8 flex-none justify-start data-[state=active]:bg-accent data-[state=active]:shadow-none"
            >
              外观
            </TabsTrigger>
            <TabsTrigger
              value="connections"
              className="h-8 flex-none justify-start data-[state=active]:bg-accent data-[state=active]:shadow-none"
            >
              连接
            </TabsTrigger>
          </TabsList>
          <div className="min-h-0 flex-1 overflow-y-auto border-l border-border px-6 py-2">
            <TabsContent value="appearance">
              <Appearance />
            </TabsContent>
            <TabsContent value="connections">
              <Connections />
            </TabsContent>
          </div>
        </Tabs>
        <div className="border-t border-border px-6 py-2 text-2xs text-muted-foreground">
          Ello App {APP_VERSION}
          {versions && ` · Server ${versions}`}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function Appearance() {
  const desktop = isDesktop();
  const theme = usePrefsStore((state) => state.theme);
  const setTheme = usePrefsStore((state) => state.setTheme);
  const fontSize = usePrefsStore((state) => state.fontSize);
  const setFontSize = usePrefsStore((state) => state.setFontSize);
  return (
    <div className="flex flex-col gap-6 text-sm">
      <section className="flex flex-col gap-2">
        <h3 className="font-medium">主题</h3>
        <RadioGroup
          value={theme}
          onValueChange={(value) => setTheme(value as Theme)}
          aria-label="主题"
          className="gap-2"
        >
          {THEMES.map((item) => (
            <div key={item.value} className="flex items-center gap-2">
              <RadioGroupItem value={item.value} id={`theme-${item.value}`} />
              <Label htmlFor={`theme-${item.value}`} className="font-normal">
                {item.label}
              </Label>
            </div>
          ))}
        </RadioGroup>
      </section>
      {desktop && (
        <section className="flex flex-col gap-2">
          <h3 className="font-medium">界面字号</h3>
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              aria-label="缩小字号"
              disabled={fontSize <= FONT_SIZE.min}
              onClick={() => setFontSize(fontSize - 1)}
            >
              A−
            </Button>
            <span className="w-12 text-center tabular-nums" aria-live="polite">
              {fontSize}px
            </span>
            <Button
              variant="outline"
              size="sm"
              aria-label="放大字号"
              disabled={fontSize >= FONT_SIZE.max}
              onClick={() => setFontSize(fontSize + 1)}
            >
              A+
            </Button>
            <Button
              variant="ghost"
              size="sm"
              disabled={fontSize === FONT_SIZE.default}
              onClick={() => setFontSize(FONT_SIZE.default)}
            >
              恢复默认
            </Button>
          </div>
        </section>
      )}
    </div>
  );
}

function Connections() {
  const desktop = isDesktop();
  const { logout } = useConnectionEnv();
  const entries = useConnectionEntries();
  const [info, setInfo] = useState<LocalInfo | null>(null);
  useEffect(() => {
    if (desktop) localInfo().then(setInfo, () => undefined);
  }, [desktop]);
  return (
    <div className="flex flex-col gap-3 text-sm">
      {entries.map((entry) => (
        <ConnectionCard
          key={entry.id}
          id={entry.id}
          label={
            entry.kind === 'origin'
              ? `当前 Server · ${entry.label}`
              : entry.label
          }
          address={
            entry.kind === 'local'
              ? info
                ? `ELLO_HOME ${info.ello_home}`
                : ''
              : entry.kind === 'origin'
                ? location.origin
                : ''
          }
          onRetry={() => entry.client.retry().catch(() => undefined)}
        />
      ))}
      {!desktop && logout && (
        <div>
          <Button variant="outline" size="sm" onClick={logout}>
            退出
          </Button>
        </div>
      )}
      {desktop && (
        <p className="text-xs text-muted-foreground">
          远端连接随 Server 的远端认证一起提供。
        </p>
      )}
    </div>
  );
}

function ConnectionCard({
  id,
  label,
  address,
  onRetry,
}: {
  id: string;
  label: string;
  address: string;
  onRetry(): void;
}) {
  const connection = useConnectionView(id, (state) => state?.connection);
  const status = connection?.status;
  const text =
    status === 'connected'
      ? '已连接'
      : status === 'reconnecting'
        ? '正在重连'
        : status === 'unavailable'
          ? connectFailureText(connection!.failure).text
          : status === 'connecting'
            ? '正在连接'
            : '未连接';
  return (
    <div className="flex items-center gap-3 rounded-lg border border-border bg-card px-4 py-3">
      <span
        aria-hidden
        className={cn(
          'size-2 shrink-0 rounded-full',
          status === 'connected'
            ? 'bg-success'
            : status === 'unavailable'
              ? 'bg-destructive'
              : 'bg-warning',
        )}
      />
      <div className="min-w-0 flex-1">
        <div className="font-medium">{label}</div>
        {address && (
          <div className="truncate text-2xs text-muted-foreground">
            {address}
          </div>
        )}
      </div>
      <span className="shrink-0 text-xs text-muted-foreground">{text}</span>
      {status !== 'connected' && status !== 'connecting' && (
        <Button size="sm" variant="outline" onClick={onRetry}>
          {text === '本机服务未运行' ? '启动' : '重试'}
        </Button>
      )}
    </div>
  );
}
