import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

/**
 * 静态头像 URL 清洗防回退守卫（Node project）：
 * 扫描 `src/` 下全部 `.ts` 与 `.tsx` 源码（排除本测试、`components/bot-avatar/avatar-ref.ts` 与生成的 `schema.d.ts`），
 * 断言不存在将未清洗的 `.avatar_ref` / `avatarRef` 直接绑定进 `<img src={...}>`、`.src = ...`
 * 或裸 CSS `url(...)` / `backgroundImage` 的不安全用法。
 */

const SRC_ROOT = resolve(__dirname, '..');

/** 显式设置充足文件扫描超时，防止并行 CI 磁盘 I/O 抖动误触发默认超时。 */
const FULL_SCAN_TIMEOUT_MS = 30_000;

const EXCLUDED_REL_PATHS = new Set([
  'testing/no-unsafe-avatar-ref.test.ts',
  'components/bot-avatar/avatar-ref.ts',
  'lib/api/schema.d.ts',
]);

const AVATAR_REF_TOKEN_RE =
  /\b(?:[A-Za-z0-9_$]*avatar_ref|[A-Za-z0-9_$]*[Aa]vatarRef)\b/;

const SAFE_SANITIZER_CALL_RE =
  /\b(?:sanitizeAvatarRef|resolveBotAvatarWithFallback|resolveBotAvatarSrc)\s*\(/;

const IMG_TAG_RE = /<img\b[\s\S]*?>/g;
const JSX_SRC_ATTR_RE = /\bsrc\s*=\s*\{([\s\S]*?)\}/;
const CSS_URL_INTERP_RE = /url\(\s*['"`]?\s*\$\{([^}]*)\}/gi;
const BG_IMAGE_STYLE_RE = /\bbackground(?:Image)?\s*:\s*([^\n,;{}]+)/g;
const DOM_SRC_ASSIGN_RE = /\.src\s*=\s*([^\n;]+)/g;

function collectSourceFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const fullPath = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      collectSourceFiles(fullPath, out);
    } else if (
      entry.isFile() &&
      (entry.name.endsWith('.ts') || entry.name.endsWith('.tsx'))
    ) {
      out.push(fullPath);
    }
  }
  return out;
}

function stripComments(source: string): string {
  return source
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|\s)\/\/.*$/gm, '$1');
}

function isUnsanitizedAvatarExpression(expr: string): boolean {
  if (!AVATAR_REF_TOKEN_RE.test(expr)) return false;
  return !SAFE_SANITIZER_CALL_RE.test(expr);
}

export function findUnsafeAvatarRefUsages(source: string): string[] {
  const code = stripComments(source);
  const violations: string[] = [];

  for (const imgMatch of code.matchAll(IMG_TAG_RE)) {
    const tag = imgMatch[0];
    const srcMatch = JSX_SRC_ATTR_RE.exec(tag);
    if (srcMatch?.[1] && isUnsanitizedAvatarExpression(srcMatch[1])) {
      violations.push(`<img src={${srcMatch[1].trim()}}>`);
    }
  }

  for (const urlMatch of code.matchAll(CSS_URL_INTERP_RE)) {
    const expr = urlMatch[1] ?? '';
    if (isUnsanitizedAvatarExpression(expr)) {
      violations.push(`url(\${${expr.trim()}})`);
    }
  }

  for (const bgMatch of code.matchAll(BG_IMAGE_STYLE_RE)) {
    const expr = bgMatch[1] ?? '';
    if (!CSS_URL_INTERP_RE.test(expr) && isUnsanitizedAvatarExpression(expr)) {
      violations.push(`backgroundImage: ${expr.trim()}`);
    }
    CSS_URL_INTERP_RE.lastIndex = 0;
  }

  for (const assignMatch of code.matchAll(DOM_SRC_ASSIGN_RE)) {
    const expr = assignMatch[1] ?? '';
    if (isUnsanitizedAvatarExpression(expr)) {
      violations.push(`.src = ${expr.trim()}`);
    }
  }

  return violations;
}

describe('avatar security guard: no raw avatar_ref / avatarRef in <img> or CSS url()', () => {
  it('flags raw avatar_ref / avatarRef bindings while allowing sanitizeAvatarRef and BotAvatar', () => {
    const unsafeSample = `
      // <img src={bot.avatar_ref} /> in comment is ignored
      const a = <img alt="" src={bot.avatar_ref ?? fallback} />;
      const b = <img className="size-8" src={profile.avatarRef} />;
      const c = { backgroundImage: \`url(\${bot.avatar_ref})\` };
      const d = { backgroundImage: rawAvatarRef };
      imgNode.src = createdBotAvatarRef;
    `;
    expect(findUnsafeAvatarRefUsages(unsafeSample)).toEqual([
      '<img src={bot.avatar_ref ?? fallback}>',
      '<img src={profile.avatarRef}>',
      'url(${bot.avatar_ref})',
      'backgroundImage: rawAvatarRef',
      '.src = createdBotAvatarRef',
    ]);

    const safeSample = `
      const node1 = <BotAvatar botId={bot.id} avatar={bot.avatar_ref} />;
      const node2 = <img alt="" src={sanitizeAvatarRef(bot.avatar_ref) ?? fallback} />;
      const node3 = <img alt="" src={resolveBotAvatarWithFallback(proposal.avatar_ref, proposal.name)} />;
    `;
    expect(findUnsafeAvatarRefUsages(safeSample)).toEqual([]);
  });

  it(
    'verifies all src/**/*.{ts,tsx} files route avatar URLs through sanitizeAvatarRef / BotAvatar',
    () => {
      const files = collectSourceFiles(SRC_ROOT)
        .map((fullPath) => ({
          fullPath,
          relPath: relative(SRC_ROOT, fullPath).replace(/\\/g, '/'),
        }))
        .filter(({ relPath }) => !EXCLUDED_REL_PATHS.has(relPath))
        .sort((a, b) => a.relPath.localeCompare(b.relPath));

      expect(files.length).toBeGreaterThan(0);

      const failures: string[] = [];
      for (const { fullPath, relPath } of files) {
        const source = readFileSync(fullPath, 'utf8');
        const hits = findUnsafeAvatarRefUsages(source);
        if (hits.length > 0) {
          failures.push(`${relPath}: ${hits.join(' | ')}`);
        }
      }

      expect(
        failures,
        failures.length > 0
          ? `Found unsanitized avatar_ref / avatarRef bindings (route through sanitizeAvatarRef or <BotAvatar />):\n${failures.join('\n')}`
          : undefined,
      ).toEqual([]);
    },
    FULL_SCAN_TIMEOUT_MS,
  );
});
