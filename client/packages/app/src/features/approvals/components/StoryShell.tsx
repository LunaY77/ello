import { useState, type ReactNode } from 'react';

import { ConnectionProvider } from '@/features/connection';
import { FakeBackend } from '@/testing/fake-backend';
import { createTestShell } from '@/testing/RenderWithProviders';

interface Props {
  setup?: (backend: FakeBackend) => void;
  /** 匹配到的请求保持挂起，用于展示加载骨架态。 */
  hangPath?: string;
  children: ReactNode;
}

/** 为需要 `Shell` 的 story 提供独立的内存假后端连接。 */
export function StoryShell({ setup, hangPath, children }: Props) {
  const [shell] = useState(() => {
    const backend = new FakeBackend();
    setup?.(backend);
    const created = createTestShell(backend);
    if (hangPath) {
      const baseFetch = created.shellOptions.fetch ?? fetch;
      created.shellOptions = {
        ...created.shellOptions,
        fetch: (input, init) => {
          const url =
            typeof input === 'string'
              ? input
              : input instanceof URL
                ? input.toString()
                : input.url;
          if (url.includes(hangPath)) {
            return new Promise<Response>((_, reject) => {
              if (init?.signal?.aborted) {
                reject(new DOMException('Aborted', 'AbortError'));
                return;
              }
              init?.signal?.addEventListener(
                'abort',
                () => {
                  reject(new DOMException('Aborted', 'AbortError'));
                },
                { once: true },
              );
            });
          }
          return baseFetch(input, init);
        },
      };
    }
    return created;
  });

  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}
