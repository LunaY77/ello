import type { JSONContent } from '@tiptap/core';
import type { Node as ProseMirrorNode } from '@tiptap/pm/model';

import { fileBaseName } from './suggest';
import type {
  ComposerSegment,
  ComposerTokenAttrs,
  ComposerTokenKind,
  SerializedComposerMessage,
  SkillSource,
} from './types';

import type { MessageSegment } from '@/lib/api';
import type { Attachment } from '@/store/composer-drafts';

/** 节点类型名，供 Tiptap 节点定义与序列化器共享。 */
export const COMPOSER_TOKEN_NODE_NAME = 'composerToken';

function isTokenKind(value: unknown): value is ComposerTokenKind {
  return (
    value === 'bot_mention' ||
    value === 'file_mention' ||
    value === 'chat_mention' ||
    value === 'slash_command' ||
    value === 'skill_ref' ||
    value === 'image_ref'
  );
}

function isSkillSource(value: unknown): value is SkillSource {
  return (
    value === 'project' ||
    value === 'personal' ||
    value === 'bot' ||
    value === 'plugin' ||
    value === 'builtin'
  );
}

/** 计算活图（`kind === 'image'`）的稳定 ID 到 `1..N` 下标的实时映射。 */
export function buildLiveImageIndexMap(
  attachments: readonly Attachment[],
): Map<string, number> {
  const map = new Map<string, number>();
  let idx = 1;
  for (const att of attachments) {
    if (att.kind === 'image') {
      map.set(att.id, idx);
      idx += 1;
    }
  }
  return map;
}

/** 提交前将所有 `image_ref` 的 `index` 替换为当前活图实时下标。 */
export function resolveImageRefSegments(
  segments: readonly ComposerSegment[],
  attachments: readonly Attachment[],
): ComposerSegment[] {
  const indexMap = buildLiveImageIndexMap(attachments);
  return segments.map((seg) =>
    seg.type === 'image_ref'
      ? {
          ...seg,
          index: indexMap.get(seg.attachment_id) ?? 0,
        }
      : seg,
  );
}

/** 将前端 `ComposerSegment[]` 转换为 OpenAPI `MessageSegment[]`。 */
export function composerSegmentsToApiSegments(
  segments: readonly ComposerSegment[],
  attachments?: readonly Attachment[],
): MessageSegment[] {
  const indexMap = attachments ? buildLiveImageIndexMap(attachments) : null;
  return segments.map((seg): MessageSegment => {
    switch (seg.type) {
      case 'text':
        return { type: 'text', text: seg.text };
      case 'bot_mention':
        return { type: 'bot', bot_id: seg.bot_id, handle: seg.handle };
      case 'file_mention':
        return { type: 'file', path: seg.path };
      case 'chat_mention':
        return {
          type: 'chat',
          session_id: seg.session_id,
          title: seg.title,
        };
      case 'slash_command':
        return {
          type: 'cmd',
          name: seg.command.replace(/^\//, ''),
          args: '',
        };
      case 'skill_ref':
        return {
          type: 'skill',
          name: seg.name,
          source: seg.source === 'builtin' ? null : seg.source,
        };
      case 'image_ref':
        return {
          type: 'image_ref',
          index: indexMap?.get(seg.attachment_id) ?? seg.index,
          attachment_id: seg.attachment_id,
        };
    }
  });
}

/** 将服务端返回的 `MessageSegment[]`（如 Rewind `prefill_segments`）还原为前端 `ComposerSegment[]`。 */
export function apiSegmentsToComposerSegments(
  apiSegments: readonly MessageSegment[],
): ComposerSegment[] {
  const out: ComposerSegment[] = [];
  for (const seg of apiSegments) {
    switch (seg.type) {
      case 'text':
        out.push({ type: 'text', text: seg.text });
        break;
      case 'bot':
        out.push({
          type: 'bot_mention',
          bot_id: seg.bot_id ?? '',
          handle: seg.handle ?? seg.bot_id ?? '',
        });
        break;
      case 'file':
        out.push({
          type: 'file_mention',
          path: seg.path,
          label: fileBaseName(seg.path),
        });
        break;
      case 'chat':
        out.push({
          type: 'chat_mention',
          session_id: seg.session_id,
          bot_id: '',
          title: seg.title ?? seg.session_id,
        });
        break;
      case 'cmd':
        out.push({
          type: 'slash_command',
          command: seg.name.startsWith('/') ? seg.name : `/${seg.name}`,
          source: 'builtin',
        });
        break;
      case 'skill':
        out.push({
          type: 'skill_ref',
          skill_id: seg.name,
          name: seg.name,
          source: seg.source ?? 'project',
        });
        break;
      case 'image_ref':
        out.push({
          type: 'image_ref',
          index: seg.index,
          attachment_id: seg.attachment_id,
        });
        break;
    }
  }
  return out;
}

function stringAttr(attrs: Record<string, unknown>, key: string): string {
  const val = attrs[key];
  return typeof val === 'string' ? val : '';
}

/** 去除原子块展示文案前导触发符号（`@`、`/`、`$`、`#`），保证渲染芯片简洁无符号冗余。 */
export function stripTokenTriggerPrefix(text: string): string {
  return text.replace(/^[@/$#]+/, '');
}

/** 计算结构化非文本片段在 UI 芯片与队列预览中的无符号展示文本。 */
export function formatSegmentDisplayLabel(
  segment: Exclude<ComposerSegment, { type: 'text' }>,
): string {
  switch (segment.type) {
    case 'bot_mention':
      return stripTokenTriggerPrefix(segment.handle || segment.bot_id);
    case 'file_mention':
      return (
        stripTokenTriggerPrefix(segment.label) ||
        stripTokenTriggerPrefix(fileBaseName(segment.path))
      );
    case 'chat_mention':
      return stripTokenTriggerPrefix(segment.title || segment.session_id);
    case 'slash_command':
      return stripTokenTriggerPrefix(segment.command);
    case 'skill_ref':
      return stripTokenTriggerPrefix(segment.name || segment.skill_id);
    case 'image_ref':
      return segment.index > 0 ? `Image #${segment.index}` : 'Image';
  }
}

/** 计算 ProseMirror 原子节点属性在 UI 芯片中的无符号展示文本。 */
export function formatTokenDisplayLabel(
  kind: ComposerTokenKind,
  attrs: Record<string, unknown>,
): string {
  const id = stringAttr(attrs, 'id');
  const rawLabel = stringAttr(attrs, 'label');

  switch (kind) {
    case 'bot_mention': {
      const handle = stringAttr(attrs, 'handle') || stringAttr(attrs, 'botId');
      return stripTokenTriggerPrefix(handle || rawLabel || id);
    }
    case 'file_mention': {
      const path = stringAttr(attrs, 'path') || id;
      return (
        stripTokenTriggerPrefix(rawLabel) ||
        stripTokenTriggerPrefix(fileBaseName(path)) ||
        stripTokenTriggerPrefix(path)
      );
    }
    case 'chat_mention': {
      const title = stringAttr(attrs, 'title') || rawLabel || id;
      return stripTokenTriggerPrefix(title);
    }
    case 'slash_command': {
      const command = stringAttr(attrs, 'command') || rawLabel || id;
      return stripTokenTriggerPrefix(command);
    }
    case 'skill_ref': {
      const name =
        stringAttr(attrs, 'skillName') ||
        rawLabel ||
        stringAttr(attrs, 'skillId') ||
        id;
      return stripTokenTriggerPrefix(name);
    }
    case 'image_ref': {
      return rawLabel || 'Image';
    }
  }
}

/** 将原子节点属性转换为结构化 `ComposerSegment`。 */
export function tokenAttrsToSegment(
  attrs: Record<string, unknown>,
): ComposerSegment | null {
  const kind = attrs.kind;
  if (!isTokenKind(kind)) return null;
  const id = stringAttr(attrs, 'id');
  const label = stringAttr(attrs, 'label');

  switch (kind) {
    case 'bot_mention': {
      const botId = stringAttr(attrs, 'botId') || id;
      const handle =
        stripTokenTriggerPrefix(stringAttr(attrs, 'handle') || label) || botId;
      const sessionId = stringAttr(attrs, 'sessionId');
      const sessionTitle = stripTokenTriggerPrefix(stringAttr(attrs, 'title'));
      return {
        type: 'bot_mention',
        bot_id: botId,
        handle,
        ...(sessionId ? { session_id: sessionId } : {}),
        ...(sessionTitle ? { session_title: sessionTitle } : {}),
      };
    }
    case 'file_mention': {
      const path = stringAttr(attrs, 'path') || id;
      const display = stripTokenTriggerPrefix(label) || fileBaseName(path);
      return { type: 'file_mention', path, label: display };
    }
    case 'chat_mention': {
      const sessionId = stringAttr(attrs, 'sessionId') || id;
      const botId = stringAttr(attrs, 'botId');
      const title =
        stripTokenTriggerPrefix(stringAttr(attrs, 'title') || label) ||
        sessionId;
      return {
        type: 'chat_mention',
        session_id: sessionId,
        bot_id: botId,
        title,
      };
    }
    case 'slash_command': {
      const rawCommand = stringAttr(attrs, 'command') || id || label;
      const command = rawCommand.startsWith('/')
        ? rawCommand
        : `/${stripTokenTriggerPrefix(rawCommand)}`;
      const rawSource = attrs.commandSource;
      const source = rawSource === 'provider' ? 'provider' : 'builtin';
      return { type: 'slash_command', command, source };
    }
    case 'skill_ref': {
      const skillId = stringAttr(attrs, 'skillId') || id;
      const name =
        stripTokenTriggerPrefix(stringAttr(attrs, 'skillName') || label) ||
        skillId;
      const rawSource = attrs.skillSource;
      const source: SkillSource = isSkillSource(rawSource)
        ? rawSource
        : 'project';
      return { type: 'skill_ref', skill_id: skillId, name, source };
    }
    case 'image_ref': {
      const attachmentId = stringAttr(attrs, 'attachmentId') || id;
      return { type: 'image_ref', index: 0, attachment_id: attachmentId };
    }
  }
}

/** 将单个结构化片段转换为 ProseMirror 原子节点属性（展示 `label` 不含触发符号）。 */
export function segmentToTokenAttrs(
  segment: Exclude<ComposerSegment, { type: 'text' }>,
): ComposerTokenAttrs {
  const displayLabel = formatSegmentDisplayLabel(segment);
  switch (segment.type) {
    case 'bot_mention':
      return {
        kind: 'bot_mention',
        id: segment.session_id
          ? `${segment.bot_id}:${segment.session_id}`
          : segment.bot_id,
        label: displayLabel,
        botId: segment.bot_id,
        handle: stripTokenTriggerPrefix(segment.handle),
        ...(segment.session_id ? { sessionId: segment.session_id } : {}),
        ...(segment.session_title
          ? { title: stripTokenTriggerPrefix(segment.session_title) }
          : {}),
      };
    case 'file_mention':
      return {
        kind: 'file_mention',
        id: segment.path,
        label: displayLabel,
        path: segment.path,
      };
    case 'chat_mention':
      return {
        kind: 'chat_mention',
        id: segment.session_id,
        label: displayLabel,
        sessionId: segment.session_id,
        botId: segment.bot_id,
        title: stripTokenTriggerPrefix(segment.title),
      };
    case 'slash_command':
      return {
        kind: 'slash_command',
        id: segment.command,
        label: displayLabel,
        command: segment.command,
        commandSource: segment.source,
      };
    case 'skill_ref':
      return {
        kind: 'skill_ref',
        id: segment.skill_id,
        label: displayLabel,
        skillId: segment.skill_id,
        skillName: stripTokenTriggerPrefix(segment.name),
        skillSource: segment.source,
      };
    case 'image_ref':
      return {
        kind: 'image_ref',
        id: segment.attachment_id,
        label: 'Image',
        attachmentId: segment.attachment_id,
      };
  }
}

/** 将单个片段渲染为纯文本回退字符串。 */
export function segmentToPlainText(segment: ComposerSegment): string {
  switch (segment.type) {
    case 'text':
      return segment.text;
    case 'bot_mention':
      return `@${segment.handle}`;
    case 'file_mention':
      return `@${segment.path}`;
    case 'chat_mention':
      return `#${segment.title}`;
    case 'slash_command':
      return segment.command;
    case 'skill_ref':
      return `$${segment.name}`;
    case 'image_ref':
      return segment.index > 0 ? `[Image #${segment.index}]` : '[Image]';
  }
}

const CLOSING_PUNCT_START_RE = /^[,.;:!?)}\]'"。，；！？、]/;
const OPENING_PUNCT_END_RE = /[([{"'（【「]$/;

/**
 * 将保序结构化片段序列化为防粘连的纯文本回退字符串：
 * 若非文本原子块与紧邻文本或另一原子块之间缺少空白，自动补单空格（如 `@coder你好` → `@coder 你好`、`@coder/compact` → `@coder /compact`），且绝不产生双空格。
 */
export function segmentsToPlainText(
  segments: readonly ComposerSegment[],
): string {
  let out = '';
  for (let i = 0; i < segments.length; i += 1) {
    const curr = segments[i];
    if (!curr) continue;
    const prev = i > 0 ? segments[i - 1] : undefined;

    if (prev) {
      if (prev.type !== 'text' && curr.type !== 'text') {
        out += ' ';
      } else if (prev.type !== 'text' && curr.type === 'text') {
        if (
          curr.text.length > 0 &&
          !/^\s/.test(curr.text) &&
          !CLOSING_PUNCT_START_RE.test(curr.text)
        ) {
          out += ' ';
        }
      } else if (prev.type === 'text' && curr.type !== 'text') {
        if (
          prev.text.length > 0 &&
          !/\s$/.test(prev.text) &&
          !OPENING_PUNCT_END_RE.test(prev.text)
        ) {
          out += ' ';
        }
      }
    }

    out += segmentToPlainText(curr);
  }
  return out;
}

function finalizeSegments(
  rawSegments: readonly ComposerSegment[],
): SerializedComposerMessage {
  const merged: ComposerSegment[] = [];
  for (const seg of rawSegments) {
    if (seg.type === 'text') {
      if (seg.text.length === 0) continue;
      const last = merged[merged.length - 1];
      if (last?.type === 'text') {
        last.text += seg.text;
      } else {
        merged.push({ type: 'text', text: seg.text });
      }
    } else {
      merged.push(seg);
    }
  }

  // 裁剪首尾纯空白文本，同时保持原子块之间的完整顺序与空格。
  const first = merged[0];
  if (first?.type === 'text') {
    const trimmedStart = first.text.replace(/^\s+/, '');
    if (trimmedStart.length === 0) merged.shift();
    else first.text = trimmedStart;
  }
  const last = merged[merged.length - 1];
  if (last?.type === 'text') {
    const trimmedEnd = last.text.replace(/\s+$/, '');
    if (trimmedEnd.length === 0) merged.pop();
    else last.text = trimmedEnd;
  }

  const plainText = segmentsToPlainText(merged);
  const mentionedBotIds: string[] = [];
  for (const seg of merged) {
    if (seg.type === 'bot_mention') {
      mentionedBotIds.push(seg.bot_id);
    }
  }
  const hasContent = merged.some((seg) =>
    seg.type === 'text' ? seg.text.trim().length > 0 : true,
  );

  return {
    segments: merged,
    plainText,
    mentionedBotIds,
    hasContent,
  };
}

/** 将 ProseMirror 文档严格按输入先后顺序序列化为 `segments[]` 与纯文本回退。 */
export function serializeComposerDoc(
  doc: ProseMirrorNode,
): SerializedComposerMessage {
  const raw: ComposerSegment[] = [];

  doc.forEach((block, _offset, blockIndex) => {
    if (blockIndex > 0) {
      raw.push({ type: 'text', text: '\n' });
    }
    block.forEach((child) => {
      if (child.isText && child.text) {
        raw.push({ type: 'text', text: child.text });
      } else if (child.type.name === COMPOSER_TOKEN_NODE_NAME) {
        const segment = tokenAttrsToSegment(child.attrs);
        if (segment) raw.push(segment);
      } else if (child.type.name === 'hardBreak') {
        raw.push({ type: 'text', text: '\n' });
      }
    });
  });

  return finalizeSegments(raw);
}

/** 将 Tiptap JSONContent 序列化为保序 `segments[]` 与纯文本回退。 */
export function serializeComposerJson(
  doc: JSONContent,
): SerializedComposerMessage {
  const raw: ComposerSegment[] = [];
  const blocks = doc.content ?? [];

  blocks.forEach((block, blockIndex) => {
    if (blockIndex > 0) {
      raw.push({ type: 'text', text: '\n' });
    }
    for (const child of block.content ?? []) {
      if (child.type === 'text' && typeof child.text === 'string') {
        raw.push({ type: 'text', text: child.text });
      } else if (child.type === COMPOSER_TOKEN_NODE_NAME && child.attrs) {
        const segment = tokenAttrsToSegment(child.attrs);
        if (segment) raw.push(segment);
      } else if (child.type === 'hardBreak') {
        raw.push({ type: 'text', text: '\n' });
      }
    }
  });

  return finalizeSegments(raw);
}

/** 将纯文本（支持多行 `\n`）转为 Tiptap 段落文档。 */
export function plainTextToTiptapContent(text: string): JSONContent {
  if (!text) {
    return { type: 'doc', content: [{ type: 'paragraph' }] };
  }
  const lines = text.split('\n');
  return {
    type: 'doc',
    content: lines.map((line) =>
      line.length > 0
        ? { type: 'paragraph', content: [{ type: 'text', text: line }] }
        : { type: 'paragraph' },
    ),
  };
}

/** 将结构化 `segments[]` 还原为 Tiptap JSON 文档（用于队列撤回与 Story 预置）。 */
export function segmentsToTiptapContent(
  segments: readonly ComposerSegment[],
): JSONContent {
  if (segments.length === 0) {
    return { type: 'doc', content: [{ type: 'paragraph' }] };
  }
  const paragraphs: JSONContent[][] = [[]];
  const pushNode = (node: JSONContent) => {
    const current = paragraphs[paragraphs.length - 1];
    current?.push(node);
  };

  for (const segment of segments) {
    if (segment.type === 'text') {
      const parts = segment.text.split('\n');
      parts.forEach((part, idx) => {
        if (idx > 0) paragraphs.push([]);
        if (part.length > 0) {
          pushNode({ type: 'text', text: part });
        }
      });
    } else {
      pushNode({
        type: COMPOSER_TOKEN_NODE_NAME,
        attrs: segmentToTokenAttrs(segment),
      });
    }
  }

  return {
    type: 'doc',
    content: paragraphs.map((nodes) =>
      nodes.length > 0
        ? { type: 'paragraph', content: nodes }
        : { type: 'paragraph' },
    ),
  };
}
