import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { LiveBotConfigView } from './LiveBotConfigView';

import { RedesignLocaleContext } from '@/components/layouts/redesign';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const CJK_RE = /[\u4e00-\u9fff]/;

interface RecordedRequest {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/**
 * 包装 `FakeBackend.fetch`：记录全部 HTTP 请求轨迹，并额外承接真实 Go 控制面已落地的
 * `GET /v1/projects/:project_id/memory[/:topic]` 项目共享记忆端点供端到端校验。
 */
function createInstrumentedShell(
  backend: FakeBackend,
  projectMemories: Record<
    string,
    {
      readonly name: string;
      readonly description: string;
      readonly body: string;
      readonly updated_at: string;
    }[]
  > = {},
) {
  const requests: RecordedRequest[] = [];
  const shell = createTestShell(backend);
  const originalFetch = shell.shellOptions.fetch;

  shell.shellOptions.fetch = async (input, init) => {
    const rawUrl =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const url = new URL(rawUrl);
    const method = (init?.method ?? 'GET').toUpperCase();
    let parsedBody: unknown = undefined;
    if (typeof init?.body === 'string' && init.body.length > 0) {
      try {
        parsedBody = JSON.parse(init.body) as unknown;
      } catch {
        parsedBody = init.body;
      }
    }
    requests.push({
      method,
      path: `${url.pathname}${url.search}`,
      body: parsedBody,
    });

    // 响应真实 Go 后端接口：GET /v1/projects/:project_id/memory 与 /:topic
    const projMemList = url.pathname.match(/^\/v1\/projects\/([^/]+)\/memory$/);
    if (method === 'GET' && projMemList && projMemList[1]) {
      const pid = decodeURIComponent(projMemList[1]);
      const docs = projectMemories[pid] ?? [];
      return new Response(
        JSON.stringify({
          project_id: pid,
          items: docs.map((d) => ({
            name: d.name,
            uri: `project://${pid}/memory/${d.name}.md`,
            type: 'project',
            description: d.description,
            maintenance: 'manual',
            revision: 'rev-proj-1',
            updated_at: d.updated_at,
          })),
          problems: [],
          has_more: false,
          next_cursor: null,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }

    const projMemTopic = url.pathname.match(
      /^\/v1\/projects\/([^/]+)\/memory\/([^/]+)$/,
    );
    if (
      method === 'GET' &&
      projMemTopic &&
      projMemTopic[1] &&
      projMemTopic[2]
    ) {
      const pid = decodeURIComponent(projMemTopic[1]);
      const topic = decodeURIComponent(projMemTopic[2]);
      const doc = (projectMemories[pid] ?? []).find((d) => d.name === topic);
      if (doc) {
        return new Response(
          JSON.stringify({
            name: doc.name,
            uri: `project://${pid}/memory/${doc.name}.md`,
            type: 'project',
            description: doc.description,
            body: doc.body,
            maintenance: 'manual',
            revision: 'rev-proj-1',
            updated_at: doc.updated_at,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
    }

    if (!originalFetch) {
      throw new Error('Test shell fetch is unavailable');
    }
    return originalFetch(input, init);
  };

  return { shell, requests };
}

describe('LiveBotConfigView (real Go API contract wiring)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('handles GitHub mode="all" -> "allowlist" policy transition (even with NO kind="github" DB row) and Feishu bot-acl separately', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    // 关键陷阱复现：数据库中无 kind="github" 行，仅含 feishu（connected）与应被过滤的旧渠道，且 GitHub policy 默认 mode="all"
    backend.connectors = [
      {
        id: 'conn_feishu_live',
        kind: 'feishu',
        name: '飞书办公',
        mark: '飞',
        enabled: true,
        app_id: 'cli_live_001',
        endpoint: null,
        transport_mode: 'forward',
        connection_state: 'connected',
        has_secret: true,
        secret_source: 'keyring',
        has_encrypt_key: false,
        encrypt_key_source: 'none',
        config: {},
        default_bot_id: SEED_BOT_IDS.devLead,
        allowed_bot_ids: [SEED_BOT_IDS.devLead],
        whitelist_count: 1,
        last_error: null,
        revision: 1,
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      },
      {
        id: 'conn_legacy_slack',
        kind: 'slack',
        name: 'Slack Legacy',
        mark: 'S',
        enabled: true,
        app_id: null,
        endpoint: null,
        transport_mode: 'forward',
        connection_state: 'connected',
        has_secret: false,
        secret_source: 'none',
        has_encrypt_key: false,
        encrypt_key_source: 'none',
        config: {},
        default_bot_id: null,
        allowed_bot_ids: [SEED_BOT_IDS.devLead],
        whitelist_count: 0,
        last_error: null,
        revision: 1,
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      },
    ];
    backend.githubPolicy = { mode: 'all', allowed_bot_ids: [] };

    const onOpenGlobalConnectors = vi.fn();
    const { shell, requests } = createInstrumentedShell(backend);

    renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="connectors"
        onOpenGlobalConnectors={onOpenGlobalConnectors}
      />,
      { shell },
    );

    const connectorsList = await screen.findByTestId('connectors-list');
    await waitFor(() => {
      expect(
        within(connectorsList).getByTestId('connector-row-github'),
      ).toBeInTheDocument();
      expect(
        within(connectorsList).getByTestId('connector-row-feishu'),
      ).toBeInTheDocument();
    });

    // 严格仅 GitHub + 飞书，绝无 Slack / Telegram / QQ / Webhook / MCP
    expect(connectorsList.textContent).not.toMatch(
      /Slack|Telegram|QQ|Webhook|MCP/i,
    );

    const expectedOtherBotIds = backend.bots
      .filter((b) => b.id !== SEED_BOT_IDS.devLead && !b.archived_at)
      .map((b) => b.id);

    // 1. 关闭当前 Bot 的 GitHub 授权：必须走 PUT /v1/connectors/github/policy 转为 allowlist（含其余全部 Bot），严禁盲调 DELETE bot-acl
    const ghSwitch = screen.getByTestId('connector-switch-github');
    expect(ghSwitch).toHaveAttribute('aria-checked', 'true');
    await user.click(ghSwitch);

    await waitFor(() => {
      expect(backend.githubPolicy.mode).toBe('allowlist');
      expect(backend.githubPolicy.allowed_bot_ids).toEqual(expectedOtherBotIds);
      expect(ghSwitch).toHaveAttribute('aria-checked', 'false');
    });

    expect(
      requests.some(
        (r) =>
          r.method === 'DELETE' &&
          r.path.includes('/bot-acl/') &&
          !r.path.includes('conn_feishu_live'),
      ),
    ).toBe(false);

    // 2. 在 allowlist 模式下重新开启当前 Bot 的 GitHub 授权
    await user.click(ghSwitch);
    await waitFor(() => {
      expect(backend.githubPolicy.mode).toBe('allowlist');
      expect(backend.githubPolicy.allowed_bot_ids).toContain(
        SEED_BOT_IDS.devLead,
      );
      expect(ghSwitch).toHaveAttribute('aria-checked', 'true');
    });

    // 3. 飞书连接器双路径：关闭调用 DELETE /v1/connectors/{cid}/bot-acl/{bot_id}，开启调用 PUT
    const feishuSwitch = screen.getByTestId('connector-switch-feishu');
    expect(feishuSwitch).toHaveAttribute('aria-checked', 'true');
    await user.click(feishuSwitch);

    await waitFor(() => {
      const feishu = backend.connectors.find(
        (c) => c.id === 'conn_feishu_live',
      );
      expect(feishu?.allowed_bot_ids).not.toContain(SEED_BOT_IDS.devLead);
      expect(feishuSwitch).toHaveAttribute('aria-checked', 'false');
    });

    expect(
      requests.some(
        (r) =>
          r.method === 'DELETE' &&
          r.path ===
            `/v1/connectors/conn_feishu_live/bot-acl/${SEED_BOT_IDS.devLead}`,
      ),
    ).toBe(true);

    await user.click(feishuSwitch);
    await waitFor(() => {
      const feishu = backend.connectors.find(
        (c) => c.id === 'conn_feishu_live',
      );
      expect(feishu?.allowed_bot_ids).toContain(SEED_BOT_IDS.devLead);
      expect(feishuSwitch).toHaveAttribute('aria-checked', 'true');
    });
    expect(
      requests.some(
        (r) =>
          r.method === 'PUT' &&
          r.path ===
            `/v1/connectors/conn_feishu_live/bot-acl/${SEED_BOT_IDS.devLead}`,
      ),
    ).toBe(true);

    // 4. 全局连接器跳转回调
    await user.click(screen.getByTestId('open-global-connectors-btn'));
    expect(onOpenGlobalConnectors).toHaveBeenCalledTimes(1);
  });

  it('persists General fields, Engine/Model, Permissions/Workspaces, Skills, and Bot deletion via real API endpoints', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const onDeleted = vi.fn();
    const { shell, requests } = createInstrumentedShell(backend);

    renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="general"
        onDeleted={onDeleted}
      />,
      { shell },
    );

    // 1. General：暂停运行 + 静音通知 + 预设头像 + 本地图片上传转 DataURL
    const pauseSwitch = await screen.findByTestId('general-paused-switch');
    await user.click(pauseSwitch);
    await user.click(screen.getByTestId('notify-pref-muted'));
    await user.click(screen.getByTestId('avatar-quick-fox'));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.paused).toBe(true);
      expect(updated?.muted).toBe(true);
      expect(updated?.avatar_ref).toBe('preset:fox');
    });

    const avatarInput =
      screen.getByTestId<HTMLInputElement>('avatar-file-input');
    const avatarFile = new File(['png-bytes'], 'bot.png', {
      type: 'image/png',
    });
    fireEvent.change(avatarInput, { target: { files: [avatarFile] } });

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.avatar_ref).toMatch(/^data:image\/png;base64,/);
    });

    // 2. Engine & Model：切换推理深度与默认模型
    await user.click(screen.getByTestId('subnav-item-engine'));
    await screen.findByTestId('bot-config-section-engine');
    await user.click(screen.getByTestId('effort-stop-low'));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.default_effort).toBe('low');
    });

    // 3. Permissions & Workspaces：切换权限模式、主机、谁能调用与目录读写/只读授权
    await user.click(screen.getByTestId('subnav-item-permissions'));
    await screen.findByTestId('bot-config-section-permissions');
    await user.click(screen.getByTestId('perm-tile-full_access'));
    await user.click(screen.getByTestId('computer-target-cloud'));
    await user.click(screen.getByTestId('who-can-ask-whitelist'));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.default_permission_mode).toBe('full_access');
      expect(updated?.computer_target).toBe('cloud');
      expect(updated?.who_can_ask).toBe('whitelist');
    });

    const firstProj = backend.projects[0];
    expect(firstProj).toBeDefined();
    if (firstProj) {
      await user.click(
        screen.getByTestId(`workspace-role-${firstProj.id}-readonly`),
      );
      await waitFor(() => {
        expect(
          requests.some(
            (r) =>
              r.method === 'PUT' &&
              r.path ===
                `/v1/bots/${SEED_BOT_IDS.devLead}/projects/${firstProj.id}`,
          ),
        ).toBe(true);
      });
    }

    // 4. Skills：切换技能写入 PATCH allowed_skills
    await user.click(screen.getByTestId('subnav-item-connectors'));
    await screen.findByTestId('skills-list');
    const firstSkill = backend.skills[0];
    if (firstSkill) {
      const skillSwitch = await screen.findByTestId(
        `skill-switch-${firstSkill.name}`,
      );
      const wasChecked = skillSwitch.getAttribute('aria-checked') === 'true';
      await user.click(skillSwitch);
      await waitFor(() => {
        const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
        if (wasChecked) {
          expect(updated?.allowed_skills).not.toContain(firstSkill.name);
        } else {
          expect(updated?.allowed_skills).toContain(firstSkill.name);
        }
      });
    }

    // 5. Inline Delete Bot：确认删除触发 DELETE /v1/bots/{id} 与 onDeleted 回调
    await user.click(screen.getByTestId('subnav-item-general'));
    await user.click(screen.getByTestId('open-delete-bot-btn'));
    await user.click(screen.getByTestId('confirm-delete-bot-btn'));

    await waitFor(() => {
      expect(onDeleted).toHaveBeenCalledWith(SEED_BOT_IDS.devLead);
      expect(
        requests.some(
          (r) =>
            r.method === 'DELETE' &&
            r.path.startsWith(`/v1/bots/${SEED_BOT_IDS.devLead}`),
        ),
      ).toBe(true);
    });
  });

  it('persists SOUL.md with ETag, MEMORY.md forget + undo, topic note CRUD, and project memory display', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    const initialMemoryMd = [
      '# Memory',
      '',
      '- 2026-12-17 Owner locked CLI-Parity as North Star · from: owner',
      '- 2026-12-18 Always serialize Bot revision patches · from: review',
    ].join('\n');
    backend.memoryIndices[SEED_BOT_IDS.devLead] = initialMemoryMd;

    const targetBot = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    const linkedPid =
      targetBot?.project_ids[0] ?? backend.projects[0]?.id ?? '';
    const { shell, requests } = createInstrumentedShell(backend, {
      [linkedPid]: [
        {
          name: 'api-contracts',
          description: 'Shared project API contract rules',
          body: '# API Contracts\n\nAll endpoints must live in `idl/`.',
          updated_at: '2026-12-22T00:00:00Z',
        },
      ],
    });

    renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="soul"
        initialSoulMode="source"
      />,
      { shell },
    );

    // 1. SOUL.md 编辑并通过 ⌘S 保存（带真实 expected_etag）
    const soulTextarea = await screen.findByTestId('soul-source-textarea');
    fireEvent.change(soulTextarea, {
      target: { value: '# Developer Soul\n\n## 1. Live Wired\n\nVerified.' },
    });
    fireEvent.keyDown(screen.getByTestId('bot-config-section-soul'), {
      key: 's',
      metaKey: true,
    });

    await waitFor(() => {
      expect(backend.souls[SEED_BOT_IDS.devLead]).toBe(
        '# Developer Soul\n\n## 1. Live Wired\n\nVerified.',
      );
      expect(screen.queryByTestId('soul-dirty-dot')).not.toBeInTheDocument();
    });

    // 2. MEMORY.md 索引：遗忘 + 6s 撤销无损写回 PUT /v1/bots/{id}/memory-index（带 expected_etag）
    await user.click(screen.getByTestId('subnav-item-memory'));
    await user.click(await screen.findByTestId('memory-tab-index'));

    const factNode = await screen.findByText(
      'Owner locked CLI-Parity as North Star',
    );
    const factRow = factNode.closest('[data-testid^="memory-fact-"]');
    expect(factRow).not.toBeNull();
    const forgetBtn = within(factRow as HTMLElement).getByRole('button', {
      name: '遗忘',
    });
    await user.click(forgetBtn);

    await waitFor(() => {
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).not.toContain(
        'Owner locked CLI-Parity as North Star',
      );
      expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('memory-undo-btn'));
    await waitFor(() => {
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).toBe(initialMemoryMd);
    });
    expect(
      requests.filter(
        (r) =>
          r.method === 'PUT' &&
          r.path === `/v1/bots/${SEED_BOT_IDS.devLead}/memory-index`,
      ).length,
    ).toBeGreaterThanOrEqual(2);

    // 3. 主题笔记 CRUD：新建笔记 -> 编辑显式保存 -> 切换手动保护锁
    await user.click(screen.getByTestId('memory-tab-topics'));
    await user.click(screen.getByTestId('memory-new-note-btn'));
    const dialog = await screen.findByTestId('new-topic-note-dialog');
    await user.type(
      within(dialog).getByTestId('new-topic-slug-input'),
      'release-checklist',
    );
    await user.type(
      within(dialog).getByTestId('new-topic-desc-input'),
      'Pre-PR verification checklist',
    );
    await user.type(
      within(dialog).getByTestId('new-topic-body-input'),
      '# Release Checklist\n\nRun make client-check.',
    );
    await user.click(within(dialog).getByTestId('new-topic-submit-btn'));

    await waitFor(() => {
      expect(
        backend.memoryTopics[SEED_BOT_IDS.devLead]?.some(
          (t) => t.name === 'release-checklist',
        ),
      ).toBe(true);
    });

    await user.click(
      await screen.findByTestId('topic-item-release-checklist.md'),
    );
    await user.click(screen.getByTestId('topic-mode-edit'));
    const topicEditor = await screen.findByTestId('topic-editor-textarea');
    fireEvent.change(topicEditor, {
      target: { value: '# Release Checklist\n\nRun client-check & storybook.' },
    });
    await user.click(screen.getByTestId('topic-save-btn'));

    await waitFor(() => {
      const saved = backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
        (t) => t.name === 'release-checklist',
      );
      expect(saved?.body).toBe(
        '# Release Checklist\n\nRun client-check & storybook.',
      );
    });

    await user.click(screen.getByTestId('topic-lock-toggle-btn'));
    await waitFor(() => {
      const updated = backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
        (t) => t.name === 'release-checklist',
      );
      expect(updated?.maintenance).toBe('auto');
    });

    // 4. 项目共享记忆只读展示
    await user.click(screen.getByTestId('memory-tab-project'));
    expect(
      await screen.findByTestId('project-memory-item-api-contracts.md'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('memory-project-panel')).toHaveTextContent(
      'All endpoints must live in',
    );
  });

  it('renders zero leaked Chinese characters across all 6 tabs in en locale', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');
    const backend = new FakeBackend();
    // 使用英文测试夹具数据以精准校验组件 UI 文案在 en 语言下零漏中文
    const targetBot = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    if (targetBot) {
      targetBot.name = 'DevLead';
      targetBot.role = 'Full-stack engineer';
    }
    backend.botFolders = [
      {
        id: 'folder_eng',
        name: 'Engineering',
        position: 0,
        revision: 1,
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
      },
    ];
    backend.connectors = [
      {
        id: 'conn_feishu_en',
        kind: 'feishu',
        name: 'Feishu',
        mark: 'F',
        enabled: true,
        app_id: 'cli_en_001',
        endpoint: null,
        transport_mode: 'forward',
        connection_state: 'connected',
        has_secret: true,
        secret_source: 'keyring',
        has_encrypt_key: false,
        encrypt_key_source: 'none',
        config: {},
        default_bot_id: SEED_BOT_IDS.devLead,
        allowed_bot_ids: [SEED_BOT_IDS.devLead],
        whitelist_count: 1,
        last_error: null,
        revision: 1,
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-20T00:00:00Z',
      },
    ];
    backend.souls[SEED_BOT_IDS.devLead] =
      '# DevLead\n\n## Core Rules\n\nShip clean code.';
    backend.memoryIndices[SEED_BOT_IDS.devLead] =
      '# Memory\n\n- 2026-12-17 Zero raw pixel classes · from: owner';
    backend.memoryTopics[SEED_BOT_IDS.devLead] = [
      {
        name: 'coding-rules',
        uri: 'bot://dev/memory/coding-rules.md',
        type: 'project',
        description: 'TypeScript strict checks',
        body: '# Coding Rules\n\nZero raw pixels.',
        maintenance: 'manual',
        revision: 'rev-en-1',
        updated_at: '2026-12-20T00:00:00Z',
      },
    ];

    const { shell } = createInstrumentedShell(backend);
    const { container } = renderWithProviders(
      <RedesignLocaleContext.Provider value="en">
        <LiveBotConfigView
          botId={SEED_BOT_IDS.devLead}
          defaultSection="general"
        />
      </RedesignLocaleContext.Provider>,
      { shell },
    );

    await screen.findByTestId('bot-config-section-general');

    const tabs = [
      'general',
      'engine',
      'permissions',
      'connectors',
      'soul',
      'memory',
    ] as const;

    for (const tab of tabs) {
      await user.click(screen.getByTestId(`subnav-item-${tab}`));
      await screen.findByTestId(`bot-config-section-${tab}`);
      expect(
        CJK_RE.test(container.textContent),
        `Leaked Chinese in LiveBotConfigView en tab "${tab}": ${container.textContent}`,
      ).toBe(false);
    }
  });
});
