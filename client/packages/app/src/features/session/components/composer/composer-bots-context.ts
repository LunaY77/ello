import { createContext, useContext } from 'react';

import type { Bot } from '@/lib/api';

const ComposerBotsContext = createContext<readonly Bot[]>([]);

export const ComposerBotsProvider = ComposerBotsContext.Provider;

/** 在 Tiptap NodeView 内读取 Bot 列表，避免随渲染重建扩展。 */
export function useComposerBots(): readonly Bot[] {
  return useContext(ComposerBotsContext);
}
