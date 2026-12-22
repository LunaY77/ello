import type { Decorator, Preview } from '@storybook/react-vite';
import { useLayoutEffect, type ReactNode } from 'react';
import { MemoryRouter } from 'react-router';

import '../src/index.css';
import { TooltipProvider } from '../src/components/ui/tooltip';
import { ConnectionProvider } from '../src/features/connection';
import { getPrefsActions } from '../src/store/prefs';
import {
  createTestShell,
  TEST_BASE_URL,
} from '../src/testing/RenderWithProviders';

// Story 连到内存假后端；需要数据的 story 自己往 `storyShell.backend` 里放。
export const storyShell = createTestShell();
getPrefsActions().saveConnection({ source: 'local', baseUrl: TEST_BASE_URL });

/** 与 App 相同，在 <html> 上同步切换 dark class，避免并发校验首帧亮暗闪烁。 */
function ThemeRoot({ dark, children }: { dark: boolean; children: ReactNode }) {
  useLayoutEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    document.documentElement.style.colorScheme = dark ? 'dark' : 'light';
  }, [dark]);
  return children;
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
    (Story) => (
      <MemoryRouter>
        <ConnectionProvider
          credentials={storyShell.credentials}
          shellOptions={storyShell.shellOptions}
        >
          <TooltipProvider>
            <div className="bg-background text-foreground">
              <Story />
            </div>
          </TooltipProvider>
        </ConnectionProvider>
      </MemoryRouter>
    ),
  ],
};

export default preview;
