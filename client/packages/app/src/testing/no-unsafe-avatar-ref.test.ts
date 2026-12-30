import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import ts from 'typescript';
import { describe, expect, it } from 'vitest';

/**
 * 静态头像 URL 清洗防回退守卫（Node project，基于 TypeScript AST + 词法作用域污点追踪）：
 * 使用 `ts.createSourceFile` 扫描 `src/` 下全部 `.ts` 与 `.tsx` 源码（排除本测试、
 * `components/bot-avatar/avatar-ref.ts` 与生成的 `schema.d.ts`），
 * 跟踪词法作用域内的重命名解构、局部变量别名、重赋值与对象透传污点（仅经 `sanitizeAvatarRef` /
 * `resolveBotAvatarWithFallback` / `resolveBotAvatarSrc` 清洗后清除污点），
 * 断言不存在将未清洗的 `.avatar_ref` / `avatarRef` 绑定进以下任意危险落地点的写法：
 * 1. JSX `<img src={...}>` 及 `<img {...props} />` 展开属性；
 * 2. `.src = ...` / `['src'] = ...` 与 `.setAttribute('src', ...)`；
 * 3. `background` / `backgroundImage` 对象属性、简写属性、样式赋值与 `.setProperty('background[-image]', ...)`；
 * 4. CSS `url(${...})` 模板插值。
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
const BACKGROUND_PROP_RE = /^(?:background|backgroundImage|background-image)$/i;

type BindingTaint =
  | { readonly kind: 'clean' }
  | { readonly kind: 'tainted' }
  | { readonly kind: 'object'; readonly taintedProps: ReadonlySet<string> };

class LexicalTaintScope {
  readonly parent: LexicalTaintScope | null;
  readonly bindings = new Map<string, BindingTaint>();

  constructor(parent: LexicalTaintScope | null = null) {
    this.parent = parent;
  }

  declare(name: string, state: BindingTaint): void {
    this.bindings.set(name, state);
  }

  lookup(name: string): BindingTaint | undefined {
    return this.bindings.get(name) ?? this.parent?.lookup(name);
  }

  findDeclaringScope(name: string): LexicalTaintScope | null {
    if (this.bindings.has(name)) return this;
    return this.parent?.findDeclaringScope(name) ?? null;
  }

  /**
   * 处理变量重赋值：
   * - 污点传播采用保守合流（即使在条件分支内赋入污点，也会污染声明所在作用域）；
   * - 仅在同一作用域的无条件直行赋值时允许以清洗结果清除污点，防止 `if (c) u = sanitize(u)` 误判安全。
   */
  assign(name: string, state: BindingTaint, conditional: boolean): void {
    const targetScope = this.findDeclaringScope(name) ?? this;
    if (state.kind === 'clean') {
      if (!conditional && targetScope === this) {
        targetScope.bindings.set(name, state);
      }
      return;
    }
    if (state.kind === 'object') {
      const existing = targetScope.bindings.get(name);
      if (conditional && existing?.kind === 'object') {
        const merged = new Set(existing.taintedProps);
        for (const prop of state.taintedProps) merged.add(prop);
        targetScope.bindings.set(name, {
          kind: 'object',
          taintedProps: merged,
        });
      } else {
        targetScope.bindings.set(name, state);
      }
      return;
    }
    targetScope.bindings.set(name, state);
  }
}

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

function unwrapTransparentExpression(expr: ts.Expression): ts.Expression {
  let cur = expr;
  for (;;) {
    if (
      ts.isParenthesizedExpression(cur) ||
      ts.isAsExpression(cur) ||
      ts.isSatisfiesExpression(cur) ||
      ts.isTypeAssertionExpression(cur) ||
      ts.isNonNullExpression(cur)
    ) {
      cur = cur.expression;
    } else {
      return cur;
    }
  }
}

function getStaticStringLiteral(expr: ts.Expression): string | null {
  const unwrapped = unwrapTransparentExpression(expr);
  if (
    ts.isStringLiteral(unwrapped) ||
    ts.isNoSubstitutionTemplateLiteral(unwrapped)
  ) {
    return unwrapped.text;
  }
  return null;
}

function getCalleeName(expr: ts.Expression): string | null {
  const unwrapped = unwrapTransparentExpression(expr);
  if (ts.isIdentifier(unwrapped)) return unwrapped.text;
  if (ts.isPropertyAccessExpression(unwrapped)) return unwrapped.name.text;
  if (ts.isElementAccessExpression(unwrapped)) {
    return getStaticStringLiteral(unwrapped.argumentExpression);
  }
  return null;
}

function getPropertyKeyName(name: ts.PropertyName): string | null {
  if (ts.isIdentifier(name)) return name.text;
  if (ts.isStringLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name)) {
    return name.text;
  }
  if (ts.isComputedPropertyName(name)) {
    return getStaticStringLiteral(name.expression);
  }
  return null;
}

function isIdentifierTainted(name: string, scope: LexicalTaintScope): boolean {
  const binding = scope.lookup(name);
  if (binding) {
    return binding.kind === 'tainted';
  }
  return AVATAR_REF_TOKEN_RE.test(name);
}

/**
 * 计算表达式所代表对象字面量或对象变量中的受污染属性名集合，用于追踪
 * `<img {...{ src: bot.avatar_ref }} />`、`const p = { src: url }; <img {...p} />` 以及跨解构传播。
 */
function evaluateObjectTaintedProps(
  expr: ts.Expression,
  scope: LexicalTaintScope,
): Set<string> {
  const unwrapped = unwrapTransparentExpression(expr);
  const result = new Set<string>();

  if (ts.isIdentifier(unwrapped)) {
    const binding = scope.lookup(unwrapped.text);
    if (binding?.kind === 'object') {
      for (const prop of binding.taintedProps) {
        result.add(prop);
      }
    }
    return result;
  }

  if (ts.isObjectLiteralExpression(unwrapped)) {
    for (const prop of unwrapped.properties) {
      if (ts.isPropertyAssignment(prop)) {
        const key = getPropertyKeyName(prop.name);
        if (!key) continue;
        if (hasUnsanitizedAvatarRef(prop.initializer, scope)) {
          result.add(key);
        } else {
          result.delete(key);
        }
      } else if (ts.isShorthandPropertyAssignment(prop)) {
        const key = prop.name.text;
        if (isIdentifierTainted(key, scope)) {
          result.add(key);
        } else {
          result.delete(key);
        }
      } else if (ts.isSpreadAssignment(prop)) {
        for (const spreadProp of evaluateObjectTaintedProps(
          prop.expression,
          scope,
        )) {
          result.add(spreadProp);
        }
      }
    }
  }

  return result;
}

function evaluateExpressionBinding(
  expr: ts.Expression,
  scope: LexicalTaintScope,
): BindingTaint {
  const unwrapped = unwrapTransparentExpression(expr);
  if (ts.isObjectLiteralExpression(unwrapped)) {
    const taintedProps = evaluateObjectTaintedProps(unwrapped, scope);
    if (taintedProps.size > 0) {
      return { kind: 'object', taintedProps };
    }
    return { kind: 'clean' };
  }
  if (ts.isIdentifier(unwrapped)) {
    const existing = scope.lookup(unwrapped.text);
    if (existing) return existing;
    return AVATAR_REF_TOKEN_RE.test(unwrapped.text)
      ? { kind: 'tainted' }
      : { kind: 'clean' };
  }
  return hasUnsanitizedAvatarRef(unwrapped, scope)
    ? { kind: 'tainted' }
    : { kind: 'clean' };
}

/**
 * 递归检查表达式 AST 是否引用了未经安全清洗函数包裹的 `avatar_ref` / `avatarRef` 标识符、属性或受污染局部变量。
 * 遇到 `sanitizeAvatarRef(...)` / `resolveBotAvatarWithFallback(...)` / `resolveBotAvatarSrc(...)` 调用时停止向下遍历，
 * 从而能精准区分 `sanitizeAvatarRef(a) ?? fallback`（安全）与 `sanitizeAvatarRef(a) ?? bot.avatar_ref`（不安全）。
 */
function hasUnsanitizedAvatarRef(
  node: ts.Node,
  scope: LexicalTaintScope,
): boolean {
  if (ts.isTypeNode(node)) {
    return false;
  }

  if (ts.isCallExpression(node)) {
    const calleeName = getCalleeName(node.expression);
    if (calleeName && SAFE_SANITIZER_NAMES.has(calleeName)) {
      return false;
    }
    if (hasUnsanitizedAvatarRef(node.expression, scope)) {
      return true;
    }
    return node.arguments.some((arg) => hasUnsanitizedAvatarRef(arg, scope));
  }

  if (
    ts.isAsExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isTypeAssertionExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isParenthesizedExpression(node)
  ) {
    return hasUnsanitizedAvatarRef(node.expression, scope);
  }

  if (ts.isPropertyAccessExpression(node)) {
    const propName = node.name.text;
    if (AVATAR_REF_TOKEN_RE.test(propName)) {
      return true;
    }
    const objProps = evaluateObjectTaintedProps(node.expression, scope);
    if (objProps.has(propName)) {
      return true;
    }
    return hasUnsanitizedAvatarRef(node.expression, scope);
  }

  if (ts.isElementAccessExpression(node)) {
    const key = getStaticStringLiteral(node.argumentExpression);
    if (key) {
      if (AVATAR_REF_TOKEN_RE.test(key)) {
        return true;
      }
      const objProps = evaluateObjectTaintedProps(node.expression, scope);
      if (objProps.has(key)) {
        return true;
      }
    }
    return (
      hasUnsanitizedAvatarRef(node.expression, scope) ||
      hasUnsanitizedAvatarRef(node.argumentExpression, scope)
    );
  }

  if (ts.isIdentifier(node)) {
    return isIdentifierTainted(node.text, scope);
  }

  if (ts.isPropertyAssignment(node)) {
    const computedKeyUnsafe =
      ts.isComputedPropertyName(node.name) &&
      hasUnsanitizedAvatarRef(node.name.expression, scope);
    return (
      computedKeyUnsafe || hasUnsanitizedAvatarRef(node.initializer, scope)
    );
  }

  if (ts.isShorthandPropertyAssignment(node)) {
    return isIdentifierTainted(node.name.text, scope);
  }

  let found = false;
  ts.forEachChild(node, (child) => {
    if (!found && hasUnsanitizedAvatarRef(child, scope)) {
      found = true;
    }
  });
  return found;
}

function bindPatternIntoScope(
  name: ts.BindingName,
  initExpr: ts.Expression | undefined,
  parentTainted: boolean,
  sourceObjectProps: ReadonlySet<string> | undefined,
  scope: LexicalTaintScope,
): void {
  if (ts.isIdentifier(name)) {
    if (parentTainted) {
      scope.declare(name.text, { kind: 'tainted' });
      return;
    }
    if (initExpr) {
      scope.declare(name.text, evaluateExpressionBinding(initExpr, scope));
      return;
    }
    scope.declare(
      name.text,
      AVATAR_REF_TOKEN_RE.test(name.text)
        ? { kind: 'tainted' }
        : { kind: 'clean' },
    );
    return;
  }

  if (ts.isObjectBindingPattern(name)) {
    const effectiveObjProps =
      sourceObjectProps ??
      (initExpr ? evaluateObjectTaintedProps(initExpr, scope) : undefined);

    for (const elem of name.elements) {
      const propKey = elem.propertyName
        ? getPropertyKeyName(elem.propertyName)
        : ts.isIdentifier(elem.name)
          ? elem.name.text
          : null;

      const propTainted =
        parentTainted ||
        (propKey !== null && AVATAR_REF_TOKEN_RE.test(propKey)) ||
        (propKey !== null && Boolean(effectiveObjProps?.has(propKey))) ||
        (elem.initializer !== undefined &&
          hasUnsanitizedAvatarRef(elem.initializer, scope));

      bindPatternIntoScope(
        elem.name,
        elem.initializer,
        propTainted,
        undefined,
        scope,
      );
    }
    return;
  }

  const arrayInit =
    initExpr &&
    ts.isArrayLiteralExpression(unwrapTransparentExpression(initExpr))
      ? (unwrapTransparentExpression(initExpr) as ts.ArrayLiteralExpression)
      : null;

  name.elements.forEach((elem, index) => {
    if (ts.isOmittedExpression(elem)) return;
    const slotExpr = arrayInit?.elements[index];
    const slotTainted =
      parentTainted ||
      (slotExpr !== undefined && hasUnsanitizedAvatarRef(slotExpr, scope)) ||
      (elem.initializer !== undefined &&
        hasUnsanitizedAvatarRef(elem.initializer, scope));
    bindPatternIntoScope(
      elem.name,
      slotExpr ?? elem.initializer,
      slotTainted,
      undefined,
      scope,
    );
  });
}

function collectCssUrlTemplateViolations(
  template: ts.TemplateExpression,
  sourceFile: ts.SourceFile,
  scope: LexicalTaintScope,
): string[] {
  const hits: string[] = [];
  template.templateSpans.forEach((span, idx) => {
    const prevText =
      idx === 0
        ? template.head.text
        : (template.templateSpans[idx - 1]?.literal.text ?? '');
    if (
      CSS_URL_PREFIX_RE.test(prevText) &&
      hasUnsanitizedAvatarRef(span.expression, scope)
    ) {
      hits.push(`url(\${${span.expression.getText(sourceFile).trim()}})`);
    }
  });
  return hits;
}

function getAssignedPropertyName(lhs: ts.Expression): string | null {
  const unwrapped = unwrapTransparentExpression(lhs);
  if (ts.isPropertyAccessExpression(unwrapped)) {
    return unwrapped.name.text;
  }
  if (ts.isElementAccessExpression(unwrapped)) {
    return getStaticStringLiteral(unwrapped.argumentExpression);
  }
  return null;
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

  const visitChildren = (
    node: ts.Node,
    scope: LexicalTaintScope,
    conditional: boolean,
  ) => {
    ts.forEachChild(node, (child) => {
      visit(child, scope, conditional);
    });
  };

  const visit = (
    node: ts.Node,
    scope: LexicalTaintScope,
    conditional: boolean,
  ) => {
    // 词法块与函数作用域隔离，确保局部别名与参数解构不跨函数泄漏
    if (ts.isBlock(node)) {
      const blockScope = new LexicalTaintScope(scope);
      visitChildren(node, blockScope, conditional);
      return;
    }

    if (
      ts.isFunctionDeclaration(node) ||
      ts.isFunctionExpression(node) ||
      ts.isArrowFunction(node) ||
      ts.isMethodDeclaration(node) ||
      ts.isConstructorDeclaration(node) ||
      ts.isGetAccessorDeclaration(node) ||
      ts.isSetAccessorDeclaration(node)
    ) {
      const fnScope = new LexicalTaintScope(scope);
      for (const param of node.parameters) {
        bindPatternIntoScope(
          param.name,
          param.initializer,
          false,
          undefined,
          fnScope,
        );
      }
      if (node.body) {
        visit(node.body, fnScope, false);
      }
      return;
    }

    if (
      ts.isIfStatement(node) ||
      ts.isConditionalExpression(node) ||
      ts.isSwitchStatement(node) ||
      ts.isForStatement(node) ||
      ts.isForInStatement(node) ||
      ts.isForOfStatement(node) ||
      ts.isWhileStatement(node) ||
      ts.isDoStatement(node)
    ) {
      const branchScope = new LexicalTaintScope(scope);
      visitChildren(node, branchScope, true);
      return;
    }

    // 变量声明：先扫描初始化表达式中的落地违规，再登记词法作用域污点/对象属性污点
    if (ts.isVariableDeclaration(node)) {
      if (node.initializer) {
        visit(node.initializer, scope, conditional);
      }
      bindPatternIntoScope(
        node.name,
        node.initializer,
        false,
        undefined,
        scope,
      );
      return;
    }

    // Sink 1: JSX <img src={...}> 与 <img {...spread} />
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
            hasUnsanitizedAvatarRef(prop.initializer.expression, scope)
          ) {
            violations.push(
              `<img src={${prop.initializer.expression.getText(sourceFile).trim()}}>`,
            );
          } else if (ts.isJsxSpreadAttribute(prop)) {
            const spreadTaintedProps = evaluateObjectTaintedProps(
              prop.expression,
              scope,
            );
            if (spreadTaintedProps.has('src')) {
              violations.push(
                `<img {...${prop.expression.getText(sourceFile).trim()}}>`,
              );
            }
          }
        }
      }
    }

    // Sink 2: CSS 模板字符串 url(${...})
    if (ts.isTemplateExpression(node) && !reportedTemplates.has(node)) {
      const urlHits = collectCssUrlTemplateViolations(node, sourceFile, scope);
      if (urlHits.length > 0) {
        reportedTemplates.add(node);
        violations.push(...urlHits);
      }
    }

    // Sink 3A: 对象字面量属性 background / backgroundImage
    if (ts.isPropertyAssignment(node)) {
      const propName = getPropertyKeyName(node.name);
      if (propName && BACKGROUND_PROP_RE.test(propName)) {
        const init = node.initializer;
        if (ts.isTemplateExpression(init)) {
          const urlHits = collectCssUrlTemplateViolations(
            init,
            sourceFile,
            scope,
          );
          if (urlHits.length > 0) {
            if (!reportedTemplates.has(init)) {
              reportedTemplates.add(init);
              violations.push(...urlHits);
            }
          } else if (hasUnsanitizedAvatarRef(init, scope)) {
            violations.push(`${propName}: ${init.getText(sourceFile).trim()}`);
          }
        } else if (hasUnsanitizedAvatarRef(init, scope)) {
          violations.push(`${propName}: ${init.getText(sourceFile).trim()}`);
        }
      }
    }

    // Sink 3B: 简写属性 { backgroundImage } / { background }
    if (ts.isShorthandPropertyAssignment(node)) {
      const propName = node.name.text;
      if (
        BACKGROUND_PROP_RE.test(propName) &&
        isIdentifierTainted(propName, scope)
      ) {
        violations.push(`{ ${propName} }`);
      }
    }

    // Sink 4: DOM 属性写入方法 setAttribute('src', ...) / setProperty('background-image', ...)
    if (ts.isCallExpression(node)) {
      const methodName = getCalleeName(node.expression);
      if (methodName === 'setAttribute' && node.arguments.length >= 2) {
        const attrArg = node.arguments[0];
        const valueArg = node.arguments[1];
        const attrName = attrArg ? getStaticStringLiteral(attrArg) : null;
        if (
          attrName &&
          attrName.toLowerCase() === 'src' &&
          valueArg &&
          hasUnsanitizedAvatarRef(valueArg, scope)
        ) {
          violations.push(
            `.setAttribute('src', ${valueArg.getText(sourceFile).trim()})`,
          );
        }
      } else if (methodName === 'setProperty' && node.arguments.length >= 2) {
        const propArg = node.arguments[0];
        const valueArg = node.arguments[1];
        const cssProp = propArg ? getStaticStringLiteral(propArg) : null;
        if (
          cssProp &&
          BACKGROUND_PROP_RE.test(cssProp) &&
          valueArg &&
          hasUnsanitizedAvatarRef(valueArg, scope)
        ) {
          if (
            !ts.isTemplateExpression(valueArg) ||
            collectCssUrlTemplateViolations(valueArg, sourceFile, scope)
              .length === 0
          ) {
            violations.push(
              `.setProperty('${cssProp}', ${valueArg.getText(sourceFile).trim()})`,
            );
          }
        }
      }
    }

    // Sink 5 & 重赋值追踪：.src = ... / ['src'] = ... / .backgroundImage = ... / 局部变量重赋值 / 对象解构赋值
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken
    ) {
      const assignedProp = getAssignedPropertyName(node.left);
      if (
        assignedProp === 'src' &&
        hasUnsanitizedAvatarRef(node.right, scope)
      ) {
        violations.push(`.src = ${node.right.getText(sourceFile).trim()}`);
      } else if (
        assignedProp &&
        BACKGROUND_PROP_RE.test(assignedProp) &&
        hasUnsanitizedAvatarRef(node.right, scope)
      ) {
        if (
          !ts.isTemplateExpression(node.right) ||
          collectCssUrlTemplateViolations(node.right, sourceFile, scope)
            .length === 0
        ) {
          violations.push(
            `${assignedProp}: ${node.right.getText(sourceFile).trim()}`,
          );
        }
      } else if (ts.isIdentifier(node.left)) {
        scope.assign(
          node.left.text,
          evaluateExpressionBinding(node.right, scope),
          conditional,
        );
      } else if (ts.isObjectLiteralExpression(node.left)) {
        const rhsObjProps = evaluateObjectTaintedProps(node.right, scope);
        for (const prop of node.left.properties) {
          if (ts.isPropertyAssignment(prop)) {
            const key = getPropertyKeyName(prop.name);
            const target = ts.isBinaryExpression(prop.initializer)
              ? prop.initializer.left
              : prop.initializer;
            if (ts.isIdentifier(target)) {
              const tainted =
                (key !== null && AVATAR_REF_TOKEN_RE.test(key)) ||
                (key !== null && rhsObjProps.has(key));
              if (tainted) {
                scope.assign(target.text, { kind: 'tainted' }, conditional);
              }
            }
          }
        }
      }
    }

    visitChildren(node, scope, conditional);
  };

  visit(sourceFile, new LexicalTaintScope(null), false);
  return violations;
}

describe('avatar security guard: no raw avatar_ref / avatarRef in <img> or CSS url()', () => {
  it('flags direct raw avatar_ref / avatarRef bindings across JSX arrow handlers, comparisons, multi-prop style objects, and partial sanitization', () => {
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
  });

  it('tracks lexical-scope taint across renamed/nested destructuring, aliases, reassignments, JSX spread, shorthand style props, and DOM APIs while allowing sanitized bindings', () => {
    const bypassSamples = `
      function RenamedDestructure(bot: { avatar_ref?: string }) {
        const { avatar_ref: url = fallback } = bot;
        return <img src={url} />;
      }

      function NestedAndParamDestructure({ bot: { avatar_ref: nestedUrl } }: { bot: { avatar_ref?: string } }) {
        return <img src={nestedUrl} />;
      }

      function AliasAndReassign(bot: { avatar_ref?: string }, cond: boolean) {
        const src = bot.avatar_ref;
        let lateUrl = '';
        if (cond) {
          lateUrl = bot.avatar_ref ?? '';
        }
        return (
          <>
            <img src={src} />
            <img src={lateUrl} />
          </>
        );
      }

      function SpreadProps(bot: { avatar_ref?: string }) {
        const props = { src: bot.avatar_ref, alt: '' };
        const merged = { ...props, className: 'size-6' };
        return (
          <>
            <img {...{ src: bot.avatar_ref }} />
            <img {...props} />
            <img {...merged} />
          </>
        );
      }

      function ShorthandStyle(bot: { avatar_ref?: string }) {
        const backgroundImage = makeCssBg(bot.avatar_ref);
        return <div style={{ backgroundImage }} />;
      }

      function ShorthandTemplateStyle(bot: { avatar_ref?: string }) {
        const backgroundImage = \`url(\${bot.avatar_ref})\`;
        return <div style={{ backgroundImage }} />;
      }

      function DomApis(img: HTMLImageElement, el: HTMLElement, bot: { avatar_ref?: string }) {
        const raw = bot.avatar_ref ?? '';
        img.setAttribute('src', bot.avatar_ref ?? '');
        el.style.setProperty('background-image', raw);
        img['src'] = raw;
      }
    `;

    expect(findUnsafeAvatarRefUsages(bypassSamples)).toEqual([
      '<img src={url}>',
      '<img src={nestedUrl}>',
      '<img src={src}>',
      '<img src={lateUrl}>',
      '<img {...{ src: bot.avatar_ref }}>',
      '<img {...props}>',
      '<img {...merged}>',
      '{ backgroundImage }',
      'url(${bot.avatar_ref})',
      '{ backgroundImage }',
      ".setAttribute('src', bot.avatar_ref ?? '')",
      ".setProperty('background-image', raw)",
      '.src = raw',
    ]);

    const safeSample = `
      function SafeUsages(bot: { id: string; name: string; avatar_ref?: string }) {
        const { avatar_ref: rawUrl } = bot;
        const cleanUrl = sanitizeAvatarRef(rawUrl) ?? fallback;
        const safeProps = { src: cleanUrl, alt: '' };
        const overriddenProps = { ...{ src: rawUrl }, src: cleanUrl };
        const backgroundImage = \`url(\${sanitizeAvatarRef(bot.avatar_ref) ?? ''})\`;
        let cleared = bot.avatar_ref ?? '';
        cleared = sanitizeAvatarRef(cleared) ?? '';

        imgEl.setAttribute('src', cleanUrl);
        boxEl.style.setProperty('background-image', backgroundImage);
        imgEl['src'] = cleared;

        return (
          <div style={{ backgroundImage }}>
            <BotAvatar botId={bot.id} avatar={bot.avatar_ref} />
            <img onError={() => setBroken(true)} alt="" src={cleanUrl} />
            <img width={a > b ? 32 : 24} alt="" src={resolveBotAvatarWithFallback(bot.avatar_ref, bot.name)} />
            <img {...safeProps} />
            <img {...overriddenProps} />
          </div>
        );
      }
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
