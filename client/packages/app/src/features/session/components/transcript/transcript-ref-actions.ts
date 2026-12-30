import type { QueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';

import { decodeFileUrlToPath } from './file-url';

import type {
  Bot,
  Project,
  RecordLine,
  RecordsPage,
  Session,
  TreeNode,
  TreeResponse,
  Worktree,
} from '@/lib/api';
import { buildLocalFileUrl } from '@/lib/desktop';
import { openLink } from '@/lib/links';
import { navigate, navigateBot } from '@/lib/navigation';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
} from '@/store/workbench';

export interface WorkspaceFileRef {
  path: string;
  isDir: boolean;
  startLine?: number;
  endLine?: number;
  label?: string;
}

export interface WorkspaceRefContext {
  filePaths?: readonly string[];
  projects?: readonly Pick<Project, 'id' | 'name'>[];
  worktrees?: readonly Pick<Worktree, 'id' | 'path'>[];
  bots?: readonly Pick<Bot, 'id' | 'name'>[];
  sessions?: readonly Pick<Session, 'id'>[];
  /** 当前会话绑定的 Worktree ID（供右分屏文件/浏览器标签精确继承目录上下文）。 */
  activeWorktreeId?: string | null;
  /** 当前激活的会话 ID（供右分屏标签溯源上下文会话）。 */
  activeSessionId?: string | null;
  /** 当前绑定 Worktree 的绝对路径（用于构建本地 `file://` URL 与授权安全围栏）。 */
  activeWorktreePath?: string | null;
  /** 优先级 1a：本轮工具实际写入/编辑/新建的文件路径集合。 */
  recentTurnTouchedPaths?: readonly string[];
  /** 优先级 1b：本轮工具读取过的文件路径集合。 */
  recentTurnReadPaths?: readonly string[];
  /** 优先级 1c：本会话历史轮次工具读写过的文件路径集合。 */
  sessionTouchedPaths?: readonly string[];
  /** 当前 Worktree 目录树缓存是否尚未刷新完成（为 true 时裸文件名原样保留，严禁被子目录旧缓存劫持）。 */
  treeStale?: boolean;
}

/** 递归扁平化工作区树节点中的文件路径列表。 */
export function collectTreeFilePaths(nodes: readonly TreeNode[]): string[] {
  const out: string[] = [];
  const walk = (list: readonly TreeNode[]) => {
    for (const node of list) {
      if (node.kind === 'file') {
        out.push(node.path);
      } else if (node.children.length) {
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

const LINE_HASH_RE = /#L(\d+)(?:-L?(\d+))?$/i;
const LINE_COLON_RE = /:(\d+)(?:-(\d+))?$/;
const WIN_DRIVE_ABS_RE = /^[a-zA-Z]:\//;
const WIN_UNC_ABS_RE = /^\/\/[^/]+\/[^/]+/;

/** 规范化路径文本（剥离 `file://`、开头的 `./` 及多余尾斜杠）并提取可选行号范围。 */
export function parseFilePathWithLines(rawPath: string): WorkspaceFileRef {
  let text = rawPath.trim();
  if (text.startsWith('@')) {
    text = text.slice(1);
  }

  let startLine: number | undefined;
  let endLine: number | undefined;

  const hashMatch = LINE_HASH_RE.exec(text);
  if (hashMatch?.[1]) {
    startLine = Number.parseInt(hashMatch[1], 10);
    endLine = hashMatch[2] ? Number.parseInt(hashMatch[2], 10) : startLine;
    text = text.slice(0, hashMatch.index);
  } else {
    const colonMatch = LINE_COLON_RE.exec(text);
    if (colonMatch?.[1]) {
      startLine = Number.parseInt(colonMatch[1], 10);
      endLine = colonMatch[2] ? Number.parseInt(colonMatch[2], 10) : startLine;
      text = text.slice(0, colonMatch.index);
    }
  }

  if (/^file:\/\//i.test(text)) {
    text = decodeFileUrlToPath(text);
  }

  text = text.replaceAll('\\', '/');
  const isDir = text.endsWith('/');
  text = text.replace(/^\.\//, '').replace(/\/+$/, '');

  return {
    path: text,
    isDir,
    startLine,
    endLine,
  };
}

const HOST_SYSTEM_ROOT_RE =
  /^\/(?:Users|home|tmp|var|private|opt|Volumes|etc|System|Applications|mnt|srv|root)\//;

function normalizeWorkspaceCandidatePath(
  rawPath: string,
  worktrees?: readonly Pick<Worktree, 'id' | 'path'>[],
): string {
  let normalized = rawPath
    .trim()
    .replaceAll('\\', '/')
    .replace(/^\.\//, '')
    .replace(/\/+$/, '');

  // 若绝对路径（POSIX、Windows 盘符或 UNC 共享路径）落于已加载的某个 Worktree 根目录下，先剥离根前缀还原为工作区相对路径
  if (
    (normalized.startsWith('/') ||
      WIN_DRIVE_ABS_RE.test(normalized) ||
      WIN_UNC_ABS_RE.test(normalized)) &&
    worktrees?.length
  ) {
    for (const wt of worktrees) {
      const wtRoot = wt.path.replaceAll('\\', '/').replace(/\/+$/, '');
      if (!wtRoot) continue;
      const isWinRoot =
        WIN_DRIVE_ABS_RE.test(wtRoot) || WIN_UNC_ABS_RE.test(wtRoot);
      const matchesRoot = isWinRoot
        ? normalized.toLowerCase().startsWith(`${wtRoot.toLowerCase()}/`)
        : normalized.startsWith(`${wtRoot}/`);
      if (matchesRoot) {
        normalized = normalized.slice(wtRoot.length + 1);
        break;
      }
    }
  }

  // 非宿主机系统根前缀的前导 `/`（如 AI 写作 `/index.html`）还原为工作区根相对路径；
  // 跳过 UNC 绝对路径（`//server/share/...`），避免破坏共享路径前缀。
  if (
    normalized.startsWith('/') &&
    !normalized.startsWith('//') &&
    !HOST_SYSTEM_ROOT_RE.test(normalized)
  ) {
    normalized = normalized.replace(/^\/+/, '');
  }

  return normalized;
}

function pathDepth(p: string): number {
  return p.split('/').filter(Boolean).length;
}

function pickShallowestSuffixMatch(
  normalized: string,
  candidates: readonly string[],
): string | null {
  const matches = candidates.filter(
    (candidate) =>
      candidate === normalized || candidate.endsWith(`/${normalized}`),
  );
  if (matches.length === 0) return null;
  matches.sort((a, b) => {
    const depthDiff = pathDepth(a) - pathDepth(b);
    if (depthDiff !== 0) return depthDiff;
    return a.length - b.length;
  });
  return matches[0] ?? null;
}

function matchInPathList(
  normalized: string,
  candidates: readonly string[],
  projects?: readonly Pick<Project, 'id' | 'name'>[],
): string | null {
  if (candidates.length === 0) return null;
  const set = new Set(candidates);
  if (set.has(normalized)) return normalized;

  const slashIdx = normalized.indexOf('/');
  if (slashIdx > 0 && projects?.length) {
    const head = normalized.slice(0, slashIdx);
    const tail = normalized.slice(slashIdx + 1);
    if (
      projects.some(
        (project) => project.id === head || project.name === head,
      ) &&
      set.has(tail)
    ) {
      return tail;
    }
  }

  for (const candidate of candidates) {
    if (normalized.endsWith(`/${candidate}`)) {
      return candidate;
    }
  }

  return pickShallowestSuffixMatch(normalized, candidates);
}

/**
 * 严格按当前会话绑定的 `worktreeId` 读取目录树缓存（严禁跨 Worktree 混读），
 * 并报告缓存是否处于失效/拉取中态，避免旧缓存子目录文件劫持新建根文件。
 */
export function readScopedWorktreeTreePaths(
  queryClient: QueryClient,
  worktreeId: string | null | undefined,
): { filePaths: string[]; isStale: boolean } {
  if (!worktreeId) {
    return { filePaths: [], isStale: true };
  }
  const entries = queryClient.getQueriesData<TreeResponse>({
    queryKey: ['worktree', worktreeId, 'tree'],
  });
  const queries = queryClient
    .getQueryCache()
    .findAll({ queryKey: ['worktree', worktreeId, 'tree'] });

  const paths = new Set<string>();
  for (const [, data] of entries) {
    if (data && Array.isArray(data.entries)) {
      for (const filePath of collectTreeFilePaths(data.entries)) {
        paths.add(filePath);
      }
    }
  }

  const isStale =
    queries.length === 0 ||
    queries.some(
      (q) =>
        q.state.isInvalidated ||
        q.state.fetchStatus === 'fetching' ||
        q.state.status === 'pending',
    );

  return { filePaths: Array.from(paths), isStale };
}

const WRITE_TOOL_RE =
  /^(?:write|write_file|write_to_file|create_file|edit|edit_file|replace_file_content|multi_replace_file_content|apply_patch|patch|notebook_edit)$/i;
const READ_TOOL_RE = /^(?:read|read_file|view_file|cat|open_file)$/i;

function extractPathFromToolArgs(rawArgs: unknown): string[] {
  let obj: Record<string, unknown> | null = null;
  if (typeof rawArgs === 'string') {
    try {
      const parsed: unknown = JSON.parse(rawArgs);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        obj = parsed as Record<string, unknown>;
      }
    } catch {
      return [];
    }
  } else if (
    rawArgs &&
    typeof rawArgs === 'object' &&
    !Array.isArray(rawArgs)
  ) {
    obj = rawArgs as Record<string, unknown>;
  }
  if (!obj) return [];
  const keys = [
    'path',
    'file_path',
    'filePath',
    'TargetFile',
    'AbsolutePath',
    'file',
    'filename',
  ];
  const found: string[] = [];
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === 'string' && val.trim()) {
      found.push(val.trim());
    }
  }
  return found;
}

/**
 * 从会话记录缓存中提取三级优先路径集合：
 * - `recentTurnTouchedPaths`：最近一轮工具写入/编辑及 `run.ended.changed_files` 路径；
 * - `recentTurnReadPaths`：最近一轮工具读取路径；
 * - `sessionTouchedPaths`：本会话历史轮次全部工具读写路径。
 */
export function extractSessionTouchedPaths(
  page: RecordsPage | undefined,
  worktrees?: readonly Pick<Worktree, 'id' | 'path'>[],
): {
  recentTurnTouchedPaths: string[];
  recentTurnReadPaths: string[];
  sessionTouchedPaths: string[];
} {
  const records: readonly RecordLine[] = page?.records ?? [];
  if (records.length === 0) {
    return {
      recentTurnTouchedPaths: [],
      recentTurnReadPaths: [],
      sessionTouchedPaths: [],
    };
  }

  let lastTurnBoundary = 0;
  for (let i = records.length - 1; i >= 0; i -= 1) {
    const rec = records[i];
    if (!rec) continue;
    if (rec.kind === 'run.started') {
      lastTurnBoundary = i;
      break;
    }
    if (rec.kind === 'item') {
      const item = rec.data.item as unknown as Record<string, unknown>;
      if (item.type === 'message' && item.role === 'user') {
        lastTurnBoundary = i;
        break;
      }
    }
  }

  const recentWriteSet = new Set<string>();
  const recentReadSet = new Set<string>();
  const historySet = new Set<string>();

  for (let i = 0; i < records.length; i += 1) {
    const rec = records[i];
    if (!rec) continue;
    const isRecent = i >= lastTurnBoundary;

    if (rec.kind === 'run.ended') {
      const data = rec.data as Record<string, unknown>;
      if (Array.isArray(data.changed_files)) {
        for (const entry of data.changed_files) {
          const rawPath =
            entry && typeof entry === 'object' && 'path' in entry
              ? (entry as { path?: unknown }).path
              : undefined;
          if (typeof rawPath === 'string' && rawPath.trim()) {
            const norm = normalizeWorkspaceCandidatePath(rawPath, worktrees);
            if (norm) {
              if (isRecent) recentWriteSet.add(norm);
              else historySet.add(norm);
            }
          }
        }
      }
      continue;
    }

    if (rec.kind === 'item') {
      const item = rec.data.item as unknown as Record<string, unknown>;
      if (item.type !== 'function_call') continue;
      const toolName = typeof item.name === 'string' ? item.name : '';
      const rawPaths = extractPathFromToolArgs(item.arguments);
      for (const rawPath of rawPaths) {
        const norm = normalizeWorkspaceCandidatePath(rawPath, worktrees);
        if (!norm) continue;
        if (WRITE_TOOL_RE.test(toolName)) {
          if (isRecent) recentWriteSet.add(norm);
          else historySet.add(norm);
        } else if (READ_TOOL_RE.test(toolName)) {
          if (isRecent) recentReadSet.add(norm);
          else historySet.add(norm);
        }
      }
    }
  }

  return {
    recentTurnTouchedPaths: Array.from(recentWriteSet),
    recentTurnReadPaths: Array.from(recentReadSet),
    sessionTouchedPaths: Array.from(historySet),
  };
}

/**
 * 将引用路径解析到当前工作区已索引的文件路径，严格遵守三级优先级（UAT #5）：
 * 1. 本轮/本会话工具实际读写路径（本轮写/改 > 本轮读 > 历史轮读写）；
 * 2. 当前 Worktree 根精确相对路径（depth-0 match）；无 `/` 裸文件名（如 `index.html`）在目录树未刷新完成时原样保留，严禁被 `demo/index.html` 劫持；
 * 3. 当前 Worktree 最浅层级后缀匹配（仅在目录树已刷新且根路径确认不存在时生效）。
 */
export function resolveWorkspaceFilePath(
  path: string,
  isDir: boolean,
  ctx: WorkspaceRefContext | null | undefined,
): { file: string; isDir: boolean } {
  const normalized = normalizeWorkspaceCandidatePath(path, ctx?.worktrees);
  if (!normalized) {
    return { file: normalized, isDir };
  }

  // 优先级 1：本轮与本会话工具实际读写路径
  const tier1Lists = [
    ctx?.recentTurnTouchedPaths,
    ctx?.recentTurnReadPaths,
    ctx?.sessionTouchedPaths,
  ];
  for (const list of tier1Lists) {
    if (!list?.length) continue;
    const normalizedList = list
      .map((item) => normalizeWorkspaceCandidatePath(item, ctx?.worktrees))
      .filter(Boolean);
    const hit = matchInPathList(normalized, normalizedList, ctx?.projects);
    if (hit) {
      return { file: hit, isDir: false };
    }
  }

  const allFiles = ctx?.filePaths ?? [];
  if (allFiles.length === 0) {
    return { file: normalized, isDir };
  }

  const fileSet = new Set(allFiles);

  // 优先级 2a：当前 Worktree 根精确相对路径（depth-0 / exact match）
  if (fileSet.has(normalized)) {
    return { file: normalized, isDir: false };
  }

  // 优先级 2b：去掉项目名前缀后精确命中
  const slashIdx = normalized.indexOf('/');
  if (slashIdx > 0 && ctx?.projects?.length) {
    const head = normalized.slice(0, slashIdx);
    const tail = normalized.slice(slashIdx + 1);
    const matchesProject = ctx.projects.some(
      (project) => project.id === head || project.name === head,
    );
    if (matchesProject && fileSet.has(tail)) {
      return { file: tail, isDir: false };
    }
  }

  // 优先级 2c：绝对路径或深层路径末尾匹配
  for (const candidate of allFiles) {
    if (normalized.endsWith(`/${candidate}`)) {
      return { file: candidate, isDir: false };
    }
  }

  // 优先级 2d（防劫持护栏）：无 `/` 的裸文件名在目录树尚未刷新完时直接原样保留，绝不被子目录旧缓存劫持
  const isBareFilename = !normalized.includes('/');
  if (isBareFilename && ctx?.treeStale) {
    return { file: normalized, isDir };
  }

  // 优先级 3：限当前 Worktree 的最浅层级后缀匹配（深度升序、路径长度升序）
  const shallowMatch = pickShallowestSuffixMatch(normalized, allFiles);
  if (shallowMatch) {
    return { file: shallowMatch, isDir: false };
  }

  // 4. 目录前缀匹配
  const dirCandidates = [normalized];
  if (slashIdx > 0) {
    dirCandidates.push(normalized.slice(slashIdx + 1));
  }
  for (const prefix of dirCandidates) {
    const cleanPrefix = prefix.replace(/^\/+/, '');
    if (!cleanPrefix) continue;
    const firstInDir = allFiles.find(
      (candidate) =>
        candidate.startsWith(`${cleanPrefix}/`) ||
        candidate.includes(`/${cleanPrefix}/`),
    );
    if (firstInDir) {
      return { file: firstInDir, isDir: true };
    }
  }

  return { file: normalized, isDir };
}

const MARKDOWN_EXT_RE = /\.(md|mdx)$/i;
const HTML_EXT_RE = /\.(html|htm)$/i;
const IMAGE_EXT_RE = /\.(png|jpe?g|webp|gif|svg)$/i;
const LOCALHOST_URL_RE =
  /^https?:\/\/(localhost|127\.0\.0\.1|\[::1\])(?::\d+)?/i;

export function isImageFilePath(filePath: string): boolean {
  return IMAGE_EXT_RE.test(filePath.trim());
}

export interface OpenInternalResourceOptions {
  /** 显式指定目标 Bot ID；省略时取当前激活或最近激活的 Bot Space。 */
  botId?: string | null;
  /** 显式指定目标 Worktree ID；省略时从 `ctx` 推断。 */
  worktreeId?: string | null;
  /** 显式指定来源会话 ID；省略时从 `ctx` 推断。 */
  sessionId?: string | null;
  /** 按住 ⌘/Ctrl 点击时在外部打开。 */
  openExternal?: boolean;
  /** 优先在代码面板以 Diff 视图打开（包含 `.html` 文件，供 `ChangedFilesCard` 主行为使用）。 */
  preferDiff?: boolean;
  /** 显式在内置网页预览面板打开 `.html` 文件（供 `ChangedFilesCard` 的 `[预览 ↗]` 次级按钮使用）。 */
  openHtmlPreview?: boolean;
  /** 图片文件点击时的原地 Lightbox 回调；未提供时降级为右分屏打开。 */
  onOpenImageLightbox?: (filePath: string) => void;
}

function normalizeWorktreeRoot(root: string): string {
  return root.trim().replaceAll('\\', '/').replace(/\/+$/, '');
}

/** 若原始路径落于某个已知 Worktree 根目录下，返回命中的 Worktree 项（供精确继承 `worktreeId` 与根路径）。 */
function findMatchingWorktree(
  rawPath: string,
  worktrees?: readonly Pick<Worktree, 'id' | 'path'>[],
): Pick<Worktree, 'id' | 'path'> | null {
  if (!worktrees?.length) return null;
  const normalized = normalizeWorktreeRoot(rawPath);
  if (
    !normalized.startsWith('/') &&
    !WIN_DRIVE_ABS_RE.test(normalized) &&
    !WIN_UNC_ABS_RE.test(normalized)
  ) {
    return null;
  }
  for (const wt of worktrees) {
    const wtRoot = normalizeWorktreeRoot(wt.path);
    if (!wtRoot) continue;
    const isWinRoot =
      WIN_DRIVE_ABS_RE.test(wtRoot) || WIN_UNC_ABS_RE.test(wtRoot);
    const matches = isWinRoot
      ? normalized.toLowerCase().startsWith(`${wtRoot.toLowerCase()}/`) ||
        normalized.toLowerCase() === wtRoot.toLowerCase()
      : normalized.startsWith(`${wtRoot}/`) || normalized === wtRoot;
    if (matches) return wt;
  }
  return null;
}

function resolveResourceWorktreeContext(
  rawPath: string,
  ctx: WorkspaceRefContext | null | undefined,
  options: OpenInternalResourceOptions,
): { worktreeId?: string; worktreePath: string | null; sessionId?: string } {
  const matchedByPrefix = findMatchingWorktree(rawPath, ctx?.worktrees);
  // 严格区分 activeWorktreeId === null（明确未绑定工作区）与 undefined（未传参旧入口）：
  // 当调用方已明确声明未绑定且路径未命中绝对路径前缀时，禁止回退到 singleWorktree 或 worktrees[0].path，
  // 避免宿主机仅存在 1 个无关工作区时静默跨项目打开并跳过「未绑定工作区」提示。
  const explicitlyUnbound =
    options.worktreeId === null ||
    (options.worktreeId === undefined && ctx?.activeWorktreeId === null);

  const normalizedActivePath = ctx?.activeWorktreePath
    ? normalizeWorktreeRoot(ctx.activeWorktreePath)
    : '';
  const matchedByActivePath =
    !explicitlyUnbound && normalizedActivePath
      ? (ctx?.worktrees?.find(
          (wt) => normalizeWorktreeRoot(wt.path) === normalizedActivePath,
        ) ?? null)
      : null;
  const singleWorktree =
    !explicitlyUnbound && ctx?.worktrees?.length === 1
      ? (ctx.worktrees[0] ?? null)
      : null;

  const worktreeId =
    options.worktreeId?.trim() ||
    matchedByPrefix?.id ||
    ctx?.activeWorktreeId?.trim() ||
    matchedByActivePath?.id ||
    singleWorktree?.id ||
    undefined;

  const matchedById = worktreeId
    ? (ctx?.worktrees?.find((wt) => wt.id === worktreeId) ?? null)
    : null;
  const worktreePath =
    matchedByPrefix?.path.trim() ||
    matchedById?.path.trim() ||
    (explicitlyUnbound
      ? null
      : ctx?.activeWorktreePath?.trim() ||
        ctx?.worktrees?.[0]?.path.trim() ||
        null);

  const sessionId =
    options.sessionId?.trim() ||
    ctx?.activeSessionId?.trim() ||
    (ctx?.sessions?.length === 1 ? ctx.sessions[0]?.id : undefined) ||
    undefined;

  return { worktreeId, worktreePath, sessionId };
}

/**
 * 全域内部链接统一路由器（Chat / Terminal / Approvals / Deliverable Pills）：
 * - `⌘+Click`：交给系统外部打开；
 * - `localhost` URL：直开右分屏内置浏览器（同源复用）；
 * - `preferDiff: true`（如 `ChangedFilesCard` 主点击）：任意文件（含 `.html`）一律打开 `CodeBrowserPanel` 的代码 Diff 视图；
 * - `.html` / `.htm`（未指定 `preferDiff` 且无行号，或显式 `openHtmlPreview: true`）：由内置浏览器（`kind: 'browser'`，Electron `WebContentsView` `file://`）直开，原生复用网页批注；
 * - `.md` / `.mdx`：带 `:line` 时直开右分屏 `source` + `setCodeFlash`，否则直开右分屏 `preview` 富预览；
 * - 图片：优先唤起原地 Lightbox（支持一键右分屏打开）；
 * - 其他源码/目录：直开右分屏 `file` 标签（若无活跃 Bot Space 则安全回退旧右栏）。
 */
export function openInternalResource(
  ref: WorkspaceFileRef,
  ctx: WorkspaceRefContext | null | undefined,
  options: OpenInternalResourceOptions = {},
): void {
  const raw = ref.path.trim();
  if (!raw) return;

  if (options.openExternal) {
    void openLink(raw);
    return;
  }

  const wbState = getWorkbenchState();
  const wbActions = getWorkbenchActions();
  const targetBotId =
    options.botId ??
    extractBotIdFromSpaceKey(wbState.activeSpaceKey) ??
    extractBotIdFromSpaceKey(wbState.lastBotSpaceKey);
  const {
    worktreeId: resolvedWorktreeId,
    worktreePath: resolvedWorktreePath,
    sessionId: resolvedSessionId,
  } = resolveResourceWorktreeContext(raw, ctx, options);

  if (LOCALHOST_URL_RE.test(raw)) {
    if (targetBotId) {
      wbActions.openToolTab(
        targetBotId,
        {
          kind: 'browser',
          title: raw,
          url: raw,
          sessionId: resolvedSessionId,
          worktreeId: resolvedWorktreeId,
          reuseOrigin: true,
        },
        'secondary',
      );
      return;
    }
    void openLink(raw);
    return;
  }

  const resolved = resolveWorkspaceFilePath(ref.path, ref.isDir, ctx);
  if (!resolved.file) return;

  if (
    !resolved.isDir &&
    isImageFilePath(resolved.file) &&
    options.onOpenImageLightbox
  ) {
    options.onOpenImageLightbox(resolved.file);
    return;
  }

  const hasLine = typeof ref.startLine === 'number' && ref.startLine > 0;
  const endLine =
    hasLine &&
    typeof ref.endLine === 'number' &&
    ref.endLine >= (ref.startLine ?? 0)
      ? ref.endLine
      : ref.startLine;

  if (targetBotId) {
    const fileTitle = resolved.file.split('/').pop() || resolved.file;
    const shouldOpenInBrowser =
      !resolved.isDir &&
      HTML_EXT_RE.test(resolved.file) &&
      (options.openHtmlPreview === true || (!options.preferDiff && !hasLine));
    if (shouldOpenInBrowser) {
      const worktreeRoot = resolvedWorktreePath;
      const localFileUrl = buildLocalFileUrl(worktreeRoot, resolved.file);
      wbActions.openToolTab(
        targetBotId,
        {
          kind: 'browser',
          title: fileTitle,
          filePath: resolved.file,
          url: localFileUrl ?? '',
          sessionId: resolvedSessionId,
          worktreeId: resolvedWorktreeId,
          allowedLocalRoot: worktreeRoot ?? undefined,
        },
        'secondary',
      );
      return;
    }

    const viewMode = options.preferDiff
      ? 'diff'
      : !resolved.isDir && MARKDOWN_EXT_RE.test(resolved.file)
        ? hasLine
          ? 'source'
          : 'preview'
        : 'source';

    wbActions.openToolTab(
      targetBotId,
      {
        kind: 'file',
        title: fileTitle,
        filePath: resolved.file,
        sessionId: resolvedSessionId,
        worktreeId: resolvedWorktreeId,
        viewMode,
        revealLine: hasLine ? ref.startLine : undefined,
      },
      'secondary',
    );

    if (resolved.isDir) {
      wbActions.setCodeTreeOpen(true);
    }

    if (hasLine && typeof ref.startLine === 'number') {
      wbActions.setCodeFlash({
        file: resolved.file,
        start: ref.startLine,
        end: endLine ?? ref.startLine,
      });
    }
    return;
  }

  // 无活跃 Bot Space 时的兼容回退
  wbActions.openPanelTab({
    id: `file:${resolved.file}`,
    kind: 'code',
    file: resolved.file,
  });

  if (resolved.isDir) {
    wbActions.setCodeTreeOpen(true);
  }

  if (hasLine && typeof ref.startLine === 'number') {
    wbActions.setCodeFlash({
      file: resolved.file,
      start: ref.startLine,
      end: endLine ?? ref.startLine,
    });
  }
}

/**
 * 点击对话流中的文件/目录引用芯片：
 * 统一委托给 `openInternalResource` 直驱工作台右分屏（无活跃空间时兼容回退）。
 */
export function openWorkspaceFileRef(
  ref: WorkspaceFileRef,
  ctx: WorkspaceRefContext | null | undefined,
  options?: OpenInternalResourceOptions,
): void {
  openInternalResource(ref, ctx, options);
}

/**
 * 点击对话流中的 `@bot` 引用芯片：
 * 按不可变 ULID `bot.id` 或唯一名称 `bot.name`（大小写无关）匹配并跳转到该 Bot 的 Home Chat。
 */
export function openBotRef(
  botIdOrName: string,
  ctx: WorkspaceRefContext | null | undefined,
  notFoundMessage: string,
): void {
  const cleanId = botIdOrName.replace(/^@+/, '').trim();
  if (!cleanId) return;
  const cleanKey = cleanId.toLowerCase();

  const matched = ctx?.bots?.find(
    (item) => item.id === cleanId || item.name.toLowerCase() === cleanKey,
  );
  if (matched) {
    navigateBot(matched.id, { viewTransition: true });
    return;
  }

  toast.info(notFoundMessage);
}

/** 点击 `#chat` 引用芯片：若匹配到已知会话则直接跳转。 */
export function openChatRef(
  sessionId: string,
  ctx: WorkspaceRefContext | null | undefined,
): boolean {
  const clean = sessionId.replace(/^#+/, '').trim();
  if (!clean || !ctx?.sessions?.length) return false;

  const matched = ctx.sessions.find((item) => item.id === clean);
  if (matched) {
    navigate(matched.id);
    return true;
  }
  return false;
}
