import {
  createContext,
  isValidElement,
  useContext,
  type ReactNode,
} from 'react';

export interface SettingsSearchContextValue {
  /** 当前全局设置搜索词。 */
  query: string;
  /** 当所在分区标题本身命中搜索词时，组内所有设置行默认保留可见。 */
  sectionMatched: boolean;
}

export const SettingsSearchContext = createContext<SettingsSearchContextValue>({
  query: '',
  sectionMatched: false,
});

export function useSettingsSearch(): SettingsSearchContextValue {
  return useContext(SettingsSearchContext);
}

/** 从 ReactNode 中递归提取可见文本，供搜索过滤自动匹配标题与副文案。 */
export function extractNodeText(node: ReactNode): string {
  if (node == null || typeof node === 'boolean') return '';
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractNodeText).join(' ');
  if (isValidElement<{ children?: ReactNode }>(node)) {
    return extractNodeText(node.props.children);
  }
  return '';
}

/** 大小写不敏感的多词分词匹配。 */
export function matchesSettingsQuery(
  query: string,
  ...haystacks: Array<string | null | undefined>
): boolean {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  const combined = haystacks.filter(Boolean).join(' ').toLowerCase();
  return needle.split(/\s+/).every((token) => combined.includes(token));
}
