import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import ts from 'typescript';
import { describe, expect, it } from 'vitest';

/**
 * 静态双语防回退门禁（Node project）：
 * 使用 TypeScript AST 扫描 `client/packages/app/src/**\/*.{ts,tsx}`，阻断生产代码中新增任何未接入
 * 双语机制的裸写中文字符串或 JSX 文本。
 *
 * 自动豁免范围：
 * - 测试、Storybook 及 Story 夹具文件（`*.test.*`、`*.stories.*`、`src/testing/**`、`settings-story-data.ts`）
 * - 集中双语词典目录（`src/lib/i18n/**`）
 * - 源码注释与 `RegExp` 字面量（由 TS AST 自动跳过）
 * - 合法双语结构：`{ zh, en }` / `{ zhLabel, label }` / 纯单条件且极性正确的 `locale`/`lang`/`isEn` 条件与早退分支
 * - 成对声明且受纯 locale 条件门控引用的双语字典常量（`*_ZH` + `*_EN` / `FOO` + `FOO_EN` / `ZH_*_TO_EN`）
 * - 面向中英双语检索的 `keywords` / `searchKeywords` / `searchText` / `matchesSettingsQuery(...)` / `*_KEYWORDS`、
 *   语言自名（`中文` / `简体中文`）以及后端中文事件文本匹配参数
 */

const SRC_ROOT = resolve(__dirname, '..');
const CJK_RE = /[\u4e00-\u9fff]/;
const NATIVE_LANG_SELF_NAME_RE = /^(?:中文|简体中文)$/;

/**
 * 全仓 TypeScript AST 扫描与探针超时（ms）：
 * 随着组件数量增长，并行 Vitest 负载下在 2-vCPU Ubuntu CI Runner 上全仓解析可能逼近默认的 5000ms，
 * 显式放宽至 30s 以避免 CI 资源抖动导致误报超时。
 */
const AST_SCAN_TIMEOUT_MS = 30_000;

/** 已完成双语化且永久零容忍裸写中文的目录前缀（绝不允许进入下方 ratchet 白名单）。 */
const ZERO_TOLERANCE_PREFIXES = [
  'features/approvals/',
  'features/session/',
  'lib/',
  'utils/',
  'components/provider-quota/',
] as const;

/**
 * 文件级 ratchet 白名单（只允许减少，不允许新增或涨数）：
 * 全仓生产代码已清零，保留空表用于约束未来任何暂缓迁移旧文件的上限。
 */
const LEGACY_CHINESE_RATCHET: Readonly<Record<string, number>> = {};

const EXCLUDED_EXACT_FILES = new Set([
  // Storybook 夹具数据文件（与 eslint.config.js 白名单对齐）
  'features/settings/components/settings-story-data.ts',
]);

type LocalePredicatePolarity = 'is-en' | 'is-zh';

interface ChineseViolation {
  line: number;
  kind: string;
  text: string;
}

interface SourceAnalysis {
  declaredVarNames: ReadonlySet<string>;
  localeGatedIdentifiers: ReadonlySet<string>;
  ungatedIdentifiers: ReadonlySet<string>;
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

function isExcludedPath(relPath: string): boolean {
  if (/\.(?:test|stories)\.(?:ts|tsx)$/.test(relPath)) return true;
  if (relPath.startsWith('lib/i18n/') || relPath.startsWith('testing/')) {
    return true;
  }
  return EXCLUDED_EXACT_FILES.has(relPath);
}

function getPropertyKeyName(name: ts.PropertyName): string {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return name.text;
  return '';
}

function getEnclosingDeclName(node: ts.Node): string {
  let cur: ts.Node = node;
  while (!ts.isSourceFile(cur)) {
    const parent = cur.parent;
    if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)) {
      return parent.name.text;
    }
    cur = parent;
  }
  return '';
}

function isLocaleVariableExpr(expr: ts.Expression): boolean {
  let unwrapped = expr;
  while (ts.isParenthesizedExpression(unwrapped)) {
    unwrapped = unwrapped.expression;
  }
  if (ts.isIdentifier(unwrapped)) {
    return unwrapped.text === 'locale' || unwrapped.text === 'lang';
  }
  if (ts.isPropertyAccessExpression(unwrapped)) {
    return unwrapped.name.text === 'locale' || unwrapped.name.text === 'lang';
  }
  return false;
}

function localeLiteralPolarity(text: string): LocalePredicatePolarity | null {
  if (text === 'en' || text === 'en-US') return 'is-en';
  if (text === 'zh' || text === 'zh-CN') return 'is-zh';
  return null;
}

function invertPolarity(
  polarity: LocalePredicatePolarity,
): LocalePredicatePolarity {
  return polarity === 'is-en' ? 'is-zh' : 'is-en';
}

/**
 * 严格解析纯单条件 locale 判定表达式（拒绝任何 `&&` / `||` 复合条件），并返回其真值极性：
 * - `'is-en'`：条件为真代表英文（如 `locale === 'en'`、`lang === 'en'`、`isEn`、`!isZh`、`locale !== 'zh-CN'`、`locale.startsWith('en')`）
 * - `'is-zh'`：条件为真代表中文（如 `locale === 'zh-CN'`、`lang === 'zh'`、`isZh`、`!isEn`、`locale !== 'en'`、`locale.startsWith('zh')`）
 */
function classifyPureLocaleCondition(
  expr: ts.Expression,
): LocalePredicatePolarity | null {
  let cur = expr;
  while (ts.isParenthesizedExpression(cur)) {
    cur = cur.expression;
  }

  if (
    ts.isPrefixUnaryExpression(cur) &&
    cur.operator === ts.SyntaxKind.ExclamationToken
  ) {
    const inner = classifyPureLocaleCondition(cur.operand);
    return inner ? invertPolarity(inner) : null;
  }

  if (ts.isIdentifier(cur)) {
    if (cur.text === 'isEn' || cur.text === 'isEnglish') return 'is-en';
    if (cur.text === 'isZh' || cur.text === 'isChinese') return 'is-zh';
    return null;
  }

  if (ts.isBinaryExpression(cur)) {
    const op = cur.operatorToken.kind;
    const isEq =
      op === ts.SyntaxKind.EqualsEqualsEqualsToken ||
      op === ts.SyntaxKind.EqualsEqualsToken;
    const isNeq =
      op === ts.SyntaxKind.ExclamationEqualsEqualsToken ||
      op === ts.SyntaxKind.ExclamationEqualsToken;
    if (!isEq && !isNeq) {
      // 显式拒绝 `&&` / `||` 等复合条件，防止 `locale === 'en' && ok` 绕过门禁
      return null;
    }

    let litPolarity: LocalePredicatePolarity | null = null;
    if (isLocaleVariableExpr(cur.left) && ts.isStringLiteral(cur.right)) {
      litPolarity = localeLiteralPolarity(cur.right.text);
    } else if (
      isLocaleVariableExpr(cur.right) &&
      ts.isStringLiteral(cur.left)
    ) {
      litPolarity = localeLiteralPolarity(cur.left.text);
    }
    if (!litPolarity) return null;
    return isNeq ? invertPolarity(litPolarity) : litPolarity;
  }

  if (
    ts.isCallExpression(cur) &&
    ts.isPropertyAccessExpression(cur.expression) &&
    cur.expression.name.text === 'startsWith' &&
    isLocaleVariableExpr(cur.expression.expression) &&
    cur.arguments.length === 1
  ) {
    const arg = cur.arguments[0];
    if (arg && ts.isStringLiteral(arg)) {
      return localeLiteralPolarity(arg.text);
    }
  }

  return null;
}

function statementAlwaysReturnsOrThrows(stmt: ts.Statement): boolean {
  if (ts.isReturnStatement(stmt) || ts.isThrowStatement(stmt)) return true;
  if (ts.isBlock(stmt) && stmt.statements.length > 0) {
    const last = stmt.statements[stmt.statements.length - 1];
    return last ? statementAlwaysReturnsOrThrows(last) : false;
  }
  if (ts.isSwitchStatement(stmt)) {
    const clauses = stmt.caseBlock.clauses;
    const hasDefault = clauses.some((c) => ts.isDefaultClause(c));
    if (!hasDefault) return false;
    return clauses.every((clause) => {
      if (clause.statements.length === 0) return true; // fallthrough to next clause
      const last = clause.statements[clause.statements.length - 1];
      return last ? statementAlwaysReturnsOrThrows(last) : false;
    });
  }
  return false;
}

/**
 * 判断 `node` 是否处于极性严格正确的纯 locale 中文分支中：
 * 1. 三元：`is-en ? <en> : <zh>` 的 `whenFalse`，或 `is-zh ? <zh> : <en>` 的 `whenTrue`；
 * 2. `if`：`if (is-en) { ... } else { <zh> }` 的 `else`，或 `if (is-zh) { <zh> }` 的 `then`；
 * 3. 同块早退守卫：前序语句为纯 `if (is-en) return/throw ...`（绝不放行 `if (is-zh) return ...` 之后或复合条件之后）。
 */
function isInValidChineseLocaleBranch(node: ts.Node): boolean {
  let cur: ts.Node = node;
  while (!ts.isSourceFile(cur)) {
    const parent = cur.parent;

    if (ts.isConditionalExpression(parent)) {
      const polarity = classifyPureLocaleCondition(parent.condition);
      if (polarity === 'is-en' && cur === parent.whenFalse) {
        return true;
      }
      if (polarity === 'is-zh' && cur === parent.whenTrue) {
        return true;
      }
    }

    if (ts.isIfStatement(parent)) {
      const polarity = classifyPureLocaleCondition(parent.expression);
      if (polarity === 'is-en' && cur === parent.elseStatement) {
        return true;
      }
      if (polarity === 'is-zh' && cur === parent.thenStatement) {
        return true;
      }
    }

    if (ts.isBlock(parent)) {
      const idx = parent.statements.findIndex((stmt) => stmt === cur);
      for (let i = 0; i < idx; i += 1) {
        const sibling = parent.statements[i];
        if (sibling && ts.isIfStatement(sibling)) {
          const polarity = classifyPureLocaleCondition(sibling.expression);
          if (
            polarity === 'is-en' &&
            statementAlwaysReturnsOrThrows(sibling.thenStatement)
          ) {
            return true;
          }
        }
      }
    }

    // 不跨越函数边界向上误豁免嵌套子函数
    if (ts.isFunctionLike(cur)) break;
    cur = parent;
  }
  return false;
}

function analyzeSourceFile(sf: ts.SourceFile): SourceAnalysis {
  const declaredVarNames = new Set<string>();
  const localeGatedIdentifiers = new Set<string>();
  const ungatedIdentifiers = new Set<string>();

  function visit(node: ts.Node): void {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name)) {
      declaredVarNames.add(node.name.text);
    }
    if (ts.isIdentifier(node)) {
      const parent = node.parent;
      const isNonValueUse =
        (ts.isVariableDeclaration(parent) && parent.name === node) ||
        (ts.isPropertyAssignment(parent) && parent.name === node) ||
        (ts.isPropertyAccessExpression(parent) && parent.name === node) ||
        ts.isTypeReferenceNode(parent) ||
        ts.isTypeQueryNode(parent) ||
        ts.isImportSpecifier(parent) ||
        ts.isImportClause(parent);
      if (!isNonValueUse) {
        if (isInValidChineseLocaleBranch(node)) {
          localeGatedIdentifiers.add(node.text);
        } else {
          ungatedIdentifiers.add(node.text);
        }
      }
    }
    ts.forEachChild(node, visit);
  }

  visit(sf);
  return { declaredVarNames, localeGatedIdentifiers, ungatedIdentifiers };
}

function isAllowedChineseNode(
  node: ts.Node,
  analysis: SourceAnalysis,
): boolean {
  // 1. 语言切换菜单中的原生语言自名（"中文" / "简体中文"）
  if (
    (ts.isStringLiteral(node) || ts.isJsxText(node)) &&
    NATIVE_LANG_SELF_NAME_RE.test(node.text.trim())
  ) {
    return true;
  }

  // 2. 面向后端中文文本的匹配/分类判断（如 `body.includes('已完成')`、`body === '提问已取消'`）
  if (ts.isStringLiteral(node)) {
    const parent = node.parent;
    if (
      ts.isCallExpression(parent) &&
      ts.isPropertyAccessExpression(parent.expression) &&
      (parent.expression.name.text === 'includes' ||
        parent.expression.name.text === 'startsWith' ||
        parent.expression.name.text === 'endsWith') &&
      parent.arguments.includes(node)
    ) {
      return true;
    }
    if (
      ts.isBinaryExpression(parent) &&
      (parent.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken ||
        parent.operatorToken.kind ===
          ts.SyntaxKind.ExclamationEqualsEqualsToken)
    ) {
      return true;
    }
  }

  // 3. 双语对象字面量属性与双语检索关键词（严禁豁免普通二元数组如 `['设置', '/settings']`）
  let cur: ts.Node = node;
  while (!ts.isSourceFile(cur)) {
    if (ts.isPropertyAssignment(cur)) {
      const key = getPropertyKeyName(cur.name);
      if (key === 'keywords' || key === 'searchKeywords') {
        return true;
      }
      if (ts.isObjectLiteralExpression(cur.parent)) {
        const siblings = new Set(
          cur.parent.properties
            .filter(ts.isPropertyAssignment)
            .map((prop) => getPropertyKeyName(prop.name)),
        );
        if ((key === 'zh' || key === 'zh-CN') && siblings.has('en')) {
          return true;
        }
        if (key === 'zhLabel' && siblings.has('label')) {
          return true;
        }
        if (key === 'zhButtonLabel' && siblings.has('buttonLabel')) {
          return true;
        }
      }
    }
    if (
      ts.isJsxAttribute(cur) &&
      ts.isIdentifier(cur.name) &&
      (cur.name.text === 'keywords' ||
        cur.name.text === 'searchKeywords' ||
        cur.name.text === 'searchText')
    ) {
      return true;
    }
    if (
      ts.isCallExpression(cur) &&
      ts.isIdentifier(cur.expression) &&
      cur.expression.text === 'matchesSettingsQuery'
    ) {
      return true;
    }
    if (ts.isFunctionLike(cur)) break;
    cur = cur.parent;
  }

  // 4. 成对双语字典常量：必须成对声明 `*_EN` 且该特定中文表标识符确被纯 locale 中文分支引用
  const declName = getEnclosingDeclName(node);
  if (declName) {
    if (
      declName.endsWith('_KEYWORDS') ||
      /^ZH_[A-Z0-9_]+_TO_EN$/.test(declName)
    ) {
      return true;
    }
    if (
      declName.endsWith('_ZH') &&
      analysis.declaredVarNames.has(declName.replace(/_ZH$/, '_EN')) &&
      analysis.localeGatedIdentifiers.has(declName) &&
      !analysis.ungatedIdentifiers.has(declName)
    ) {
      return true;
    }
    if (
      analysis.declaredVarNames.has(`${declName}_EN`) &&
      analysis.localeGatedIdentifiers.has(declName) &&
      !analysis.ungatedIdentifiers.has(declName)
    ) {
      return true;
    }
  }

  // 5. 极性严格正确的纯单条件 locale 三元、`if/else` 或纯 `is-en` 早退守卫
  if (isInValidChineseLocaleBranch(node)) {
    return true;
  }

  return false;
}

export function scanHardcodedChinese(
  fileName: string,
  sourceText: string,
): ChineseViolation[] {
  if (!CJK_RE.test(sourceText)) return [];
  const sf = ts.createSourceFile(
    fileName,
    sourceText,
    ts.ScriptTarget.Latest,
    true,
    fileName.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
  );
  const analysis = analyzeSourceFile(sf);
  const violations: ChineseViolation[] = [];

  function visit(node: ts.Node): void {
    if (
      ts.isStringLiteral(node) ||
      ts.isNoSubstitutionTemplateLiteral(node) ||
      ts.isTemplateHead(node) ||
      ts.isTemplateMiddle(node) ||
      ts.isTemplateTail(node) ||
      ts.isJsxText(node)
    ) {
      if (CJK_RE.test(node.text) && !isAllowedChineseNode(node, analysis)) {
        const { line } = sf.getLineAndCharacterOfPosition(node.getStart(sf));
        violations.push({
          line: line + 1,
          kind: ts.SyntaxKind[node.kind],
          text: node.text.trim().replace(/\s+/g, ' ').slice(0, 80),
        });
      }
    }
    ts.forEachChild(node, visit);
  }

  visit(sf);
  return violations;
}

describe('i18n guard: no hardcoded Chinese in production sources', () => {
  it('keeps ratchet whitelist strictly free of zero-tolerance modules', () => {
    const forbidden = Object.keys(LEGACY_CHINESE_RATCHET).filter(
      (relPath) =>
        ZERO_TOLERANCE_PREFIXES.some((prefix) => relPath.startsWith(prefix)) ||
        relPath.includes('/redesign/') ||
        relPath.startsWith('redesign/'),
    );
    expect(forbidden).toEqual([]);
  });

  it(
    'catches bare Chinese literals while allowing bilingual patterns and comments',
    () => {
      const sample = `
      // 中文注释允许保留
      /* 块级中文注释允许保留 */
      const ok1 = pick({ zh: '提交', en: 'Submit' });
      const ok2 = locale === 'en' ? 'Cancel' : '取消';
      const ok3 = lang === 'zh' ? '确认' : 'Confirm';
      const ok4 = { keywords: 'theme 主题', label: { zh: '外观', en: 'Appearance' } };
      const ok5 = /[\u4e00-\u9fff]|测试/;
      const ok6 = '简体中文';
      const LABELS_ZH = { save: '保存' };
      const LABELS_EN = { save: 'Save' };
      const activeLabels = locale === 'en' ? LABELS_EN : LABELS_ZH;
      function fn(locale: string) {
        if (locale === 'en') return 'Done';
        return '完成';
      }
      const bad1 = '未国际化的提示';
      const bad2 = <button aria-label="关闭窗口">确定</button>;
    `;
      const hits = scanHardcodedChinese('sample.tsx', sample);
      expect(hits.map((h) => h.text)).toEqual([
        '未国际化的提示',
        '关闭窗口',
        '确定',
      ]);
    },
    AST_SCAN_TIMEOUT_MS,
  );

  it(
    'blocks adversarial bypass probes (2-tuples, compound conditions, inverted polarity, ungated *_ZH)',
    () => {
      // 1. 普通二元数组不得被误认为双语二元组
      const tupleProbe = `const nav = [['设置', '/settings'], ['帮助', '/help']];`;
      expect(
        scanHardcodedChinese('tuple-probe.ts', tupleProbe).map((h) => h.text),
      ).toEqual(['设置', '帮助']);

      // 2. 复合条件早退、反向极性早退、if(en) 分支写中文、三元 en 分支写中文均须拦截
      const branchProbe = `
      function compoundGuard(locale: string, ok: boolean) {
        if (locale === 'en' && ok) return 'ok';
        return '裸中文兜底';
      }
      function invertedEarlyReturn(locale: string) {
        if (locale === 'zh-CN') return '中文';
        return '忘了翻译';
      }
      function wrongIfBranch(locale: string) {
        if (locale === 'en') {
          return '英文分支写错中文';
        }
        return '正常中文';
      }
      function wrongZhElseBranch(locale: string) {
        if (locale === 'zh-CN') {
          return '正常中文';
        } else {
          return '英文分支漏翻';
        }
      }
      const wrongTernary = locale === 'en' ? '英文分支忘了翻' : '中文';
      const wrongZhTernary = locale === 'zh-CN' ? '中文' : '英文三元漏翻';
      const compoundTernary = locale === 'en' && ok ? 'ok' : '复合三元裸中文';
    `;
      expect(
        scanHardcodedChinese('branch-probe.ts', branchProbe).map((h) => h.text),
      ).toEqual([
        '裸中文兜底',
        '忘了翻译',
        '英文分支写错中文',
        '英文分支漏翻',
        '英文分支忘了翻',
        '英文三元漏翻',
        '复合三元裸中文',
      ]);

      // 3. 文件别处有 locale === 'en' 不得放行无关的 *_ZH 常量、极性反接或门控外裸用的 *_ZH
      const dictProbe = `
      const unrelated = locale === 'en' ? 'OK' : '好';
      const ORPHAN_ZH = { title: '无配对裸中文' };
      const UNGATED_ZH = { title: '有配对但未门控' };
      const UNGATED_EN = { title: 'Paired but unused' };
      export const leaked1 = UNGATED_ZH.title;
      const SWAPPED_ZH = { title: '极性反接的字典' };
      const SWAPPED_EN = { title: 'Swapped' };
      export const swapped = locale === 'en' ? SWAPPED_ZH : SWAPPED_EN;
      const LEAKED_ZH = { title: '门控外再次裸用' };
      const LEAKED_EN = { title: 'Leaked' };
      export const gated = locale === 'en' ? LEAKED_EN : LEAKED_ZH;
      export const leaked2 = LEAKED_ZH.title;
    `;
      expect(
        scanHardcodedChinese('dict-probe.ts', dictProbe).map((h) => h.text),
      ).toEqual([
        '无配对裸中文',
        '有配对但未门控',
        '极性反接的字典',
        '门控外再次裸用',
      ]);
    },
    AST_SCAN_TIMEOUT_MS,
  );

  it(
    'enforces zero new hardcoded Chinese across all production TS/TSX files',
    () => {
      const files = collectSourceFiles(SRC_ROOT)
        .map((fullPath) => ({
          fullPath,
          relPath: relative(SRC_ROOT, fullPath).replace(/\\/g, '/'),
        }))
        .filter(({ relPath }) => !isExcludedPath(relPath))
        .sort((a, b) => a.relPath.localeCompare(b.relPath));

      expect(files.length).toBeGreaterThan(0);

      const failures: string[] = [];
      for (const { fullPath, relPath } of files) {
        const sourceText = readFileSync(fullPath, 'utf8');
        const hits = scanHardcodedChinese(relPath, sourceText);
        const maxAllowed = LEGACY_CHINESE_RATCHET[relPath] ?? 0;
        if (hits.length > maxAllowed) {
          const preview = hits
            .slice(0, 5)
            .map((h) => `    L${h.line} [${h.kind}]: ${JSON.stringify(h.text)}`)
            .join('\n');
          failures.push(
            `${relPath}: found ${hits.length} hardcoded Chinese literal(s), max allowed ${maxAllowed}\n${preview}`,
          );
        }
      }

      expect(
        failures,
        failures.length > 0
          ? `Hardcoded Chinese violations (${failures.length} files):\n${failures.join('\n')}`
          : undefined,
      ).toEqual([]);
    },
    AST_SCAN_TIMEOUT_MS,
  );
});
