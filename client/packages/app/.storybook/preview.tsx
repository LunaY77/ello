import type { Decorator, Preview } from '@storybook/react-vite';
import { useLayoutEffect, useState, type ReactNode } from 'react';
import { MemoryRouter } from 'react-router';

import '../src/index.css';
import { useAnnounceStore } from '../src/components/announcer/announce-store';
import { resetChromeHoverPeek } from '../src/components/layouts/chrome';
import { TooltipProvider } from '../src/components/ui/tooltip';
import { ConnectionProvider } from '../src/features/connection';
import { getSideChatState, getTranscriptState } from '../src/features/session';
import { useWorkbenchWorktreesStore } from '../src/features/sessions';
import {
  destroyAllPtyEntries,
  resetBrowserSessionSnapshots,
  usePtyStore,
} from '../src/features/workspace-panel';
import { resetComposerDraftsState } from '../src/store/composer-drafts';
import { resetConnectionState } from '../src/store/connection';
import { resetDelegationVisibilityState } from '../src/store/delegation-visibility';
import { resetNavHistoryState } from '../src/store/nav-history';
import { resetOverlaysState } from '../src/store/overlays';
import { getPrefsActions, resetPrefsState } from '../src/store/prefs';
import { resetStreamBufferState } from '../src/store/stream-buffer';
import { resetWorkbenchState } from '../src/store/workbench';
import {
  createTestShell,
  TEST_BASE_URL,
} from '../src/testing/RenderWithProviders';

/** 切换 story 时重置全部客户端模块级 Zustand Store、PTY 连接池与本地存储，确保单页复页巡检零跨 story 状态污染。 */
function resetStoryRuntimeState(): void {
  try {
    window.localStorage.clear();
  } catch {
    // 隐私模式或受限环境忽略
  }
  try {
    window.sessionStorage.clear();
  } catch {
    // 隐私模式或受限环境忽略
  }
  destroyAllPtyEntries();
  usePtyStore.getState().reset();
  resetBrowserSessionSnapshots();
  useAnnounceStore.setState({ message: '', id: 0 });
  resetChromeHoverPeek();
  getSideChatState().reset();
  getTranscriptState().reset();
  useWorkbenchWorktreesStore.getState().reset();
  resetPrefsState();
  resetWorkbenchState();
  resetOverlaysState();
  resetComposerDraftsState();
  resetConnectionState();
  resetStreamBufferState();
  resetNavHistoryState();
  resetDelegationVisibilityState();
  getPrefsActions().saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });
  if (typeof document !== 'undefined') {
    document.documentElement.removeAttribute('data-bot-floor');
    document.documentElement.style.removeProperty('font-size');
  }
}

let activeStoryId: string | null = null;

/** 与 App 相同，在 <html> 上同步切换 dark class，避免并发校验首帧亮暗闪烁。 */
function ThemeRoot({ dark, children }: { dark: boolean; children: ReactNode }) {
  useLayoutEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    document.documentElement.style.colorScheme = dark ? 'dark' : 'light';
  }, [dark]);
  return children;
}

/** 每个 story 独占一份隔离的 MemoryRouter、ConnectionProvider 与假后端实例。 */
function StoryProviders({ children }: { children: ReactNode }) {
  const [shell] = useState(() => createTestShell());
  return (
    <MemoryRouter>
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        <TooltipProvider>
          <div className="bg-background text-foreground">{children}</div>
        </TooltipProvider>
      </ConnectionProvider>
    </MemoryRouter>
  );
}

/** 工具栏切换亮暗。 */
const withTheme: Decorator = (Story, context) => (
  <ThemeRoot dark={context.globals.theme === 'dark'}>
    <Story />
  </ThemeRoot>
);

/**
 * 巡检脚本（`scripts/verify-storybook.mjs`）通过 `?verify=1` 加载 iframe。
 * 在该模式下关闭 `@storybook/addon-a11y` 自动扫描，由巡检脚本独家执行一次确定性
 * `axe.run('#storybook-root')`，避免双重 axe 碰撞与重试空等。
 */
const isVerifyMode =
  typeof window !== 'undefined' &&
  new URLSearchParams(window.location.search).get('verify') === '1';

const preview: Preview = {
  beforeEach(context) {
    if (activeStoryId !== context.id) {
      activeStoryId = context.id;
      resetStoryRuntimeState();
    }
  },
  parameters: {
    controls: { matchers: { color: /(background|color)$/i, date: /Date$/i } },
    a11y: { test: isVerifyMode ? 'off' : 'error' },
    layout: 'padded',
  },
  globalTypes: {
    theme: {
      description: '主题',
      toolbar: { icon: 'mirror', items: ['light', 'dark'], dynamicTitle: true },
    },
  },
  initialGlobals: {
    theme: 'light',
    ...(isVerifyMode ? { a11y: { manual: true } } : {}),
  },
  decorators: [
    withTheme,
    (Story, context) => (
      <StoryProviders key={context.id}>
        <Story />
      </StoryProviders>
    ),
  ],
};

export default preview;
