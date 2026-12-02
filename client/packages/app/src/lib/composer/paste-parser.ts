import type { JSONContent } from '@tiptap/core';

import { COMPOSER_TOKEN_NODE_NAME, segmentToTokenAttrs } from './serializer';
import { buildProviderSlashCommands, fileBaseName } from './suggest';
import type {
  ComposerChatRef,
  ComposerSegment,
  ComposerSkill,
  ComposerSlashCommand,
} from './types';

import {
  HARNESS_ORDER,
  type HarnessId,
  type WorkbenchBot,
  type WorkspaceFile,
} from '@/lib/api';

/** 粘贴纯文本自动解析为原子芯片时的上下文选项。 */
export interface ParseComposerPasteOptions {
  bots?: readonly WorkbenchBot[];
  files?: Record<string, WorkspaceFile>;
  skills?: readonly ComposerSkill[];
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
const ALL_CAPS_ENV_RE = /^[A-Z][A-Z0-9_]*$/;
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

  // 句尾单独句号（如 `@dev-lead.`）剥离为普通文本，保留文件扩展名（如 `@README.md`）。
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
): Map<string, ComposerSlashCommand> {
  const map = new Map<string, ComposerSlashCommand>();
  for (const cmd of buildProviderSlashCommands(engine, skills)) {
    map.set(cmd.command.toLowerCase(), cmd);
  }
  for (const harness of HARNESS_ORDER) {
    if (harness === engine) continue;
    for (const cmd of buildProviderSlashCommands(harness, skills)) {
      const key = cmd.command.toLowerCase();
      if (!map.has(key)) {
        map.set(key, cmd);
      }
    }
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
  // 长标题优先匹配，避免前缀截断含空格的会话名。
  list.sort((a, b) => b.title.length - a.title.length);
  return list;
}

function isChatTitleTerminator(ch: string | undefined): boolean {
  if (!ch) return true;
  return WHITESPACE_RE.test(ch) || /[,.;:!?)}\]'"。，；！？、]/.test(ch);
}

/**
 * 将粘贴进输入框的纯文本按词边界解析为保序 `ComposerSegment[]`：
 * 自动将 `@bot`、`@path/file.ts`、`/cmd`、`/skill:<name>`、`$skill`、`#chat` 转为原子块，
 * 同时严格避免误伤邮箱、URL、货币金额、环境变量、普通路径与 Markdown 标题/十六进制色值。
 */
export function parsePlainTextToSegments(
  rawText: string,
  options: ParseComposerPasteOptions = {},
): ComposerSegment[] {
  const normalized = rawText.replace(/\r\n?/g, '\n');
  if (!normalized) return [];

  const bots = options.bots ?? [];
  const files = options.files ?? {};
  const skills = options.skills ?? [];
  const engine = options.engine ?? 'claude';
  const chatsByBot =
    options.chatsByBot ?? new Map<string, readonly ComposerChatRef[]>();

  const botById = new Map<string, WorkbenchBot>();
  for (const bot of bots) {
    botById.set(bot.id.toLowerCase(), bot);
  }

  const filePaths = Object.keys(files);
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

  const knownCommands = collectKnownCommands(engine, skills);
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

      // 1. `@` 触发：优先已知 Bot -> 已知文件 -> 文件路径形态 -> 合理 Bot 句柄（严禁误伤邮箱）
      if (
        ch === '@' &&
        (prevChar === undefined ||
          (!EMAIL_LEFT_CHAR_RE.test(prevChar) &&
            (TOKEN_LEFT_BOUNDARY_RE.test(prevChar) ||
              /[\u4e00-\u9fff]/.test(prevChar))))
      ) {
        const rest = line.slice(cursor + 1);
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
                handle: matchedBot.id,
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
                handle: core,
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }
          }
        }
      }

      // 2. `/` 触发：仅行首或空白后，单个斜杠命令（排除 URL、路径如 `/usr/bin`、带点文件名）
      if (
        ch === '/' &&
        (prevChar === undefined || WHITESPACE_RE.test(prevChar))
      ) {
        const rest = line.slice(cursor + 1);
        const rawMatch = /^([a-zA-Z][a-zA-Z0-9_:-]*)/.exec(rest);
        if (rawMatch?.[1]) {
          const nextAfter = rest[rawMatch[1].length];
          // 若紧跟 `/` 或 `.`，属于路径或文件名而非斜杠命令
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

      // 3. `$` 触发：技能引用（严禁误伤货币金额 `$100` / `$12.5`、正文内 `cost$50` 与全大写环境变量 `$HOME`）
      if (
        ch === '$' &&
        (prevChar === undefined ||
          TOKEN_LEFT_BOUNDARY_RE.test(prevChar) ||
          /[\u4e00-\u9fff]/.test(prevChar))
      ) {
        const rest = line.slice(cursor + 1);
        const rawMatch = /^([a-zA-Z][a-zA-Z0-9_.-]*)/.exec(rest);
        if (rawMatch?.[1]) {
          const { core, trailing } = trimTokenTrailingPunctuation(rawMatch[1]);
          if (core.length > 0) {
            const matched = skillByName.get(core.toLowerCase());
            if (matched) {
              segments.push({
                type: 'skill_ref',
                skill_id: matched.id,
                name: matched.name,
                source: matched.source,
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }
            if (
              !ALL_CAPS_ENV_RE.test(core) &&
              /^[a-zA-Z][a-zA-Z0-9_-]*$/.test(core)
            ) {
              segments.push({
                type: 'skill_ref',
                skill_id: core,
                name: core,
                source: 'project',
              });
              pushText(segments, trailing);
              cursor += 1 + rawMatch[1].length;
              continue;
            }
          }
        }
      }

      // 4. `#` 触发：优先匹配已知会话标题（支持含空格标题），否则匹配合理引用（排除 `# Title`、`##`、十六进制色值与纯数字编号）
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

/**
 * 规整粘贴解析后的片段间距：在相邻原子块之间或原子块与非空白/非标点文本之间补单空格，
 * 并按需在末尾原子块后补一个空格，确保粘贴后紧接打字不与芯片粘连。
 */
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

/**
 * 将单行结构化片段转为行内 Tiptap JSON 节点数组（用于行内原地粘贴，不拆断当前段落）。
 */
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
