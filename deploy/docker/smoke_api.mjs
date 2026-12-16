#!/usr/bin/env node
/**
 * 在 smoke.sh 新建的容器上验收 Go `ello-server` + `ello` 镜像的
 * HTTP API、SSE、非 root 权限、数据卷持久化与进程生命周期（SIGTERM / SIGKILL）。
 */
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';

const containerId = process.argv[2];
if (!containerId) {
  throw new Error('Usage: node ./smoke_api.mjs <container_id>');
}

const apiToken = (process.env.ELLO_API_TOKEN ?? '').trim();
assert.ok(apiToken.length > 0, 'ELLO_API_TOKEN must be set in environment');

function docker(...args) {
  return execFileSync('docker', args, {
    encoding: 'utf8',
    timeout: 55_000,
    stdio: ['ignore', 'pipe', 'pipe'],
  }).trim();
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitUntil(label, probe, timeoutMs = 45_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const val = await probe();
    if (val) return val;
    await sleep(500);
  }
  throw new Error(`${label}超时`);
}

let activeCid = containerId;
let baseUrl = '';

async function apiJson(path, options = {}) {
  const headers = {
    Authorization: `Bearer ${apiToken}`,
    ...(options.body !== undefined ? { 'Content-Type': 'application/json' } : {}),
    ...(options.headers ?? {}),
  };
  const res = await fetch(`${baseUrl}${path}`, {
    method: options.method ?? 'GET',
    headers,
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    signal: AbortSignal.timeout(10_000),
  });
  const text = await res.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  return { status: res.status, ok: res.ok, data, text };
}

async function waitReady() {
  const mapping = docker('port', activeCid, '18421/tcp');
  const firstLine = mapping.split(/\r?\n/)[0]?.trim() ?? '';
  assert.ok(
    firstLine.startsWith('127.0.0.1:'),
    `Expected loopback-only publish, got: ${firstLine}`,
  );
  baseUrl = `http://${firstLine}`;

  const health = await waitUntil('健康检查', async () => {
    try {
      const res = await apiJson('/v1/health');
      if (res.status === 200 && res.data?.status === 'ok') {
        return res.data;
      }
    } catch {
      return null;
    }
    return null;
  });

  assert.equal(health.status, 'ok');
  assert.equal(health.db_ok, true);
  assert.equal(health.draining, false);
  assert.equal(health.api_schema_version, 2);
  return health;
}

async function verifyGlobalSSE() {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 5_000);
  try {
    const res = await fetch(`${baseUrl}/v1/events/stream`, {
      headers: {
        Authorization: `Bearer ${apiToken}`,
        Accept: 'text/event-stream',
      },
      signal: controller.signal,
    });
    assert.equal(res.status, 200, `Unexpected SSE status: ${res.status}`);
    const contentType = res.headers.get('content-type') ?? '';
    assert.match(contentType, /text\/event-stream/i);
  } finally {
    clearTimeout(timer);
    controller.abort();
  }
}

async function main() {
  await waitReady();

  // 1. 验证容器非 root、凭据文件权限与内置工具链
  assert.equal(docker('exec', activeCid, 'id', '-u'), '10001');
  assert.equal(docker('exec', activeCid, 'stat', '-c', '%a', '/data/api.token'), '600');
  docker(
    'exec',
    activeCid,
    'sh',
    '-ec',
    'ello-server version; ello version; git --version; bash --version; curl --version; rg --version; ! command -v claude',
  );
  console.log('非 root、0600 api.token、Go 二进制与基础工具链校验通过');

  // 2. 验证 Global SSE 流端点可用
  await verifyGlobalSSE();
  console.log('Global Delta SSE（/v1/events/stream）握手正常');

  // 3. 验证 Bot 与 Session 写入及容器内独立 ello CLI 回环访问
  const botRes = await apiJson('/v1/bots', {
    method: 'POST',
    body: {
      name: 'Docker Smoke Bot',
      default_harness_id: 'native',
      role: 'Container deployment verification',
    },
  });
  assert.equal(botRes.status, 201, `Create bot failed: ${botRes.status} ${botRes.text}`);
  const botId = botRes.data?.id;
  assert.ok(typeof botId === 'string' && botId.length > 0);

  const sessRes = await apiJson('/v1/sessions', {
    method: 'POST',
    body: {
      bot_id: botId,
      title: 'Docker 部署验收会话',
    },
  });
  assert.equal(sessRes.status, 201, `Create session failed: ${sessRes.status} ${sessRes.text}`);
  const sessionId = sessRes.data?.id;
  assert.ok(typeof sessionId === 'string' && sessionId.length > 0);

  const cliBotsRaw = docker(
    'exec',
    activeCid,
    'ello',
    '--base-url',
    'http://127.0.0.1:18421',
    '--data-dir',
    '/data',
    'bots',
    'list',
    '--json',
  );
  assert.ok(cliBotsRaw.includes(botId), 'ello CLI did not return created bot');
  console.log('Bot/Session 创建与容器内 ello CLI 回环查询通过');

  // 4. 验证 SIGTERM 优雅停机（退出码 0）与 compose 重建后卷数据持久化
  const stopBegin = Date.now();
  docker('stop', '-t', '40', activeCid);
  const stopCode = docker('inspect', '-f', '{{.State.ExitCode}}', activeCid);
  const stopSec = ((Date.now() - stopBegin) / 1000).toFixed(2);
  assert.equal(stopCode, '0', `Expected graceful exit 0, got ${stopCode}`);
  console.log(`SIGTERM 优雅退出正常：exit=${stopCode}，用时 ${stopSec}s`);

  docker('compose', 'down');
  docker('compose', 'up', '--no-build', '-d', '--wait');
  const nextCid = docker('compose', 'ps', '-q', 'ello');
  assert.notEqual(nextCid, activeCid);
  activeCid = nextCid;
  await waitReady();

  const persistedSession = await apiJson(`/v1/sessions/${sessionId}`);
  assert.equal(persistedSession.status, 200, `Persisted session missing: ${persistedSession.text}`);
  assert.equal(persistedSession.data?.id, sessionId);
  console.log('compose down/up 重建后 SQLite 数据卷完整保留');

  // 5. 验证 SIGKILL 强杀（退出码 137）后重启恢复
  docker('kill', activeCid);
  const killCode = docker('inspect', '-f', '{{.State.ExitCode}}', activeCid);
  assert.equal(killCode, '137', `Expected SIGKILL exit 137, got ${killCode}`);
  docker('start', activeCid);
  await waitReady();
  const afterKillSession = await apiJson(`/v1/sessions/${sessionId}`);
  assert.equal(afterKillSession.status, 200);
  console.log('SIGKILL（137）强杀重启后控制面与持久化会话恢复正常');
}

main().catch((err) => {
  console.error(err instanceof Error ? err.stack ?? err.message : String(err));
  process.exit(1);
});
