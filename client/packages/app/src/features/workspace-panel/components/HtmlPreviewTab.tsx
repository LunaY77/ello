import { Code2, Download, RotateCw, Shield } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useWorktreeFile } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import {
  authorizeDesktopHtmlPreview,
  isElectronDesktop,
  revokeDesktopHtmlPreview,
} from '@/lib/desktop';

export interface HtmlPreviewTabProps {
  title: string;
  filePath?: string;
  worktreeId?: string | null;
  /** 本地 Worktree 绝对根路径（Electron 桌面端用于签发受控 `ello-preview://` 只读令牌）。 */
  worktreePath?: string | null;
  /** 直接提供的 HTML 文本（如从 `::ello-visual` 卡片放大到右分屏或 Storybook）。 */
  htmlOverride?: string;
  /** Electron 隔离协议 `ello-preview://` 授权 URL（可选，优先用于本地授权产物）。 */
  previewProtocolUrl?: string;
  onOpenSource?: (filePath: string) => void;
}

const HTML_PREVIEW_SRCDOC_CSP =
  "connect-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'; frame-src 'none'";

/** 为 Web `srcDoc` 降级分支注入网络与表单隔离 CSP，防止预览页外发请求或提交表单。 */
function injectHtmlPreviewCsp(html: string): string {
  const metaTag = `<meta http-equiv="Content-Security-Policy" content="${HTML_PREVIEW_SRCDOC_CSP}">`;
  if (/<head[\s>]/i.test(html)) {
    return html.replace(/<head([^>]*)>/i, `<head$1>${metaTag}`);
  }
  if (/<html[\s>]/i.test(html)) {
    return html.replace(/<html([^>]*)>/i, `<html$1><head>${metaTag}</head>`);
  }
  return `<!doctype html><html><head>${metaTag}</head><body>${html}</body></html>`;
}

/**
 * 右分屏 HTML 隔离沙箱预览标签页：
 * - Web 端与内联预览固定使用 `<iframe sandbox="allow-scripts" referrerPolicy="no-referrer">`（**严禁 `allow-same-origin`**）；
 * - Electron 端兼容 `ello-preview://` 隔离协议（partition `ello-doc-preview`），绝不放宽主浏览器 `file:` 限制；
 * - 属于纯渲染进程 DOM，绝不误触 `nativeBrowserOccludedCount`。
 */
export function HtmlPreviewTab({
  title,
  filePath,
  worktreeId,
  worktreePath,
  htmlOverride,
  previewProtocolUrl,
  onOpenSource,
}: HtmlPreviewTabProps) {
  const { pick } = useI18n();
  const [reloadNonce, setReloadNonce] = useState(0);

  const canUseDesktopPreview =
    htmlOverride === undefined &&
    !previewProtocolUrl &&
    isElectronDesktop() &&
    Boolean(worktreePath && filePath && /\.html?$/i.test(filePath));

  const [authorizedPreview, setAuthorizedPreview] = useState<{
    token: string;
    previewUrl: string;
  } | null>(null);
  const [authorizingDesktop, setAuthorizingDesktop] = useState(
    () => canUseDesktopPreview,
  );

  // Electron 桌面端自动向主进程申请当前工作区本地 .html/.htm 的只读 ello-preview:// 令牌，卸载或切文件时立即撤销
  useEffect(() => {
    if (!canUseDesktopPreview || !filePath || !worktreePath) {
      setAuthorizedPreview(null);
      setAuthorizingDesktop(false);
      return;
    }

    let cancelled = false;
    let activeToken: string | null = null;
    setAuthorizedPreview(null);
    setAuthorizingDesktop(true);

    void authorizeDesktopHtmlPreview({
      filePath,
      allowedRoot: worktreePath,
    })
      .then((result) => {
        if (cancelled) {
          if (result?.token) {
            void revokeDesktopHtmlPreview(result.token);
          }
          return;
        }
        if (result) {
          activeToken = result.token;
          setAuthorizedPreview({
            token: result.token,
            previewUrl: result.previewUrl,
          });
        } else {
          setAuthorizedPreview(null);
        }
      })
      .catch(() => {
        // 远端工作区或本地路径不可达时自动降级走 Web srcDoc CSP 沙箱通道
        if (!cancelled) {
          setAuthorizedPreview(null);
        }
      })
      .finally(() => {
        if (!cancelled) {
          setAuthorizingDesktop(false);
        }
      });

    return () => {
      cancelled = true;
      if (activeToken) {
        const tokenToRevoke = activeToken;
        activeToken = null;
        void revokeDesktopHtmlPreview(tokenToRevoke);
      }
    };
  }, [canUseDesktopPreview, filePath, reloadNonce, worktreePath]);

  const effectivePreviewProtocolUrl =
    previewProtocolUrl ?? authorizedPreview?.previewUrl;

  const shouldFetchFile =
    htmlOverride === undefined &&
    !effectivePreviewProtocolUrl &&
    !authorizingDesktop &&
    Boolean(filePath && worktreeId);
  const fileQuery = useWorktreeFile(
    shouldFetchFile ? (worktreeId ?? null) : null,
    filePath ?? '',
  );

  const resolvedHtml = htmlOverride ?? fileQuery.data?.content ?? '';
  const sandboxedSrcDoc = useMemo(
    () => (resolvedHtml ? injectHtmlPreviewCsp(resolvedHtml) : ''),
    [resolvedHtml],
  );
  const displayName = useMemo(
    () => (filePath ? filePath.split('/').pop() || title : title),
    [filePath, title],
  );

  const handleExportHtml = useCallback(() => {
    if (!resolvedHtml) return;
    const blob = new Blob([resolvedHtml], { type: 'text/html;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = displayName.endsWith('.html')
      ? displayName
      : `${displayName}.html`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
  }, [displayName, resolvedHtml]);

  return (
    <section
      data-testid="html-preview-tab"
      aria-label={displayName}
      className="flex h-full min-h-0 flex-col bg-background"
    >
      <header className="flex h-8 shrink-0 items-center justify-between gap-2 border-b border-border bg-card px-2.5">
        <div className="flex min-w-0 items-center gap-1.5">
          <Shield
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span
            title={filePath ?? title}
            className="truncate font-mono text-xs font-medium text-foreground"
          >
            {displayName}
          </span>
          <span
            data-preview-transport={
              effectivePreviewProtocolUrl ? 'ello-preview' : 'srcdoc'
            }
            className="shrink-0 rounded border border-border bg-secondary px-1.5 py-px text-2xs text-muted-foreground"
          >
            {pick({ zh: '沙箱预览', en: 'Sandboxed' })}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={pick({ zh: '刷新预览', en: 'Reload preview' })}
            onClick={() => {
              setReloadNonce((n) => n + 1);
            }}
          >
            <RotateCw className="size-3.5" />
          </Button>
          {resolvedHtml && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={pick({ zh: '导出 HTML', en: 'Export HTML' })}
              onClick={handleExportHtml}
            >
              <Download className="size-3.5" />
            </Button>
          )}
          {filePath && onOpenSource && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              onClick={() => {
                onOpenSource(filePath);
              }}
            >
              <Code2 className="mr-1 size-3" />
              {pick({ zh: '源码', en: 'Source' })}
            </Button>
          )}
        </div>
      </header>

      <div className="relative min-h-0 flex-1 bg-background">
        {authorizingDesktop || (fileQuery.isLoading && shouldFetchFile) ? (
          <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
            {pick({ zh: '正在加载 HTML 预览…', en: 'Loading HTML preview…' })}
          </div>
        ) : effectivePreviewProtocolUrl ? (
          <iframe
            key={reloadNonce}
            title={displayName}
            src={effectivePreviewProtocolUrl}
            sandbox="allow-scripts"
            referrerPolicy="no-referrer"
            className="h-full w-full border-0 bg-background"
          />
        ) : sandboxedSrcDoc ? (
          <iframe
            key={reloadNonce}
            title={displayName}
            srcDoc={sandboxedSrcDoc}
            sandbox="allow-scripts"
            referrerPolicy="no-referrer"
            className="h-full w-full border-0 bg-background"
          />
        ) : (
          <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
            {pick({
              zh: '暂无可预览的 HTML 内容',
              en: 'No HTML content to preview',
            })}
          </div>
        )}
      </div>
    </section>
  );
}
