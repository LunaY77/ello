import { readdirSync, readFileSync } from 'node:fs';
import { relative, resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

/**
 * 静态设计 Token 防回退门禁（Node project）：
 * 拦截生产 TS/TSX 中新增的裸像素字号 `text-[Npx]` 与裸像素圆角 `rounded-[Npx]`
 * （含方向圆角 `rounded-t-[Npx]` 等；合法语义变量如 `rounded-[var(--radius-md)]` 与标准字号类
 * `text-2xs/xs/sm/base` 完全放行）。
 *
 * 存量文件以当前 `origin/dev` 基线建立精确文件级 ratchet 上限（只允许减少，严禁新增或涨数）；
 * 仍在并行合入中的 `**\/redesign/**` 与 `features/approvals/components/deck/**` 暂行排除，
 * 待全部 Storybook 重构组件合入 `dev` 后统一 0 违例收口。
 */

const SRC_ROOT = resolve(__dirname, '..');

/** 全仓源码扫描超时（ms）：避免并行 CI 负载下文件 I/O 抖动触碰 Vitest 默认 5000ms 超时。 */
const FULL_SCAN_TIMEOUT_MS = 30_000;

const RAW_FONT_OR_RADIUS_RE =
  /\b(?:text|rounded(?:-[trblse]{1,2})?)-\[\d+(?:\.\d+)?px\]/g;

/** 当前 `origin/dev` 存量裸像素字号/圆角精确上限清单（只减不增）。 */
const RAW_PIXEL_RATCHET_MAX: Readonly<Record<string, number>> = {
  'app/routes/BotSpaceWorkspace.tsx': 3,
  'components/bot-avatar/BotAvatar.tsx': 8,
  'components/bot-avatar/BotAvatarPicker.tsx': 2,
  'components/diff/PierreDiffViewer.tsx': 5,
  'components/layouts/AppRail.tsx': 11,
  'components/layouts/AppShell.tsx': 6,
  'components/layouts/PageHeader.tsx': 2,
  'components/layouts/SpaceTabBar.tsx': 27,
  'components/provider-quota/ProviderQuotaPopover.tsx': 34,
  'components/provider-quota/ProviderQuotaTrigger.tsx': 19,
  'components/status/UnreadIndicator.tsx': 3,
  'features/approvals/components/ActionPrimitives.tsx': 4,
  'features/approvals/components/AnswerButtons.tsx': 5,
  'features/approvals/components/ApprovalCallCard.tsx': 11,
  'features/approvals/components/NeedsYouInlinePrompt.tsx': 15,
  'features/approvals/components/SoulEditProposalCard.tsx': 15,
  'features/code-review/components/CodeBrowserPanel.tsx': 3,
  'features/code-review/components/CodeTreeDrawer.tsx': 13,
  'features/connection/components/AgyQuotaChip.tsx': 2,
  'features/connection/components/AgyQuotaPopover.tsx': 22,
  'features/connection/components/ConnectScreen.tsx': 29,
  'features/connection/components/ConnectionGate.tsx': 17,
  'features/connection/components/HostSwitcher.tsx': 8,
  'features/connection/components/ShellStatus.tsx': 9,
  'features/connectors/components/ConnectorCard.tsx': 1,
  'features/connectors/components/ConnectorsView.tsx': 1,
  'features/connectors/components/GitHubConnectorPanel.tsx': 24,
  'features/home/components/CommandPaletteDialog.tsx': 12,
  'features/home/components/HomeView.tsx': 14,
  'features/home/components/NewBotDialog.tsx': 12,
  'features/home/components/NewBotIdentityStage.tsx': 12,
  'features/home/components/NewBotPropertyGrid.tsx': 30,
  'features/home/components/NewBotTemplateMenu.tsx': 7,
  'features/mission-control/components/BotMultiSelectBar.tsx': 36,
  'features/mission-control/components/MissionControlHeader.tsx': 8,
  'features/mission-control/components/MissionControlPage.tsx': 13,
  'features/mission-control/components/ProgressRing.tsx': 1,
  'features/mission-control/components/WorkItemPrBadge.tsx': 2,
  'features/mission-control/components/WorkItemRow.tsx': 16,
  'features/session/components/composer/Attachments.tsx': 5,
  'features/session/components/composer/BrowserCommentsBar.tsx': 1,
  'features/session/components/composer/ComposerFooterBar.tsx': 16,
  'features/session/components/composer/ComposerQueueBar.tsx': 2,
  'features/session/components/composer/ComposerQuoteChip.tsx': 3,
  'features/session/components/composer/ComposerSuggestPopover.tsx': 19,
  'features/session/components/composer/ComposerTokenView.tsx': 2,
  'features/session/components/composer/ContextPopover.tsx': 1,
  'features/session/components/composer/ModelPickerPopover.tsx': 8,
  'features/session/components/composer/PermissionPopover.tsx': 2,
  'features/session/components/composer/SessionComposer.tsx': 2,
  'features/session/components/transcript/AssistantRefChip.tsx': 5,
  'features/session/components/transcript/Blocks.tsx': 2,
  'features/session/components/transcript/BotCreateOfferCard.tsx': 34,
  'features/session/components/transcript/ChangedFilesCard.tsx': 5,
  'features/session/components/transcript/DelegationCard.tsx': 15,
  'features/session/components/transcript/DelegationReceipt.tsx': 1,
  'features/session/components/transcript/DeliverablePillsBar.tsx': 1,
  'features/session/components/transcript/DraftView.tsx': 1,
  'features/session/components/transcript/HtmlCodeBlockPreview.tsx': 6,
  'features/session/components/transcript/ProcessTimelineThought.tsx': 2,
  'features/session/components/transcript/ProcessTimelineTools.tsx': 9,
  'features/session/components/transcript/RunErrorCard.tsx': 1,
  'features/session/components/transcript/SessionActivityRow.tsx': 11,
  'features/session/components/transcript/StepView.tsx': 1,
  'features/session/components/transcript/Transcript.tsx': 4,
  'features/session/components/transcript/TranscriptErrorBoundary.tsx': 1,
  'features/session/components/transcript/TurnRail.tsx': 2,
  'features/session/components/transcript/UserMessage.tsx': 6,
  'features/session/components/transcript/UserMessageMarkdown.tsx': 3,
  'features/session/components/transcript/UserMessageTokenChip.tsx': 1,
  'features/session/components/transcript/WorkItemAnswerNoticeRow.tsx': 4,
  'features/sessions/components/BotFolderRow.tsx': 20,
  'features/sessions/components/BotRow.tsx': 13,
  'features/sessions/components/CreateWorktreeDialog.tsx': 1,
  'features/sessions/components/SessionHandoverDialog.tsx': 9,
  'features/sessions/components/SessionRow.tsx': 10,
  'features/sessions/components/Sidebar.tsx': 16,
  'features/sessions/components/SidebarFolderOverlays.tsx': 7,
  'features/settings/components/AddDeviceModal.tsx': 27,
  'features/settings/components/AgentsSection.tsx': 17,
  'features/settings/components/AgySignInCard.tsx': 16,
  'features/settings/components/AppearanceSection.tsx': 10,
  'features/settings/components/ConnectionSection.tsx': 18,
  'features/settings/components/DevicesPanel.tsx': 26,
  'features/settings/components/EnginesSection.tsx': 7,
  'features/settings/components/GeneralSection.tsx': 3,
  'features/settings/components/ModelsSection.tsx': 9,
  'features/settings/components/NotificationsSection.tsx': 19,
  'features/settings/components/SearchSection.tsx': 5,
  'features/settings/components/SettingsPage.tsx': 9,
  'features/settings/components/SettingsParts.tsx': 12,
  'features/settings/components/ShortcutsDialog.tsx': 1,
  'features/settings/components/StatusSection.tsx': 10,
  'features/settings/components/TerminalSection.tsx': 11,
  'features/settings/components/TimePickerInput.tsx': 12,
  'features/settings/components/WorkspacesSection.tsx': 20,
  'features/usage/components/UsageActivityHeatmap.tsx': 2,
  'features/usage/components/UsageTelemetryView.tsx': 2,
  'features/workflows/components/WorkflowsView.tsx': 6,
  'features/workspace-panel/components/BotAgentPicker.tsx': 1,
  'features/workspace-panel/components/BotChatsPanel.tsx': 13,
  'features/workspace-panel/components/BotInfoDrills.tsx': 1,
  'features/workspace-panel/components/BotInfoDrillsMemory.tsx': 3,
  'features/workspace-panel/components/BotInfoPanel.tsx': 8,
  'features/workspace-panel/components/BotSettingsView.tsx': 11,
  'features/workspace-panel/components/BrowserHandoffBanner.tsx': 5,
  'features/workspace-panel/components/BrowserTab.tsx': 2,
  'features/workspace-panel/components/BrowserToolbar.tsx': 2,
  'features/workspace-panel/components/ItemDetailView.tsx': 92,
  'features/workspace-panel/components/ItemDetailViewAskCard.tsx': 36,
  'features/workspace-panel/components/ItemDetailViewAttachments.tsx': 11,
  'features/workspace-panel/components/ItemsPanel.tsx': 16,
  'features/workspace-panel/components/MarkdownRichPreview.tsx': 3,
  'features/workspace-panel/components/NewTabLauncher.tsx': 3,
  'features/workspace-panel/components/PromptContextTab.tsx': 31,
  'features/workspace-panel/components/PtyTerminalPane.tsx': 1,
  'features/workspace-panel/components/SoulCard.tsx': 5,
  'features/workspace-panel/components/TerminalSearchBar.tsx': 1,
  'features/workspace-panel/components/WorkspacePanel.tsx': 2,
};

function collectSourceFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const fullPath = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      collectSourceFiles(fullPath, out);
    } else if (
      entry.isFile() &&
      (entry.name.endsWith('.ts') || entry.name.endsWith('.tsx'))
    ) {
      out.push(fullPath);
    }
  }
  return out;
}

function isExcludedPath(relPath: string): boolean {
  if (/\.(?:test|stories)\.(?:ts|tsx)$/.test(relPath)) return true;
  if (relPath.startsWith('testing/') || relPath.startsWith('components/ui/')) {
    return true;
  }
  // 暂排除仍在并行合入中的 Storybook redesign 与审批 deck 目录
  if (relPath.includes('/redesign/') || relPath.startsWith('redesign/')) {
    return true;
  }
  if (relPath.startsWith('features/approvals/components/deck/')) {
    return true;
  }
  return false;
}

function stripComments(source: string): string {
  return source
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|\s)\/\/.*$/gm, '$1');
}

export function findRawPixelFontOrRadius(source: string): string[] {
  const code = stripComments(source);
  return code.match(RAW_FONT_OR_RADIUS_RE) ?? [];
}

describe('design token guard: no new raw text-[Npx] or rounded-[Npx]', () => {
  it('detects raw pixel font/radius utilities while allowing semantic CSS variables and token classes', () => {
    const sample = `
      // text-[99px] rounded-[99px] in comments are ignored
      const good = 'text-xs text-2xs text-[var(--warning)] rounded-md rounded-[var(--radius-md)]';
      const bad = 'text-[13px] text-[11.5px] rounded-[8px] rounded-t-[7px]';
    `;
    expect(findRawPixelFontOrRadius(sample)).toEqual([
      'text-[13px]',
      'text-[11.5px]',
      'rounded-[8px]',
      'rounded-t-[7px]',
    ]);
  });

  it(
    'prevents any file from exceeding its origin/dev ratchet ceiling (ratchet only decreases)',
    () => {
      const files = collectSourceFiles(SRC_ROOT)
        .map((fullPath) => ({
          fullPath,
          relPath: relative(SRC_ROOT, fullPath).replace(/\\/g, '/'),
        }))
        .filter(({ relPath }) => !isExcludedPath(relPath))
        .sort((a, b) => a.relPath.localeCompare(b.relPath));

      expect(files.length).toBeGreaterThan(0);

      const violations: string[] = [];
      for (const { fullPath, relPath } of files) {
        const source = readFileSync(fullPath, 'utf8');
        const matches = findRawPixelFontOrRadius(source);
        const maxAllowed = RAW_PIXEL_RATCHET_MAX[relPath] ?? 0;
        if (matches.length > maxAllowed) {
          const unique = [...new Set(matches)].join(', ');
          violations.push(
            `${relPath}: found ${matches.length} raw pixel font/radius literal(s), max allowed ${maxAllowed} (${unique})`,
          );
        }
      }

      expect(
        violations,
        violations.length > 0
          ? `Raw pixel font-size / border-radius violations (${violations.length} files):\n${violations.join('\n')}`
          : undefined,
      ).toEqual([]);
    },
    FULL_SCAN_TIMEOUT_MS,
  );
});
