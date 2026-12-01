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

/** 节点类型名，供 Tiptap 节点定义与序列化器共享。 */
export const COMPOSER_TOKEN_NODE_NAME = 'composerToken';

function isTokenKind(value: unknown): value is ComposerTokenKind {
  return (
    value === 'bot_mention' ||
    value === 'file_mention' ||
    value === 'chat_mention' ||
    value === 'slash_command' ||
    value === 'skill_ref'
  );
}

function isSkillSource(value: unknown): value is SkillSource {
  return (
    value === 'project' ||
    value === 'personal' ||
    value === 'bot' ||
    value === 'plugin'
  );
}

function stringAttr(attrs: Record<string, unknown>, key: string): string {
  const val = attrs[key];
  return typeof val === 'string' ? val : '';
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
        stringAttr(attrs, 'handle') || label.replace(/^@/, '') || botId;
      return { type: 'bot_mention', bot_id: botId, handle };
    }
    case 'file_mention': {
      const path = stringAttr(attrs, 'path') || id;
      const display = label || `@${fileBaseName(path)}`;
      return { type: 'file_mention', path, label: display };
    }
    case 'chat_mention': {
      const sessionId = stringAttr(attrs, 'sessionId') || id;
      const botId = stringAttr(attrs, 'botId');
      const title =
        stringAttr(attrs, 'title') || label.replace(/^#/, '') || sessionId;
      return {
        type: 'chat_mention',
        session_id: sessionId,
        bot_id: botId,
        title,
      };
    }
    case 'slash_command': {
      const command = stringAttr(attrs, 'command') || label || id;
      const rawSource = attrs.commandSource;
      const source = rawSource === 'provider' ? 'provider' : 'builtin';
      return { type: 'slash_command', command, source };
    }
    case 'skill_ref': {
      const skillId = stringAttr(attrs, 'skillId') || id;
      const name =
        stringAttr(attrs, 'skillName') || label.replace(/^\$/, '') || skillId;
      const rawSource = attrs.skillSource;
      const source: SkillSource = isSkillSource(rawSource)
        ? rawSource
        : 'project';
      return { type: 'skill_ref', skill_id: skillId, name, source };
    }
  }
}

/** 将单个结构化片段转换为 ProseMirror 原子节点属性。 */
export function segmentToTokenAttrs(
  segment: Exclude<ComposerSegment, { type: 'text' }>,
): ComposerTokenAttrs {
  switch (segment.type) {
    case 'bot_mention':
      return {
        kind: 'bot_mention',
        id: segment.bot_id,
        label: `@${segment.handle}`,
        botId: segment.bot_id,
        handle: segment.handle,
      };
    case 'file_mention':
      return {
        kind: 'file_mention',
        id: segment.path,
        label: segment.label || `@${fileBaseName(segment.path)}`,
        path: segment.path,
      };
    case 'chat_mention':
      return {
        kind: 'chat_mention',
        id: segment.session_id,
        label: `#${segment.title}`,
        sessionId: segment.session_id,
        botId: segment.bot_id,
        title: segment.title,
      };
    case 'slash_command':
      return {
        kind: 'slash_command',
        id: segment.command,
        label: segment.command,
        command: segment.command,
        commandSource: segment.source,
      };
    case 'skill_ref':
      return {
        kind: 'skill_ref',
        id: segment.skill_id,
        label: `$${segment.name}`,
        skillId: segment.skill_id,
        skillName: segment.name,
        skillSource: segment.source,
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
  }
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

  const plainText = merged.map(segmentToPlainText).join('');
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
