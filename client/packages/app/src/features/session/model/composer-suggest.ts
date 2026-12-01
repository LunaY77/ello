import { baseName } from './session-meta';

import type { WorkbenchBot, WorkspaceFile } from '@/lib/api';
import type { MessageKey } from '@/lib/i18n';

export type InlineSlashCommand =
  '/compact' | '/review' | '/plan' | '/btw' | '/diff' | '/terminal' | '/soul';

export interface ComposerTriggerMatch {
  kind: 'mention' | 'slash';
  start: number;
  end: number;
  query: string;
}

/** 识别光标前的 `@query`（提及 Bot/文件）或 `/query`（指令）。 */
export function findComposerTrigger(
  text: string,
  cursor: number,
): ComposerTriggerMatch | null {
  const before = text.slice(0, cursor);
  const mention = /(?:^|\s)@([a-zA-Z0-9._/-]*)$/.exec(before);
  if (mention) {
    const query = mention[1] ?? '';
    return {
      kind: 'mention',
      start: cursor - query.length - 1,
      end: cursor,
      query,
    };
  }
  const slash = /(?:^|\s)\/([a-zA-Z0-9-]*)$/.exec(before);
  if (slash) {
    const query = slash[1] ?? '';
    return {
      kind: 'slash',
      start: cursor - query.length - 1,
      end: cursor,
      query,
    };
  }
  return null;
}

export type SuggestItem =
  | { kind: 'bot'; id: string; bot: WorkbenchBot }
  | { kind: 'file'; id: string; path: string }
  | {
      kind: 'command';
      id: InlineSlashCommand;
      command: InlineSlashCommand;
      descKey: MessageKey;
    };

export const SLASH_COMMAND_SPECS: readonly {
  command: InlineSlashCommand;
  descKey: MessageKey;
}[] = [
  { command: '/compact', descKey: 'composer.cmdCompact' },
  { command: '/review', descKey: 'composer.cmdReview' },
  { command: '/plan', descKey: 'composer.cmdPlan' },
  { command: '/btw', descKey: 'composer.cmdBtw' },
  { command: '/diff', descKey: 'composer.cmdDiff' },
  { command: '/terminal', descKey: 'composer.cmdTerminal' },
  { command: '/soul', descKey: 'composer.cmdSoul' },
];

export function buildSuggestItems(
  kind: 'mention' | 'slash',
  query: string,
  bots: readonly WorkbenchBot[],
  files: Record<string, WorkspaceFile>,
): SuggestItem[] {
  const q = query.trim().toLowerCase();
  if (kind === 'slash') {
    return SLASH_COMMAND_SPECS.filter(
      (item) => !q || item.command.slice(1).toLowerCase().includes(q),
    ).map((item) => ({
      kind: 'command' as const,
      id: item.command,
      command: item.command,
      descKey: item.descKey,
    }));
  }
  const matchedBots: SuggestItem[] = bots
    .filter(
      (bot) =>
        !q ||
        bot.id.toLowerCase().includes(q) ||
        bot.role.zh.toLowerCase().includes(q) ||
        bot.role.en.toLowerCase().includes(q),
    )
    .map((bot) => ({ kind: 'bot', id: `bot:${bot.id}`, bot }));

  const matchedFiles: SuggestItem[] = Object.keys(files)
    .filter(
      (path) =>
        !q ||
        path.toLowerCase().includes(q) ||
        baseName(path).toLowerCase().includes(q),
    )
    .map((path) => ({ kind: 'file', id: `file:${path}`, path }));

  return [...matchedBots, ...matchedFiles];
}
