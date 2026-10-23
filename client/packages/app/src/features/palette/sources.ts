import type { ClientState } from '@ello/client';
import {
  Folder,
  FolderOpen,
  Keyboard,
  Monitor,
  Moon,
  Plus,
  Power,
  Settings,
  Sun,
  Unplug,
} from 'lucide-react';

import type {
  LauncherContext,
  LauncherItem,
  LauncherPage,
  Navigator,
} from './launcher';

import { type ConnectionEntry } from '@/features/connection';
import { rowData } from '@/features/sessions';
import type { PrefsStore } from '@/store/prefs';
import { relativeTime } from '@/utils/format';
import { baseName } from '@/utils/path';

export interface PaletteData {
  entries: readonly ConnectionEntry[];
  views: Readonly<Record<string, ClientState>>;
  prefs: Pick<PrefsStore, 'recentSessions' | 'lastCwd' | 'theme'>;
  desktop: boolean;
  now: number;
}

const RECENT_COUNT = 5;

/** 最近 5 个（不含当前会话）与跨连接搜索；recency = max(最近访问, 最近活动)。 */
export function sessionItems(
  data: PaletteData,
  context: LauncherContext,
): LauncherItem[] {
  const visited = new Map(
    data.prefs.recentSessions.map((item) => [
      `${item.connectionId}/${item.sessionId}`,
      item.at,
    ]),
  );
  const items: LauncherItem[] = [];
  let order = 0;
  for (const entry of data.entries) {
    const view = data.views[entry.id];
    for (const summary of view?.sessionList.items ?? []) {
      const key = `${entry.id}/${summary.id}`;
      const row = rowData(summary, undefined);
      const current =
        context.route?.connectionId === entry.id &&
        context.route.sessionId === summary.id;
      const recency = Math.max(visited.get(key) ?? 0, row.updatedAt);
      const where =
        data.entries.length > 1
          ? `${baseName(summary.cwd)} · ${entry.label}`
          : baseName(summary.cwd);
      const base = {
        key,
        title: row.title,
        detail: `${baseName(summary.cwd)} ${entry.label}`,
        recency,
        icon: { statusDot: row.status },
        trailing: {
          text: `${where}  ${relativeTime(row.updatedAt, data.now)}`,
          ...(current ? { badge: '当前' } : {}),
        },
        run: (nav: Navigator) => nav.openSession(entry.id, summary.id),
        focus: 'composer' as const,
      };
      if (context.query)
        items.push({ ...base, group: 'sessions', order: order++ });
      else if (visited.has(key) && !current)
        items.push({ ...base, group: 'recent', order: order++ });
    }
  }
  if (!context.query) {
    return items
      .sort((a, b) => (visited.get(b.key) ?? 0) - (visited.get(a.key) ?? 0))
      .slice(0, RECENT_COUNT);
  }
  return items;
}

function connected(data: PaletteData, id: string): boolean {
  return data.views[id]?.connection.status === 'connected';
}

/** 每个已连接连接的最近 5 个执行目录（本机），远端 workspace，以及“选择文件夹…”（桌面版）。 */
function locationsPage(data: PaletteData): LauncherPage {
  return {
    title: '在其他位置新建',
    placeholder: '搜索执行目录…',
    items: () => {
      const items: LauncherItem[] = [];
      let order = 0;
      for (const entry of data.entries) {
        if (!connected(data, entry.id)) continue;
        if (entry.kind !== 'local') {
          items.push({
            key: `loc:${entry.id}`,
            group: 'new',
            title: `${entry.label} 的工作区`,
            order: order++,
            icon: Folder,
            run: (nav) => nav.newDraft(entry.id, null),
            focus: 'composer',
          });
          continue;
        }
        const cwds = [
          ...new Set([
            data.prefs.lastCwd,
            ...(data.views[entry.id]?.sessionList.items ?? []).map(
              (item) => item.cwd,
            ),
          ]),
        ]
          .filter((cwd): cwd is string => Boolean(cwd))
          .slice(0, 5);
        for (const cwd of cwds) {
          items.push({
            key: `loc:${entry.id}:${cwd}`,
            group: 'new',
            title: baseName(cwd),
            detail: cwd,
            order: order++,
            icon: Folder,
            trailing: {
              text: data.entries.length > 1 ? `${cwd} · ${entry.label}` : cwd,
            },
            run: (nav) => nav.newDraft(entry.id, cwd),
            focus: 'composer',
          });
        }
        if (data.desktop) {
          items.push({
            key: `pick:${entry.id}`,
            group: 'new',
            title: '选择文件夹…',
            keywords: ['browse', 'folder'],
            order: order++,
            icon: FolderOpen,
            run: (nav) => {
              void nav
                .pickFolder?.(entry.id)
                .then((cwd) => cwd && nav.newDraft(entry.id, cwd));
            },
            focus: 'composer',
          });
        }
      }
      return items;
    },
  };
}

export function staticItems(
  data: PaletteData,
  context: LauncherContext,
): LauncherItem[] {
  const items: LauncherItem[] = [];
  let order = 1000;
  const routeEntry =
    data.entries.find((entry) => entry.id === context.route?.connectionId) ??
    data.entries[0];
  if (routeEntry && connected(data, routeEntry.id)) {
    const cwd = routeEntry.kind === 'local' ? data.prefs.lastCwd : null;
    items.push({
      key: 'new.session',
      group: 'new',
      title: '新会话',
      keywords: ['new', 'session', 'xinhuihua'],
      order: order++,
      icon: Plus,
      trailing: {
        text: cwd ? baseName(cwd) : undefined,
        shortcutId: 'app.new-session',
      },
      run: (nav) => nav.newDraft(routeEntry.id, cwd),
      focus: 'composer',
    });
  }
  if (data.entries.some((entry) => connected(data, entry.id))) {
    items.push({
      key: 'new.elsewhere',
      group: 'new',
      title: '在其他位置新建会话…',
      keywords: ['new', 'folder', 'directory', 'elsewhere'],
      order: order++,
      icon: FolderOpen,
      trailing: { hasPage: true },
      run: () => locationsPage(data),
    });
  }
  if (data.entries.length >= 2) {
    for (const entry of data.entries) {
      const status = data.views[entry.id]?.connection.status ?? 'idle';
      items.push({
        key: `connection:${entry.id}`,
        group: 'connection',
        title: `切换到 ${entry.label}`,
        keywords: ['connection', 'switch'],
        order: order++,
        icon: Unplug,
        trailing: {
          text: status === 'connected' ? '已连接' : '未连接',
          checked: entry.id === routeEntry?.id,
        },
        run: (nav) => nav.switchConnection(entry.id),
        focus: 'composer',
      });
    }
  }
  const local = data.entries.find((entry) => entry.kind === 'local');
  const failure = local ? data.views[local.id]?.connection : undefined;
  if (
    data.desktop &&
    local &&
    failure &&
    (failure.status === 'unavailable' || failure.status === 'reconnecting') &&
    failure.failure.kind === 'transport' &&
    failure.failure.code === 'daemon_not_running'
  ) {
    items.push({
      key: 'connection:start-local',
      group: 'connection',
      title: '启动本机服务',
      keywords: ['start', 'daemon', 'local'],
      order: order++,
      icon: Power,
      run: (nav) => nav.startLocalDaemon(),
    });
  }
  items.push(
    {
      key: 'go.settings',
      group: 'go',
      title: '设置',
      keywords: ['settings', 'preferences', 'shezhi'],
      order: order++,
      icon: Settings,
      ...(data.desktop
        ? { trailing: { shortcutId: 'app.settings' as const } }
        : {}),
      run: (nav) => nav.openDialog('settings'),
      focus: 'dialog',
    },
    {
      key: 'go.shortcuts',
      group: 'go',
      title: '键盘快捷键',
      keywords: ['shortcuts', 'keyboard', 'keys', 'hotkeys'],
      order: order++,
      icon: Keyboard,
      trailing: { shortcutId: 'app.shortcuts' },
      run: (nav) => nav.openDialog('shortcuts'),
      focus: 'dialog',
    },
  );
  const themes = [
    {
      value: 'system' as const,
      title: '跟随系统',
      icon: Monitor,
      keywords: ['theme', 'system', 'auto'],
    },
    {
      value: 'light' as const,
      title: '亮色',
      icon: Sun,
      keywords: ['theme', 'light'],
    },
    {
      value: 'dark' as const,
      title: '暗色',
      icon: Moon,
      keywords: ['theme', 'dark'],
    },
  ];
  for (const theme of themes) {
    items.push({
      key: `theme.${theme.value}`,
      group: 'appearance',
      title: theme.title,
      keywords: theme.keywords,
      order: order++,
      icon: theme.icon,
      trailing: { checked: data.prefs.theme === theme.value },
      run: (nav) => nav.setTheme(theme.value),
    });
  }
  return items;
}

/** “查看全部匹配的会话（N）”子页。 */
export function allSessionsPage(
  items: readonly LauncherItem[],
  count: number,
): LauncherPage {
  return {
    title: `全部匹配的会话（${count}）`,
    placeholder: '继续筛选…',
    items: () => items,
  };
}
