#!/usr/bin/env node
/**
 * Ello AGY PreToolUse 安全硬护栏：
 * 物理拦截密钥读取（.env.live、.secrets/、~/.ello）、git push、署名行、pkill/killall 与裸 git stash。
 */
import { readFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { basename, join, normalize, sep } from 'node:path';

const HOME = homedir();
const IS_WIN = process.platform === 'win32';

function emit(payload) {
  process.stdout.write(`${JSON.stringify(payload)}\n`);
  process.exit(0);
}

function deny(reason) {
  emit({ decision: 'deny', reason });
}

function forceAsk(reason) {
  emit({ decision: 'force_ask', reason });
}

function allow() {
  emit({ decision: 'allow' });
}

function escapeRegExp(text) {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function stripWindowsExtendedPrefix(rawPath) {
  if (rawPath.startsWith('\\\\?\\UNC\\')) {
    return `\\\\${rawPath.slice(8)}`;
  }
  if (rawPath.startsWith('\\\\?\\') || rawPath.startsWith('\\\\.\\')) {
    return rawPath.slice(4);
  }
  return rawPath;
}

function expandHomePath(rawPath) {
  if (rawPath === '~') {
    return HOME;
  }
  if (rawPath.startsWith('~/') || rawPath.startsWith('~\\')) {
    return join(HOME, rawPath.slice(2));
  }
  return rawPath;
}

function normalizeForComparison(p) {
  const normalized = normalize(p);
  return IS_WIN ? normalized.toLowerCase() : normalized;
}

function checkSensitivePath(rawPath) {
  if (!rawPath) {
    return null;
  }
  const cleaned = stripWindowsExtendedPrefix(String(rawPath).trim());
  if (!cleaned) {
    return null;
  }
  const expanded = expandHomePath(cleaned);
  const norm = normalize(expanded);
  const posixNorm = norm.replaceAll('\\', '/');
  const name = basename(norm);
  const lowerName = name.toLowerCase();
  const lowerPosix = posixNorm.toLowerCase();

  if (
    lowerName === '.env.live' ||
    (lowerPosix.endsWith('/.env.live') && !lowerPosix.endsWith('.env.live.example'))
  ) {
    return '禁止读写 .env.live；运行真实模型测试请直接执行 scripts/run-live.sh。';
  }

  const parts = posixNorm.split('/').filter(Boolean);
  if (parts.some((segment) => (IS_WIN ? segment.toLowerCase() : segment) === '.secrets')) {
    return '禁止读写 .secrets/ 目录中的凭据文件。';
  }

  const homeEllo = normalizeForComparison(join(HOME, '.ello'));
  const cmpNorm = normalizeForComparison(norm);
  const cmpSep = IS_WIN ? '\\' : sep;
  if (cmpNorm === homeEllo || cmpNorm.startsWith(`${homeEllo}${cmpSep}`)) {
    return '禁止读写 ~/.ello（用户真实配置）；live 测试请走 scripts/run-live.sh 的隔离临时目录。';
  }

  return null;
}

function checkCommand(cmd) {
  if (!cmd) {
    return null;
  }
  const text = String(cmd);

  // 1. 禁止读取/打印 .env.live（允许 .env.live.example 与 scripts/run-live.sh）
  const cmdNoExample = text.replaceAll('.env.live.example', '');
  if (/(^|[\s/"'=\\])\.env\.live(\s|$|["'`])/i.test(cmdNoExample)) {
    return '禁止在命令中直接读取或引用 .env.live；运行 live 测试请使用 scripts/run-live.sh。';
  }

  // 2. 禁止读取/查看 .secrets/（允许调用 notify-feishu.sh）
  const cmdNoNotify = text.replaceAll('notify-feishu.sh', '');
  if (/(^|[\s/"'=\\])\.secrets([/\\]|\s|$|["'`])/i.test(cmdNoNotify)) {
    return '禁止在命令中访问 .secrets/ 目录。';
  }

  // 3. 禁止访问 ~/.ello、$HOME/.ello 或 Windows %USERPROFILE%\.ello
  const homeVariants = [
    '~',
    '\\$HOME',
    '\\$\\{HOME\\}',
    '%USERPROFILE%',
    '\\$env:USERPROFILE',
    escapeRegExp(HOME),
  ];
  const homePosix = HOME.replaceAll('\\', '/');
  if (homePosix !== HOME) {
    homeVariants.push(escapeRegExp(homePosix));
  }
  const homeElloPattern = new RegExp(
    `(${homeVariants.join('|')})[/\\\\]\\.ello([/\\\\]|\\s|$|["'\`])`,
    IS_WIN ? 'i' : '',
  );
  if (homeElloPattern.test(text)) {
    return '禁止访问 ~/.ello（用户真实配置）。';
  }

  // 4. 禁止 git commit 带 Co-Authored-By / Signed-off-by
  if (/\bgit\b[^;&|\n]*\bcommit\b/.test(text) && /(co-authored-by|signed-off-by)/i.test(text)) {
    return '严禁在 commit message 中添加 Co-Authored-By 或任何署名行。';
  }

  // 5. 禁止 pkill / killall 按名杀进程
  if (/(^|[;&|\s(])(pkill|killall)\b/.test(text)) {
    return '严禁使用 pkill / killall 按名字杀进程；请记录 PID 后精准 kill。';
  }

  // 6. 禁止裸 git stash（仅允许 list / show）
  const stashRegex = /\bgit\b[^;&|\n]*\bstash\b(.*)$/gm;
  for (const match of text.matchAll(stashRegex)) {
    const tail = (match[1] ?? '').trim();
    if (!/^(list|show)\b/.test(tail)) {
      return '禁止使用裸 git stash（仅允许 git stash list / show）。';
    }
  }

  // 7. 禁止 git push 静默执行（需由用户显式确认；放在所有硬阻断规则之后避免降级绕过）
  if (/\bgit\b[^;&|\n]*\bpush\b/.test(text)) {
    return '__FORCE_ASK__:执行 git push 必须由用户显式确认（Swarm Worker 禁止擅自推送远端）。';
  }

  return null;
}

function main() {
  let payload;
  try {
    const raw = readFileSync(0, 'utf8');
    payload = JSON.parse(raw);
  } catch {
    allow();
    return;
  }

  const toolCall = payload?.toolCall ?? {};
  const name = toolCall.name ?? '';
  const args = toolCall.args ?? {};

  if (name === 'read_file' || name === 'edit_file' || name === 'write_file') {
    const rawPath = args.Path ?? args.path ?? '';
    const reason = checkSensitivePath(String(rawPath));
    if (reason) {
      deny(reason);
    }
  } else if (name === 'run_command') {
    const cmd = args.CommandLine ?? args.command ?? '';
    const reason = checkCommand(String(cmd));
    if (reason) {
      if (reason.startsWith('__FORCE_ASK__:')) {
        forceAsk(reason.slice('__FORCE_ASK__:'.length));
      }
      deny(reason);
    }
  }

  allow();
}

main();
