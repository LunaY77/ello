import { readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

/** global-setup 写下的环境：临时 ELLO_HOME、fixture 仓库与 preview 进程。 */
export interface LiveEnv {
  home: string;
  work: string;
  previewPid: number;
  /** `serve --profile remote`：同源提供 App 的 Web 构建产物与 `/ws`。 */
  remote: { home: string; workspace: string; url: string; pid: number };
}

export const PORT = 4174;
export const REMOTE_PORT = 4175;
/** E2E 用的远端访问 token（只在临时 ELLO_HOME 中有效）。 */
export const REMOTE_TOKEN = 'e2e-remote-token-0123456789abcdef';
export const ARTIFACTS = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '.artifacts',
);
export const LIVE = process.env.ELLO_LIVE_TESTS === '1';

export function liveEnv(): LiveEnv {
  return JSON.parse(
    readFileSync(join(ARTIFACTS, 'live-env.json'), 'utf8'),
  ) as LiveEnv;
}
