/**
 * 新建标签页启动器（`NewTabLauncher`）的纯数据投影、URL 识别与实时过滤辅助模块（Node 可直接单测）。
 *
 * 安全与体验不变量：
 * 1. 动态网址识别仅接受无凭据 `http:` / `https:` 地址、本地回环端口与有效域名，
 *    自动排除常见源码扩展名（如 `.tsx` / `.ts` / `.md` / `.json`），避免搜文件时误弹「打开网址」；
 * 2. 工作区变更列表统一去重合并 `conflicted` / `staged` / `unstaged` / `untracked`，
 *    并规范化为单字母 Git 标记（`M` / `A` / `D` / `R`）与紧凑目录尾段；
 * 3. Omnibox 过滤与扁平键盘索引顺序严格一致，支持 `↑ / ↓` 0ms 线性导航。
 */

import { parseBrowserAddress } from '../browser-types';

import type { GitStatusEntry, GitStatusResult } from '@/lib/api';

/** 工作区文件变更标记。 */
export type LauncherGitFlag = 'M' | 'A' | 'D' | 'R';

/** `NewTabLauncher` 中「最近会话」分区条目。 */
export interface LauncherRecentSession {
  id: string;
  title: string;
  status: 'idle' | 'running' | 'needs_you' | 'failed';
  ageLabel: string;
}

/** `NewTabLauncher` 中「工作区变更」分区条目。 */
export interface LauncherWorkspaceFile {
  path: string;
  fileName: string;
  dirTail: string;
  flag: LauncherGitFlag;
}

/** `NewTabLauncher` 中单个核心新建动作条目。 */
export interface LauncherCoreActionItem {
  id: 'open-url' | 'new-chat' | 'terminal' | 'browser' | 'code';
  kind: 'url' | 'chat' | 'terminal' | 'browser' | 'code';
  label: string;
  meta: string;
  monoMeta: boolean;
  shortcut: string;
  canSplit: boolean;
  url?: string;
}

/** 键盘统一导航的扁平候选条目。 */
export type LauncherFlatItem =
  | { section: 'action'; item: LauncherCoreActionItem }
  | { section: 'recent'; item: LauncherRecentSession }
  | { section: 'file'; item: LauncherWorkspaceFile };

/** 常见代码与文档文件后缀，用于避免输入文件名搜索时误识别为外部网址。 */
const CODE_FILE_EXTENSIONS = new Set([
  'ts',
  'tsx',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'go',
  'py',
  'rs',
  'rb',
  'java',
  'kt',
  'kts',
  'swift',
  'c',
  'cc',
  'cpp',
  'h',
  'hpp',
  'cs',
  'php',
  'md',
  'mdx',
  'txt',
  'json',
  'yaml',
  'yml',
  'toml',
  'xml',
  'html',
  'htm',
  'css',
  'scss',
  'less',
  'svg',
  'png',
  'jpg',
  'jpeg',
  'webp',
  'gif',
  'ico',
  'sh',
  'bash',
  'zsh',
  'sql',
  'proto',
  'lock',
  'map',
  'env',
  'log',
]);

const EXPLICIT_HTTP_OR_LOCAL_RE =
  /^(?:https?:\/\/|localhost(?:[:/]|$)|127\.0\.0\.1(?:[:/]|$)|:\d{2,5}(?:\/|$))/i;

const BARE_DOMAIN_RE =
  /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,24}(?::\d{1,5})?(?:[/?#].*)?$/i;

/**
 * 识别 Omnibox 输入是否代表可直接打开的网页地址（支持 `http(s)://`、`localhost:*`、`127.0.0.1:*`、`:port` 与有效域名）。
 * 严格拒绝包含凭据（`user:pass@`）、空白字符或常见源码后缀的输入，返回规范化 URL 或 `null`。
 */
export function resolveLauncherUrlInput(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed || /\s/.test(trimmed)) return null;

  const isExplicit = EXPLICIT_HTTP_OR_LOCAL_RE.test(trimmed);
  if (!isExplicit) {
    if (!BARE_DOMAIN_RE.test(trimmed)) return null;
    // 提取域名末尾标签，排除 `AppSidebar.tsx`、`package.json` 等常见文件名
    const hostPart = trimmed.split(/[/:?#]/, 1)[0] ?? '';
    const lastLabel = hostPart.split('.').at(-1)?.toLowerCase() ?? '';
    if (!lastLabel || CODE_FILE_EXTENSIONS.has(lastLabel)) {
      return null;
    }
  }

  // 在调用 `parseBrowserAddress` 剥离 userinfo 之前，直接拦截携带凭据（`user:pass@`）的地址。
  const rawCandidate = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed)
    ? trimmed
    : /^:\d{2,5}(?:\/|$)/.test(trimmed)
      ? `http://localhost${trimmed}`
      : /^(?:localhost|127\.0\.0\.1)(?:[:/]|$)/i.test(trimmed)
        ? `http://${trimmed}`
        : `https://${trimmed}`;
  try {
    const rawParsed = new URL(rawCandidate);
    if (rawParsed.username || rawParsed.password) {
      return null;
    }
  } catch {
    return null;
  }

  const normalized = parseBrowserAddress(trimmed);
  if (!normalized) return null;

  try {
    const parsed = new URL(normalized);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return null;
    }
    if (parsed.username || parsed.password) {
      return null;
    }
    return normalized;
  } catch {
    return null;
  }
}

/** 快捷判断 Omnibox 当前输入是否应首位插入「打开网址」动态动作行。 */
export function isLauncherUrlInput(raw: string): boolean {
  return resolveLauncherUrlInput(raw) !== null;
}

/**
 * 将工作树绝对路径压缩为紧凑展示短路径：
 * - 用户主目录下返回 `~/<leaf>`（如 `/Users/alice/Code/ello` → `~/ello`）；
 * - 临时工作区（`/private/tmp/...`、`/tmp/...`、`/var/folders/...`）仅保留最末仓库短名（如 `nebula-core`）；
 * - 其余路径保留末尾两段。
 */
export function formatShortWorktreePath(
  rawPath: string | null | undefined,
): string {
  if (!rawPath) return '';
  const normalized = rawPath.replace(/\\/g, '/').replace(/\/+$/, '');
  if (!normalized) return '';

  const homeMatch =
    /^(?:\/Users\/[^/]+|\/home\/[^/]+|[A-Za-z]:\/Users\/[^/]+)(\/.*)?$/i.exec(
      normalized,
    );
  if (homeMatch) {
    const tail = homeMatch[1] ?? '';
    if (!tail) return '~';
    const parts = tail.split('/').filter(Boolean);
    const leaf = parts.at(-1);
    return leaf ? `~/${leaf}` : '~';
  }

  const parts = normalized.split('/').filter(Boolean);
  if (
    /^\/(?:private\/tmp|tmp|var\/folders)\//i.test(normalized) ||
    parts.length <= 1
  ) {
    return parts.at(-1) ?? normalized;
  }
  if (parts.length <= 2) return normalized;
  return parts.slice(-2).join('/');
}

/** 将 Git 状态条目映射为单字母展示标记（`M` / `A` / `D` / `R`）。 */
function mapGitEntryFlag(entry: GitStatusEntry): LauncherGitFlag {
  const status = entry.status.toLowerCase();
  if (status === 'added' || status === 'untracked') return 'A';
  if (status === 'deleted') return 'D';
  if (status === 'renamed' || status === 'copied') return 'R';
  return 'M';
}

/** 拆分工作区相对路径为文件名与父目录尾段。 */
export function splitWorkspaceFilePath(relPath: string): {
  fileName: string;
  dirTail: string;
} {
  const normalized = relPath.replace(/\\/g, '/').replace(/^\/+/, '');
  const segments = normalized.split('/').filter(Boolean);
  const fileName = segments.at(-1) ?? normalized;
  const dirTail = segments.length > 1 ? (segments.at(-2) ?? '') : '';
  return { fileName, dirTail };
}

/**
 * 从 `GET /v1/worktrees/:wid/git/status` 投影去重后的工作区变更文件列表。
 */
export function extractLauncherGitChanges(
  gitStatus: GitStatusResult | null | undefined,
): LauncherWorkspaceFile[] {
  if (!gitStatus) return [];
  const seen = new Set<string>();
  const out: LauncherWorkspaceFile[] = [];

  const pushEntry = (path: string, flag: LauncherGitFlag) => {
    const clean = path.trim();
    if (!clean || seen.has(clean)) return;
    seen.add(clean);
    const { fileName, dirTail } = splitWorkspaceFilePath(clean);
    out.push({ path: clean, fileName, dirTail, flag });
  };

  for (const entry of gitStatus.conflicted) {
    pushEntry(entry.path, 'M');
  }
  for (const entry of gitStatus.unstaged) {
    pushEntry(entry.path, mapGitEntryFlag(entry));
  }
  for (const entry of gitStatus.staged) {
    pushEntry(entry.path, mapGitEntryFlag(entry));
  }
  for (const untrackedPath of gitStatus.untracked) {
    pushEntry(untrackedPath, 'A');
  }

  return out;
}

/**
 * 按 Omnibox 查询词实时过滤动作列表、最近会话与工作区变更，并产出一致的扁平键盘导航列表。
 */
export function filterLauncherEntries(params: {
  query: string;
  openUrlLabel: string;
  baseActions: readonly LauncherCoreActionItem[];
  recentSessions: readonly LauncherRecentSession[];
  changedFiles: readonly LauncherWorkspaceFile[];
  isCompact: boolean;
}): {
  actions: LauncherCoreActionItem[];
  recents: LauncherRecentSession[];
  files: LauncherWorkspaceFile[];
  flat: LauncherFlatItem[];
} {
  const {
    query,
    openUrlLabel,
    baseActions,
    recentSessions,
    changedFiles,
    isCompact,
  } = params;

  const trimmedQuery = query.trim();
  const q = trimmedQuery.toLowerCase();
  const matchesQuery = (haystack: string): boolean =>
    !q || haystack.toLowerCase().includes(q);

  const dynamicActions: LauncherCoreActionItem[] = [];
  const resolvedUrl = resolveLauncherUrlInput(trimmedQuery);
  if (resolvedUrl) {
    dynamicActions.push({
      id: 'open-url',
      kind: 'url',
      label: openUrlLabel,
      meta: resolvedUrl,
      monoMeta: true,
      shortcut: '↩',
      canSplit: !isCompact,
      url: resolvedUrl,
    });
  }

  const filteredBaseActions = baseActions.filter((action) =>
    matchesQuery(`${action.label} ${action.meta} ${action.kind}`),
  );
  const actions = [...dynamicActions, ...filteredBaseActions];

  // 启动器聚焦当前工作区工具与变更文件（全局跨会话搜索留给 ⌘K）：
  // - 工作区变更紧跟核心工具动作之后；
  // - 当前 Bot 最近会话仅保留紧凑续聊（全宽上限 2 条；窄分屏默认隐藏，输入搜索词时按需匹配）。
  const maxFiles = isCompact ? 3 : 4;
  const maxRecents = isCompact && !q ? 0 : 2;

  const files = changedFiles
    .filter((file) =>
      matchesQuery(`${file.fileName} ${file.dirTail} ${file.path}`),
    )
    .slice(0, maxFiles);

  const recents =
    maxRecents > 0
      ? recentSessions
          .filter((session) => matchesQuery(session.title))
          .slice(0, maxRecents)
      : [];

  const flat: LauncherFlatItem[] = [
    ...actions.map((item): LauncherFlatItem => ({ section: 'action', item })),
    ...files.map((item): LauncherFlatItem => ({ section: 'file', item })),
    ...recents.map((item): LauncherFlatItem => ({ section: 'recent', item })),
  ];

  return { actions, recents, files, flat };
}
