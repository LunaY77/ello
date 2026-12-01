import type {
  BotColorToken,
  BotIconName,
  PermissionMode,
  SessionPermissionMode,
} from '@/lib/api';
import type { MessageKey } from '@/lib/i18n';

export const BOT_ICONS: readonly BotIconName[] = [
  'code',
  'news',
  'telescope',
  'shield',
  'spark',
  'cube',
];

export const BOT_COLORS: readonly BotColorToken[] = [
  'indigo',
  'cerulean',
  'jade',
  'iris',
];

export const SESSION_PERMS: readonly {
  id: SessionPermissionMode;
  labelKey: MessageKey;
  descKey: MessageKey;
}[] = [
  {
    id: 'ask',
    labelKey: 'composer.permAsk',
    descKey: 'composer.permAsk',
  },
  {
    id: 'default',
    labelKey: 'composer.permDefault',
    descKey: 'composer.permDefault',
  },
  {
    id: 'turbo',
    labelKey: 'composer.permTurbo',
    descKey: 'composer.permTurbo',
  },
];

export function baseName(filePath: string): string {
  const normalized = filePath.replace(/\/+$/, '');
  const idx = normalized.lastIndexOf('/');
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

export function isUrlLike(query: string): boolean {
  const trimmed = query.trim();
  if (!trimmed) return false;
  return /^(https?:\/\/|localhost(?::|\/|$)|127\.0\.0\.1(?::|\/|$)|[\w-]+\.(dev|com|io|org|ai|app|cn)(\/|$))/i.test(
    trimmed,
  );
}

export function normalizeBrowserUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return 'http://localhost:5173';
  if (/^https?:\/\//i.test(trimmed)) return trimmed;
  if (/^(localhost|127\.0\.0\.1)/i.test(trimmed)) {
    return `http://${trimmed}`;
  }
  return `https://${trimmed}`;
}

export function permLabelKey(perm: PermissionMode): MessageKey {
  switch (perm) {
    case 'inherit':
      return 'bot.permInherit';
    case 'ask':
      return 'composer.permAsk';
    case 'default':
      return 'composer.permDefault';
    case 'turbo':
      return 'composer.permTurbo';
  }
}

export function workflowDaysKey(
  days: 'everyDay' | 'weekdays' | 'monday' | 'friday',
): MessageKey {
  switch (days) {
    case 'everyDay':
      return 'wf.everyDay';
    case 'weekdays':
      return 'wf.weekdays';
    case 'monday':
      return 'wf.monday';
    case 'friday':
      return 'wf.friday';
  }
}

export function validateBotHandle(
  raw: string,
  selfId: string,
  existingIds: readonly string[],
): { handle: string } | { errorKey: MessageKey } {
  const handle = raw.trim().toLowerCase().replace(/^@/, '');
  if (!handle) return { errorKey: 'bot.handleRequired' };
  if (!/^[a-z0-9][a-z0-9-]{1,19}$/.test(handle)) {
    return { errorKey: 'bot.handleBad' };
  }
  if (existingIds.some((id) => id === handle && id !== selfId)) {
    return { errorKey: 'bot.handleTaken' };
  }
  return { handle };
}

export function tabDomId(tabId: string): string {
  return `ws-tab-${tabId.replace(/[^a-zA-Z0-9_-]/g, '_')}`;
}
