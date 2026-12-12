import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ResumeBanner } from './ResumeBanner';

const meta = {
  title: 'Session/ResumeBanner',
  component: ResumeBanner,
  args: {
    kind: 'interrupted',
    reason: '服务重启时中断了上一轮工具执行，所有已落盘步骤均已保留。',
    onResume: fn(),
  },
  decorators: [(Story) => <div className="w-[720px] py-4">{Story()}</div>],
} satisfies Meta<typeof ResumeBanner>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 默认态：中断后提供一键 ▶ Resume 恢复按钮（D12）。 */
export const Default: Story = {};

/** 模型不可用态：`MODEL_UNAVAILABLE` 带备选模型切换器与跨 Harness 交接提示。 */
export const ModelUnavailable: Story = {
  args: {
    kind: 'model_unavailable',
    reason: null,
    unavailableModel: 'Gemini 4 Hydrogen',
    currentHarness: 'Antigravity',
    fallbackModels: [
      { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
      { model: 'GPT-5.5 Codex', harness: 'Codex' },
      { model: 'Gemini 4 Flash', harness: 'Antigravity' },
    ],
  },
};

/** 未登录拦截态（折叠）：`-32000 / HARNESS_AUTH_REQUIRED` 展示一键展开 Google 登录按钮。 */
export const AuthRequired: Story = {
  args: {
    kind: 'auth_required',
    reason: 'Antigravity 返回 -32000：当前 Google 凭证未登录或已失效。',
    currentHarness: 'Antigravity',
  },
};

/** 未登录拦截态（展开登录卡）：就地渲染 `<AgySignInCard />` 等待浏览器授权或粘贴授权码。 */
export const AuthRequiredExpanded: Story = {
  args: {
    kind: 'auth_required',
    reason: null,
    currentHarness: 'Antigravity',
    authExpandedDefault: true,
    authNowMsOverride: Date.parse('2026-12-12T10:00:00.000Z'),
    authFlowOverride: {
      flow_id: 'agy_login_banner_story',
      intent: 'sign_in',
      phase: 'waiting',
      url: 'https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=story123',
      opens_host_browser: true,
      expires_at: '2026-12-12T10:04:42.000Z',
      error: null,
    },
  },
};

/** 未登录拦截态（登录完成）：提供一键「重试上一条消息」。 */
export const AuthRequiredReadyToRetry: Story = {
  args: {
    kind: 'auth_required',
    reason: null,
    currentHarness: 'Antigravity',
    authSignedInDefault: true,
  },
};

/** 空态 / 已恢复态：运行状态正常。 */
export const Empty: Story = {
  args: {
    kind: 'resolved',
  },
};

/** 加载态：正在提交恢复请求。 */
export const Loading: Story = {
  args: {
    kind: 'interrupted',
    resuming: true,
  },
};

/** 错误态：恢复调用失败并展示明确报错原因。 */
export const ErrorState: Story = {
  args: {
    kind: 'model_unavailable',
    reason: null,
    unavailableModel: 'Claude Opus 5.5',
    currentHarness: 'Claude Code',
    error: '备选模型配额也已触发限流（429），请更换模型或稍后重试。',
  },
};

/** 溢出与边界态：窄宽视口下超长模型名与详细报错信息不撑破布局。 */
export const Overflow: Story = {
  args: {
    kind: 'model_unavailable',
    unavailableModel:
      'routing-group/very-long-enterprise-provider-claude-opus-5-5-extended-context-1m',
    currentHarness: 'Claude Code',
    reason:
      '上游网关返回 MODEL_UNAVAILABLE：当前路由组所有节点均处于维护窗口，建议切换至备选模型在当前会话内通过显式交接段继续。',
    fallbackModels: [
      {
        model: 'enterprise-fallback-gpt-5-5-codex-high-throughput-cluster',
        harness: 'Codex',
      },
      { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
    ],
  },
  decorators: [(Story) => <div className="w-[380px] py-4">{Story()}</div>],
};
