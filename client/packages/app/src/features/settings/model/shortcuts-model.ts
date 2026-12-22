import { useMemo } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import { buildShortcutGroups, type ShortcutRowItem } from '@/lib/keymap';
import { isDesktop, isMac } from '@/lib/platform';
import { useSendKeyMode } from '@/store/prefs';

export type { ShortcutRowItem };

/**
 * 快捷键单一数据源 Hook（供 `ShortcutsSection` 与 `ShortcutsDialog` 共用）：
 * 委托给 `@/lib/keymap` 的 `buildShortcutGroups()`，实时跟随 `sendKeyMode`、平台与中/英双语，消除双份标签漂移。
 */
export function useShortcutGroups(): {
  composerRows: ShortcutRowItem[];
  globalRows: ShortcutRowItem[];
} {
  const { locale } = useI18n();
  const desktop = isDesktop();
  const mac = isMac();
  const sendKeyMode = useSendKeyMode();

  return useMemo(
    () => buildShortcutGroups({ locale, desktop, mac, sendKeyMode }),
    [desktop, locale, mac, sendKeyMode],
  );
}
