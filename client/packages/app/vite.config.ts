import { homedir } from 'node:os';
import { join, resolve } from 'node:path';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, type ProxyOptions } from 'vite';

/**
 * 开发与预览时 `/ws` 转发到哪里：`ELLO_DEV_SERVER` 为 `ws://…` 时转发到该地址，否则（缺省）转发到
 * `$ELLO_HOME/run/daemon.sock` 上的本机 daemon。只存在于 dev/preview：生产 Web 版由 Server 同源提供。
 */
function wsProxy(): ProxyOptions {
  const target = process.env.ELLO_DEV_SERVER;
  if (target && /^wss?:\/\//.test(target))
    return { target, ws: true, changeOrigin: true };
  const home = process.env.ELLO_HOME || join(homedir(), '.ello');
  const socketPath = target?.startsWith('unix:')
    ? target.slice('unix:'.length)
    : join(home, 'run', 'daemon.sock');
  return { target: { socketPath } as unknown as string, ws: true };
}

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': resolve(import.meta.dirname, 'src') } },
  // 只绑定 loopback：转发目标是不需要认证的本机 daemon。
  server: { host: '127.0.0.1', proxy: { '/ws': wsProxy() } },
  preview: { host: '127.0.0.1', proxy: { '/ws': wsProxy() } },
  build: { target: 'es2022', chunkSizeWarningLimit: 2000 },
  clearScreen: false,
});
