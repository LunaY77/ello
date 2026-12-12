import { mergeAttributes, Node } from '@tiptap/core';
import { NodeSelection, TextSelection } from '@tiptap/pm/state';

import {
  COMPOSER_TOKEN_NODE_NAME,
  formatTokenDisplayLabel,
  segmentToPlainText,
  tokenAttrsToSegment,
} from './serializer';
import type { ComposerTokenKind } from './types';

function resolveTokenKind(value: unknown): ComposerTokenKind {
  if (
    value === 'bot_mention' ||
    value === 'file_mention' ||
    value === 'chat_mention' ||
    value === 'slash_command' ||
    value === 'skill_ref' ||
    value === 'image_ref'
  ) {
    return value;
  }
  return 'bot_mention';
}

function attrSpec(dataAttr: string, defaultValue: string) {
  return {
    default: defaultValue,
    parseHTML: (element: HTMLElement) =>
      element.getAttribute(dataAttr) ?? defaultValue,
    renderHTML: (attributes: Record<string, unknown>) => {
      const value = attributes[dataAttr];
      return typeof value === 'string' && value.length > 0
        ? { [dataAttr]: value }
        : {};
    },
  };
}

/**
 * 行内不可编辑原子节点（`inline: true, atom: true`）：
 * 承载 `@bot`、`@file`、`#chat`、`/` 命令与 `$skill`，保证 Backspace / Delete 单键整删、无损粘贴与左右键跨块导航。
 */
export const ComposerTokenNode = Node.create({
  name: COMPOSER_TOKEN_NODE_NAME,
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  draggable: false,

  addAttributes() {
    return {
      kind: {
        ...attrSpec('data-token-kind', 'bot_mention'),
        renderHTML: (attrs: Record<string, unknown>) => ({
          'data-token-kind':
            typeof attrs.kind === 'string' ? attrs.kind : 'bot_mention',
        }),
      },
      id: {
        ...attrSpec('data-token-id', ''),
        renderHTML: (attrs: Record<string, unknown>) => ({
          'data-token-id': typeof attrs.id === 'string' ? attrs.id : '',
        }),
      },
      label: {
        ...attrSpec('data-token-label', ''),
        renderHTML: (attrs: Record<string, unknown>) => ({
          'data-token-label':
            typeof attrs.label === 'string' ? attrs.label : '',
        }),
      },
      name: {
        ...attrSpec('data-token-name', ''),
        parseHTML: (element: HTMLElement) =>
          element.getAttribute('data-token-name') ??
          element.getAttribute('data-token-label') ??
          '',
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.name === 'string' && attrs.name
            ? { 'data-token-name': attrs.name }
            : {},
      },
      botId: {
        ...attrSpec('data-token-bot-id', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.botId === 'string' && attrs.botId
            ? { 'data-token-bot-id': attrs.botId }
            : {},
      },
      path: {
        ...attrSpec('data-token-path', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.path === 'string' && attrs.path
            ? { 'data-token-path': attrs.path }
            : {},
      },
      sessionId: {
        ...attrSpec('data-token-session-id', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.sessionId === 'string' && attrs.sessionId
            ? { 'data-token-session-id': attrs.sessionId }
            : {},
      },
      title: {
        ...attrSpec('data-token-title', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.title === 'string' && attrs.title
            ? { 'data-token-title': attrs.title }
            : {},
      },
      command: {
        ...attrSpec('data-token-command', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.command === 'string' && attrs.command
            ? { 'data-token-command': attrs.command }
            : {},
      },
      commandSource: {
        ...attrSpec('data-token-command-source', 'builtin'),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.commandSource === 'string' && attrs.commandSource
            ? { 'data-token-command-source': attrs.commandSource }
            : {},
      },
      skillId: {
        ...attrSpec('data-token-skill-id', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.skillId === 'string' && attrs.skillId
            ? { 'data-token-skill-id': attrs.skillId }
            : {},
      },
      skillName: {
        ...attrSpec('data-token-skill-name', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.skillName === 'string' && attrs.skillName
            ? { 'data-token-skill-name': attrs.skillName }
            : {},
      },
      skillSource: {
        ...attrSpec('data-token-skill-source', 'project'),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.skillSource === 'string' && attrs.skillSource
            ? { 'data-token-skill-source': attrs.skillSource }
            : {},
      },
      attachmentId: {
        ...attrSpec('data-token-attachment-id', ''),
        renderHTML: (attrs: Record<string, unknown>) =>
          typeof attrs.attachmentId === 'string' && attrs.attachmentId
            ? { 'data-token-attachment-id': attrs.attachmentId }
            : {},
      },
    };
  },

  parseHTML() {
    return [{ tag: 'span[data-composer-token]' }];
  },

  renderHTML({ node, HTMLAttributes }) {
    const kind = resolveTokenKind(node.attrs.kind);
    const label = formatTokenDisplayLabel(kind, node.attrs);
    return [
      'span',
      mergeAttributes(HTMLAttributes, {
        'data-composer-token': 'true',
        contenteditable: 'false',
      }),
      label,
    ];
  },

  renderText({ node }) {
    const segment = tokenAttrsToSegment(node.attrs);
    if (segment) return segmentToPlainText(segment);
    return typeof node.attrs.label === 'string' ? node.attrs.label : '';
  },

  addKeyboardShortcuts() {
    return {
      'Mod-a': ({ editor }) => {
        if (editor.view.composing) return false;
        return editor.commands.selectAll();
      },
      Backspace: ({ editor }) => {
        if (editor.view.composing) return false;
        const { state } = editor;
        const { selection } = state;

        if (
          selection instanceof NodeSelection &&
          selection.node.type.name === COMPOSER_TOKEN_NODE_NAME
        ) {
          editor.view.dispatch(state.tr.deleteSelection());
          return true;
        }

        if (!selection.empty) return false;
        const { $from } = selection;
        const before = $from.nodeBefore;
        if (before?.type.name === COMPOSER_TOKEN_NODE_NAME) {
          editor.view.dispatch(
            state.tr.delete($from.pos - before.nodeSize, $from.pos),
          );
          return true;
        }
        // 若光标紧跟在「原子块 + 自动尾随空格」之后，单次 Backspace 整块删除原子块及其尾随空格。
        if (before?.isText && before.text?.endsWith(' ') && $from.pos >= 2) {
          const posBeforeSpace = $from.pos - 1;
          const tokenBeforeSpace = state.doc.resolve(posBeforeSpace).nodeBefore;
          if (tokenBeforeSpace?.type.name === COMPOSER_TOKEN_NODE_NAME) {
            editor.view.dispatch(
              state.tr.delete(
                posBeforeSpace - tokenBeforeSpace.nodeSize,
                $from.pos,
              ),
            );
            return true;
          }
        }
        return false;
      },
      Delete: ({ editor }) => {
        if (editor.view.composing) return false;
        const { state } = editor;
        const { selection } = state;

        if (
          selection instanceof NodeSelection &&
          selection.node.type.name === COMPOSER_TOKEN_NODE_NAME
        ) {
          editor.view.dispatch(state.tr.deleteSelection());
          return true;
        }

        if (!selection.empty) return false;
        const { $from } = selection;
        const after = $from.nodeAfter;
        if (after?.type.name === COMPOSER_TOKEN_NODE_NAME) {
          editor.view.dispatch(
            state.tr.delete($from.pos, $from.pos + after.nodeSize),
          );
          return true;
        }
        return false;
      },
      ArrowLeft: ({ editor }) => {
        if (editor.view.composing) return false;
        const { state } = editor;
        const { selection } = state;
        if (!selection.empty) return false;
        const { $from } = selection;
        const before = $from.nodeBefore;
        if (before?.type.name === COMPOSER_TOKEN_NODE_NAME) {
          const targetPos = $from.pos - before.nodeSize;
          editor.view.dispatch(
            state.tr.setSelection(TextSelection.create(state.doc, targetPos)),
          );
          return true;
        }
        return false;
      },
      ArrowRight: ({ editor }) => {
        if (editor.view.composing) return false;
        const { state } = editor;
        const { selection } = state;
        if (!selection.empty) return false;
        const { $from } = selection;
        const after = $from.nodeAfter;
        if (after?.type.name === COMPOSER_TOKEN_NODE_NAME) {
          const targetPos = $from.pos + after.nodeSize;
          editor.view.dispatch(
            state.tr.setSelection(TextSelection.create(state.doc, targetPos)),
          );
          return true;
        }
        return false;
      },
    };
  },
});
