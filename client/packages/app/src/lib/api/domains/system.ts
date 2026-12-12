import type { ApiTransport } from '../transport';
import type {
  AgyAuthCancelRequest,
  AgyAuthCompleteRequest,
  AgyAuthFlowStatus,
  AgyAuthLoginRequest,
  AgyAuthStatusResponse,
  AgyQuotaSnapshot,
  AppSettings,
  AppSettingsPatch,
  Bootstrap,
  ChangeEventsResponse,
  HarnessId,
  HarnessInfo,
  HarnessListResponse,
  Health,
  HostListResponse,
  ObservabilityStatus,
  RunScoreRequest,
  RunScoreResponse,
  SkillListResponse,
  StreamTicket,
  UsageQuery,
  UsageReport,
} from '../types';

/**
 * 系统引导、健康检查、全局设置、引擎探针、技能目录、用量、可观测性与增量变更接口。
 */
export function createSystemApi(transport: ApiTransport) {
  return {
    health: (signal?: AbortSignal): Promise<Health> => {
      return transport.unwrap(transport.client.GET('/v1/health', { signal }));
    },

    bootstrap: (signal?: AbortSignal): Promise<Bootstrap> => {
      return transport.unwrap(
        transport.client.GET('/v1/bootstrap', { signal }),
      );
    },

    issueStreamTicket: (signal?: AbortSignal): Promise<StreamTicket> => {
      return transport.unwrap(
        transport.client.POST('/v1/auth/stream-ticket', { signal }),
      );
    },

    getSettings: (signal?: AbortSignal): Promise<AppSettings> => {
      return transport.unwrap(transport.client.GET('/v1/settings', { signal }));
    },

    patchSettings: (
      body: AppSettingsPatch,
      signal?: AbortSignal,
    ): Promise<AppSettings> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/settings', { body, signal }),
      );
    },

    listHarnesses: (
      query: { refresh?: boolean } = {},
      signal?: AbortSignal,
    ): Promise<HarnessListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/harnesses', { params: { query }, signal }),
      );
    },

    probeHarnesses: (
      harnessIds?: HarnessId[],
      signal?: AbortSignal,
    ): Promise<HarnessListResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/harnesses/probe', {
          body: { harness_ids: harnessIds ?? null },
          signal,
        }),
      );
    },

    /** 启动官方 `agy acp --login` 客户端内 Google 登录流（`POST /v1/harnesses/agy/auth/login`）。 */
    startAgyAuthLogin: (
      body: AgyAuthLoginRequest = { intent: 'sign_in' },
      signal?: AbortSignal,
    ): Promise<AgyAuthFlowStatus> => {
      return transport.unwrap(
        transport.client.POST('/v1/harnesses/agy/auth/login', {
          body,
          signal,
        }),
      );
    },

    /** 查询 Antigravity 当前登录态与进行中登录流（`GET /v1/harnesses/agy/auth/status`）。 */
    getAgyAuthStatus: (
      signal?: AbortSignal,
    ): Promise<AgyAuthStatusResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/harnesses/agy/auth/status', { signal }),
      );
    },

    /** 校验并回填浏览器 Google OAuth 授权码或回调链接（`POST /v1/harnesses/agy/auth/complete`）。 */
    completeAgyAuthLogin: (
      body: AgyAuthCompleteRequest,
      signal?: AbortSignal,
    ): Promise<AgyAuthFlowStatus> => {
      return transport.unwrap(
        transport.client.POST('/v1/harnesses/agy/auth/complete', {
          body,
          signal,
        }),
      );
    },

    /** 取消当前 `agy acp --login` 登录流并终止子进程（`POST /v1/harnesses/agy/auth/cancel`）。 */
    cancelAgyAuthLogin: (
      body: AgyAuthCancelRequest,
      signal?: AbortSignal,
    ): Promise<AgyAuthFlowStatus | null> => {
      return transport.unwrap(
        transport.client.POST('/v1/harnesses/agy/auth/cancel', {
          body,
          signal,
        }),
      );
    },

    /** 显式复位 `AgyCircuitBreaker` 并立即强制重新探测（`POST /v1/harnesses/agy/circuit-breaker/reset`）。 */
    resetAgyCircuitBreaker: (signal?: AbortSignal): Promise<HarnessInfo> => {
      return transport.unwrap(
        transport.client.POST('/v1/harnesses/agy/circuit-breaker/reset', {
          signal,
        }),
      );
    },

    /** 获取 Antigravity 实时分组额度快照（`GET /v1/harnesses/agy/quota`）。 */
    getAgyQuota: (signal?: AbortSignal): Promise<AgyQuotaSnapshot> => {
      return transport.unwrap(
        transport.client.GET('/v1/harnesses/agy/quota', { signal }),
      );
    },

    /** 手动触发一次 Antigravity 额度强制刷新（`POST /v1/harnesses/agy/quota/refresh`）。 */
    refreshAgyQuota: (signal?: AbortSignal): Promise<AgyQuotaSnapshot> => {
      return transport.unwrap(
        transport.client.POST('/v1/harnesses/agy/quota/refresh', { signal }),
      );
    },

    listSkills: (
      query: {
        harness_id?: HarnessId;
        bot_id?: string;
        project_id?: string;
        q?: string;
      } = {},
      signal?: AbortSignal,
    ): Promise<SkillListResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/skills', { params: { query }, signal }),
      );
    },

    getUsage: (
      query: UsageQuery = {},
      signal?: AbortSignal,
    ): Promise<UsageReport> => {
      return transport.unwrap(
        transport.client.GET('/v1/usage', { params: { query }, signal }),
      );
    },

    getObservabilityStatus: (
      signal?: AbortSignal,
    ): Promise<ObservabilityStatus> => {
      return transport.unwrap(
        transport.client.GET('/v1/observability/status', { signal }),
      );
    },

    scoreRun: (
      runId: string,
      body: RunScoreRequest,
      signal?: AbortSignal,
    ): Promise<RunScoreResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/runs/{run_id}/score', {
          params: { path: { run_id: runId } },
          body,
          signal,
        }),
      );
    },

    listHosts: (signal?: AbortSignal): Promise<HostListResponse> => {
      return transport.unwrap(transport.client.GET('/v1/hosts', { signal }));
    },

    listChanges: (
      query: { after?: number; limit?: number } = {},
      signal?: AbortSignal,
    ): Promise<ChangeEventsResponse> => {
      return transport.unwrap(
        transport.client.GET('/v1/events/changes', {
          params: { query },
          signal,
        }),
      );
    },
  };
}

export type SystemApi = ReturnType<typeof createSystemApi>;
