import type { ElloClient } from '../client.js';
import type { ExportFormat } from '../session-ops.js';
import type { UserInput } from '../state/types.js';
import type { Message } from './messages.js';

/** 一条作用于当前会话的 `/` 命令；TUI 与 App 共用清单、参数、可用条件与执行逻辑。 */
export interface CommandSpec<H extends CommandHost = CommandHost> {
  /** 稳定 ID，例如 "session.model"；标题、说明与测试按它索引。 */
  id: string;
  /** `/` 命令名（不含 "/"，小写连字符）。 */
  slash: string;
  aliases?: readonly string[];
  /** 额外匹配词（英文），参与 rankItems 的 1–3 档。 */
  keywords?: readonly string[];
  param?: ParamSpec<H>;
  /** true 可用；Message 为不可用原因。 */
  enabled?(host: H): true | Message;
  /** choice 为选项 value；text 为输入文本；没有参数时 undefined。 */
  run(host: H, arg: string | undefined): Promise<void>;
}

export type ParamSpec<H extends CommandHost = CommandHost> =
  | {
      kind: 'choice';
      optional?: boolean;
      options(host: H, signal: AbortSignal): Promise<readonly ParamOption[]> | readonly ParamOption[];
    }
  | { kind: 'text'; optional?: boolean; initial?(host: H): string; validate?(value: string): true | Message };

export interface ParamOption {
  value: string;
  /** 数据（模型名、输入预览）为字符串；固定选项（effort 档位）为 Message。 */
  title: string | Message;
  detail?: string | Message;
  keywords?: readonly string[];
  /** 当前值：打勾并作为初始高亮。 */
  current?: boolean;
  disabled?: Message;
}

/** 界面回调，由各端实现。 */
export interface CommandHost {
  readonly client: ElloClient;
  /** 当前会话；App 草稿与 TUI `-r` 的 picker 阶段为 null。 */
  readonly sessionId: string | null;
  /** 在当前执行目录新建，沿用当前模型与 effort。 */
  newSession(): Promise<void>;
  openSession(sessionId: string): Promise<void>;
  /** /resume 无参数。 */
  pickSession(): void;
  setComposer(content: UserInput): void;
  confirm(request: ConfirmRequest): Promise<boolean>;
  /** 保存导出内容；返回保存位置，用户取消时为 null。 */
  saveExport(file: { name: string; content: string; format: ExportFormat }): Promise<string | null>;
  notify(message: Message, level?: 'info' | 'error'): void;
  // TODO(memory)：showDocument。
}

export interface ConfirmRequest {
  title: Message;
  body: Message;
  confirmLabel: Message;
  destructive?: boolean;
}

export class CommandRegistry<H extends CommandHost = CommandHost> {
  private readonly specs: CommandSpec<H>[] = [];

  constructor(specs: readonly CommandSpec<H>[] = []) {
    for (const spec of specs) this.register(spec);
  }

  /** id、slash 或别名重复时抛错；返回注销函数。 */
  register(spec: CommandSpec<H>): () => void {
    if (this.get(spec.id)) throw new Error(`duplicate command id: ${spec.id}`);
    for (const name of [spec.slash, ...(spec.aliases ?? [])]) {
      if (this.bySlash(name)) throw new Error(`duplicate command name: ${name}`);
    }
    this.specs.push(spec);
    return () => {
      const index = this.specs.indexOf(spec);
      if (index >= 0) this.specs.splice(index, 1);
    };
  }

  /** 注册顺序，即 `/` 补全空查询时的顺序。 */
  list(): readonly CommandSpec<H>[] {
    return [...this.specs];
  }

  get(id: string): CommandSpec<H> | undefined {
    return this.specs.find((spec) => spec.id === id);
  }

  /** 名称或别名，不区分大小写。 */
  bySlash(name: string): CommandSpec<H> | undefined {
    const lower = name.toLowerCase();
    return this.specs.find((spec) => spec.slash === lower || (spec.aliases ?? []).includes(lower));
  }
}

/** 行首 "/" 到第一个空白为名称，其余去掉首尾空白为 rawArgs；不以 "/" 开头返回 null。 */
export function parseSlash(text: string): { name: string; rawArgs: string } | null {
  const match = /^\/(\S*)\s*([\s\S]*)$/.exec(text);
  return match ? { name: match[1]!, rawArgs: match[2]!.trim() } : null;
}
