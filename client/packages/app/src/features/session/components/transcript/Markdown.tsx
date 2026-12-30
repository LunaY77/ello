import { cjk } from '@streamdown/cjk';
import { code } from '@streamdown/code';
import { useQueryClient } from '@tanstack/react-query';
import { Component, memo, useCallback, useMemo, type ReactNode } from 'react';
import {
  defaultRehypePlugins,
  defaultRemarkPlugins,
  Streamdown,
  type Components,
  type LinkSafetyModalProps,
  type StreamdownTranslations,
} from 'streamdown';

import {
  createRehypeTranscriptRefs,
  remarkWorkspaceFileLinks,
} from './assistant-refs';
import {
  AssistantBotRefChip,
  AssistantFileRefChip,
  AssistantItemRefChip,
  type ItemChipStatus,
} from './AssistantRefChip';
import {
  capElloVisualDirectives,
  createRehypeElloVisual,
  createRehypeHtmlPreview,
} from './ello-visual-plugin';
import {
  generateRandomHex,
  holdIncompleteVisualDirective,
} from './ello-visual-security';
import { ElloVisualCard } from './ElloVisualCard';
import { HtmlCodeBlockPreview } from './HtmlCodeBlockPreview';
import { sanitizeMarkdownUrl } from './markdown-url';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { queryKeys, useBots } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { Session } from '@/lib/api';
import { openLink } from '@/lib/links';
import { getWorkbenchActions, getWorkbenchState } from '@/store/workbench';

// 模块顶层：单一进程级 128-bit 随机 nonce 与稳定插件列表，避免 DraftView → StepView 跨实例挂载命中 Streamdown 块缓存时 nonce 失配。
const MODULE_RENDER_NONCE = generateRandomHex(16);
const PLUGINS = { code, cjk };
const REMARK_PLUGINS = [
  ...Object.values(defaultRemarkPlugins),
  remarkWorkspaceFileLinks,
];
const BASE_REHYPE_PLUGINS = Object.values(defaultRehypePlugins);
const ELLO_VISUAL_PLUGIN = createRehypeElloVisual(MODULE_RENDER_NONCE);
const HTML_PREVIEW_PLUGIN = createRehypeHtmlPreview(MODULE_RENDER_NONCE);

function parseOptionalLine(value: unknown): number | undefined {
  if (typeof value !== 'string' || !value) return undefined;
  const num = Number.parseInt(value, 10);
  return Number.isFinite(num) && num > 0 ? num : undefined;
}

function RenderFileRef(props: Record<string, unknown>) {
  const path = typeof props['data-path'] === 'string' ? props['data-path'] : '';
  if (!path) return null;
  return (
    <AssistantFileRefChip
      path={path}
      isDir={props['data-is-dir'] === 'true'}
      startLine={parseOptionalLine(props['data-start-line'])}
      endLine={parseOptionalLine(props['data-end-line'])}
      label={
        typeof props['data-label'] === 'string'
          ? props['data-label']
          : undefined
      }
    />
  );
}

function RenderBotRef(props: Record<string, unknown>) {
  const handle =
    typeof props['data-handle'] === 'string' ? props['data-handle'] : '';
  if (!handle) return null;
  return <AssistantBotRefChip handle={handle} />;
}

const ITEM_CHIP_STATUSES = new Set<ItemChipStatus>([
  'needs_you',
  'in_progress',
  'waiting',
  'done',
  'canceled',
]);

function RenderItemRef(props: Record<string, unknown>) {
  const itemId =
    typeof props['data-item-id'] === 'string' ? props['data-item-id'] : '';
  const numRaw =
    typeof props['data-number'] === 'string' ? props['data-number'] : '';
  const number = Number.parseInt(numRaw, 10);
  const title =
    typeof props['data-title'] === 'string' ? props['data-title'] : '';
  const statusRaw =
    typeof props['data-status'] === 'string'
      ? props['data-status']
      : 'in_progress';
  const status: ItemChipStatus = ITEM_CHIP_STATUSES.has(
    statusRaw as ItemChipStatus,
  )
    ? (statusRaw as ItemChipStatus)
    : 'in_progress';
  if (!itemId || !Number.isFinite(number)) return null;
  return (
    <AssistantItemRefChip
      itemId={itemId}
      number={number}
      title={title || `Item #${number}`}
      status={status}
    />
  );
}

const MARKDOWN_COMPONENTS: Components & Record<string, unknown> = {
  'ello-file-ref': RenderFileRef,
  'ello-bot-ref': RenderBotRef,
  'ello-item-ref': RenderItemRef,
};

const SHIKI_THEMES: ['github-light', 'github-dark'] = [
  'github-light',
  'github-dark',
];
/** 草稿不给复制按钮：能复制的是写进记录之后的回答。 */
const NO_CONTROLS = { code: false, table: false, mermaid: false };
const CONTROLS = {
  code: { copy: true, download: false },
  table: { copy: true, download: false, fullscreen: false },
  mermaid: false,
};
const TRANSLATIONS_ZH: Partial<StreamdownTranslations> = {
  close: '关闭',
  copied: '已复制',
  copyCode: '复制代码',
  copyLink: '复制链接',
  copyTable: '复制表格',
  copyTableAsCsv: '复制为 CSV',
  copyTableAsMarkdown: '复制为 Markdown',
  copyTableAsTsv: '复制为 TSV',
  externalLinkWarning: '即将离开 Ello，打开外部链接：',
  imageNotAvailable: '图片不可用',
  openExternalLink: '打开外部链接',
  openLink: '打开链接',
};

const TRANSLATIONS_EN: Partial<StreamdownTranslations> = {
  close: 'Close',
  copied: 'Copied',
  copyCode: 'Copy code',
  copyLink: 'Copy link',
  copyTable: 'Copy table',
  copyTableAsCsv: 'Copy as CSV',
  copyTableAsMarkdown: 'Copy as Markdown',
  copyTableAsTsv: 'Copy as TSV',
  externalLinkWarning: 'You are about to leave Ello and open an external link:',
  imageNotAvailable: 'Image unavailable',
  openExternalLink: 'Open external link',
  openLink: 'Open link',
};

/** 外链确认：显示完整 URL，确认后在系统浏览器（桌面版）或新标签页（Web 版）打开。 */
function LinkConfirm({ isOpen, onClose, url }: LinkSafetyModalProps) {
  const { pick } = useI18n();
  return (
    <Dialog
      open={isOpen}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="max-w-md" showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>
            {pick({ zh: '打开外部链接', en: 'Open external link' })}
          </DialogTitle>
          <DialogDescription className="font-mono text-xs break-normal [overflow-wrap:break-word] text-foreground">
            {url}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {pick({ zh: '取消', en: 'Cancel' })}
          </Button>
          <Button
            onClick={() => {
              onClose();
              void openLink(url);
            }}
          >
            {pick({ zh: '打开', en: 'Open' })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

const LINK_SAFETY = {
  enabled: true,
  renderModal: (props: LinkSafetyModalProps) => <LinkConfirm {...props} />,
};

interface Props {
  text: string;
  /** 正在输出：补全未闭合的 Markdown，新文字淡入，末尾带“正在输出”的点。 */
  streaming: boolean;
  /** 流式输出的实时响应（包括已 `end`、等记录替换的）：不给复制按钮。 */
  draft?: boolean;
  /** 当前会话 ID（供 `::ello-visual` 拉取会话隔离目录 HTML）。 */
  sessionId?: string | null;
}

/** 助手回答：流式时 `mode="streaming"`，结束后同一组件转为 isAnimating={false}，不重新挂载。 */
export const Markdown = memo(function Markdown({
  text,
  streaming,
  draft = false,
  sessionId,
}: Props) {
  const { locale } = useI18n();
  const queryClient = useQueryClient();
  const displayText = useMemo(
    () =>
      capElloVisualDirectives(holdIncompleteVisualDirective(text, streaming)),
    [streaming, text],
  );
  const handleOpenVisualInRightSplit = useCallback(
    (payload: { file: string; title: string; html: string }) => {
      const dataUrl = `data:text/html;charset=utf-8,${encodeURIComponent(payload.html)}`;
      const currentSession = sessionId
        ? queryClient.getQueryData<Session>(queryKeys.session(sessionId))
        : undefined;
      const wb = getWorkbenchState();
      const activeSpace = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
      const fallbackBotId =
        activeSpace && activeSpace.startsWith('bot:')
          ? activeSpace.slice(4)
          : null;
      const targetBotId = currentSession?.bot_id ?? fallbackBotId;
      const tabId = `browser:visual:${sessionId ?? 'local'}:${payload.file}`;
      if (targetBotId) {
        getWorkbenchActions().openToolTab(
          targetBotId,
          {
            kind: 'browser',
            id: tabId,
            browserTabId: `btab_visual_${payload.file.replace(/[^a-zA-Z0-9_-]/g, '_')}`,
            title: payload.title || payload.file,
            url: dataUrl,
            sessionId: sessionId ?? undefined,
            focus: true,
          },
          'secondary',
        );
        return;
      }
      getWorkbenchActions().openPanelTab({
        id: tabId,
        kind: 'browser',
        title: payload.title || payload.file,
      });
    },
    [queryClient, sessionId],
  );
  const components = useMemo<Components & Record<string, unknown>>(
    () => ({
      ...MARKDOWN_COMPONENTS,
      'ello-html-preview': (props: Record<string, unknown>) => {
        const nodeNonce =
          typeof props['data-ello-html-nonce'] === 'string'
            ? props['data-ello-html-nonce']
            : '';
        if (!nodeNonce || nodeNonce !== MODULE_RENDER_NONCE) {
          return null;
        }
        const codeText =
          typeof props['data-ello-html-code'] === 'string'
            ? props['data-ello-html-code']
            : '';
        if (!codeText) return null;
        return (
          <HtmlCodeBlockPreview codeText={codeText}>
            <pre className="overflow-x-auto bg-card p-3 font-mono text-xs leading-relaxed text-foreground">
              <code className="bg-transparent p-0 font-mono text-xs text-foreground">
                {codeText}
              </code>
            </pre>
          </HtmlCodeBlockPreview>
        );
      },
      'ello-visual-card': (props: Record<string, unknown>) => {
        const nodeNonce =
          typeof props['data-ello-visual-nonce'] === 'string'
            ? props['data-ello-visual-nonce']
            : '';
        // 严格校验进程级 16-byte MODULE_RENDER_NONCE，防手写 HTML 伪造视觉卡
        if (!nodeNonce || nodeNonce !== MODULE_RENDER_NONCE) {
          return null;
        }
        const file =
          typeof props['data-ello-visual-file'] === 'string'
            ? props['data-ello-visual-file']
            : '';
        const title =
          typeof props['data-ello-visual-title'] === 'string'
            ? props['data-ello-visual-title']
            : undefined;
        if (!file) return null;
        return (
          <ElloVisualCard
            file={file}
            title={title}
            sessionId={sessionId}
            onOpenInRightSplit={handleOpenVisualInRightSplit}
          />
        );
      },
    }),
    [handleOpenVisualInRightSplit, sessionId],
  );

  const { bots } = useBots();
  const botNamesKey = bots.map((b) => b.name).join('\0');
  const rehypePlugins = useMemo(() => {
    const names = botNamesKey ? botNamesKey.split('\0') : [];
    return [
      ...BASE_REHYPE_PLUGINS,
      // 置于 rehype-sanitize 之后、createRehypeTranscriptRefs 之前：
      // 既避免自定义标签被清洗剥离，又防止 title 内的 @bot / 文件路径被提前拆分成 ref 节点。
      ELLO_VISUAL_PLUGIN,
      createRehypeTranscriptRefs(names),
      HTML_PREVIEW_PLUGIN,
    ];
  }, [botNamesKey]);

  return (
    <MarkdownBoundary text={displayText}>
      <Streamdown
        className={
          streaming ? 'ello-markdown ello-markdown-streaming' : 'ello-markdown'
        }
        mode="streaming"
        isAnimating={streaming}
        animated={streaming && !reducedMotion()}
        plugins={PLUGINS}
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={rehypePlugins}
        components={components}
        shikiTheme={SHIKI_THEMES}
        controls={streaming || draft ? NO_CONTROLS : CONTROLS}
        linkSafety={LINK_SAFETY}
        translations={locale === 'en' ? TRANSLATIONS_EN : TRANSLATIONS_ZH}
        codeBlockMaxHeight={400}
        tableMaxHeight={300}
        urlTransform={sanitizeMarkdownUrl}
      >
        {displayText}
      </Streamdown>
    </MarkdownBoundary>
  );
});

function reducedMotion(): boolean {
  return (
    typeof matchMedia === 'function' &&
    matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

/** 渲染出错时降级为原文，不影响其他消息；文本变化时自动复位重试渲染。 */
export class MarkdownBoundary extends Component<
  { text: string; children: ReactNode },
  { failed: boolean; prevText: string }
> {
  state = { failed: false, prevText: this.props.text };

  static getDerivedStateFromProps(
    props: { text: string },
    state: { failed: boolean; prevText: string },
  ) {
    if (props.text !== state.prevText) {
      return { failed: false, prevText: props.text };
    }
    return null;
  }

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (this.state.failed)
      return (
        <pre className="font-mono text-xs whitespace-pre-wrap">
          {this.props.text}
        </pre>
      );
    return this.props.children;
  }
}
