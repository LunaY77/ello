#!/usr/bin/env node
import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  chmodSync,
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { createServer } from 'node:net';
import { homedir } from 'node:os';
import { dirname, join, relative, resolve, sep } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(SCRIPT_DIR, '..', '..', '..', '..');
const PYTHON_DIR = resolve(REPO_ROOT, 'python');
const CLIENT_DIR = resolve(REPO_ROOT, 'client');
const APP_DIR = resolve(CLIENT_DIR, 'packages', 'app');
const DESKTOP_DIR = resolve(CLIENT_DIR, 'packages', 'desktop-electron');
const DAEMON_SCRIPT = resolve(SCRIPT_DIR, 'electron-daemon.mjs');

function sleep(ms) {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

function writeJsonAtomic(filePath, value) {
  mkdirSync(dirname(filePath), { recursive: true });
  const tmpPath = `${filePath}.tmp.${process.pid}`;
  writeFileSync(tmpPath, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o600 });
  renameSync(tmpPath, filePath);
}

function buildAugmentedPath() {
  const extra = [
    dirname(process.execPath),
    join(homedir(), '.local', 'bin'),
    '/opt/homebrew/bin',
    '/usr/local/bin',
    '/usr/bin',
    '/bin',
    '/usr/sbin',
    '/sbin',
  ];
  const current = (process.env.PATH ?? '').split(':').filter(Boolean);
  return [...new Set([...current, ...extra])].join(':');
}

function redactText(input, extraSecrets = []) {
  let out = String(input ?? '');
  out = out.replace(/Bearer\s+[A-Za-z0-9._~+/-]+=*/gi, 'Bearer ***');
  out = out.replace(/\bsk-[A-Za-z0-9_-]{8,}/g, 'sk-***');
  out = out.replace(/\bAIza[A-Za-z0-9_-]{12,}/g, 'AIza***');
  out = out.replace(/\brtok_[A-Za-z0-9_-]{8,}/g, 'rtok_***');
  for (const secret of extraSecrets) {
    if (typeof secret === 'string' && secret.length >= 6) {
      out = out.split(secret).join('***');
    }
  }
  return out;
}

function parseFlags(argv) {
  const flags = {};
  const rest = [];
  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (token === '--') {
      rest.push(...argv.slice(i + 1));
      break;
    }
    if (!token.startsWith('--')) {
      rest.push(token);
      continue;
    }
    const eqIdx = token.indexOf('=');
    if (eqIdx !== -1) {
      flags[token.slice(2, eqIdx)] = token.slice(eqIdx + 1);
      continue;
    }
    const key = token.slice(2);
    const next = argv[i + 1];
    if (next !== undefined && !next.startsWith('--')) {
      flags[key] = next;
      i += 1;
    } else {
      flags[key] = true;
    }
  }
  return { flags, rest };
}

function ensureRealDirectory(rawPath) {
  mkdirSync(rawPath, { recursive: true });
  return realpathSync(rawPath);
}

function validateIsolatedDirs(rawStateDir, rawEvidenceDir) {
  if (!rawStateDir || typeof rawStateDir !== 'string') {
    throw new Error('Missing --state-dir <path> (or ELLO_VERIFY_STATE_DIR)');
  }
  if (!rawEvidenceDir || typeof rawEvidenceDir !== 'string') {
    throw new Error('Missing --evidence-dir <path> (or ELLO_VERIFY_EVIDENCE_DIR)');
  }
  const stateDir = ensureRealDirectory(rawStateDir);
  const evidenceDir = ensureRealDirectory(rawEvidenceDir);
  const hostEllo = join(homedir(), '.ello');
  const hostElloReal = existsSync(hostEllo) ? realpathSync(hostEllo) : resolve(hostEllo);

  if (stateDir === evidenceDir) {
    throw new Error(`--state-dir and --evidence-dir must be separate directories: ${stateDir}`);
  }
  if (evidenceDir.startsWith(`${stateDir}${sep}`) || stateDir.startsWith(`${evidenceDir}${sep}`)) {
    throw new Error(
      `--state-dir (${stateDir}) and --evidence-dir (${evidenceDir}) must not nest inside each other`,
    );
  }
  for (const candidate of [stateDir, evidenceDir]) {
    if (
      candidate === hostElloReal ||
      candidate.startsWith(`${hostElloReal}${sep}`) ||
      hostElloReal.startsWith(`${candidate}${sep}`)
    ) {
      throw new Error(`Refusing directory overlapping host ~/.ello: ${candidate}`);
    }
  }
  return { stateDir, evidenceDir };
}

function snapshotDirectoryManifest(targetDir) {
  if (!existsSync(targetDir)) {
    return { exists: false, entries: [] };
  }
  const rootReal = realpathSync(targetDir);
  const entries = [];
  const walk = (dir) => {
    const names = readdirSync(dir).sort();
    for (const name of names) {
      const fullPath = join(dir, name);
      const relPath = relative(rootReal, fullPath);
      const lst = lstatSync(fullPath);
      if (lst.isSymbolicLink()) {
        entries.push({
          relPath,
          kind: 'symlink',
          size: lst.size,
          mtimeMs: Math.trunc(lst.mtimeMs),
        });
      } else if (lst.isDirectory()) {
        walk(fullPath);
      } else if (lst.isFile()) {
        const digest = createHash('sha256').update(readFileSync(fullPath)).digest('hex');
        entries.push({
          relPath,
          kind: 'file',
          size: lst.size,
          mtimeMs: Math.trunc(lst.mtimeMs),
          sha256: digest,
        });
      }
    }
  };
  walk(rootReal);
  return { exists: true, entries };
}

function compareManifests(baseline, current) {
  if (baseline.exists !== current.exists) {
    return {
      equal: false,
      reason: `exists changed from ${String(baseline.exists)} to ${String(current.exists)}`,
    };
  }
  const baseMap = new Map(baseline.entries.map((entry) => [entry.relPath, entry]));
  const currMap = new Map(current.entries.map((entry) => [entry.relPath, entry]));
  const added = [];
  const removed = [];
  const modified = [];

  for (const [relPath, entry] of currMap.entries()) {
    const prev = baseMap.get(relPath);
    if (!prev) {
      added.push(relPath);
    } else if (
      prev.kind !== entry.kind ||
      prev.size !== entry.size ||
      prev.sha256 !== entry.sha256
    ) {
      modified.push(relPath);
    }
  }
  for (const relPath of baseMap.keys()) {
    if (!currMap.has(relPath)) {
      removed.push(relPath);
    }
  }
  const equal = added.length === 0 && removed.length === 0 && modified.length === 0;
  return { equal, added, removed, modified };
}

async function allocateFreePorts(count, forbidden = new Set([8765])) {
  const servers = [];
  const ports = [];
  try {
    while (ports.length < count) {
      const server = createServer();
      const port = await new Promise((resolvePort, rejectPort) => {
        server.once('error', rejectPort);
        server.listen(0, '127.0.0.1', () => {
          const address = server.address();
          if (!address || typeof address === 'string') {
            rejectPort(new Error('Failed to bind loopback ephemeral port'));
            return;
          }
          resolvePort(address.port);
        });
      });
      servers.push(server);
      if (!forbidden.has(port) && !ports.includes(port)) {
        ports.push(port);
      }
    }
  } finally {
    await Promise.all(
      servers.map(
        (srv) =>
          new Promise((done) => {
            srv.close(() => done());
          }),
      ),
    );
  }
  return ports;
}

function runSyncOrThrow(cmd, args, options = {}) {
  const res = spawnSync(cmd, args, {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath(), ...(options.env ?? {}) },
    cwd: options.cwd ?? REPO_ROOT,
    stdio: options.stdio ?? 'pipe',
  });
  if (res.status !== 0) {
    throw new Error(
      `Command failed (${cmd} ${args.join(' ')}): exit=${String(res.status)}\n${res.stderr ?? ''}\n${res.stdout ?? ''}`,
    );
  }
  return res;
}

function findEnvLiveFile() {
  const localEnvLive = resolve(REPO_ROOT, '.env.live');
  if (existsSync(localEnvLive)) return localEnvLive;
  const gitCommon = spawnSync('git', ['-C', REPO_ROOT, 'rev-parse', '--git-common-dir'], {
    encoding: 'utf8',
  });
  if (gitCommon.status === 0) {
    const rawCommon = gitCommon.stdout.trim();
    const absCommon = rawCommon.startsWith('/') ? rawCommon : resolve(REPO_ROOT, rawCommon);
    const mainEnvLive = resolve(absCommon, '..', '.env.live');
    if (existsSync(mainEnvLive)) return mainEnvLive;
  }
  return null;
}

function parseDotEnvFile(filePath) {
  const result = {};
  const content = readFileSync(filePath, 'utf8');
  for (const rawLine of content.split(/\r?\n/)) {
    let line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    if (line.startsWith('export ')) line = line.slice(7).trim();
    const eq = line.indexOf('=');
    if (eq === -1) continue;
    const key = line.slice(0, eq).trim();
    let val = line.slice(eq + 1).trim();
    if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
      val = val.slice(1, -1);
    }
    result[key] = val;
  }
  return result;
}

function buildConfigToml(apiPort) {
  const hostModelsJson = join(homedir(), '.ello', 'models.json');
  const lines = [
    '[api]',
    'host = "127.0.0.1"',
    `port = ${apiPort}`,
    '',
    '[security]',
    'allow_full_access = true',
    '',
  ];
  const extraEnv = {};

  if (existsSync(hostModelsJson)) {
    const realModelsJson = realpathSync(hostModelsJson);
    lines.push('[models]', 'source = "file"', `file = ${JSON.stringify(realModelsJson)}`, '');
    return { toml: `${lines.join('\n')}\n`, extraEnv, modelsSource: 'host_models_json' };
  }

  const envLivePath = findEnvLiveFile();
  const envLive = envLivePath ? parseDotEnvFile(envLivePath) : {};
  const liveBaseUrl = process.env.ELLO_LIVE_BASE_URL ?? envLive.ELLO_LIVE_BASE_URL;
  const liveModel = process.env.ELLO_LIVE_MODEL ?? envLive.ELLO_LIVE_MODEL;
  const liveKey = process.env.ELLO_LIVE_API_KEY ?? envLive.ELLO_LIVE_API_KEY;

  if (liveBaseUrl && liveModel && liveKey) {
    extraEnv.ELLO_VERIFY_NATIVE_API_KEY = liveKey;
    lines.push(
      '[models.roles]',
      'primary = "live"',
      '',
      '[models.profiles.live]',
      `api_model = ${JSON.stringify(liveModel)}`,
      `base_url = ${JSON.stringify(liveBaseUrl)}`,
      'api_key_env = "ELLO_VERIFY_NATIVE_API_KEY"',
      'context_window = 128000',
      '',
    );
    return { toml: `${lines.join('\n')}\n`, extraEnv, modelsSource: 'env_live' };
  }

  extraEnv.ELLO_SMOKE_DUMMY_KEY = 'verify-ello-no-native-key';
  lines.push(
    '[models.roles]',
    'primary = "smoke"',
    '',
    '[models.profiles.smoke]',
    'api_model = "smoke-noop"',
    'base_url = "http://127.0.0.1:9/v1"',
    'api_key_env = "ELLO_SMOKE_DUMMY_KEY"',
    'context_window = 128000',
    '',
  );
  return { toml: `${lines.join('\n')}\n`, extraEnv, modelsSource: 'smoke_fallback' };
}

function initSampleGitRepo(sampleRepoDir) {
  mkdirSync(join(sampleRepoDir, 'src'), { recursive: true });
  writeFileSync(join(sampleRepoDir, 'README.md'), '# Sample Repo\n\nVerification fixture repository.\n', 'utf8');
  writeFileSync(
    join(sampleRepoDir, 'src', 'notes.txt'),
    'line 1: alpha\nline 2: beta\nline 3: gamma\n',
    'utf8',
  );
  if (!existsSync(join(sampleRepoDir, '.git'))) {
    runSyncOrThrow('git', ['init', '-b', 'main'], { cwd: sampleRepoDir });
    runSyncOrThrow('git', ['config', 'user.name', 'Ello Verifier'], { cwd: sampleRepoDir });
    runSyncOrThrow('git', ['config', 'user.email', 'verifier@ello.local'], { cwd: sampleRepoDir });
    runSyncOrThrow('git', ['add', '.'], { cwd: sampleRepoDir });
    runSyncOrThrow('git', ['commit', '-m', 'chore: seed verification fixture'], {
      cwd: sampleRepoDir,
    });
  }
}

function ensureWorktreeDependenciesAndBuild(skipBuild) {
  if (!existsSync(resolve(PYTHON_DIR, '.venv'))) {
    runSyncOrThrow('uv', ['sync', '--locked', '--quiet'], { cwd: PYTHON_DIR });
  }
  if (!existsSync(resolve(CLIENT_DIR, 'node_modules'))) {
    runSyncOrThrow('pnpm', ['--dir', CLIENT_DIR, 'install', '--frozen-lockfile', '--prefer-offline']);
  }
  const desktopEntry = resolve(DESKTOP_DIR, 'dist', 'entry.js');
  const preloadEntry = resolve(DESKTOP_DIR, 'dist', 'preload-entry.cjs');
  const distHtml = resolve(APP_DIR, 'dist', 'index.html');
  if (skipBuild && existsSync(desktopEntry) && existsSync(preloadEntry) && existsSync(distHtml)) {
    return;
  }
  runSyncOrThrow('pnpm', ['--dir', CLIENT_DIR, '--filter', '@ello/desktop-electron', 'build']);
  runSyncOrThrow('pnpm', ['--dir', CLIENT_DIR, '--filter', '@ello/app', 'build']);
}

function isPidAlive(pid) {
  if (!Number.isInteger(pid) || pid <= 1) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

function readProcessCommand(pid) {
  if (!Number.isInteger(pid) || pid <= 1) return '';
  const res = spawnSync('ps', ['-p', String(pid), '-o', 'command='], { encoding: 'utf8' });
  return res.status === 0 ? res.stdout.trim() : '';
}

function listPortListeners(port) {
  const res = spawnSync('lsof', ['-nP', `-iTCP:${port}`, '-sTCP:LISTEN', '-Fp'], {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath() },
  });
  if (res.status !== 0 || !res.stdout) return [];
  const pids = [];
  for (const line of res.stdout.split(/\r?\n/)) {
    if (line.startsWith('p')) {
      const parsed = Number(line.slice(1));
      if (Number.isInteger(parsed) && parsed > 1) {
        pids.push(parsed);
      }
    }
  }
  return [...new Set(pids)];
}

async function apiRequest(apiPort, token, pathName, options = {}) {
  const url = `http://127.0.0.1:${apiPort}${pathName}`;
  const headers = {
    Authorization: `Bearer ${token}`,
    ...(options.body !== undefined ? { 'Content-Type': 'application/json' } : {}),
    ...(options.headers ?? {}),
  };
  const res = await fetch(url, {
    method: options.method ?? 'GET',
    headers,
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try {
    json = text ? JSON.parse(text) : null;
  } catch {}
  return { status: res.status, ok: res.ok, json, text };
}

function querySqliteReadOnly(dbPath, sql) {
  if (!existsSync(dbPath)) {
    throw new Error(`SQLite DB not found: ${dbPath}`);
  }
  const res = spawnSync('sqlite3', ['-readonly', '-json', dbPath, sql], {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath() },
  });
  if (res.status !== 0) {
    throw new Error(`sqlite3 query failed: ${res.stderr}`);
  }
  const trimmed = res.stdout.trim();
  return trimmed ? JSON.parse(trimmed) : [];
}

function readTelemetrySummary(telemetryFile) {
  if (!existsSync(telemetryFile)) {
    return {
      totalEvents: 0,
      consoleErrors: [],
      pageErrors: [],
      mainProcessErrors: [],
      requestFailures: [],
    };
  }
  const lines = readFileSync(telemetryFile, 'utf8')
    .split(/\r?\n/)
    .filter(Boolean);
  const consoleErrors = [];
  const pageErrors = [];
  const mainProcessErrors = [];
  const requestFailures = [];

  for (const line of lines) {
    try {
      const item = JSON.parse(line);
      const isWorkbenchPage = !item.pageUrl || item.pageUrl.startsWith('file://');
      if (item.kind === 'console_error' && isWorkbenchPage) {
        consoleErrors.push(item);
      } else if (item.kind === 'page_error' && isWorkbenchPage) {
        pageErrors.push(item);
      } else if (item.kind === 'main_process_error') {
        mainProcessErrors.push(item);
      } else if (item.kind === 'request_failed' && isWorkbenchPage) {
        requestFailures.push(item);
      }
    } catch {}
  }

  return {
    totalEvents: lines.length,
    consoleErrors,
    pageErrors,
    mainProcessErrors,
    requestFailures,
  };
}

function summarizeJournalValue(value) {
  if (typeof value === 'string' && value.startsWith('data:image/')) {
    const digest = createHash('sha256').update(value).digest('hex').slice(0, 16);
    return `${value.slice(0, 36)}...[len=${value.length},sha256=${digest}]`;
  }
  if (Array.isArray(value)) {
    return value.map(summarizeJournalValue);
  }
  if (value && typeof value === 'object') {
    const out = {};
    for (const [k, v] of Object.entries(value)) {
      out[k] = summarizeJournalValue(v);
    }
    return out;
  }
  return value;
}

function readSessionJournalRecords(elloHome, sessionId) {
  const journalPath = join(elloHome, 'sessions', `${sessionId}.v4.jsonl`);
  if (!existsSync(journalPath)) {
    throw new Error(`SessionJournal file not found: ${journalPath}`);
  }
  const rawLines = readFileSync(journalPath, 'utf8')
    .split(/\r?\n/)
    .filter(Boolean);
  return {
    journalPath,
    lineCount: rawLines.length,
    records: rawLines.map((line) => summarizeJournalValue(JSON.parse(line))),
  };
}

function loadPlaywright() {
  const appRequire = createRequire(resolve(APP_DIR, 'package.json'));
  return appRequire('@playwright/test');
}

async function connectWorkbenchOverCdp(state) {
  const playwright = loadPlaywright();
  const browser = await playwright.chromium.connectOverCDP(state.cdpEndpoint);
  let workbenchPage = null;
  for (const context of browser.contexts()) {
    for (const candidate of context.pages()) {
      const isDesktop = await candidate
        .evaluate(() => Boolean(window.elloDesktop && window.elloDesktop.isElectron === true))
        .catch(() => false);
      if (isDesktop || candidate.url().startsWith('file://')) {
        workbenchPage = candidate;
        break;
      }
    }
    if (workbenchPage) break;
  }
  if (!workbenchPage) {
    await browser.close();
    throw new Error(`No Electron workbench page found via CDP at ${state.cdpEndpoint}`);
  }
  return { playwright, browser, page: workbenchPage };
}

function loadStateOrThrow(rawStateDir) {
  if (!rawStateDir || typeof rawStateDir !== 'string') {
    throw new Error('Missing --state-dir <path> (or ELLO_VERIFY_STATE_DIR)');
  }
  const stateFile = join(resolve(rawStateDir), 'state.json');
  if (!existsSync(stateFile)) {
    throw new Error(`State file not found: ${stateFile}`);
  }
  return JSON.parse(readFileSync(stateFile, 'utf8'));
}

async function killTargetGracefully(target, expectedSubstrings = []) {
  const { pid, isProcessGroup = false } = target;
  if (!Number.isInteger(pid) || pid <= 1) return false;
  if (!isPidAlive(pid)) return false;

  if (expectedSubstrings.length > 0) {
    const cmd = readProcessCommand(pid);
    if (cmd && !expectedSubstrings.some((needle) => cmd.includes(needle))) {
      return false;
    }
  }

  const signalTarget = isProcessGroup ? -pid : pid;
  try {
    process.kill(signalTarget, 'SIGTERM');
  } catch {
    try {
      process.kill(pid, 'SIGTERM');
    } catch {}
  }

  const deadline = Date.now() + 5_000;
  while (Date.now() < deadline) {
    if (!isPidAlive(pid)) return true;
    await sleep(100);
  }

  try {
    process.kill(signalTarget, 'SIGKILL');
  } catch {
    try {
      process.kill(pid, 'SIGKILL');
    } catch {}
  }
  await sleep(150);
  return !isPidAlive(pid);
}

async function cmdLaunch(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const rawEvidenceDir = flags['evidence-dir'] ?? process.env.ELLO_VERIFY_EVIDENCE_DIR;
  const skipBuild = Boolean(flags['skip-build']);
  const autoConnect = !flags['stay-on-connect-screen'];

  const { stateDir, evidenceDir } = validateIsolatedDirs(rawStateDir, rawEvidenceDir);
  const existingStateFile = join(stateDir, 'state.json');
  if (existsSync(existingStateFile)) {
    const prev = JSON.parse(readFileSync(existingStateFile, 'utf8'));
    const tokenFile = join(prev.elloHome, 'run', 'api.token');
    if (isPidAlive(prev.servePid) && isPidAlive(prev.electronPid) && existsSync(tokenFile)) {
      const token = readFileSync(tokenFile, 'utf8').trim();
      const health = await apiRequest(prev.apiPort, token, '/v1/health').catch(() => null);
      if (health && health.ok && health.json?.db_ok === true) {
        process.stdout.write(`${JSON.stringify({ reused: true, ...prev }, null, 2)}\n`);
        return;
      }
    }
    await cmdCleanup({ 'state-dir': stateDir, 'evidence-dir': evidenceDir, 'preserve-state-root': true });
    ensureRealDirectory(stateDir);
  }

  mkdirSync(join(evidenceDir, 'screenshots'), { recursive: true });
  mkdirSync(join(evidenceDir, 'logs'), { recursive: true });

  const baselineFile = join(stateDir, 'home-ello-baseline.json');
  writeJsonAtomic(baselineFile, snapshotDirectoryManifest(join(homedir(), '.ello')));

  ensureWorktreeDependenciesAndBuild(skipBuild);

  const elloHome = ensureRealDirectory(join(stateDir, 'ello-home'));
  chmodSync(elloHome, 0o700);
  const userDataDir = ensureRealDirectory(join(stateDir, 'electron-user-data'));
  const cacheBase = ensureRealDirectory(join(homedir(), '.cache'));
  const sampleRepoRoot = realpathSync(mkdtempSync(join(cacheBase, 'ello-verify-repo-')));
  const sampleRepoDir = ensureRealDirectory(join(sampleRepoRoot, 'sample-repo'));
  initSampleGitRepo(sampleRepoDir);

  const [apiPort, cdpPort] = await allocateFreePorts(2, new Set([8765]));
  const { toml, extraEnv, modelsSource } = buildConfigToml(apiPort);
  const configTomlPath = join(elloHome, 'config.toml');
  writeFileSync(configTomlPath, toml, { mode: 0o600 });

  const uvCacheRes = spawnSync('uv', ['cache', 'dir'], {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath() },
  });
  const uvPythonRes = spawnSync('uv', ['python', 'dir'], {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath() },
  });

  const serveLogPath = join(stateDir, 'ello-serve.log');
  const serveLogFd = openSync(serveLogPath, 'a');
  const serveEnv = {
    ...process.env,
    PATH: buildAugmentedPath(),
    ELLO_HOME: elloHome,
    ELLO_API__HOST: '127.0.0.1',
    ELLO_API__PORT: String(apiPort),
    ELLO_SECURITY__ALLOW_FULL_ACCESS: 'true',
    ANTHROPIC_MODEL: 'zai/glm-5.4[1m]',
    ...extraEnv,
  };
  delete serveEnv.ELLO_API_TOKEN;
  if (uvCacheRes.status === 0 && uvCacheRes.stdout.trim()) {
    serveEnv.UV_CACHE_DIR = uvCacheRes.stdout.trim();
  }
  if (uvPythonRes.status === 0 && uvPythonRes.stdout.trim()) {
    serveEnv.UV_PYTHON_INSTALL_DIR = uvPythonRes.stdout.trim();
  }

  const serveProc = spawn('uv', ['run', '--directory', PYTHON_DIR, 'ello', 'serve'], {
    cwd: stateDir,
    env: serveEnv,
    detached: true,
    stdio: ['ignore', serveLogFd, serveLogFd],
  });
  serveProc.unref();
  const servePid = serveProc.pid;
  if (!servePid) {
    throw new Error('Failed to spawn ello serve');
  }

  const tokenFile = join(elloHome, 'run', 'api.token');
  let apiToken = '';
  let serveReady = false;
  const serveDeadline = Date.now() + 45_000;
  while (Date.now() < serveDeadline) {
    if (!isPidAlive(servePid)) {
      const rawLog = existsSync(serveLogPath) ? readFileSync(serveLogPath, 'utf8') : '';
      throw new Error(`ello serve exited early:\n${redactText(rawLog, Object.values(extraEnv))}`);
    }
    if (existsSync(tokenFile)) {
      apiToken = readFileSync(tokenFile, 'utf8').trim();
      if (apiToken) {
        const health = await apiRequest(apiPort, apiToken, '/v1/health').catch(() => null);
        if (
          health &&
          health.status === 200 &&
          health.json?.status === 'ok' &&
          health.json?.db_ok === true &&
          health.json?.draining === false
        ) {
          serveReady = true;
          break;
        }
      }
    }
    await sleep(250);
  }
  if (!serveReady) {
    await killTargetGracefully({ pid: servePid, isProcessGroup: true });
    const rawLog = existsSync(serveLogPath) ? readFileSync(serveLogPath, 'utf8') : '';
    throw new Error(`Timed out waiting for ello serve on port ${apiPort}:\n${redactText(rawLog)}`);
  }

  let hostBridgeTicket = '';
  const ticketRes = await apiRequest(apiPort, apiToken, '/v1/auth/stream-ticket', {
    method: 'POST',
  }).catch(() => null);
  if (ticketRes?.ok && typeof ticketRes.json?.ticket === 'string') {
    hostBridgeTicket = ticketRes.json.ticket;
  }

  const telemetryFile = join(stateDir, 'telemetry.jsonl');
  writeFileSync(telemetryFile, '', { mode: 0o600 });
  const daemonReadyFile = join(stateDir, 'daemon-ready.json');
  const daemonConfigFile = join(stateDir, 'daemon-config.json');
  const initialScreenshotPath = join(evidenceDir, 'screenshots', 'launch-ready.png');

  writeJsonAtomic(daemonConfigFile, {
    repoRoot: REPO_ROOT,
    stateDir,
    elloHome,
    userDataDir,
    apiPort,
    cdpPort,
    hostBridgeUrl: `ws://127.0.0.1:${apiPort}/v1/hosts/bridge`,
    hostBridgeTicket,
    autoConnect,
    readyFile: daemonReadyFile,
    telemetryFile,
    initialScreenshotPath,
  });

  const daemonLogPath = join(stateDir, 'electron-daemon.log');
  const daemonLogFd = openSync(daemonLogPath, 'a');
  const daemonProc = spawn(process.execPath, [DAEMON_SCRIPT, daemonConfigFile], {
    cwd: stateDir,
    env: { ...process.env, PATH: buildAugmentedPath() },
    detached: true,
    stdio: ['ignore', daemonLogFd, daemonLogFd],
  });
  daemonProc.unref();
  const daemonPid = daemonProc.pid;
  if (!daemonPid) {
    await killTargetGracefully({ pid: servePid, isProcessGroup: true });
    throw new Error('Failed to spawn electron-daemon.mjs');
  }

  let daemonReady = null;
  const daemonDeadline = Date.now() + 45_000;
  while (Date.now() < daemonDeadline) {
    if (!isPidAlive(daemonPid)) {
      await killTargetGracefully({ pid: servePid, isProcessGroup: true });
      const daemonLog = existsSync(daemonLogPath) ? readFileSync(daemonLogPath, 'utf8') : '';
      throw new Error(`electron-daemon exited early:\n${redactText(daemonLog)}`);
    }
    if (existsSync(daemonReadyFile)) {
      daemonReady = JSON.parse(readFileSync(daemonReadyFile, 'utf8'));
      break;
    }
    await sleep(250);
  }
  if (!daemonReady) {
    await killTargetGracefully({ pid: daemonPid, isProcessGroup: true });
    await killTargetGracefully({ pid: servePid, isProcessGroup: true });
    const daemonLog = existsSync(daemonLogPath) ? readFileSync(daemonLogPath, 'utf8') : '';
    throw new Error(`Timed out waiting for Electron 40 readiness:\n${redactText(daemonLog)}`);
  }

  let lockHolderPid = null;
  const lockFile = join(elloHome, 'run', 'serve.lock');
  if (existsSync(lockFile)) {
    try {
      lockHolderPid = JSON.parse(readFileSync(lockFile, 'utf8')).pid ?? null;
    } catch {}
  }

  const state = {
    repoRoot: REPO_ROOT,
    stateDir,
    evidenceDir,
    elloHome,
    userDataDir,
    sampleRepoRoot,
    sampleRepoDir,
    apiPort,
    cdpPort,
    cdpEndpoint: daemonReady.cdpEndpoint,
    servePid,
    servePgid: servePid,
    serveLockPid: lockHolderPid,
    daemonPid,
    daemonPgid: daemonPid,
    electronPid: daemonReady.electronPid,
    modelsSource,
    initialScreenshotPath,
    telemetryFile,
    serveLogPath,
    daemonLogPath,
    baselineFile,
    startedAt: new Date().toISOString(),
  };

  writeJsonAtomic(existingStateFile, state);
  process.stdout.write(`${JSON.stringify(state, null, 2)}\n`);
}

async function cmdDoctor(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const state = loadStateOrThrow(rawStateDir);
  const checks = {};
  const failures = [];

  const recordCheck = (name, ok, detail) => {
    checks[name] = { ok, ...detail };
    if (!ok) failures.push(name);
  };

  const serveAlive = isPidAlive(state.servePid);
  const daemonAlive = isPidAlive(state.daemonPid);
  const electronAlive = isPidAlive(state.electronPid);
  const lockFile = join(state.elloHome, 'run', 'serve.lock');
  let lockPid = null;
  if (existsSync(lockFile)) {
    try {
      lockPid = JSON.parse(readFileSync(lockFile, 'utf8')).pid ?? null;
    } catch {}
  }
  const apiListeners = listPortListeners(state.apiPort);
  const electronCmd = readProcessCommand(state.electronPid);
  const electronOwned = electronCmd.includes(`--user-data-dir=${state.userDataDir}`);
  const portOwned =
    apiListeners.length > 0 &&
    (apiListeners.includes(state.servePid) || (lockPid !== null && apiListeners.includes(lockPid)));

  recordCheck('process_and_port_ownership', serveAlive && daemonAlive && electronAlive && electronOwned && portOwned, {
    servePid: state.servePid,
    serveAlive,
    serveLockPid: lockPid,
    apiPort: state.apiPort,
    apiListeners,
    portOwned,
    daemonPid: state.daemonPid,
    daemonAlive,
    electronPid: state.electronPid,
    electronAlive,
    electronOwned,
  });

  const tokenFile = join(state.elloHome, 'run', 'api.token');
  const apiToken = existsSync(tokenFile) ? readFileSync(tokenFile, 'utf8').trim() : '';
  const healthRes = apiToken
    ? await apiRequest(state.apiPort, apiToken, '/v1/health').catch((err) => ({
        status: 0,
        ok: false,
        json: null,
        error: String(err),
      }))
    : { status: 0, ok: false, json: null, error: 'Missing api.token' };

  recordCheck(
    'health_200',
    healthRes.status === 200 &&
      healthRes.json?.status === 'ok' &&
      healthRes.json?.db_ok === true &&
      healthRes.json?.draining === false &&
      healthRes.json?.api_schema_version === 2,
    {
      httpStatus: healthRes.status,
      health: healthRes.json,
    },
  );

  const dbPath = join(state.elloHome, 'ello.db');
  let dbDetail = {};
  let dbOk = false;
  try {
    const versions = querySqliteReadOnly(dbPath, 'SELECT version_num FROM alembic_version;');
    const tables = querySqliteReadOnly(
      dbPath,
      "SELECT COUNT(*) AS count FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%';",
    );
    const fkViolations = querySqliteReadOnly(dbPath, 'PRAGMA foreign_key_check;');
    const tableCount = Number(tables[0]?.count ?? 0);
    const versionNum = versions[0]?.version_num ?? null;
    dbOk = Boolean(versionNum) && tableCount >= 36 && fkViolations.length === 0;
    dbDetail = { dbPath, versionNum, tableCount, fkViolationCount: fkViolations.length };
  } catch (err) {
    dbDetail = { dbPath, error: String(err) };
  }
  recordCheck('sqlite_migrations', dbOk, dbDetail);

  let rendererDetail = {};
  let rendererOk = false;
  const telemetry = readTelemetrySummary(state.telemetryFile);
  try {
    const { browser, page } = await connectWorkbenchOverCdp(state);
    try {
      const bridge = await page.evaluate(async () => {
        const desktop = window.elloDesktop;
        const hasToken =
          desktop && typeof desktop.proxyHasToken === 'function'
            ? await desktop.proxyHasToken('local')
            : false;
        const statusEl = document.querySelector('[data-testid="status-connection"]');
        return {
          url: window.location.href,
          isElectron: Boolean(desktop && desktop.isElectron === true),
          hasLocalToken: hasToken,
          statusText: statusEl ? (statusEl.textContent ?? '').trim() : '',
        };
      });
      rendererOk =
        bridge.url.startsWith('file://') &&
        bridge.isElectron &&
        bridge.hasLocalToken &&
        /在线|Online|运行中|running/i.test(bridge.statusText) &&
        telemetry.consoleErrors.length === 0 &&
        telemetry.pageErrors.length === 0 &&
        telemetry.mainProcessErrors.length === 0;
      rendererDetail = {
        ...bridge,
        consoleErrors: telemetry.consoleErrors.length,
        pageErrors: telemetry.pageErrors.length,
        mainProcessErrors: telemetry.mainProcessErrors.length,
        requestFailures: telemetry.requestFailures.length,
      };
    } finally {
      await browser.close();
    }
  } catch (err) {
    rendererDetail = {
      error: String(err),
      consoleErrors: telemetry.consoleErrors.length,
      pageErrors: telemetry.pageErrors.length,
      mainProcessErrors: telemetry.mainProcessErrors.length,
    };
  }
  recordCheck('electron_renderer_and_zero_errors', rendererOk, rendererDetail);

  const probeRes = apiToken
    ? await apiRequest(state.apiPort, apiToken, '/v1/harnesses/probe', {
        method: 'POST',
        body: { harness_ids: ['claude', 'agy', 'native'] },
      }).catch((err) => ({ status: 0, ok: false, json: null, error: String(err) }))
    : { status: 0, ok: false, json: null, error: 'Missing api.token' };

  const probeItems = Array.isArray(probeRes.json?.items) ? probeRes.json.items : [];
  const byId = Object.fromEntries(probeItems.map((item) => [item.harness_id, item]));
  const claudeItem = byId.claude ?? null;
  const agyItem = byId.agy ?? null;
  const nativeItem = byId.native ?? null;

  const claudeHasZaiModel = Boolean(
    claudeItem?.models?.some((model) => (model.model_id ?? model.id) === 'zai/glm-5.4[1m]'),
  );
  const claudeOk = Boolean(claudeItem?.installed && claudeItem?.healthy && claudeHasZaiModel);
  const agyOk = Boolean(agyItem?.installed && agyItem?.healthy);
  const nativeOk = Boolean(
    nativeItem?.installed && nativeItem?.healthy && (nativeItem?.models?.length ?? 0) > 0,
  );

  recordCheck('engines_auth_ready', claudeOk && agyOk && nativeOk, {
    claude: {
      installed: claudeItem?.installed ?? false,
      healthy: claudeItem?.healthy ?? false,
      authMode: claudeItem?.auth_mode ?? null,
      cliVersion: claudeItem?.cli_version ?? null,
      hasZaiGlm54_1m: claudeHasZaiModel,
      message: claudeItem?.message ?? null,
    },
    agy: {
      installed: agyItem?.installed ?? false,
      healthy: agyItem?.healthy ?? false,
      authMode: agyItem?.auth_mode ?? null,
      cliVersion: agyItem?.cli_version ?? null,
      message: agyItem?.message ?? null,
    },
    native: {
      installed: nativeItem?.installed ?? false,
      healthy: nativeItem?.healthy ?? false,
      authMode: nativeItem?.auth_mode ?? null,
      modelCount: nativeItem?.models?.length ?? 0,
      message: nativeItem?.message ?? null,
    },
  });

  if (existsSync(state.baselineFile)) {
    const baseline = JSON.parse(readFileSync(state.baselineFile, 'utf8'));
    const current = snapshotDirectoryManifest(join(homedir(), '.ello'));
    const diff = compareManifests(baseline, current);
    recordCheck('host_home_ello_untouched', diff.equal, diff);
  }

  const report = {
    ok: failures.length === 0,
    checkedAt: new Date().toISOString(),
    stateDir: state.stateDir,
    evidenceDir: state.evidenceDir,
    failures,
    checks,
  };

  const doctorPath = join(state.evidenceDir, 'doctor.json');
  writeJsonAtomic(doctorPath, report);
  process.stdout.write(`${JSON.stringify(report, null, 2)}\n`);
  if (!report.ok) {
    process.exit(1);
  }
}

async function cmdScreenshot(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const state = loadStateOrThrow(rawStateDir);
  const slug = typeof flags.name === 'string' && flags.name.trim() ? flags.name.trim() : 'capture';
  const browserTabId = typeof flags['browser-tab-id'] === 'string' ? flags['browser-tab-id'] : null;

  mkdirSync(join(state.evidenceDir, 'screenshots'), { recursive: true });
  const mainPath = join(state.evidenceDir, 'screenshots', `${slug}.png`);
  const { browser, page } = await connectWorkbenchOverCdp(state);
  const result = { screenshotPath: mainPath, webviewScreenshotPath: null };
  try {
    await page.screenshot({ path: mainPath, animations: 'disabled' });
    if (browserTabId) {
      const captured = await page.evaluate(
        (tabId) => window.elloDesktop?.captureBrowserScreenshot?.(tabId) ?? null,
        browserTabId,
      );
      if (captured?.dataBase64) {
        const webviewPath = join(state.evidenceDir, 'screenshots', `${slug}-webview.png`);
        writeFileSync(webviewPath, Buffer.from(captured.dataBase64, 'base64'));
        result.webviewScreenshotPath = webviewPath;
      }
    }
  } finally {
    await browser.close();
  }
  process.stdout.write(`${JSON.stringify(result, null, 2)}\n`);
}

async function cmdInspect(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const state = loadStateOrThrow(rawStateDir);
  const dbPath = join(state.elloHome, 'ello.db');

  const snapshot = {
    inspectedAt: new Date().toISOString(),
    bots: querySqliteReadOnly(
      dbPath,
      'SELECT id, handle, display_name, default_harness_id, default_model, default_permission_mode, tools_config_json, allowed_skills_json, soul_revision FROM bots ORDER BY created_at ASC;',
    ),
    sessions: querySqliteReadOnly(
      dbPath,
      'SELECT id, session_kind, bot_id, worktree_id, harness_id, pending_harness_switch, forked_from_session_id, model_override, latest_seq, context_tokens, context_breakdown_json FROM sessions ORDER BY created_at ASC;',
    ),
    runs: querySqliteReadOnly(
      dbPath,
      'SELECT id, session_id, bot_id, harness_id, status, trigger_kind, usage_json, error_code, error_message, created_at, ended_at FROM runs ORDER BY created_at ASC;',
    ),
    botMessages: querySqliteReadOnly(
      dbPath,
      'SELECT id, from_bot_id, to_bot_id, thread_id, reply_to_msg_id, kind, status, payload_json, created_at FROM bot_messages ORDER BY created_at ASC;',
    ),
    workItems: querySqliteReadOnly(
      dbPath,
      'SELECT id, parent_item_id, owner_bot_id, origin_bot_id, session_id, title, status, priority, waiting_note, updated_at FROM work_items ORDER BY created_at ASC;',
    ),
  };

  if (typeof flags.sql === 'string' && flags.sql.trim()) {
    snapshot.customQuery = querySqliteReadOnly(dbPath, flags.sql);
  }

  if (typeof flags.session === 'string' && flags.session.trim()) {
    const sid = flags.session.trim();
    snapshot.sessionNodes = querySqliteReadOnly(
      dbPath,
      `SELECT node_id, seq, kind, role, run_id, git_checkpoint_ref, has_file_changes, has_images, is_on_active_branch FROM session_nodes WHERE session_id = '${sid.replace(/'/g, "''")}' ORDER BY seq ASC;`,
    );
    snapshot.sessionJournal = readSessionJournalRecords(state.elloHome, sid);
  }

  if (typeof flags.out === 'string' && flags.out.trim()) {
    const outPath = resolve(state.evidenceDir, flags.out.trim());
    if (!outPath.startsWith(`${state.evidenceDir}${sep}`) && outPath !== state.evidenceDir) {
      throw new Error(`--out must stay inside evidenceDir (${state.evidenceDir})`);
    }
    writeJsonAtomic(outPath, snapshot);
    snapshot.savedTo = outPath;
  }

  process.stdout.write(`${JSON.stringify(snapshot, null, 2)}\n`);
}

async function cmdRunScript(flags, rest) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const scriptArg = flags.script;
  if (!scriptArg || typeof scriptArg !== 'string') {
    throw new Error('Usage: control-ello.mjs run-script --state-dir <dir> --script <file.mjs> [-- args...]');
  }
  const state = loadStateOrThrow(rawStateDir);
  const scriptPath = resolve(scriptArg);
  if (!existsSync(scriptPath)) {
    throw new Error(`Script not found: ${scriptPath}`);
  }

  const tokenFile = join(state.elloHome, 'run', 'api.token');
  const apiToken = existsSync(tokenFile) ? readFileSync(tokenFile, 'utf8').trim() : '';
  const dbPath = join(state.elloHome, 'ello.db');

  const { playwright, browser, page } = await connectWorkbenchOverCdp(state);
  try {
    const saveScreenshot = async (slug) => {
      mkdirSync(join(state.evidenceDir, 'screenshots'), { recursive: true });
      const filePath = join(state.evidenceDir, 'screenshots', `${slug}.png`);
      await page.screenshot({ path: filePath, animations: 'disabled' });
      return filePath;
    };
    const saveBrowserTabScreenshot = async (browserTabId, slug) => {
      const captured = await page.evaluate(
        (tabId) => window.elloDesktop?.captureBrowserScreenshot?.(tabId) ?? null,
        browserTabId,
      );
      if (!captured?.dataBase64) {
        throw new Error(`Failed to capture WebContentsView screenshot for tab ${browserTabId}`);
      }
      mkdirSync(join(state.evidenceDir, 'screenshots'), { recursive: true });
      const filePath = join(state.evidenceDir, 'screenshots', `${slug}.png`);
      writeFileSync(filePath, Buffer.from(captured.dataBase64, 'base64'));
      return filePath;
    };
    const assertZeroErrors = () => {
      const telemetry = readTelemetrySummary(state.telemetryFile);
      if (
        telemetry.consoleErrors.length > 0 ||
        telemetry.pageErrors.length > 0 ||
        telemetry.mainProcessErrors.length > 0
      ) {
        throw new Error(
          `Renderer/main error gate failed: consoleErrors=${telemetry.consoleErrors.length}, pageErrors=${telemetry.pageErrors.length}, mainProcessErrors=${telemetry.mainProcessErrors.length}\n${JSON.stringify(telemetry, null, 2)}`,
        );
      }
      return telemetry;
    };

    const mod = await import(pathToFileURL(scriptPath).href);
    const runner = mod.run ?? mod.default;
    if (typeof runner !== 'function') {
      throw new Error(`Script ${scriptPath} must export default or async function run(ctx)`);
    }

    const output = await runner({
      playwright,
      browser,
      page,
      state,
      args: rest,
      apiFetch: (pathName, options) => apiRequest(state.apiPort, apiToken, pathName, options),
      querySqlite: (sql) => querySqliteReadOnly(dbPath, sql),
      readSessionJournal: (sessionId) => readSessionJournalRecords(state.elloHome, sessionId),
      readTelemetry: () => readTelemetrySummary(state.telemetryFile),
      assertZeroErrors,
      saveScreenshot,
      saveBrowserTabScreenshot,
      writeEvidenceJson: (relFile, payload) => {
        const outPath = resolve(state.evidenceDir, relFile);
        if (!outPath.startsWith(`${state.evidenceDir}${sep}`)) {
          throw new Error(`Evidence path must stay inside ${state.evidenceDir}`);
        }
        writeJsonAtomic(outPath, payload);
        return outPath;
      },
    });

    if (output !== undefined) {
      process.stdout.write(`${JSON.stringify(output, null, 2)}\n`);
    }
  } finally {
    await browser.close();
  }
}

async function cmdCleanup(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const fallbackEvidenceDir = flags['evidence-dir'] ?? process.env.ELLO_VERIFY_EVIDENCE_DIR;
  if (!rawStateDir || typeof rawStateDir !== 'string') {
    throw new Error('Missing --state-dir <path> (or ELLO_VERIFY_STATE_DIR)');
  }
  const resolvedStateDir = resolve(rawStateDir);
  const stateFile = join(resolvedStateDir, 'state.json');

  if (!existsSync(resolvedStateDir) || !existsSync(stateFile)) {
    if (existsSync(resolvedStateDir) && !flags['preserve-state-root']) {
      rmSync(resolvedStateDir, { recursive: true, force: true });
    }
    const evidenceFiles =
      fallbackEvidenceDir && existsSync(fallbackEvidenceDir)
        ? snapshotDirectoryManifest(fallbackEvidenceDir).entries.map((e) => e.relPath)
        : [];
    const summary = {
      ok: true,
      alreadyClean: true,
      stateDirRemoved: !existsSync(resolvedStateDir),
      evidenceDir: fallbackEvidenceDir ? resolve(fallbackEvidenceDir) : null,
      preservedEvidenceFiles: evidenceFiles,
    };
    process.stdout.write(`${JSON.stringify(summary, null, 2)}\n`);
    return;
  }

  const state = JSON.parse(readFileSync(stateFile, 'utf8'));
  const evidenceDir = state.evidenceDir;
  mkdirSync(join(evidenceDir, 'logs'), { recursive: true });

  if (existsSync(state.telemetryFile)) {
    copyFileSync(state.telemetryFile, join(evidenceDir, 'logs', 'telemetry.jsonl'));
  }
  if (existsSync(state.serveLogPath)) {
    const redactedServeLog = redactText(readFileSync(state.serveLogPath, 'utf8'));
    writeFileSync(join(evidenceDir, 'logs', 'ello-serve.log'), redactedServeLog, 'utf8');
  }
  if (existsSync(state.daemonLogPath)) {
    const redactedDaemonLog = redactText(readFileSync(state.daemonLogPath, 'utf8'));
    writeFileSync(join(evidenceDir, 'logs', 'electron-daemon.log'), redactedDaemonLog, 'utf8');
  }

  let lockPid = state.serveLockPid ?? null;
  const lockFile = join(state.elloHome, 'run', 'serve.lock');
  if (existsSync(lockFile)) {
    try {
      lockPid = JSON.parse(readFileSync(lockFile, 'utf8')).pid ?? lockPid;
    } catch {}
  }

  await killTargetGracefully(
    { pid: state.electronPid, isProcessGroup: false },
    [state.userDataDir, 'desktop-electron'],
  );
  await killTargetGracefully(
    { pid: state.daemonPid, isProcessGroup: true },
    ['electron-daemon.mjs', state.stateDir],
  );
  if (lockPid && lockPid !== state.servePid) {
    await killTargetGracefully({ pid: lockPid, isProcessGroup: false }, ['ello']);
  }
  await killTargetGracefully(
    { pid: state.servePgid ?? state.servePid, isProcessGroup: true },
    ['ello', 'uv'],
  );

  for (const port of [state.apiPort, state.cdpPort]) {
    for (const listenerPid of listPortListeners(port)) {
      await killTargetGracefully(
        { pid: listenerPid, isProcessGroup: false },
        [state.stateDir, state.userDataDir, 'ello', 'desktop-electron'],
      );
    }
  }

  let hostElloUnchanged = true;
  let hostElloDiff = null;
  if (existsSync(state.baselineFile)) {
    const baseline = JSON.parse(readFileSync(state.baselineFile, 'utf8'));
    const current = snapshotDirectoryManifest(join(homedir(), '.ello'));
    hostElloDiff = compareManifests(baseline, current);
    hostElloUnchanged = hostElloDiff.equal;
  }

  if (state.sampleRepoRoot && existsSync(state.sampleRepoRoot)) {
    const cachePrefix = `${ensureRealDirectory(join(homedir(), '.cache'))}${sep}ello-verify-repo-`;
    if (state.sampleRepoRoot.startsWith(cachePrefix)) {
      rmSync(state.sampleRepoRoot, { recursive: true, force: true });
    }
  }
  if (!flags['preserve-state-root']) {
    rmSync(state.stateDir, { recursive: true, force: true });
  }

  const remainingApiListeners = listPortListeners(state.apiPort);
  const remainingCdpListeners = listPortListeners(state.cdpPort);
  const pidsExited =
    !isPidAlive(state.servePid) &&
    !isPidAlive(state.daemonPid) &&
    !isPidAlive(state.electronPid) &&
    (!lockPid || !isPidAlive(lockPid));

  const evidenceExists = existsSync(evidenceDir) && statSync(evidenceDir).isDirectory();
  const preservedFiles = evidenceExists
    ? snapshotDirectoryManifest(evidenceDir).entries.map((entry) => entry.relPath)
    : [];

  const cleanupReport = {
    ok:
      pidsExited &&
      remainingApiListeners.length === 0 &&
      remainingCdpListeners.length === 0 &&
      hostElloUnchanged &&
      (!existsSync(state.stateDir) || Boolean(flags['preserve-state-root'])) &&
      evidenceExists &&
      preservedFiles.length > 0,
    cleanedAt: new Date().toISOString(),
    pidsExited,
    terminated: {
      servePid: state.servePid,
      serveLockPid: lockPid,
      daemonPid: state.daemonPid,
      electronPid: state.electronPid,
    },
    portsFreed: {
      apiPort: state.apiPort,
      remainingApiListeners,
      cdpPort: state.cdpPort,
      remainingCdpListeners,
    },
    hostElloUnchanged,
    hostElloDiff,
    stateDirRemoved: !existsSync(state.stateDir),
    sampleRepoRemoved: !state.sampleRepoRoot || !existsSync(state.sampleRepoRoot),
    evidenceDir,
    preservedEvidenceFiles: preservedFiles,
  };

  if (evidenceExists) {
    writeJsonAtomic(join(evidenceDir, 'cleanup.json'), cleanupReport);
    cleanupReport.preservedEvidenceFiles = snapshotDirectoryManifest(evidenceDir).entries.map(
      (entry) => entry.relPath,
    );
    writeJsonAtomic(join(evidenceDir, 'cleanup.json'), cleanupReport);
  }

  process.stdout.write(`${JSON.stringify(cleanupReport, null, 2)}\n`);
  if (!cleanupReport.ok) {
    process.exit(1);
  }
}

async function main() {
  const [subcommand, ...restArgv] = process.argv.slice(2);
  const { flags, rest } = parseFlags(restArgv);
  switch (subcommand) {
    case 'launch':
      await cmdLaunch(flags);
      break;
    case 'doctor':
      await cmdDoctor(flags);
      break;
    case 'screenshot':
      await cmdScreenshot(flags);
      break;
    case 'inspect':
      await cmdInspect(flags);
      break;
    case 'run-script':
      await cmdRunScript(flags, rest);
      break;
    case 'cleanup':
      await cmdCleanup(flags);
      break;
    default:
      process.stderr.write(
        'Usage: control-ello.mjs <launch|doctor|screenshot|inspect|run-script|cleanup> --state-dir <dir> [--evidence-dir <dir>]\n',
      );
      process.exit(2);
  }
}

main().catch((err) => {
  process.stderr.write(`${redactText(err instanceof Error ? err.stack ?? err.message : String(err))}\n`);
  process.exit(1);
});
