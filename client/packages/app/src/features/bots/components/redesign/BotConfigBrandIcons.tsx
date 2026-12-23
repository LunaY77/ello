import { Box } from 'lucide-react';
import { useId } from 'react';

import type { BotConfigBrandIconKind } from './bot-config-types';

import {
  AntigravityBrandIcon,
  ClaudeBrandIcon,
  CodexBrandIcon,
} from '@/components/bot-avatar';
import { cn } from '@/utils/cn';

export interface BotConfigBrandIconProps {
  readonly kind: BotConfigBrandIconKind | (string & {});
  readonly size?: number;
  readonly monochrome?: boolean;
  readonly className?: string;
}

/**
 * 统一品牌矢量图标渲染器（严格零硬编码色值，100% 使用语义 CSS 变量与 `currentColor`）：
 * - 直接复用主仓 `ClaudeBrandIcon` / `CodexBrandIcon` / `AntigravityBrandIcon`；
 * - 补充可扩展执行引擎（OpenCode / Ello Native / Gemini CLI / Cursor CLI / Cline / Aider）、
 *   模型供应商（Kimi / Zhipu / DeepSeek / Qwen / MiniMax）以及受支持连接器（GitHub / 飞书）的干净矢量 SVG。
 */
export function BotConfigBrandIcon({
  kind,
  size = 15,
  monochrome = false,
  className,
}: BotConfigBrandIconProps) {
  const rawId = useId();
  const uid = rawId.replace(/[^a-zA-Z0-9_-]/g, '');

  switch (kind) {
    case 'claude':
      return (
        <ClaudeBrandIcon
          size={size}
          monochrome={monochrome}
          className={className}
        />
      );
    case 'codex':
      return <CodexBrandIcon size={size} className={className} />;
    case 'agy':
    case 'antigravity':
      return (
        <AntigravityBrandIcon
          size={size}
          monochrome={monochrome}
          className={className}
        />
      );
    case 'opencode':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="opencode"
          className={cn('shrink-0', className)}
        >
          <rect
            x="3"
            y="3"
            width="18"
            height="18"
            rx="4"
            stroke="currentColor"
            strokeWidth="2"
          />
          <path
            d="M8.5 9.5 11.5 12l-3 2.5"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <path
            d="M13 14.5h3"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
          />
        </svg>
      );
    case 'native':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="native"
          className={cn('shrink-0', className)}
        >
          <circle
            cx="9.5"
            cy="12"
            r="5.5"
            stroke="currentColor"
            strokeWidth="2"
          />
          <circle
            cx="14.5"
            cy="12"
            r="5.5"
            stroke="currentColor"
            strokeWidth="2"
            strokeOpacity="0.45"
          />
        </svg>
      );
    case 'gemini-cli':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="gemini-cli"
          className={cn('shrink-0', className)}
        >
          <defs>
            <linearGradient
              id={`${uid}-gemini`}
              x1="2"
              y1="2"
              x2="22"
              y2="22"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="var(--brand-ag-blue)" />
              <stop offset="55%" stopColor="var(--bot-iris)" />
              <stop offset="100%" stopColor="var(--brand-ag-red)" />
            </linearGradient>
          </defs>
          <path
            d="M12 2c.7 5.2 4.8 9.3 10 10-5.2.7-9.3 4.8-10 10-.7-5.2-4.8-9.3-10-10 5.2-.7 9.3-4.8 10-10Z"
            fill={monochrome ? 'currentColor' : `url(#${uid}-gemini)`}
          />
        </svg>
      );
    case 'cursor-cli':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="cursor-cli"
          className={cn('shrink-0', className)}
        >
          <path
            d="M12 2.5 20.5 7.4v9.2L12 21.5 3.5 16.6V7.4L12 2.5Z"
            stroke="currentColor"
            strokeWidth="1.8"
            strokeLinejoin="round"
          />
          <path
            d="M12 2.5V12m0 0 8.5-4.6M12 12 3.5 7.4M12 12v9.5"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeOpacity="0.5"
          />
        </svg>
      );
    case 'cline':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="cline"
          className={cn('shrink-0', className)}
        >
          <rect
            x="4"
            y="6"
            width="16"
            height="13"
            rx="4"
            stroke="currentColor"
            strokeWidth="1.9"
          />
          <circle cx="9.5" cy="12.5" r="1.4" fill="currentColor" />
          <circle cx="14.5" cy="12.5" r="1.4" fill="currentColor" />
          <path
            d="M12 3v3"
            stroke="currentColor"
            strokeWidth="1.9"
            strokeLinecap="round"
          />
        </svg>
      );
    case 'aider':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="aider"
          className={cn('shrink-0', className)}
        >
          <path
            d="M6 18 12 5l6 13"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <path
            d="M8.5 13.5h7"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
          />
        </svg>
      );
    case 'kimi':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="kimi"
          className={cn('shrink-0', className)}
        >
          <path
            d="M7 5v14M17 5l-7 7 7 7"
            stroke="currentColor"
            strokeWidth="2.2"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <circle
            cx="17.5"
            cy="5.5"
            r="1.6"
            fill={monochrome ? 'currentColor' : 'var(--running)'}
          />
        </svg>
      );
    case 'zhipu':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="zhipu"
          className={cn('shrink-0', className)}
        >
          <path
            d="M6 6h12L6 18h12"
            stroke="currentColor"
            strokeWidth="2.1"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case 'deepseek':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="deepseek"
          className={cn('shrink-0', className)}
        >
          <circle
            cx="12"
            cy="12"
            r="7.5"
            stroke={monochrome ? 'currentColor' : 'var(--running)'}
            strokeWidth="1.9"
          />
          <path
            d="M8.5 13.5c2-3 5-3 7 0"
            stroke={monochrome ? 'currentColor' : 'var(--running)'}
            strokeWidth="1.9"
            strokeLinecap="round"
          />
        </svg>
      );
    case 'qwen':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="qwen"
          className={cn('shrink-0', className)}
        >
          <path
            d="M12 3.5 19.5 8v8L12 20.5 4.5 16V8L12 3.5Z"
            stroke="currentColor"
            strokeWidth="1.9"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="12" r="2.6" fill="currentColor" />
        </svg>
      );
    case 'minimax':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="minimax"
          className={cn('shrink-0', className)}
        >
          <path
            d="M4.5 16.5V7.5l4.2 5.2 3.3-4.2 3.3 4.2 4.2-5.2v9"
            stroke="currentColor"
            strokeWidth="1.9"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case 'github':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="github"
          className={cn('shrink-0', className)}
        >
          <path
            fillRule="evenodd"
            clipRule="evenodd"
            d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0112 6.844c.85.004 1.705.115 2.504.337 1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.019 10.019 0 0022 12.017C22 6.484 17.522 2 12 2z"
          />
        </svg>
      );
    case 'feishu':
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
          data-brand-icon="feishu"
          className={cn('shrink-0', className)}
        >
          <path
            d="M5.5 4.5 14 9.2l-3.6 3.9L4.5 10V5.2a.7.7 0 0 1 1-.7Z"
            fill={monochrome ? 'currentColor' : 'var(--brand-ag-green)'}
          />
          <path
            d="M19.5 7.2 10.4 13.1l4.4 6.4 4.7-9.6a1.6 1.6 0 0 0 0-2.7Z"
            fill={monochrome ? 'currentColor' : 'var(--brand-ag-blue)'}
          />
          <path
            d="M4.5 10l5.9 3.1 4.4 6.4-7.6-2.4A3.8 3.8 0 0 1 4.5 13.5V10Z"
            fill={monochrome ? 'currentColor' : 'var(--link)'}
            fillOpacity={monochrome ? 0.65 : 0.8}
          />
        </svg>
      );
    default:
      return (
        <Box
          aria-hidden="true"
          data-brand-icon={kind || 'unknown'}
          style={{ width: size, height: size }}
          className={cn('shrink-0', className)}
        />
      );
  }
}
