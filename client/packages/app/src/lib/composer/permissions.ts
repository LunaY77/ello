import type { ComposerPermissionMode } from './types';

import type { SessionPermissionMode } from '@/lib/api';
import type { MessageKey } from '@/lib/i18n';

/** 四级权限元数据定义，供分段切换条与无障碍提示复用。 */
export interface ComposerPermissionSpec {
  id: ComposerPermissionMode;
  labelKey: MessageKey;
  shortLabelKey: MessageKey;
  descKey: MessageKey;
  fallbackNoteKey?: MessageKey;
  caution?: boolean;
}

/** 冻结四级权限顺序：`ask` → `accept_edits` → `smart_auto` → `full_access`。 */
export const COMPOSER_PERMISSION_SPECS: readonly ComposerPermissionSpec[] = [
  {
    id: 'ask',
    labelKey: 'composer.permAskLabel',
    shortLabelKey: 'composer.permAskShort',
    descKey: 'composer.permAskDesc',
  },
  {
    id: 'accept_edits',
    labelKey: 'composer.permAcceptEditsLabel',
    shortLabelKey: 'composer.permAcceptEditsShort',
    descKey: 'composer.permAcceptEditsDesc',
  },
  {
    id: 'smart_auto',
    labelKey: 'composer.permSmartAutoLabel',
    shortLabelKey: 'composer.permSmartAutoShort',
    descKey: 'composer.permSmartAutoDesc',
    fallbackNoteKey: 'composer.permSmartAutoFallback',
  },
  {
    id: 'full_access',
    labelKey: 'composer.permFullAccessLabel',
    shortLabelKey: 'composer.permFullAccessShort',
    descKey: 'composer.permFullAccessDesc',
    caution: true,
  },
];

/** 按 ID 获取权限规格。 */
export function getPermissionSpec(
  mode: ComposerPermissionMode,
): ComposerPermissionSpec {
  for (const item of COMPOSER_PERMISSION_SPECS) {
    if (item.id === mode) return item;
  }
  const fallback: ComposerPermissionSpec = {
    id: 'ask',
    labelKey: 'composer.permAskLabel',
    shortLabelKey: 'composer.permAskShort',
    descKey: 'composer.permAskDesc',
  };
  return fallback;
}

/** 将会话存储中的权限枚举归一化为四级权限。 */
export function normalizePermissionMode(
  mode: SessionPermissionMode | ComposerPermissionMode | undefined,
): ComposerPermissionMode {
  switch (mode) {
    case 'ask':
      return 'ask';
    case 'accept_edits':
    case 'default':
      return 'accept_edits';
    case 'smart_auto':
      return 'smart_auto';
    case 'full_access':
    case 'turbo':
      return 'full_access';
    default:
      return 'accept_edits';
  }
}

/** 映射为当前工作台元数据接口接受的权限值。 */
export function toSessionMetaPermission(
  mode: ComposerPermissionMode,
): SessionPermissionMode {
  switch (mode) {
    case 'ask':
      return 'ask';
    case 'accept_edits':
    case 'smart_auto':
      return 'default';
    case 'full_access':
      return 'turbo';
  }
}
