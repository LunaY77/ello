import { createContext, useContext } from 'react';

import type { Bot } from '@/lib/api';
import type { Attachment } from '@/store/composer-drafts';

const ComposerBotsContext = createContext<readonly Bot[]>([]);

export const ComposerBotsProvider = ComposerBotsContext.Provider;

/** 在 Tiptap NodeView 内读取 Bot 列表，避免随渲染重建扩展。 */
export function useComposerBots(): readonly Bot[] {
  return useContext(ComposerBotsContext);
}

export interface ComposerImageContextValue {
  attachments: readonly Attachment[];
  onReattachImage?: (attachmentId: string) => void;
}

const DEFAULT_IMAGE_CONTEXT: ComposerImageContextValue = {
  attachments: [],
};

const ComposerImageContext = createContext<ComposerImageContextValue>(
  DEFAULT_IMAGE_CONTEXT,
);

export const ComposerImageProvider = ComposerImageContext.Provider;

/** 在 Tiptap NodeView 内实时派生 `image_ref` 活图序号与重绑回调，零重排事务。 */
export function useComposerImageContext(): ComposerImageContextValue {
  return useContext(ComposerImageContext);
}
