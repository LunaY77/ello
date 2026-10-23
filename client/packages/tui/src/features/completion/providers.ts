import {
  matchText,
  rankItems,
  skillReference,
  type CommandRegistry,
  type CommandSpec,
} from '@ello/client';
import type { Skill, SkillList } from '@ello/protocol';

import {
  tokenAt,
  type CompletionMatch,
  type CompletionProvider,
  type Suggestion,
  type SuggestionList,
} from './provider';

import { label, optionText as text } from '@/features/commands';
import type { TuiCommandHost } from '@/features/commands';

/** 第一个 token 内、以 `/` 开头且其后只有小写字母与连字符：命令。 */
export function commandProvider(
  registry: CommandRegistry<TuiCommandHost>,
  host: () => TuiCommandHost,
): CompletionProvider {
  return {
    id: 'command',
    remote: false,
    match(value, cursor) {
      const token = tokenAt(value, cursor);
      if (!token || token.from !== 0 || !/^\/[a-z-]*$/.test(token.token))
        return null;
      return { from: 0, to: token.to, query: token.token.slice(1) };
    },
    async suggest(query) {
      const specs = registry.list();
      const ranked = rankItems(
        specs.map((spec, order) => ({
          key: spec.id,
          title: spec.slash,
          keywords: [
            ...(spec.aliases ?? []),
            label(spec.id).title.toLowerCase(),
            ...(spec.keywords ?? []),
          ],
          order,
          spec,
        })),
        query,
      );
      const items = ranked.map(({ item, matches }): Suggestion => {
        const spec = item.spec as CommandSpec<TuiCommandHost>;
        const args = label(spec.id).args;
        const enabled = spec.enabled?.(host()) ?? true;
        return {
          label: `/${spec.slash}${args ? ` ${args}` : ''}`,
          ...(args
            ? {
                dim: [
                  spec.slash.length + 1,
                  spec.slash.length + 2 + args.length,
                ] as [number, number],
              }
            : {}),
          detail: enabled === true ? label(spec.id).description : text(enabled),
          ...(enabled === true ? {} : { detailTone: 'warning' as const }),
          insert: spec.param ? `/${spec.slash} ` : `/${spec.slash}`,
          matched: matches.map((i) => i + 1),
          submit: !spec.param,
          reopen: !!spec.param,
        };
      });
      return { items };
    },
  };
}

/** 第二个 token，第一个 token 是一条 choice 参数的命令：参数候选。选项在进入参数时请求一次，之后本地过滤。 */
export function argumentProvider(
  registry: CommandRegistry<TuiCommandHost>,
  host: () => TuiCommandHost,
): CompletionProvider {
  let cache: { command: string; options: Promise<Suggestion[]> } | null = null;
  let command: CommandSpec<TuiCommandHost> | null = null;
  return {
    id: 'argument',
    remote: false,
    match(value, cursor) {
      const head = /^\/([a-z-]+) /.exec(value);
      if (!head) return null;
      const spec = registry.bySlash(head[1]!);
      if (!spec?.param || spec.param.kind !== 'choice') return null;
      const token = tokenAt(value, cursor);
      if (!token || token.from !== head[0].length) return null;
      command = spec;
      return { from: token.from, to: token.to, query: token.token };
    },
    async suggest(query) {
      const spec = command!;
      if (spec.param?.kind !== 'choice') return { items: [] };
      if (!cache || cache.command !== spec.id) {
        const param = spec.param;
        // 选项在进入参数时请求一次：不随单次按键的查询取消
        cache = {
          command: spec.id,
          options: Promise.resolve(
            param.options(host(), new AbortController().signal),
          ).then((options) =>
            options.map((option) => ({
              label: option.value,
              detail: [text(option.title), text(option.detail)]
                .filter((part) => part && part !== option.value)
                .join(' · '),
              insert: option.value,
              submit: true,
              ...(option.current ? { current: true } : {}),
            })),
          ),
        };
        cache.options.catch(() => {
          cache = null;
        });
      }
      const options = await cache.options;
      const ranked = rankItems(
        options.map((option, order) => ({
          key: option.label,
          title: option.label,
          order,
          option,
        })),
        query,
      );
      return {
        items: ranked.map((r) => ({ ...r.item.option, matched: r.matches })),
        empty: `No ${label(spec.id).title.toLowerCase()} matches "${query}"`,
      };
    },
  };
}

/** `@` 文件引用：查询原样交给 fs.search，结果按 Server 给出的顺序展示。 */
export function fileProvider(
  search: (
    query: string,
    signal: AbortSignal,
  ) => Promise<{ paths: readonly string[]; truncated: boolean }>,
): CompletionProvider {
  return {
    id: 'file',
    remote: true,
    match(value, cursor) {
      const token = tokenAt(value, cursor);
      if (!token || !token.token.startsWith('@')) return null;
      return {
        from: token.from,
        to: token.to,
        query: token.token.slice(1).replace(/^"/, ''),
      };
    },
    async suggest(query, signal) {
      const result = await search(query, signal);
      const browse = query === '' || query.includes('/');
      const directory = browse
        ? query.slice(0, query.lastIndexOf('/') + 1)
        : '';
      const items = result.paths.map((path): Suggestion => {
        const isDir = path.endsWith('/');
        const trimmed = isDir ? path.slice(0, -1) : path;
        const cut = trimmed.lastIndexOf('/') + 1;
        const quoted = /\s/.test(path) ? `@"${path}"` : `@${path}`;
        const match = matchText(query.slice(directory.length), path.slice(cut));
        return {
          label: path,
          ...(cut > 0 ? { dim: [0, cut] as [number, number] } : {}),
          insert: isDir ? quoted : `${quoted} `,
          ...(isDir ? { reopen: true } : {}),
          ...(match ? { matched: match.matches.map((i) => i + cut) } : {}),
        };
      });
      return {
        items,
        empty: browse
          ? `No matches in ${directory || './'}`
          : `No files match "${query}"`,
        ...(result.truncated
          ? {
              footnote:
                'Large directory · results may be incomplete · type a path to narrow',
            }
          : {}),
      };
    },
  };
}

/** `$` skill 引用：进入时请求一次 skill.list，本地过滤；有失败的 skill 时 warning footnote。 */
export function skillProvider(
  list: (signal: AbortSignal) => Promise<SkillList>,
): CompletionProvider {
  let cache: Promise<SkillList> | null = null;
  return {
    id: 'skill',
    remote: false,
    match(value, cursor) {
      const token = tokenAt(value, cursor);
      if (!token || !/^\$[a-z0-9-]*$/.test(token.token)) {
        cache = null;
        return null;
      }
      return { from: token.from, to: token.to, query: token.token.slice(1) };
    },
    async suggest(query) {
      // 进入时请求一次，本次补全期间本地过滤：不随单次按键的查询取消
      cache ??= list(new AbortController().signal);
      const { skills, problems } = await cache.catch((error: unknown) => {
        cache = null;
        throw error;
      });
      const ranked = rankItems(
        skills.map((skill: Skill, order) => ({
          key: skill.name,
          title: skill.name,
          detail: skill.description,
          order,
          skill,
        })),
        query,
      );
      const result: SuggestionList = {
        items: ranked.map(({ item, matches }) => ({
          label: `$${item.skill.name}`,
          detail: `${item.skill.level === 'user' ? 'user · ' : ''}${item.skill.description.split('\n')[0] ?? ''}`,
          insert: `${skillReference(item.skill.name)} `,
          matched: matches.map((i) => i + 1),
        })),
      };
      if (problems.length) {
        const first = problems[0]!;
        const name = first.path.split('/').slice(-2).join('/');
        return {
          ...result,
          footnote: `! ${problems.length} skill${problems.length === 1 ? '' : 's'} failed to load: ${name}: ${first.message}${problems.length > 1 ? ` (+${problems.length - 1} more)` : ''}`,
          footnoteTone: 'warning',
        };
      }
      return result;
    },
  };
}

export type { CompletionMatch };
