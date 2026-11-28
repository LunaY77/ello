import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import { expect, test, type Page } from '@playwright/test';

import { LIVE_SHELL_URL, startLiveShell, type LiveShell } from './live-shell';

/** 设置里的 Agent、模型配置、服务状态、系统通知：对着真实服务，数据和 `curl` 的结果逐项对。 */

const SHOTS = 'e2e/.artifacts/live';

let shell: LiveShell | null = null;

test.afterEach(async () => {
  await shell?.stop();
  shell = null;
});

interface Agent {
  name: string;
  description: string;
  harness: string;
  boundary: string;
  grants: string[];
  resolved_model: string | null;
  tools: string[] | null;
  delegable: boolean;
  origin: string;
  path: string | null;
}

interface ModelSource {
  source: string;
  path: string | null;
  ok: boolean;
  error: string | null;
  primary: string | null;
  auxiliary: string | null;
  models: { id: string; name: string; context: number }[];
}

interface Health {
  status: string;
  version: string;
  counts: { approvals_pending: number | null };
  model_source: { ok: boolean };
}

/** 一张 Agent 卡片上应当出现的字，按服务返回的字段推出来。 */
function cardTexts(agent: Agent): string[] {
  const delegable =
    agent.name === 'ello'
      ? '主助手：'
      : agent.delegable
        ? '主助手可以分派给它'
        : '主助手不能分派给它';
  return [
    agent.description,
    agent.harness === 'claude-code'
      ? 'Claude Code（'
      : agent.harness === 'antigravity'
        ? 'Antigravity（'
        : '原生（',
    agent.boundary === 'workspace' ? '工作区：' : '完全访问：',
    agent.harness === 'claude-code'
      ? 'Claude Code 自己的配置决定'
      : agent.harness === 'antigravity'
        ? 'Antigravity 自己的配置决定'
        : (agent.resolved_model ?? '无法解析'),
    delegable,
    agent.origin === 'user' ? '自定义' : '内置',
  ];
}

async function connect(page: Page, live: LiveShell) {
  await page.goto('/');
  await page.getByLabel('地址').fill(LIVE_SHELL_URL);
  await page.getByLabel('Token').fill(live.token);
  await page.getByRole('button', { name: '连接' }).click();
  await expect(page.getByRole('navigation', { name: '会话' })).toBeVisible();
}

async function openSettings(page: Page, tab: string) {
  await page.getByRole('button', { name: '设置' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('tab', { name: tab }).click();
  return dialog;
}

async function shot(page: Page, name: string) {
  await page.evaluate(() => new Promise((resolve) => setTimeout(resolve, 300)));
  await page.screenshot({ path: `${SHOTS}/${name}.png` });
}

test('agent list, model source and shell status match what the shell returns', async ({
  page,
}) => {
  shell = await startLiveShell();
  const agents = (await shell.get<{ items: Agent[] }>('/agents')).items;
  const names = agents.map((agent) => agent.name).sort();
  expect(names).toEqual(['agy-coder', 'claude-coder', 'coder', 'ello']);
  const models = await shell.get<ModelSource>('/models');
  const health = await shell.get<Health>('/health');

  await connect(page, shell);
  const dialog = await openSettings(page, 'Agent');
  const list = dialog.getByRole('list', { name: 'Agent 列表' });
  await expect(list.getByRole('listitem')).toHaveCount(agents.length);
  // 主助手排第一，并且有标记。
  await expect(list.getByRole('listitem').first()).toHaveAccessibleName('ello');
  await expect(list.getByRole('listitem').first()).toContainText('主助手');
  for (const agent of agents) {
    const card = list.getByRole('listitem', { name: agent.name, exact: true });
    for (const text of cardTexts(agent)) await expect(card).toContainText(text);
    for (const tool of (agent.tools ?? []).slice(0, 6))
      await expect(
        card.locator('code', { hasText: new RegExp(`^${tool}$`) }),
      ).toBeVisible();
  }
  await shot(page, 'a5-agents');

  // 模型配置：主模型（配置里 primary 档案的 api_model）与配置文件里写的一致，也与 curl 一致。
  const config = readFileSync(join(shell.home, 'config.toml'), 'utf8');
  const configured = /^api_model = "([^"]+)"/m.exec(config)?.[1];
  expect(configured).toBeTruthy();
  expect(models.primary).toBe(configured);
  await dialog.getByRole('tab', { name: '模型配置' }).click();
  await expect(dialog.getByRole('alert')).toHaveCount(0);
  const primary = dialog
    .locator('dt', { hasText: /^主模型$/ })
    .locator('xpath=following-sibling::dd[1]');
  await expect(primary).toHaveText(models.primary ?? '没有');
  await expect(
    dialog.getByRole('list', { name: '可用模型' }).getByRole('listitem'),
  ).toHaveCount(models.models.length);
  await shot(page, 'a5-models');

  // 服务状态：版本与 curl 一致；审批数是真数字。
  await dialog.getByRole('tab', { name: '服务状态' }).click();
  await expect(dialog.getByText(health.version, { exact: true })).toBeVisible();
  await expect(dialog.getByText('一切正常')).toBeVisible();
  const approvals = dialog
    .locator('dt', { hasText: /^待审批$/ })
    .locator('xpath=following-sibling::dd[1]');
  await expect(approvals).toHaveText(
    health.counts.approvals_pending === null
      ? '当前服务版本不支持此功能'
      : String(health.counts.approvals_pending),
  );
  await shot(page, 'a5-status');
});

/** 服务起来后再改模型文件：需要 `source = "file"`，key 只写占位（这个用例不调模型）。 */
function modelFile(primary: string) {
  return JSON.stringify({
    default: primary,
    base_url: 'http://127.0.0.1:1/v1',
    api_key: 'placeholder-not-used',
    models: [
      {
        id: primary,
        name: '占位模型',
        context: 128000,
        output: 0,
        images: false,
        efforts: [],
      },
      {
        id: 'small',
        name: '占位小模型',
        context: 32000,
        output: 0,
        images: true,
        efforts: ['low', 'high'],
      },
    ],
  });
}

test('breaking and restoring the model file shows degraded with the reason, then recovers', async ({
  page,
}) => {
  test.setTimeout(240_000);
  const live = await startLiveShell(['[models]', 'source = "file"']);
  shell = live;
  const file = join(live.home, 'models.json');
  // 服务每 5 秒看一次文件的修改时间。
  writeFileSync(file, modelFile('placeholder'));
  await expect
    .poll(async () => (await live.get<ModelSource>('/models')).ok, {
      timeout: 30_000,
    })
    .toBe(true);

  await connect(page, live);
  const dialog = await openSettings(page, '模型配置');
  await expect(dialog.getByText('占位小模型')).toBeVisible();
  await expect(dialog.getByText(file, { exact: true })).toBeVisible();
  await shot(page, 'a5-models-file');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: '模型配置出错' })).toHaveCount(
    0,
  );

  // 弄坏：状态区出现原因（服务没有为它写 changes，靠 App 每 15 秒重读健康信息）。
  writeFileSync(file, '{ 这不是 JSON');
  await expect
    .poll(async () => (await live.get<Health>('/health')).status, {
      timeout: 30_000,
    })
    .toBe('degraded');
  const reason = page.getByRole('button', { name: '模型配置出错' });
  await expect(reason).toBeVisible({ timeout: 40_000 });
  await shot(page, 'a5-degraded-sidebar');
  await reason.click();
  const models = page.getByRole('dialog');
  await expect(models.getByRole('alert')).toContainText('A0004');
  await expect(models.getByRole('alert')).toContainText(file);
  await shot(page, 'a5-models-error');
  await models.getByRole('tab', { name: '服务状态' }).click();
  await expect(models.getByRole('region', { name: '异常项' })).toContainText(
    '模型配置出错',
  );
  await shot(page, 'a5-status-degraded');
  await page.keyboard.press('Escape');

  // 改回来：恢复。
  writeFileSync(file, modelFile('placeholder'));
  await expect
    .poll(async () => (await live.get<Health>('/health')).status, {
      timeout: 30_000,
    })
    .toBe('ok');
  await expect(page.getByRole('button', { name: '模型配置出错' })).toHaveCount(
    0,
    {
      timeout: 40_000,
    },
  );
});

test('a message asked in the App and answered while the window is in the background raises one notification', async ({
  page,
}) => {
  shell = await startLiveShell();
  await page.addInitScript(() => {
    const shown: { title: string; body: string }[] = [];
    (window as unknown as { __shown: typeof shown }).__shown = shown;
    class Fake {
      static permission = 'granted';
      static requestPermission = () => Promise.resolve('granted');
      constructor(title: string, options: { body: string }) {
        shown.push({ title, body: options.body });
      }
      close() {}
    }
    (window as unknown as { Notification: typeof Fake }).Notification = Fake;
    document.hasFocus = () => false;
  });
  await connect(page, shell);
  const box = page.getByRole('textbox', { name: '消息' });
  await box.fill('只回答一个字：好');
  await box.press('Enter');
  await expect(
    page
      .getByRole('log', { name: '对话' })
      .getByRole('button', { name: '复制回答' }),
  ).toBeVisible();
  const shown = () =>
    page.evaluate(
      () =>
        (window as unknown as { __shown: { title: string; body: string }[] })
          .__shown,
    );
  await expect.poll(async () => (await shown()).length).toBe(1);
  const [notification] = await shown();
  expect(notification?.body.length).toBeGreaterThan(0);
  expect(notification?.body.length).toBeLessThanOrEqual(41);
  // 服务里确实有这一行 App 渠道的 reply。
  const outbox = await shell.get<{
    items: { kind: string; channel: string }[];
  }>('/outbox?limit=10');
  expect(
    outbox.items.some((row) => row.kind === 'reply' && row.channel === 'app'),
  ).toBe(true);
  // 再等一会儿，不会重复。
  await page.evaluate(
    () => new Promise((resolve) => setTimeout(resolve, 3000)),
  );
  expect(await shown()).toHaveLength(1);
});
