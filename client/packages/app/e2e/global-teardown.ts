import { existsSync, readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';

import { ARTIFACTS, liveEnv } from './live-env';

function kill(pid: number, group = false): void {
  try {
    process.kill(group ? -pid : pid, 'SIGTERM');
  } catch {
    // 已经退出
  }
}

/** 停止 preview 与 daemon（lock 文件第一行是 daemon 的身份），删除临时 ELLO_HOME；截图与报告保留。 */
export default async function globalTeardown(): Promise<void> {
  if (
    process.env.ELLO_LIVE_TESTS !== '1' ||
    !existsSync(join(ARTIFACTS, 'live-env.json'))
  )
    return;
  const live = liveEnv();
  if (live.previewPid) kill(live.previewPid, true);
  // 远端 Server 收到 SIGTERM 后 drain 并退出（进程组：uv 与它启动的 Python 进程）。
  if (live.remote?.pid) kill(live.remote.pid, true);
  try {
    const identity = JSON.parse(
      readFileSync(join(live.home, 'run', 'daemon.lock'), 'utf8').split(
        '\n',
      )[0] ?? '{}',
    ) as { pid?: number };
    if (identity.pid) kill(identity.pid);
  } catch {
    // daemon 没有留下身份
  }
  await new Promise((done) => setTimeout(done, 500));
  rmSync(live.home, { recursive: true, force: true });
  if (live.remote) rmSync(live.remote.home, { recursive: true, force: true });
  rmSync(join(ARTIFACTS, 'live-env.json'), { force: true });
}
