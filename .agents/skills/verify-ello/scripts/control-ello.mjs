#!/usr/bin/env node
import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { createServer as createHttpServer } from 'node:http';
import {
  chmodSync,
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
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { createServer } from 'node:net';
import { homedir } from 'node:os';
import { basename, dirname, join, parse, relative, resolve, sep } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(SCRIPT_DIR, '..', '..', '..', '..');
const SERVER_DIR = resolve(REPO_ROOT, 'server');
const DIST_BIN_ROOT = resolve(REPO_ROOT, 'dist', 'bin');
const CLIENT_DIR = resolve(REPO_ROOT, 'client');
const APP_DIR = resolve(CLIENT_DIR, 'packages', 'app');
const DESKTOP_DIR = resolve(CLIENT_DIR, 'packages', 'desktop-electron');
const DAEMON_SCRIPT = resolve(SCRIPT_DIR, 'electron-daemon.mjs');
const SENTINEL_FILENAME = '.ello-verify-sentinel.json';
const SENTINEL_MAGIC = 'ello-verify-state-v1';

function resolveGoTargetDir() {
  const osMap = { win32: 'windows', darwin: 'darwin', linux: 'linux' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const goos = osMap[process.platform] ?? process.platform;
  const goarch = archMap[process.arch] ?? process.arch;
  return `${goos}-${goarch}`;
}

function resolveGoServerBinaryPath() {
  const prebuilt = process.env.ELLO_GO_SERVER_BIN?.trim();
  if (prebuilt && existsSync(prebuilt)) {
    return resolve(prebuilt);
  }
  const ext = process.platform === 'win32' ? '.exe' : '';
  return join(DIST_BIN_ROOT, resolveGoTargetDir(), `ello-server${ext}`);
}

function resolveApiTokenFile(elloHome) {
  const direct = join(elloHome, 'api.token');
  if (existsSync(direct)) return direct;
  const legacy = join(elloHome, 'run', 'api.token');
  if (existsSync(legacy)) return legacy;
  return direct;
}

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
  out = out.replace(/\bstk_[A-Za-z0-9_-]+/g, 'stk_***');
  out = out.replace(/\brtok_[A-Za-z0-9_-]+/g, 'rtok_***');
  out = out.replace(/([?&](?:ticket|token|api_key|access_token)=)[^&\s"'#\\]+/gi, '$1***');
  out = out.replace(
    /((?:ELLO_RUN_TOKEN|ELLO_API_TOKEN|ELLO_HOST_BRIDGE_TICKET|ELLO_VERIFY_NATIVE_API_KEY|ELLO_LIVE_API_KEY|ELLO_LIVE_KEY|ANTHROPIC_AUTH_TOKEN|ANTHROPIC_API_KEY)\s*[=:]\s*["']?)[^\s"',}\\`]+/gi,
    '$1***',
  );
  out = out.replace(
    /("(?:ticket|api_token|api_key|run_token|hostBridgeTicket)"\s*:\s*")[^"]+(")/gi,
    '$1***$2',
  );
  out = out.replace(/\bsk-[A-Za-z0-9_-]{8,}/g, 'sk-***');
  out = out.replace(/\bAIza[A-Za-z0-9_-]{12,}/g, 'AIza***');
  for (const secret of extraSecrets) {
    if (typeof secret === 'string' && secret.trim().length >= 6) {
      out = out.split(secret.trim()).join('***');
    }
  }
  return out;
}

function redactMultiline(content, extraSecrets = []) {
  return String(content ?? '')
    .split('\n')
    .map((line) => redactText(line, extraSecrets))
    .join('\n');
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

function resolveCandidatePathNoCreate(rawPath) {
  const abs = resolve(rawPath);
  const tail = [];
  let cursor = abs;
  while (!existsSync(cursor)) {
    const parent = dirname(cursor);
    if (parent === cursor) {
      break;
    }
    tail.unshift(basename(cursor));
    cursor = parent;
  }
  const realBase = existsSync(cursor) ? realpathSync(cursor) : cursor;
  return tail.length > 0 ? resolve(realBase, ...tail) : realBase;
}

function ensureRealDirectory(rawPath) {
  mkdirSync(rawPath, { recursive: true });
  return realpathSync(rawPath);
}

function pathsOverlap(pathA, pathB) {
  return (
    pathA === pathB ||
    pathA.startsWith(`${pathB}${sep}`) ||
    pathB.startsWith(`${pathA}${sep}`)
  );
}

function resolveMainGitRepoRoot() {
  const gitCommon = spawnSync('git', ['-C', REPO_ROOT, 'rev-parse', '--git-common-dir'], {
    encoding: 'utf8',
  });
  if (gitCommon.status === 0 && gitCommon.stdout.trim()) {
    const rawCommon = gitCommon.stdout.trim();
    const absCommon = rawCommon.startsWith('/') ? rawCommon : resolve(REPO_ROOT, rawCommon);
    const candidate = resolve(absCommon, '..');
    return existsSync(candidate) ? realpathSync(candidate) : candidate;
  }
  return existsSync(REPO_ROOT) ? realpathSync(REPO_ROOT) : REPO_ROOT;
}

function resolveProtectedPaths() {
  const fsRoot = parse(resolve('/')).root;
  const hostHomeReal = existsSync(homedir()) ? realpathSync(homedir()) : resolve(homedir());
  const hostElloRaw = join(hostHomeReal, '.ello');
  const hostElloReal = existsSync(hostElloRaw) ? realpathSync(hostElloRaw) : hostElloRaw;
  const repoRootReal = existsSync(REPO_ROOT) ? realpathSync(REPO_ROOT) : REPO_ROOT;
  const mainRepoRootReal = resolveMainGitRepoRoot();
  return { fsRoot, hostHomeReal, hostElloReal, repoRootReal, mainRepoRootReal };
}

function assertSafeIsolatedCandidate(candidatePath, label, protectedPaths) {
  if (candidatePath === protectedPaths.fsRoot) {
    throw new Error(`Refusing ${label} at filesystem root: ${candidatePath}`);
  }
  if (
    candidatePath === protectedPaths.hostHomeReal ||
    protectedPaths.hostHomeReal.startsWith(`${candidatePath}${sep}`)
  ) {
    throw new Error(`Refusing ${label} equal to or enclosing host HOME: ${candidatePath}`);
  }
  if (pathsOverlap(candidatePath, protectedPaths.hostElloReal)) {
    throw new Error(`Refusing ${label} overlapping host ~/.ello: ${candidatePath}`);
  }
  if (
    pathsOverlap(candidatePath, protectedPaths.repoRootReal) ||
    pathsOverlap(candidatePath, protectedPaths.mainRepoRootReal)
  ) {
    throw new Error(`Refusing ${label} overlapping repository root: ${candidatePath}`);
  }
}

function validateIsolatedDirsBeforeCreate(rawStateDir, rawEvidenceDir) {
  if (!rawStateDir || typeof rawStateDir !== 'string') {
    throw new Error('Missing --state-dir <path> (or ELLO_VERIFY_STATE_DIR)');
  }
  if (!rawEvidenceDir || typeof rawEvidenceDir !== 'string') {
    throw new Error('Missing --evidence-dir <path> (or ELLO_VERIFY_EVIDENCE_DIR)');
  }
  const protectedPaths = resolveProtectedPaths();
  const stateCandidate = resolveCandidatePathNoCreate(rawStateDir);
  const evidenceCandidate = resolveCandidatePathNoCreate(rawEvidenceDir);

  assertSafeIsolatedCandidate(stateCandidate, '--state-dir', protectedPaths);
  assertSafeIsolatedCandidate(evidenceCandidate, '--evidence-dir', protectedPaths);

  if (stateCandidate === evidenceCandidate) {
    throw new Error(`--state-dir and --evidence-dir must be separate directories: ${stateCandidate}`);
  }
  if (pathsOverlap(stateCandidate, evidenceCandidate)) {
    throw new Error(
      `--state-dir (${stateCandidate}) and --evidence-dir (${evidenceCandidate}) must not nest inside each other`,
    );
  }
  return { stateCandidate, evidenceCandidate, protectedPaths };
}

function isWithinAllowedBrowseRoots(realTargetPath, hostHomeReal) {
  const allowed = [hostHomeReal];
  if (process.platform === 'darwin' && existsSync('/Volumes')) {
    allowed.push(realpathSync('/Volumes'));
  }
  return allowed.some(
    (root) => realTargetPath === root || realTargetPath.startsWith(`${root}${sep}`),
  );
}

function readVerifiedStateOrSentinel(realStateDir) {
  const stateFile = join(realStateDir, 'state.json');
  const sentinelFile = join(realStateDir, SENTINEL_FILENAME);
  let parsedState = null;
  let parsedSentinel = null;

  if (existsSync(stateFile)) {
    try {
      const candidate = JSON.parse(readFileSync(stateFile, 'utf8'));
      if (
        candidate &&
        typeof candidate === 'object' &&
        candidate.stateDir === realStateDir &&
        typeof candidate.elloHome === 'string' &&
        candidate.elloHome.startsWith(`${realStateDir}${sep}`)
      ) {
        parsedState = candidate;
      }
    } catch {}
  }

  if (existsSync(sentinelFile)) {
    try {
      const candidate = JSON.parse(readFileSync(sentinelFile, 'utf8'));
      if (
        candidate &&
        typeof candidate === 'object' &&
        candidate.sentinel === SENTINEL_MAGIC &&
        candidate.stateDir === realStateDir
      ) {
        parsedSentinel = candidate;
      }
    } catch {}
  }

  return { parsedState, parsedSentinel };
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
  const mainRoot = resolveMainGitRepoRoot();
  const mainEnvLive = resolve(mainRoot, '.env.live');
  if (existsSync(mainEnvLive)) return mainEnvLive;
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

const DEFAULT_LIVE_BASE_URL = 'http://127.0.0.1:3425/v1';
const DEFAULT_LIVE_MODEL = 'fastai-deepseek/deepseek-v4.1-flash';

function resolveLiveApiKey(envLive) {
  const direct = process.env.ELLO_LIVE_API_KEY ?? envLive.ELLO_LIVE_API_KEY;
  if (direct && direct.trim()) return direct.trim();

  const altKey = process.env.ELLO_LIVE_KEY ?? envLive.ELLO_LIVE_KEY;
  if (altKey && altKey.trim()) return altKey.trim();

  const indirectVarName = (process.env.ELLO_LIVE_API_KEY_ENV ?? envLive.ELLO_LIVE_API_KEY_ENV ?? '').trim();
  if (indirectVarName) {
    const indirectVal = process.env[indirectVarName] ?? envLive[indirectVarName];
    if (indirectVal && indirectVal.trim()) return indirectVal.trim();
  }

  return '';
}

function buildServerConfigYaml(apiPort, elloHome) {
  const dbPath = join(elloHome, 'ello.db');
  const yaml = [
    'server:',
    `  addr: ${JSON.stringify(`127.0.0.1:${apiPort}`)}`,
    '  mode: "dev"',
    '  sse_heartbeat_interval_ms: 15000',
    '  read_timeout_ms: 30000',
    '  write_timeout_ms: 0',
    '  max_body_bytes: 10485760',
    '',
    'database:',
    `  path: ${JSON.stringify(dbPath)}`,
    '  writer_max_open_conns: 1',
    '  reader_max_open_conns: 4',
    '  busy_timeout_ms: 5000',
    '  slow_tx_warn_ms: 100',
    '',
    'telemetry:',
    '  service_name: "ello-server"',
    '  otlp_endpoint: ""',
    '',
  ].join('\n');

  // Hint for Electron desktop local-port discovery (token-store.ts).
  const electronPortHint = `[api]\nport = ${apiPort}\n`;
  const extraEnv = {};
  const hostModelsJson = join(homedir(), '.ello', 'models.json');

  if (
    !process.env.ELLO_VERIFY_FORCE_ENV_LIVE &&
    !process.env.ELLO_VERIFY_FORCE_SMOKE_FALLBACK &&
    existsSync(hostModelsJson)
  ) {
    try {
      const parsed = JSON.parse(readFileSync(realpathSync(hostModelsJson), 'utf8'));
      if (typeof parsed?.base_url === 'string' && parsed.base_url.trim()) {
        extraEnv.OPENAI_BASE_URL = parsed.base_url.trim();
      }
      if (typeof parsed?.api_key === 'string' && parsed.api_key.trim()) {
        extraEnv.OPENAI_API_KEY = parsed.api_key.trim();
      }
      if (typeof parsed?.default === 'string' && parsed.default.trim()) {
        extraEnv.ELLO_OPENAI_MODEL = parsed.default.trim();
      }
      if (extraEnv.OPENAI_API_KEY) {
        return { yaml, electronPortHint, extraEnv, modelsSource: 'host_models_json' };
      }
    } catch {}
  }

  if (!process.env.ELLO_VERIFY_FORCE_SMOKE_FALLBACK) {
    const envLivePath = process.env.ELLO_VERIFY_ENV_LIVE_FILE
      ? (existsSync(process.env.ELLO_VERIFY_ENV_LIVE_FILE) ? process.env.ELLO_VERIFY_ENV_LIVE_FILE : null)
      : findEnvLiveFile();
    const envLive = envLivePath ? parseDotEnvFile(envLivePath) : {};
    const liveBaseUrl = (
      process.env.ELLO_LIVE_BASE_URL ??
      envLive.ELLO_LIVE_BASE_URL ??
      DEFAULT_LIVE_BASE_URL
    ).trim();
    const liveModel = (
      process.env.ELLO_LIVE_MODEL ??
      envLive.ELLO_LIVE_MODEL ??
      DEFAULT_LIVE_MODEL
    ).trim();
    const liveKey = resolveLiveApiKey(envLive);

    if (liveBaseUrl && liveModel && liveKey) {
      extraEnv.OPENAI_BASE_URL = liveBaseUrl;
      extraEnv.OPENAI_API_KEY = liveKey;
      extraEnv.ELLO_OPENAI_MODEL = liveModel;
      return { yaml, electronPortHint, extraEnv, modelsSource: 'env_live' };
    }

    const hostProviderKey = [
      'KIMI_API_KEY',
      'MOONSHOT_API_KEY',
      'OPENAI_API_KEY',
      'ANTHROPIC_API_KEY',
      'GEMINI_API_KEY',
    ].find((key) => Boolean(process.env[key]?.trim()));
    if (hostProviderKey) {
      return { yaml, electronPortHint, extraEnv, modelsSource: 'host_env' };
    }
  }

  return { yaml, electronPortHint, extraEnv, modelsSource: 'smoke_fallback' };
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
  const serverBinary = resolveGoServerBinaryPath();
  const prebuiltOverride = Boolean(process.env.ELLO_GO_SERVER_BIN?.trim() && existsSync(serverBinary));
  if (!prebuiltOverride && (!skipBuild || !existsSync(serverBinary))) {
    mkdirSync(dirname(serverBinary), { recursive: true });
    runSyncOrThrow(
      'go',
      ['build', '-trimpath', '-o', serverBinary, './cmd/ello-server'],
      { cwd: SERVER_DIR, env: { CGO_ENABLED: '0' } },
    );
  }
  if (!existsSync(resolve(CLIENT_DIR, 'node_modules'))) {
    runSyncOrThrow('pnpm', ['--dir', CLIENT_DIR, 'install', '--frozen-lockfile', '--prefer-offline']);
  }
  const desktopEntry = resolve(DESKTOP_DIR, 'dist', 'entry.js');
  const preloadEntry = resolve(DESKTOP_DIR, 'dist', 'preload-entry.cjs');
  const distHtml = resolve(APP_DIR, 'dist', 'index.html');
  if (skipBuild && existsSync(desktopEntry) && existsSync(preloadEntry) && existsSync(distHtml)) {
    return serverBinary;
  }
  runSyncOrThrow('pnpm', ['--dir', CLIENT_DIR, '--filter', '@ello/desktop-electron', 'build']);
  runSyncOrThrow('pnpm', ['--dir', CLIENT_DIR, '--filter', '@ello/app', 'build']);
  return serverBinary;
}

function isPidAlive(pid) {
  if (!Number.isInteger(pid) || pid <= 1) return false;
  try {
    process.kill(pid, 0);
  } catch {
    return false;
  }
  const res = spawnSync('ps', ['-p', String(pid), '-o', 'state='], { encoding: 'utf8' });
  if (res.status !== 0) return false;
  const procState = res.stdout.trim();
  return procState.length > 0 && !procState.startsWith('Z');
}

function readProcessTable() {
  const res = spawnSync('ps', ['-axo', 'pid=,pgid=,state=,command='], {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath() },
  });
  const byPid = new Map();
  const byPgid = new Map();
  if (res.status !== 0 || !res.stdout) {
    return { ok: false, byPid, byPgid };
  }
  for (const rawLine of res.stdout.split(/\r?\n/)) {
    const match = rawLine.trim().match(/^(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/);
    if (!match) continue;
    const pid = Number(match[1]);
    const pgid = Number(match[2]);
    const procState = match[3];
    const command = match[4];
    if (!Number.isInteger(pid) || pid <= 1 || pid === process.pid) continue;
    if (procState.startsWith('Z')) continue;
    const entry = { pid, pgid, procState, command };
    byPid.set(pid, entry);
    const groupList = byPgid.get(pgid) ?? [];
    groupList.push(entry);
    byPgid.set(pgid, groupList);
  }
  return { ok: true, byPid, byPgid };
}

function readProcessCommand(pid) {
  if (!Number.isInteger(pid) || pid <= 1) return '';
  const res = spawnSync('ps', ['-p', String(pid), '-o', 'command='], { encoding: 'utf8' });
  return res.status === 0 ? res.stdout.trim() : '';
}

function isProcessGroupAlive(pgid) {
  if (!Number.isInteger(pgid) || pgid <= 1) return false;
  const table = readProcessTable();
  if (table.ok) {
    return (table.byPgid.get(pgid)?.length ?? 0) > 0;
  }
  try {
    process.kill(-pgid, 0);
    return true;
  } catch {
    return false;
  }
}

function processReferencesIsolatedPath(pid, isolatedPrefixes) {
  const validPrefixes = isolatedPrefixes.filter(
    (prefix) => typeof prefix === 'string' && prefix.length > 1,
  );
  if (!Number.isInteger(pid) || pid <= 1 || validPrefixes.length === 0) return false;

  const cmd = readProcessCommand(pid);
  if (cmd && validPrefixes.some((prefix) => cmd.includes(prefix))) {
    return true;
  }

  const res = spawnSync('lsof', ['-nP', '-p', String(pid), '-Fn'], {
    encoding: 'utf8',
    env: { ...process.env, PATH: buildAugmentedPath() },
  });
  if (res.status !== 0 || !res.stdout) return false;
  for (const line of res.stdout.split(/\r?\n/)) {
    if (!line.startsWith('n')) continue;
    const openPath = line.slice(1);
    if (
      validPrefixes.some(
        (prefix) => openPath === prefix || openPath.startsWith(`${prefix}${sep}`),
      )
    ) {
      return true;
    }
  }
  return false;
}

function listPortListeners(port) {
  if (!Number.isInteger(port) || port <= 0) return [];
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

async function terminateProcessGroupVerified(pgid, verifyGroupFn) {
  if (!Number.isInteger(pgid) || pgid <= 1) return true;
  const initialTable = readProcessTable();
  const members = initialTable.byPgid.get(pgid) ?? [];
  if (members.length === 0 && !isProcessGroupAlive(pgid)) {
    return true;
  }
  if (!verifyGroupFn(members)) {
    return false;
  }

  try {
    process.kill(-pgid, 'SIGTERM');
  } catch {
    for (const member of members) {
      try {
        process.kill(member.pid, 'SIGTERM');
      } catch {}
    }
  }

  const deadline = Date.now() + 5_000;
  while (Date.now() < deadline) {
    if (!isProcessGroupAlive(pgid)) {
      return true;
    }
    await sleep(100);
  }

  try {
    process.kill(-pgid, 'SIGKILL');
  } catch {
    const remaining = readProcessTable().byPgid.get(pgid) ?? [];
    for (const member of remaining) {
      try {
        process.kill(member.pid, 'SIGKILL');
      } catch {}
    }
  }
  await sleep(200);
  return !isProcessGroupAlive(pgid);
}

async function terminateSinglePidVerified(pid, verifyPidFn) {
  if (!Number.isInteger(pid) || pid <= 1) return true;
  if (!isPidAlive(pid)) return true;
  const cmd = readProcessCommand(pid);
  if (!verifyPidFn(pid, cmd)) {
    return false;
  }

  try {
    process.kill(pid, 'SIGTERM');
  } catch {}

  const deadline = Date.now() + 5_000;
  while (Date.now() < deadline) {
    if (!isPidAlive(pid)) {
      return true;
    }
    await sleep(100);
  }

  try {
    process.kill(pid, 'SIGKILL');
  } catch {}
  await sleep(200);
  return !isPidAlive(pid);
}

async function terminateMatchingElectronChildren(userDataDir) {
  if (!userDataDir) return;
  const flag = `--user-data-dir=${userDataDir}`;
  const { byPid } = readProcessTable();
  const matchingPids = [];
  for (const entry of byPid.values()) {
    if (entry.command.includes(flag)) {
      matchingPids.push(entry.pid);
    }
  }
  for (const pid of matchingPids) {
    await terminateSinglePidVerified(pid, (_pid, cmd) => cmd.includes(flag));
  }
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

function decodeBrowserScreenshotPayload(captured, browserTabId) {
  if (!captured || typeof captured !== 'object') {
    throw new Error(`captureBrowserScreenshot returned empty result for tab ${browserTabId}`);
  }
  if (typeof captured.dataUrl === 'string' && captured.dataUrl.trim()) {
    const match = captured.dataUrl
      .trim()
      .match(/^data:image\/[a-zA-Z0-9.+-]+;base64,([A-Za-z0-9+/=\r\n]+)$/);
    if (!match) {
      throw new Error(`Unsupported dataUrl format from captureBrowserScreenshot for tab ${browserTabId}`);
    }
    const buf = Buffer.from(match[1], 'base64');
    if (buf.length < 8) {
      throw new Error(`Decoded empty screenshot payload for tab ${browserTabId}`);
    }
    return buf;
  }
  if (typeof captured.dataBase64 === 'string' && captured.dataBase64.trim()) {
    const buf = Buffer.from(captured.dataBase64.trim(), 'base64');
    if (buf.length < 8) {
      throw new Error(`Decoded empty base64 screenshot payload for tab ${browserTabId}`);
    }
    return buf;
  }
  throw new Error(`captureBrowserScreenshot result missing dataUrl for tab ${browserTabId}`);
}

function loadPlaywright() {
  const appRequire = createRequire(resolve(APP_DIR, 'package.json'));
  return appRequire('@playwright/test');
}

/**
 * Return true when a CDP target URL points to the built Ello desktop renderer
 * `dist/index.html` rather than a guest `file://` page opened inside a BrowserTab
 * `WebContentsView`.
 */
function isMainWorkbenchAppUrl(rawUrl) {
  if (typeof rawUrl !== 'string' || !rawUrl) {
    return false;
  }
  const distHtml = resolve(APP_DIR, 'dist', 'index.html');
  const expectedUrls = new Set([pathToFileURL(distHtml).href]);
  if (existsSync(distHtml)) {
    expectedUrls.add(pathToFileURL(realpathSync(distHtml)).href);
  }
  const baseUrl = rawUrl.split(/[?#]/, 1)[0];
  return expectedUrls.has(baseUrl);
}

const CDP_WS_MAGIC_GUID = '258EAFA5-E914-47DA-95CA-C5AB0DC85B11';
const CDP_MAX_WS_FRAME_BYTES = 64 * 1024 * 1024;

function encodeCdpServerWsFrame(opcode, payload) {
  const len = payload.length;
  let header;
  if (len < 126) {
    header = Buffer.alloc(2);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = len;
  } else if (len < 65536) {
    header = Buffer.alloc(4);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = 126;
    header.writeUInt16BE(len, 2);
  } else {
    header = Buffer.alloc(10);
    header[0] = 0x80 | (opcode & 0x0f);
    header[1] = 127;
    header.writeBigUInt64BE(BigInt(len), 2);
  }
  return Buffer.concat([header, payload]);
}

function decodeCdpClientWsFrame(buffer) {
  if (buffer.length < 2) return null;
  const firstByte = buffer[0];
  const secondByte = buffer[1];
  const fin = (firstByte & 0x80) !== 0;
  const opcode = firstByte & 0x0f;
  const masked = (secondByte & 0x80) !== 0;
  let payloadLen = secondByte & 0x7f;
  let offset = 2;

  if (payloadLen === 126) {
    if (buffer.length < offset + 2) return null;
    payloadLen = buffer.readUInt16BE(offset);
    offset += 2;
  } else if (payloadLen === 127) {
    if (buffer.length < offset + 8) return null;
    const bigLen = buffer.readBigUInt64BE(offset);
    if (bigLen > BigInt(CDP_MAX_WS_FRAME_BYTES)) {
      throw new Error('CDP WebSocket frame exceeds maximum allowed size');
    }
    payloadLen = Number(bigLen);
    offset += 8;
  }

  if (payloadLen > CDP_MAX_WS_FRAME_BYTES) {
    throw new Error('CDP WebSocket frame exceeds maximum allowed size');
  }

  const maskLen = masked ? 4 : 0;
  const totalLen = offset + maskLen + payloadLen;
  if (buffer.length < totalLen) return null;

  const payload = Buffer.alloc(payloadLen);
  if (masked) {
    const maskKey = buffer.subarray(offset, offset + 4);
    const dataStart = offset + 4;
    for (let i = 0; i < payloadLen; i += 1) {
      payload[i] = buffer[dataStart + i] ^ maskKey[i % 4];
    }
  } else {
    buffer.copy(payload, 0, offset, offset + payloadLen);
  }

  return { fin, opcode, payload, bytesConsumed: totalLen };
}

/**
 * Start a loopback-only filtering CDP WebSocket proxy in front of Electron's
 * browser debugging endpoint.
 *
 * Electron 40 exposes internal `type === "page"` targets with `url === ""` on
 * `Target.setAutoAttach`. Playwright's `connectOverCDP` waits indefinitely for
 * any empty-URL page target to commit a first navigation, hitting the 30s
 * connect timeout. This proxy drops empty-URL page target attachments and
 * detaches them upstream so `connectOverCDP` attaches cleanly in milliseconds.
 */
async function startFilteredCdpProxy(cdpHttpEndpoint) {
  const versionRes = await fetch(`${cdpHttpEndpoint}/json/version`);
  if (!versionRes.ok) {
    throw new Error(`Failed to fetch CDP /json/version from ${cdpHttpEndpoint}: HTTP ${versionRes.status}`);
  }
  const versionJson = await versionRes.json();
  const upstreamWsUrl = versionJson?.webSocketDebuggerUrl;
  if (typeof upstreamWsUrl !== 'string' || !upstreamWsUrl.startsWith('ws://')) {
    throw new Error(`Missing webSocketDebuggerUrl in CDP /json/version from ${cdpHttpEndpoint}`);
  }

  const activeSockets = new Set();
  const activeUpstreams = new Set();

  const server = createHttpServer((_req, res) => {
    res.writeHead(404, { 'Content-Type': 'application/json' }).end(JSON.stringify({ error: 'Not found' }));
  });

  server.on('upgrade', (req, socket, head) => {
    const wsKey = req.headers['sec-websocket-key'];
    if (typeof wsKey !== 'string' || !wsKey.trim()) {
      socket.destroy();
      return;
    }

    const acceptKey = createHash('sha1')
      .update(`${wsKey.trim()}${CDP_WS_MAGIC_GUID}`)
      .digest('base64');

    socket.write(
      [
        'HTTP/1.1 101 Switching Protocols',
        'Upgrade: websocket',
        'Connection: Upgrade',
        `Sec-WebSocket-Accept: ${acceptKey}`,
        '',
        '',
      ].join('\r\n'),
    );

    activeSockets.add(socket);
    const upstream = new WebSocket(upstreamWsUrl);
    activeUpstreams.add(upstream);

    const queuedToUpstream = [];
    const droppedSessionIds = new Set();
    const internalCmdIds = new Set();
    let nextInternalId = -1;

    const allocInternalId = () => {
      const id = nextInternalId;
      nextInternalId -= 1;
      internalCmdIds.add(id);
      return id;
    };

    const sendUpstream = (text) => {
      if (upstream.readyState === WebSocket.OPEN) {
        upstream.send(text);
      } else if (upstream.readyState === WebSocket.CONNECTING) {
        queuedToUpstream.push(text);
      }
    };

    const cleanupBridge = () => {
      activeSockets.delete(socket);
      activeUpstreams.delete(upstream);
      if (upstream.readyState === WebSocket.CONNECTING || upstream.readyState === WebSocket.OPEN) {
        try {
          upstream.close();
        } catch {}
      }
      if (!socket.destroyed) {
        socket.destroy();
      }
    };

    upstream.addEventListener('open', () => {
      while (queuedToUpstream.length > 0 && upstream.readyState === WebSocket.OPEN) {
        upstream.send(queuedToUpstream.shift());
      }
    });

    upstream.addEventListener('message', (event) => {
      if (socket.destroyed) return;
      const rawText = typeof event.data === 'string' ? event.data : Buffer.from(event.data).toString('utf8');
      let outText = rawText;
      try {
        const msg = JSON.parse(rawText);
        if (typeof msg?.id === 'number' && internalCmdIds.has(msg.id)) {
          internalCmdIds.delete(msg.id);
          return;
        }
        if (typeof msg?.sessionId === 'string' && droppedSessionIds.has(msg.sessionId)) {
          return;
        }
        if (msg?.method === 'Target.attachedToTarget') {
          const info = msg.params?.targetInfo;
          const targetUrl = typeof info?.url === 'string' ? info.url.trim() : '';
          if (info?.type === 'page' && targetUrl === '') {
            const droppedSid = msg.params?.sessionId;
            if (typeof droppedSid === 'string' && droppedSid) {
              droppedSessionIds.add(droppedSid);
              if (msg.params?.waitingForDebugger) {
                sendUpstream(
                  JSON.stringify({
                    id: allocInternalId(),
                    sessionId: droppedSid,
                    method: 'Runtime.runIfWaitingForDebugger',
                  }),
                );
              }
              sendUpstream(
                JSON.stringify({
                  id: allocInternalId(),
                  method: 'Target.detachFromTarget',
                  params: { sessionId: droppedSid },
                }),
              );
            }
            return;
          }
        }
        if (msg?.method === 'Target.detachedFromTarget') {
          const detachedSid = msg.params?.sessionId;
          if (typeof detachedSid === 'string' && droppedSessionIds.has(detachedSid)) {
            droppedSessionIds.delete(detachedSid);
            return;
          }
        }
        if (Array.isArray(msg?.result?.targetInfos)) {
          const filtered = msg.result.targetInfos.filter(
            (info) => !(info?.type === 'page' && String(info?.url ?? '').trim() === ''),
          );
          if (filtered.length !== msg.result.targetInfos.length) {
            outText = JSON.stringify({
              ...msg,
              result: { ...msg.result, targetInfos: filtered },
            });
          }
        }
      } catch {}
      socket.write(encodeCdpServerWsFrame(0x1, Buffer.from(outText, 'utf8')));
    });

    upstream.addEventListener('close', cleanupBridge);
    upstream.addEventListener('error', cleanupBridge);

    let pendingBuffer = head.length > 0 ? Buffer.from(head) : Buffer.alloc(0);
    let fragmentedChunks = [];
    let fragmentedOpcode = null;

    const processBuffer = () => {
      while (pendingBuffer.length > 0) {
        let frame;
        try {
          frame = decodeCdpClientWsFrame(pendingBuffer);
        } catch {
          cleanupBridge();
          return;
        }
        if (!frame) break;
        pendingBuffer = pendingBuffer.subarray(frame.bytesConsumed);

        if (frame.opcode === 0x8) {
          cleanupBridge();
          return;
        }
        if (frame.opcode === 0x9) {
          if (!socket.destroyed) {
            socket.write(encodeCdpServerWsFrame(0x0a, frame.payload));
          }
          continue;
        }
        if (frame.opcode === 0x0a) {
          continue;
        }
        if (frame.opcode === 0x1 || frame.opcode === 0x2) {
          if (frame.fin) {
            sendUpstream(frame.payload.toString('utf8'));
          } else {
            fragmentedOpcode = frame.opcode;
            fragmentedChunks = [frame.payload];
          }
        } else if (frame.opcode === 0x0 && fragmentedOpcode !== null) {
          fragmentedChunks.push(frame.payload);
          if (frame.fin) {
            const fullText = Buffer.concat(fragmentedChunks).toString('utf8');
            fragmentedChunks = [];
            fragmentedOpcode = null;
            sendUpstream(fullText);
          }
        }
      }
    };

    socket.on('data', (chunk) => {
      pendingBuffer = Buffer.concat([pendingBuffer, chunk]);
      processBuffer();
    });
    socket.on('close', cleanupBridge);
    socket.on('error', cleanupBridge);

    if (pendingBuffer.length > 0) {
      processBuffer();
    }
  });

  await new Promise((resolveListen, rejectListen) => {
    server.once('error', rejectListen);
    server.listen(0, '127.0.0.1', () => {
      server.off('error', rejectListen);
      resolveListen();
    });
  });

  const address = server.address();
  if (!address || typeof address === 'string') {
    server.close();
    throw new Error('Failed to bind filtered CDP proxy on 127.0.0.1');
  }

  let closed = false;
  const close = async () => {
    if (closed) return;
    closed = true;
    for (const ws of [...activeUpstreams]) {
      try {
        ws.close();
      } catch {}
    }
    activeUpstreams.clear();
    for (const sock of [...activeSockets]) {
      try {
        sock.destroy();
      } catch {}
    }
    activeSockets.clear();
    await new Promise((done) => {
      server.close(() => done());
    });
  };

  return {
    wsEndpoint: `ws://127.0.0.1:${address.port}/devtools/browser/filtered`,
    close,
  };
}

/**
 * Evaluate a predicate on a Playwright page with a bounded timeout so an
 * unresponsive internal or background Electron target never causes a 30s hang.
 */
async function probePageDesktopBridge(candidate, timeoutMs = 3_000) {
  let timer = null;
  try {
    return await Promise.race([
      candidate
        .evaluate(() => Boolean(window.elloDesktop && window.elloDesktop.isElectron === true))
        .catch(() => false),
      new Promise((resolvePromise) => {
        timer = setTimeout(() => resolvePromise(false), timeoutMs);
      }),
    ]);
  } finally {
    if (timer !== null) {
      clearTimeout(timer);
    }
  }
}

/**
 * Connect Playwright over CDP to the main Electron workbench renderer page.
 * Routes through a loopback filtering proxy that skips Electron 40 internal
 * targets with `url === ""` (which would otherwise hang `connectOverCDP` for
 * 30s), prioritizes pages matching the built workbench `dist/index.html` URL
 * exposing `window.elloDesktop.isElectron === true`, and never selects guest
 * `file://` `WebContentsView` tabs as the workbench target.
 */
async function connectWorkbenchOverCdp(state) {
  const playwright = loadPlaywright();
  const proxy = await startFilteredCdpProxy(state.cdpEndpoint);
  let browser;
  try {
    browser = await playwright.chromium.connectOverCDP(proxy.wsEndpoint);
  } catch (err) {
    await proxy.close();
    throw err;
  }

  const origClose = browser.close.bind(browser);
  browser.close = async (...args) => {
    try {
      return await origClose(...args);
    } finally {
      await proxy.close();
    }
  };
  browser.on('disconnected', () => {
    void proxy.close();
  });

  let workbenchPage = null;
  let mainAppUrlFallback = null;
  const candidates = [];
  for (const context of browser.contexts()) {
    for (const candidate of context.pages()) {
      const candidateUrl = typeof candidate.url === 'function' ? candidate.url().trim() : '';
      if (!candidateUrl || candidateUrl.startsWith('devtools://')) {
        continue;
      }
      if (isMainWorkbenchAppUrl(candidateUrl)) {
        candidates.unshift(candidate);
      } else {
        candidates.push(candidate);
      }
    }
  }
  for (const candidate of candidates) {
    const candidateUrl = candidate.url();
    if (!mainAppUrlFallback && isMainWorkbenchAppUrl(candidateUrl)) {
      mainAppUrlFallback = candidate;
    }
    if (await probePageDesktopBridge(candidate)) {
      workbenchPage = candidate;
      break;
    }
  }
  workbenchPage = workbenchPage ?? mainAppUrlFallback;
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

function removeExternalSampleRepoSafely(sampleRepoRoot, hostHomeReal) {
  if (!sampleRepoRoot || typeof sampleRepoRoot !== 'string' || !existsSync(sampleRepoRoot)) {
    return;
  }
  const cacheDir = join(hostHomeReal, '.cache');
  const realCache = existsSync(cacheDir) ? realpathSync(cacheDir) : cacheDir;
  const allowedPrefix = `${realCache}${sep}ello-verify-repo-`;
  const resolvedRoot = resolveCandidatePathNoCreate(sampleRepoRoot);
  if (resolvedRoot.startsWith(allowedPrefix)) {
    rmSync(resolvedRoot, { recursive: true, force: true });
  }
}

async function cmdLaunch(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const rawEvidenceDir = flags['evidence-dir'] ?? process.env.ELLO_VERIFY_EVIDENCE_DIR;
  const skipBuild = Boolean(flags['skip-build']);
  const autoConnect = !flags['stay-on-connect-screen'];

  const { stateCandidate, evidenceCandidate, protectedPaths } = validateIsolatedDirsBeforeCreate(
    rawStateDir,
    rawEvidenceDir,
  );

  if (existsSync(stateCandidate)) {
    const realExistingStateDir = realpathSync(stateCandidate);
    const { parsedState, parsedSentinel } = readVerifiedStateOrSentinel(realExistingStateDir);
    if (!parsedState && !parsedSentinel) {
      const entries = readdirSync(realExistingStateDir);
      if (entries.length > 0) {
        throw new Error(
          `Refusing to overwrite non-empty --state-dir lacking state.json or ${SENTINEL_FILENAME}: ${realExistingStateDir}`,
        );
      }
    }
    if (parsedState) {
      const tokenFile = resolveApiTokenFile(parsedState.elloHome);
      if (
        isPidAlive(parsedState.servePid) &&
        isPidAlive(parsedState.electronPid) &&
        existsSync(tokenFile)
      ) {
        const token = readFileSync(tokenFile, 'utf8').trim();
        const health = await apiRequest(parsedState.apiPort, token, '/v1/health').catch(() => null);
        if (health && health.ok && health.json?.db_ok === true) {
          process.stdout.write(`${JSON.stringify({ reused: true, ...parsedState }, null, 2)}\n`);
          return;
        }
      }
    }
    if (parsedState || parsedSentinel) {
      await performCleanup({
        'state-dir': realExistingStateDir,
        'evidence-dir': evidenceCandidate,
        'preserve-state-root': true,
      });
    }
  }

  const stateDir = ensureRealDirectory(rawStateDir);
  const evidenceDir = ensureRealDirectory(rawEvidenceDir);
  const sentinelPath = join(stateDir, SENTINEL_FILENAME);

  for (const staleName of [
    'state.json',
    'server-ready.json',
    'daemon-ready.json',
    'daemon-config.json',
    'telemetry.jsonl',
    'ello-server.log',
    'ello-serve.log',
    'electron-daemon.log',
  ]) {
    const staleFile = join(stateDir, staleName);
    if (existsSync(staleFile)) {
      rmSync(staleFile, { force: true });
    }
  }

  let sampleRepoRoot = null;
  let sampleRepoDir = null;
  if (isWithinAllowedBrowseRoots(stateDir, protectedPaths.hostHomeReal)) {
    sampleRepoDir = ensureRealDirectory(join(stateDir, 'sample-repo'));
  } else {
    const cacheBase = ensureRealDirectory(join(protectedPaths.hostHomeReal, '.cache'));
    sampleRepoRoot = realpathSync(mkdtempSync(join(cacheBase, 'ello-verify-repo-')));
    sampleRepoDir = ensureRealDirectory(join(sampleRepoRoot, 'sample-repo'));
  }

  writeJsonAtomic(sentinelPath, {
    sentinel: SENTINEL_MAGIC,
    stateDir,
    evidenceDir,
    sampleRepoRoot,
    createdByPid: process.pid,
    createdAt: new Date().toISOString(),
  });

  let servePid = null;
  let daemonPid = null;
  let elloHome = null;
  let userDataDir = null;
  const secretsForRedaction = [];

  try {
    mkdirSync(join(evidenceDir, 'screenshots'), { recursive: true });
    mkdirSync(join(evidenceDir, 'logs'), { recursive: true });

    const baselineFile = join(stateDir, 'home-ello-baseline.json');
    writeJsonAtomic(baselineFile, snapshotDirectoryManifest(join(homedir(), '.ello')));

    initSampleGitRepo(sampleRepoDir);
    const serverBinary = ensureWorktreeDependenciesAndBuild(skipBuild);

    elloHome = ensureRealDirectory(join(stateDir, 'ello-home'));
    chmodSync(elloHome, 0o700);
    userDataDir = ensureRealDirectory(join(stateDir, 'electron-user-data'));

    const [apiPort, cdpPort] = await allocateFreePorts(2, new Set([8765, 18421]));
    const { yaml, electronPortHint, extraEnv, modelsSource } = buildServerConfigYaml(apiPort, elloHome);
    secretsForRedaction.push(...Object.values(extraEnv));

    const configYamlPath = join(elloHome, 'config.yaml');
    writeFileSync(configYamlPath, yaml, { mode: 0o600 });
    writeFileSync(join(elloHome, 'config.toml'), electronPortHint, { mode: 0o600 });

    const serverReadyFile = join(stateDir, 'server-ready.json');
    const serveLogPath = join(stateDir, 'ello-server.log');
    const serveLogFd = openSync(serveLogPath, 'a');
    const serveEnv = {
      ...process.env,
      PATH: buildAugmentedPath(),
      ELLO_HOME: elloHome,
      ELLO_DATA_DIR: elloHome,
      ELLO_CONFIG: configYamlPath,
      ELLO_SERVER_ADDR: `127.0.0.1:${apiPort}`,
      ANTHROPIC_MODEL: process.env.ANTHROPIC_MODEL || 'kimi-code-cn/k3[1m]',
      ...extraEnv,
    };
    delete serveEnv.ELLO_API_TOKEN;

    const serveProc = spawn(
      serverBinary,
      [
        'serve',
        '--config',
        configYamlPath,
        '--data-dir',
        elloHome,
        '--addr',
        `127.0.0.1:${apiPort}`,
        '--ready-file',
        serverReadyFile,
      ],
      {
        cwd: stateDir,
        env: serveEnv,
        detached: true,
        stdio: ['ignore', serveLogFd, serveLogFd],
      },
    );
    serveProc.unref();
    servePid = serveProc.pid ?? null;
    if (!servePid) {
      throw new Error('Failed to spawn ello-server serve');
    }

    let apiToken = '';
    let serveReady = false;
    const serveDeadline = Date.now() + 45_000;
    while (Date.now() < serveDeadline) {
      if (!isProcessGroupAlive(servePid)) {
        const rawLog = existsSync(serveLogPath) ? readFileSync(serveLogPath, 'utf8') : '';
        throw new Error(`ello-server serve exited early:\n${redactText(rawLog, secretsForRedaction)}`);
      }
      const tokenFile = resolveApiTokenFile(elloHome);
      if (existsSync(tokenFile)) {
        apiToken = readFileSync(tokenFile, 'utf8').trim();
        if (apiToken) {
          secretsForRedaction.push(apiToken);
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
      const rawLog = existsSync(serveLogPath) ? readFileSync(serveLogPath, 'utf8') : '';
      throw new Error(
        `Timed out waiting for ello-server serve on port ${apiPort}:\n${redactText(rawLog, secretsForRedaction)}`,
      );
    }

    let hostBridgeTicket = '';
    const ticketRes = await apiRequest(apiPort, apiToken, '/v1/auth/stream-ticket', {
      method: 'POST',
    }).catch(() => null);
    if (ticketRes?.ok && typeof ticketRes.json?.ticket === 'string') {
      hostBridgeTicket = ticketRes.json.ticket;
      secretsForRedaction.push(hostBridgeTicket);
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
    daemonPid = daemonProc.pid ?? null;
    if (!daemonPid) {
      throw new Error('Failed to spawn electron-daemon.mjs');
    }

    let daemonReady = null;
    const daemonDeadline = Date.now() + 45_000;
    while (Date.now() < daemonDeadline) {
      if (!isPidAlive(daemonPid)) {
        const daemonLog = existsSync(daemonLogPath) ? readFileSync(daemonLogPath, 'utf8') : '';
        throw new Error(`electron-daemon exited early:\n${redactText(daemonLog, secretsForRedaction)}`);
      }
      if (existsSync(daemonReadyFile)) {
        daemonReady = JSON.parse(readFileSync(daemonReadyFile, 'utf8'));
        break;
      }
      await sleep(250);
    }
    if (!daemonReady) {
      const daemonLog = existsSync(daemonLogPath) ? readFileSync(daemonLogPath, 'utf8') : '';
      throw new Error(
        `Timed out waiting for Electron 40 readiness:\n${redactText(daemonLog, secretsForRedaction)}`,
      );
    }

    if (existsSync(daemonConfigFile)) {
      unlinkSync(daemonConfigFile);
    }

    const state = {
      repoRoot: REPO_ROOT,
      serverBinary,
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
      serveLockPid: null,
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

    writeJsonAtomic(join(stateDir, 'state.json'), state);
    process.stdout.write(`${JSON.stringify(state, null, 2)}\n`);
  } catch (err) {
    if (userDataDir) {
      await terminateMatchingElectronChildren(userDataDir);
    }
    if (daemonPid) {
      await terminateProcessGroupVerified(daemonPid, (members) =>
        members.some((m) => m.command.includes(DAEMON_SCRIPT) && m.command.includes(stateDir)),
      );
    }
    if (servePid) {
      await terminateProcessGroupVerified(
        servePid,
        (members) =>
          members.some(
            (m) =>
              /\bello-server(?:\.exe)?\s+serve\b/.test(m.command) ||
              processReferencesIsolatedPath(m.pid, [stateDir, elloHome]),
          ),
      );
    }
    removeExternalSampleRepoSafely(sampleRepoRoot, protectedPaths.hostHomeReal);
    throw err;
  }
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

  const serveGroupAlive = isProcessGroupAlive(state.servePgid ?? state.servePid);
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

  recordCheck(
    'process_and_port_ownership',
    serveGroupAlive && daemonAlive && electronAlive && electronOwned && portOwned,
    {
      servePid: state.servePid,
      serveGroupAlive,
      serveLockPid: lockPid,
      apiPort: state.apiPort,
      apiListeners,
      portOwned,
      daemonPid: state.daemonPid,
      daemonAlive,
      electronPid: state.electronPid,
      electronAlive,
      electronOwned,
    },
  );

  const tokenFile = resolveApiTokenFile(state.elloHome);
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
    const versions = querySqliteReadOnly(
      dbPath,
      'SELECT version_id, is_applied FROM goose_db_version ORDER BY id DESC LIMIT 1;',
    );
    const tables = querySqliteReadOnly(
      dbPath,
      "SELECT COUNT(*) AS count FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version';",
    );
    const fkViolations = querySqliteReadOnly(dbPath, 'PRAGMA foreign_key_check;');
    const tableCount = Number(tables[0]?.count ?? 0);
    const latestVersion = versions[0] ?? null;
    const gooseVersionId = latestVersion?.version_id ?? null;
    const isApplied = Number(latestVersion?.is_applied ?? 0) === 1;
    dbOk = Boolean(gooseVersionId) && isApplied && tableCount >= 43 && fkViolations.length === 0;
    dbDetail = {
      dbPath,
      gooseVersionId,
      isApplied,
      tableCount,
      fkViolationCount: fkViolations.length,
    };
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

  const claudeModelIds = Array.isArray(claudeItem?.models)
    ? claudeItem.models.map((model) => model.model_id ?? model.id).filter(Boolean)
    : [];
  const claudeHasKimiK3 = claudeModelIds.includes('kimi-code-cn/k3[1m]');
  const claudeHasKimiK31Pro = claudeModelIds.includes('kimi-code-cn/k3.1-pro[1m]');
  const claudeHasZaiModel = claudeModelIds.includes('zai/glm-5.4[1m]');
  const claudeHasVerifiedModel = claudeHasKimiK3 || claudeHasKimiK31Pro || claudeHasZaiModel;
  const claudeOk = Boolean(claudeItem?.installed && claudeItem?.healthy && claudeHasVerifiedModel);
  const agyOk = Boolean(agyItem?.installed && agyItem?.healthy);
  const nativeModels = Array.isArray(nativeItem?.models) ? nativeItem.models : [];
  const nativeUsingSmokeFallback =
    state.modelsSource === 'smoke_fallback' ||
    (nativeModels.length > 0 &&
      nativeModels.every((model) => (model.model_id ?? model.id) === 'smoke-noop'));
  const nativeOk = Boolean(
    nativeItem?.installed &&
      nativeItem?.healthy &&
      nativeModels.length > 0 &&
      !nativeUsingSmokeFallback,
  );

  recordCheck('engines_auth_ready', claudeOk && agyOk && nativeOk, {
    claude: {
      installed: claudeItem?.installed ?? false,
      healthy: claudeItem?.healthy ?? false,
      authMode: claudeItem?.auth_mode ?? null,
      cliVersion: claudeItem?.cli_version ?? null,
      hasKimiK3_1m: claudeHasKimiK3,
      hasKimiK31Pro_1m: claudeHasKimiK31Pro,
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
      healthy: Boolean(nativeItem?.healthy && !nativeUsingSmokeFallback),
      authMode: nativeUsingSmokeFallback ? 'smoke_fallback_unauthenticated' : (nativeItem?.auth_mode ?? null),
      modelsSource: state.modelsSource ?? null,
      smokeFallback: nativeUsingSmokeFallback,
      modelCount: nativeModels.length,
      message: nativeUsingSmokeFallback
        ? 'Native engine is using unauthenticated smoke-noop fallback credentials; configure ~/.ello/models.json or .env.live'
        : (nativeItem?.message ?? null),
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
  const browserTabId = typeof flags['browser-tab-id'] === 'string' ? flags['browser-tab-id'].trim() : null;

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
      const pngBytes = decodeBrowserScreenshotPayload(captured, browserTabId);
      const webviewPath = join(state.evidenceDir, 'screenshots', `${slug}-webview.png`);
      writeFileSync(webviewPath, pngBytes);
      result.webviewScreenshotPath = webviewPath;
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
      'SELECT id, name, default_harness_id, default_model, default_permission_mode, tools_config_json, allowed_skills_json, soul_revision FROM bots ORDER BY created_at ASC;',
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
      'SELECT id, parent_item_id, owner_bot_id, origin_bot_id, session_id, title, status, priority, waiting_note, created_at, updated_at, closed_at FROM work_items ORDER BY created_at ASC;',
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

  const tokenFile = resolveApiTokenFile(state.elloHome);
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
      const pngBytes = decodeBrowserScreenshotPayload(captured, browserTabId);
      mkdirSync(join(state.evidenceDir, 'screenshots'), { recursive: true });
      const filePath = join(state.evidenceDir, 'screenshots', `${slug}.png`);
      writeFileSync(filePath, pngBytes);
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

async function performCleanup(flags) {
  const rawStateDir = flags['state-dir'] ?? process.env.ELLO_VERIFY_STATE_DIR;
  const fallbackEvidenceDir = flags['evidence-dir'] ?? process.env.ELLO_VERIFY_EVIDENCE_DIR;
  if (!rawStateDir || typeof rawStateDir !== 'string') {
    throw new Error('Missing --state-dir <path> (or ELLO_VERIFY_STATE_DIR)');
  }

  const protectedPaths = resolveProtectedPaths();
  const stateCandidate = resolveCandidatePathNoCreate(rawStateDir);
  assertSafeIsolatedCandidate(stateCandidate, '--state-dir', protectedPaths);

  if (fallbackEvidenceDir && typeof fallbackEvidenceDir === 'string') {
    const evidenceCandidate = resolveCandidatePathNoCreate(fallbackEvidenceDir);
    assertSafeIsolatedCandidate(evidenceCandidate, '--evidence-dir', protectedPaths);
    if (pathsOverlap(stateCandidate, evidenceCandidate)) {
      throw new Error(
        `Refusing cleanup because --state-dir (${stateCandidate}) overlaps --evidence-dir (${evidenceCandidate})`,
      );
    }
  }

  if (!existsSync(stateCandidate)) {
    const evidenceFiles =
      fallbackEvidenceDir && existsSync(fallbackEvidenceDir)
        ? snapshotDirectoryManifest(fallbackEvidenceDir).entries.map((e) => e.relPath)
        : [];
    return {
      ok: true,
      alreadyClean: true,
      stateDirRemoved: true,
      evidenceDir: fallbackEvidenceDir ? resolveCandidatePathNoCreate(fallbackEvidenceDir) : null,
      preservedEvidenceFiles: evidenceFiles,
    };
  }

  const realStateDir = realpathSync(stateCandidate);
  assertSafeIsolatedCandidate(realStateDir, '--state-dir', protectedPaths);

  const { parsedState, parsedSentinel } = readVerifiedStateOrSentinel(realStateDir);
  if (!parsedState && !parsedSentinel) {
    throw new Error(
      `Refusing to delete unverified directory lacking state.json and ${SENTINEL_FILENAME}: ${realStateDir}`,
    );
  }

  const evidenceDir =
    parsedState?.evidenceDir ??
    parsedSentinel?.evidenceDir ??
    (fallbackEvidenceDir ? resolveCandidatePathNoCreate(fallbackEvidenceDir) : null);

  if (evidenceDir && pathsOverlap(realStateDir, resolveCandidatePathNoCreate(evidenceDir))) {
    throw new Error(
      `Refusing cleanup because stateDir (${realStateDir}) overlaps evidenceDir (${evidenceDir})`,
    );
  }

  if (!parsedState) {
    const partialUserData = join(realStateDir, 'electron-user-data');
    if (existsSync(partialUserData)) {
      await terminateMatchingElectronChildren(partialUserData);
    }
    const partialLockFile = join(realStateDir, 'ello-home', 'run', 'serve.lock');
    if (existsSync(partialLockFile)) {
      try {
        const partialLockPid = JSON.parse(readFileSync(partialLockFile, 'utf8')).pid ?? null;
        if (partialLockPid && isPidAlive(partialLockPid)) {
          await terminateSinglePidVerified(partialLockPid, (pid) =>
            processReferencesIsolatedPath(pid, [realStateDir]),
          );
        }
      } catch {}
    }
    removeExternalSampleRepoSafely(parsedSentinel.sampleRepoRoot, protectedPaths.hostHomeReal);
    if (flags['preserve-state-root']) {
      for (const childName of readdirSync(realStateDir)) {
        rmSync(join(realStateDir, childName), { recursive: true, force: true });
      }
    } else {
      rmSync(realStateDir, { recursive: true, force: true });
    }
    const evidenceFiles =
      evidenceDir && existsSync(evidenceDir)
        ? snapshotDirectoryManifest(evidenceDir).entries.map((e) => e.relPath)
        : [];
    return {
      ok: true,
      alreadyClean: false,
      cleanedPartialSentinelOnly: true,
      stateDirRemoved: !existsSync(realStateDir),
      sampleRepoRemoved:
        !parsedSentinel.sampleRepoRoot || !existsSync(parsedSentinel.sampleRepoRoot),
      evidenceDir,
      preservedEvidenceFiles: evidenceFiles,
    };
  }

  const state = parsedState;
  const secretsToScrub = [];
  const tokenFile = resolveApiTokenFile(state.elloHome);
  if (existsSync(tokenFile)) {
    const tok = readFileSync(tokenFile, 'utf8').trim();
    if (tok) secretsToScrub.push(tok);
  }
  const daemonConfigFile = join(realStateDir, 'daemon-config.json');
  if (existsSync(daemonConfigFile)) {
    try {
      const cfg = JSON.parse(readFileSync(daemonConfigFile, 'utf8'));
      if (typeof cfg.hostBridgeTicket === 'string' && cfg.hostBridgeTicket) {
        secretsToScrub.push(cfg.hostBridgeTicket);
      }
    } catch {}
  }

  if (evidenceDir) {
    mkdirSync(join(evidenceDir, 'logs'), { recursive: true });
    if (existsSync(state.telemetryFile)) {
      const redactedTelemetry = redactMultiline(
        readFileSync(state.telemetryFile, 'utf8'),
        secretsToScrub,
      );
      writeFileSync(join(evidenceDir, 'logs', 'telemetry.jsonl'), redactedTelemetry, 'utf8');
    }
    if (existsSync(state.serveLogPath)) {
      const redactedServeLog = redactMultiline(
        readFileSync(state.serveLogPath, 'utf8'),
        secretsToScrub,
      );
      writeFileSync(join(evidenceDir, 'logs', 'ello-server.log'), redactedServeLog, 'utf8');
    }
    if (existsSync(state.daemonLogPath)) {
      const redactedDaemonLog = redactMultiline(
        readFileSync(state.daemonLogPath, 'utf8'),
        secretsToScrub,
      );
      writeFileSync(join(evidenceDir, 'logs', 'electron-daemon.log'), redactedDaemonLog, 'utf8');
    }
  }

  let lockPid = state.serveLockPid ?? null;
  const lockFile = join(state.elloHome, 'run', 'serve.lock');
  if (existsSync(lockFile)) {
    try {
      lockPid = JSON.parse(readFileSync(lockFile, 'utf8')).pid ?? lockPid;
    } catch {}
  }

  const userDataFlag = `--user-data-dir=${state.userDataDir}`;
  if (state.electronPid) {
    await terminateSinglePidVerified(state.electronPid, (_pid, cmd) => cmd.includes(userDataFlag));
  }
  await terminateMatchingElectronChildren(state.userDataDir);

  const isolatedPrefixes = [realStateDir, state.elloHome, state.userDataDir, state.sampleRepoDir];
  const daemonGroup = state.daemonPgid ?? state.daemonPid;
  if (daemonGroup) {
    await terminateProcessGroupVerified(daemonGroup, (members) =>
      members.some(
        (m) =>
          (m.command.includes(DAEMON_SCRIPT) && m.command.includes(realStateDir)) ||
          m.command.includes(userDataFlag) ||
          processReferencesIsolatedPath(m.pid, isolatedPrefixes),
      ),
    );
  }

  const serveGroup = state.servePgid ?? state.servePid;
  if (serveGroup) {
    await terminateProcessGroupVerified(serveGroup, (members) =>
      members.some(
        (m) =>
          (m.pid === state.servePid && /\bello-server(?:\.exe)?\s+serve\b/.test(m.command)) ||
          (lockPid !== null && m.pid === lockPid && /\bello-server(?:\.exe)?\s+serve\b/.test(m.command)) ||
          processReferencesIsolatedPath(m.pid, isolatedPrefixes),
      ),
    );
  }

  if (lockPid && isPidAlive(lockPid)) {
    await terminateSinglePidVerified(lockPid, (pid) =>
      processReferencesIsolatedPath(pid, isolatedPrefixes),
    );
  }

  for (const port of [state.apiPort, state.cdpPort]) {
    for (const listenerPid of listPortListeners(port)) {
      const procEntry = readProcessTable().byPid.get(listenerPid);
      const belongsToRecordedGroup =
        procEntry !== undefined &&
        (procEntry.pgid === serveGroup || procEntry.pgid === daemonGroup);
      await terminateSinglePidVerified(
        listenerPid,
        (pid, cmd) =>
          belongsToRecordedGroup ||
          cmd.includes(userDataFlag) ||
          cmd.includes(realStateDir) ||
          processReferencesIsolatedPath(pid, isolatedPrefixes),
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

  const externalRepoRoot = state.sampleRepoRoot ?? parsedSentinel?.sampleRepoRoot ?? null;
  removeExternalSampleRepoSafely(externalRepoRoot, protectedPaths.hostHomeReal);

  if (flags['preserve-state-root']) {
    for (const childName of readdirSync(realStateDir)) {
      rmSync(join(realStateDir, childName), { recursive: true, force: true });
    }
  } else {
    rmSync(realStateDir, { recursive: true, force: true });
  }

  const remainingApiListeners = listPortListeners(state.apiPort);
  const remainingCdpListeners = listPortListeners(state.cdpPort);
  const pidsExited =
    !isProcessGroupAlive(serveGroup) &&
    !isProcessGroupAlive(daemonGroup) &&
    !isPidAlive(state.electronPid) &&
    (!lockPid || !isPidAlive(lockPid));

  const evidenceExists = Boolean(
    evidenceDir && existsSync(evidenceDir) && statSync(evidenceDir).isDirectory(),
  );
  const preservedFiles = evidenceExists
    ? snapshotDirectoryManifest(evidenceDir).entries.map((entry) => entry.relPath)
    : [];

  const cleanupReport = {
    ok:
      pidsExited &&
      remainingApiListeners.length === 0 &&
      remainingCdpListeners.length === 0 &&
      hostElloUnchanged &&
      (!existsSync(realStateDir) || Boolean(flags['preserve-state-root'])) &&
      (!externalRepoRoot || !existsSync(externalRepoRoot)) &&
      evidenceExists &&
      preservedFiles.length > 0,
    cleanedAt: new Date().toISOString(),
    pidsExited,
    terminated: {
      servePid: state.servePid,
      servePgid: serveGroup,
      serveLockPid: lockPid,
      daemonPid: state.daemonPid,
      daemonPgid: daemonGroup,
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
    stateDirRemoved: !existsSync(realStateDir),
    sampleRepoRemoved: !externalRepoRoot || !existsSync(externalRepoRoot),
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

  return cleanupReport;
}

async function cmdCleanup(flags) {
  const cleanupReport = await performCleanup(flags);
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
