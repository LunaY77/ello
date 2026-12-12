import { Bot, MessageSquare, Plus, Sparkles, X } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type WheelEvent as ReactWheelEvent,
} from 'react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import type { MainTab } from '@/store/workbench';
import { cn } from '@/utils/cn';

export interface TabBarProps {
  tabs: readonly MainTab[];
  activeTabId: string | null;
  onSelectTab: (tab: MainTab) => void;
  onCloseTab: (tabId: string) => void;
  onNewTab: () => void;
}

function TabIcon({ kind }: { kind: MainTab['kind'] }) {
  switch (kind) {
    case 'bot':
      return <Bot aria-hidden className="size-3.5 shrink-0" />;
    case 'new':
      return <Sparkles aria-hidden className="size-3.5 shrink-0" />;
    case 'session':
    default:
      return <MessageSquare aria-hidden className="size-3.5 shrink-0" />;
  }
}

/**
 * C06 · 36px 垂直居中三段式 TabBar：
 * 1. Tabs 横向滚动区（min-w-0 shrink，溢出侧 12px mask-image 柔和淡出，纵滚转横滚）
 * 2. `+` 新建 Tab 钮（shrink-0 app-no-drag，紧贴最后一个可见 Tab）
 * 3. 尾随窗口拖拽区（flex-1 min-w-[24px] app-drag-region）
 */
export function TabBar({
  tabs,
  activeTabId,
  onSelectTab,
  onCloseTab,
  onNewTab,
}: TabBarProps) {
  const { pick } = useI18n();
  const scrollRef = useRef<HTMLDivElement>(null);
  const [fadeLeft, setFadeLeft] = useState(false);
  const [fadeRight, setFadeRight] = useState(false);

  const updateFades = useCallback(() => {
    const el = scrollRef.current;
    if (!el || el.clientWidth === 0) return;
    setFadeLeft(el.scrollLeft > 2);
    setFadeRight(el.scrollLeft + el.clientWidth < el.scrollWidth - 2);
  }, []);

  useEffect(() => {
    updateFades();
    const el = scrollRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (!rect || rect.width === 0 || rect.height === 0) return;
      updateFades();
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, [tabs.length, updateFades]);

  const handleWheel = useCallback((event: ReactWheelEvent<HTMLDivElement>) => {
    const el = scrollRef.current;
    if (!el) return;
    if (event.deltaY !== 0 && event.deltaX === 0) {
      el.scrollLeft += event.deltaY;
    }
  }, []);

  const maskImage =
    fadeLeft && fadeRight
      ? 'linear-gradient(to right, transparent 0, black 12px, black calc(100% - 12px), transparent 100%)'
      : fadeLeft
        ? 'linear-gradient(to right, transparent 0, black 12px, black 100%)'
        : fadeRight
          ? 'linear-gradient(to right, black 0, black calc(100% - 12px), transparent 100%)'
          : undefined;

  return (
    <div
      data-testid="main-tab-bar"
      className="flex h-full min-w-0 flex-1 items-center"
    >
      {/* 1. Tabs scrollable container */}
      {tabs.length > 0 && (
        <div
          ref={scrollRef}
          role="toolbar"
          aria-label={pick({ zh: '会话标签栏', en: 'Session tabs' })}
          onScroll={updateFades}
          onWheel={handleWheel}
          style={
            maskImage ? { maskImage, WebkitMaskImage: maskImage } : undefined
          }
          className="flex h-full min-w-0 shrink [scrollbar-width:none] items-center gap-0.5 overflow-x-auto px-1.5 [&::-webkit-scrollbar]:hidden"
        >
          {tabs.map((tab) => {
            const isActive = tab.id === activeTabId;
            return (
              <div
                key={tab.id}
                data-tab-id={tab.id}
                onAuxClick={(event) => {
                  if (event.button === 1) {
                    event.preventDefault();
                    onCloseTab(tab.id);
                  }
                }}
                className={cn(
                  /* Owner 覆盖裁决 ②：顶栏标签切换 220ms ease-in-out + 激活态轻盈上浮 translateY(-1px) */
                  'app-no-drag group flex h-7 max-w-[200px] min-w-[100px] shrink-0 items-center rounded-[6px] text-[12px] transition-[background-color,color,transform] duration-[220ms] ease-[var(--ease-tab)]',
                  isActive
                    ? '[transform:translateY(-1px)] bg-accent/85 font-medium text-foreground'
                    : '[transform:translateY(0)] text-muted-foreground pointer-hover:hover:bg-accent/45 pointer-hover:hover:text-foreground',
                )}
              >
                <button
                  type="button"
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => {
                    onSelectTab(tab);
                  }}
                  className="app-no-drag flex h-full min-w-0 flex-1 cursor-pointer items-center gap-1.5 rounded-l-[6px] pr-1 pl-2.5 text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <TabIcon kind={tab.kind} />
                  <span className="min-w-0 flex-1 truncate">{tab.title}</span>
                </button>
                <button
                  type="button"
                  aria-label={pick({
                    zh: `关闭 ${tab.title}`,
                    en: `Close ${tab.title}`,
                  })}
                  onClick={(event) => {
                    event.stopPropagation();
                    onCloseTab(tab.id);
                  }}
                  className={cn(
                    'app-no-drag mr-1 inline-grid size-4 shrink-0 place-items-center rounded-[4px] text-muted-foreground transition-opacity hover:bg-background/70 hover:text-foreground',
                    isActive
                      ? 'opacity-100'
                      : 'opacity-0 group-focus-within:opacity-100 group-hover:opacity-100',
                  )}
                >
                  <X aria-hidden className="size-3" />
                </button>
              </div>
            );
          })}
        </div>
      )}

      {/* 2. + New Tab button */}
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            data-testid="main-tab-new"
            aria-label={pick({ zh: '新建标签页', en: 'New tab' })}
            onClick={onNewTab}
            className={cn(
              'app-no-drag inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted-foreground transition-[background-color,color,transform] duration-150 hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]',
              tabs.length === 0 && 'ml-1.5',
            )}
          >
            <Plus aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {pick({ zh: '新建标签页', en: 'New tab' })}
        </TooltipContent>
      </Tooltip>

      {/* 3. Trailing window drag region */}
      <div
        aria-hidden
        data-testid="main-tab-drag-spacer"
        className="app-drag-region h-full min-w-[24px] flex-1"
      />
    </div>
  );
}
