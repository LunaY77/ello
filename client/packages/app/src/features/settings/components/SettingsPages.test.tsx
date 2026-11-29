import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { AgentsSection } from './AgentsSection';
import { ModelsSection } from './ModelsSection';
import { SettingsDialog } from './SettingsDialog';
import { StatusSection } from './StatusSection';

import type { Agent, ModelSource } from '@/lib/api';
import { getUiState } from '@/store/ui';
import { brokenModels, FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const USER_AGENT: Agent = {
  name: 'reviewer',
  description: '只读地审查代码改动',
  harness: 'native',
  boundary: 'full',
  grants: [],
  model: 'fast',
  resolved_model: 'demo-small',
  tools: [
    'read',
    'glob',
    'grep',
    'bash',
    'skill',
    'memory_read',
    'edit',
    'write',
  ],
  delegable: true,
  origin: 'user',
  path: '/home/owner/.ello/agents/reviewer.md',
};

function render(ui: React.ReactElement, backend = new FakeBackend()) {
  return renderWithProviders(ui, {
    gate: true,
    shell: createTestShell(backend),
  });
}

describe('Agent page', () => {
  it('lists the facade first, says what each runs on and what it can touch', async () => {
    const backend = new FakeBackend();
    backend.agents.push(USER_AGENT);
    render(<AgentsSection />, backend);

    const list = await screen.findByRole('list', { name: 'Agent 列表' });
    const cards = within(list).getAllByRole('listitem');
    expect(cards.map((card) => card.getAttribute('aria-label'))).toEqual([
      'ello',
      'agy-coder',
      'claude-coder',
      'coder',
      'reviewer',
    ]);

    const [card0, card1, card2] = cards;
    if (!card0 || !card1 || !card2) throw new Error('missing agent cards');
    const facade = within(card0);
    expect(facade.getByText('主助手')).toBeInTheDocument();
    expect(facade.getByText('内置')).toBeInTheDocument();
    expect(facade.getByText('原生（Ello 自己的运行时）')).toBeInTheDocument();
    expect(
      facade.getByText(/工作区：文件工具只能读写工作区/),
    ).toBeInTheDocument();
    expect(facade.getByText(/只有它能给你发消息/)).toBeInTheDocument();

    const agy = within(card1);
    expect(agy.getByText(/Antigravity（每次任务起一个/)).toBeInTheDocument();
    expect(agy.getByText('Antigravity 自己的配置决定')).toBeInTheDocument();
    expect(agy.getByText('Antigravity 自带的工具')).toBeInTheDocument();
    expect(agy.getByText('主助手可以分派给它')).toBeInTheDocument();

    const claude = within(card2);
    expect(claude.getByText(/Claude Code（每次任务起一个/)).toBeInTheDocument();
    expect(claude.getByText('Claude Code 自己的配置决定')).toBeInTheDocument();
    expect(claude.getByText('Claude Code 自带的工具')).toBeInTheDocument();
    expect(claude.getByText('主助手可以分派给它')).toBeInTheDocument();
  });

  it('shows the file path of an agent the owner wrote, and the model the definition named', async () => {
    const backend = new FakeBackend();
    backend.agents.push(USER_AGENT);
    render(<AgentsSection />, backend);
    const card = within(
      await screen.findByRole('listitem', { name: 'reviewer' }),
    );
    expect(card.getByText('自定义')).toBeInTheDocument();
    expect(
      card.getByText('/home/owner/.ello/agents/reviewer.md'),
    ).toBeInTheDocument();
    expect(card.getByText('demo-small')).toBeInTheDocument();
    expect(card.getByText('定义里写的是 fast')).toBeInTheDocument();
    expect(card.getByText(/完全访问：文件工具不检查路径/)).toBeInTheDocument();
    expect(card.getByText('不需要，完全访问不限目录')).toBeInTheDocument();
  });

  it('shows the extra grants of a workspace agent', async () => {
    const backend = new FakeBackend();
    backend.agents.push({
      ...USER_AGENT,
      name: 'writer',
      boundary: 'workspace',
      grants: ['/home/owner/notes', '~/Documents'],
    });
    render(<AgentsSection />, backend);
    const card = within(
      await screen.findByRole('listitem', { name: 'writer' }),
    );
    expect(
      card.getByText('/home/owner/notes、~/Documents'),
    ).toBeInTheDocument();
  });

  it('folds a long tool list and opens it on request', async () => {
    const backend = new FakeBackend();
    backend.agents.push(USER_AGENT);
    const user = userEvent.setup();
    render(<AgentsSection />, backend);
    const card = within(
      await screen.findByRole('listitem', { name: 'reviewer' }),
    );
    expect(card.getByText('bash')).toBeInTheDocument();
    expect(card.queryByText('write')).toBeNull();
    await user.click(card.getByRole('button', { name: '还有 2 个' }));
    expect(card.getByText('write')).toBeInTheDocument();
    await user.click(card.getByRole('button', { name: '收起' }));
    expect(card.queryByText('write')).toBeNull();
  });

  it('says when a native agent has no resolved model', async () => {
    const backend = new FakeBackend();
    backend.agents = [{ ...USER_AGENT, resolved_model: null }];
    render(<AgentsSection />, backend);
    expect(
      await screen.findByText('现在解析不出来（模型配置出错时会这样）'),
    ).toBeInTheDocument();
  });

  it('tells where to change it, and has no edit controls', async () => {
    render(<AgentsSection />);
    expect(await screen.findByText(/这里只读。Agent/)).toBeInTheDocument();
    expect(
      screen.getByText(/agents\/\s*下的 Markdown 文件/),
    ).toBeInTheDocument();
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('shows an empty list', async () => {
    const backend = new FakeBackend();
    backend.agents = [];
    render(<AgentsSection />, backend);
    expect(
      await screen.findByText('服务里没有定义任何 Agent。'),
    ).toBeInTheDocument();
  });

  it('shows a failed read with a retry', async () => {
    const failing = new FakeBackend();
    // 连上时还会再读，所以让后面的读取一直失败；读到后重试成功由 shell-settings 测试覆盖。
    for (let i = 0; i < 50; i += 1)
      failing.failNext((request) => request.path === '/v1/agents', 'network');
    render(<AgentsSection />, failing);
    await waitFor(() => {
      expect(screen.getByText('读取Agent 列表失败。')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
    });
  });
});

describe('Model source page', () => {
  it('shows the source, the file, the primary and auxiliary model and the available models', async () => {
    render(<ModelsSection />);
    expect(await screen.findByText('模型文件')).toBeInTheDocument();
    expect(
      screen.getByText('/home/owner/.ello/models.json'),
    ).toBeInTheDocument();
    expect(screen.getAllByText('demo-model').length).toBeGreaterThanOrEqual(2);
    const list = screen.getByRole('list', { name: '可用模型' });
    const [first, second] = within(list).getAllByRole('listitem');
    expect(first).toHaveTextContent('Demo Model');
    expect(first).toHaveTextContent(
      '上下文 1M · 支持图片 · 推理档位 low / medium / high',
    );
    expect(second).toHaveTextContent(
      '上下文 128K · 不支持图片 · 推理档位 没有',
    );
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('puts the error on top and says what Ello does meanwhile', async () => {
    const backend = new FakeBackend();
    backend.modelSource = brokenModels();
    render(<ModelsSection />, backend);
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('模型配置出错');
    expect(alert).toHaveTextContent(
      '模型文件 /home/owner/.ello/models.json 不存在，或者内容不合法。',
    );
    expect(alert).toHaveTextContent('每个需要模型的任务都会以 A0004 失败');
    expect(alert).toHaveTextContent('下一次执行就会用上');
    expect(screen.getByText('出错时读不到模型列表。')).toBeInTheDocument();
  });

  it('shows the profiles of a config source with the model name sent upstream', async () => {
    const backend = new FakeBackend();
    const source: ModelSource = {
      source: 'config',
      path: '/home/owner/.ello/config.toml',
      ok: true,
      error: null,
      primary: 'flash',
      auxiliary: 'flash',
      models: [{ id: 'flash', name: 'flash', api_model: 'vendor/flash-1' }],
    };
    backend.modelSource = source;
    render(<ModelsSection />, backend);
    expect(await screen.findByText('配置里的模型配置')).toBeInTheDocument();
    expect(screen.getByText('vendor/flash-1')).toBeInTheDocument();
    expect(screen.getByText(/\[models\.profiles\.\*\]/)).toBeInTheDocument();
  });

  it('tells where to change it, and has no key input', async () => {
    render(<ModelsSection />);
    expect(
      await screen.findByText(
        /这里只读。模型文件是 \/home\/owner\/.ello\/models.json/,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole('textbox')).toBeNull();
    expect(screen.queryByLabelText(/key|密钥/i)).toBeNull();
  });

  it('shows a failed first read with a retry, and an unknown error as the shell wrote it', async () => {
    const failing = new FakeBackend();
    for (let i = 0; i < 50; i += 1)
      failing.failNext((request) => request.path === '/v1/models', 'network');
    const first = render(<ModelsSection />, failing);
    await waitFor(() => {
      expect(screen.getByText('读取模型配置失败。')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: '重试' })).toBeInTheDocument();
    });
    first.unmount();

    const odd = new FakeBackend();
    odd.modelSource = { ...brokenModels(), error: 'something odd' };
    render(<ModelsSection />, odd);
    expect(await screen.findByRole('alert')).toHaveTextContent('something odd');
  });

  it('shows an empty model list of a healthy source', async () => {
    const backend = new FakeBackend();
    backend.modelSource = { ...backend.modelSource, models: [] };
    render(<ModelsSection />, backend);
    expect(await screen.findByText('来源里没有列出模型。')).toBeInTheDocument();
  });
});

describe('Shell status page', () => {
  it('shows the facts of a healthy shell', async () => {
    const backend = new FakeBackend();
    backend.quietHours = { active: false, until: null };
    render(<StatusSection />, backend);
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
    expect(screen.getByText('0.3.0-fake')).toBeInTheDocument();
    expect(screen.getByText('Asia/Shanghai')).toBeInTheDocument();
    expect(screen.getByText('服务没有报告飞书渠道')).toBeInTheDocument();
    expect(
      screen.getByText('0 条待发送 · 0 条失败 · 0 条不确定'),
    ).toBeInTheDocument();
    expect(screen.getByText('现在不在免打扰时段')).toBeInTheDocument();
    expect(
      screen.getByText(/这里只读。时区、免打扰时段、飞书与 QQ 都在/),
    ).toBeInTheDocument();
  });

  it('does not show a missing approval count as 0', async () => {
    const backend = new FakeBackend();
    backend.approvalsSupported = false;
    render(<StatusSection />, backend);
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
    const label = screen.getByText('待审批');
    expect(label.nextElementSibling).toHaveTextContent(
      '当前服务版本不支持此功能',
    );
    expect(label.nextElementSibling).not.toHaveTextContent(/^0$/);
  });

  it('lists every reason of a degraded shell with what to do, and links each to its page', async () => {
    const backend = new FakeBackend();
    backend.modelSource = brokenModels();
    backend.feishu = { enabled: true, connected: false, error: '连接被拒绝' };
    const { id } = backend.createSession();
    backend.addOutbox({ session_id: id, status: 'uncertain' });
    backend.addOutbox({ session_id: id, status: 'dead' });
    backend.addOutbox({ session_id: id, status: 'dead' });
    const user = userEvent.setup();
    render(<StatusSection />, backend);

    const section = await screen.findByRole('region', { name: '异常项' });
    const items = within(section).getAllByRole('listitem');
    expect(items).toHaveLength(4);
    expect(items[0]).toHaveTextContent('模型配置出错');
    expect(items[0]).toHaveTextContent('去「模型配置」看出错的原因');
    expect(items[1]).toHaveTextContent(
      '飞书渠道启用了，但没有连上：连接被拒绝',
    );
    expect(items[2]).toHaveTextContent('1 条消息不确定是否送达');
    expect(items[2]).toHaveTextContent('请先在飞书中确认是否收到');
    expect(items[3]).toHaveTextContent('2 条消息发送失败');
    const [item0, item1, , item3] = items;
    if (!item0 || !item1 || !item3) throw new Error('missing status items');
    // 飞书那一条的目标就是这一页，不放按钮。
    expect(within(item1).queryByRole('button')).toBeNull();

    await user.click(within(item0).getByRole('button', { name: '去模型配置' }));
    expect(getUiState().settingsTab).toBe('models');

    getUiState().openSettings('status');
    await user.click(within(item3).getByRole('button', { name: '去主动消息' }));
    expect(location.hash).toBe('#/activity/messages');
    expect(getUiState().dialog).toBeNull();
  });

  it('says when the shell is not reachable', async () => {
    const backend = new FakeBackend();
    backend.mode = 'down';
    renderWithProviders(<StatusSection />, { shell: createTestShell(backend) });
    expect(
      await screen.findByText('现在没有连上服务，读不到它的状态。'),
    ).toBeInTheDocument();
  });

  it('shows the feishu states: not enabled, connected', async () => {
    const backend = new FakeBackend();
    backend.feishu = { enabled: false, connected: false, error: null };
    const off = render(<StatusSection />, backend);
    expect(await screen.findByText('没启用')).toBeInTheDocument();
    off.unmount();

    const on = new FakeBackend();
    on.feishu = { enabled: true, connected: true, error: null };
    render(<StatusSection />, on);
    expect(await screen.findByText('已连上')).toBeInTheDocument();
  });

  it('shows the qq states: not enabled, connected, and disconnected reason', async () => {
    const offBackend = new FakeBackend();
    offBackend.qq = { enabled: false, connected: false, error: null };
    const off = render(<StatusSection />, offBackend);
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
    expect(screen.getByText('QQ').nextElementSibling).toHaveTextContent(
      '没启用',
    );
    off.unmount();

    const onBackend = new FakeBackend();
    onBackend.qq = { enabled: true, connected: true, error: null };
    const on = render(<StatusSection />, onBackend);
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
    expect(screen.getByText('QQ').nextElementSibling).toHaveTextContent(
      '已连上',
    );
    on.unmount();

    const downBackend = new FakeBackend();
    downBackend.qq = {
      enabled: true,
      connected: false,
      error: 'reconnecting',
    };
    render(<StatusSection />, downBackend);
    const section = await screen.findByRole('region', { name: '异常项' });
    expect(section).toHaveTextContent('QQ 未连接');
    expect(section).toHaveTextContent(
      'QQ 渠道启用了，但没有连上：reconnecting',
    );
  });
});

describe('Settings dialog', () => {
  it('opens on the page asked for and switches pages from the list', async () => {
    const user = userEvent.setup();
    render(<SettingsDialog />);
    getUiState().openSettings('agents');
    expect(
      await screen.findByRole('tab', { name: 'Agent', selected: true }),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: '模型配置' }));
    expect(getUiState().settingsTab).toBe('models');
    expect(
      await screen.findByText(
        'Ello 当前的模型配置来源。同一时刻只有一处生效。',
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole('tab', { name: '服务状态' }));
    expect(await screen.findByText('一切正常')).toBeInTheDocument();
  });
});
