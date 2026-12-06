import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
} from './SettingsParts';

import { Kbd } from '@/components/ui/kbd';
import { useI18n } from '@/hooks/use-i18n';
import {
  SHORTCUTS,
  shortcutText,
  type Shortcut,
  type ShortcutId,
} from '@/lib/keymap';
import { isDesktop, isMac } from '@/lib/platform';
import { usePrefsStore } from '@/store/prefs';

const SHORTCUT_ENTRIES = Object.entries(SHORTCUTS) as [ShortcutId, Shortcut][];

/** C30 · 快捷键分区：以 SettingsGroup 展示全站物理 <Kbd> 键帽映射，并实时同步 sendKeyMode。 */
export function ShortcutsSection() {
  const { pick } = useI18n();
  const desktop = isDesktop();
  const mac = isMac();
  const sendKeyMode = usePrefsStore((state) => state.composer.sendKeyMode);

  const globalShortcuts = SHORTCUT_ENTRIES.filter(
    ([, shortcut]) =>
      shortcut.group === 'global' && (desktop || !shortcut.desktopOnly),
  ).filter(([id]) => id !== 'app.new-session-desktop' || desktop);

  const cmdEnter = mac ? '⌘↩' : 'Ctrl+↩';
  const altCmdEnter = mac ? '⌥⌘↩' : 'Ctrl+Alt+↩';

  const composerRows =
    sendKeyMode === 'enter'
      ? [
          {
            id: 'send',
            title: pick({ zh: '发送消息', en: 'Send message' }),
            description: pick({
              zh: '当前为 Enter 发送模式',
              en: 'Active in Enter-to-send mode',
            }),
            keys: '↩',
          },
          {
            id: 'newline',
            title: pick({ zh: '插入换行', en: 'Insert newline' }),
            keys: '⇧↩',
          },
          {
            id: 'reverse-steer-queue',
            title: pick({
              zh: '运行中反转 Steer ↔ Queue',
              en: 'Reverse Steer ↔ Queue while running',
            }),
            description: pick({
              zh: '运行中按此组合键在立即引导与排队之间切换',
              en: 'Toggle between steering immediately and queueing while a run is active',
            }),
            keys: cmdEnter,
          },
        ]
      : [
          {
            id: 'send',
            title: pick({ zh: '发送消息', en: 'Send message' }),
            description: pick({
              zh: '当前为 ⌘Enter 发送模式',
              en: 'Active in ⌘Enter-to-send mode',
            }),
            keys: cmdEnter,
          },
          {
            id: 'newline',
            title: pick({ zh: '插入换行', en: 'Insert newline' }),
            keys: '↩',
          },
          {
            id: 'reverse-steer-queue',
            title: pick({
              zh: '运行中反转 Steer ↔ Queue',
              en: 'Reverse Steer ↔ Queue while running',
            }),
            description: pick({
              zh: '运行中按此组合键在立即引导与排队之间切换',
              en: 'Toggle between steering immediately and queueing while a run is active',
            }),
            keys: altCmdEnter,
          },
        ];

  const extraComposerRows = [
    {
      id: 'history',
      title: pick({
        zh: '浏览已发送消息历史',
        en: 'Browse sent message history',
      }),
      description: pick({
        zh: '输入框为空时按上下方向键回溯',
        en: 'Press Up / Down when the composer is empty',
      }),
      keys: '↑ / ↓',
    },
    {
      id: 'close-settings',
      title: pick({
        zh: '返回应用 / 关闭浮层',
        en: 'Return to app / close overlay',
      }),
      keys: 'Esc',
    },
  ];

  return (
    <div className="flex flex-col gap-5 text-sm">
      <SettingsSectionHeader
        title={pick({ zh: '快捷键', en: 'Shortcuts' })}
        description={pick({
          zh: '全站键盘快捷键与当前输入框发送键映射。',
          en: 'Global keyboard shortcuts and active composer send-key bindings.',
        })}
      />

      <SettingsGroup title={pick({ zh: '输入框', en: 'Composer' })}>
        {[...composerRows, ...extraComposerRows].map((row) => (
          <SettingsRow
            key={row.id}
            title={row.title}
            description={row.description}
            searchText={`${row.keys} shortcut 快捷键`}
            control={<Kbd>{row.keys}</Kbd>}
          />
        ))}
      </SettingsGroup>

      <SettingsGroup title={pick({ zh: '全局', en: 'Global' })}>
        {globalShortcuts.map(([id, shortcut]) => {
          const keys = shortcutText(id);
          return (
            <SettingsRow
              key={id}
              title={shortcut.label}
              searchText={`${id} ${keys}`}
              control={<Kbd>{keys}</Kbd>}
            />
          );
        })}
      </SettingsGroup>
    </div>
  );
}
