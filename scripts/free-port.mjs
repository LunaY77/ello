#!/usr/bin/env node
/**
 * 分配 N 个互不冲突的本机空闲 TCP 端口（默认 1 个，范围 1..64），逐行打印到 stdout。
 * 全部监听成功后再统一释放，避免连续分配拿到相同端口。
 */
import net from 'node:net';

const rawCount = process.argv[2];
const count = rawCount === undefined ? 1 : Number.parseInt(rawCount, 10);

if (!Number.isInteger(count) || count < 1 || count > 64) {
  console.error(`端口数量须在 1..64 之间，收到 ${rawCount ?? ''}`);
  process.exit(2);
}

function bindEphemeralPort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      if (!addr || typeof addr === 'string') {
        server.close(() => reject(new Error('无法读取分配的本机端口')));
        return;
      }
      resolve({ server, port: addr.port });
    });
  });
}

function closeServer(server) {
  return new Promise((resolve) => {
    server.close(() => resolve());
  });
}

const allocated = [];
try {
  for (let i = 0; i < count; i += 1) {
    allocated.push(await bindEphemeralPort());
  }
} finally {
  await Promise.all(allocated.map(({ server }) => closeServer(server)));
}

for (const { port } of allocated) {
  process.stdout.write(`${port}\n`);
}
