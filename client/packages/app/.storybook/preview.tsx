import type { Decorator, Preview } from '@storybook/react-vite';
import { useEffect, type ReactNode } from 'react';
import { MemoryRouter } from 'react-router';

import '../src/index.css';
import { TooltipProvider } from '../src/components/ui/tooltip';
import { ConnectionProvider } from '../src/features/connection';
import { createTestEnv } from '../src/testing/RenderWithProviders';

const { env } = createTestEnv();

/** 与 App 相同，在 <html> 上切换 dark class。 */
function ThemeRoot({ dark, children }: { dark: boolean; children: ReactNode }) {
  useEffect(() => {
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

const preview: Preview = {
  parameters: {
    controls: { matchers: { color: /(background|color)$/i, date: /Date$/i } },
    a11y: { test: 'error' },
    layout: 'padded',
  },
  globalTypes: {
    theme: {
      description: '主题',
      toolbar: { icon: 'mirror', items: ['light', 'dark'], dynamicTitle: true },
    },
  },
  initialGlobals: { theme: 'light' },
  decorators: [
    withTheme,
    (Story) => (
      <MemoryRouter>
        <ConnectionProvider env={env}>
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
