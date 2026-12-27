import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import ts from 'typescript';
import { describe, expect, it } from 'vitest';

/**
 * 静态头像 URL 清洗防回退守卫（Node project，基于 TypeScript AST）：
 * 使用 `ts.createSourceFile` 扫描 `src/` 下全部 `.ts` 与 `.tsx` 源码（排除本测试、
 * `components/bot-avatar/avatar-ref.ts` 与生成的 `schema.d.ts`），
 * 断言不存在将未清洗的 `.avatar_ref` / `avatarRef` 直接绑定进 JSX `<img src={...}>`、
 * `.src = ...`、`background` / `backgroundImage` 样式属性或 CSS `url(${...})` 模板插值的不安全用法。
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
  /^(?:[A-Za-z0-9_$]*avatar_ref|[A-Za-z0-9_$]*[Aa]vatarRef)$/;

const SAFE_SANITIZER_NAMES = new Set([
  'sanitizeAvatarRef',
  'resolveBotAvatarWithFallback',
  'resolveBotAvatarSrc',
]);

const CSS_URL_PREFIX_RE = /url\(\s*['"]?\s*$/i;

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

function getCalleeName(expr: ts.Expression): string | null {
  if (ts.isIdentifier(expr)) return expr.text;
  if (ts.isPropertyAccessExpression(expr)) return expr.name.text;
  return null;
}

function getPropertyKeyName(name: ts.PropertyName): string | null {
  if (ts.isIdentifier(name)) return name.text;
  if (ts.isStringLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name)) {
    return name.text;
  }
  if (
    ts.isComputedPropertyName(name) &&
    (ts.isStringLiteral(name.expression) ||
      ts.isNoSubstitutionTemplateLiteral(name.expression))
  ) {
    return name.expression.text;
  }
  return null;
}

/**
 * 递归检查表达式 AST 是否引用了未经安全清洗函数包裹的 `avatar_ref` / `avatarRef` 标识符或属性。
 * 遇到 `sanitizeAvatarRef(...)` / `resolveBotAvatarWithFallback(...)` / `resolveBotAvatarSrc(...)` 调用时停止向下遍历，
 * 从而能精准区分 `sanitizeAvatarRef(a) ?? fallback`（安全）与 `sanitizeAvatarRef(a) ?? bot.avatar_ref`（不安全）。
 */
function hasUnsanitizedAvatarRef(node: ts.Node): boolean {
  if (ts.isTypeNode(node)) {
    return false;
  }

  if (ts.isCallExpression(node)) {
    const calleeName = getCalleeName(node.expression);
    if (calleeName && SAFE_SANITIZER_NAMES.has(calleeName)) {
      return false;
    }
    if (hasUnsanitizedAvatarRef(node.expression)) {
      return true;
    }
    return node.arguments.some((arg) => hasUnsanitizedAvatarRef(arg));
  }

  if (
    ts.isAsExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isTypeAssertionExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isParenthesizedExpression(node)
  ) {
    return hasUnsanitizedAvatarRef(node.expression);
  }

  if (ts.isPropertyAccessExpression(node)) {
    if (AVATAR_REF_TOKEN_RE.test(node.name.text)) {
      return true;
    }
    return hasUnsanitizedAvatarRef(node.expression);
  }

  if (ts.isElementAccessExpression(node)) {
    if (
      (ts.isStringLiteral(node.argumentExpression) ||
        ts.isNoSubstitutionTemplateLiteral(node.argumentExpression)) &&
      AVATAR_REF_TOKEN_RE.test(node.argumentExpression.text)
    ) {
      return true;
    }
    return (
      hasUnsanitizedAvatarRef(node.expression) ||
      hasUnsanitizedAvatarRef(node.argumentExpression)
    );
  }

  if (ts.isIdentifier(node)) {
    return AVATAR_REF_TOKEN_RE.test(node.text);
  }

  if (ts.isPropertyAssignment(node)) {
    const computedKeyUnsafe =
      ts.isComputedPropertyName(node.name) &&
      hasUnsanitizedAvatarRef(node.name.expression);
    return computedKeyUnsafe || hasUnsanitizedAvatarRef(node.initializer);
  }

  let found = false;
  ts.forEachChild(node, (child) => {
    if (!found && hasUnsanitizedAvatarRef(child)) {
      found = true;
    }
  });
  return found;
}

function collectCssUrlTemplateViolations(
  template: ts.TemplateExpression,
  sourceFile: ts.SourceFile,
): string[] {
  const hits: string[] = [];
  template.templateSpans.forEach((span, idx) => {
    const prevText =
      idx === 0
        ? template.head.text
        : (template.templateSpans[idx - 1]?.literal.text ?? '');
    if (
      CSS_URL_PREFIX_RE.test(prevText) &&
      hasUnsanitizedAvatarRef(span.expression)
    ) {
      hits.push(`url(\${${span.expression.getText(sourceFile).trim()}})`);
    }
  });
  return hits;
}

export function findUnsafeAvatarRefUsages(
  source: string,
  fileName = 'sample.tsx',
): string[] {
  const scriptKind = fileName.endsWith('.tsx')
    ? ts.ScriptKind.TSX
    : ts.ScriptKind.TS;
  const sourceFile = ts.createSourceFile(
    fileName,
    source,
    ts.ScriptTarget.Latest,
    true,
    scriptKind,
  );
  const violations: string[] = [];
  const reportedTemplates = new Set<ts.TemplateExpression>();

  const visit = (node: ts.Node) => {
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
      if (ts.isIdentifier(node.tagName) && node.tagName.text === 'img') {
        for (const prop of node.attributes.properties) {
          if (
            ts.isJsxAttribute(prop) &&
            ts.isIdentifier(prop.name) &&
            prop.name.text === 'src' &&
            prop.initializer &&
            ts.isJsxExpression(prop.initializer) &&
            prop.initializer.expression &&
            hasUnsanitizedAvatarRef(prop.initializer.expression)
          ) {
            violations.push(
              `<img src={${prop.initializer.expression.getText(sourceFile).trim()}}>`,
            );
          }
        }
      }
    }

    if (ts.isTemplateExpression(node) && !reportedTemplates.has(node)) {
      const urlHits = collectCssUrlTemplateViolations(node, sourceFile);
      if (urlHits.length > 0) {
        reportedTemplates.add(node);
        violations.push(...urlHits);
      }
    }

    if (ts.isPropertyAssignment(node)) {
      const propName = getPropertyKeyName(node.name);
      if (propName === 'background' || propName === 'backgroundImage') {
        const init = node.initializer;
        if (ts.isTemplateExpression(init)) {
          const urlHits = collectCssUrlTemplateViolations(init, sourceFile);
          if (urlHits.length > 0) {
            if (!reportedTemplates.has(init)) {
              reportedTemplates.add(init);
              violations.push(...urlHits);
            }
          } else if (hasUnsanitizedAvatarRef(init)) {
            violations.push(`${propName}: ${init.getText(sourceFile).trim()}`);
          }
        } else if (hasUnsanitizedAvatarRef(init)) {
          violations.push(`${propName}: ${init.getText(sourceFile).trim()}`);
        }
      }
    }

    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isPropertyAccessExpression(node.left)
    ) {
      const lhsName = node.left.name.text;
      if (lhsName === 'src' && hasUnsanitizedAvatarRef(node.right)) {
        violations.push(`.src = ${node.right.getText(sourceFile).trim()}`);
      } else if (
        (lhsName === 'background' || lhsName === 'backgroundImage') &&
        hasUnsanitizedAvatarRef(node.right)
      ) {
        if (
          !ts.isTemplateExpression(node.right) ||
          collectCssUrlTemplateViolations(node.right, sourceFile).length === 0
        ) {
          violations.push(
            `${lhsName}: ${node.right.getText(sourceFile).trim()}`,
          );
        }
      }
    }

    ts.forEachChild(node, visit);
  };

  visit(sourceFile);
  return violations;
}

describe('avatar security guard: no raw avatar_ref / avatarRef in <img> or CSS url()', () => {
  it('flags raw avatar_ref / avatarRef bindings across JSX arrow handlers, comparisons, multi-prop style objects, and partial sanitization while allowing sanitizeAvatarRef and BotAvatar', () => {
    const unsafeSample = `
      // <img src={bot.avatar_ref} /> in comment is ignored
      const a = <img alt="" src={bot.avatar_ref ?? fallback} />;
      const b = <img className="size-8" src={profile.avatarRef} />;
      const c = { backgroundImage: \`url(\${bot.avatar_ref})\` };
      const d = { backgroundImage: rawAvatarRef };
      imgNode.src = createdBotAvatarRef;
      const e = <img onError={() => setBroken(true)} src={bot.avatar_ref} />;
      const f = <img width={a > b ? 32 : 24} src={profile.avatarRef} />;
      const g = (
        <div
          style={{
            color: 'red',
            backgroundImage: makeUrl('cover', bot.avatar_ref),
          }}
        />
      );
      const h = <img src={sanitizeAvatarRef(primary) ?? bot.avatar_ref} />;
    `;
    expect(findUnsafeAvatarRefUsages(unsafeSample)).toEqual([
      '<img src={bot.avatar_ref ?? fallback}>',
      '<img src={profile.avatarRef}>',
      'url(${bot.avatar_ref})',
      'backgroundImage: rawAvatarRef',
      '.src = createdBotAvatarRef',
      '<img src={bot.avatar_ref}>',
      '<img src={profile.avatarRef}>',
      "backgroundImage: makeUrl('cover', bot.avatar_ref)",
      '<img src={sanitizeAvatarRef(primary) ?? bot.avatar_ref}>',
    ]);

    const safeSample = `
      const node1 = <BotAvatar botId={bot.id} avatar={bot.avatar_ref} />;
      const node2 = <img onError={() => setBroken(true)} alt="" src={sanitizeAvatarRef(bot.avatar_ref) ?? fallback} />;
      const node3 = <img width={a > b ? 32 : 24} alt="" src={resolveBotAvatarWithFallback(proposal.avatar_ref, proposal.name)} />;
      const node4 = <div style={{ color: 'red', backgroundImage: \`url(\${sanitizeAvatarRef(bot.avatar_ref) ?? ''})\` }} />;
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
        const hits = findUnsafeAvatarRefUsages(source, relPath);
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
