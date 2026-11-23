import { cjk } from '@streamdown/cjk';
import { code } from '@streamdown/code';
import { Component, memo, type ReactNode } from 'react';
import {
  Streamdown,
  type LinkSafetyModalProps,
  type StreamdownTranslations,
} from 'streamdown';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { openLink } from '@/lib/links';

// 模块顶层：引用稳定，streamdown 的按块 memo 才有效。
const PLUGINS = { code, cjk };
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
const TRANSLATIONS: Partial<StreamdownTranslations> = {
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

/** 外链确认：显示完整 URL，确认后在系统浏览器（桌面版）或新标签页（Web 版）打开。 */
function LinkConfirm({ isOpen, onClose, url }: LinkSafetyModalProps) {
  return (
    <Dialog open={isOpen} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-w-md" showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>打开外部链接</DialogTitle>
          <DialogDescription className="font-mono text-xs break-all text-foreground">
            {url}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button
            onClick={() => {
              onClose();
              void openLink(url);
            }}
          >
            打开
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

/** 只显示 https: 与 data: 图片，其他协议的图片显示为链接文本；`javascript:` 等链接不可点击。 */
function urlTransform(url: string, key: string): string | null {
  const lower = url.trim().toLowerCase();
  if (key === 'src')
    return lower.startsWith('https:') || lower.startsWith('data:image/')
      ? url
      : null;
  if (
    lower.startsWith('javascript:') ||
    lower.startsWith('vbscript:') ||
    lower.startsWith('data:')
  )
    return null;
  return url;
}

interface Props {
  text: string;
  /** 正在输出：补全未闭合的 Markdown，新文字淡入，末尾带“正在输出”的点。 */
  streaming: boolean;
  /** 逐字流的草稿（包括已 `end`、等记录替换的）：不给复制按钮。 */
  draft?: boolean;
}

/** 助手回答：流式时 `mode="streaming"`，结束后同一组件转为 isAnimating={false}，不重新挂载。 */
export const Markdown = memo(function Markdown({
  text,
  streaming,
  draft = false,
}: Props) {
  return (
    <MarkdownBoundary text={text}>
      <Streamdown
        className="ello-markdown"
        mode="streaming"
        isAnimating={streaming}
        animated={streaming && !reducedMotion()}
        caret={streaming ? 'circle' : undefined}
        plugins={PLUGINS}
        shikiTheme={SHIKI_THEMES}
        controls={streaming || draft ? NO_CONTROLS : CONTROLS}
        linkSafety={LINK_SAFETY}
        translations={TRANSLATIONS}
        codeBlockMaxHeight={400}
        tableMaxHeight={300}
        urlTransform={urlTransform}
      >
        {text}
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

/** 渲染出错时降级为原文，不影响其他消息。 */
class MarkdownBoundary extends Component<
  { text: string; children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };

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
