import { toast } from 'sonner';

import type { Bot, Project, Session, TreeNode, Worktree } from '@/lib/api';
import { openLink } from '@/lib/links';
import { navigate, navigateBot } from '@/lib/navigation';
import { getPrefsActions } from '@/store/prefs';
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
}

/** 递归扁平化工作区树节点中的文件路径列表。 */
export function collectTreeFilePaths(nodes: readonly TreeNode[]): string[] {
  const out: string[] = [];
  const walk = (list: readonly TreeNode[]) => {
    for (const node of list) {
      if (node.kind === 'file') {
        out.push(node.path);
      } else if (node.children?.length) {
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return out;
}

const LINE_HASH_RE = /#L(\d+)(?:-L?(\d+))?$/i;
const LINE_COLON_RE = /:(\d+)(?:-(\d+))?$/;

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

  if (text.startsWith('file://')) {
    try {
      const parsed = new URL(text);
      text = decodeURIComponent(parsed.pathname);
    } catch {
      text = text.slice('file://'.length);
    }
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

/** 将引用路径解析到当前工作区已索引的文件路径（支持精确、去项目名前缀、后缀及目录首文件匹配）。 */
export function resolveWorkspaceFilePath(
  path: string,
  isDir: boolean,
  ctx: WorkspaceRefContext | null | undefined,
): { file: string; isDir: boolean } {
  let normalized = path
    .replaceAll('\\', '/')
    .replace(/^\.\//, '')
    .replace(/\/+$/, '');

  // 若绝对路径落于已加载的某个 Worktree 根目录下，先剥离根前缀还原为工作区相对路径
  if (normalized.startsWith('/') && ctx?.worktrees?.length) {
    for (const wt of ctx.worktrees) {
      const wtRoot = wt.path.replaceAll('\\', '/').replace(/\/+$/, '');
      if (wtRoot && normalized.startsWith(`${wtRoot}/`)) {
        normalized = normalized.slice(wtRoot.length + 1);
        break;
      }
    }
  }

  const allFiles = ctx?.filePaths ?? [];
  if (allFiles.length === 0) {
    return { file: normalized, isDir };
  }

  const fileSet = new Set(allFiles);

  // 1. 精确命中
  if (fileSet.has(normalized)) {
    return { file: normalized, isDir: false };
  }

  // 2. 去掉项目名前缀后命中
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

  // 3. 绝对路径或深层路径末尾匹配
  for (const candidate of allFiles) {
    if (normalized.endsWith(`/${candidate}`)) {
      return { file: candidate, isDir: false };
    }
  }

  // 4. 相对后缀匹配
  const suffixMatches = allFiles.filter(
    (candidate) =>
      candidate === normalized || candidate.endsWith(`/${normalized}`),
  );
  if (suffixMatches.length === 1 && suffixMatches[0]) {
    return { file: suffixMatches[0], isDir: false };
  }

  // 5. 目录前缀匹配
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
  /** 按住 ⌘/Ctrl 点击时在外部打开。 */
  openExternal?: boolean;
  /** 图片文件点击时的原地 Lightbox 回调；未提供时降级为右分屏打开。 */
  onOpenImageLightbox?: (filePath: string) => void;
}

/**
 * 全域内部链接统一路由器（Chat / Terminal / Approvals / Deliverable Pills）：
 * - `⌘+Click`：交给系统外部打开；
 * - `localhost` URL：直开 Bot Spaces v2 右分屏内置浏览器（同源复用）；
 * - `.html` / `.htm`：直开 Bot Spaces v2 右分屏 `'preview'` 沙箱标签；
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

  if (LOCALHOST_URL_RE.test(raw)) {
    if (targetBotId) {
      wbActions.openToolTab(
        targetBotId,
        {
          kind: 'browser',
          title: raw,
          url: raw,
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
    if (!resolved.isDir && HTML_EXT_RE.test(resolved.file) && !hasLine) {
      wbActions.openToolTab(
        targetBotId,
        {
          kind: 'preview',
          title: fileTitle,
          filePath: resolved.file,
        },
        'secondary',
      );
      return;
    }

    const viewMode =
      !resolved.isDir && MARKDOWN_EXT_RE.test(resolved.file)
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
  getPrefsActions().setRightPanelOpen(true);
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
 * 统一委托给 `openInternalResource` 直驱 Bot Spaces v2 右分屏（兼容旧右栏回退）。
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
    getWorkbenchActions().setActiveTab('info');
    getPrefsActions().setRightPanelOpen(true);
    navigateBot(matched.id);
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
