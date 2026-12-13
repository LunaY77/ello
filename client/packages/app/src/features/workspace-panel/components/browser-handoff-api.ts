import { z } from 'zod';

import {
  ApiError,
  createIdempotencyKey,
  isAbort,
  NetworkError,
  normalizeBaseUrl,
  type Fetch,
} from '@/lib/api';

export type BrowserControlOwner = 'agent' | 'human';

export interface BrowserHandoffTabState {
  browser_tab_id: string;
  control_owner: BrowserControlOwner;
  control_epoch: number;
  handoff_active: boolean;
  handoff_inbox_item_id: string | null;
  url?: string;
  title?: string;
}

export interface BrowserHandoffTakeoverParams {
  browserTabId: string;
  expectedControlEpoch: number;
  reason?: string;
  note?: string;
  idempotencyKey?: string;
  signal?: AbortSignal;
}

export interface BrowserHandoffResumeParams {
  browserTabId: string;
  action: 'completed' | 'cancel';
  expectedControlEpoch?: number;
  note?: string;
  idempotencyKey?: string;
  signal?: AbortSignal;
}

export interface BrowserHandoffMutationResult {
  tab: BrowserHandoffTabState;
  conflicted: boolean;
  resolved_inbox_item_id?: string | null;
}

export interface BrowserHandoffApi {
  listTabs?: (signal?: AbortSignal) => Promise<BrowserHandoffTabState[]>;
  getTab: (
    browserTabId: string,
    signal?: AbortSignal,
  ) => Promise<BrowserHandoffTabState>;
  takeover: (
    params: BrowserHandoffTakeoverParams,
  ) => Promise<BrowserHandoffMutationResult>;
  resume: (
    params: BrowserHandoffResumeParams,
  ) => Promise<BrowserHandoffMutationResult>;
}

const BrowserTabStateSchema = z
  .object({
    browser_tab_id: z.string().min(1),
    control_owner: z.enum(['agent', 'human']).default('agent'),
    control_epoch: z.number().int().nonnegative().default(0),
    handoff_active: z.boolean().default(false),
    handoff_inbox_item_id: z.string().nullable().default(null),
    url: z.string().optional(),
    title: z.string().optional(),
  })
  .refine((val) => !('browser_page_id' in val), {
    message: 'browser_page_id is forbidden; use browser_tab_id',
  });

const HandoffMutationEnvelopeSchema = z.object({
  tab: BrowserTabStateSchema,
  resolved_inbox_item_id: z.string().nullable().optional(),
});

function parseTabState(raw: unknown): BrowserHandoffTabState {
  if (raw && typeof raw === 'object' && 'browser_page_id' in raw) {
    throw new Error('Forbidden field browser_page_id in browser tab response');
  }
  const parsed = BrowserTabStateSchema.parse(raw);
  return {
    browser_tab_id: parsed.browser_tab_id,
    control_owner: parsed.control_owner,
    control_epoch: parsed.control_epoch,
    handoff_active: parsed.handoff_active,
    handoff_inbox_item_id: parsed.handoff_inbox_item_id,
    ...(parsed.url !== undefined ? { url: parsed.url } : {}),
    ...(parsed.title !== undefined ? { title: parsed.title } : {}),
  };
}

function parseMutationEnvelope(raw: unknown): {
  tab: BrowserHandoffTabState;
  resolved_inbox_item_id?: string | null;
} {
  if (raw && typeof raw === 'object' && 'tab' in raw) {
    const parsed = HandoffMutationEnvelopeSchema.parse(raw);
    return {
      tab: parseTabState(parsed.tab),
      ...(parsed.resolved_inbox_item_id !== undefined
        ? { resolved_inbox_item_id: parsed.resolved_inbox_item_id }
        : {}),
    };
  }
  return { tab: parseTabState(raw) };
}

const ApiErrorEnvelopeSchema = z.object({
  error: z.object({
    code: z.string(),
    message: z.string().optional(),
    retryable: z.boolean().optional(),
    details: z.unknown().optional(),
  }),
});

async function apiErrorFromResponse(
  response: Response,
  signal?: AbortSignal,
): Promise<ApiError> {
  if (signal?.aborted) {
    throw new DOMException('Aborted', 'AbortError');
  }
  let raw: unknown = null;
  if (!response.bodyUsed) {
    try {
      raw = await response.json();
    } catch (error) {
      if (signal?.aborted || isAbort(error)) throw error;
    }
  }
  const parsed = ApiErrorEnvelopeSchema.safeParse(raw);
  if (parsed.success) {
    const { code, message, details, retryable } = parsed.data.error;
    return new ApiError(
      response.status,
      code,
      message ?? response.statusText,
      details,
      retryable ?? response.status === 409,
    );
  }
  return new ApiError(
    response.status,
    response.status === 409 ? 'CONFLICT' : 'HTTP_ERROR',
    response.statusText || `HTTP ${response.status}`,
    undefined,
    response.status === 409 || response.status === 503,
  );
}

export interface CreateBrowserHandoffApiOptions {
  baseUrl: string;
  getToken: () => Promise<string | null>;
  fetchImpl?: Fetch;
}

/**
 * 局部浏览器人工接管 API 封装（对接 BE-Wave 1 `POST /v1/browser/tabs/{browser_tab_id}/handoff/takeover`
 * 与 `/handoff/resume`，携带 `expected_control_epoch` 与 `Idempotency-Key`，遇 `409` 自动刷新同步）。
 */
export function createBrowserHandoffApi({
  baseUrl,
  getToken,
  fetchImpl = fetch,
}: CreateBrowserHandoffApiOptions): BrowserHandoffApi {
  const rootUrl = normalizeBaseUrl(baseUrl);
  const resolvedFetch: Fetch =
    fetchImpl === fetch ? fetch.bind(globalThis) : fetchImpl;

  const requestJson = async (
    path: string,
    init: {
      method: 'GET' | 'POST';
      body?: Record<string, unknown>;
      idempotencyKey?: string;
      signal?: AbortSignal;
    },
  ): Promise<Response> => {
    const token = await getToken();
    const headers = new Headers();
    headers.set('Accept', 'application/json');
    if (token) {
      headers.set('Authorization', `Bearer ${token}`);
    }
    if (init.idempotencyKey) {
      headers.set('Idempotency-Key', init.idempotencyKey);
    }
    let bodyText: string | undefined;
    if (init.body !== undefined) {
      headers.set('Content-Type', 'application/json');
      bodyText = JSON.stringify(init.body);
    }

    try {
      return await resolvedFetch(`${rootUrl}${path}`, {
        method: init.method,
        headers,
        body: bodyText,
        signal: init.signal,
      });
    } catch (error) {
      if (isAbort(error)) throw error;
      throw new NetworkError(
        error instanceof Error ? error.message : String(error),
        { cause: error },
      );
    }
  };

  const listTabs = async (
    signal?: AbortSignal,
  ): Promise<BrowserHandoffTabState[]> => {
    const response = await requestJson('/v1/browser/tabs', {
      method: 'GET',
      signal,
    });
    if (!response.ok) {
      throw await apiErrorFromResponse(response, signal);
    }
    const raw: unknown = await response.json();
    const parsed = z.object({ items: z.array(z.unknown()) }).safeParse(raw);
    if (!parsed.success) return [];
    return parsed.data.items.map((entry) => parseTabState(entry));
  };

  const getTab = async (
    browserTabId: string,
    signal?: AbortSignal,
  ): Promise<BrowserHandoffTabState> => {
    const response = await requestJson(
      `/v1/browser/tabs/${encodeURIComponent(browserTabId)}`,
      { method: 'GET', signal },
    );
    if (!response.ok) {
      throw await apiErrorFromResponse(response, signal);
    }
    return parseTabState(await response.json());
  };

  const takeover = async (
    params: BrowserHandoffTakeoverParams,
  ): Promise<BrowserHandoffMutationResult> => {
    const idempotencyKey = params.idempotencyKey ?? createIdempotencyKey();
    const payload: Record<string, unknown> = {
      ...(params.reason ? { reason: params.reason } : {}),
      ...(params.note ? { note: params.note } : {}),
    };
    const response = await requestJson(
      `/v1/browser/tabs/${encodeURIComponent(params.browserTabId)}/handoff/takeover`,
      {
        method: 'POST',
        body: payload,
        idempotencyKey,
        signal: params.signal,
      },
    );
    if (response.status === 409) {
      const latest = await getTab(params.browserTabId, params.signal);
      return { tab: latest, conflicted: true };
    }
    if (!response.ok) {
      throw await apiErrorFromResponse(response, params.signal);
    }
    const envelope = parseMutationEnvelope(await response.json());
    return {
      tab: envelope.tab,
      conflicted: false,
    };
  };

  const resume = async (
    params: BrowserHandoffResumeParams,
  ): Promise<BrowserHandoffMutationResult> => {
    const idempotencyKey = params.idempotencyKey ?? createIdempotencyKey();
    const payload: Record<string, unknown> = {
      action: params.action,
      decided_via: 'app',
      ...(params.note ? { note: params.note } : {}),
    };
    const response = await requestJson(
      `/v1/browser/tabs/${encodeURIComponent(params.browserTabId)}/handoff/resume`,
      {
        method: 'POST',
        body: payload,
        idempotencyKey,
        signal: params.signal,
      },
    );
    if (response.status === 409) {
      const latest = await getTab(params.browserTabId, params.signal);
      return { tab: latest, conflicted: true };
    }
    if (!response.ok) {
      throw await apiErrorFromResponse(response, params.signal);
    }
    const envelope = parseMutationEnvelope(await response.json());
    return {
      tab: envelope.tab,
      conflicted: false,
      ...(envelope.resolved_inbox_item_id !== undefined
        ? { resolved_inbox_item_id: envelope.resolved_inbox_item_id }
        : {}),
    };
  };

  return { listTabs, getTab, takeover, resume };
}
