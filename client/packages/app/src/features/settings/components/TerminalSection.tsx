import { Minus, Plus } from 'lucide-react';
import { useState } from 'react';

import {
  matchesSettingsQuery,
  useSettingsSearch,
} from '../model/settings-search';

import {
  SettingsGroup,
  SettingsRow,
  SettingsSectionHeader,
} from './SettingsParts';

import { Button } from '@/components/ui/button';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { useI18n } from '@/hooks/use-i18n';
import { isMac } from '@/lib/platform';
import {
  resolveTerminalFontFamily,
  TERMINAL_FONT_SIZE,
  TERMINAL_LINE_HEIGHTS,
  TERMINAL_SCROLLBACK,
  type TerminalCursorStyle,
  type TerminalFontPreset,
  type TerminalMacOptionAsMeta,
  type TerminalPrefs,
  type TerminalRendererBackend,
  type TerminalRendererMode,
  type TerminalShellArgsMode,
  type TerminalShellMode,
  usePrefsActions,
  useTerminalPrefs,
  validateCustomShellPath,
} from '@/store/prefs';
import { cn } from '@/utils/cn';

function SegmentedControl<T extends string | number>({
  ariaLabel,
  value,
  options,
  onChange,
  testIdPrefix,
}: {
  ariaLabel: string;
  value: T;
  options: readonly { value: T; label: string }[];
  onChange: (next: T) => void;
  testIdPrefix?: string;
}) {
  return (
    <div
      role="group"
      aria-label={ariaLabel}
      className="inline-flex h-7 items-center rounded-[7px] border border-border bg-muted/60 p-0.5"
    >
      {options.map((opt) => {
        const active = opt.value === value;
        return (
          <button
            key={String(opt.value)}
            type="button"
            aria-pressed={active}
            data-testid={
              testIdPrefix ? `${testIdPrefix}-${String(opt.value)}` : undefined
            }
            onClick={() => {
              onChange(opt.value);
            }}
            className={cn(
              'inline-flex h-6 items-center rounded-[5px] px-2 text-[12px] whitespace-nowrap transition-colors outline-none focus-visible:ring-1 focus-visible:ring-ring',
              active
                ? 'bg-background font-medium text-foreground shadow-xs'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}

function TerminalMiniPreview({ prefs }: { prefs: TerminalPrefs }) {
  const fontFamily = resolveTerminalFontFamily(prefs);
  return (
    <div
      data-testid="terminal-live-preview"
      aria-label="Terminal live preview"
      className="px-4 py-3"
    >
      <div
        style={{
          fontFamily,
          fontSize: `${String(prefs.fontSize)}px`,
          lineHeight: prefs.lineHeight,
        }}
        className="overflow-hidden rounded-[8px] border border-border bg-term-bg px-3 py-2.5 text-term-fg"
      >
        <div className="truncate">
          <span className="text-[var(--term-cyan)]">~/code/ello</span>{' '}
          <span className="text-[var(--term-green)]">(dev)</span>{' '}
          <span className="text-muted-foreground">%</span>{' '}
          <span
            className={cn(prefs.drawBoldTextInBrightColors && 'font-semibold')}
          >
            git status -sb
          </span>
        </div>
        <div className="truncate">
          <span className="text-[var(--term-green)]">## dev...origin/dev</span>
        </div>
        <div className="flex items-center">
          <span className="text-[var(--term-cyan)]">~/code/ello</span>
          <span>&nbsp;</span>
          <span className="text-[var(--term-green)]">(dev)</span>
          <span>&nbsp;%&nbsp;</span>
          <span>pnpm test</span>
          <span
            data-testid="terminal-preview-cursor"
            data-cursor-style={prefs.cursorStyle}
            data-cursor-blink={prefs.cursorBlink ? 'true' : 'false'}
            aria-hidden="true"
            className={cn(
              'ml-0.5 inline-block bg-term-fg align-middle',
              prefs.cursorStyle === 'bar' && 'h-[1.1em] w-[2px]',
              prefs.cursorStyle === 'block' && 'h-[1.1em] w-[0.55em]',
              prefs.cursorStyle === 'underline' &&
                'h-[2px] w-[0.55em] translate-y-[0.45em]',
              prefs.cursorBlink && 'animate-pulse motion-reduce:animate-none',
            )}
          />
        </div>
      </div>
    </div>
  );
}

export interface TerminalSectionProps {
  /** 仅供测试/Storybook 覆盖平台判断以验证 macOS Option 行的条件显示。 */
  isMacOverride?: boolean;
  /** 仅供测试/Storybook 覆盖 Windows 平台判断以验证默认 Shell 文案与占位符。 */
  isWindowsOverride?: boolean;
}

/** 检测当前客户端是否运行在 Windows 平台（收紧匹配，避免命中 macOS `Darwin`）。 */
function isWindowsPlatform(): boolean {
  if (typeof navigator === 'undefined') return false;
  const nav = navigator as Navigator & {
    userAgentData?: { platform?: string };
  };
  const platform = nav.userAgentData?.platform ?? nav.userAgent;
  return /windows|win32|win64|wow64/i.test(platform);
}

/**
 * Batch 7A · Settings → Terminal（`/settings/terminal`）：
 * 4 组配置（Shell 与启动 / 字体与光标 / 交互与剪贴板 / 渲染与缓冲），
 * 100% 复用 Batch 9 `SettingsGroup` / `SettingsRow` 原语并毫秒级同步至活跃 xterm 画布。
 */
export function TerminalSection({
  isMacOverride,
  isWindowsOverride,
}: TerminalSectionProps = {}) {
  const { pick } = useI18n();
  const mac = isMacOverride ?? isMac();
  const win = isWindowsOverride ?? (mac ? false : isWindowsPlatform());
  const prefs = useTerminalPrefs();
  const setTerminalPrefs = usePrefsActions().setTerminalPrefs;
  const { query, sectionMatched } = useSettingsSearch();

  const isPresetScrollback = (
    TERMINAL_SCROLLBACK.presets as readonly number[]
  ).includes(prefs.scrollback);
  const [customScrollbackMode, setCustomScrollbackMode] = useState(
    () => !isPresetScrollback,
  );
  const [scrollbackDraft, setScrollbackDraft] = useState(() =>
    String(prefs.scrollback),
  );

  const shellPathError =
    prefs.shellMode === 'custom'
      ? validateCustomShellPath(prefs.customShellPath)
      : null;

  const showPreview =
    query.trim().length === 0 ||
    sectionMatched ||
    matchesSettingsQuery(
      query,
      'preview 预览 font 字体 size 字号 line height 行高 cursor 光标 blink 闪烁',
    );

  const shellModeOptions: readonly {
    value: TerminalShellMode;
    label: string;
  }[] = [
    {
      value: 'system',
      label: pick({ zh: '系统默认', en: 'System default' }),
    },
    { value: 'custom', label: pick({ zh: '自定义', en: 'Custom' }) },
  ];

  const shellArgsOptions: readonly {
    value: TerminalShellArgsMode;
    label: string;
  }[] = [
    {
      value: 'login',
      label: win
        ? pick({ zh: '默认', en: 'Default' })
        : pick({ zh: '-l 默认', en: '-l Default' }),
    },
    { value: 'custom', label: pick({ zh: '自定义参数', en: 'Custom args' }) },
  ];

  const customShellPlaceholder = win
    ? 'pwsh.exe'
    : mac
      ? '/opt/homebrew/bin/fish'
      : '/usr/bin/fish';
  const customShellArgsPlaceholder = win ? '-NoLogo' : '-l -i';

  const fontPresetOptions: readonly {
    value: TerminalFontPreset;
    label: string;
  }[] = [
    {
      value: 'sf-mono',
      label: pick({ zh: 'SF Mono（系统默认）', en: 'SF Mono (Default)' }),
    },
    { value: 'jetbrains-mono', label: 'JetBrains Mono' },
    { value: 'menlo', label: 'Menlo' },
    { value: 'fira-code', label: 'Fira Code' },
    { value: 'custom', label: pick({ zh: '自定义', en: 'Custom' }) },
  ];

  const cursorStyleOptions: readonly {
    value: TerminalCursorStyle;
    label: string;
  }[] = [
    { value: 'bar', label: pick({ zh: '竖线 Bar', en: 'Bar' }) },
    { value: 'block', label: pick({ zh: '方块 Block', en: 'Block' }) },
    {
      value: 'underline',
      label: pick({ zh: '下划线 Underline', en: 'Underline' }),
    },
  ];

  const rendererOptions: readonly {
    value: TerminalRendererMode;
    label: string;
  }[] = [
    { value: 'auto', label: pick({ zh: '自动 Auto', en: 'Auto' }) },
    { value: 'webgl', label: pick({ zh: '开启 On', en: 'On' }) },
    { value: 'dom', label: pick({ zh: '关闭 Off', en: 'Off' }) },
  ];

  const terminalRendererOptions: readonly {
    value: TerminalRendererBackend;
    label: string;
  }[] = [
    { value: 'xterm', label: 'xterm.js' },
    { value: 'ghostty', label: 'ghostty-web' },
  ];

  const scrollbackSegmentValue = customScrollbackMode
    ? 'custom'
    : String(prefs.scrollback);

  const scrollbackOptions: readonly { value: string; label: string }[] = [
    { value: '1000', label: '1k' },
    { value: '5000', label: '5k' },
    { value: '10000', label: '10k' },
    { value: 'custom', label: pick({ zh: '自定义', en: 'Custom' }) },
  ];

  return (
    <div
      data-testid="settings-terminal-section"
      className="flex flex-col gap-5 text-sm"
    >
      <SettingsSectionHeader
        title={pick({ zh: '终端', en: 'Terminal' })}
        description={pick({
          zh: '配置内置终端的默认 Shell、等宽字体、光标形态、剪贴板交互与缓冲行为，改动即时同步至所有活跃终端。',
          en: 'Configure default shell, monospace font, cursor style, clipboard behavior, and scrollback. Changes apply live to active terminals.',
        })}
      />

      {/* 1. Shell 与启动 */}
      <SettingsGroup
        title={pick({ zh: 'Shell 与启动', en: 'Shell & Startup' })}
      >
        <SettingsRow
          title={pick({ zh: '默认 Shell 模式', en: 'Default shell' })}
          description={pick({
            zh: '新建终端窗格时启动的交互式 Shell。',
            en: 'Interactive shell launched for new terminal panes.',
          })}
          searchText="shell zsh bash pwsh powershell custom path startup 启动 路径"
          control={
            <SegmentedControl
              ariaLabel={pick({ zh: '默认 Shell 模式', en: 'Default shell' })}
              value={prefs.shellMode}
              options={shellModeOptions}
              testIdPrefix="terminal-shell-mode"
              onChange={(shellMode) => {
                setTerminalPrefs({ shellMode });
              }}
            />
          }
        >
          {prefs.shellMode === 'custom' && (
            <div className="mt-2 flex w-full flex-col gap-2.5 border-t border-border/60 pt-2.5">
              <div className="flex flex-col gap-1">
                <label
                  htmlFor="terminal-custom-shell-path"
                  className="text-[11px] font-medium text-muted-foreground"
                >
                  {pick({
                    zh: 'Shell 可执行路径',
                    en: 'Shell executable path',
                  })}
                </label>
                <input
                  id="terminal-custom-shell-path"
                  data-testid="terminal-custom-shell-input"
                  type="text"
                  value={prefs.customShellPath}
                  aria-invalid={shellPathError !== null}
                  aria-describedby={
                    shellPathError ? 'terminal-custom-shell-error' : undefined
                  }
                  placeholder={customShellPlaceholder}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(event) => {
                    setTerminalPrefs({ customShellPath: event.target.value });
                  }}
                  className={cn(
                    'h-7 w-full rounded-[6px] border bg-background px-2 font-mono text-[12px] text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring',
                    shellPathError
                      ? 'border-destructive focus-visible:ring-destructive'
                      : 'border-border',
                  )}
                />
                {shellPathError && (
                  <p
                    id="terminal-custom-shell-error"
                    role="alert"
                    data-testid="terminal-custom-shell-error"
                    className="text-[11px] text-destructive"
                  >
                    {shellPathError === 'empty'
                      ? pick({
                          zh: '请输入有效的 Shell 路径，不能为空。',
                          en: 'Please enter a valid shell path.',
                        })
                      : pick({
                          zh: 'Shell 路径不能包含空白字符，请将参数填在下方启动参数中。',
                          en: 'Shell path cannot contain whitespace; pass arguments below.',
                        })}
                  </p>
                )}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[12px] text-muted-foreground">
                  {pick({ zh: '启动参数', en: 'Launch arguments' })}
                </span>
                <SegmentedControl
                  ariaLabel={pick({ zh: '启动参数', en: 'Launch arguments' })}
                  value={prefs.shellArgsMode}
                  options={shellArgsOptions}
                  testIdPrefix="terminal-shell-args"
                  onChange={(shellArgsMode) => {
                    setTerminalPrefs({ shellArgsMode });
                  }}
                />
              </div>

              {prefs.shellArgsMode === 'custom' && (
                <input
                  type="text"
                  data-testid="terminal-custom-shell-args"
                  aria-label={pick({
                    zh: '自定义启动参数',
                    en: 'Custom launch arguments',
                  })}
                  value={prefs.customShellArgs}
                  placeholder={customShellArgsPlaceholder}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(event) => {
                    setTerminalPrefs({ customShellArgs: event.target.value });
                  }}
                  className="h-7 w-full rounded-[6px] border border-border bg-background px-2 font-mono text-[12px] text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring"
                />
              )}
            </div>
          )}
        </SettingsRow>
      </SettingsGroup>

      {/* 2. 字体与光标 */}
      <SettingsGroup title={pick({ zh: '字体与光标', en: 'Font & Cursor' })}>
        {showPreview && <TerminalMiniPreview prefs={prefs} />}

        <SettingsRow
          title={pick({ zh: '等宽字体', en: 'Font family' })}
          description={pick({
            zh: '用于终端画布渲染的等宽字体栈。',
            en: 'Monospace font stack used for terminal rendering.',
          })}
          searchText="font family monospace sf mono jetbrains menlo fira code 字体 等宽"
          control={
            <Select
              value={prefs.fontFamily}
              onValueChange={(value) => {
                setTerminalPrefs({ fontFamily: value as TerminalFontPreset });
              }}
            >
              <SelectTrigger
                size="sm"
                data-testid="terminal-font-select"
                aria-label={pick({ zh: '等宽字体', en: 'Font family' })}
                className="w-[184px]"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {fontPresetOptions.map((opt) => (
                  <SelectItem key={opt.value} value={opt.value}>
                    {opt.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          }
        >
          {prefs.fontFamily === 'custom' && (
            <div className="mt-2 w-full border-t border-border/60 pt-2">
              <input
                type="text"
                data-testid="terminal-custom-font-input"
                aria-label={pick({
                  zh: '自定义字体名称',
                  en: 'Custom font family',
                })}
                value={prefs.customFontFamily}
                placeholder="Maple Mono, Berkeley Mono"
                autoComplete="off"
                spellCheck={false}
                onChange={(event) => {
                  setTerminalPrefs({ customFontFamily: event.target.value });
                }}
                className="h-7 w-full rounded-[6px] border border-border bg-background px-2 font-mono text-[12px] text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring"
              />
            </div>
          )}
        </SettingsRow>

        <SettingsRow
          title={pick({ zh: '字号与行高', en: 'Font size & line height' })}
          description={pick({
            zh: '改动即时触发活跃终端重新计算行列并自适应画布。',
            en: 'Changes immediately refit active terminals to the viewport.',
          })}
          searchText="font size line height px 字号 行高"
          control={
            <div className="flex flex-wrap items-center gap-2">
              <div className="inline-flex h-7 items-center rounded-[7px] border border-border bg-muted/60 p-0.5">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  data-testid="terminal-font-size-dec"
                  aria-label={pick({
                    zh: '减小终端字号',
                    en: 'Decrease font size',
                  })}
                  disabled={prefs.fontSize <= TERMINAL_FONT_SIZE.min}
                  onClick={() => {
                    setTerminalPrefs({ fontSize: prefs.fontSize - 1 });
                  }}
                  className="size-6"
                >
                  <Minus aria-hidden className="size-3" />
                </Button>
                <span
                  data-testid="terminal-font-size-value"
                  className="min-w-[40px] px-1 text-center font-mono text-[12px] text-foreground tabular-nums"
                >
                  {prefs.fontSize}px
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  data-testid="terminal-font-size-inc"
                  aria-label={pick({
                    zh: '增大终端字号',
                    en: 'Increase font size',
                  })}
                  disabled={prefs.fontSize >= TERMINAL_FONT_SIZE.max}
                  onClick={() => {
                    setTerminalPrefs({ fontSize: prefs.fontSize + 1 });
                  }}
                  className="size-6"
                >
                  <Plus aria-hidden className="size-3" />
                </Button>
              </div>

              <SegmentedControl
                ariaLabel={pick({ zh: '终端行高', en: 'Line height' })}
                value={prefs.lineHeight}
                options={TERMINAL_LINE_HEIGHTS.map((lh) => ({
                  value: lh,
                  label: String(lh),
                }))}
                testIdPrefix="terminal-line-height"
                onChange={(lineHeight) => {
                  setTerminalPrefs({ lineHeight });
                }}
              />
            </div>
          }
        />

        <SettingsRow
          title={pick({ zh: '光标形态', en: 'Cursor style' })}
          description={pick({
            zh: '未聚焦分屏自动切换为空心轮廓防视觉干扰。',
            en: 'Unfocused split panes automatically render as an outline cursor.',
          })}
          searchText="cursor style bar block underline 光标 形态 竖线 方块 下划线"
          control={
            <SegmentedControl
              ariaLabel={pick({ zh: '光标形态', en: 'Cursor style' })}
              value={prefs.cursorStyle}
              options={cursorStyleOptions}
              testIdPrefix="terminal-cursor-style"
              onChange={(cursorStyle) => {
                setTerminalPrefs({ cursorStyle });
              }}
            />
          }
        />

        <SettingsRow
          title={pick({ zh: '光标闪烁', en: 'Cursor blink' })}
          description={pick({
            zh: '系统开启「减弱动态效果」时自动保持静态光标。',
            en: 'Automatically stays static when prefers-reduced-motion is enabled.',
          })}
          searchText="cursor blink animation reduced motion 光标 闪烁"
          control={
            <Switch
              data-testid="terminal-cursor-blink"
              aria-label={pick({ zh: '光标闪烁', en: 'Cursor blink' })}
              checked={prefs.cursorBlink}
              onCheckedChange={(cursorBlink) => {
                setTerminalPrefs({ cursorBlink });
              }}
            />
          }
        />
      </SettingsGroup>

      {/* 3. 交互与剪贴板 */}
      <SettingsGroup
        title={pick({ zh: '交互与剪贴板', en: 'Interaction & Clipboard' })}
      >
        <SettingsRow
          title={pick({ zh: '输入时自动滚动到底部', en: 'Scroll on input' })}
          description={pick({
            zh: '查看历史输出时，键入字符立即跳回当前提示符。',
            en: 'Jump back to the active prompt when typing while scrolled up.',
          })}
          searchText="scroll on input bottom 滚动 输入"
          control={
            <Switch
              data-testid="terminal-scroll-on-input"
              aria-label={pick({
                zh: '输入时自动滚动到底部',
                en: 'Scroll on input',
              })}
              checked={prefs.scrollOnUserInput}
              onCheckedChange={(scrollOnUserInput) => {
                setTerminalPrefs({ scrollOnUserInput });
              }}
            />
          }
        />

        <SettingsRow
          title={pick({ zh: '选中即自动复制', en: 'Copy on select' })}
          description={pick({
            zh: '在终端拖选文本结束后自动写入系统剪贴板。',
            en: 'Automatically copy selected terminal text to the clipboard.',
          })}
          searchText="copy on select clipboard 选中 复制 剪贴板"
          control={
            <Switch
              data-testid="terminal-copy-on-select"
              aria-label={pick({ zh: '选中即自动复制', en: 'Copy on select' })}
              checked={prefs.copyOnSelect}
              onCheckedChange={(copyOnSelect) => {
                setTerminalPrefs({ copyOnSelect });
              }}
            />
          }
        />

        <SettingsRow
          title={pick({ zh: '右键直接粘贴', en: 'Right-click to paste' })}
          description={
            mac
              ? pick({
                  zh: '开启后右键直接粘贴剪贴板内容；按住 Control+点击 可打开右键菜单。',
                  en: 'Paste on right-click; hold Control+Click to open the context menu.',
                })
              : pick({
                  zh: '开启后右键直接粘贴剪贴板内容；按住 Shift+右键 可打开右键菜单。',
                  en: 'Paste on right-click; hold Shift+Right-click to open the context menu.',
                })
          }
          searchText="right click paste clipboard context menu 右键 粘贴"
          control={
            <Switch
              data-testid="terminal-right-click-paste"
              aria-label={pick({
                zh: '右键直接粘贴',
                en: 'Right-click to paste',
              })}
              checked={prefs.rightClickPaste}
              onCheckedChange={(rightClickPaste) => {
                setTerminalPrefs({ rightClickPaste });
              }}
            />
          }
        />

        {mac && (
          <SettingsRow
            data-testid="terminal-mac-option-row"
            title={pick({
              zh: 'macOS Option 键作为 Meta',
              en: 'macOS Option key as Meta',
            })}
            description={pick({
              zh: '启用后支持 ⌥B / ⌥F / ⌥D 等行内跳词快捷键。',
              en: 'Enables readline word navigation shortcuts like ⌥B, ⌥F, and ⌥D.',
            })}
            searchText="macos option meta alt key 键"
            control={
              <Select
                value={prefs.macOptionAsMeta}
                onValueChange={(value) => {
                  setTerminalPrefs({
                    macOptionAsMeta: value as TerminalMacOptionAsMeta,
                  });
                }}
              >
                <SelectTrigger
                  size="sm"
                  data-testid="terminal-mac-option-select"
                  aria-label={pick({
                    zh: 'macOS Option 键作为 Meta',
                    en: 'macOS Option key as Meta',
                  })}
                  className="w-[140px]"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="off">
                    {pick({ zh: '关闭 Off', en: 'Off' })}
                  </SelectItem>
                  <SelectItem value="left">
                    {pick({ zh: '左 Option', en: 'Left Option' })}
                  </SelectItem>
                  <SelectItem value="both">
                    {pick({ zh: '双 Option', en: 'Both Options' })}
                  </SelectItem>
                </SelectContent>
              </Select>
            }
          />
        )}
      </SettingsGroup>

      {/* 4. 渲染与缓冲 */}
      <SettingsGroup
        title={pick({ zh: '渲染与缓冲', en: 'Rendering & Buffer' })}
      >
        <SettingsRow
          data-testid="terminal-renderer-engine-row"
          title={pick({
            zh: '终端渲染引擎',
            en: 'Terminal renderer',
          })}
          searchText="terminal renderer engine xterm ghostty wasm 终端 渲染 引擎 实验"
          control={
            <SegmentedControl
              ariaLabel={pick({
                zh: '终端渲染引擎',
                en: 'Terminal renderer',
              })}
              value={prefs.terminalRenderer}
              options={terminalRendererOptions}
              testIdPrefix="terminal-renderer-engine"
              onChange={(terminalRenderer) => {
                setTerminalPrefs({ terminalRenderer });
              }}
            />
          }
        />

        <SettingsRow
          title={pick({
            zh: 'GPU 加速渲染 (WebGL)',
            en: 'GPU acceleration (WebGL)',
          })}
          description={pick({
            zh: '自动模式下优先使用 WebGL，遇上下文异常时静默回退 DOM 渲染。',
            en: 'Auto prefers WebGL and silently falls back to DOM rendering on errors.',
          })}
          searchText="gpu webgl dom renderer 渲染 加速"
          control={
            <SegmentedControl
              ariaLabel={pick({
                zh: 'GPU 加速渲染 (WebGL)',
                en: 'GPU acceleration (WebGL)',
              })}
              value={prefs.renderer}
              options={rendererOptions}
              testIdPrefix="terminal-renderer"
              onChange={(renderer) => {
                setTerminalPrefs({ renderer });
              }}
            />
          }
        />

        <SettingsRow
          title={pick({
            zh: '粗体使用高亮 ANSI 色彩',
            en: 'Draw bold text in bright colors',
          })}
          description={pick({
            zh: '为加粗的 ANSI 文本自动提亮对应前景色。',
            en: 'Render bold ANSI text using the bright color palette.',
          })}
          searchText="bold bright ansi color 粗体 高亮 色彩"
          control={
            <Switch
              data-testid="terminal-bold-bright"
              aria-label={pick({
                zh: '粗体使用高亮 ANSI 色彩',
                en: 'Draw bold text in bright colors',
              })}
              checked={prefs.drawBoldTextInBrightColors}
              onCheckedChange={(drawBoldTextInBrightColors) => {
                setTerminalPrefs({ drawBoldTextInBrightColors });
              }}
            />
          }
        />

        <SettingsRow
          title={pick({
            zh: '历史回滚行数 (Scrollback)',
            en: 'Scrollback buffer lines',
          })}
          description={pick({
            zh: '每个终端窗格保留的最大历史行数（500–50,000）。',
            en: 'Maximum scrollback lines retained per terminal pane (500–50,000).',
          })}
          searchText="scrollback buffer lines history 历史 回滚 行数 缓冲"
          control={
            <SegmentedControl
              ariaLabel={pick({
                zh: '历史回滚行数 (Scrollback)',
                en: 'Scrollback buffer lines',
              })}
              value={scrollbackSegmentValue}
              options={scrollbackOptions}
              testIdPrefix="terminal-scrollback"
              onChange={(next) => {
                if (next === 'custom') {
                  setCustomScrollbackMode(true);
                  setScrollbackDraft(String(prefs.scrollback));
                  return;
                }
                setCustomScrollbackMode(false);
                const parsed = Number.parseInt(next, 10);
                setScrollbackDraft(String(parsed));
                setTerminalPrefs({ scrollback: parsed });
              }}
            />
          }
        >
          {customScrollbackMode && (
            <div className="mt-2 flex w-full items-center justify-between gap-2 border-t border-border/60 pt-2">
              <label
                htmlFor="terminal-scrollback-custom"
                className="text-[12px] text-muted-foreground"
              >
                {pick({
                  zh: '自定义行数（500–50000）',
                  en: 'Custom lines (500–50000)',
                })}
              </label>
              <input
                id="terminal-scrollback-custom"
                data-testid="terminal-scrollback-input"
                type="number"
                min={TERMINAL_SCROLLBACK.min}
                max={TERMINAL_SCROLLBACK.max}
                step={500}
                value={scrollbackDraft}
                onChange={(event) => {
                  const raw = event.target.value;
                  setScrollbackDraft(raw);
                  const parsed = Number.parseInt(raw, 10);
                  if (Number.isFinite(parsed)) {
                    setTerminalPrefs({ scrollback: parsed });
                  }
                }}
                onBlur={() => {
                  setScrollbackDraft(String(prefs.scrollback));
                }}
                className="h-7 w-28 rounded-[6px] border border-border bg-background px-2 text-right font-mono text-[12px] text-foreground tabular-nums outline-none focus-visible:ring-1 focus-visible:ring-ring"
              />
            </div>
          )}
        </SettingsRow>
      </SettingsGroup>
    </div>
  );
}
