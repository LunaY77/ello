/** Composer 发送键模式：默认 Enter 发送（Shift+Enter 换行），可切为 ⌘/Ctrl+Enter 发送。 */
export type SendKeyMode = 'enter' | 'cmd-enter';

export interface PrefsComposerState {
  composer: {
    sendKeyMode: SendKeyMode;
  };
}

export const initialComposerState: PrefsComposerState = {
  composer: {
    sendKeyMode: 'enter',
  },
};
