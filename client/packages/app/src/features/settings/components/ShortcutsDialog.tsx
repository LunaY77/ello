import { useEffect, useRef, useState } from 'react';

import { useShortcutGroups } from '../model/shortcuts-model';

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Kbd } from '@/components/ui/kbd';
import { useI18n } from '@/hooks/use-i18n';
import { useDialog, useOverlaysActions } from '@/store/overlays';

/**
 * 键盘快捷键弹窗（⌘/）：
 * 与 `ShortcutsSection` 共用同一份 `useShortcutGroups()` 数据源（同步 `sendKeyMode`、双语与去重），
 * 并在内容超出可视高度时呈现清晰的滚动提示，避免底部快捷键被静默截断。
 */
export function ShortcutsDialog() {
  const { pick } = useI18n();
  const open = useDialog() === 'shortcuts';
  const openDialog = useOverlaysActions().openDialog;
  const { composerRows, globalRows } = useShortcutGroups();

  const scrollRef = useRef<HTMLDivElement>(null);
  const [hasMoreBelow, setHasMoreBelow] = useState(false);

  useEffect(() => {
    if (!open) return;
    const checkOverflow = () => {
      const el = scrollRef.current;
      if (!el) return;
      setHasMoreBelow(el.scrollHeight - el.scrollTop - el.clientHeight > 8);
    };
    const raf = window.requestAnimationFrame(checkOverflow);
    return () => {
      window.cancelAnimationFrame(raf);
    };
  }, [composerRows.length, globalRows.length, open]);

  const sections = [
    {
      id: 'composer',
      title: pick({ zh: '输入框', en: 'Composer' }),
      rows: composerRows,
    },
    {
      id: 'global',
      title: pick({ zh: '全局', en: 'Global' }),
      rows: globalRows,
    },
  ];

  return (
    <Dialog
      open={open}
      onOpenChange={(value) => {
        openDialog(value ? 'shortcuts' : null);
      }}
    >
      <DialogContent className="flex max-h-[84vh] max-w-[calc(500rem/14)] flex-col overflow-hidden">
        <DialogHeader>
          <DialogTitle>
            {pick({ zh: '键盘快捷键', en: 'Keyboard shortcuts' })}
          </DialogTitle>
          <DialogDescription className="sr-only">
            {pick({
              zh: 'App 的全部快捷键',
              en: 'All keyboard shortcuts in Ello',
            })}
          </DialogDescription>
        </DialogHeader>

        <div className="relative min-h-0 flex-1">
          <div
            ref={scrollRef}
            onScroll={(event) => {
              const el = event.currentTarget;
              setHasMoreBelow(
                el.scrollHeight - el.scrollTop - el.clientHeight > 8,
              );
            }}
            className="flex max-h-[68vh] flex-col gap-4 overflow-y-auto pr-1"
          >
            {sections.map((section) => {
              if (section.rows.length === 0) return null;
              return (
                <section key={section.id}>
                  <h3 className="mb-1 text-2xs font-medium text-muted-foreground">
                    {section.title}
                  </h3>
                  <dl className="flex flex-col">
                    {section.rows.map((row) => (
                      <div
                        key={row.id}
                        className="flex min-h-8 items-center justify-between gap-4 py-1 text-sm"
                      >
                        <dt className="min-w-0 flex-1 truncate">{row.title}</dt>
                        <dd className="shrink-0">
                          <Kbd>{row.keys}</Kbd>
                        </dd>
                      </div>
                    ))}
                  </dl>
                </section>
              );
            })}
          </div>

          {hasMoreBelow && (
            <div
              aria-hidden="true"
              className="pointer-events-none sticky right-0 bottom-0 left-0 flex items-end justify-center bg-gradient-to-t from-background via-background/85 to-transparent pt-5 pb-0.5 text-[11px] text-muted-foreground"
            >
              {pick({ zh: '向下滚动查看更多', en: 'Scroll for more' })}
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
