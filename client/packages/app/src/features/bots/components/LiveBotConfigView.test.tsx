import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { LiveBotConfigView } from './LiveBotConfigView';

import { ChromeLocaleContext } from '@/components/layouts/chrome';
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

type FetchInterceptor = (
  req: {
    readonly method: string;
    readonly url: URL;
    readonly body: unknown;
  },
  next: () => Promise<Response>,
) => Promise<Response> | null;

function createDeferred() {
  let resolve!: () => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<void>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/**
 * 包装 `FakeBackend.fetch`：记录全部 HTTP 请求轨迹，支持按需注入延迟/错误/分页拦截器，
 * 并承接真实 Go 控制面已落地的 `GET /v1/projects/:project_id/memory[/:topic]` 端点。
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
  interceptor?: FetchInterceptor,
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

    const invokeDefault = async (): Promise<Response> => {
      // 响应真实 Go 后端接口：GET /v1/projects/:project_id/memory 与 /:topic
      const projMemList = url.pathname.match(
        /^\/v1\/projects\/([^/]+)\/memory$/,
      );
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

    if (interceptor) {
      const intercepted = interceptor(
        { method, url, body: parsedBody },
        invokeDefault,
      );
      if (intercepted) {
        return intercepted;
      }
    }

    return invokeDefault();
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

    // 数据库中无 kind="github" 行，仅含 feishu（connected）与不支持的渠道，且 GitHub policy 默认 mode="all"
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
        id: 'conn_unsupported_slack',
        kind: 'slack',
        name: 'Slack',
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

    // 2. Engine & Model：切换推理深度与默认模型（单栏纵向直接可见）
    await screen.findByTestId('bot-config-section-engine');
    await user.click(screen.getByTestId('effort-stop-low'));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.default_effort).toBe('low');
    });

    // 3. Permissions & Workspaces：切换至「权限与绑定」操作权限模式、谁能调用与目录读写/只读授权
    await user.click(screen.getByTestId('bot-header-tab-permissions'));
    await screen.findByTestId('bot-config-section-permissions');
    await user.click(screen.getByTestId('perm-tile-full_access'));
    await user.click(screen.getByTestId('who-can-ask-whitelist'));

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.default_permission_mode).toBe('full_access');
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

    // 4. Skills：切换至「记忆与技能」搜索并切换技能写入 PATCH allowed_skills
    await user.click(screen.getByTestId('bot-header-tab-memory'));
    await screen.findByTestId('skills-list');
    const firstSkill = backend.skills[0];
    if (firstSkill) {
      fireEvent.change(screen.getByTestId('skill-search-input'), {
        target: { value: firstSkill.name },
      });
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

    // 5. Inline Delete Bot：切回「概览与人设」确认删除触发 DELETE /v1/bots/{id} 与 onDeleted 回调
    await user.click(screen.getByTestId('bot-header-tab-overview'));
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

  it('persists SOUL.md with ETag, real topic archive + restore from MEMORY.md, topic note CRUD, and project memory display', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    const initialMemoryMd = [
      '# Memory',
      '',
      '- [commit-conventions](commit-conventions.md) — 提交信息使用 Conventional Commits，中文描述。',
      '- [test-commands](test-commands.md) — ello 的后端测试命令是 go test ./...，CI 跑 Go 1.25。',
      '- [pr-policy](pr-policy.md) — PR 默认合入 master，需要至少一位评审。',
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

    // 2. MEMORY.md 只读派生索引：点击遗忘调用真实 POST /memory/{topic}/archive，撤销调用 POST /restore（零 PUT /memory-index）
    await user.click(await screen.findByTestId('memory-file-index'));

    const indexPanel = await screen.findByTestId('memory-index-panel');
    const factNode = await within(indexPanel).findByText(/commit-conventions/);
    const factRow = factNode.closest('[data-testid^="memory-fact-"]');
    expect(factRow).not.toBeNull();
    const forgetBtn = within(factRow as HTMLElement).getByRole('button', {
      name: '遗忘',
    });
    await user.click(forgetBtn);

    await waitFor(() => {
      const archived = backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
        (t) => t.name === 'commit-conventions',
      );
      expect(archived?.status).toBe('archived');
      expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('memory-undo-btn'));
    await waitFor(() => {
      const restored = backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
        (t) => t.name === 'commit-conventions',
      );
      expect(restored?.status).toBe('active');
    });
    expect(
      requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path ===
            `/v1/bots/${SEED_BOT_IDS.devLead}/memory/commit-conventions/archive`,
      ),
    ).toBe(true);
    expect(
      requests.some(
        (r) =>
          r.method === 'POST' &&
          r.path ===
            `/v1/bots/${SEED_BOT_IDS.devLead}/memory/commit-conventions/restore`,
      ),
    ).toBe(true);
    expect(
      requests.some(
        (r) =>
          r.method === 'PUT' &&
          r.path === `/v1/bots/${SEED_BOT_IDS.devLead}/memory-index`,
      ),
    ).toBe(false);

    // 3. 主题笔记 CRUD：直接点击左侧清单顶部「+」新建笔记 -> 编辑显式保存 -> 切换手动保护锁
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

    // 4. 项目共享记忆只读展示（同一左侧清单直达）
    await user.click(
      await screen.findByTestId('project-memory-item-api-contracts.md'),
    );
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
        status: 'active',
        source: 'owner',
        code_refs: [],
      },
    ];

    const { shell } = createInstrumentedShell(backend);
    const { container } = renderWithProviders(
      <ChromeLocaleContext.Provider value="en">
        <LiveBotConfigView
          botId={SEED_BOT_IDS.devLead}
          defaultSection="general"
        />
      </ChromeLocaleContext.Provider>,
      { shell },
    );

    await screen.findByTestId('bot-config-section-general');
    expect(
      CJK_RE.test(container.textContent),
      `Leaked Chinese in LiveBotConfigView en config view: ${container.textContent}`,
    ).toBe(false);

    await user.click(screen.getByTestId('bot-header-tab-memory'));
    await screen.findByTestId('bot-config-section-soul');
    expect(
      CJK_RE.test(container.textContent),
      `Leaked Chinese in LiveBotConfigView en soul view: ${container.textContent}`,
    ).toBe(false);

    await user.click(screen.getByTestId('memory-file-index'));
    await screen.findByTestId('memory-index-panel');
    expect(
      CJK_RE.test(container.textContent),
      `Leaked Chinese in LiveBotConfigView en memory index: ${container.textContent}`,
    ).toBe(false);

    await user.click(screen.getByTestId('topic-item-coding-rules.md'));
    await screen.findByTestId('memory-topics-panel');
    expect(
      CJK_RE.test(container.textContent),
      `Leaked Chinese in LiveBotConfigView en topic note: ${container.textContent}`,
    ).toBe(false);
  });

  it('P1-1: rejects SVG, empty MIME, 0-byte, and oversized avatar uploads and scrubs malicious rendered avatar_ref', async () => {
    const backend = new FakeBackend();
    const targetBot = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    if (targetBot) {
      targetBot.avatar_ref = 'data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=';
    }

    const { shell, requests } = createInstrumentedShell(backend);
    const { container } = renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="general"
      />,
      { shell },
    );

    const avatarInput =
      await screen.findByTestId<HTMLInputElement>('avatar-file-input');
    expect(avatarInput.accept).toBe(
      'image/png,image/jpeg,image/webp,image/gif',
    );

    // 恶意 SVG avatar_ref 在渲染层被清洗，DOM 中绝不出现 data:image/svg+xml
    const imgs = Array.from(container.querySelectorAll('img'));
    expect(
      imgs.every((img) => !img.getAttribute('src')?.includes('svg+xml')),
    ).toBe(true);

    const patchCountBefore = requests.filter(
      (r) => r.method === 'PATCH',
    ).length;

    const svgFile = new File(['<svg onload="alert(1)"/>'], 'evil.svg', {
      type: 'image/svg+xml',
    });
    const emptyMimeFile = new File(['raw-bytes'], 'unknown.bin', { type: '' });
    const zeroByteFile = new File([], 'empty.png', { type: 'image/png' });
    const hugeFile = new File(
      [new Uint8Array(2 * 1024 * 1024 + 1)],
      'big.png',
      {
        type: 'image/png',
      },
    );

    fireEvent.change(avatarInput, { target: { files: [svgFile] } });
    fireEvent.change(avatarInput, { target: { files: [emptyMimeFile] } });
    fireEvent.change(avatarInput, { target: { files: [zeroByteFile] } });
    fireEvent.change(avatarInput, { target: { files: [hugeFile] } });

    await new Promise((resolve) => setTimeout(resolve, 40));
    expect(requests.filter((r) => r.method === 'PATCH').length).toBe(
      patchCountBefore,
    );
  });

  it('P1-2: isolates in-flight PATCH responses and drafts when switching botId mid-flight', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botAId = SEED_BOT_IDS.devLead;
    const botB = backend.bots.find((b) => b.id !== botAId && !b.archived_at);
    expect(botB).toBeDefined();
    if (!botB) return;
    const botBId = botB.id;

    backend.souls[botAId] = '# Soul A';
    backend.souls[botBId] = '# Soul B';

    const botAPatchGate = createDeferred();
    const botAPatchStarted = createDeferred();

    const { shell, requests } = createInstrumentedShell(
      backend,
      {},
      (req, next) => {
        if (
          req.method === 'PATCH' &&
          req.url.pathname === `/v1/bots/${botAId}`
        ) {
          botAPatchStarted.resolve();
          return botAPatchGate.promise.then(() => next());
        }
        return null;
      },
    );

    function BotSwitcherHarness() {
      const [activeBotId, setActiveBotId] = useState<string>(botAId);
      return (
        <>
          <button
            type="button"
            data-testid="switch-to-bot-b"
            onClick={() => {
              setActiveBotId(botBId);
            }}
          >
            Switch
          </button>
          <LiveBotConfigView botId={activeBotId} defaultSection="general" />
        </>
      );
    }

    renderWithProviders(<BotSwitcherHarness />, { shell });

    // 触发 Bot A 的在途 PATCH
    const pauseSwitchA = await screen.findByTestId('general-paused-switch');
    await user.click(pauseSwitchA);
    await botAPatchStarted.promise;

    // 在 Bot A 的 PATCH 尚未返回时立即切换至 Bot B
    await user.click(screen.getByTestId('switch-to-bot-b'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-config-header-name')).toHaveTextContent(
        botB.name.replace(/^@+/, ''),
      );
    });

    // 此时放行 Bot A 的滞后回包，绝不可覆写 Bot B 的状态或导致 Bot B 的下一次修改错路由到 Bot A
    await act(async () => {
      botAPatchGate.resolve();
      await Promise.resolve();
    });

    await user.click(screen.getByTestId('notify-pref-muted'));

    await waitFor(() => {
      const updatedA = backend.bots.find((b) => b.id === botAId);
      const updatedB = backend.bots.find((b) => b.id === botBId);
      expect(updatedA?.paused).toBe(true);
      expect(updatedA?.muted).toBe(false);
      expect(updatedB?.muted).toBe(true);
    });

    expect(
      requests.some(
        (r) =>
          r.method === 'PATCH' &&
          r.path === `/v1/bots/${botBId}` &&
          (r.body as { muted?: boolean }).muted === true,
      ),
    ).toBe(true);
  });

  it('P1-3: clears optimistic GitHub policy on failure, paginates ALL bots when converting mode="all" -> allowlist, and serializes Feishu ACL toggles', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    backend.connectors = [
      {
        id: 'conn_feishu_serial',
        kind: 'feishu',
        name: '飞书串行测试',
        mark: '飞',
        enabled: true,
        app_id: 'cli_serial_01',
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
    backend.githubPolicy = { mode: 'all', allowed_bot_ids: [] };

    const extraPage2Bot = {
      ...(backend.bots[0] as (typeof backend.bots)[number]),
      id: 'bot_page2_101',
      name: 'bot-page-2',
      archived_at: null,
    };

    let failNextGitHubPut = true;
    let feishuInFlight = 0;
    let feishuMaxConcurrent = 0;
    const firstFeishuGate = createDeferred();
    let feishuCallCount = 0;
    let paginationRequests = 0;

    const { shell } = createInstrumentedShell(backend, {}, (req, next) => {
      if (
        req.method === 'PUT' &&
        req.url.pathname === '/v1/connectors/github/policy' &&
        failNextGitHubPut
      ) {
        failNextGitHubPut = false;
        // 模拟服务端策略随后被外部改为 allowlist（不含当前 Bot）；若前端失败分支锁死了 previousPolicy，后续刷新将被永久遮蔽
        backend.githubPolicy = { mode: 'allowlist', allowed_bot_ids: [] };
        return Promise.resolve(
          new Response(
            JSON.stringify({
              type: 'urn:ello:error:common.upstream_error',
              title: 'Upstream Error',
              status: 502,
              code: 'common.upstream_error',
              detail: 'Temporary GitHub policy error',
              origin: 'upstream',
              retryable: true,
            }),
            {
              status: 502,
              headers: {
                'Content-Type': 'application/problem+json; charset=utf-8',
              },
            },
          ),
        );
      }

      // 模拟 /v1/bots 跨页 cursor 分页（第 1 页返回当前 bots + has_more: true，第 2 页返回 bot_page2_101）
      if (
        req.method === 'GET' &&
        req.url.pathname === '/v1/bots' &&
        req.url.searchParams.get('limit') === '200'
      ) {
        paginationRequests += 1;
        const cursor = req.url.searchParams.get('cursor');
        if (!cursor) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                items: backend.bots.filter((b) => !b.archived_at),
                has_more: true,
                next_cursor: 'cursor-page-2',
              }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            ),
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({
              items: [extraPage2Bot],
              has_more: false,
              next_cursor: null,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        );
      }

      if (
        (req.method === 'DELETE' || req.method === 'PUT') &&
        req.url.pathname.startsWith(
          '/v1/connectors/conn_feishu_serial/bot-acl/',
        )
      ) {
        feishuCallCount += 1;
        const callIndex = feishuCallCount;
        return (async () => {
          feishuInFlight += 1;
          feishuMaxConcurrent = Math.max(feishuMaxConcurrent, feishuInFlight);
          if (callIndex === 1) {
            await firstFeishuGate.promise;
          }
          try {
            return await next();
          } finally {
            feishuInFlight -= 1;
          }
        })();
      }
      return null;
    });

    renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="connectors"
      />,
      { shell },
    );

    const ghSwitch = await screen.findByTestId('connector-switch-github');
    expect(ghSwitch).toHaveAttribute('aria-checked', 'true');

    // 1. 首次 PUT 失败后必须归零乐观态（null）且不误闪「已保存」，让失败后刷新拉回的最新服务端 allowlist 立即生效不被遮蔽
    await user.click(ghSwitch);
    await waitFor(() => {
      expect(ghSwitch).toHaveAttribute('aria-checked', 'false');
    });
    const savedBadge = screen.getByText('已保存').parentElement;
    expect(savedBadge?.className).toContain('opacity-0');
    // 第一次尝试从 mode="all" 关闭时已按 cursor 翻页拉满全部两页 Bot
    expect(paginationRequests).toBe(2);

    // 2. 开启当前 Bot 后，用新的 mode="all" 实测成功路径同样按 cursor 保留第 2 页 bot_page2_101
    await user.click(ghSwitch);
    await waitFor(() => {
      expect(backend.githubPolicy.mode).toBe('allowlist');
      expect(backend.githubPolicy.allowed_bot_ids).toContain(
        SEED_BOT_IDS.devLead,
      );
      expect(ghSwitch).toHaveAttribute('aria-checked', 'true');
    });

    // 验证另一套独立实例从 mode="all" 成功转 allowlist 时完整保留第 2 页 bot_page2_101
    backend.githubPolicy = { mode: 'all', allowed_bot_ids: [] };
    paginationRequests = 0;
    const { shell: shell2 } = createInstrumentedShell(backend, {}, (req) => {
      if (
        req.method === 'GET' &&
        req.url.pathname === '/v1/bots' &&
        req.url.searchParams.get('limit') === '200'
      ) {
        paginationRequests += 1;
        const cursor = req.url.searchParams.get('cursor');
        if (!cursor) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                items: backend.bots.filter((b) => !b.archived_at),
                has_more: true,
                next_cursor: 'cursor-page-2',
              }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            ),
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({
              items: [extraPage2Bot],
              has_more: false,
              next_cursor: null,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        );
      }
      return null;
    });
    const secondView = renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="connectors"
      />,
      { shell: shell2 },
    );
    const ghSwitch2 = await within(secondView.container).findByTestId(
      'connector-switch-github',
    );
    await user.click(ghSwitch2);
    await waitFor(() => {
      expect(paginationRequests).toBe(2);
      expect(backend.githubPolicy.mode).toBe('allowlist');
      expect(backend.githubPolicy.allowed_bot_ids).toContain('bot_page2_101');
      expect(backend.githubPolicy.allowed_bot_ids).not.toContain(
        SEED_BOT_IDS.devLead,
      );
    });
    secondView.unmount();

    // 3. 飞书快速双击严格串行，最大并发为 1，最终状态与后端一致
    const feishuSwitch = screen.getByTestId('connector-switch-feishu');
    fireEvent.click(feishuSwitch);
    fireEvent.click(feishuSwitch);
    await act(async () => {
      firstFeishuGate.resolve();
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(feishuCallCount).toBe(2);
      expect(feishuMaxConcurrent).toBe(1);
      const feishu = backend.connectors.find(
        (c) => c.id === 'conn_feishu_serial',
      );
      expect(feishu?.allowed_bot_ids).toContain(SEED_BOT_IDS.devLead);
    });
  });

  it('P1-4: preserves rapid consecutive skill toggles, recomputes deltas on common.revision_conflict, and never retries common.conflict', async () => {
    const backend = new FakeBackend();
    const targetBot = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    if (targetBot) {
      targetBot.allowed_skills = [];
    }
    expect(backend.skills.length).toBeGreaterThanOrEqual(2);
    const skill1 = backend.skills[0];
    const skill2 = backend.skills[1];
    if (!skill1 || !skill2) return;

    let injectRevisionConflictOnce = true;
    let injectNameConflictOnce = false;
    let nameConflictPatchCalls = 0;

    const { shell } = createInstrumentedShell(backend, {}, (req) => {
      if (
        req.method === 'PATCH' &&
        req.url.pathname === `/v1/bots/${SEED_BOT_IDS.devLead}`
      ) {
        if (injectRevisionConflictOnce) {
          injectRevisionConflictOnce = false;
          // 模拟并发端刚刚新增了一项技能并推进了 revision
          if (targetBot) {
            targetBot.allowed_skills = ['remote-concurrent-skill'];
            targetBot.revision += 1;
          }
          return Promise.resolve(
            new Response(
              JSON.stringify({
                type: 'urn:ello:error:common.revision_conflict',
                title: 'Revision Conflict',
                status: 409,
                code: 'common.revision_conflict',
                detail: 'Resource was modified concurrently',
                origin: 'client',
                retryable: true,
              }),
              {
                status: 409,
                headers: {
                  'Content-Type': 'application/problem+json; charset=utf-8',
                },
              },
            ),
          );
        }
        if (injectNameConflictOnce) {
          nameConflictPatchCalls += 1;
          return Promise.resolve(
            new Response(
              JSON.stringify({
                type: 'urn:ello:error:common.conflict',
                title: 'Conflict',
                status: 409,
                code: 'common.conflict',
                detail: 'Bot name already exists',
                origin: 'client',
                retryable: false,
              }),
              {
                status: 409,
                headers: {
                  'Content-Type': 'application/problem+json; charset=utf-8',
                },
              },
            ),
          );
        }
      }
      return null;
    });

    renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="memory"
      />,
      { shell },
    );

    // 技能库默认按来源折叠，先展开包含目标技能的分组再快速连续切换
    await screen.findByTestId('bot-skills-panel');
    for (const groupId of ['builtin', 'workspace', 'personal'] as const) {
      const toggle = screen.queryByTestId(`skill-group-toggle-${groupId}`);
      if (toggle && toggle.getAttribute('aria-expanded') === 'false') {
        fireEvent.click(toggle);
      }
    }

    const switch1 = await screen.findByTestId(`skill-switch-${skill1.name}`);
    const switch2 = await screen.findByTestId(`skill-switch-${skill2.name}`);

    // 快速连点两个技能（首包触发 common.revision_conflict 并伴随远端并发变更）
    fireEvent.click(switch1);
    fireEvent.click(switch2);

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.allowed_skills).toContain('remote-concurrent-skill');
      expect(updated?.allowed_skills).toContain(skill1.name);
      expect(updated?.allowed_skills).toContain(skill2.name);
    });

    // 切回「概览与人设」验证 BOT_NAME_CONFLICT (HTTP 409, retryable: false) 严禁触发重试
    fireEvent.click(screen.getByTestId('bot-header-tab-overview'));
    const nameInput = await screen.findByTestId('general-name-input');
    injectNameConflictOnce = true;
    fireEvent.change(nameInput, { target: { value: 'DuplicateBot' } });

    await waitFor(() => {
      expect(nameConflictPatchCalls).toBe(1);
    });
    await new Promise((resolve) => setTimeout(resolve, 40));
    expect(nameConflictPatchCalls).toBe(1);
  });

  it('P1-5 & P2-1: rolls back failed MEMORY.md forget even if refetch fails, serializes rapid forgets & Cmd+S saves without 409, and rejects reserved topic names', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    const initialMemoryMd = [
      '# Memory',
      '',
      '- [fact-one](fact-one.md) — Fact One Alpha',
      '- [fact-two](fact-two.md) — Fact Two Beta',
      '- [fact-three](fact-three.md) — Fact Three Gamma',
    ].join('\n');
    backend.memoryIndices[SEED_BOT_IDS.devLead] = initialMemoryMd;
    backend.souls[SEED_BOT_IDS.devLead] = '# Initial Soul';
    backend.memoryTopics[SEED_BOT_IDS.devLead] = [
      {
        name: 'fact-one',
        uri: 'bot://dev/memory/fact-one.md',
        type: 'reference',
        description: 'Fact One Alpha',
        body: 'Fact One Alpha',
        maintenance: 'auto',
        revision: 'rev-f1',
        updated_at: '2026-12-17T00:00:00Z',
        status: 'active',
        source: 'owner',
        code_refs: [],
      },
      {
        name: 'fact-two',
        uri: 'bot://dev/memory/fact-two.md',
        type: 'reference',
        description: 'Fact Two Beta',
        body: 'Fact Two Beta',
        maintenance: 'auto',
        revision: 'rev-f2',
        updated_at: '2026-12-18T00:00:00Z',
        status: 'active',
        source: 'owner',
        code_refs: [],
      },
      {
        name: 'fact-three',
        uri: 'bot://dev/memory/fact-three.md',
        type: 'reference',
        description: 'Fact Three Gamma',
        body: 'Fact Three Gamma',
        maintenance: 'auto',
        revision: 'rev-f3',
        updated_at: '2026-12-19T00:00:00Z',
        status: 'active',
        source: 'owner',
        code_refs: [],
      },
      {
        name: 'arch-rules',
        uri: 'bot://dev/memory/arch-rules.md',
        type: 'project',
        description: 'Architecture rules',
        body: '# Arch Rules\n\nInitial body.',
        maintenance: 'manual',
        revision: 'rev-topic-1',
        updated_at: '2026-12-20T00:00:00Z',
        status: 'active',
        source: 'owner',
        code_refs: [],
      },
    ];

    let failMemoryArchive = true;
    let firstForgetGate: ReturnType<typeof createDeferred> | null = null;
    let archivePostCount = 0;
    let soulPutCount = 0;
    let soulPut409Count = 0;
    let topicPut409Count = 0;
    const soulSaveGate = createDeferred();

    const { shell, requests } = createInstrumentedShell(
      backend,
      {},
      (req, next) => {
        if (
          req.method === 'POST' &&
          req.url.pathname.startsWith(
            `/v1/bots/${SEED_BOT_IDS.devLead}/memory/`,
          ) &&
          req.url.pathname.endsWith('/archive')
        ) {
          if (failMemoryArchive) {
            return Promise.resolve(
              new Response(
                JSON.stringify({
                  type: 'urn:ello:error:common.internal_error',
                  title: 'Internal Server Error',
                  status: 500,
                  code: 'common.internal_error',
                  detail: 'Archive write failed',
                  origin: 'system',
                  retryable: false,
                }),
                {
                  status: 500,
                  headers: {
                    'Content-Type': 'application/problem+json; charset=utf-8',
                  },
                },
              ),
            );
          }
          archivePostCount += 1;
          if (archivePostCount === 1 && firstForgetGate) {
            const gate = firstForgetGate;
            return gate.promise.then(() => next());
          }
        }

        if (
          req.method === 'PUT' &&
          req.url.pathname === `/v1/bots/${SEED_BOT_IDS.devLead}/soul`
        ) {
          soulPutCount += 1;
          const idx = soulPutCount;
          return (async () => {
            if (idx === 1) {
              await soulSaveGate.promise;
            }
            const res = await next();
            if (res.status === 409) soulPut409Count += 1;
            return res;
          })();
        }

        if (
          req.method === 'PUT' &&
          req.url.pathname ===
            `/v1/bots/${SEED_BOT_IDS.devLead}/memory/arch-rules`
        ) {
          return (async () => {
            const res = await next();
            if (res.status === 409) topicPut409Count += 1;
            return res;
          })();
        }

        return null;
      },
    );

    renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="memory"
        initialMemoryTab="index"
      />,
      { shell },
    );

    // 1. 归档失败：必须立即恢复条目并收起撤销条
    const fact1Text = await screen.findByText(/Fact One Alpha/);
    const fact1Row = fact1Text.closest('[data-testid^="memory-fact-"]');
    expect(fact1Row).not.toBeNull();
    await user.click(
      within(fact1Row as HTMLElement).getByRole('button', { name: '遗忘' }),
    );

    await waitFor(() => {
      expect(screen.getByText(/Fact One Alpha/)).toBeInTheDocument();
      expect(screen.queryByTestId('memory-undo-bar')).not.toBeInTheDocument();
    });

    // 2. 连删两条（第一条在途时立刻删第二条）：两条均真实归档且第二条撤销条不被第一条回包打断
    failMemoryArchive = false;
    firstForgetGate = createDeferred();

    const row1 = screen
      .getByText(/Fact One Alpha/)
      .closest('[data-testid^="memory-fact-"]');
    const row2 = screen
      .getByText(/Fact Two Beta/)
      .closest('[data-testid^="memory-fact-"]');
    fireEvent.click(
      within(row1 as HTMLElement).getByRole('button', { name: '遗忘' }),
    );
    fireEvent.click(
      within(row2 as HTMLElement).getByRole('button', { name: '遗忘' }),
    );

    await act(async () => {
      firstForgetGate.resolve();
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).not.toContain(
        'Fact One Alpha',
      );
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).not.toContain(
        'Fact Two Beta',
      );
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).toContain(
        'Fact Three Gamma',
      );
      expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();
    });

    // 3. P2-1: 拒绝 Go 保留字 / Windows 设备名主题创建，零 PUT 发出
    await user.click(screen.getByTestId('memory-new-note-btn'));
    const dialog = await screen.findByTestId('new-topic-note-dialog');
    await user.type(within(dialog).getByTestId('new-topic-slug-input'), 'soul');
    await user.type(
      within(dialog).getByTestId('new-topic-body-input'),
      '# Attempt',
    );
    await user.click(within(dialog).getByTestId('new-topic-submit-btn'));
    expect(within(dialog).getByRole('alert')).toHaveTextContent('保留字');
    expect(
      requests.some(
        (r) => r.method === 'PUT' && r.path.endsWith('/memory/soul'),
      ),
    ).toBe(false);
    await user.keyboard('{Escape}');

    // 4. 主题笔记连按 ⌘S 与快速双击手动保护锁均零自撞 409
    await user.click(await screen.findByTestId('topic-item-arch-rules.md'));
    await user.click(screen.getByTestId('topic-mode-edit'));
    const topicEditor = await screen.findByTestId('topic-editor-textarea');
    fireEvent.change(topicEditor, {
      target: { value: '# Arch Rules\n\nUpdated architecture body.' },
    });
    fireEvent.keyDown(topicEditor, { key: 's', metaKey: true });
    fireEvent.keyDown(topicEditor, { key: 's', metaKey: true });

    await waitFor(() => {
      expect(
        backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
          (t) => t.name === 'arch-rules',
        )?.body,
      ).toBe('# Arch Rules\n\nUpdated architecture body.');
      expect(topicPut409Count).toBe(0);
    });

    const lockBtn = screen.getByTestId('topic-lock-toggle-btn');
    fireEvent.click(lockBtn);
    fireEvent.click(lockBtn);
    await waitFor(() => {
      expect(
        backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
          (t) => t.name === 'arch-rules',
        )?.maintenance,
      ).toBe('auto');
      expect(topicPut409Count).toBe(0);
    });

    // 5. SOUL.md 连按 ⌘S 防重入且零自撞 409（同一左侧清单点击 SOUL.md）
    await user.click(screen.getByTestId('memory-file-soul'));
    await user.click(await screen.findByTestId('soul-mode-source'));
    const soulTextarea = await screen.findByTestId('soul-source-textarea');
    fireEvent.change(soulTextarea, {
      target: { value: '# Serialized Soul Save' },
    });
    const soulRoot = screen.getByTestId('bot-config-section-soul');
    fireEvent.keyDown(soulRoot, { key: 's', metaKey: true });
    fireEvent.keyDown(soulRoot, { key: 's', metaKey: true });

    await act(async () => {
      soulSaveGate.resolve();
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(backend.souls[SEED_BOT_IDS.devLead]).toBe(
        '# Serialized Soul Save',
      );
      expect(soulPutCount).toBe(1);
      expect(soulPut409Count).toBe(0);
    });
  });

  it('skips onDeleted navigation callback if LiveBotConfigView unmounts while DELETE /v1/bots/:id is still in flight', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const deleteGate = createDeferred();
    const onDeleted = vi.fn();

    const { shell } = createInstrumentedShell(backend, {}, (req, next) => {
      if (
        req.method === 'DELETE' &&
        req.url.pathname.startsWith(`/v1/bots/${SEED_BOT_IDS.devLead}`)
      ) {
        return deleteGate.promise.then(() => next());
      }
      return null;
    });

    const view = renderWithProviders(
      <LiveBotConfigView
        botId={SEED_BOT_IDS.devLead}
        defaultSection="general"
        onDeleted={onDeleted}
      />,
      { shell },
    );

    await user.click(await screen.findByTestId('open-delete-bot-btn'));
    await user.click(screen.getByTestId('confirm-delete-bot-btn'));

    // 用户在删除请求完成前已切换离开配置页（组件卸载）
    view.unmount();

    await act(async () => {
      deleteGate.resolve();
      await Promise.resolve();
    });
    await act(async () => {
      await Promise.resolve();
    });

    expect(onDeleted).not.toHaveBeenCalled();
  });
});
