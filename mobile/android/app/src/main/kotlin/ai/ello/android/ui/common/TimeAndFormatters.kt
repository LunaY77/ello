package ai.ello.android.ui.common

import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxState
import ai.ello.android.core.model.WorkItemStatus
import kotlinx.serialization.json.JsonObject
import java.time.DayOfWeek
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

/** Display category of a WorkItem shared artifact for icon & viewer routing. */
enum class ArtifactDisplayKind {
    MARKDOWN,
    IMAGE,
    ATTACHMENT,
}

/** Shared pure formatters and mappers across primary tabs, task detail, and chat stream. */
object ElloUiFormatters {
    private val timeFormatter: DateTimeFormatter = DateTimeFormatter.ofPattern("HH:mm", Locale.US)
    private val dateFormatter: DateTimeFormatter = DateTimeFormatter.ofPattern("MM/dd", Locale.US)

    /** Parses ISO-8601 instant strings into compact Chinese relative labels (`刚刚`, `4 分钟前`, `14:05`, `昨天`, `周三`). */
    fun formatRelativeTime(
        rawTimestamp: String?,
        now: Instant = Instant.now(),
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): String {
        val trimmed = rawTimestamp?.trim().orEmpty()
        if (trimmed.isEmpty()) return ""
        val parsed = parseInstantOrNull(trimmed) ?: return trimmed
        val duration = Duration.between(parsed, now)
        val seconds = duration.seconds
        if (seconds < 60L) return "刚刚"
        if (seconds < 3_600L) {
            val minutes = (seconds / 60L).coerceAtLeast(1L)
            return "$minutes 分钟前"
        }

        val targetZoned = parsed.atZone(zoneId)
        val nowZoned = now.atZone(zoneId)
        val targetDate: LocalDate = targetZoned.toLocalDate()
        val today: LocalDate = nowZoned.toLocalDate()
        val dayDiff = java.time.temporal.ChronoUnit.DAYS.between(targetDate, today)

        return when {
            dayDiff == 0L -> timeFormatter.format(targetZoned)
            dayDiff == 1L -> "昨天"
            dayDiff in 2L..6L -> chineseWeekday(targetDate.dayOfWeek)
            else -> dateFormatter.format(targetZoned)
        }
    }

    /** Formats a byte size into compact `tnum`-friendly units (`24 KB`, `1.4 MB`). */
    fun formatFileSize(sizeBytes: Long): String {
        if (sizeBytes <= 0L) return "0 B"
        return when {
            sizeBytes < 1_024L -> "$sizeBytes B"
            sizeBytes < 1_024L * 1_024L -> "${(sizeBytes / 1_024L).coerceAtLeast(1L)} KB"
            else -> String.format(Locale.US, "%.1f MB", sizeBytes / (1_024.0 * 1_024.0))
        }
    }

    /** Classifies an artifact by MIME type and filename extension. */
    fun classifyArtifact(contentType: String, filename: String): ArtifactDisplayKind {
        val mime = contentType.trim().lowercase(Locale.ROOT)
        val ext = filename.substringAfterLast('.', "").trim().lowercase(Locale.ROOT)
        return when {
            mime.startsWith("image/") || ext in setOf("png", "jpg", "jpeg", "webp", "gif") ->
                ArtifactDisplayKind.IMAGE

            mime == "text/markdown" || mime == "text/x-markdown" || ext in setOf("md", "markdown") ->
                ArtifactDisplayKind.MARKDOWN

            else -> ArtifactDisplayKind.ATTACHMENT
        }
    }

    /** Human-readable Chinese label for a WorkItem lifecycle status. */
    fun workItemStatusLabel(status: WorkItemStatus): String = when (status) {
        WorkItemStatus.PLANNED -> "已规划"
        WorkItemStatus.IN_PROGRESS -> "进行中"
        WorkItemStatus.NEEDS_YOU -> "待拍板"
        WorkItemStatus.WAITING -> "等待中"
        WorkItemStatus.DONE -> "已完成"
        WorkItemStatus.CANCELLED -> "已取消"
        WorkItemStatus.UNKNOWN -> "未知状态"
    }

    /** Builds the calm single-line offline banner copy from [CalmConnectionState.OfflineCached]. */
    fun offlineBannerMessage(state: CalmConnectionState.OfflineCached): String {
        val synced = state.lastSyncedLabel
        return if (!synced.isNullOrBlank()) {
            "已离线 · 显示缓存于 $synced"
        } else {
            "已离线 · 显示本地缓存"
        }
    }

    /** Safely decodes a cached [InboxItemEntity] into an [InboxItemView] with unknown-enum safety. */
    fun InboxItemEntity.toViewOrNull(): InboxItemView? = runCatching {
        val kindEnum = ElloJson.decodeFromString(InboxKind.serializer(), "\"$kind\"")
        val stateEnum = ElloJson.decodeFromString(InboxState.serializer(), "\"$state\"")
        val payloadObj = ElloJson.decodeFromString(JsonObject.serializer(), payloadJson)
        InboxItemView(
            id = id,
            kind = kindEnum,
            state = stateEnum,
            botId = botId,
            title = title,
            summary = summary,
            payload = payloadObj,
            revision = revision,
            createdAt = createdAt,
            argsHash = argsHash,
            sessionId = sessionId,
            expiresAt = expiresAt,
        )
    }.getOrNull()

    private fun parseInstantOrNull(raw: String): Instant? =
        runCatching { Instant.parse(raw) }.getOrNull()
            ?: runCatching { OffsetDateTime.parse(raw).toInstant() }.getOrNull()

    private fun chineseWeekday(day: DayOfWeek): String = when (day) {
        DayOfWeek.MONDAY -> "周一"
        DayOfWeek.TUESDAY -> "周二"
        DayOfWeek.WEDNESDAY -> "周三"
        DayOfWeek.THURSDAY -> "周四"
        DayOfWeek.FRIDAY -> "周五"
        DayOfWeek.SATURDAY -> "周六"
        DayOfWeek.SUNDAY -> "周日"
    }
}
