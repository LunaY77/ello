import type {
  BotColorToken,
  BotIconName,
  BotPermissionMode,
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
    descKey: 'composer.permAskDesc',
  },
  {
    id: 'accept_edits',
    labelKey: 'composer.permAcceptEditsLabel',
    descKey: 'composer.permAcceptEditsDesc',
  },
  {
    id: 'smart_auto',
    labelKey: 'composer.permDefault',
    descKey: 'composer.permSmartAutoDesc',
  },
  {
    id: 'full_access',
    labelKey: 'composer.permTurbo',
    descKey: 'composer.permFullAccessDesc',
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

export function permLabelKey(
  perm: BotPermissionMode | SessionPermissionMode,
): MessageKey {
  switch (perm) {
    case 'inherit':
      return 'bot.permInherit';
    case 'ask':
      return 'composer.permAsk';
    case 'accept_edits':
      return 'composer.permAcceptEditsLabel';
    case 'smart_auto':
      return 'composer.permDefault';
    case 'full_access':
      return 'composer.permTurbo';
  }
}

export function validateBotHandle(
  raw: string,
  selfHandle: string,
  existingHandles: readonly string[],
): { handle: string } | { errorKey: MessageKey } {
  const handle = raw.trim().toLowerCase().replace(/^@/, '');
  if (!handle) return { errorKey: 'bot.handleRequired' };
  if (!/^[a-z0-9][a-z0-9-]{1,19}$/.test(handle)) {
    return { errorKey: 'bot.handleBad' };
  }
  if (existingHandles.some((h) => h === handle && h !== selfHandle)) {
    return { errorKey: 'bot.handleTaken' };
  }
  return { handle };
}

export function tabDomId(tabId: string): string {
  return `ws-tab-${tabId.replace(/[^a-zA-Z0-9_-]/g, '_')}`;
}
