import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Kbd } from '@/components/ui/kbd';
import {
  PLAIN_KEYS,
  SHORTCUTS,
  shortcutText,
  type Shortcut,
  type ShortcutId,
} from '@/lib/keymap';
import { isDesktop } from '@/lib/platform';
import { useUiStore } from '@/store/ui';

const GROUPS: { id: Shortcut['group']; title: string }[] = [
  { id: 'global', title: '全局' },
  { id: 'composer', title: '输入框' },
];

const SHORTCUT_ENTRIES = Object.entries(SHORTCUTS) as [ShortcutId, Shortcut][];

/** 按“全局”“输入框”分组列出快捷键，按当前平台显示键位。 */
export function ShortcutsDialog() {
  const desktop = isDesktop();
  const open = useUiStore((state) => state.dialog === 'shortcuts');
  const openDialog = useUiStore((state) => state.openDialog);
  const shortcuts = SHORTCUT_ENTRIES.filter(
    ([, shortcut]) => desktop || !shortcut.desktopOnly,
  ).filter(([id]) => id !== 'app.new-session-desktop' || desktop);
  return (
    <Dialog
      open={open}
      onOpenChange={(value) => {
        openDialog(value ? 'shortcuts' : null);
      }}
    >
      <DialogContent className="max-w-[calc(480rem/14)]">
        <DialogHeader>
          <DialogTitle>键盘快捷键</DialogTitle>
          <DialogDescription className="sr-only">
            App 的全部快捷键
          </DialogDescription>
        </DialogHeader>
        <div className="flex max-h-[60vh] flex-col gap-4 overflow-y-auto">
          {GROUPS.map((group) => {
            const rows = [
              ...shortcuts
                .filter(([, shortcut]) => shortcut.group === group.id)
                .map(([id, shortcut]) => ({
                  keys: shortcutText(id),
                  label: shortcut.label,
                })),
              ...PLAIN_KEYS.filter((key) => key.group === group.id),
            ];
            if (!rows.length) return null;
            return (
              <section key={group.id}>
                <h3 className="mb-1 text-2xs font-medium text-muted-foreground">
                  {group.title}
                </h3>
                <dl className="flex flex-col">
                  {rows.map((row) => (
                    <div
                      key={`${row.keys}-${row.label}`}
                      className="flex h-8 items-center justify-between gap-4 text-sm"
                    >
                      <dt>{row.label}</dt>
                      <dd>
                        <Kbd>{row.keys}</Kbd>
                      </dd>
                    </div>
                  ))}
                </dl>
              </section>
            );
          })}
        </div>
      </DialogContent>
    </Dialog>
  );
}
