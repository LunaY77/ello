import { useShortcutGroups } from '../model/shortcuts-model';

import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
} from './SettingsParts';

import { Kbd } from '@/components/ui/kbd';
import { useI18n } from '@/hooks/use-i18n';

/** C30 · 快捷键分区：以 SettingsGroup 展示全站物理 <Kbd> 键帽映射，并与 ShortcutsDialog 共用单一数据源。 */
export function ShortcutsSection() {
  const { pick } = useI18n();
  const { composerRows, globalRows } = useShortcutGroups();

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
        {composerRows.map((row) => (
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
        {globalRows.map((row) => (
          <SettingsRow
            key={row.id}
            title={row.title}
            searchText={`${row.id} ${row.keys} shortcut 快捷键`}
            control={<Kbd>{row.keys}</Kbd>}
          />
        ))}
      </SettingsGroup>
    </div>
  );
}
