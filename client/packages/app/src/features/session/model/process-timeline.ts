import { diffStats } from './diff';
import { segmentDraftItems } from './drafts';
import type {
  DelegationStep,
  SessionActivityDomain,
  SessionActivityStep,
  Step,
} from './step-types';
import {
  normalizeToolName,
  toolView,
  type ToolCall,
  type ToolStatus,
} from './tool-view';

import { approvalIdOf } from '@/features/approvals';
import type { RunEndStatus } from '@/lib/api';
import type {
  StreamBuffer as Draft,
  StreamToolItem,
} from '@/store/stream-buffer';

/**
 * 统一过程时间线数据模型（流式 `StreamBuffer` 与落盘 `Step[]` 100% 同构）：
 * - 严格按真实时序交错呈现「思考 ↔ 局部工具批 ↔ 阶段旁白」；
 * - 禁止跨阶段按工具类型打乱重排，仅在同一连续工具批内对相邻 ≥ 2 条同类非编辑调用做局部归并；
 * - 交互锚点（审批卡、Bot 创建提案、Delegation 派发、RunErrorCard）永不吞入折叠，自然切分为前后独立时间线。
 */

export type TimelineToolCategory =
  'command' | 'read' | 'search' | 'edit' | 'other';

export interface TimelineToolEntry {
  id: string;
  name: string;
  title: string;
  subject: string;
  category: TimelineToolCategory;
  status: ToolStatus;
  /** 是否视为失败（包含 `failed`/`retry` 以及命令非零退出码）。 */
  failed: boolean;
  exitCode: number | null;
  summary: string | null;
  diffAdded: number | null;
  diffDeleted: number | null;
  /** 落盘调用原始引用（用于展开 L3 `ToolBody` 输出与 Diff）。 */
  persistedCall?: ToolCall;
  /** 流式调用输出摘要（无落盘结构化输出时作兜底展示）。 */
  streamOutputSummary?: string;
  /**
   * 若同轮已有对应结构化活动事件（`session.activity`），标记此底层 bash 调用自动收入折叠过程组，
   * 不在活态聚焦窗中与无框协作状态条重复抢戏，展开全部过程审计时仍完整可见。
   */
  supersededByStructuredEvent?: boolean;
}

export type TimelineInputItem =
  | {
      kind: 'thought';
      id: string;
      text: string;
      durationMs: number | null;
      streaming?: boolean;
    }
  | {
      kind: 'commentary';
      id: string;
      text: string;
      stepKey?: string;
    }
  | {
      kind: 'tool';
      tool: TimelineToolEntry;
    };

export interface TimelineThoughtNode {
  kind: 'thought';
  id: string;
  text: string;
  durationMs: number | null;
  streaming: boolean;
}

export interface TimelineCommentaryNode {
  kind: 'commentary';
  id: string;
  text: string;
  stepKey?: string;
}

export interface TimelineToolGroup {
  kind: 'group';
  id: string;
  category: TimelineToolCategory;
  tools: readonly TimelineToolEntry[];
  failedCount: number;
  runningCount: number;
  /** 折叠态单行预览的 1-2 个简短对象名（不含尾部省略文案，由渲染层做双语拼接）。 */
  previewItems: readonly string[];
  hasMorePreview: boolean;
  diffAdded: number;
  diffDeleted: number;
}

export interface TimelineToolSingle {
  kind: 'single';
  id: string;
  tool: TimelineToolEntry;
}

export type TimelineToolBatchEntry = TimelineToolGroup | TimelineToolSingle;

export interface TimelineToolBatchNode {
  kind: 'tool-batch';
  id: string;
  /** 按真实顺序排列的原始工具调用列表（供 State A 活态聚焦窗与 State D 扁平模式直出）。 */
  tools: readonly TimelineToolEntry[];
  /** 按局部相邻同类非编辑归并后的展示条目（供 State C 展开态使用）。 */
  entries: readonly TimelineToolBatchEntry[];
  /** 当前批次是否包含至少一个可展开分组（用于同批单条行对齐左槽）。 */
  hasGroups: boolean;
  failedCount: number;
  runningCount: number;
}

export type TimelineNode =
  TimelineThoughtNode | TimelineCommentaryNode | TimelineToolBatchNode;

export interface LightweightCategorySummary {
  category: TimelineToolCategory;
  count: number;
}

export interface ProcessTimelineModel {
  nodes: readonly TimelineNode[];
  thoughtCount: number;
  toolCount: number;
  commentaryCount: number;
  failedCount: number;
  runningCount: number;
  totalSteps: number;
  /** 非正常完成的工具（失败/重试/取消/打断），供 `hide_successful` / `zen` 模式保留展示。 */
  abnormalTools: readonly TimelineToolEntry[];
  /** `hide_successful` 模式下被隐藏的常规成功过程计数（思考 + 旁白 + 成功工具）。 */
  routineStepCount: number;
  /** 是否满足状态 D（轻量任务态）：已完成、总步数 ≤ 3、思考 ≤ 1、无失败、无阶段旁白。 */
  isLightweight: boolean;
  /** 状态 D 轻量模式下按首次出现顺序聚合的工具动作摘要。 */
  lightweightCategories: readonly LightweightCategorySummary[];
  /** 是否仍在实时运行中。 */
  live: boolean;
  /** 运行总耗时（毫秒）；缺失时为 null。 */
  durationMs: number | null;
  /** 运行开始时间 ISO 字符串（活态时钟每秒递增用）。 */
  startedAt: string | null;
  /** 首个思考节点的耗时（毫秒，供状态 D `已思考 2s` 展示）。 */
  primaryThoughtDurationMs: number | null;
  /** 默认展开态（流式运行 / Run 失败中断取消 / 待审批 / 无终答仅有旁白时默认展开）。 */
  defaultOpen: boolean;
}

export interface TimelineBuildMeta {
  live: boolean;
  durationMs: number | null;
  startedAt?: string | null;
  runStatus?: RunEndStatus | null;
  hasPendingApproval?: boolean;
  hasFinalAnswer?: boolean;
}

export interface LiveEarlierSummary {
  stepCount: number;
  thoughtCount: number;
  toolCount: number;
  failedCount: number;
}

export interface LiveFocusWindow {
  earlierSummary: LiveEarlierSummary | null;
  recentCommentary: TimelineCommentaryNode | null;
  activeThought: TimelineThoughtNode | null;
  /** 活跃思考节点是否仍在流式吐字（仅位于最末端且尚未进入工具执行时为 true）。 */
  activeThoughtStreaming: boolean;
  activeTools: readonly TimelineToolEntry[];
  activeToolsHasRunning: boolean;
  activeToolsHasFailed: boolean;
}

export interface ThoughtParagraph {
  heading: string | null;
  body: string;
}

export type TurnRenderSegment =
  | { kind: 'step'; step: Step; index: number }
  | { kind: 'approval'; key: string; call: ToolCall; sourceStepKey: string }
  | {
      kind: 'delegations';
      key: string;
      steps: DelegationStep[];
      firstIndex: number;
    }
  | {
      kind: 'activities';
      key: string;
      steps: SessionActivityStep[];
      firstIndex: number;
    }
  | {
      kind: 'timeline';
      key: string;
      timelineKey: string;
      model: ProcessTimelineModel;
      sourceStepKeys: readonly string[];
    }
  | {
      kind: 'live-text';
      key: string;
      text: string;
    };

export type DraftRenderSegment =
  | {
      kind: 'timeline';
      key: string;
      timelineKey: string;
      model: ProcessTimelineModel;
    }
  | {
      kind: 'live-text';
      key: string;
      text: string;
    };

export interface DraftTimelineOutput {
  /** 按实质正文自然切分的交替渲染段（`[局部过程 A] -> [实质正文 1] -> [局部过程 B] -> [实质正文 2]`）。 */
  segments: readonly DraftRenderSegment[];
  /** 向后兼容：尾部或唯一的过程时间线模型。 */
  timeline: ProcessTimelineModel | null;
  timelineKey: string;
  /** 向后兼容：所有外露文本段列表。 */
  finalTexts: readonly { key: string; text: string }[];
}

const LIVE_ACTIVE_TOOLS_LIMIT = 4;
const LONG_THOUGHT_CHAR_THRESHOLD = 360;
const LONG_THOUGHT_LINE_THRESHOLD = 6;
const SUBSTANTIVE_HEADING_RE = /^#{1,6}\s+\S/m;
const SUBSTANTIVE_FENCE_RE = /^```/m;
const SUBSTANTIVE_TABLE_RE = /^\|.+\|\s*\n\|[\s:|-]+\|/m;
const SUBSTANTIVE_LIST_ITEM_RE = /^\s*(?:[-*+]|\d+\.)\s+\S/gm;
const SUBSTANTIVE_CHAR_THRESHOLD = 180;
const SUBSTANTIVE_LINE_THRESHOLD = 3;

/**
 * 确定性实质正文判定（流式态与落盘态 100% 同构）：
 * 满足任一条件即判定为「实质正文」，永久外露于主信息流、绝不降格为 `commentary` 吞入折叠区：
 * 1. Markdown 标题（`^#{1,6} `）
 * 2. 围栏代码块（`` ^``` ``）
 * 3. Markdown 表格
 * 4. 多条目列表（有序/无序项数 `>= 2`）
 * 5. 多自然段结构（空行分隔 `>= 2` 段）
 * 6. 纯文本超长（去首尾空白后字符数 `> 180` 或行数 `> 3`）
 */
export function isSubstantiveMarkdownText(raw: string): boolean {
  const text = raw.trim();
  if (!text) return false;
  if (SUBSTANTIVE_HEADING_RE.test(text)) return true;
  if (SUBSTANTIVE_FENCE_RE.test(text)) return true;
  if (SUBSTANTIVE_TABLE_RE.test(text)) return true;
  const listMatches = text.match(SUBSTANTIVE_LIST_ITEM_RE);
  if (listMatches && listMatches.length >= 2) return true;
  const paragraphs = text.split(/\n\s*\n/).filter((p) => p.trim().length > 0);
  if (paragraphs.length >= 2) return true;
  if (text.length > SUBSTANTIVE_CHAR_THRESHOLD) return true;
  if (text.split('\n').length > SUBSTANTIVE_LINE_THRESHOLD) return true;
  return false;
}

/** 将毫秒耗时格式化为规格 §4.2 约定的简洁耗时（`<1s`、`4s`、`1m 08s`、`2m 14s`、`1h 05m`）。 */
export function formatTimelineDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 1000) return '<1s';
  const totalSeconds = Math.round(ms / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) {
    if (seconds === 0) return `${minutes}m`;
    return `${minutes}m ${String(seconds).padStart(2, '0')}s`;
  }
  const hours = Math.floor(minutes / 60);
  const remMinutes = minutes % 60;
  if (remMinutes === 0) return `${hours}h`;
  return `${hours}h ${String(remMinutes).padStart(2, '0')}m`;
}

export type TimelineCategoryActionKey =
  | 'timeline.readFile'
  | 'timeline.readFiles'
  | 'timeline.ranCommand'
  | 'timeline.ranCommands'
  | 'timeline.searchedOne'
  | 'timeline.searched'
  | 'timeline.editedFile'
  | 'timeline.editedFiles'
  | 'timeline.otherTool'
  | 'timeline.otherTools';

/** 按工具类别与数量映射规格 §4.2 双语字典键。 */
export function categoryActionKey(
  category: TimelineToolCategory,
  count: number,
): TimelineCategoryActionKey {
  switch (category) {
    case 'read':
      return count === 1 ? 'timeline.readFile' : 'timeline.readFiles';
    case 'command':
      return count === 1 ? 'timeline.ranCommand' : 'timeline.ranCommands';
    case 'search':
      return count === 1 ? 'timeline.searchedOne' : 'timeline.searched';
    case 'edit':
      return count === 1 ? 'timeline.editedFile' : 'timeline.editedFiles';
    case 'other':
      return count === 1 ? 'timeline.otherTool' : 'timeline.otherTools';
  }
}

/** 判断一条工具条目是否渲染可展开的落盘 `ToolBody`（用于同批混排时统一保留 11px Chevron 槽对齐左图标）。 */
export function isTimelineToolExpandable(tool: TimelineToolEntry): boolean {
  if (!tool.persistedCall) return false;
  const status = toolView(tool.persistedCall).status;
  return status !== 'running' && status !== 'interrupted';
}

/** 跨引擎归类工具类别，用于局部连续同类非编辑归并与图标/文案映射。 */
export function classifyToolCategory(rawName: string): TimelineToolCategory {
  const normalized = normalizeToolName(rawName);
  if (normalized === 'bash' || normalized === 'bash_output') return 'command';
  if (normalized === 'read') return 'read';
  if (normalized === 'glob' || normalized === 'grep') return 'search';
  if (normalized === 'edit' || normalized === 'write') return 'edit';

  const lowered = rawName.trim().toLowerCase();
  if (
    lowered.includes('bash') ||
    lowered.includes('shell') ||
    lowered.includes('command') ||
    lowered.includes('exec') ||
    lowered.includes('terminal')
  ) {
    return 'command';
  }
  if (lowered.includes('read_file') || lowered.includes('view_file')) {
    return 'read';
  }
  if (
    lowered.includes('file_change') ||
    lowered.includes('patch') ||
    lowered.includes('write_file') ||
    lowered.includes('edit_file')
  ) {
    return 'edit';
  }
  if (
    lowered.includes('glob') ||
    lowered.includes('grep') ||
    lowered.includes('search') ||
    lowered.includes('find')
  ) {
    return 'search';
  }
  return 'other';
}

/** 提取单行语义预览文本（去除加粗/反引号标记，优先展示开头语义）。 */
export function thoughtPreview(text: string, maxChars = 96): string {
  const cleaned = text
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/__([^_]+)__/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/\s+/g, ' ')
    .trim();
  if (cleaned.length <= maxChars) return cleaned;
  return `${cleaned.slice(0, maxChars - 1)}…`;
}

/**
 * 解析思考正文段落并自动识别加粗小标题（如 `**核对 Bot 提案与目录基线**`），
 * 供展开态渲染为稍亮锚点标题。
 */
export function parseThoughtParagraphs(text: string): ThoughtParagraph[] {
  const normalized = text.replace(/\r\n/g, '\n').trim();
  if (!normalized) return [];

  const blocks = normalized
    .split(/\n{2,}/)
    .map((block) => block.trim())
    .filter(Boolean);

  const result: ThoughtParagraph[] = [];
  for (let i = 0; i < blocks.length; i += 1) {
    const block = blocks[i];
    if (!block) continue;

    // 整块仅为加粗标题且后面紧跟正文段落时，合并为带 heading 的段落
    const standaloneHeading = block.match(/^\*\*([^*\n]{1,120})\*\*$/);
    if (standaloneHeading?.[1]) {
      const nextBlock = blocks[i + 1];
      if (nextBlock && !/^\*\*[^*\n]{1,120}\*\*$/.test(nextBlock)) {
        result.push({ heading: standaloneHeading[1].trim(), body: nextBlock });
        i += 1;
      } else {
        result.push({ heading: standaloneHeading[1].trim(), body: '' });
      }
      continue;
    }

    // 段落首行是 `**标题**` + 换行 + 正文，或 `**标题** 正文`
    const leadingLineHeading = block.match(
      /^\*\*([^*\n]{1,120})\*\*(?:\s*\n|\s*[：:]\s*|\s+)([\s\S]+)$/,
    );
    if (leadingLineHeading?.[1] && leadingLineHeading[2]) {
      result.push({
        heading: leadingLineHeading[1].trim(),
        body: leadingLineHeading[2].trim(),
      });
      continue;
    }

    result.push({ heading: null, body: block });
  }
  return result;
}

/** 启发式判断思考文本是否可能超过 220px（在 jsdom 等无真实布局高度环境下作兜底）。 */
export function isLongThoughtText(text: string): boolean {
  const trimmed = text.trim();
  if (trimmed.length > LONG_THOUGHT_CHAR_THRESHOLD) return true;
  return trimmed.split('\n').length > LONG_THOUGHT_LINE_THRESHOLD;
}

function isToolErrorOrAbnormal(tool: TimelineToolEntry): boolean {
  return (
    tool.failed ||
    tool.status === 'failed' ||
    tool.status === 'retry' ||
    tool.status === 'cancelled' ||
    tool.status === 'interrupted'
  );
}

function shortSubjectPreview(
  category: TimelineToolCategory,
  subject: string,
): string {
  const trimmed = subject.trim();
  if (!trimmed) return '';
  if (category === 'read' || category === 'edit') {
    const normalized = trimmed.replaceAll('\\', '/');
    const parts = normalized.split('/').filter(Boolean);
    if (parts.length <= 2) return normalized;
    return parts.slice(-2).join('/');
  }
  return trimmed.length > 32 ? `${trimmed.slice(0, 31)}…` : trimmed;
}

function buildGroupPreview(
  category: TimelineToolCategory,
  tools: readonly TimelineToolEntry[],
): { previewItems: string[]; hasMorePreview: boolean } {
  const seen = new Set<string>();
  const picked: string[] = [];
  for (const tool of tools) {
    const short = shortSubjectPreview(category, tool.subject);
    if (!short || seen.has(short)) continue;
    seen.add(short);
    picked.push(short);
    if (picked.length === 2) break;
  }
  return {
    previewItems: picked,
    hasMorePreview: tools.length > picked.length,
  };
}

/**
 * 同一连续工具批内部的局部归并：
 * - 严格保持调用原始顺序，绝不跨类别重排；
 * - 仅将相邻 ≥ 2 条同类别非编辑调用局部归并为 1 行可展开组；
 * - 单条调用与所有编辑（`edit` / `write`）调用保持原地直出。
 */
function buildBatchEntries(
  batchId: string,
  tools: readonly TimelineToolEntry[],
): { entries: TimelineToolBatchEntry[]; hasGroups: boolean } {
  const entries: TimelineToolBatchEntry[] = [];
  let hasGroups = false;
  let i = 0;
  let groupSeq = 0;

  while (i < tools.length) {
    const first = tools[i];
    if (!first) {
      i += 1;
      continue;
    }

    if (first.category === 'edit') {
      entries.push({ kind: 'single', id: first.id, tool: first });
      i += 1;
      continue;
    }

    let j = i + 1;
    while (j < tools.length && tools[j]?.category === first.category) {
      j += 1;
    }
    const run = tools.slice(i, j);
    if (run.length >= 2) {
      hasGroups = true;
      let failedCount = 0;
      let runningCount = 0;
      let diffAdded = 0;
      let diffDeleted = 0;
      for (const item of run) {
        if (item.failed) failedCount += 1;
        if (item.status === 'running') runningCount += 1;
        if (item.diffAdded !== null) diffAdded += item.diffAdded;
        if (item.diffDeleted !== null) diffDeleted += item.diffDeleted;
      }
      const { previewItems, hasMorePreview } = buildGroupPreview(
        first.category,
        run,
      );
      entries.push({
        kind: 'group',
        id: `${batchId}:grp:${groupSeq}:${first.category}`,
        category: first.category,
        tools: run,
        failedCount,
        runningCount,
        previewItems,
        hasMorePreview,
        diffAdded,
        diffDeleted,
      });
      groupSeq += 1;
    } else {
      entries.push({ kind: 'single', id: first.id, tool: first });
    }
    i = j;
  }

  return { entries, hasGroups };
}

/**
 * 统一纯函数模型构建器：将来自流式 `StreamBuffer` 或落盘 `Step[]` 的标准化过程条目
 * 转换为同构的 `ProcessTimelineModel`。
 */
export function buildTimelineModel(
  items: readonly TimelineInputItem[],
  meta: TimelineBuildMeta,
): ProcessTimelineModel {
  const nodes: TimelineNode[] = [];
  let thoughtCount = 0;
  let toolCount = 0;
  let commentaryCount = 0;
  let failedCount = 0;
  let runningCount = 0;
  let primaryThoughtDurationMs: number | null = null;
  const abnormalTools: TimelineToolEntry[] = [];
  const categoryOrder: TimelineToolCategory[] = [];
  const categoryCounts = new Map<TimelineToolCategory, number>();

  let pendingTools: TimelineToolEntry[] = [];
  let batchSeq = 0;

  const live = meta.live;
  const orphanFallbackStatus: ToolStatus =
    meta.runStatus === 'cancelled' ? 'cancelled' : 'interrupted';

  const flushTools = () => {
    if (pendingTools.length === 0) return;
    const batchId = `batch:${batchSeq}:${pendingTools[0]?.id ?? '0'}`;
    batchSeq += 1;
    const { entries, hasGroups } = buildBatchEntries(batchId, pendingTools);
    let batchFailed = 0;
    let batchRunning = 0;
    for (const tool of pendingTools) {
      if (tool.failed) batchFailed += 1;
      if (tool.status === 'running') batchRunning += 1;
    }
    nodes.push({
      kind: 'tool-batch',
      id: batchId,
      tools: pendingTools,
      entries,
      hasGroups,
      failedCount: batchFailed,
      runningCount: batchRunning,
    });
    pendingTools = [];
  };

  for (const item of items) {
    if (item.kind === 'tool') {
      // 终态（!live）下若仍有未配对的孤儿 running 工具，收敛为已中断/已取消，绝不卡死在运行态
      const tool: TimelineToolEntry =
        !live && item.tool.status === 'running'
          ? { ...item.tool, status: orphanFallbackStatus }
          : item.tool;
      pendingTools.push(tool);
      toolCount += 1;
      if (tool.failed) failedCount += 1;
      if (tool.status === 'running') runningCount += 1;
      if (isToolErrorOrAbnormal(tool)) abnormalTools.push(tool);

      if (!categoryCounts.has(tool.category)) {
        categoryOrder.push(tool.category);
      }
      categoryCounts.set(
        tool.category,
        (categoryCounts.get(tool.category) ?? 0) + 1,
      );
      continue;
    }

    flushTools();
    if (item.kind === 'thought') {
      if (!item.text.trim()) continue;
      thoughtCount += 1;
      if (primaryThoughtDurationMs === null && item.durationMs !== null) {
        primaryThoughtDurationMs = item.durationMs;
      }
      nodes.push({
        kind: 'thought',
        id: item.id,
        text: item.text,
        durationMs: item.durationMs,
        streaming: live && Boolean(item.streaming),
      });
    } else {
      if (!item.text.trim()) continue;
      commentaryCount += 1;
      nodes.push({
        kind: 'commentary',
        id: item.id,
        text: item.text,
        stepKey: item.stepKey,
      });
    }
  }
  flushTools();

  const totalSteps = thoughtCount + toolCount + commentaryCount;
  const routineStepCount = Math.max(0, totalSteps - abnormalTools.length);
  const lightweightCategories: LightweightCategorySummary[] = categoryOrder.map(
    (category) => ({
      category,
      count: categoryCounts.get(category) ?? 0,
    }),
  );

  // 状态 D（轻量任务态）：已完成、≤3 步、≤1 段思考、无失败、无阶段旁白
  const isLightweight =
    !live &&
    totalSteps > 0 &&
    thoughtCount + toolCount <= 3 &&
    thoughtCount <= 1 &&
    failedCount === 0 &&
    commentaryCount === 0 &&
    abnormalTools.length === 0;

  const isBlockingRunEnd =
    meta.runStatus === 'failed' ||
    meta.runStatus === 'cancelled' ||
    meta.runStatus === 'interrupted';

  // 状态 B 自动收敛规则：仅流式、Run 级异常/中断、待审批，或无终答但有旁白时默认展开；
  // 中间探测性失败但整体成功的任务仍默认折叠（单行总览提示红字失败数）。
  const defaultOpen =
    live ||
    isBlockingRunEnd ||
    Boolean(meta.hasPendingApproval) ||
    (meta.hasFinalAnswer === false && commentaryCount > 0);

  return {
    nodes,
    thoughtCount,
    toolCount,
    commentaryCount,
    failedCount,
    runningCount,
    totalSteps,
    abnormalTools,
    routineStepCount,
    isLightweight,
    lightweightCategories,
    live,
    durationMs: meta.durationMs,
    startedAt: meta.startedAt ?? null,
    primaryThoughtDurationMs,
    defaultOpen,
  };
}

/**
 * 状态 A 活态聚焦窗裁剪算法（纯函数）：
 * - 保留当前活跃工具批最近 4 条（且始终保留所有 `running` 与本批 `failed` 项）；
 * - 保留最近 1 段活跃思考（仅位于末端且尚未进入工具执行时展示流式光标）；
 * - 保留最近 1 条阶段旁白作为当前进度锚点；
 * - 更早的步骤与被裁剪的同批更早工具统一折叠为 1 行可点展开摘要。
 */
export function buildLiveFocusWindow(
  nodes: readonly TimelineNode[],
): LiveFocusWindow {
  if (nodes.length === 0) {
    return {
      earlierSummary: null,
      recentCommentary: null,
      activeThought: null,
      activeThoughtStreaming: false,
      activeTools: [],
      activeToolsHasRunning: false,
      activeToolsHasFailed: false,
    };
  }

  let activeBatchIndex = -1;
  let activeThoughtIndex = -1;
  let recentCommentaryIndex = -1;

  const lastIndex = nodes.length - 1;
  const lastNode = nodes[lastIndex];

  if (lastNode?.kind === 'tool-batch') {
    activeBatchIndex = lastIndex;
    const prevNode = nodes[lastIndex - 1];
    if (prevNode?.kind === 'thought') {
      activeThoughtIndex = lastIndex - 1;
    }
  } else if (lastNode?.kind === 'thought') {
    activeThoughtIndex = lastIndex;
  }

  const commentarySearchLimit =
    activeThoughtIndex >= 0
      ? activeThoughtIndex
      : activeBatchIndex >= 0
        ? activeBatchIndex
        : nodes.length;

  for (let i = commentarySearchLimit - 1; i >= 0; i -= 1) {
    if (nodes[i]?.kind === 'commentary') {
      recentCommentaryIndex = i;
      break;
    }
  }

  let activeTools: TimelineToolEntry[] = [];
  let clippedBatchToolCount = 0;
  let clippedBatchFailedCount = 0;
  let activeToolsHasRunning = false;
  let activeToolsHasFailed = false;

  if (activeBatchIndex >= 0) {
    const batchNode = nodes[activeBatchIndex];
    if (batchNode?.kind === 'tool-batch') {
      // 已被结构化活动事件替代的底层 ello CLI bash 命令自动收入更早/折叠过程，不在活态聚焦窗抢戏
      const visibleCandidates: TimelineToolEntry[] = [];
      for (const tool of batchNode.tools) {
        if (tool.supersededByStructuredEvent && tool.status !== 'running') {
          clippedBatchToolCount += 1;
          if (tool.failed) clippedBatchFailedCount += 1;
        } else {
          visibleCandidates.push(tool);
        }
      }
      const all = visibleCandidates;
      if (all.length <= LIVE_ACTIVE_TOOLS_LIMIT) {
        activeTools = [...all];
      } else {
        const kept = new Set<number>();
        for (let i = 0; i < all.length; i += 1) {
          const tool = all[i];
          if (tool && (tool.status === 'running' || tool.failed)) {
            kept.add(i);
          }
        }
        for (
          let i = all.length - 1;
          i >= 0 && kept.size < LIVE_ACTIVE_TOOLS_LIMIT;
          i -= 1
        ) {
          kept.add(i);
        }
        for (let i = 0; i < all.length; i += 1) {
          const tool = all[i];
          if (!tool) continue;
          if (kept.has(i)) {
            activeTools.push(tool);
          } else {
            clippedBatchToolCount += 1;
            if (tool.failed) clippedBatchFailedCount += 1;
          }
        }
      }
      activeToolsHasRunning = activeTools.some((t) => t.status === 'running');
      activeToolsHasFailed = activeTools.some((t) => t.failed);
    }
  }

  let earlierThoughtCount = 0;
  let earlierToolCount = clippedBatchToolCount;
  let earlierCommentaryCount = 0;
  let earlierFailedCount = clippedBatchFailedCount;

  for (let i = 0; i < nodes.length; i += 1) {
    if (
      i === activeBatchIndex ||
      i === activeThoughtIndex ||
      i === recentCommentaryIndex
    ) {
      continue;
    }
    const node = nodes[i];
    if (!node) continue;
    if (node.kind === 'thought') {
      earlierThoughtCount += 1;
    } else if (node.kind === 'commentary') {
      earlierCommentaryCount += 1;
    } else {
      earlierToolCount += node.tools.length;
      earlierFailedCount += node.failedCount;
    }
  }

  const earlierStepCount =
    earlierThoughtCount + earlierToolCount + earlierCommentaryCount;
  const earlierSummary: LiveEarlierSummary | null =
    earlierStepCount > 0
      ? {
          stepCount: earlierStepCount,
          thoughtCount: earlierThoughtCount,
          toolCount: earlierToolCount,
          failedCount: earlierFailedCount,
        }
      : null;

  const activeThoughtNode =
    activeThoughtIndex >= 0 ? nodes[activeThoughtIndex] : undefined;
  const recentCommentaryNode =
    recentCommentaryIndex >= 0 ? nodes[recentCommentaryIndex] : undefined;

  return {
    earlierSummary,
    recentCommentary:
      recentCommentaryNode?.kind === 'commentary' ? recentCommentaryNode : null,
    activeThought:
      activeThoughtNode?.kind === 'thought' ? activeThoughtNode : null,
    activeThoughtStreaming:
      activeThoughtIndex >= 0 && activeThoughtIndex === lastIndex,
    activeTools,
    activeToolsHasRunning,
    activeToolsHasFailed,
  };
}

function isBashToolSupersededByActivity(
  tool: TimelineToolEntry,
  structuredCallIds: ReadonlySet<string>,
  activityDomains: ReadonlySet<SessionActivityDomain>,
): boolean {
  if (structuredCallIds.has(tool.id)) return true;
  if (tool.category !== 'command' || activityDomains.size === 0) return false;
  const cmd = tool.subject.trim();
  if (!cmd) return false;
  if (activityDomains.has('work_item') && /\bello\s+items?\b/i.test(cmd)) {
    return true;
  }
  if (
    (activityDomains.has('mail') || activityDomains.has('handoff')) &&
    /\bello\s+mail\b/i.test(cmd)
  ) {
    return true;
  }
  if (activityDomains.has('swarm') && /\bello\s+swarm\b/i.test(cmd)) {
    return true;
  }
  if (
    activityDomains.has('watch') &&
    /\bello\s+(?:github|watch-pr)\b/i.test(cmd)
  ) {
    return true;
  }
  return false;
}

function persistedCallToTimelineTool(
  call: ToolCall,
  structuredCallIds?: ReadonlySet<string>,
  activityDomains?: ReadonlySet<SessionActivityDomain>,
): TimelineToolEntry {
  const view = toolView(call);
  const category = classifyToolCategory(view.name);
  const exitCode =
    view.builtin?.name === 'bash' && view.builtin.output
      ? view.builtin.output.exit_code
      : view.builtin?.name === 'bash_output' && view.builtin.output
        ? view.builtin.output.exit_code
        : null;

  let diffAdded: number | null = null;
  let diffDeleted: number | null = null;
  if (view.builtin?.name === 'edit' && view.builtin.output) {
    const stats = diffStats(view.builtin.output.patch);
    diffAdded = stats.added;
    diffDeleted = stats.removed;
  } else if (view.builtin?.name === 'write' && view.builtin.output) {
    if (view.builtin.output.created) {
      diffAdded = view.builtin.output.num_lines;
      diffDeleted = 0;
    } else if (view.builtin.output.patch) {
      const stats = diffStats(view.builtin.output.patch);
      diffAdded = stats.added;
      diffDeleted = stats.removed;
    }
  }

  const failed =
    view.status === 'failed' ||
    view.status === 'retry' ||
    (exitCode !== null && exitCode !== 0);

  const entry: TimelineToolEntry = {
    id: call.callId,
    name: view.name,
    title: view.title,
    subject: view.subject,
    category,
    status: view.status,
    failed,
    exitCode,
    summary: view.summary,
    diffAdded,
    diffDeleted,
    persistedCall: call,
  };
  if (
    structuredCallIds &&
    activityDomains &&
    isBashToolSupersededByActivity(entry, structuredCallIds, activityDomains)
  ) {
    entry.supersededByStructuredEvent = true;
  }
  return entry;
}

function extractStreamExitCode(outputSummary: string): number | null {
  const match = outputSummary.match(/\bexit(?:\s+code)?\s+(-?\d+)\b/i);
  if (!match?.[1]) return null;
  const parsed = Number.parseInt(match[1], 10);
  return Number.isFinite(parsed) ? parsed : null;
}

function streamToolToTimelineTool(tool: StreamToolItem): TimelineToolEntry {
  const category = classifyToolCategory(tool.name);
  const exitCode =
    category === 'command' ? extractStreamExitCode(tool.outputSummary) : null;
  const failed =
    tool.outcome === 'failed' || (exitCode !== null && exitCode !== 0);
  return {
    id: tool.callId,
    name: tool.name,
    title: tool.displayTitle || tool.name,
    subject: tool.argumentsSummary || tool.outputSummary,
    category,
    status: tool.outcome,
    failed,
    exitCode,
    summary: tool.outputSummary || null,
    diffAdded: null,
    diffDeleted: null,
    streamOutputSummary: tool.outputSummary || undefined,
  };
}

function stepTimestampMs(step: Step | undefined): number | null {
  if (!step) return null;
  if ('at' in step && typeof step.at === 'string') {
    const parsed = Date.parse(step.at);
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
}

/** 估算单个思考步骤耗时：取紧邻后一步时间与本步时间差（仅在时间合理且 > 0 时返回）。 */
function deriveThoughtDurationMs(
  steps: readonly Step[],
  index: number,
): number | null {
  const currentMs = stepTimestampMs(steps[index]);
  if (currentMs === null) return null;
  for (let j = index + 1; j < steps.length; j += 1) {
    const nextMs = stepTimestampMs(steps[j]);
    if (nextMs !== null) {
      const delta = nextMs - currentMs;
      return delta >= 0 ? delta : null;
    }
  }
  return null;
}

/**
 * 统一活态 Turn 判定（主路径 + 兜底双保险）：
 * 当且仅当 `runningRunId !== null`、本轮不包含 `run.ended (runId === runningRunId)`，
 * 且本轮包含 `run.started (runId === runningRunId)` 或任一归属 `runId === runningRunId`
 * 的已落盘步骤（`reasoning` / `tools` / `text`）时，判定为活态。
 * `effectiveOpenRun` 参数保留用于调用方签名兼容，判定逻辑以 `runningRunId` 为唯一准绳。
 */
export function isTurnLiveForRun(
  turn: { readonly steps: readonly Step[] },
  runningRunId: string | null,
  _effectiveOpenRun: string | null = null,
): boolean {
  if (runningRunId === null) return false;
  let matched = false;
  for (const step of turn.steps) {
    if (step.kind === 'run.ended' && step.runId === runningRunId) {
      return false;
    }
    if (step.kind === 'run.started' && step.runId === runningRunId) {
      matched = true;
    } else if (
      (step.kind === 'reasoning' ||
        step.kind === 'tools' ||
        step.kind === 'text') &&
      step.runId === runningRunId
    ) {
      matched = true;
    }
  }
  return matched;
}

function normalizeTimelineText(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}

/** 从两个可选 ISO 时间戳中选择较早的有效时间（单边存在时直接返回该边）。 */
function earliestTimestamp(a: string | null, b: string | null): string | null {
  if (!a) return b;
  if (!b) return a;
  const msA = Date.parse(a);
  const msB = Date.parse(b);
  if (Number.isFinite(msA) && Number.isFinite(msB)) {
    return msA <= msB ? a : b;
  }
  return Number.isFinite(msA) ? a : b;
}

/**
 * 将落盘 `Turn.steps`（以及可选的同轮活跃 `liveDraft`）切分为渲染段：
 * - 凡后续仍有 `reasoning` 或常规 `tools`（含来自 `liveDraft` 的未落盘过程步骤）的非拒绝文本自动归类为「阶段旁白 Commentary」并入时间线；
 * - 同轮活跃 `liveDraft` 的未落盘过程项按真实阶段顺序无缝接续在已落盘步骤之后，统一构建 1 条 `ProcessTimeline`（唯一呼吸点、统一 `timelineKey`）；
 * - 交互锚点（`ApprovalCallCard`、`BotCreateOfferCard`、`DelegationStreamGroup`、`RunErrorCard`）
 *   永不吞入折叠，存在锚点时自然切分为前后独立时间线；
 * - 最终正式答复（落盘 `step:text` 或流式 `live-text`）永远留在时间线之外的最下方主信息流。
 */
export function buildTurnTimelineSegments(
  steps: readonly Step[],
  options: {
    durationMs: number | null;
    live: boolean;
    hasPendingApproval?: boolean;
    liveDraft?: Draft | null;
  },
): TurnRenderSegment[] {
  let runId: string | null = null;
  let runStartedAt: string | null = null;
  let firstPersistedProcessAt: string | null = null;
  let firstAnyStepAt: string | null = null;
  let runStatus: RunEndStatus | null = null;
  let lastProcessIndex = -1;
  let lastPersistedToolStepIdx = -1;
  const persistedToolStepIdxByCallId = new Map<string, number>();
  const structuredCallIds = new Set<string>();
  const activityDomains = new Set<SessionActivityDomain>();
  const persistedOutputs: {
    stepIndex: number;
    kind: 'reasoning' | 'text';
    normalized: string;
  }[] = [];

  for (let i = 0; i < steps.length; i += 1) {
    const step = steps[i];
    if (!step) continue;
    if (step.kind === 'session.activity') {
      if (step.callId) structuredCallIds.add(step.callId);
      activityDomains.add(step.domain);
    }
    if (
      !firstAnyStepAt &&
      'at' in step &&
      typeof step.at === 'string' &&
      step.at.length > 0
    ) {
      firstAnyStepAt = step.at;
    }
    if (step.kind === 'run.started') {
      if (!runId) runId = step.runId;
      if (!runStartedAt) runStartedAt = step.at;
    } else if (step.kind === 'run.ended') {
      if (!runId) runId = step.runId;
      runStatus = step.status;
    } else if (
      (step.kind === 'reasoning' ||
        step.kind === 'tools' ||
        step.kind === 'text') &&
      step.runId &&
      !runId
    ) {
      runId = step.runId;
    }

    if (step.kind === 'reasoning') {
      lastProcessIndex = i;
      if (!firstPersistedProcessAt && step.at) {
        firstPersistedProcessAt = step.at;
      }
      const normalized = normalizeTimelineText(step.text);
      if (normalized) {
        persistedOutputs.push({ stepIndex: i, kind: 'reasoning', normalized });
      }
    } else if (step.kind === 'tools') {
      lastPersistedToolStepIdx = i;
      if (!firstPersistedProcessAt && step.at) {
        firstPersistedProcessAt = step.at;
      }
      for (const call of step.calls) {
        persistedToolStepIdxByCallId.set(call.callId, i);
      }
      if (step.calls.some((call) => approvalIdOf(call.metadata) === null)) {
        lastProcessIndex = i;
      }
    } else if (step.kind === 'text') {
      if (!firstPersistedProcessAt && step.at) {
        firstPersistedProcessAt = step.at;
      }
      if (!step.refusal) {
        const normalized = normalizeTimelineText(step.text);
        if (normalized) {
          persistedOutputs.push({ stepIndex: i, kind: 'text', normalized });
        }
      }
    }
  }

  const activeLiveDraft =
    options.live &&
    options.liveDraft &&
    !options.liveDraft.ended &&
    options.liveDraft.items.length > 0
      ? options.liveDraft
      : null;

  if (!runId && activeLiveDraft?.runId) {
    runId = activeLiveDraft.runId;
  }

  // 防御性去重：即便调用方直接传入未经 visibleDrafts 剥离的 liveDraft（或 baseline=null 竞态场景），
  // 也基于 callId 与消费计数精确剔除已落盘的 tool / reasoning / 阶段旁白，杜绝双份重复渲染。
  let firstDraftToolStartedAt: string | null = null;
  let lastMatchedDraftToolIdx = -1;
  let maxMatchedToolStepIdx = -1;
  if (activeLiveDraft) {
    for (let idx = 0; idx < activeLiveDraft.items.length; idx += 1) {
      const item = activeLiveDraft.items[idx];
      if (item?.kind !== 'tool') continue;
      if (!firstDraftToolStartedAt && item.startedAt) {
        firstDraftToolStartedAt = item.startedAt;
      }
      const stepIdx = persistedToolStepIdxByCallId.get(item.callId);
      if (stepIdx !== undefined) {
        lastMatchedDraftToolIdx = idx;
        if (stepIdx > maxMatchedToolStepIdx) {
          maxMatchedToolStepIdx = stepIdx;
        }
      }
    }
  }

  const claimedPersistedSteps = new Set<number>();
  const filteredDraftItems = activeLiveDraft
    ? activeLiveDraft.items.filter((item, idx) => {
        if (item.kind === 'tool') {
          return !persistedToolStepIdxByCallId.has(item.callId);
        }
        const normItem = normalizeTimelineText(item.text);
        if (!normItem) return false;
        const matchedOutput = persistedOutputs.find((out) => {
          if (claimedPersistedSteps.has(out.stepIndex)) return false;
          if (out.kind !== item.kind) return false;
          if (lastMatchedDraftToolIdx >= 0) {
            const inRange =
              idx < lastMatchedDraftToolIdx
                ? out.stepIndex < maxMatchedToolStepIdx
                : out.stepIndex > maxMatchedToolStepIdx;
            if (!inRange) return false;
          } else if (
            lastPersistedToolStepIdx >= 0 &&
            out.stepIndex <= lastPersistedToolStepIdx
          ) {
            return false;
          }
          return out.normalized.startsWith(normItem);
        });
        if (matchedOutput) {
          claimedPersistedSteps.add(matchedOutput.stepIndex);
          return false;
        }
        return true;
      })
    : [];

  const draftSegments =
    filteredDraftItems.length > 0 ? segmentDraftItems(filteredDraftItems) : [];

  let draftLastProcessIndex = -1;
  for (let j = 0; j < draftSegments.length; j += 1) {
    const seg = draftSegments[j];
    if (seg && (seg.kind === 'reasoning' || seg.kind === 'tools')) {
      draftLastProcessIndex = j;
    }
  }
  const draftHasProcess = draftLastProcessIndex >= 0;

  // State A 计时起点：优先 run.started.at，兜底取 liveDraft 首个工具 startedAt 或已落盘首个步骤 at
  const startedAt =
    runStartedAt ??
    earliestTimestamp(firstPersistedProcessAt, firstDraftToolStartedAt) ??
    firstAnyStepAt;

  // 检查本轮是否存在位于所有过程之后或外露实质正文的正式答复
  const hasPersistedFinalAnswer = steps.some(
    (step, idx) =>
      step.kind === 'text' &&
      step.text.trim().length > 0 &&
      (step.refusal ||
        isSubstantiveMarkdownText(step.text) ||
        Boolean(step.deliverables && step.deliverables.length > 0) ||
        (!draftHasProcess && idx > lastProcessIndex)),
  );
  const hasDraftFinalAnswer = draftSegments.some(
    (seg, idx) =>
      seg.kind === 'text' &&
      seg.text.trim().length > 0 &&
      (idx > draftLastProcessIndex || isSubstantiveMarkdownText(seg.text)),
  );
  const hasFinalAnswer = hasPersistedFinalAnswer || hasDraftFinalAnswer;

  type PendingSegment =
    | Exclude<TurnRenderSegment, { kind: 'timeline' }>
    | {
        kind: 'pending-timeline';
        key: string;
        timelineKey: string;
        items: TimelineInputItem[];
        sourceStepKeys: string[];
        isFinalFlush: boolean;
        firstStepAtMs: number | null;
        nextStepAtMs: number | null;
      };

  const pendingSegments: PendingSegment[] = [];
  let bufferItems: TimelineInputItem[] = [];
  let bufferKeys: string[] = [];
  let bufferFirstStepAtMs: number | null = null;
  let pendingActivities: SessionActivityStep[] = [];
  let pendingActivitiesFirstIndex = -1;
  let timelineSeq = 0;

  const flushActivities = () => {
    if (pendingActivities.length === 0) return;
    const first = pendingActivities[0];
    if (first) {
      pendingSegments.push({
        kind: 'activities',
        key: `${first.key}:act`,
        steps: pendingActivities,
        firstIndex: pendingActivitiesFirstIndex,
      });
    }
    pendingActivities = [];
    pendingActivitiesFirstIndex = -1;
  };

  const flushTimeline = (
    isFinalFlush: boolean,
    nextStepAtMs: number | null = null,
  ) => {
    if (bufferItems.length === 0) return;
    // 有 runId 时始终固定 key 为 run:${runId}:${timelineSeq}:proc，防止首步落盘后 key 跳变触发 ProcessTimeline 卸载重挂
    const key = runId
      ? `run:${runId}:${timelineSeq}:proc`
      : `${bufferKeys[0] ?? `tl-${timelineSeq}`}:proc`;
    const timelineKey = runId ? `run:${runId}:${timelineSeq}` : `trace:${key}`;
    pendingSegments.push({
      kind: 'pending-timeline',
      key,
      timelineKey,
      items: bufferItems,
      sourceStepKeys: bufferKeys,
      isFinalFlush,
      firstStepAtMs: bufferFirstStepAtMs,
      nextStepAtMs,
    });
    timelineSeq += 1;
    bufferItems = [];
    bufferKeys = [];
    bufferFirstStepAtMs = null;
  };

  const flushTimelineAndActivities = (
    isFinalFlush: boolean,
    nextStepAtMs: number | null = null,
  ) => {
    flushTimeline(isFinalFlush, nextStepAtMs);
    flushActivities();
  };

  let i = 0;
  while (i < steps.length) {
    const step = steps[i];
    if (!step) {
      i += 1;
      continue;
    }

    if (step.kind === 'session.activity') {
      if (pendingActivitiesFirstIndex < 0) {
        pendingActivitiesFirstIndex = i;
      }
      pendingActivities.push(step);
      i += 1;
      continue;
    }

    if (step.kind === 'reasoning') {
      if (bufferFirstStepAtMs === null) {
        bufferFirstStepAtMs = stepTimestampMs(step);
      }
      bufferItems.push({
        kind: 'thought',
        id: step.key,
        text: step.text,
        durationMs: deriveThoughtDurationMs(steps, i),
      });
      bufferKeys.push(step.key);
      i += 1;
      continue;
    }

    if (step.kind === 'tools') {
      for (const call of step.calls) {
        if (approvalIdOf(call.metadata) !== null) {
          // 交互锚点：待审批卡永不吞入折叠，自然切分前后两段独立时间线与活动组
          flushTimelineAndActivities(false, stepTimestampMs(step));
          pendingSegments.push({
            kind: 'approval',
            key: `${step.key}:apr:${call.callId}`,
            call,
            sourceStepKey: step.key,
          });
        } else {
          if (bufferFirstStepAtMs === null) {
            bufferFirstStepAtMs = stepTimestampMs(step);
          }
          bufferItems.push({
            kind: 'tool',
            tool: persistedCallToTimelineTool(
              call,
              structuredCallIds,
              activityDomains,
            ),
          });
          if (!bufferKeys.includes(step.key)) {
            bufferKeys.push(step.key);
          }
        }
      }
      i += 1;
      continue;
    }

    if (
      step.kind === 'text' &&
      !step.refusal &&
      !isSubstantiveMarkdownText(step.text) &&
      (i < lastProcessIndex || draftHasProcess) &&
      (!step.deliverables || step.deliverables.length === 0)
    ) {
      // 仅轻量过渡旁白归入当前局部时间线；命中实质正文判定规则的文本立即截断前置过程组并永久外露
      if (bufferFirstStepAtMs === null) {
        bufferFirstStepAtMs = stepTimestampMs(step);
      }
      bufferItems.push({
        kind: 'commentary',
        id: step.key,
        text: step.text,
        stepKey: step.key,
      });
      bufferKeys.push(step.key);
      i += 1;
      continue;
    }

    if (step.kind === 'delegation') {
      flushTimelineAndActivities(false, stepTimestampMs(step));
      const grouped: DelegationStep[] = [step];
      const firstIndex = i;
      let j = i + 1;
      while (j < steps.length && steps[j]?.kind === 'delegation') {
        const next = steps[j];
        if (next?.kind === 'delegation') grouped.push(next);
        j += 1;
      }
      pendingSegments.push({
        kind: 'delegations',
        key: `${step.key}:del`,
        steps: grouped,
        firstIndex,
      });
      i = j;
      continue;
    }

    // run.started 不切分时间线，保留原始顺序透传
    if (step.kind === 'run.started') {
      pendingSegments.push({ kind: 'step', step, index: i });
      i += 1;
      continue;
    }

    // 其余步骤（owner / event / 实质正文 / 最终正文 / BotCreateOfferCard / RunErrorCard / run.ended 等）均保留在主信息流
    const isTailBoundary = !draftHasProcess && i > lastProcessIndex;
    flushTimelineAndActivities(isTailBoundary, stepTimestampMs(step));
    pendingSegments.push({ kind: 'step', step, index: i });
    i += 1;
  }

  // 合流同轮活跃 liveDraft 中尚未落盘的过程项与实质正文（保持流式态与落盘态 100% 同构自然分段）
  if (activeLiveDraft && draftSegments.length > 0) {
    for (let j = 0; j < draftSegments.length; j += 1) {
      const seg = draftSegments[j];
      if (!seg) continue;

      if (seg.kind === 'reasoning') {
        bufferItems.push({
          kind: 'thought',
          id: `draft:${activeLiveDraft.runId}:${seg.key}`,
          text: seg.text,
          durationMs: null,
          streaming: j === draftSegments.length - 1,
        });
      } else if (seg.kind === 'tools') {
        for (const tool of seg.tools) {
          const entry = streamToolToTimelineTool(tool);
          if (
            isBashToolSupersededByActivity(
              entry,
              structuredCallIds,
              activityDomains,
            )
          ) {
            entry.supersededByStructuredEvent = true;
          }
          bufferItems.push({
            kind: 'tool',
            tool: entry,
          });
        }
      } else if (
        j < draftLastProcessIndex &&
        !isSubstantiveMarkdownText(seg.text)
      ) {
        bufferItems.push({
          kind: 'commentary',
          id: `draft:${activeLiveDraft.runId}:${seg.key}`,
          text: seg.text,
        });
      } else if (seg.text.length > 0) {
        flushTimelineAndActivities(j > draftLastProcessIndex);
        pendingSegments.push({
          kind: 'live-text',
          key: `draft:${activeLiveDraft.id}:${seg.key}`,
          text: seg.text,
        });
      }
    }
  }

  flushTimelineAndActivities(true);

  // 唯一蓝色呼吸点不变量：同一轮中仅最后一个局部过程组允许处于 live 态，更早的局部过程组强制收敛为已完成态
  let lastPendingTimelineIdx = -1;
  let totalTimelineCount = 0;
  for (let idx = 0; idx < pendingSegments.length; idx += 1) {
    if (pendingSegments[idx]?.kind === 'pending-timeline') {
      lastPendingTimelineIdx = idx;
      totalTimelineCount += 1;
    }
  }

  const segments: TurnRenderSegment[] = [];
  let emittedTimelineSeq = 0;
  for (let idx = 0; idx < pendingSegments.length; idx += 1) {
    const entry = pendingSegments[idx];
    if (!entry) continue;
    if (entry.kind !== 'pending-timeline') {
      segments.push(entry);
      continue;
    }
    const isLastTimeline = idx === lastPendingTimelineIdx;
    const hasRunningTool = entry.items.some(
      (item) => item.kind === 'tool' && item.tool.status === 'running',
    );
    const segmentLive =
      options.live && isLastTimeline && (entry.isFinalFlush || hasRunningTool);

    let localDurationMs: number | null = null;
    if (totalTimelineCount === 1) {
      localDurationMs = options.durationMs;
    } else if (
      entry.firstStepAtMs !== null &&
      entry.nextStepAtMs !== null &&
      entry.nextStepAtMs >= entry.firstStepAtMs
    ) {
      localDurationMs = entry.nextStepAtMs - entry.firstStepAtMs;
    } else if (emittedTimelineSeq === 0) {
      localDurationMs = options.durationMs;
    }

    const model = buildTimelineModel(entry.items, {
      live: segmentLive,
      durationMs: segmentLive ? null : localDurationMs,
      startedAt: segmentLive ? startedAt : null,
      runStatus,
      hasPendingApproval: options.hasPendingApproval,
      hasFinalAnswer,
    });
    if (model.nodes.length > 0) {
      segments.push({
        kind: 'timeline',
        key: entry.key,
        timelineKey: entry.timelineKey,
        model,
        sourceStepKeys: entry.sourceStepKeys,
      });
      emittedTimelineSeq += 1;
    }
  }
  return segments;
}

/**
 * 将流式 `StreamBuffer` 转换为与落盘完全同构的交替局部过程组与实质正文段，
 * 复用 `segmentDraftItems` 的阶段保序语义、`isSubstantiveMarkdownText` 判定与 `buildTimelineModel` 构建器。
 */
export function buildDraftTimelineSegments(
  draft: Draft,
  options: {
    startedAt?: string | null;
    durationMs?: number | null;
  } = {},
): DraftTimelineOutput {
  const live = !draft.ended;
  const segmented = segmentDraftItems(draft.items);
  const defaultTimelineKey = `run:${draft.runId}:0`;

  let lastProcessIndex = -1;
  for (let i = 0; i < segmented.length; i += 1) {
    const seg = segmented[i];
    if (seg && (seg.kind === 'reasoning' || seg.kind === 'tools')) {
      lastProcessIndex = i;
    }
  }

  // 优先采用外部传入的 run.started 时间戳，回退到首个工具调用的 startedAt
  let resolvedStartedAt = options.startedAt ?? null;
  if (!resolvedStartedAt) {
    for (const item of draft.items) {
      if (item.kind === 'tool' && item.startedAt) {
        resolvedStartedAt = item.startedAt;
        break;
      }
    }
  }

  type PendingDraftSegment =
    | {
        kind: 'pending-timeline';
        key: string;
        timelineKey: string;
        items: TimelineInputItem[];
        startedAt: string | null;
        isFinalFlush: boolean;
      }
    | {
        kind: 'live-text';
        key: string;
        text: string;
      };

  const pending: PendingDraftSegment[] = [];
  let bufferItems: TimelineInputItem[] = [];
  let bufferStartedAt: string | null = null;
  let timelineSeq = 0;

  const flushDraftTimeline = (isFinalFlush: boolean) => {
    if (bufferItems.length === 0) return;
    const timelineKey = `run:${draft.runId}:${timelineSeq}`;
    pending.push({
      kind: 'pending-timeline',
      key: `${timelineKey}:proc`,
      timelineKey,
      items: bufferItems,
      startedAt:
        bufferStartedAt ?? (timelineSeq === 0 ? resolvedStartedAt : null),
      isFinalFlush,
    });
    timelineSeq += 1;
    bufferItems = [];
    bufferStartedAt = null;
  };

  for (let i = 0; i < segmented.length; i += 1) {
    const seg = segmented[i];
    if (!seg) continue;

    if (seg.kind === 'reasoning') {
      bufferItems.push({
        kind: 'thought',
        id: `draft:${draft.runId}:${seg.key}`,
        text: seg.text,
        durationMs: null,
        streaming: live && i === segmented.length - 1,
      });
    } else if (seg.kind === 'tools') {
      for (const tool of seg.tools) {
        if (!bufferStartedAt && tool.startedAt) {
          bufferStartedAt = tool.startedAt;
        }
        bufferItems.push({
          kind: 'tool',
          tool: streamToolToTimelineTool(tool),
        });
      }
    } else if (i < lastProcessIndex && !isSubstantiveMarkdownText(seg.text)) {
      bufferItems.push({
        kind: 'commentary',
        id: `draft:${draft.runId}:${seg.key}`,
        text: seg.text,
      });
    } else if (seg.text.length > 0) {
      flushDraftTimeline(i > lastProcessIndex);
      pending.push({
        kind: 'live-text',
        key: seg.key,
        text: seg.text,
      });
    }
  }
  flushDraftTimeline(true);

  let lastPendingTimelineIdx = -1;
  const finalTexts: { key: string; text: string }[] = [];
  for (let idx = 0; idx < pending.length; idx += 1) {
    const entry = pending[idx];
    if (entry?.kind === 'pending-timeline') {
      lastPendingTimelineIdx = idx;
    } else if (entry?.kind === 'live-text') {
      finalTexts.push({ key: entry.key, text: entry.text });
    }
  }

  const segments: DraftRenderSegment[] = [];
  let lastTimeline: {
    model: ProcessTimelineModel;
    timelineKey: string;
  } | null = null;

  for (let idx = 0; idx < pending.length; idx += 1) {
    const entry = pending[idx];
    if (!entry) continue;
    if (entry.kind === 'live-text') {
      segments.push(entry);
      continue;
    }
    const isLastTimeline = idx === lastPendingTimelineIdx;
    const segmentLive = live && isLastTimeline;
    const model = buildTimelineModel(entry.items, {
      live: segmentLive,
      durationMs:
        lastPendingTimelineIdx === idx && segments.length === 0
          ? (options.durationMs ?? null)
          : null,
      startedAt: segmentLive ? (entry.startedAt ?? resolvedStartedAt) : null,
      hasFinalAnswer: finalTexts.length > 0,
    });
    if (model.nodes.length > 0) {
      segments.push({
        kind: 'timeline',
        key: entry.key,
        timelineKey: entry.timelineKey,
        model,
      });
      lastTimeline = { model, timelineKey: entry.timelineKey };
    }
  }

  return {
    segments,
    timeline: lastTimeline?.model ?? null,
    timelineKey: lastTimeline?.timelineKey ?? defaultTimelineKey,
    finalTexts,
  };
}
