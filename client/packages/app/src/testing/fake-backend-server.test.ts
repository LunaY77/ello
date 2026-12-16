import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { request as httpRequest, type IncomingMessage } from 'node:http';
import { createServer, type Socket } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

import { afterEach, describe, expect, it } from 'vitest';

import { startFakeShell } from '../../e2e/fake-shell';

/**
 * `scripts/fake-backend.ts` 作为子进程运行在 127.0.0.1 的空闲端口上，经 HTTP 观察它：
 * 启动日志不回显自定义 token，CORS 只放行配置的来源，请求体超过 25 MB 返回 413。
 */
const SCRIPT = resolve(import.meta.dirname, '../../scripts/fake-backend.ts');
const TOKEN = 'custom-secret-token-123';
const LIMIT = 25 * 1024 * 1024;

interface Running {
  child: ChildProcess;
  port: number;
  output: () => string;
}

let children: ChildProcess[] = [];

afterEach(async () => {
  await Promise.all(
    children.map(async (child) => {
      if (child.exitCode !== null || child.signalCode !== null) return;
      child.kill('SIGTERM');
      await once(child, 'exit');
    }),
  );
  children = [];
});

async function freePort(): Promise<number> {
  const server = createServer();
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  server.close();
  await once(server, 'close');
  if (!address || typeof address === 'string') throw new Error('没有端口');
  return address.port;
}

async function startServer(env: Record<string, string> = {}): Promise<Running> {
  const port = await freePort();
  const child = spawn(process.execPath, [SCRIPT], {
    env: {
      ...process.env,
      FAKE_BACKEND_PORT: String(port),
      FAKE_BACKEND_TOKEN: TOKEN,
      ...env,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  children.push(child);
  let output = '';
  const collect = (chunk: Buffer) => {
    output += chunk.toString();
  };
  child.stdout.on('data', collect);
  child.stderr.on('data', collect);
  await new Promise<void>((resolve, reject) => {
    child.once('exit', (code) => {
      reject(new Error(`模拟服务退出了（${code}）：${output}`));
    });
    child.stdout.on('data', () => {
      if (output.includes(`127.0.0.1:${port}`)) resolve();
    });
  });
  return { child, port, output: () => output };
}

/** 发一个请求，返回响应（状态与头）；`write` 负责写请求体。 */
function send(
  port: number,
  options: { method?: string; path?: string; headers?: Record<string, string> },
  write: (request: ReturnType<typeof httpRequest>) => void = (request) =>
    request.end(),
): Promise<IncomingMessage & { text: string }> {
  return new Promise((resolve, reject) => {
    let answered = false;
    const request = httpRequest(
      {
        host: '127.0.0.1',
        port,
        method: options.method ?? 'GET',
        path: options.path ?? '/v1/health',
        headers: options.headers,
      },
      (response) => {
        answered = true;
        let text = '';
        response.on('data', (chunk: Buffer) => (text += chunk.toString()));
        response.on('end', () => {
          resolve(Object.assign(response, { text }));
        });
        response.on('error', reject);
      },
    );
    // 服务端回完 413 就断开：之后写请求体的错误（EPIPE、ECONNRESET）不影响结果。
    request.on('error', (error) => {
      if (!answered) reject(error);
    });
    write(request);
  });
}

const auth = { Authorization: `Bearer ${TOKEN}` };

describe('scripts/fake-backend.ts', () => {
  it('does not print a token given through the environment', async () => {
    const server = await startServer();
    const response = await send(server.port, {
      headers: { Authorization: 'Bearer wrong' },
    });
    expect(response.statusCode).toBe(401);
    expect(server.output()).toContain(`127.0.0.1:${server.port}`);
    expect(server.output()).not.toContain(TOKEN);
  });

  it('allows only the default origins plus the configured extra ones', async () => {
    const extra = 'http://127.0.0.1:4199';
    const server = await startServer({ FAKE_BACKEND_CORS_ORIGINS: extra });
    const allowed = async (origin: string) =>
      (await send(server.port, { headers: { ...auth, Origin: origin } }))
        .headers['access-control-allow-origin'];

    expect(await allowed('http://127.0.0.1:5173')).toBe(
      'http://127.0.0.1:5173',
    );
    expect(await allowed('http://localhost:5173')).toBe(
      'http://localhost:5173',
    );
    expect(await allowed(extra)).toBe(extra);
    expect(await allowed('http://evil.example')).toBeUndefined();
    expect(await allowed('http://127.0.0.1:4200')).toBeUndefined();
    expect(await allowed('null')).toBeUndefined();
    const preflight = await send(server.port, {
      method: 'OPTIONS',
      headers: {
        Origin: 'http://evil.example',
        'Access-Control-Request-Method': 'POST',
      },
    });
    expect(preflight.headers['access-control-allow-origin']).toBeUndefined();
  });

  it('answers 413 to a body declared larger than 25 MB', async () => {
    const server = await startServer();
    const response = await send(
      server.port,
      {
        method: 'POST',
        path: '/v1/sessions/new-message',
        headers: {
          ...auth,
          'Content-Type': 'application/json',
          'Content-Length': String(LIMIT + 1),
        },
      },
      // 只写一小段：服务端看到声明的长度就回 413，不等请求体。
      (request) => request.write('{'),
    );
    expect(response.statusCode).toBe(413);
    expect(JSON.parse(response.text)).toMatchObject({
      error: { code: 'A0004' },
    });
  });

  it('answers 413 to a chunked body that grows past 25 MB', async () => {
    const server = await startServer();
    const chunk = Buffer.alloc(1024 * 1024, 'a');
    const response = await send(
      server.port,
      {
        method: 'POST',
        path: '/v1/sessions/new-message',
        headers: {
          ...auth,
          'Content-Type': 'application/json',
          'Transfer-Encoding': 'chunked',
        },
      },
      (request) => {
        let written = 0;
        const pump = () => {
          while (written <= LIMIT && !request.destroyed) {
            written += chunk.length;
            if (!request.write(chunk)) return void request.once('drain', pump);
          }
          if (!request.destroyed) request.end();
        };
        pump();
      },
    );
    expect(response.statusCode).toBe(413);
    expect(JSON.parse(response.text)).toMatchObject({
      error: { code: 'A0004' },
    });
  });

  it('still accepts a small body', async () => {
    const server = await startServer();
    const response = await send(
      server.port,
      {
        method: 'POST',
        path: '/v1/sessions/new-message',
        headers: { ...auth, 'Content-Type': 'application/json' },
      },
      (request) =>
        request.end(
          JSON.stringify({
            client_id: 'c1',
            content: [{ type: 'input_text', text: '你好' }],
          }),
        ),
    );
    expect(response.statusCode).not.toBe(413);
    expect(response.statusCode).toBeLessThan(500);
  });

  it('supports FAKE_BACKEND_PORT=0 and prints deterministic READY URL', async () => {
    const child = spawn(process.execPath, [SCRIPT], {
      env: {
        ...process.env,
        FAKE_BACKEND_PORT: '0',
        FAKE_BACKEND_TOKEN: TOKEN,
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    children.push(child);
    let output = '';
    const readyUrl = await new Promise<string>((resolveReady, rejectReady) => {
      child.once('exit', (code) => {
        rejectReady(
          new Error(`模拟服务提前退出（${String(code)}）：${output}`),
        );
      });
      child.stdout.on('data', (chunk: Buffer) => {
        output += chunk.toString('utf8');
        const match = /^READY (http:\/\/127\.0\.0\.1:(\d+))$/m.exec(output);
        if (match?.[1]) resolveReady(match[1]);
      });
      child.stderr.on('data', (chunk: Buffer) => {
        output += chunk.toString('utf8');
      });
    });

    const parsed = new URL(readyUrl);
    const dynamicPort = Number(parsed.port);
    expect(dynamicPort).toBeGreaterThan(0);
    const response = await send(dynamicPort, { headers: auth });
    expect(response.statusCode).toBe(200);
    expect(output).not.toContain(TOKEN);
  });

  it('treats empty or whitespace FAKE_BACKEND_PORT as unset default 8765 rather than 0', async () => {
    // 占位 127.0.0.1:8765（若本机已占用则同样触发 EADDRINUSE），确保空串不会误转为端口 0。
    // 立即销毁任何连入的探测/外部 TCP 连接并追踪活跃 socket，防止 blocker.close() 因外部连接挂起而超时。
    const blockerSockets = new Set<Socket>();
    const blocker = createServer((socket) => {
      blockerSockets.add(socket);
      socket.once('close', () => {
        blockerSockets.delete(socket);
      });
      socket.destroy();
    });
    try {
      await new Promise<void>((resolveBind, rejectBind) => {
        blocker.once('error', rejectBind);
        blocker.listen(8765, '127.0.0.1', () => {
          resolveBind();
        });
      });
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'EADDRINUSE') {
        throw error;
      }
    }

    try {
      for (const emptyValue of ['', '   ']) {
        const child = spawn(process.execPath, [SCRIPT], {
          env: {
            ...process.env,
            FAKE_BACKEND_PORT: emptyValue,
            FAKE_BACKEND_TOKEN: TOKEN,
          },
          stdio: ['ignore', 'pipe', 'pipe'],
        });
        children.push(child);
        let stdout = '';
        let stderr = '';
        child.stdout.on('data', (chunk: Buffer) => {
          stdout += chunk.toString('utf8');
        });
        child.stderr.on('data', (chunk: Buffer) => {
          stderr += chunk.toString('utf8');
        });
        const [code] = (await once(child, 'exit')) as [
          number | null,
          NodeJS.Signals | null,
        ];
        expect(code).not.toBe(0);
        expect(stdout).not.toContain('READY ');
        expect(stderr).toMatch(/EADDRINUSE.*8765/);
      }
    } finally {
      for (const socket of blockerSockets) {
        socket.destroy();
      }
      if (blocker.listening) {
        blocker.close();
        await once(blocker, 'close');
      }
    }
  });
});

describe('e2e/fake-shell.ts', () => {
  it('terminates the spawned child process when READY startup times out', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'ello-fake-shell-timeout-'));
    const scriptPath = join(dir, 'hang.mjs');
    await writeFile(
      scriptPath,
      "console.log('booting without ready'); setInterval(() => {}, 60_000);\n",
      'utf8',
    );
    let spawnedPid: number | undefined;
    try {
      await expect(
        startFakeShell(
          {},
          {
            scriptPath,
            readyTimeoutMs: 250,
            onSpawn: (pid) => {
              spawnedPid = pid;
            },
          },
        ),
      ).rejects.toThrow(/模拟服务启动超时/);
      expect(spawnedPid).toBeTypeOf('number');
      // 确认子进程已被同步清理并回收，不遗留孤儿进程。
      expect(() => {
        if (spawnedPid !== undefined) process.kill(spawnedPid, 0);
      }).toThrow();
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  });

  it('rejects cleanly when the child process exits before printing READY', async () => {
    await expect(
      startFakeShell({ FAKE_BACKEND_PORT: '99999' }),
    ).rejects.toThrow(/模拟服务提前退出/);
  });

  it('drains stdout after READY so heavy logging never blocks the child process', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'ello-fake-shell-drain-'));
    const scriptPath = join(dir, 'noisy.mjs');
    await writeFile(
      scriptPath,
      [
        "import { createServer } from 'node:http';",
        'const server = createServer((_req, res) => { res.statusCode = 200; res.end("ok"); });',
        "server.listen(0, '127.0.0.1', () => {",
        '  const addr = server.address();',
        '  const port = typeof addr === "object" && addr ? addr.port : 0;',
        '  console.log(`READY http://127.0.0.1:${port}`);',
        '  // 输出远超系统默认管道缓冲区的日志，验证父进程 stdout.resume() 正常排空。',
        '  const chunk = "x".repeat(8192) + "\\n";',
        '  for (let i = 0; i < 64; i += 1) process.stdout.write(chunk);',
        '});',
      ].join('\n'),
      'utf8',
    );
    const shell = await startFakeShell(
      {},
      { scriptPath, readyTimeoutMs: 5_000 },
    );
    try {
      const port = Number(new URL(shell.url).port);
      const response = await send(port, { path: '/' });
      expect(response.statusCode).toBe(200);
      expect(response.text).toBe('ok');
    } finally {
      await shell.stop();
      await rm(dir, { recursive: true, force: true });
    }
  });
});
