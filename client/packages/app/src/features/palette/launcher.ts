import type { Rankable } from '@ello/client';
import type { LucideIcon } from 'lucide-react';

import type { RunStatus } from '@/components/status';
import type { Route } from '@/config/paths';
import type { ShortcutId } from '@/lib/keymap';
import type { Theme } from '@/store/prefs';

/** 面板条目能做的全部事情。不暴露 ElloClient：面板在类型上无法改动任何会话。 */
export interface Navigator {
  openSession(connectionId: string, sessionId: string): void;
  newDraft(connectionId: string, cwd: string | null): void;
  /** 桌面版系统目录选择；Web 版不提供。 */
  pickFolder: ((connectionId: string) => Promise<string | null>) | null;
  switchConnection(connectionId: string): void;
  /** 以“用户启动”原因连接本机 daemon。 */
  startLocalDaemon(): void;
  openDialog(name: 'settings' | 'shortcuts'): void;
  setTheme(theme: Theme): void;
}

export type LauncherGroup =
  'recent' | 'sessions' | 'new' | 'connection' | 'go' | 'appearance';

export interface LauncherItem extends Rankable {
  group: LauncherGroup;
  icon: LucideIcon | { statusDot: RunStatus };
  trailing?: {
    text?: string;
    shortcutId?: ShortcutId;
    checked?: boolean;
    badge?: string;
    hasPage?: boolean;
  };
  /** 返回子页时面板进入该页。 */
  run(nav: Navigator): void | LauncherPage;
  /** 执行后焦点去向：composer（打开会话或草稿）、dialog（打开对话框）、缺省回到打开前的元素。 */
  focus?: 'composer' | 'dialog';
}

export interface LauncherPage {
  title: string;
  placeholder: string;
  items(
    signal: AbortSignal,
  ): readonly LauncherItem[] | Promise<readonly LauncherItem[]>;
}

export interface LauncherContext {
  query: string;
  route: Route;
}

/** 一个条目来源：读取 store 产出条目，store 变化时重新调用。 */
export type LauncherSource = (
  context: LauncherContext,
) => readonly LauncherItem[];

const sources = new Map<string, LauncherSource>();
const listeners = new Set<() => void>();

/** 注册来源，返回注销函数。后续页面（记忆、定时任务、Subagent）在自己的模块里注册。 */
export function registerLauncherSource(
  id: string,
  source: LauncherSource,
): () => void {
  sources.set(id, source);
  for (const listener of listeners) listener();
  return () => {
    sources.delete(id);
    for (const listener of listeners) listener();
  };
}

export function launcherSources(): readonly LauncherSource[] {
  return [...sources.values()];
}

export const GROUP_ORDER: readonly LauncherGroup[] = [
  'recent',
  'sessions',
  'new',
  'connection',
  'go',
  'appearance',
];

export const GROUP_TITLES: Record<LauncherGroup, string> = {
  recent: '最近',
  sessions: '会话',
  new: '新建',
  connection: '连接',
  go: '前往',
  appearance: '外观',
};
