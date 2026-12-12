import type { JSONContent } from '@tiptap/core';

import { COMPOSER_TOKEN_NODE_NAME, segmentToTokenAttrs } from './serializer';
import { buildProviderSlashCommands, fileBaseName } from './suggest';
import type {
  ComposerChatRef,
  ComposerSegment,
  ComposerSkill,
  ComposerSlashCommand,
} from './types';

import type { Bot, HarnessId, SlashCommandSpec } from '@/lib/api';
import { isValidMentionRightBoundary } from '@/utils/bot-name';

/** 粘贴纯文本自动解析为原子芯片时的上下文选项。 */
export interface ParseComposerPasteOptions {
  bots?: readonly Bot[];
  filePaths?: readonly string[];
  skills?: readonly ComposerSkill[];
  providerCommands?: readonly SlashCommandSpec[];
  chatsByBot?: ReadonlyMap<string, readonly ComposerChatRef[]>;
  engine?: HarnessId;
}

const FILE_EXTENSIONS = new Set([
  'ts',
  'tsx',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'py',
  'pyi',
  'rs',
  'go',
  'md',
  'mdx',
  'json',
  'jsonc',
  'yaml',
  'yml',
  'toml',
  'css',
  'scss',
  'less',
  'html',
  'htm',
  'xml',
  'svg',
  'sql',
  'sh',
  'bash',
  'zsh',
  'txt',
  'csv',
  'env',
  'ini',
  'cfg',
  'conf',
  'lock',
  'vue',
  'svelte',
  'java',
  'kt',
  'swift',
  'c',
  'cc',
  'cpp',
  'h',
  'hpp',
  'rb',
  'php',
  'dockerfile',
  'makefile',
]);

const KNOWN_EXTRA_SLASH_COMMANDS = new Set([
  '/rewind',
  '/help',
  '/clear',
  '/reset',
  '/init',
  '/undo',
  '/redo',
]);

const HEX_COLOR_RE =
  /^(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;
const PURE_DIGITS_RE = /^\d+$/;
const TRAILING_PUNCT_RE = /[,;:!?)\]}'"。，；！？、]+$/;
const EMAIL_LEFT_CHAR_RE = /[a-zA-Z0-9._%+-]/;
const TOKEN_LEFT_BOUNDARY_RE = /[\s([{"'（【「]/;
const WHITESPACE_RE = /\s/;

function isLikelyFilePath(raw: string): boolean {
  if (raw.includes('/')) return true;
  if (raw.startsWith('.') && raw.length > 1) return true;
  const dotIdx = raw.lastIndexOf('.');
  if (dotIdx > 0 && dotIdx < raw.length - 1) {
    const ext = raw.slice(dotIdx + 1).toLowerCase();
    if (FILE_EXTENSIONS.has(ext)) return true;
  }
  return false;
}

function trimTokenTrailingPunctuation(raw: string): {
  core: string;
  trailing: string;
} {
  let core = raw;
  let trailing = '';

  const punctMatch = TRAILING_PUNCT_RE.exec(core);
  if (punctMatch) {
    trailing = punctMatch[0] + trailing;
    core = core.slice(0, -punctMatch[0].length);
  }

  while (core.endsWith('.')) {
    trailing = '.' + trailing;
    core = core.slice(0, -1);
  }

  return { core, trailing };
}

function pushText(segments: ComposerSegment[], text: string): void {
  if (!text) return;
  const prev = segments[segments.length - 1];
  if (prev?.type === 'text') {
    prev.text += text;
  } else {
    segments.push({ type: 'text', text });
  }
}

function collectKnownCommands(
  engine: HarnessId,
  skills: readonly ComposerSkill[],
  providerCommands: readonly SlashCommandSpec[],
): Map<string, ComposerSlashCommand> {
  const map = new Map<string, ComposerSlashCommand>();
  for (const cmd of buildProviderSlashCommands(
    engine,
    skills,
    providerCommands,
  )) {
    map.set(cmd.command.toLowerCase(), cmd);
  }
  return map;
}

function collectKnownChats(
  chatsByBot: ReadonlyMap<string, readonly ComposerChatRef[]>,
): ComposerChatRef[] {
  const list: ComposerChatRef[] = [];
  for (const chats of chatsByBot.values()) {
    for (const chat of chats) {
      list.push(chat);
    }
  }
  list.sort((a, b) => b.title.length - a.title.length);
  return list;
}

function isChatTitleTerminator(ch: string | undefined): boolean {
  if (!ch) return true;
  return WHITESPACE_RE.test(ch) || /[,.;:!?)}\]'"。，；！？、]/.test(ch);
}

/**
 * 将粘贴进输入框的纯文本按词边界解析为保序 `ComposerSegment[]`。
 */
export function parsePlainTextToSegments(
  rawText: string,
  options: ParseComposerPasteOptions = {},
): ComposerSegment[] {
  const normalized = rawText.replace(/\r\n?/g, '\n');
  if (!normalized) return [];

  const bots = options.bots ?? [];
  const filePaths = options.filePaths ?? [];
  const skills = options.skills ?? [];
  const providerCommands = options.providerCommands ?? [];
  const engine = options.engine ?? 'claude';
  const chatsByBot =
    options.chatsByBot ?? new Map<string, readonly ComposerChatRef[]>();

  const sortedBots = [...bots]
    .map((bot) => {
      const normName = bot.name.normalize('NFC');
      return { bot, normName, normKey: normName.toLowerCase() };
    })
    .filter((entry) => entry.normName.length > 0)
    .sort((a, b) => b.normName.length - a.normName.length);
  const botById = new Map<string, Bot>();
  for (const bot of bots) {
    botById.set(bot.id.toLowerCase(), bot);
  }

  const fileByLowerPath = new Map<string, string>();
  const fileByLowerBase = new Map<string, string>();
  for (const p of filePaths) {
    fileByLowerPath.set(p.toLowerCase(), p);
    const baseKey = fileBaseName(p).toLowerCase();
    if (!fileByLowerBase.has(baseKey)) {
      fileByLowerBase.set(baseKey, p);
    }
  }

  const skillByName = new Map<string, ComposerSkill>();
  for (const skill of skills) {
    skillByName.set(skill.name.toLowerCase(), skill);
    skillByName.set(skill.id.toLowerCase(), skill);
  }

  const knownCommands = collectKnownCommands(engine, skills, providerCommands);
  const knownChats = collectKnownChats(chatsByBot);

  const segments: ComposerSegment[] = [];
  const lines = normalized.split('\n');

  lines.forEach((line, lineIdx) => {
    if (lineIdx > 0) {
      pushText(segments, '\n');
    }

    let cursor = 0;
    const len = line.length;

    while (cursor < len) {
      const ch = line[cursor] ?? '';
      const prevChar = cursor > 0 ? line[cursor - 1] : undefined;

      if (
        ch === '@' &&
        (prevChar === undefined ||
          (!EMAIL_LEFT_CHAR_RE.test(prevChar) &&
            (TOKEN_LEFT_BOUNDARY_RE.test(prevChar) ||
              /[\u4e00-\u9fff]/.test(prevChar))))
      ) {
        const rest = line.slice(cursor + 1);
        // 优先按活跃 Bot 唯一名称长度降序最长前缀匹配（支持中文与带空格的多词名称）。
        let matchedLongestBot: { bot: Bot; consumedLen: number } | null = null;
        for (const candidate of sortedBots) {
          if (rest.length < candidate.normName.length) continue;
          if (
            rest.slice(0, candidate.normName.length).toLowerCase() !==
            candidate.normKey
          ) {
            continue;
          }
          if (
            !isValidMentionRightBoundary(
              candidate.normName,
              line,
              cursor + 1 + candidate.normName.length,
            )
          ) {
            continue;
          }
          matchedLongestBot = {
            bot: candidate.bot,
            consumedLen: candidate.normName.length,
          };
          break;
        }
        if (matchedLongestBot) {
          segments.push({
            type: 'bot_mention',
            bot_id: matchedLongestBot.bot.id,
            name: matchedLongestBot.bot.name,
          });
          cursor += 1 + matchedLongestBot.consumedLen;
          continue;
        }

        const rawMatch = /^([a-zA-Z0-9_./:-]+)/.exec(rest);
        if (rawMatch?.[1]) {
          const { core, trailing } = trimTokenTrailingPunctuation(rawMatch[1]);
          if (core.length > 0) {
            const lowerCore = core.toLowerCase();
            const matchedBot = botById.get(lowerCore);
            if (matchedBot) {
              segments.push({
                type: 'bot_mention',
                bot_id: matchedBot.id,
                name: matchedBot.name,
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }

            const matchedFile =
              fileByLowerPath.get(lowerCore) ?? fileByLowerBase.get(lowerCore);
            if (matchedFile) {
              segments.push({
                type: 'file_mention',
                path: matchedFile,
                label: fileBaseName(matchedFile),
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }

            if (isLikelyFilePath(core)) {
              segments.push({
                type: 'file_mention',
                path: core,
                label: fileBaseName(core),
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }

            if (/^[a-zA-Z][a-zA-Z0-9_-]*$/.test(core)) {
              segments.push({
                type: 'bot_mention',
                bot_id: core,
                name: core,
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }
          }
        }
      }

      if (
        ch === '/' &&
        (prevChar === undefined || WHITESPACE_RE.test(prevChar))
      ) {
        const rest = line.slice(cursor + 1);
        const rawMatch = /^([a-zA-Z][a-zA-Z0-9_:-]*)/.exec(rest);
        if (rawMatch?.[1]) {
          const nextAfter = rest[rawMatch[1].length];
          if (nextAfter !== '/' && nextAfter !== '.') {
            const { core, trailing } = trimTokenTrailingPunctuation(
              rawMatch[1],
            );
            if (core.length > 0) {
              if (core.toLowerCase().startsWith('skill:')) {
                const skillName = core.slice('skill:'.length);
                if (skillName.length > 0) {
                  const matched = skillByName.get(skillName.toLowerCase());
                  segments.push({
                    type: 'skill_ref',
                    skill_id: matched?.id ?? skillName,
                    name: matched?.name ?? skillName,
                    source: matched?.source ?? 'project',
                  });
                  pushText(segments, trailing);
                  cursor += 1 + rawMatch[1].length;
                  continue;
                }
              }

              const fullCmd = `/${core}`;
              const known = knownCommands.get(fullCmd.toLowerCase());
              if (known) {
                if (known.source === 'skill_mirror' && known.skill) {
                  segments.push({
                    type: 'skill_ref',
                    skill_id: known.skill.id,
                    name: known.skill.name,
                    source: known.skill.source,
                  });
                } else {
                  segments.push({
                    type: 'slash_command',
                    command: known.command,
                    source:
                      known.source === 'provider' ? 'provider' : 'builtin',
                  });
                }
                pushText(segments, trailing);
                cursor += 1 + rawMatch[1].length;
                continue;
              }

              if (
                KNOWN_EXTRA_SLASH_COMMANDS.has(fullCmd.toLowerCase()) ||
                /^[a-z][a-z0-9_-]*$/.test(core)
              ) {
                segments.push({
                  type: 'slash_command',
                  command: fullCmd,
                  source: 'builtin',
                });
                pushText(segments, trailing);
                cursor += 1 + rawMatch[1].length;
                continue;
              }
            }
          }
        }
      }

      if (
        ch === '#' &&
        (prevChar === undefined ||
          TOKEN_LEFT_BOUNDARY_RE.test(prevChar) ||
          /[\u4e00-\u9fff]/.test(prevChar))
      ) {
        const rest = line.slice(cursor + 1);
        if (
          rest.length > 0 &&
          !WHITESPACE_RE.test(rest[0] ?? '') &&
          rest[0] !== '#'
        ) {
          let matchedKnownChat: ComposerChatRef | null = null;
          for (const chat of knownChats) {
            if (
              rest.startsWith(chat.title) &&
              isChatTitleTerminator(rest[chat.title.length])
            ) {
              matchedKnownChat = chat;
              break;
            }
          }
          if (matchedKnownChat) {
            segments.push({
              type: 'chat_mention',
              session_id: matchedKnownChat.sessionId,
              bot_id: matchedKnownChat.botId,
              title: matchedKnownChat.title,
            });
            cursor += 1 + matchedKnownChat.title.length;
            continue;
          }

          const rawMatch = /^([^\s#@/$`'"<>]+)/.exec(rest);
          if (rawMatch?.[1]) {
            const { core, trailing } = trimTokenTrailingPunctuation(
              rawMatch[1],
            );
            if (
              core.length > 0 &&
              !HEX_COLOR_RE.test(core) &&
              !PURE_DIGITS_RE.test(core)
            ) {
              segments.push({
                type: 'chat_mention',
                session_id: core,
                bot_id: '',
                title: core,
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }
          }
        }
      }

      pushText(segments, ch);
      cursor += 1;
    }
  });

  return segments;
}

export function normalizePastedSegmentSpacing(
  segments: readonly ComposerSegment[],
  ensureTrailingSpace = false,
): ComposerSegment[] {
  const out: ComposerSegment[] = [];
  for (let i = 0; i < segments.length; i += 1) {
    const curr = segments[i];
    if (!curr) continue;
    const prev = out[out.length - 1];

    if (prev && prev.type !== 'text') {
      if (curr.type !== 'text') {
        out.push({ type: 'text', text: ' ' });
      } else if (
        curr.text.length > 0 &&
        !/^\s/.test(curr.text) &&
        !/^[,.;:!?)}\]'"。，；！？、]/.test(curr.text)
      ) {
        out.push({ type: 'text', text: ' ' });
      }
    }

    if (curr.type === 'text') {
      pushText(out, curr.text);
    } else {
      out.push(curr);
    }
  }

  if (ensureTrailingSpace) {
    const tail = out[out.length - 1];
    if (tail && tail.type !== 'text') {
      out.push({ type: 'text', text: ' ' });
    }
  }

  return out;
}

export function segmentsToInlineTiptapNodes(
  segments: readonly ComposerSegment[],
): JSONContent[] {
  const nodes: JSONContent[] = [];
  for (const segment of segments) {
    if (segment.type === 'text') {
      if (segment.text.length > 0) {
        nodes.push({ type: 'text', text: segment.text });
      }
    } else {
      nodes.push({
        type: COMPOSER_TOKEN_NODE_NAME,
        attrs: segmentToTokenAttrs(segment),
      });
    }
  }
  return nodes;
}
