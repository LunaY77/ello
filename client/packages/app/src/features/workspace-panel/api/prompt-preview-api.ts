import type { ApiClient } from '@/lib/api';

/** 提示词分层类别（严格对齐后端单 #289 冻结契约）。 */
export type PromptPreviewLayerCategory =
  | 'host_runtime'
  | 'tools'
  | 'global_rules'
  | 'soul'
  | 'memory'
  | 'core_rules'
  | 'first_run'
  | 'skill_pointer';

/** 支持原地写回的权威文档目标标识。 */
export type PromptPreviewEditTarget =
  '' | 'global_rules' | 'bot_soul' | 'bot_memory';

/** 单层结构化提示词快照。 */
export interface PromptPreviewLayer {
  id: string;
  category: PromptPreviewLayerCategory;
  /** 自然中文层名或真实文件名（如 `SOUL.md` / `MEMORY.md`），绝不含 `host://` 假路径。 */
  label: string;
  /** 文件名类标签启用等宽字体（如 `SOUL.md` / `MEMORY.md`）。 */
  monospace_label?: boolean;
  editable: boolean;
  edit_target?: PromptPreviewEditTarget;
  /** 写回乐观锁强 ETag（16 位 hex SHA-256 或 Mock 确定性 ETag）。 */
  etag?: string;
  tokens: number;
  /** 预览阶段因预算截断的行数（仅展示用途；编辑时必须重拉权威原文）。 */
  truncated_lines?: number;
  content: string;
}

/** 提示词分层透视响应（`GET /v1/sessions/{id}/prompt-preview` 与 `GET /v1/bots/{id}/prompt-preview`）。 */
export interface PromptPreviewResponse {
  bot_id: string;
  session_id?: string;
  harness_id: string;
  engine_channel: string;
  /** 引擎注入通道纯文本标签（如 `AGY · 首轮附注`、`Native · system`）。 */
  channel_label: string;
  total_prompt_tokens: number;
  layers: PromptPreviewLayer[];
}

/** 全局规则文档（`$ELLO_HOME/RULES.md`）。 */
export interface GlobalRulesDocument {
  content: string;
  etag: string;
  exists: boolean;
  updated_at: string;
}

/** Bot 权威记忆索引文档（`MEMORY.md`）。 */
export interface BotMemoryIndexDocument {
  bot_id: string;
  content: string;
  etag: string;
  updated_at: string;
}

/** 写回权威文档的乐观锁载荷。 */
export interface PutPromptDocumentInput {
  content: string;
  expected_etag: string;
}

/** 权威文档统一读写结果（用于原地编辑防截断覆盖闭环）。 */
export interface AuthoritativePromptDocument {
  content: string;
  etag: string;
  updated_at?: string;
  exists?: boolean;
}

/** 读取指定会话的真实提示词分层透视。 */
export function getSessionPromptPreview(
  api: ApiClient,
  sessionId: string,
  signal?: AbortSignal,
): Promise<PromptPreviewResponse> {
  return api.requestJson<PromptPreviewResponse>(
    'GET',
    `/v1/sessions/${encodeURIComponent(sessionId)}/prompt-preview`,
    { signal },
  );
}

/** 读取指定 Bot 无活跃会话时的默认提示词分层透视。 */
export function getBotPromptPreview(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<PromptPreviewResponse> {
  return api.requestJson<PromptPreviewResponse>(
    'GET',
    `/v1/bots/${encodeURIComponent(botId)}/prompt-preview`,
    { signal },
  );
}

/** 读取全局规则原文与强 ETag（`GET /v1/settings/global-rules`）。 */
export function getGlobalRules(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<GlobalRulesDocument> {
  return api.requestJson<GlobalRulesDocument>(
    'GET',
    '/v1/settings/global-rules',
    { signal },
  );
}

/** 带 `expected_etag` 乐观锁更新或首次创建全局规则（`PUT /v1/settings/global-rules`）。 */
export function putGlobalRules(
  api: ApiClient,
  body: PutPromptDocumentInput,
  signal?: AbortSignal,
): Promise<GlobalRulesDocument> {
  return api.requestJson<GlobalRulesDocument>(
    'PUT',
    '/v1/settings/global-rules',
    { body, signal },
  );
}

/** 读取 Bot 权威 `MEMORY.md` 原文与强 ETag（`GET /v1/bots/{bot_id}/memory-index`）。 */
export function getBotMemoryIndex(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<BotMemoryIndexDocument> {
  return api.requestJson<BotMemoryIndexDocument>(
    'GET',
    `/v1/bots/${encodeURIComponent(botId)}/memory-index`,
    { signal },
  );
}

/** 带 `expected_etag` 乐观锁更新 Bot 权威 `MEMORY.md`（`PUT /v1/bots/{bot_id}/memory-index`）。 */
export function putBotMemoryIndex(
  api: ApiClient,
  botId: string,
  body: PutPromptDocumentInput,
  signal?: AbortSignal,
): Promise<BotMemoryIndexDocument> {
  return api.requestJson<BotMemoryIndexDocument>(
    'PUT',
    `/v1/bots/${encodeURIComponent(botId)}/memory-index`,
    { body, signal },
  );
}

/**
 * 防截断覆盖安全不变量：进入原地编辑前必须拉取对应权威文档接口的完整未截断原文与最新 ETag，
 * 绝不把预览接口可能截断或带围栏的文本写回磁盘。
 */
export async function fetchAuthoritativeLayerDocument(
  api: ApiClient,
  editTarget: Exclude<PromptPreviewEditTarget, ''>,
  botId: string,
  signal?: AbortSignal,
): Promise<AuthoritativePromptDocument> {
  switch (editTarget) {
    case 'bot_soul': {
      const doc = await api.getBotSoul(botId, signal);
      return {
        content: doc.content,
        etag: doc.etag,
        updated_at: doc.updated_at,
      };
    }
    case 'bot_memory': {
      const doc = await getBotMemoryIndex(api, botId, signal);
      return {
        content: doc.content,
        etag: doc.etag,
        updated_at: doc.updated_at,
      };
    }
    case 'global_rules': {
      const doc = await getGlobalRules(api, signal);
      return {
        content: doc.content,
        etag: doc.etag,
        exists: doc.exists,
        updated_at: doc.updated_at,
      };
    }
  }
}

/** 将原地编辑结果带 `expected_etag` 写回对应权威文档接口。 */
export async function saveAuthoritativeLayerDocument(
  api: ApiClient,
  editTarget: Exclude<PromptPreviewEditTarget, ''>,
  botId: string,
  payload: PutPromptDocumentInput,
  signal?: AbortSignal,
): Promise<AuthoritativePromptDocument> {
  switch (editTarget) {
    case 'bot_soul': {
      const doc = await api.putBotSoul(botId, payload, signal);
      return {
        content: doc.content,
        etag: doc.etag,
        updated_at: doc.updated_at,
      };
    }
    case 'bot_memory': {
      const doc = await putBotMemoryIndex(api, botId, payload, signal);
      return {
        content: doc.content,
        etag: doc.etag,
        updated_at: doc.updated_at,
      };
    }
    case 'global_rules': {
      const doc = await putGlobalRules(api, payload, signal);
      return {
        content: doc.content,
        etag: doc.etag,
        exists: doc.exists,
        updated_at: doc.updated_at,
      };
    }
  }
}
