import type {
  ComposerChatRef,
  ComposerSkill,
  ComposerSlashCommand,
  ComposerSuggestItem,
  ComposerTriggerKind,
  ComposerTriggerMatch,
  SkillSource,
} from './types';

import type {
  Bot,
  HarnessId,
  SkillDescriptor,
  SlashCommandSpec,
} from '@/lib/api';

/** 工作台内置通用斜杠命令（不含 Provider 专属命令；Provider 命令全部由 `/v1/harnesses` 动态水合）。 */
const BUILTIN_SLASH_COMMANDS: readonly ComposerSlashCommand[] = [
  {
    id: 'cmd:/compact',
    command: '/compact',
    description: 'Compact conversation context to free space',
    source: 'builtin',
  },
  {
    id: 'cmd:/plan',
    command: '/plan',
    description: 'Draft a step-by-step plan before editing',
    source: 'builtin',
  },
  {
    id: 'cmd:/review',
    command: '/review',
    description: 'Review current branch changes and diff',
    source: 'builtin',
  },
  {
    id: 'cmd:/btw',
    command: '/btw',
    description: 'Ask a side question in a fork beside this chat',
    source: 'builtin',
  },
  {
    id: 'cmd:/fork',
    command: '/fork',
    description: 'Fork this chat from its latest response',
    source: 'builtin',
  },
  {
    id: 'cmd:/terminal',
    command: '/terminal',
    description: 'Open built-in PTY terminal',
    source: 'builtin',
  },
  {
    id: 'cmd:/soul',
    command: '/soul',
    description: 'Inspect the active Bot SOUL.md persona',
    source: 'builtin',
  },
];

/** 将后端 `GET /v1/skills` 返回的 `SkillDescriptor` 映射为 `ComposerSkill`。 */
export function skillDescriptorToComposerSkill(
  descriptor: SkillDescriptor,
): ComposerSkill {
  const source: SkillSource = descriptor.source;
  return {
    id: descriptor.id,
    name: descriptor.name,
    summary: descriptor.summary || descriptor.description,
    description: descriptor.description || descriptor.summary,
    source,
    sourcePath: descriptor.path,
  };
}

/** 取文件路径基名。 */
export function fileBaseName(path: string): string {
  const idx = path.lastIndexOf('/');
  return idx >= 0 ? path.slice(idx + 1) : path;
}

import { isValidMentionLeftBoundary } from '@/utils/bot-name';

/**
 * 在当前段落光标前的文本中识别 `@`、`/` 两类触发器（C15 彻底移除 `$`）。
 * 文本中的行内原子节点以 `'\uFFFC'` 占位（长度 1，与 ProseMirror nodeSize=1 对齐）。
 * - `@` 触发器支持中文、Unicode 与带空格的多词 Bot 名：
 *   - query 不含空白时放行任意非控制/非 `@` 字符（支持 `@架构师`、`@src/foo.ts`）；
 *   - query 含空格时仅当至少一个活跃 Bot 名称（`activeBotNames`）包含该 query 才保持弹窗打开，
 *     否则普通句内空格后立即收起，避免误打扰；
 * - `/` 禁止 query 包含 `/`，输入 `/Users/foo/bar` 或 `https://...` 时立即返回 `null`；
 * - 仅当整篇文档 `/` 之前不存在任何非空白文本或行内原子芯片时，`isDocumentStart` 为 `true`。
 */
export function findComposerTriTrigger(
  textBeforeCursor: string,
  blockStartPos: number,
  hasPrecedingBlocks = false,
  activeBotNames: readonly string[] = [],
): ComposerTriggerMatch | null {
  const cursorOffset = textBeforeCursor.length;

  // 向前扫描最近的合法 `@` 边界，兼容中文、Unicode 与带空格的 Bot 名称。
  const atIdx = textBeforeCursor.lastIndexOf('@');
  if (atIdx >= 0 && isValidMentionLeftBoundary(textBeforeCursor, atIdx)) {
    const query = textBeforeCursor.slice(atIdx + 1);
    const hasLineBreakOrAtom = /[\r\n\t\uFFFC]/.test(query);
    if (!hasLineBreakOrAtom) {
      const hasSpace = query.includes(' ');
      if (!hasSpace) {
        return {
          kind: 'mention',
          from: blockStartPos + atIdx,
          to: blockStartPos + cursorOffset,
          query,
        };
      }
      const lowerQuery = query.toLowerCase();
      const matchesMultiWordBot =
        activeBotNames.length > 0 &&
        activeBotNames.some((botName) =>
          botName.toLowerCase().includes(lowerQuery),
        );
      if (matchesMultiWordBot) {
        return {
          kind: 'mention',
          from: blockStartPos + atIdx,
          to: blockStartPos + cursorOffset,
          query,
        };
      }
    }
  }

  const slashMatch = /(?:^|[\s\uFFFC])\/([a-zA-Z0-9._:-]*)$/.exec(
    textBeforeCursor,
  );
  if (slashMatch) {
    const query = slashMatch[1] ?? '';
    const triggerLen = query.length + 1;
    const prefixBeforeSlash = textBeforeCursor.slice(
      0,
      cursorOffset - triggerLen,
    );
    const isDocumentStart =
      !hasPrecedingBlocks &&
      prefixBeforeSlash.trim().length === 0 &&
      !prefixBeforeSlash.includes('\uFFFC');
    return {
      kind: 'slash',
      from: blockStartPos + cursorOffset - triggerLen,
      to: blockStartPos + cursorOffset,
      query,
      isDocumentStart,
    };
  }

  return null;
}

/** 按当前 Harness 动态水合 `/` 命令集（内置 + `/v1/harnesses` 下发的 `provider_commands` + `/skill:<name>` 镜像）。 */
export function buildProviderSlashCommands(
  engine: HarnessId,
  skills: readonly ComposerSkill[],
  providerCommands: readonly SlashCommandSpec[] = [],
): ComposerSlashCommand[] {
  const seen = new Set<string>();
  const combined: ComposerSlashCommand[] = [];

  for (const cmd of BUILTIN_SLASH_COMMANDS) {
    if (seen.has(cmd.command)) continue;
    seen.add(cmd.command);
    combined.push(cmd);
  }

  for (const spec of providerCommands) {
    const command = spec.name.startsWith('/') ? spec.name : `/${spec.name}`;
    if (seen.has(command)) continue;
    seen.add(command);
    combined.push({
      id: `provider:${engine}:${command}`,
      command,
      description: spec.description,
      source: spec.source === 'builtin' ? 'builtin' : 'provider',
    });
  }

  for (const skill of skills) {
    const mirrorCmd = `/skill:${skill.name}`;
    if (seen.has(mirrorCmd)) continue;
    seen.add(mirrorCmd);
    combined.push({
      id: `skill-mirror:${skill.id}`,
      command: mirrorCmd,
      description: skill.summary,
      source: 'skill_mirror',
      skill,
    });
  }

  return combined;
}

export interface BuildSuggestOptions {
  kind: ComposerTriggerKind;
  query: string;
  engine: HarnessId;
  bots: readonly Bot[];
  filePaths: readonly string[];
  skills: readonly ComposerSkill[];
  providerCommands?: readonly SlashCommandSpec[];
  chatsByBot: ReadonlyMap<string, readonly ComposerChatRef[]>;
  /** 若用户在 `@` 弹窗中已钻入某 Bot 的 `Chats >` 子列表，则传入该 Bot ID。 */
  drillBotId?: string | null;
  /** 仅 `kind === 'slash'` 时有意义：文档首展示 Commands + Skills，非文档首/第 2 行/句中仅展示 Skills。 */
  isDocumentStart?: boolean;
}

/** 构造 `@` / `/` 补全列表（含 `@bot > Chats` 二级钻取与 `/` 文档首 vs 句中分流）。 */
export function buildTriSuggestItems({
  kind,
  query,
  engine,
  bots,
  filePaths,
  skills,
  providerCommands = [],
  chatsByBot,
  drillBotId = null,
  isDocumentStart = true,
}: BuildSuggestOptions): ComposerSuggestItem[] {
  const q = query.trim().toLowerCase();

  if (kind === 'slash') {
    const matchedSkills: ComposerSuggestItem[] = skills
      .filter((skill) => {
        if (!q) return true;
        const normalizedQ = q.startsWith('skill:')
          ? q.slice('skill:'.length)
          : q;
        return (
          skill.name.toLowerCase().includes(normalizedQ) ||
          `skill:${skill.name}`.toLowerCase().includes(q) ||
          skill.summary.toLowerCase().includes(normalizedQ) ||
          skill.description.toLowerCase().includes(normalizedQ)
        );
      })
      .map((skill) => ({
        kind: 'skill',
        id: `skill:${skill.id}`,
        skill,
      }));

    if (!isDocumentStart) {
      return matchedSkills;
    }

    const baseCommands = buildProviderSlashCommands(
      engine,
      [],
      providerCommands,
    );
    const matchedCommands: ComposerSuggestItem[] = baseCommands
      .filter(
        (cmd) =>
          !q ||
          cmd.command.slice(1).toLowerCase().includes(q) ||
          cmd.description.toLowerCase().includes(q),
      )
      .map((command) => ({
        kind: 'command',
        id: command.id,
        command,
      }));

    return [...matchedCommands, ...matchedSkills];
  }

  if (drillBotId) {
    const chats = chatsByBot.get(drillBotId) ?? [];
    const targetBot = bots.find((b) => b.id === drillBotId);
    const matchesPrefix =
      Boolean(q) &&
      (drillBotId.toLowerCase().startsWith(q) ||
        (targetBot?.name.toLowerCase().startsWith(q) ?? false));
    const effectiveQ = matchesPrefix ? '' : q;
    return chats
      .filter(
        (chat) =>
          !effectiveQ ||
          chat.title.toLowerCase().includes(effectiveQ) ||
          (chat.branch?.toLowerCase().includes(effectiveQ) ?? false),
      )
      .map((chat) => ({
        kind: 'chat',
        id: `chat:${chat.sessionId}`,
        chat,
      }));
  }

  const matchedBots: ComposerSuggestItem[] = bots
    .filter(
      (bot) =>
        !q ||
        bot.name.toLowerCase().includes(q) ||
        bot.role.toLowerCase().includes(q) ||
        bot.id.toLowerCase().includes(q),
    )
    .map((bot) => ({
      kind: 'bot',
      id: `bot:${bot.id}`,
      bot,
      chats: chatsByBot.get(bot.id) ?? [],
    }));

  const matchedFiles: ComposerSuggestItem[] = filePaths
    .filter(
      (path) =>
        !q ||
        path.toLowerCase().includes(q) ||
        fileBaseName(path).toLowerCase().includes(q),
    )
    .map((path) => ({
      kind: 'file',
      id: `file:${path}`,
      path,
    }));

  return [...matchedBots, ...matchedFiles];
}
