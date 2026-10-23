import {
  CommandRegistry,
  effortLevel,
  sharedCommands,
  type CommandHost,
  type ConfirmRequest,
  type ElloClient,
  type ExportFormat,
  type Message,
  type UserInput,
} from '@ello/client';
import { toast } from 'sonner';

import { messageText } from './labels';

import { confirm } from '@/components/confirm';
import { currentRoute, navigate } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { exportSave, revealItem } from '@/lib/tauri';
import { connectionView } from '@/store/connections';
import { draftKey, type Attachment, getUiState } from '@/store/ui';

/** CommandHost 的 App 实现：client 与 sessionId 取自当前路由。 */
export class AppCommandHost implements CommandHost {
  constructor(
    readonly connectionId: string,
    readonly client: ElloClient,
  ) {}

  get sessionId(): string | null {
    const route = currentRoute();
    return route && route.connectionId === this.connectionId
      ? route.sessionId
      : null;
  }

  /** 当前会话的执行目录、模型与思考强度带到新草稿。 */
  async newSession(): Promise<void> {
    const session = this.sessionId
      ? connectionView(this.connectionId)?.sessions[this.sessionId]
      : undefined;
    const ui = getUiState();
    if (session) {
      ui.setDraftCwd(this.connectionId, session.cwd);
      const level = effortLevel(session.params.model_settings);
      ui.setDraftParams(this.connectionId, {
        model: session.params.model,
        effort: level === 'default' ? null : level,
      });
    }
    navigate(this.connectionId, null);
  }

  /** 最近一次 openSession 之前所在的会话（分叉后“回到原会话”）。 */
  private openedFrom: string | null = null;

  async openSession(sessionId: string): Promise<void> {
    this.openedFrom = this.sessionId;
    navigate(this.connectionId, sessionId);
  }

  pickSession(): void {
    getUiState().openPalette('sessions');
  }

  /** 写入当前路由的草稿（回退把原输入填回 composer）。 */
  setComposer(content: UserInput): void {
    const key = draftKey(this.connectionId, this.sessionId);
    const parts =
      typeof content === 'string'
        ? [{ type: 'text' as const, text: content }]
        : content;
    const text = parts
      .flatMap((part) => (part.type === 'text' ? [part.text] : []))
      .join('\n\n');
    const images: Attachment[] = parts.flatMap((part, index) => {
      if (part.type !== 'image_url') return [];
      const url =
        typeof part.image_url === 'string'
          ? part.image_url
          : part.image_url.url;
      return [
        {
          id: `restored-${Date.now()}-${index}`,
          name: `图片 ${index + 1}`,
          url,
          bytes: Math.floor((url.length * 3) / 4),
        },
      ];
    });
    getUiState().setDraft(key, { text, images });
    window.dispatchEvent(new CustomEvent('ello:focus-composer'));
  }

  confirm(request: ConfirmRequest): Promise<boolean> {
    return confirm({
      title: messageText(request.title),
      body: messageText(request.body),
      confirmLabel: messageText(request.confirmLabel),
      ...(request.destructive ? { destructive: true } : {}),
    });
  }

  async saveExport(file: {
    name: string;
    content: string;
    format: ExportFormat;
  }): Promise<string | null> {
    if (isDesktop()) {
      const path = await exportSave(file.name, file.content);
      return path;
    }
    const type =
      file.format === 'markdown' ? 'text/markdown' : 'application/x-ndjson';
    const url = URL.createObjectURL(
      new Blob([file.content], { type: `${type};charset=utf-8` }),
    );
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = file.name;
    anchor.rel = 'noopener';
    document.body.append(anchor);
    anchor.click();
    anchor.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
    return file.name;
  }

  notify(message: Message, level: 'info' | 'error' = 'info'): void {
    const content = messageText(message);
    if (level === 'error') {
      toast.error(content, { duration: 6000 });
      return;
    }
    if (message.key === 'export.done' && isDesktop()) {
      const location = String(message.params?.location ?? '');
      toast.success(content, {
        action: {
          label: '在文件夹中显示',
          onClick: () => void revealItem(location),
        },
      });
      return;
    }
    if (message.key === 'fork.done') {
      const from = this.openedFrom;
      toast.success('已分叉为新会话', {
        ...(from
          ? {
              action: {
                label: '回到原会话',
                onClick: () => navigate(this.connectionId, from),
              },
            }
          : {}),
      });
      return;
    }
    // 重命名等结果就在眼前的操作由 transcript 中的系统提示说明，不弹 Toast。
    if (message.key === 'rename.done') return;
    toast(content);
  }
}

/** 共享命令单例：按 sharedCommands 的顺序注册，App 不追加命令（外壳操作在命令面板与快捷键中）。 */
export const registry = new CommandRegistry<AppCommandHost>(
  sharedCommands as never,
);

const hosts = new WeakMap<ElloClient, AppCommandHost>();

/** 每个连接一个宿主（按 client 缓存）。 */
export function hostFor(entry: {
  id: string;
  client: ElloClient;
}): AppCommandHost {
  let host = hosts.get(entry.client);
  if (!host) {
    host = new AppCommandHost(entry.id, entry.client);
    hosts.set(entry.client, host);
  }
  return host;
}
