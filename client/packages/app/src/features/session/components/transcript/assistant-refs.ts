/**
 * Assistant Markdown 中的工作区文件/目录引用与 `@bot` 引用识别与 AST 转换插件：
 * - 严格白名单识别（已知扩展名、常见无扩展名工程文件、显式尾斜杠目录路径、Markdown 相对/`file://` 链接）；
 * - 绝不转换围栏代码块（`pre > code`）、普通命令/参数、配置属性（`project.name`）、版本串、邮箱、URL 与语言装饰器（`@dataclass`/`@override`）；
 * - 在 `defaultRehypePlugins` 消毒之后执行，保证流式输出零闪烁且不破坏任何 XSS 防线。
 */

import {
  parseFilePathWithLines,
  type WorkspaceFileRef,
} from './transcript-ref-actions';
import { fileBaseName } from './user-message-tokens';

/** Assistant Markdown 正文 `@<name>` 解析正则（小写或中文开头，排除 PascalCase 语言装饰器）。 */
const ASSISTANT_MENTION_NAME_RE =
  /^(?:[a-z][a-z0-9_-]{1,63}|[\u4e00-\u9fff][^\s()[\]{}「」『』（）【】，。；：！？、"'`<>@/\\]{0,63})$/;

const KNOWN_EXTENSIONLESS_FILES = new Set([
  'Makefile',
  'Dockerfile',
  'Containerfile',
  'Justfile',
  'Procfile',
  'Gemfile',
  'Rakefile',
  'Vagrantfile',
  'LICENSE',
  'CODEOWNERS',
  'Brewfile',
  '.gitignore',
  '.gitattributes',
  '.dockerignore',
  '.editorconfig',
  '.prettierrc',
  '.eslintrc',
  '.npmrc',
  '.nvmrc',
  '.env',
  '.env.example',
  '.env.local',
]);

const KNOWN_FILE_EXTENSIONS = new Set([
  'ts',
  'tsx',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'mts',
  'cts',
  'py',
  'pyi',
  'rs',
  'go',
  'java',
  'kt',
  'kts',
  'swift',
  'c',
  'cc',
  'cpp',
  'cxx',
  'h',
  'hh',
  'hpp',
  'cs',
  'rb',
  'php',
  'sh',
  'bash',
  'zsh',
  'fish',
  'sql',
  'json',
  'jsonc',
  'json5',
  'yaml',
  'yml',
  'toml',
  'ini',
  'cfg',
  'conf',
  'xml',
  'html',
  'htm',
  'css',
  'scss',
  'sass',
  'less',
  'md',
  'mdx',
  'txt',
  'rst',
  'csv',
  'svg',
  'png',
  'jpg',
  'jpeg',
  'webp',
  'gif',
  'lock',
  'env',
  'vue',
  'svelte',
  'astro',
  'proto',
  'graphql',
  'gql',
  'tf',
  'hcl',
  'mk',
  'gradle',
  'plist',
]);

/** 常见编程语言装饰器、JSDoc 标签、CSS @ 规则等非 Bot 名称黑名单。 */
const NON_BOT_AT_HANDLES = new Set([
  'dataclass',
  'dataclasses',
  'override',
  'property',
  'staticmethod',
  'classmethod',
  'abstractmethod',
  'pytest',
  'fixture',
  'mark',
  'mock',
  'patch',
  'param',
  'params',
  'returns',
  'return',
  'throws',
  'deprecated',
  'example',
  'see',
  'type',
  'typedef',
  'template',
  'ts-ignore',
  'ts-expect-error',
  'ts-nocheck',
  'ts-check',
  'tailwind',
  'apply',
  'layer',
  'media',
  'keyframes',
  'import',
  'font-face',
  'container',
  'supports',
  'scope',
  'charset',
  'property',
  'lru_cache',
  'cached_property',
  'contextmanager',
  'asynccontextmanager',
  'validator',
  'field_validator',
  'model_validator',
  'router',
  'app',
  'get',
  'post',
  'put',
  'delete',
  'click',
  'task',
  'celery',
  'types',
  'jsx',
  'eslint',
  'vite',
  'storybook',
  'testing-library',
  'tanstack',
  'radix-ui',
  'playwright',
  'streamdown',
  'tiptap',
  'tauri-apps',
  'tailwindcss',
  'ello',
]);

const VALID_PREFIX_BOUNDARY_RE = /[\s([{（「『【，。；：、:]/;
const TRAILING_PUNCT_RE = /[.,;:!?'")\]}，。；：！？）」』】]+$/;
const SAFE_PATH_CHARS_RE = /^[A-Za-z0-9._/@~:-]+(?:#L\d+(?:-L?\d+)?)?$/i;
const DIR_SEGMENT_RE = /^[A-Za-z0-9._-]+$/;
const PROSE_AT_SCAN_RE = /^@([^\s()[\]{}「」『』（）【】，。；：！？、"'`<>]+)/;
const PROSE_URL_SCHEME_RE =
  /^(?:https?:\/\/|mailto:|file:\/\/)[^\s()[\]{}「」『』（）【】，。；：！？"'`<>]+/i;
/** 裸多段路径（含 `/`，支持绝对/相对路径、可选 `:line` / ` :line` / `#Lline`）。 */
const PROSE_BARE_SLASH_PATH_RE =
  /^((?:\/|~\/|\.\.?\/)?[A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+)+(?:(?:\s?:\d+(?:-\d+)?)|#L\d+(?:-L?\d+)?)?)/i;
/** 带显式行号锚点的裸文件名（如 `skills.py :26`、`context_pack.py:269`、`app.tsx#L10-L20`）。 */
const PROSE_BARE_FILE_WITH_LINE_RE =
  /^([A-Za-z0-9._-]+\.[A-Za-z0-9]+(?:(?:\s?:\d+(?:-\d+)?)|#L\d+(?:-L?\d+)?))/i;
const STREAMDOWN_FILE_PREFIX = 'streamdown:ello-file/';

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

function hasKnownExtension(baseName: string): boolean {
  if (KNOWN_EXTENSIONLESS_FILES.has(baseName)) return true;
  const dotIdx = baseName.lastIndexOf('.');
  if (dotIdx <= 0 || dotIdx === baseName.length - 1) return false;
  const ext = baseName.slice(dotIdx + 1).toLowerCase();
  return KNOWN_FILE_EXTENSIONS.has(ext);
}

/**
 * 严格判定单个行内代码或 `@path` 文本是否为工作区文件/目录引用。
 * 拒绝命令、参数、配置键（`project.name`）、版本串、邮箱、URL、通配符与普通 `foo/bar` 文本。
 */
export function parseWorkspaceFileRef(raw: string): WorkspaceFileRef | null {
  const trimmed = raw.trim();
  if (
    !trimmed ||
    trimmed.length > 260 ||
    /\s/.test(trimmed) ||
    hasControlChars(trimmed)
  ) {
    return null;
  }
  if (
    trimmed.includes('://') ||
    trimmed.includes('*') ||
    trimmed.includes('?') ||
    trimmed.includes('(') ||
    trimmed.includes(')') ||
    trimmed.startsWith('--') ||
    trimmed.startsWith('>=') ||
    trimmed.startsWith('<=') ||
    trimmed.startsWith('==')
  ) {
    return null;
  }
  // 拒绝邮箱及中间包含 @ 的字符串
  const withoutLeadingAt = trimmed.startsWith('@') ? trimmed.slice(1) : trimmed;
  if (!withoutLeadingAt || withoutLeadingAt.includes('@')) return null;
  if (!SAFE_PATH_CHARS_RE.test(withoutLeadingAt)) return null;

  const parsed = parseFilePathWithLines(withoutLeadingAt);
  if (!parsed.path || parsed.path === '.' || parsed.path === '..') return null;

  const isAbsolutePath = parsed.path.startsWith('/');
  const segments = parsed.path.split('/').filter(Boolean);
  if (segments.length === 0) return null;
  if (segments.some((seg) => seg === '..')) return null;

  if (isAbsolutePath) {
    // 仅放行至少 2 层目录且具已知扩展名的本机绝对文件路径（如 `/Users/.../foo.py:12`、`/private/tmp/.../SKILL.md:1`）
    if (parsed.isDir || segments.length < 2) return null;
    const base = fileBaseName(parsed.path);
    if (!base || !hasKnownExtension(base)) return null;
    return parsed;
  }

  if (parsed.isDir) {
    // 显式以 `/` 结尾的目录路径（如 `python/packages/ello/`、`src/`）
    if (!segments.every((seg) => DIR_SEGMENT_RE.test(seg))) return null;
    if (segments.every((seg) => /^\d+$/.test(seg))) return null;
    return parsed;
  }

  const base = fileBaseName(parsed.path);
  if (!base || !hasKnownExtension(base)) return null;

  return parsed;
}

/** 解析 Markdown 链接目标（支持相对工作区路径及经 remark 编码的安全 `file://` 链接）。 */
export function parseMarkdownLinkToFileRef(
  href: string,
  label?: string,
): WorkspaceFileRef | null {
  const trimmed = href.trim();
  if (!trimmed || hasControlChars(trimmed)) return null;

  let candidate = trimmed;
  if (candidate.startsWith(STREAMDOWN_FILE_PREFIX)) {
    try {
      candidate = decodeURIComponent(
        candidate.slice(STREAMDOWN_FILE_PREFIX.length),
      );
    } catch {
      return null;
    }
  } else if (
    /^(?:https?|mailto|tel|javascript|vbscript|data):/i.test(candidate) ||
    candidate.startsWith('#')
  ) {
    return null;
  }

  const isFileProtocol = candidate.startsWith('file://');
  const parsed = parseFilePathWithLines(candidate);
  if (!parsed.path) return null;

  const cleanPath =
    isFileProtocol || parsed.path.startsWith('/')
      ? `/${parsed.path.replace(/^\/+/, '')}`
      : parsed.path.replace(/^(?:\.\.\/)+/, '');
  if (!cleanPath || cleanPath === '/' || cleanPath.includes('..')) return null;

  if (!parsed.isDir) {
    const base = fileBaseName(cleanPath);
    if (!base || !hasKnownExtension(base)) return null;
  }

  return {
    path: cleanPath,
    isDir: parsed.isDir,
    startLine: parsed.startLine,
    endLine: parsed.endLine,
    label: label?.trim() || undefined,
  };
}

/** 判定 prose 正文中的 `@<name>` 是否为合法 Bot 引用（排除邮箱、PascalCase 注解及常见装饰器）。 */
export function isAssistantBotHandle(name: string): boolean {
  if (!ASSISTANT_MENTION_NAME_RE.test(name)) return false;
  if (NON_BOT_AT_HANDLES.has(name)) return false;
  return true;
}

// ---------------------------------------------------------------------------
// 极简 Remark / Rehype AST 插件（无额外依赖，保持模块顶层引用稳定）
// ---------------------------------------------------------------------------

interface MdastNode {
  type: string;
  url?: string;
  children?: MdastNode[];
}

interface HastNode {
  type: string;
  value?: string;
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
}

function walkMdast(node: MdastNode): void {
  if (
    node.type === 'link' &&
    typeof node.url === 'string' &&
    !node.url.startsWith(STREAMDOWN_FILE_PREFIX) &&
    parseMarkdownLinkToFileRef(node.url) !== null
  ) {
    node.url = `${STREAMDOWN_FILE_PREFIX}${encodeURIComponent(node.url.trim())}`;
  }
  if (Array.isArray(node.children)) {
    for (const child of node.children) {
      walkMdast(child);
    }
  }
}

/** Remark 插件：将经过白名单校验的相对工作区文件链接与 `file://` 链接安全改写为 `streamdown:ello-file/`，避免被 `rehype-sanitize`/`rehype-harden` 剥离。 */
export function remarkWorkspaceFileLinks() {
  return (tree: MdastNode): void => {
    walkMdast(tree);
  };
}

function extractPlainText(node: HastNode): string {
  if (node.type === 'text') return node.value ?? '';
  if (!Array.isArray(node.children)) return '';
  return node.children.map(extractPlainText).join('');
}

function createFileRefElement(ref: WorkspaceFileRef): HastNode {
  return {
    type: 'element',
    tagName: 'ello-file-ref',
    properties: {
      'data-path': ref.path,
      'data-is-dir': ref.isDir ? 'true' : 'false',
      ...(ref.startLine !== undefined
        ? { 'data-start-line': String(ref.startLine) }
        : {}),
      ...(ref.endLine !== undefined
        ? { 'data-end-line': String(ref.endLine) }
        : {}),
      ...(ref.label ? { 'data-label': ref.label } : {}),
    },
    children: [],
  };
}

function createBotRefElement(handle: string): HastNode {
  return {
    type: 'element',
    tagName: 'ello-bot-ref',
    properties: {
      'data-handle': handle,
    },
    children: [],
  };
}

function matchKnownBotPrefix(
  rest: string,
  sortedBotNames?: readonly { name: string; lower: string }[],
): string | null {
  if (!sortedBotNames || sortedBotNames.length === 0) return null;
  const restLower = rest.toLowerCase();
  for (const item of sortedBotNames) {
    if (!restLower.startsWith(item.lower)) continue;
    const next = rest[item.name.length];
    const last = item.name[item.name.length - 1] ?? '';
    const validRight =
      next === undefined ||
      /[\s()[\]{}「」『』（）【】，。；：！？、.,;:!?"'`<>]/.test(next) ||
      /[\u4e00-\u9fff]/.test(last) ||
      !/[A-Za-z0-9_-]/.test(next);
    if (validRight) return item.name;
  }
  return null;
}

function splitTextForAtRefs(
  text: string,
  sortedBotNames?: readonly { name: string; lower: string }[],
): HastNode[] | null {
  if (!text.includes('@') && !text.includes('/') && !text.includes('.')) {
    return null;
  }
  const out: HastNode[] = [];
  let cursor = 0;
  let plainStart = 0;
  let changed = false;

  while (cursor < text.length) {
    const ch = text[cursor];
    const prev = cursor === 0 ? undefined : text[cursor - 1];
    const validBoundary =
      cursor === 0 ||
      (prev !== undefined && VALID_PREFIX_BOUNDARY_RE.test(prev));

    if (validBoundary) {
      const slice = text.slice(cursor);

      // 跳过完整 URL（如 https://example.com/a/b.ts），防止误切 URL 内部路径段
      const urlMatch = PROSE_URL_SCHEME_RE.exec(slice);
      if (urlMatch) {
        cursor += urlMatch[0].length;
        continue;
      }

      if (ch === '@') {
        const knownName = matchKnownBotPrefix(slice.slice(1), sortedBotNames);
        if (knownName) {
          if (cursor > plainStart) {
            out.push({ type: 'text', value: text.slice(plainStart, cursor) });
          }
          out.push(createBotRefElement(knownName));
          cursor += 1 + knownName.length;
          plainStart = cursor;
          changed = true;
          continue;
        }
        const match = PROSE_AT_SCAN_RE.exec(slice);
        const rawBody = match?.[1]?.replace(TRAILING_PUNCT_RE, '') ?? '';
        if (rawBody && !rawBody.includes('@')) {
          const fileRef = parseWorkspaceFileRef(`@${rawBody}`);
          if (fileRef) {
            if (cursor > plainStart) {
              out.push({ type: 'text', value: text.slice(plainStart, cursor) });
            }
            out.push(createFileRefElement(fileRef));
            cursor += 1 + rawBody.length;
            plainStart = cursor;
            changed = true;
            continue;
          }
          if (isAssistantBotHandle(rawBody)) {
            if (cursor > plainStart) {
              out.push({ type: 'text', value: text.slice(plainStart, cursor) });
            }
            out.push(createBotRefElement(rawBody));
            cursor += 1 + rawBody.length;
            plainStart = cursor;
            changed = true;
            continue;
          }
        }
      } else {
        // 识别未加反引号的高置信度裸文件路径（绝对/相对多段路径，或带显式 :line / #Lline 的文件名）
        const bareMatch =
          PROSE_BARE_SLASH_PATH_RE.exec(slice) ??
          PROSE_BARE_FILE_WITH_LINE_RE.exec(slice);
        const rawMatched = bareMatch?.[1]?.replace(TRAILING_PUNCT_RE, '') ?? '';
        if (rawMatched) {
          const afterIdx = cursor + rawMatched.length;
          const nextCh = text[afterIdx];
          // 确保右侧不是邮箱域或连续标识符字符，避免误伤 foo/bar@host 或 abc.pyfoo
          const validRight =
            nextCh === undefined ||
            (!/[A-Za-z0-9_@/]/.test(nextCh) && nextCh !== ':');
          if (validRight) {
            const normalized = rawMatched.replace(/\s+:/, ':');
            const fileRef = parseWorkspaceFileRef(normalized);
            if (fileRef && !fileRef.isDir) {
              if (cursor > plainStart) {
                out.push({
                  type: 'text',
                  value: text.slice(plainStart, cursor),
                });
              }
              out.push(createFileRefElement(fileRef));
              cursor += rawMatched.length;
              plainStart = cursor;
              changed = true;
              continue;
            }
          }
        }
      }
    }
    cursor += 1;
  }

  if (!changed) return null;
  if (plainStart < text.length) {
    out.push({ type: 'text', value: text.slice(plainStart) });
  }
  return out;
}

const ADJACENT_LINE_SUFFIX_RE =
  /^\s*(?::(\d+)(?:-(\d+))?|#L(\d+)(?:-L?(\d+))?)(?=$|[\s),.;:!?，。；：！？）」』】])/i;

/**
 * 吸收紧邻 `<ello-file-ref>` 之后的纯文本行号后缀（如 `([skills.py](...) :26)` 或 `` `skills.py` :26 ``），
 * 避免行号脱落到芯片外部。
 */
function absorbAdjacentLineSuffix(
  fileRef: WorkspaceFileRef,
  nextSibling: HastNode | undefined,
): { merged: WorkspaceFileRef; remainingText?: string; consumed: boolean } {
  if (
    fileRef.isDir ||
    fileRef.startLine !== undefined ||
    !nextSibling ||
    nextSibling.type !== 'text' ||
    typeof nextSibling.value !== 'string'
  ) {
    return { merged: fileRef, consumed: false };
  }
  const match = ADJACENT_LINE_SUFFIX_RE.exec(nextSibling.value);
  if (!match) {
    return { merged: fileRef, consumed: false };
  }
  const startRaw = match[1] ?? match[3];
  const endRaw = match[2] ?? match[4];
  const startLine = startRaw ? Number.parseInt(startRaw, 10) : undefined;
  const endLine = endRaw ? Number.parseInt(endRaw, 10) : startLine;
  if (!startLine || !Number.isFinite(startLine) || startLine <= 0) {
    return { merged: fileRef, consumed: false };
  }
  return {
    merged: {
      ...fileRef,
      startLine,
      endLine:
        endLine && Number.isFinite(endLine) && endLine >= startLine
          ? endLine
          : startLine,
    },
    remainingText: nextSibling.value.slice(match[0].length),
    consumed: true,
  };
}

function transformHastChildren(
  parent: HastNode,
  insidePre: boolean,
  insideLinkOrCode: boolean,
  sortedBotNames?: readonly { name: string; lower: string }[],
): void {
  if (!Array.isArray(parent.children)) return;
  const nextChildren: HastNode[] = [];

  for (let i = 0; i < parent.children.length; i += 1) {
    const child = parent.children[i];
    if (!child) continue;
    if (child.type === 'element') {
      const tag = child.tagName ?? '';
      if (tag === 'pre') {
        // 围栏代码块内部绝不转换
        nextChildren.push(child);
        continue;
      }

      if (tag === 'a' && !insidePre) {
        const href = child.properties?.href;
        if (typeof href === 'string') {
          const label = extractPlainText(child);
          const fileRef = parseMarkdownLinkToFileRef(href, label);
          if (fileRef) {
            const absorbed = absorbAdjacentLineSuffix(
              fileRef,
              parent.children[i + 1],
            );
            nextChildren.push(createFileRefElement(absorbed.merged));
            if (absorbed.consumed) {
              i += 1;
              if (absorbed.remainingText) {
                const replaced = !insideLinkOrCode
                  ? splitTextForAtRefs(absorbed.remainingText)
                  : null;
                if (replaced) {
                  nextChildren.push(...replaced);
                } else {
                  nextChildren.push({
                    type: 'text',
                    value: absorbed.remainingText,
                  });
                }
              }
            }
            continue;
          }
        }
        nextChildren.push(child);
        continue;
      }

      if (tag === 'code' && !insidePre && !insideLinkOrCode) {
        const hasBlockAttr =
          child.properties !== undefined && 'data-block' in child.properties;
        const singleText =
          !hasBlockAttr &&
          Array.isArray(child.children) &&
          child.children.length === 1 &&
          child.children[0]?.type === 'text'
            ? (child.children[0].value ?? '')
            : '';
        if (singleText) {
          const fileRef = parseWorkspaceFileRef(singleText);
          if (fileRef) {
            const absorbed = absorbAdjacentLineSuffix(
              fileRef,
              parent.children[i + 1],
            );
            nextChildren.push(createFileRefElement(absorbed.merged));
            if (absorbed.consumed) {
              i += 1;
              if (absorbed.remainingText) {
                const replaced = splitTextForAtRefs(
                  absorbed.remainingText,
                  sortedBotNames,
                );
                if (replaced) {
                  nextChildren.push(...replaced);
                } else {
                  nextChildren.push({
                    type: 'text',
                    value: absorbed.remainingText,
                  });
                }
              }
            }
            continue;
          }
          // UAT #12a：行内反引号 `@bot`（如 `@claude-uat`、`@agy-uat`）同样转为统一带头像无 `@` 前缀的 Bot 芯片
          const trimmedCode = singleText.trim();
          if (trimmedCode.startsWith('@') && !trimmedCode.includes('/')) {
            const handle = trimmedCode.slice(1);
            const knownInline = matchKnownBotPrefix(handle, sortedBotNames);
            if (knownInline && knownInline.length === handle.length) {
              nextChildren.push(createBotRefElement(knownInline));
              continue;
            }
            if (!/\s/.test(trimmedCode) && isAssistantBotHandle(handle)) {
              nextChildren.push(createBotRefElement(handle));
              continue;
            }
          }
        }
        nextChildren.push(child);
        continue;
      }

      if (tag !== 'ello-file-ref' && tag !== 'ello-bot-ref') {
        transformHastChildren(
          child,
          insidePre,
          insideLinkOrCode || tag === 'a' || tag === 'code',
          sortedBotNames,
        );
      }
      nextChildren.push(child);
      continue;
    }

    if (
      child.type === 'text' &&
      !insidePre &&
      !insideLinkOrCode &&
      typeof child.value === 'string'
    ) {
      const replaced = splitTextForAtRefs(child.value, sortedBotNames);
      if (replaced) {
        nextChildren.push(...replaced);
        continue;
      }
    }

    nextChildren.push(child);
  }

  parent.children = nextChildren;
}

/** 创建带活跃 Bot 名册最长前缀匹配能力的 Rehype 插件（支持含空格、大写与中文 Bot 唯一名称）。 */
export function createRehypeTranscriptRefs(
  knownBotNames: readonly string[] = [],
) {
  const sortedBotNames = knownBotNames
    .map((name) => name.trim())
    .filter((name) => name.length > 0)
    .map((name) => ({ name, lower: name.toLowerCase() }))
    .sort((a, b) => b.name.length - a.name.length);
  return function rehypeTranscriptRefsWithRoster() {
    return (tree: HastNode): void => {
      transformHastChildren(tree, false, false, sortedBotNames);
    };
  };
}

/** Rehype 插件：将已消毒 Markdown AST 中的文件/目录引用与 `@bot` 提及转为交互芯片元素。 */
export function rehypeTranscriptRefs() {
  return (tree: HastNode): void => {
    transformHastChildren(tree, false, false);
  };
}
