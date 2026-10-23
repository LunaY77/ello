import {
  matchText,
  rankItems,
  skillReference,
  type CommandRegistry,
  type CommandSpec,
  type ParamOption,
} from '@ello/client';
import type { Skill, SkillList } from '@ello/protocol';

import { commandLabel, text } from '@/features/commands';

export type CompletionKind = 'command' | 'option' | 'file' | 'skill';

export interface Suggestion {
  key: string;
  label: string;
  /** label 中以 muted 显示的前缀长度（文件路径的目录部分）。 */
  dimPrefix?: number;
  /** 参数提示（`[markdown|jsonl]`），muted 显示在 label 之后。 */
  hint?: string;
  detail?: string;
  /** 不可用原因：条目 muted 显示，↩ 不执行。 */
  disabled?: string;
  /** label 中命中字符的下标。 */
  matched?: readonly number[];
  /** 替换 [from, to) 的文本。 */
  insert: string;
  /** ↩ 接受后执行（命令、参数选项）而不是只补全。 */
  submit?: boolean;
  /** 接受后保持打开，以新的 token 重新匹配（进入目录、进入参数阶段）。 */
  reopen?: boolean;
  /** 接受后选中 [selectFrom, 文本末尾)（/rename 预填的标题）。 */
  selectFrom?: number;
  current?: boolean;
  icon?: 'file' | 'dir' | 'parent';
}

export interface SuggestionList {
  items: readonly Suggestion[];
  /** items 为空时显示的一行；缺省时浮层关闭。 */
  empty?: string;
  footnote?: string;
}

export interface CompletionMatch {
  from: number;
  to: number;
  query: string;
}

export interface CompletionProvider {
  kind: CompletionKind;
  /** listbox 的可访问名称。 */
  label: string;
  /** true：suggest 发请求，宿主去抖 80ms 并取消旧请求。 */
  remote: boolean;
  match(value: string, cursor: number): CompletionMatch | null;
  suggest(query: string, signal: AbortSignal): Promise<SuggestionList>;
}

/** 光标所在 token：从行首或空白之后开始到光标为止。 */
export function tokenAt(
  value: string,
  cursor: number,
): { from: number; to: number; token: string } {
  let from = cursor;
  while (from > 0 && !/\s/.test(value[from - 1]!)) from -= 1;
  let to = cursor;
  while (to < value.length && !/\s/.test(value[to]!)) to += 1;
  return { from, to, token: value.slice(from, cursor) };
}

export interface CommandContext<H> {
  registry: CommandRegistry<H & import('@ello/client').CommandHost>;
  host(): H & import('@ello/client').CommandHost;
  /** 草稿中的 /model、/effort 由 App 自己处理（只改草稿参数）。 */
  override?(spec: CommandSpec<never>): {
    enabled: true | string;
    options?(signal: AbortSignal): Promise<readonly ParamOption[]>;
  } | null;
}

function enabledText<H>(
  spec: CommandSpec<never>,
  context: CommandContext<H>,
): true | string {
  const override = context.override?.(spec);
  if (override) return override.enabled;
  const enabled =
    (spec as unknown as CommandSpec).enabled?.(context.host()) ?? true;
  return enabled === true ? true : text(enabled);
}

/** 第一个字符是 `/` 且光标在第一个 token 内：命令；顺序始终是注册顺序。 */
export function commandProvider<H>(
  context: CommandContext<H>,
): CompletionProvider {
  return {
    kind: 'command',
    label: '命令',
    remote: false,
    match(value, cursor) {
      const token = tokenAt(value, cursor);
      if (token.from !== 0 || !/^\/[a-z-]*$/.test(token.token)) return null;
      return { from: 0, to: token.to, query: token.token.slice(1) };
    },
    async suggest(query) {
      const specs = context.registry.list() as unknown as CommandSpec<never>[];
      const ranked = rankItems(
        specs.map((spec, order) => ({
          key: spec.id,
          title: spec.slash,
          keywords: [
            ...(spec.aliases ?? []),
            ...(spec.keywords ?? []),
            commandLabel(spec.id).title,
          ],
          order,
          spec,
        })),
        query,
      );
      const items = ranked.map(({ item, matches }): Suggestion => {
        const spec = item.spec;
        const label = commandLabel(spec.id);
        const enabled = enabledText(spec, context);
        const choice = spec.param?.kind === 'choice';
        const textParam = spec.param?.kind === 'text' && !spec.param.optional;
        return {
          key: spec.id,
          label: `/${spec.slash}`,
          ...(label.args ? { hint: label.args } : {}),
          detail: label.description,
          ...(enabled === true ? {} : { disabled: enabled }),
          matched: matches.map((index) => index + 1),
          insert: choice || textParam ? `/${spec.slash} ` : `/${spec.slash}`,
          submit: !(choice || textParam),
          reopen: choice,
        };
      });
      return { items };
    },
  };
}

/** `/<命令> ` 之后、命令有选择型参数：选项在进入参数阶段时请求一次，之后本地过滤；当前值带对勾。 */
export function optionProvider<H>(
  context: CommandContext<H>,
): CompletionProvider & { reset(): void } {
  let cache: {
    id: string;
    options: Promise<readonly ParamOption[]>;
    controller: AbortController;
  } | null = null;
  let spec: CommandSpec<never> | null = null;
  return {
    kind: 'option',
    label: '选项',
    remote: false,
    reset() {
      cache?.controller.abort();
      cache = null;
    },
    match(value, cursor) {
      const head = /^\/([a-z-]+) /.exec(value);
      if (!head) return null;
      const found = context.registry.bySlash(head[1]!) as unknown as
        CommandSpec<never> | undefined;
      if (!found || found.param?.kind !== 'choice' || cursor < head[0].length)
        return null;
      spec = found;
      return {
        from: head[0].length,
        to: value.length,
        query: value.slice(head[0].length, cursor).trim(),
      };
    },
    async suggest(query) {
      const current = spec!;
      if (!cache || cache.id !== current.id) {
        cache?.controller.abort();
        const controller = new AbortController();
        const override = context.override?.(current);
        const param = (current as unknown as CommandSpec).param;
        const load = override?.options
          ? override.options(controller.signal)
          : param?.kind === 'choice'
            ? Promise.resolve(param.options(context.host(), controller.signal))
            : Promise.resolve([]);
        cache = { id: current.id, options: load, controller };
        load.catch(() => {
          if (cache?.options === load) cache = null;
        });
      }
      const options = await cache.options;
      const ranked = rankItems(
        options.map((option, order) => ({
          key: option.value,
          title: option.value,
          keywords: [text(option.title)],
          order,
          option,
        })),
        query,
      );
      return {
        items: ranked.map(({ item, matches }) => {
          const title = text(item.option.title);
          return {
            key: item.option.value,
            label: item.option.value,
            detail: [
              title !== item.option.value ? title : '',
              item.option.detail ? text(item.option.detail) : '',
            ]
              .filter(Boolean)
              .join(' · '),
            matched: matches,
            insert: item.option.value,
            submit: true,
            ...(item.option.current ? { current: true } : {}),
            ...(item.option.disabled
              ? { disabled: text(item.option.disabled) }
              : {}),
          };
        }),
        empty: `没有匹配“${query}”的选项`,
      };
    },
  };
}

/** `@` 文件引用：查询原样交给 fs.search，结果按 Server 给出的顺序展示，不重排。 */
export function fileProvider(
  search: (
    query: string,
    signal: AbortSignal,
  ) => Promise<{ paths: readonly string[]; truncated: boolean }>,
): CompletionProvider {
  return {
    kind: 'file',
    label: '文件',
    remote: true,
    match(value, cursor) {
      const token = tokenAt(value, cursor);
      if (!token.token.startsWith('@')) return null;
      return {
        from: token.from,
        to: token.to,
        query: token.token.slice(1).replace(/^"/, ''),
      };
    },
    async suggest(query, signal) {
      const result = await search(query, signal);
      const browse =
        query === '' || query.endsWith('/') || query.includes('../');
      const directory = query.includes('/')
        ? query.slice(0, query.lastIndexOf('/') + 1)
        : '';
      const items = result.paths.map((path): Suggestion => {
        const isDir = path.endsWith('/');
        const trimmed = isDir ? path.slice(0, -1) : path;
        const cut = trimmed.lastIndexOf('/') + 1;
        const quoted = /\s/.test(path) ? `@"${path}"` : `@${path}`;
        const match = matchText(query.slice(directory.length), path.slice(cut));
        return {
          key: path,
          label: path,
          dimPrefix: cut,
          insert: isDir ? quoted : `${quoted} `,
          ...(isDir ? { reopen: true } : {}),
          ...(match && query.slice(directory.length)
            ? { matched: match.matches.map((index) => index + cut) }
            : {}),
          icon: path.endsWith('../') ? 'parent' : isDir ? 'dir' : 'file',
        };
      });
      return {
        items,
        empty: browse ? `${directory || './'} 中没有匹配项` : '没有匹配的文件',
        ...(result.truncated
          ? {
              footnote: `只显示前 ${result.paths.length} 个 · 继续输入以缩小范围`,
            }
          : {}),
      };
    },
  };
}

/** `$` skill 引用：本视图第一次输入 `$` 时请求一次并缓存，窗口重新获得焦点后失效。 */
export function skillProvider(
  list: (signal: AbortSignal) => Promise<SkillList>,
): CompletionProvider & { invalidate(): void } {
  let cache: {
    promise: Promise<SkillList>;
    controller: AbortController;
  } | null = null;
  return {
    kind: 'skill',
    label: 'skill',
    remote: false,
    invalidate() {
      cache?.controller.abort();
      cache = null;
    },
    match(value, cursor) {
      const token = tokenAt(value, cursor);
      if (!/^\$[a-z0-9-]*$/.test(token.token)) return null;
      return { from: token.from, to: token.to, query: token.token.slice(1) };
    },
    async suggest(query) {
      if (!cache) {
        const controller = new AbortController();
        const promise = list(controller.signal);
        cache = { promise, controller };
        promise.catch(() => {
          if (cache?.promise === promise) cache = null;
        });
      }
      const { skills } = await cache.promise;
      const sorted = [...skills].sort((a, b) => a.name.localeCompare(b.name));
      const ranked = rankItems(
        sorted.map((skill: Skill, order) => ({
          key: skill.name,
          title: skill.name,
          detail: skill.description,
          order,
          skill,
        })),
        query,
      );
      return {
        items: ranked.map(({ item, matches }) => ({
          key: item.skill.name,
          label: `$${item.skill.name}`,
          detail: firstSentence(item.skill.description),
          matched: matches.map((index) => index + 1),
          insert: `${skillReference(item.skill.name)} `,
        })),
        empty: '没有匹配的 skill',
      };
    },
  };
}

function firstSentence(text: string): string {
  const line = text.split('\n')[0] ?? '';
  const match = /^(.+?[。.!?！？])(\s|$)/.exec(line);
  return match ? match[1]! : line;
}
