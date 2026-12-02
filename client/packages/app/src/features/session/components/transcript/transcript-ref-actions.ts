import { toast } from 'sonner';

import type { WorkbenchSnapshot } from '@/lib/api';
import { navigate, navigateBot } from '@/lib/navigation';
import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';

export interface WorkspaceFileRef {
  path: string;
  isDir: boolean;
  startLine?: number;
  endLine?: number;
  label?: string;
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

/** 将引用路径解析到当前工作台已索引的工作区文件路径（支持精确、去项目名前缀、后缀及目录首文件匹配）。 */
export function resolveWorkspaceFilePath(
  path: string,
  isDir: boolean,
  workbench: WorkbenchSnapshot | null,
): { file: string; isDir: boolean } {
  const normalized = path
    .replaceAll('\\', '/')
    .replace(/^\.\//, '')
    .replace(/\/+$/, '');
  if (!workbench) {
    return { file: normalized, isDir };
  }

  const allFiles = Object.keys(workbench.files);
  if (allFiles.length === 0) {
    return { file: normalized, isDir };
  }

  // 1. 精确命中
  if (workbench.files[normalized]) {
    return { file: normalized, isDir: false };
  }

  // 2. 去掉项目名前缀后命中（如 `ello/python/ello/agents/permissions.py` -> `python/ello/agents/permissions.py`）
  const slashIdx = normalized.indexOf('/');
  if (slashIdx > 0) {
    const head = normalized.slice(0, slashIdx);
    const tail = normalized.slice(slashIdx + 1);
    const matchesProject = workbench.projects.some(
      (project) => project.id === head || project.name === head,
    );
    if (matchesProject && workbench.files[tail]) {
      return { file: tail, isDir: false };
    }
  }

  // 3. 绝对路径或深层路径末尾匹配（如 `/Users/.../ello/python/ello/agents/permissions.py`）
  for (const candidate of allFiles) {
    if (normalized.endsWith(`/${candidate}`)) {
      return { file: candidate, isDir: false };
    }
  }

  // 4. 相对后缀匹配（如 `permissions.py` 或 `agents/permissions.py`）
  const suffixMatches = allFiles.filter(
    (candidate) =>
      candidate === normalized || candidate.endsWith(`/${normalized}`),
  );
  if (suffixMatches.length === 1 && suffixMatches[0]) {
    return { file: suffixMatches[0], isDir: false };
  }

  // 5. 目录前缀匹配（如 `python/ello/agents/` 或 `ello/python/ello/agents/`）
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

/**
 * 点击对话流中的文件/目录引用芯片（同时服务 Assistant Markdown 与 UserMessage）：
 * 自动展开右侧工作区面板、打开对应代码浏览标签页；若带行号则触发高亮定位；若为目录则展开文件树。
 */
export function openWorkspaceFileRef(
  ref: WorkspaceFileRef,
  workbench: WorkbenchSnapshot | null,
): void {
  const resolved = resolveWorkspaceFilePath(ref.path, ref.isDir, workbench);
  if (!resolved.file) return;

  getPrefsState().setRightPanelOpen(true);
  getUiState().openPanelTab({
    id: `file:${resolved.file}`,
    kind: 'code',
    file: resolved.file,
  });

  if (resolved.isDir) {
    getUiState().setCodeTreeOpen(true);
  }

  if (typeof ref.startLine === 'number' && ref.startLine > 0) {
    const endLine =
      typeof ref.endLine === 'number' && ref.endLine >= ref.startLine
        ? ref.endLine
        : ref.startLine;
    getUiState().setCodeFlash({
      file: resolved.file,
      start: ref.startLine,
      end: endLine,
    });
  }
}

/**
 * 点击对话流中的 `@bot` 引用芯片：
 * 若该 Bot 存在于当前工作台，则展开右侧 Bot 信息面板并跳转到其 Home Chat；
 * 否则给出清晰轻量反馈（绝不静默失效）。
 */
export function openBotRef(
  botId: string,
  workbench: WorkbenchSnapshot | null,
  notFoundMessage: string,
): void {
  const cleanId = botId.replace(/^@+/, '').trim();
  if (!cleanId) return;

  const matched = workbench?.bots.find((item) => item.id === cleanId);
  if (matched) {
    getUiState().setActiveTab('info');
    getPrefsState().setRightPanelOpen(true);
    navigateBot(matched.id);
    return;
  }

  toast.info(notFoundMessage);
}

/** 点击 `#chat` 引用芯片：若匹配到当前工作台的会话则直接跳转。 */
export function openChatRef(
  sessionIdOrTitle: string,
  workbench: WorkbenchSnapshot | null,
): boolean {
  const clean = sessionIdOrTitle.replace(/^#+/, '').trim();
  if (!clean || !workbench) return false;

  const matched = Object.keys(workbench.sessionMeta).find(
    (sid) => sid === clean,
  );
  if (matched) {
    navigate(matched);
    return true;
  }
  return false;
}
