import { normalizeBaseUrl, type ApiTransport } from '../transport';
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
  CreatePairingCodeRequest,
  DeviceListResponse,
  DevicePatchRequest,
  DeviceView,
  HarnessId,
  HarnessInfo,
  HarnessListResponse,
  Health,
  HostListResponse,
  ObservabilityStatus,
  PairingCodeResponse,
  PairingExchangeRequest,
  PairingExchangeResponse,
  RunScoreRequest,
  RunScoreResponse,
  SkillDescriptor,
  SkillListResponse,
  StreamTicket,
  UsageQuery,
  UsageReport,
} from '../types';

export const HOST_HEALTHZ_TIMEOUT_MS = 1_500;

/** `/v1/usage` 可选扩展桶：按真实模型维度的用量与参考费用聚合（不修改生成的 `schema.d.ts`）。 */
export interface UsageByModelItem {
  model: string;
  harness?: string;
  run_count?: number;
  session_count?: number;
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
  total_tokens?: number;
  cost_usd_est?: number;
  cache_savings_usd_est?: number;
}

/** 对 `UsageReport` 的窄可选扩展类型，兼容支持 `by_model` 的新旧控制面版本。 */
export type UsageReportWithModels = UsageReport & {
  by_model?: UsageByModelItem[];
};

function looksLikeFilesystemRoot(raw: string): boolean {
  const trimmed = raw.trim();
  return (
    trimmed.startsWith('/') ||
    trimmed.startsWith('~') ||
    /^[A-Za-z]:[\\/]/.test(trimmed)
  );
}

/**
 * 并发轻探指定主机的免鉴权 `GET /healthz` 存活端点（默认 1.5s 超时）：
 * - 返回 `true` 表示主机在线且返回 2xx；
 * - 超时、断网、拒绝连接或非 2xx 均安全返回 `false`，绝不抛出未捕获异常。
 */
export async function probeHostHealthz(
  baseUrl: string,
  options: {
    timeoutMs?: number;
    signal?: AbortSignal;
    fetchFn?: typeof fetch;
  } = {},
): Promise<boolean> {
  const fetchImpl =
    options.fetchFn ??
    (typeof globalThis.fetch === 'function' ? globalThis.fetch : null);
  if (!fetchImpl) return false;
  if (options.signal?.aborted) return false;

  const timeoutMs = options.timeoutMs ?? HOST_HEALTHZ_TIMEOUT_MS;
  const controller = new AbortController();
  const onParentAbort = () => {
    controller.abort();
  };
  options.signal?.addEventListener('abort', onParentAbort, { once: true });
  const timer = setTimeout(() => {
    controller.abort();
  }, timeoutMs);

  try {
    const endpoint = `${normalizeBaseUrl(baseUrl)}/healthz`;
    const response = await fetchImpl(endpoint, {
      method: 'GET',
      cache: 'no-store',
      signal: controller.signal,
    });
    return response.ok;
  } catch {
    return false;
  } finally {
    clearTimeout(timer);
    options.signal?.removeEventListener('abort', onParentAbort);
  }
}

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
          body: harnessIds ? { harness_ids: harnessIds } : {},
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
        source?: SkillDescriptor['source'];
        bot_root?: string;
        project_root?: string;
        bot_id?: string;
        project_id?: string;
        q?: string;
      } = {},
      signal?: AbortSignal,
    ): Promise<SkillListResponse> => {
      const params = new URLSearchParams();
      if (query.harness_id) params.set('harness_id', query.harness_id);
      if (query.source) params.set('source', query.source);
      if (query.q) params.set('q', query.q);

      const botRoot =
        query.bot_root?.trim() ||
        (query.bot_id && looksLikeFilesystemRoot(query.bot_id)
          ? query.bot_id.trim()
          : '');
      if (botRoot) params.set('bot_root', botRoot);
      if (query.bot_id && !looksLikeFilesystemRoot(query.bot_id)) {
        params.set('bot_id', query.bot_id.trim());
      }

      const projectRoot =
        query.project_root?.trim() ||
        (query.project_id && looksLikeFilesystemRoot(query.project_id)
          ? query.project_id.trim()
          : '');
      if (projectRoot) params.set('project_root', projectRoot);
      if (query.project_id && !looksLikeFilesystemRoot(query.project_id)) {
        params.set('project_id', query.project_id.trim());
      }

      const qs = params.toString();
      return transport.requestJson<SkillListResponse>(
        'GET',
        `/v1/skills${qs ? `?${qs}` : ''}`,
        { signal },
      );
    },

    getUsage: (
      query: UsageQuery = {},
      signal?: AbortSignal,
    ): Promise<UsageReportWithModels> => {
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

    /** 查询全部已配对设备与执行节点清单（`GET /v1/devices`）。 */
    listDevices: (
      query: { include_revoked?: boolean } = {},
      signal?: AbortSignal,
    ): Promise<DeviceListResponse> => {
      return transport.requestJson<DeviceListResponse>(
        'GET',
        query.include_revoked
          ? '/v1/devices?include_revoked=true'
          : '/v1/devices',
        { signal },
      );
    },

    /** 重命名已配对设备（`PATCH /v1/devices/{device_id}`）。 */
    renameDevice: (
      deviceId: string,
      body: DevicePatchRequest,
      signal?: AbortSignal,
    ): Promise<DeviceView> => {
      return transport.unwrap(
        transport.client.PATCH('/v1/devices/{device_id}', {
          params: { path: { device_id: deviceId } },
          body,
          signal,
        }),
      );
    },

    /** 即时吊销指定设备并踢断其全部活跃连接（`DELETE /v1/devices/{device_id}`）。 */
    revokeDevice: (deviceId: string, signal?: AbortSignal): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/devices/{device_id}', {
          params: { path: { device_id: deviceId } },
          signal,
        }),
      );
    },

    /** 签发一次性短链接配对码（`POST /v1/pairing/codes`）。 */
    createPairingCode: (
      body: Partial<
        Pick<CreatePairingCodeRequest, 'transport_hint' | 'ttl_seconds'>
      > &
        Omit<CreatePairingCodeRequest, 'transport_hint' | 'ttl_seconds'>,
      signal?: AbortSignal,
    ): Promise<PairingCodeResponse> => {
      return transport.unwrap(
        transport.client.POST('/v1/pairing/codes', {
          body: {
            role: body.role,
            label: body.label ?? null,
            transport_hint: body.transport_hint ?? 'direct',
            ttl_seconds: body.ttl_seconds ?? 300,
          },
          signal,
        }),
      );
    },

    /** 作废尚未消费的一次性配对码（`DELETE /v1/pairing/codes/{pair_id}`）。 */
    revokePairingCode: (
      pairId: string,
      signal?: AbortSignal,
    ): Promise<void> => {
      return transport.unwrapVoid(
        transport.client.DELETE('/v1/pairing/codes/{pair_id}', {
          params: { path: { pair_id: pairId } },
          signal,
        }),
      );
    },

    /** 免旧 Bearer Token 换发设备 Token 与主脑 Ed25519 挑战签名（`POST /v1/pairing/exchange`）。 */
    exchangePairingCode: (
      body: PairingExchangeRequest,
      signal?: AbortSignal,
    ): Promise<PairingExchangeResponse> => {
      return transport.requestJson<PairingExchangeResponse>(
        'POST',
        '/v1/pairing/exchange',
        { body, signal, notifyUnauthorized: false },
      );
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
