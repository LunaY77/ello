import { useEffect, useMemo, useState, type ReactNode } from 'react';

import { ResizeHandle } from './ResizeHandle';
import { ShellChromeContext, type ShellChrome } from './shell-context';

import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetTitle,
} from '@/components/ui/sheet';
import { usePrefsStore } from '@/store/prefs';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const NARROW = '(max-width: 767px)';

function useNarrow(): boolean {
  const [narrow, setNarrow] = useState(
    () => typeof matchMedia === 'function' && matchMedia(NARROW).matches,
  );
  useEffect(() => {
    const query = matchMedia(NARROW);
    const update = () => {
      setNarrow(query.matches);
    };
    query.addEventListener('change', update);
    return () => {
      query.removeEventListener('change', update);
    };
  }, []);
  return narrow;
}

interface Props {
  /** 侧栏内容；窄屏抽屉中选择会话后调用 onNavigate 关闭抽屉。 */
  sidebar: (props: {
    onNavigate?: () => void;
    onCollapse?: () => void;
  }) => ReactNode;
  children: ReactNode;
}

function SidebarAside({
  collapsed,
  onCollapse,
  sidebar,
}: {
  collapsed: boolean;
  onCollapse: () => void;
  sidebar: Props['sidebar'];
}) {
  const width = usePrefsStore((state) => state.sidebar.width);
  const [dragging, setDragging] = useState(false);
  return (
    <aside
      aria-label="侧栏"
      className={cn(
        'relative shrink-0 overflow-hidden',
        !dragging && 'transition-[width] duration-200 ease-out',
        collapsed && 'w-0',
      )}
      style={collapsed ? undefined : { width: `calc(${width}rem / 14)` }}
    >
      {!collapsed && (
        <>
          {sidebar({ onCollapse })}
          <ResizeHandle onDraggingChange={setDragging} />
        </>
      )}
    </aside>
  );
}

/**
 * 两栏布局：侧栏（可拖动宽度、⌘B 收起）与主区。视口窄于 768px 时侧栏变为左侧抽屉。
 * 主区的 header 经 useShellChrome 取得“展开侧栏”或“打开会话列表”按钮。
 */
export function AppShell({ sidebar, children }: Props) {
  const narrow = useNarrow();
  const collapsed = usePrefsStore((state) => state.sidebar.collapsed);
  const toggleSidebar = usePrefsStore((state) => state.toggleSidebar);
  const drawer = useUiStore((state) => state.drawer);
  const setDrawer = useUiStore((state) => state.setDrawer);
  useEffect(() => {
    const onFocusComposer = () => {
      document.getElementById('composer')?.focus();
    };
    window.addEventListener('ello:focus-composer', onFocusComposer);
    return () => {
      window.removeEventListener('ello:focus-composer', onFocusComposer);
    };
  }, []);
  const chrome = useMemo<ShellChrome>(
    () =>
      narrow
        ? {
            onOpenDrawer: () => {
              setDrawer(true);
            },
          }
        : collapsed
          ? { onExpandSidebar: toggleSidebar }
          : {},
    [narrow, collapsed, setDrawer, toggleSidebar],
  );
  return (
    <ShellChromeContext.Provider value={chrome}>
      <a
        href="#composer"
        onClick={(event) => {
          // hash 路由占用了 location.hash：不跳转，直接把焦点移到输入框。
          event.preventDefault();
          window.dispatchEvent(new CustomEvent('ello:focus-composer'));
        }}
        className="sr-only z-50 rounded-md bg-primary px-3 py-2 text-primary-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
      >
        跳到输入框
      </a>
      <div className="flex h-dvh min-h-0 w-full overflow-hidden">
        {narrow ? (
          <Sheet open={drawer} onOpenChange={setDrawer}>
            <SheetContent side="left" className="w-[85vw] max-w-80 p-0">
              <SheetTitle className="sr-only">会话</SheetTitle>
              <SheetDescription className="sr-only">会话列表</SheetDescription>
              {sidebar({
                onNavigate: () => {
                  setDrawer(false);
                },
              })}
            </SheetContent>
          </Sheet>
        ) : (
          <SidebarAside
            collapsed={collapsed}
            onCollapse={toggleSidebar}
            sidebar={sidebar}
          />
        )}
        <main className="flex min-w-0 flex-1 flex-col bg-background">
          {children}
        </main>
      </div>
    </ShellChromeContext.Provider>
  );
}
