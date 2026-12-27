package ai.ello.android.core.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlin.math.ceil

/**
 * Single field validation error inside an RFC 9457 [ApiProblemDetail] response
 * (`FieldError` in `docs/openapi.json` and `server/pkg/errno/errno.go`).
 */
@Serializable
data class ApiFieldError(
    val path: String,
    val reason: String,
    val message: String,
)

/**
 * Flat RFC 9457 (`application/problem+json`) error payload emitted by `server/pkg/errno`.
 *
 * All 35 control-plane `domain.reason` codes project into this structure. When an intermediary
 * proxy or non-JSON endpoint returns plain text or HTML, [parseOrFallback] synthesizes a safe
 * fallback [ApiProblemDetail] without throwing.
 */
@Serializable
data class ApiProblemDetail(
    val type: String = "urn:ello:error:common.internal_error",
    val title: String = "",
    val status: Int? = null,
    val detail: String = "",
    val instance: String? = null,
    val code: String = "",
    val origin: String = "system",
    val retryable: Boolean = false,
    @SerialName("retry_after_seconds") val retryAfterSeconds: Int? = null,
    val hint: String? = null,
    @SerialName("request_id") val requestId: String? = null,
    @SerialName("trace_id") val traceId: String? = null,
    val fields: List<ApiFieldError> = emptyList(),
    val details: Map<String, String> = emptyMap(),
) {
    companion object {
        /** Canonical 35 `domain.reason` error codes registered in `server/pkg/errno/catalog.go`. */
        val REGISTERED_ERROR_CODES: Set<String> = setOf(
            "common.invalid_request",
            "common.validation_error",
            "common.policy_blocked",
            "common.not_found",
            "common.method_not_allowed",
            "common.conflict",
            "common.revision_conflict",
            "common.resource_busy",
            "common.idempotency_conflict",
            "common.payload_too_large",
            "common.unsupported_media",
            "common.rate_limited",
            "common.upstream_rate_limited",
            "common.internal_error",
            "common.upstream_error",
            "common.service_unavailable",
            "common.timeout",
            "auth.unauthenticated",
            "auth.pairing_invalid",
            "auth.forbidden",
            "auth.host_token_required",
            "workspace.invalid_path",
            "workspace.path_forbidden",
            "workspace.git_error",
            "session.run_cancelled",
            "session.stop_unknown",
            "collab.already_resolved",
            "browser.driver_error",
            "connector.auth_error",
            "harness.auth_required",
            "harness.model_unavailable",
            "harness.policy_violation",
            "harness.context_overflow",
            "harness.execution_error",
            "host.unavailable",
        )

        /**
         * Parses an HTTP error response body as RFC 9457 [ApiProblemDetail], gracefully falling back
         * to non-RFC9457 JSON envelopes or plain-text bodies when proxies/gateways intervene.
         */
        fun parseOrFallback(
            statusCode: Int,
            rawBody: String,
            retryAfterHeaderSeconds: Int? = null,
        ): ApiProblemDetail {
            val trimmed = rawBody.trim()
            if (trimmed.startsWith("{")) {
                val decoded = runCatching {
                    ElloJson.decodeFromString(serializer(), trimmed)
                }.getOrNull()
                if (decoded != null && (decoded.code.isNotBlank() || decoded.detail.isNotBlank() || decoded.title.isNotBlank())) {
                    val effectiveRetry = resolveRetryAfter(decoded, retryAfterHeaderSeconds)
                    return decoded.copy(
                        status = decoded.status ?: statusCode,
                        retryAfterSeconds = effectiveRetry,
                    )
                }

                val genericObj = runCatching {
                    ElloJson.decodeFromString(JsonObject.serializer(), trimmed)
                }.getOrNull()
                if (genericObj != null) {
                    val nestedErr = genericObj["error"] as? JsonObject
                    val extractedCode = (genericObj["code"] as? JsonPrimitive)?.contentOrNull
                        ?: (nestedErr?.get("code") as? JsonPrimitive)?.contentOrNull
                        ?: ""
                    val extractedDetail = (genericObj["detail"] as? JsonPrimitive)?.contentOrNull
                        ?: (genericObj["message"] as? JsonPrimitive)?.contentOrNull
                        ?: (nestedErr?.get("message") as? JsonPrimitive)?.contentOrNull
                        ?: ""
                    val retryable = (genericObj["retryable"] as? JsonPrimitive)?.booleanOrNull
                        ?: isDefaultRetryableStatus(statusCode)
                    val headerRetry = retryAfterHeaderSeconds?.takeIf { it > 0 }
                    return ApiProblemDetail(
                        status = statusCode,
                        code = extractedCode,
                        detail = extractedDetail,
                        retryable = retryable,
                        retryAfterSeconds = headerRetry,
                    )
                }
            }

            return ApiProblemDetail(
                status = statusCode,
                detail = trimmed.take(240),
                retryable = isDefaultRetryableStatus(statusCode),
                retryAfterSeconds = retryAfterHeaderSeconds?.takeIf { it > 0 },
            )
        }

        private fun resolveRetryAfter(
            problem: ApiProblemDetail,
            headerSeconds: Int?,
        ): Int? {
            problem.retryAfterSeconds?.takeIf { it > 0 }?.let { return it }
            headerSeconds?.takeIf { it > 0 }?.let { return it }
            problem.details["retry_after_seconds"]?.trim()?.toIntOrNull()?.takeIf { it > 0 }?.let { return it }
            problem.details["retry_after_ms"]?.trim()?.toLongOrNull()?.takeIf { it > 0L }?.let { ms ->
                return ceil(ms / 1000.0).toInt().coerceAtLeast(1)
            }
            return null
        }

        private fun isDefaultRetryableStatus(statusCode: Int): Boolean =
            statusCode == 408 || statusCode == 429 || statusCode == 502 || statusCode == 503 || statusCode == 504
    }
}

/**
 * Semantic client state-machine classification of control-plane HTTP errors.
 *
 * Every branch provides clean user-facing Chinese copy free of raw HTTP status codes,
 * `domain.reason` tokens, or internal field names such as `args_hash`.
 */
sealed class ClassifiedApiError {
    abstract val userMessage: String

    /** `401` on an authenticated host call (`auth.unauthenticated`): isolate & disable only that host. */
    data class UnauthorizedHostRevoked(
        override val userMessage: String = "该主机的访问凭据已失效或已被撤销",
    ) : ClassifiedApiError()

    /** `401` on `/v1/pairing/exchange` (`auth.pairing_invalid`): pairing code expired or already used. */
    data class InvalidPairingCode(
        override val userMessage: String = "配对码无效、已过期或已被使用，请在桌面端重新生成",
    ) : ClassifiedApiError()

    /**
     * `409` when approval payload digest or base file revision changed (`common.revision_conflict`,
     * `expected_args_hash_mismatch`, `stored_payload_tampered`, or SOUL base SHA mismatch).
     *
     * Client MUST keep the card in place and prompt the user to refresh and re-confirm.
     */
    data class InboxParameterChanged(
        override val userMessage: String = "提案内容已更新，请核对最新内容后再确认",
    ) : ClassifiedApiError()

    /**
     * `409` when another client already resolved or cancelled the approval (`collab.already_resolved`).
     *
     * Client silently folds the card into a single-line receipt and advances the deck.
     */
    data class InboxAlreadyResolved(
        override val userMessage: String = "已在其他设备处理",
    ) : ClassifiedApiError()

    /**
     * `409` when an `Idempotency-Key` collided with different request parameters
     * (`common.idempotency_conflict`). Client regenerates a fresh idempotency key.
     */
    data class IdempotencyConflict(
        override val userMessage: String = "请求校验冲突，请重新确认提交",
    ) : ClassifiedApiError()

    /**
     * Transient error with `retryable == true` (429 / 502 / 503 / 504 / timeout / `common.resource_busy`).
     * Preserves [retryAfterSeconds] for bounded client backoff.
     */
    data class RetryableTransient(
        val retryAfterSeconds: Int?,
        override val userMessage: String,
    ) : ClassifiedApiError()

    /** Non-retryable 4xx validation, permission, or state rejection. */
    data class ClientRejected(
        val statusCode: Int,
        override val userMessage: String,
    ) : ClassifiedApiError()

    /** Non-retryable 5xx control-plane error (`common.internal_error`). */
    data class ServerFailure(
        val statusCode: Int,
        override val userMessage: String = "主机处理请求时遇到异常，请稍后重试",
    ) : ClassifiedApiError()
}

/**
 * Pure Kotlin classifier translating HTTP status codes + RFC 9457 [ApiProblemDetail] payloads
 * into actionable mobile state-machine transitions without leaking internal identifiers.
 */
object ApiErrorClassifier {
    private val parameterMismatchReasons = setOf(
        "expected_args_hash_mismatch",
        "stored_payload_tampered",
    )

    fun classify(
        statusCode: Int,
        rawBody: String,
        retryAfterHeaderSeconds: Int? = null,
        isPairingExchange: Boolean = false,
        isInboxOperation: Boolean = false,
    ): ClassifiedApiError {
        val problem = ApiProblemDetail.parseOrFallback(
            statusCode = statusCode,
            rawBody = rawBody,
            retryAfterHeaderSeconds = retryAfterHeaderSeconds,
        )
        return classify(
            statusCode = statusCode,
            problem = problem,
            isPairingExchange = isPairingExchange,
            isInboxOperation = isInboxOperation,
        )
    }

    fun classify(
        statusCode: Int,
        problem: ApiProblemDetail?,
        isPairingExchange: Boolean = false,
        isInboxOperation: Boolean = false,
    ): ClassifiedApiError {
        val effectiveStatus = problem?.status ?: statusCode
        val code = problem?.code?.trim()?.lowercase().orEmpty()
        val detailLower = problem?.detail?.trim()?.lowercase().orEmpty()
        val detailsMap = problem?.details.orEmpty()

        // 1) 401 Authentication / Pairing boundaries
        if (effectiveStatus == 401 || code == "auth.unauthenticated" || code == "auth.pairing_invalid") {
            return if (isPairingExchange || code == "auth.pairing_invalid") {
                ClassifiedApiError.InvalidPairingCode()
            } else {
                ClassifiedApiError.UnauthorizedHostRevoked()
            }
        }

        // 2) 409 Three-way conflict split
        if (
            effectiveStatus == 409 ||
            code == "collab.already_resolved" ||
            code == "common.idempotency_conflict" ||
            code == "common.revision_conflict"
        ) {
            if (code == "common.idempotency_conflict" || detailLower.contains("idempotency")) {
                return ClassifiedApiError.IdempotencyConflict()
            }

            if (
                code == "collab.already_resolved" ||
                detailLower.contains("already in terminal state") ||
                detailLower.contains("already resolved") ||
                detailLower.contains("has expired")
            ) {
                return ClassifiedApiError.InboxAlreadyResolved()
            }

            val reasonDetail = detailsMap["reason"]?.lowercase().orEmpty()
            val hasHashOrRevisionMismatch = code == "common.revision_conflict" ||
                reasonDetail in parameterMismatchReasons ||
                detailsMap.containsKey("expected_sha256") ||
                detailsMap.containsKey("expected_revision") ||
                detailLower.contains("args_hash") ||
                detailLower.contains("revision mismatch") ||
                detailLower.contains("changed since proposal") ||
                detailLower.contains("concurrent modification")

            if (hasHashOrRevisionMismatch || (isInboxOperation && code == "common.conflict")) {
                return ClassifiedApiError.InboxParameterChanged()
            }

            if (code == "common.resource_busy") {
                return ClassifiedApiError.RetryableTransient(
                    retryAfterSeconds = problem?.retryAfterSeconds,
                    userMessage = "目标资源正在执行其他任务，请稍后重试",
                )
            }

            if (code == "session.run_cancelled") {
                return ClassifiedApiError.ClientRejected(
                    statusCode = 409,
                    userMessage = "当前运行已取消",
                )
            }

            return if (isInboxOperation) {
                ClassifiedApiError.InboxParameterChanged()
            } else {
                ClassifiedApiError.ClientRejected(
                    statusCode = 409,
                    userMessage = "资源状态已变化，请刷新后重试",
                )
            }
        }

        // 3) Retryable transient errors (429 / 502 / 503 / 504 / timeout / upstream)
        val isRetryable = (problem?.retryable == true) ||
            effectiveStatus in setOf(408, 429, 502, 503, 504)
        if (isRetryable) {
            val retryAfter = problem?.retryAfterSeconds?.takeIf { it > 0 }
            val msg = when {
                effectiveStatus == 429 || code.endsWith("rate_limited") ->
                    if (retryAfter != null) "请求过于频繁，请在 ${retryAfter} 秒后重试" else "请求过于频繁，请稍后重试"
                code == "host.unavailable" -> "桌面执行主机当前离线，请确认主机在线后重试"
                code == "harness.model_unavailable" -> "当前模型服务暂时繁忙，请稍后重试"
                effectiveStatus == 504 || code == "common.timeout" -> "主机响应超时，请稍后重试"
                else -> "连接暂时不稳定，请稍后重试"
            }
            return ClassifiedApiError.RetryableTransient(
                retryAfterSeconds = retryAfter,
                userMessage = msg,
            )
        }

        // 4) Non-retryable 4xx errors
        if (effectiveStatus in 400..499) {
            val msg = when {
                code == "common.payload_too_large" || effectiveStatus == 413 -> "附件或消息体积超出限制"
                code == "common.unsupported_media" || effectiveStatus == 415 -> "不支持的文件或媒体格式"
                code == "common.not_found" || effectiveStatus == 404 -> "请求的目标已不存在，请刷新后查看"
                code == "auth.forbidden" || code == "auth.host_token_required" ||
                    code == "common.policy_blocked" || code == "workspace.path_forbidden" ||
                    effectiveStatus == 403 -> "当前设备无权执行此操作"
                code == "harness.context_overflow" -> "当前会话上下文已满，请开启新会话后继续"
                else -> "请求参数未通过校验，请刷新后重试"
            }
            return ClassifiedApiError.ClientRejected(statusCode = effectiveStatus, userMessage = msg)
        }

        // 5) Non-retryable 5xx errors
        val fiveXxMessage = when (code) {
            "connector.auth_error" -> "外部连接器授权已失效，请在桌面端重新连接"
            "harness.auth_required" -> "模型引擎尚未登录或密钥已失效，请在桌面端检查配置"
            else -> "主机处理请求时遇到异常，请稍后重试"
        }
        return ClassifiedApiError.ServerFailure(
            statusCode = effectiveStatus,
            userMessage = fiveXxMessage,
        )
    }
}
