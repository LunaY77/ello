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
  /** 左侧栏内容；窄屏抽屉中选择会话后调用 onNavigate 关闭抽屉。 */
  sidebar: (props: {
    onNavigate?: () => void;
    onCollapse?: () => void;
  }) => ReactNode;
  /** 可选右侧辅助栏内容（仅在有上下文面板的页面传入）。 */
  rightPanel?: ReactNode;
  /** 可选底部可调高抽屉（如 ⌘J PTY 终端抽屉）。 */
  bottomDrawer?: ReactNode;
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
          <ResizeHandle side="left" onDraggingChange={setDragging} />
        </>
      )}
    </aside>
  );
}

function RightPanelAside({
  open,
  maximized,
  children,
}: {
  open: boolean;
  maximized: boolean;
  children: ReactNode;
}) {
  const width = usePrefsStore((state) => state.rightPanel.width);
  const [dragging, setDragging] = useState(false);
  if (!open) return null;
  return (
    <aside
      aria-label="右侧栏"
      className={cn(
        'relative min-h-0 overflow-hidden bg-sidebar',
        maximized ? 'min-w-0 flex-1' : 'shrink-0',
        !dragging && !maximized && 'transition-[width] duration-200 ease-out',
      )}
      style={maximized ? undefined : { width: `calc(${width}rem / 14)` }}
    >
      {!maximized && (
        <ResizeHandle side="right" onDraggingChange={setDragging} />
      )}
      {children}
    </aside>
  );
}

/**
 * 三栏工作台布局：可拖拽左侧栏（⌘B 收起）+ 主对话区 + 可拖拽/可最大化右侧辅助栏（⌘\ 收起、⇧⌘M 全屏）。
 * 视口窄于 768px 时左侧栏变为抽屉。
 */
export function AppShell({
  sidebar,
  rightPanel,
  bottomDrawer,
  children,
}: Props) {
  const narrow = useNarrow();
  const collapsed = usePrefsStore((state) => state.sidebar.collapsed);
  const toggleSidebar = usePrefsStore((state) => state.toggleSidebar);
  const rp = usePrefsStore((state) => state.rightPanel);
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

  const hasRightPanel = Boolean(rightPanel) && !narrow;
  const rpOpen = hasRightPanel && rp.open;
  const rpMax = rpOpen && rp.maximized;

  return (
    <ShellChromeContext.Provider value={chrome}>
      <a
        href="#composer"
        onClick={(event) => {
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
        <main
          className={cn(
            'flex min-h-0 min-w-0 flex-1 flex-col bg-background',
            rpMax && 'hidden',
          )}
        >
          <div className="flex min-h-0 min-w-0 flex-1 flex-col">{children}</div>
          {bottomDrawer}
        </main>
        {hasRightPanel && (
          <RightPanelAside open={rpOpen} maximized={rpMax}>
            {rightPanel}
          </RightPanelAside>
        )}
      </div>
    </ShellChromeContext.Provider>
  );
}
