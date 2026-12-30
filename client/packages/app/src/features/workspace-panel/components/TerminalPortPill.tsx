import { ArrowUpRight } from 'lucide-react';
import { useEffect, useState } from 'react';

import { useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { ListeningPortListResponse } from '@/lib/api';
import { cn } from '@/utils/cn';

export interface ActiveLocalPort {
  port: number;
  host?: string;
  label?: string;
  url?: string;
}

export interface TerminalPortPillProps {
  worktreeId: string | null;
  onOpenPreview: (url: string) => void;
  /** 测试 / Storybook 注入端口列表，跳过真实轮询。 */
  portsOverride?: readonly ActiveLocalPort[];
  /** 轮询间隔（毫秒），默认 5000ms。 */
  pollIntervalMs?: number;
  /** 是否内联嵌入 `36px` 终端单行面板头（无独立边框行，避免与 Tab 栏/路径栏叠罗汉）。 */
  inline?: boolean;
  className?: string;
}

/**
 * 归一化 `GET /v1/worktrees/{wid}/ports` 响应：
 * 优先读取真实后端契约 `ListeningPortListResponse.items`（同时向下兼容旧 `ports` 字段与裸数组）。
 */
function normalizePortList(raw: unknown): ActiveLocalPort[] {
  let list: readonly unknown[] = [];
  if (Array.isArray(raw)) {
    list = raw;
  } else if (raw && typeof raw === 'object') {
    const envelope = raw as Partial<ListeningPortListResponse> & {
      ports?: unknown;
    };
    if (Array.isArray(envelope.items)) {
      list = envelope.items;
    } else if (Array.isArray(envelope.ports)) {
      list = envelope.ports;
    }
  }

  const out: ActiveLocalPort[] = [];
  const seen = new Set<number>();
  for (const item of list) {
    if (
      typeof item === 'number' &&
      Number.isInteger(item) &&
      item > 0 &&
      item <= 65535
    ) {
      if (!seen.has(item)) {
        seen.add(item);
        out.push({ port: item, host: 'localhost' });
      }
      continue;
    }
    if (item && typeof item === 'object' && 'port' in item) {
      const rec = item as {
        port?: unknown;
        host?: unknown;
        process_name?: unknown;
        process?: unknown;
        label?: unknown;
        url?: unknown;
      };
      const port = typeof rec.port === 'number' ? rec.port : Number(rec.port);
      if (
        Number.isInteger(port) &&
        port > 0 &&
        port <= 65535 &&
        !seen.has(port)
      ) {
        seen.add(port);
        const host =
          typeof rec.host === 'string' && rec.host.trim()
            ? rec.host.trim()
            : 'localhost';
        const url =
          typeof rec.url === 'string' && /^https?:\/\//i.test(rec.url.trim())
            ? rec.url.trim()
            : undefined;
        out.push({
          port,
          host,
          url,
          label:
            typeof rec.label === 'string' && rec.label.trim()
              ? rec.label.trim()
              : typeof rec.process_name === 'string' && rec.process_name.trim()
                ? rec.process_name.trim()
                : typeof rec.process === 'string' && rec.process.trim()
                  ? rec.process.trim()
                  : undefined,
        });
      }
    }
  }
  return out;
}

/**
 * 终端顶栏 `localhost` 活跃端口一键右分屏预览胶囊：
 * 结合 `PortScanner`（`GET /v1/worktrees/{wid}/ports`）自动感知新监听端口，
 * 单击直开右分屏内置浏览器，端口关闭自动消失。
 */
export function TerminalPortPill({
  worktreeId,
  onOpenPreview,
  portsOverride,
  pollIntervalMs = 5_000,
  inline = false,
  className,
}: TerminalPortPillProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const [polledPorts, setPolledPorts] = useState<ActiveLocalPort[]>([]);

  useEffect(() => {
    if (portsOverride !== undefined || !worktreeId || !shell) {
      return;
    }
    let cancelled = false;
    const poll = async () => {
      try {
        const res = await shell.api.listWorktreePorts(worktreeId);
        if (!cancelled) {
          setPolledPorts(normalizePortList(res));
        }
      } catch {
        if (!cancelled) {
          setPolledPorts([]);
        }
      }
    };
    void poll();
    const timer = window.setInterval(() => {
      void poll();
    }, pollIntervalMs);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [pollIntervalMs, portsOverride, shell, worktreeId]);

  const ports = portsOverride !== undefined ? [...portsOverride] : polledPorts;
  if (ports.length === 0) return null;

  return (
    <div
      data-testid="terminal-port-pills"
      data-inline={inline ? 'true' : undefined}
      className={cn(
        inline
          ? 'flex [scrollbar-width:none] flex-nowrap items-center gap-1 overflow-x-auto [&::-webkit-scrollbar]:hidden'
          : 'flex [scrollbar-width:none] flex-nowrap items-center gap-1.5 overflow-x-auto border-b border-border bg-card px-2.5 py-1 [&::-webkit-scrollbar]:hidden',
        className,
      )}
    >
      {ports.slice(0, 3).map((entry) => {
        const url = entry.url ?? `http://localhost:${entry.port}`;
        return (
          <button
            key={entry.port}
            type="button"
            data-testid={`terminal-port-pill-${entry.port}`}
            onClick={() => {
              onOpenPreview(url);
            }}
            className={cn(
              'inline-flex shrink-0 cursor-pointer items-center gap-1.5 border text-2xs font-medium whitespace-nowrap transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
              inline
                ? 'h-6 rounded-sm border-success/30 bg-success/10 px-2 text-success hover:bg-success/15'
                : 'h-6 rounded-full border-border bg-secondary/70 px-2.5 text-foreground hover:bg-accent',
            )}
          >
            <span
              aria-hidden
              className="size-1.5 shrink-0 rounded-full bg-success"
            />
            <span className="font-mono tabular-nums">
              localhost:{entry.port}
            </span>
            <span
              aria-hidden
              className={inline ? 'text-success/70' : 'text-muted-foreground'}
            >
              ·
            </span>
            <span
              className={cn(
                'inline-flex items-center gap-0.5',
                inline ? 'text-success' : 'text-muted-foreground',
              )}
            >
              {pick({ zh: '右分屏预览', en: 'Preview right' })}
              <ArrowUpRight aria-hidden className="size-3" />
            </span>
          </button>
        );
      })}
    </div>
  );
}
