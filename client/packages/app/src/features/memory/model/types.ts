import type { MemoryTopicSummary } from '@/lib/api';

/** 服务现在有的四种类型，按列表里显示的顺序；类型以服务返回的为准，别的类型排在后面。 */
export const KNOWN_TYPES = [
  'user',
  'feedback',
  'project',
  'reference',
] as const;

export interface TypeInfo {
  /** 分组标题。 */
  label: string;
  /** 一句人话：这种记忆是什么、怎么起作用。 */
  hint: string;
}

const TYPE_INFO: Record<(typeof KNOWN_TYPES)[number], TypeInfo> = {
  user: {
    label: '用户信息',
    hint: '你是谁、做什么、擅长什么、喜欢怎样沟通。',
  },
  feedback: {
    label: '偏好与纠正',
    hint: '你纠正过 Ello 的地方，每次都会带上。',
  },
  project: {
    label: '项目进展',
    hint: '跨多次任务的事：已经做了什么、还剩什么、有什么限制和期限。',
  },
  reference: {
    label: '参考资料',
    hint: '外部信息放在哪里：看板、文档、工单系统。要用时 Ello 再去读。',
  },
};

/** 一种类型的说明；服务返回了这里未知的类型时照样显示它的原名。 */
export function typeInfo(type: string): TypeInfo {
  return (
    (TYPE_INFO as Record<string, TypeInfo | undefined>)[type] ?? {
      label: type,
      hint: '服务返回的类型，App 里没有它的说明。',
    }
  );
}

export interface TypeGroup {
  type: string;
  info: TypeInfo;
  topics: MemoryTopicSummary[];
}

/** 按类型分组：已知的四种在前（固定顺序），别的类型按名字排在后面；组内按更新时间，新的在前。 */
export function groupByType(
  topics: readonly MemoryTopicSummary[],
): TypeGroup[] {
  const groups = new Map<string, MemoryTopicSummary[]>();
  for (const topic of topics) {
    const list = groups.get(topic.type) ?? [];
    list.push(topic);
    groups.set(topic.type, list);
  }
  const rank = (type: string) => {
    const index = (KNOWN_TYPES as readonly string[]).indexOf(type);
    return index < 0 ? KNOWN_TYPES.length : index;
  };
  return [...groups]
    .sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b))
    .map(([type, list]) => ({
      type,
      info: typeInfo(type),
      topics: [...list].sort(
        (a, b) =>
          b.updated_at.localeCompare(a.updated_at) ||
          a.name.localeCompare(b.name),
      ),
    }));
}

/** 在名字和描述里按字面过滤（不分大小写）；没有关键词时原样返回。 */
export function filterTopics(
  topics: readonly MemoryTopicSummary[],
  query: string,
): MemoryTopicSummary[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return [...topics];
  return topics.filter(
    (topic) =>
      topic.name.toLowerCase().includes(needle) ||
      topic.description.toLowerCase().includes(needle),
  );
}
