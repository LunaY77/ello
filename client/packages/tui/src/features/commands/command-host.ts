import {
  CommandRegistry,
  sharedCommands,
  type CommandHost,
  type CommandSpec,
} from '@ello/client';

import { THEME_NAMES, type ThemeName } from '@/lib/theme/tokens';

/** TUI 的命令宿主：共享命令的回调之外，加上终端外壳的帮助、配色与退出。 */
export interface TuiCommandHost extends CommandHost {
  /** 本次斜杠调用中命令名之后的原文（/export 的路径从这里取）。 */
  readonly rawArgs: string;
  readonly theme: ThemeName;
  openHelp(): void;
  setTheme(name: ThemeName): void;
  exit(): void;
}

const tuiCommands: CommandSpec<TuiCommandHost>[] = [
  { id: 'tui.help', slash: 'help', run: async (host) => host.openHelp() },
  {
    id: 'tui.theme',
    slash: 'theme',
    param: {
      kind: 'choice',
      options: (host) =>
        THEME_NAMES.map((name) => ({
          value: name,
          title: name === 'dark' ? 'Dark (Tokyo Night)' : 'Light (GitHub)',
          current: name === host.theme,
        })),
    },
    run: async (host, arg) => {
      if (arg === 'dark' || arg === 'light') host.setTheme(arg);
    },
  },
  {
    id: 'tui.quit',
    slash: 'quit',
    aliases: ['exit'],
    run: async (host) => host.exit(),
  },
];

/** 共享命令（按注册顺序）之后注册 TUI 自己的三条命令。 */
export function createRegistry(): CommandRegistry<TuiCommandHost> {
  return new CommandRegistry<TuiCommandHost>([
    ...(sharedCommands as readonly CommandSpec<TuiCommandHost>[]),
    ...tuiCommands,
  ]);
}
