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
 * - 合法双语结构：`{ zh, en }` / `{ zhLabel, label }` / `[zh, en]` / `locale`/`lang`/`isEn` 条件与早退分支
 * - 成对双语常量表（`*_ZH` + `*_EN` / `MESSAGES` + `MESSAGES_EN` / `ZH_*_TO_EN`）
 * - 面向中英双语检索的 `keywords` / `searchKeywords` 属性、语言自名（`中文` / `简体中文`）以及后端中文事件文本匹配参数
 */

const SRC_ROOT = resolve(__dirname, '..');
const CJK_RE = /[\u4e00-\u9fff]/;
const NATIVE_LANG_SELF_NAME_RE = /^(?:中文|简体中文)$/;
const LOCALE_CONDITION_RE = /\b(?:locale|lang|isEn|isEnglish)\b/;
const LOCALE_BRANCH_RE =
  /(?:===?\s*['"](?:en|zh(?:-CN)?)['"]|\bisEn\b|\bisEnglish\b)/;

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

interface ChineseViolation {
  line: number;
  kind: string;
  text: string;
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

function isGuardedByLocaleIfBranch(node: ts.Node, sf: ts.SourceFile): boolean {
  let cur: ts.Node = node;
  while (!ts.isSourceFile(cur)) {
    const parent = cur.parent;

    // 1. 直接处于 `if (locale === 'en') { ... } else { ... }` 或 `if (lang === 'zh') { ... }` 分支内
    if (ts.isIfStatement(parent)) {
      const condText = parent.expression.getText(sf);
      if (
        LOCALE_CONDITION_RE.test(condText) &&
        LOCALE_BRANCH_RE.test(condText) &&
        (cur === parent.thenStatement || cur === parent.elseStatement)
      ) {
        return true;
      }
    }

    // 2. 所在语句块前面存在直接早退守卫 `if (locale === 'en') return ...;`
    if (ts.isBlock(parent)) {
      const idx = parent.statements.findIndex((stmt) => stmt === cur);
      for (let i = 0; i < idx; i += 1) {
        const sibling = parent.statements[i];
        if (sibling && ts.isIfStatement(sibling)) {
          const condText = sibling.expression.getText(sf);
          if (
            LOCALE_CONDITION_RE.test(condText) &&
            LOCALE_BRANCH_RE.test(condText) &&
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

function isAllowedChineseNode(node: ts.Node, sf: ts.SourceFile): boolean {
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

  // 3. 双语对象字面量属性、双语检索关键词、双语二元组、三元 locale 表达式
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
    if (ts.isConditionalExpression(cur)) {
      const condText = cur.condition.getText(sf);
      if (LOCALE_CONDITION_RE.test(condText)) {
        return true;
      }
    }
    if (
      ts.isArrayLiteralExpression(cur) &&
      cur.elements.length === 2 &&
      cur.elements[0] === node
    ) {
      const second = cur.elements[1];
      if (second && ts.isStringLiteral(second) && !CJK_RE.test(second.text)) {
        return true;
      }
    }
    if (ts.isFunctionLike(cur)) break;
    cur = cur.parent;
  }

  // 4. 成对双语字典常量（`*_ZH` + `*_EN` / `FOO` + `FOO_EN` / `ZH_*_TO_EN` / 双语检索关键词表 `*_KEYWORDS`）
  const declName = getEnclosingDeclName(node);
  if (declName) {
    const fileText = sf.getText();
    if (
      declName.endsWith('_KEYWORDS') ||
      /^ZH_[A-Z0-9_]+_TO_EN$/.test(declName) ||
      (declName.endsWith('_ZH') &&
        (fileText.includes(declName.replace(/_ZH$/, '_EN')) ||
          /\blocale\s*===?\s*['"]en['"]/.test(fileText))) ||
      (fileText.includes(`${declName}_EN`) &&
        /\blocale\s*===?\s*['"]en['"]/.test(fileText))
    ) {
      return true;
    }
  }

  // 5. 明确的 `if (locale/lang/isEn ...)` 分支或同块早退守卫
  if (isGuardedByLocaleIfBranch(node, sf)) {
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
      if (CJK_RE.test(node.text) && !isAllowedChineseNode(node, sf)) {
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

  it('catches bare Chinese literals while allowing bilingual patterns and comments', () => {
    const sample = `
      // 中文注释允许保留
      /* 块级中文注释允许保留 */
      const ok1 = pick({ zh: '提交', en: 'Submit' });
      const ok2 = locale === 'en' ? 'Cancel' : '取消';
      const ok3 = { keywords: 'theme 主题', label: { zh: '外观', en: 'Appearance' } };
      const ok4 = /[\u4e00-\u9fff]|测试/;
      const ok5 = '简体中文';
      const bad1 = '未国际化的提示';
      const bad2 = <button aria-label="关闭窗口">确定</button>;
    `;
    const hits = scanHardcodedChinese('sample.tsx', sample);
    expect(hits.map((h) => h.text)).toEqual([
      '未国际化的提示',
      '关闭窗口',
      '确定',
    ]);
  });

  it('enforces zero new hardcoded Chinese across all production TS/TSX files', () => {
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
  });
});
