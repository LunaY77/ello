import { createContext, useContext } from 'react';

import type { WorkbenchBot } from '@/lib/api';

const ComposerBotsContext = createContext<readonly WorkbenchBot[]>([]);

export const ComposerBotsProvider = ComposerBotsContext.Provider;

/** 在 Tiptap NodeView 内读取工作台 Bot 列表，避免随渲染重建扩展。 */
export function useComposerBots(): readonly WorkbenchBot[] {
  return useContext(ComposerBotsContext);
}
