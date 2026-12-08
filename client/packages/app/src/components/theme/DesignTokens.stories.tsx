import type { Meta, StoryObj } from '@storybook/react-vite';

const meta = {
  title: 'Foundation/DesignTokens',
  parameters: { layout: 'padded' },
} satisfies Meta;

export default meta;
type Story = StoryObj<typeof meta>;

const SURFACES = [
  { name: '--background', cls: 'bg-background text-foreground' },
  { name: '--sidebar', cls: 'bg-sidebar text-sidebar-foreground' },
  { name: '--card', cls: 'bg-card text-card-foreground' },
  { name: '--popover', cls: 'bg-popover text-popover-foreground' },
  { name: '--secondary', cls: 'bg-secondary text-secondary-foreground' },
  { name: '--muted', cls: 'bg-muted text-muted-foreground' },
  { name: '--accent', cls: 'bg-accent text-accent-foreground' },
] as const;

const TEXT_TOKENS = [
  { name: '--foreground', cls: 'text-foreground' },
  { name: '--muted-foreground', cls: 'text-muted-foreground' },
  { name: '--link', cls: 'text-link' },
  { name: '--success', cls: 'text-success' },
  { name: '--warning', cls: 'text-warning' },
  { name: '--destructive', cls: 'text-destructive' },
] as const;

export const SemanticPalette: Story = {
  render: () => (
    <div className="flex max-w-3xl flex-col gap-6">
      <section className="flex flex-col gap-2">
        <h2 className="text-sm font-semibold text-foreground">
          中性表面层级（95% Monochrome）
        </h2>
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          {SURFACES.map((item) => (
            <div
              key={item.name}
              className={`flex flex-col gap-1 rounded-md border border-border p-3 ${item.cls}`}
            >
              <span className="font-mono text-xs font-medium">{item.name}</span>
              <span className="text-2xs">Aa Bb 123</span>
            </div>
          ))}
        </div>
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-sm font-semibold text-foreground">
          语义文字与按钮对比
        </h2>
        <div className="flex flex-wrap items-center gap-4 rounded-md border border-border bg-card p-3">
          {TEXT_TOKENS.map((item) => (
            <span key={item.name} className={`text-xs font-medium ${item.cls}`}>
              {item.name}
            </span>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <span className="inline-flex h-8 items-center rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground">
            Primary Action
          </span>
          <span className="inline-flex h-8 items-center rounded-md bg-destructive px-3 text-xs font-medium text-destructive-foreground">
            Destructive Action
          </span>
          <span className="inline-flex h-[18px] items-center gap-1 rounded-[5px] bg-[var(--warning-surface)] px-1.5 text-[11px] font-medium text-warning">
            <span className="size-1.5 rounded-full bg-warning-dot" />
            Needs you badge
          </span>
          <span className="inline-flex h-7 items-center gap-1.5 rounded-[5px] border border-border bg-background px-2 text-2xs text-foreground">
            <span className="size-1.5 animate-breathe rounded-full bg-running" />
            Running
          </span>
        </div>
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-sm font-semibold text-foreground">
          Dark Sidebar 嵌套红线校验（必须带 1px border-border）
        </h2>
        <div className="rounded-lg border border-border bg-sidebar p-3">
          <div className="rounded-md border border-border bg-card p-3 text-xs text-card-foreground">
            Sidebar 内卡片显式挂 1px border-border 清晰分隔
          </div>
        </div>
      </section>
    </div>
  ),
};

export const SecuritySurface: Story = {
  render: () => (
    <div className="security-surface max-w-lg rounded-[10px] border border-[var(--sec-border)] bg-[var(--sec-surface)] p-4 shadow-[var(--sec-shadow)]">
      <div className="flex items-start gap-2.5">
        <span
          aria-hidden="true"
          className="inline-flex h-5 w-4 shrink-0 items-center justify-center"
        >
          <span className="size-[7px] rounded-full bg-[var(--sec-dot-amber)]" />
        </span>
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          <h2 className="text-[13.5px] font-semibold text-[var(--sec-fg)]">
            宿主隔离安全面（.security-surface）
          </h2>
          <p className="text-xs text-[var(--sec-muted)]">
            命令执行与权限审批区固定使用不可穿透的 --sec-*
            中性语义变量，防止外部主题篡改。
          </p>
          <div className="rounded-[7px] border border-[var(--sec-border)] bg-[var(--sec-code-bg)] px-3 py-2 font-mono text-xs text-[var(--sec-fg)]">
            rm -rf ./dist &amp;&amp; pnpm build
          </div>
          <div className="mt-1 flex items-center gap-2">
            <button
              type="button"
              className="inline-flex h-[30px] items-center rounded-[7px] border border-[var(--sec-border)] bg-transparent px-3 text-xs font-medium text-[var(--sec-muted)] hover:bg-[var(--sec-hover)] hover:text-[var(--sec-fg)]"
            >
              拒绝执行
            </button>
            <button
              type="button"
              className="inline-flex h-[30px] items-center rounded-[7px] bg-[var(--sec-primary-bg)] px-3 text-xs font-medium text-[var(--sec-primary-fg)]"
            >
              允许本次
            </button>
          </div>
        </div>
      </div>
    </div>
  ),
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex max-w-md flex-col gap-3 rounded-lg border border-border bg-card p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="truncate text-sm font-semibold text-foreground">
          超长中英文混合会话标题_ElloDesktopMonochromeDesignSystemBatch1Verification_2026
        </span>
        <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
          99,999,999 ms
        </span>
      </div>
      <div className="grid grid-cols-2 gap-2 font-mono text-xs">
        <div className="rounded-sm bg-diff-add-bg px-2 py-1 text-diff-add-fg">
          + added_tokens_count = 44
        </div>
        <div className="rounded-sm bg-diff-del-bg px-2 py-1 text-diff-del-fg">
          - legacy_accent_blocks = 4
        </div>
      </div>
    </div>
  ),
};
