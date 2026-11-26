import { Menu, PanelLeftOpen } from 'lucide-react';
import type { ReactNode } from 'react';

import { useShellChrome } from './shell-context';

import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { ariaShortcut, shortcutText } from '@/lib/keymap';

/** 侧栏收起时“展开侧栏”，窄屏时“打开会话列表”；来自布局框架。 */
function LeadingButtons() {
  const chrome = useShellChrome();
  return (
    <>
      {chrome.onOpenDrawer && (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="打开会话列表"
          onClick={chrome.onOpenDrawer}
        >
          <Menu />
        </Button>
      )}
      {chrome.onExpandSidebar && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="展开侧栏"
              aria-keyshortcuts={ariaShortcut('app.sidebar')}
              onClick={chrome.onExpandSidebar}
            >
              <PanelLeftOpen />
            </Button>
          </TooltipTrigger>
          <TooltipContent>
            展开侧栏 {shortcutText('app.sidebar')}
          </TooltipContent>
        </Tooltip>
      )}
    </>
  );
}

/** 主区顶栏：左侧是侧栏按钮，右边放标题与状态。 */
export function PageHeader({ children }: { children: ReactNode }) {
  return (
    <header
      className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-3"
      data-tauri-drag-region
    >
      <LeadingButtons />
      <div
        className="flex min-w-0 flex-1 items-center gap-2 text-sm"
        data-tauri-drag-region
      >
        {children}
      </div>
    </header>
  );
}
