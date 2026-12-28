package ai.ello.android.data

import ai.ello.android.core.database.WorkItemArtifactEntity
import ai.ello.android.core.database.WorkItemDao
import ai.ello.android.core.database.WorkItemDetailCacheEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.AddWorkItemCommentRequest
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.UploadWorkItemAttachmentRequest
import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemAttachmentView
import ai.ello.android.core.model.WorkItemCommentView
import ai.ello.android.core.model.WorkItemDetailView
import ai.ello.android.core.model.WorkItemProgressPayload
import ai.ello.android.core.model.WorkItemStatus
import ai.ello.android.core.network.ApiHttpException
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.data.ActiveHostCoordinator.EntityMappers.toEntity
import android.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.Flow
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Repository for flat WorkItems (`GET /v1/items`), full detail snapshots (`GET /v1/items/{id}`),
 * shared artifacts & Markdown text reading (`/v1/worktrees/item_{id}/files/content`),
 * supplemental/progress comments (`POST /v1/items/{id}/comments` with `plain = true`),
 * and attachment upload/download (`/v1/items/{id}/attachments`).
 */
@Singleton
class WorkItemRepository @Inject constructor(
    private val apiClient: ElloApiClient,
    private val workItemDao: WorkItemDao,
    private val hostCoordinator: ActiveHostCoordinator,
) : WorkItemDataSource {
    override fun observeWorkItems(hostProfileId: String): Flow<List<WorkItemEntity>> =
        workItemDao.observeWorkItems(hostProfileId)

    fun observeWorkItem(hostProfileId: String, itemId: String): Flow<WorkItemEntity?> =
        workItemDao.observeWorkItem(hostProfileId, itemId)

    override fun observeArtifacts(hostProfileId: String, itemId: String): Flow<List<WorkItemArtifactEntity>> =
        workItemDao.observeArtifacts(hostProfileId, itemId)

    suspend fun refreshWorkItems(
        host: HostProfile,
        status: WorkItemStatus? = null,
        ownerBotId: String? = null,
        query: String? = null,
    ): Result<List<WorkItemEntity>> = fetchWorkItemsPage(
        host = host,
        status = status,
        ownerBotId = ownerBotId,
        query = query,
        cursor = null,
        limit = ActiveHostCoordinator.WORK_ITEMS_PAGE_SIZE,
    ).map { it.items }

    override suspend fun fetchWorkItemsPage(
        host: HostProfile,
        status: WorkItemStatus?,
        ownerBotId: String?,
        query: String?,
        cursor: String?,
        limit: Int,
    ): Result<WorkItemPageResult> = runCatching {
        val resp = apiClient.listWorkItems(
            host = host,
            status = status,
            ownerBotId = ownerBotId,
            query = query,
            cursor = cursor,
            limit = limit,
        )
        val entities = resp.items.map { it.toEntity(host.id) }
        if (cursor.isNullOrBlank() && status == null && ownerBotId == null && query.isNullOrBlank()) {
            workItemDao.replaceWorkItemsForHost(host.id, entities)
        } else if (entities.isNotEmpty()) {
            workItemDao.upsertWorkItems(entities)
        }
        WorkItemPageResult(
            items = entities,
            hasMore = resp.hasMore,
            nextCursor = resp.nextCursor,
        )
    }.onFailure { handleAuthFailure(host, it) }

    /**
     * Loads full [WorkItemDetailView] from `ello-server` and caches both the detail snapshot and
     * shared artifact rows in Room; gracefully falls back to the cached Room snapshot when offline.
     */
    override suspend fun loadWorkItemDetail(
        host: HostProfile,
        itemId: String,
    ): Result<WorkItemDetailView> {
        return try {
            val detail = apiClient.getWorkItemDetail(host, itemId)
            persistDetailSnapshot(host.id, detail)
            Result.success(detail)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            handleAuthFailure(host, e)
            val cached = readCachedDetailOrNull(host.id, itemId)
            if (cached != null) {
                Result.success(cached)
            } else {
                val msg = (e as? ApiHttpException)?.userMessage ?: "无法加载任务详情，请检查网络连接"
                Result.failure(IllegalStateException(msg, e))
            }
        }
    }

    /**
     * Reads a Markdown or plain-text shared artifact from `/v1/worktrees/item_{itemId}/files/content`
     * and caches the text in Room for offline reading.
     */
    override suspend fun readArtifactText(
        host: HostProfile,
        itemId: String,
        relPath: String,
    ): Result<String> {
        return try {
            val fileResp = apiClient.readWorkItemArtifactText(
                host = host,
                itemId = itemId,
                relPath = relPath,
                allowTruncated = true,
            )
            val content = fileResp.content.orEmpty()
            val existing = workItemDao.getArtifact(host.id, itemId, relPath)
            if (existing != null) {
                workItemDao.upsertArtifacts(listOf(existing.copy(cachedTextContent = content)))
            }
            Result.success(content)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            handleAuthFailure(host, e)
            val cachedText = workItemDao.getArtifact(host.id, itemId, relPath)?.cachedTextContent
            if (cachedText != null) {
                Result.success(cachedText)
            } else {
                val msg = (e as? ApiHttpException)?.userMessage ?: "无法读取产物内容"
                Result.failure(IllegalStateException(msg, e))
            }
        }
    }

    /**
     * Appends a comment to [itemId]. Set [plain] = `true` for non-interrupting supplemental notes
     * (`仅补充说明（不打断任务）`).
     */
    override suspend fun addComment(
        host: HostProfile,
        itemId: String,
        body: String,
        plain: Boolean,
        attachments: List<String>?,
    ): Result<WorkItemCommentView> = runCatching {
        val created = apiClient.addWorkItemComment(
            host = host,
            itemId = itemId,
            request = AddWorkItemCommentRequest(
                body = body.trim(),
                plain = if (plain) true else null,
                attachments = attachments?.takeIf { it.isNotEmpty() },
            ),
            idempotencyKey = UUID.randomUUID().toString(),
        )
        runCatching { loadWorkItemDetail(host, itemId) }
        created
    }.onFailure { handleAuthFailure(host, it) }

    /** Appends a structured `kind = "progress"` milestone comment. */
    suspend fun addProgressComment(
        host: HostProfile,
        itemId: String,
        percent: Int,
        note: String? = null,
    ): Result<WorkItemCommentView> = runCatching {
        val clamped = percent.coerceIn(0, 100)
        apiClient.addWorkItemComment(
            host = host,
            itemId = itemId,
            request = AddWorkItemCommentRequest(
                body = note?.trim().orEmpty().ifBlank { "进度 $clamped%" },
                kind = "progress",
                progress = WorkItemProgressPayload(percent = clamped, note = note?.trim()?.takeIf { it.isNotEmpty() }),
            ),
            idempotencyKey = UUID.randomUUID().toString(),
        )
    }.onFailure { handleAuthFailure(host, it) }

    /** Uploads an attachment (screenshot/file) to [itemId] (`POST /v1/items/{id}/attachments`). */
    override suspend fun uploadAttachment(
        host: HostProfile,
        itemId: String,
        filename: String,
        contentType: String,
        rawBytes: ByteArray,
    ): Result<WorkItemAttachmentView> = runCatching {
        val encoded = Base64.encodeToString(rawBytes, Base64.NO_WRAP)
        apiClient.uploadWorkItemAttachment(
            host = host,
            itemId = itemId,
            request = UploadWorkItemAttachmentRequest(
                filename = filename,
                contentType = contentType.ifBlank { "application/octet-stream" },
                dataBase64 = encoded,
            ),
            idempotencyKey = UUID.randomUUID().toString(),
        )
    }.onFailure { handleAuthFailure(host, it) }

    /** Downloads raw attachment bytes (`GET /v1/items/{id}/attachments/{filename}`). */
    override suspend fun downloadAttachmentBytes(
        host: HostProfile,
        itemId: String,
        filename: String,
    ): Result<ByteArray> = runCatching {
        apiClient.downloadWorkItemAttachmentBytes(host, itemId, filename)
    }.onFailure { handleAuthFailure(host, it) }

    /** Downloads raw shared artifact bytes preserving subdirectory relative paths (`screenshots/01.png`). */
    override suspend fun downloadArtifactBytes(
        host: HostProfile,
        itemId: String,
        artifact: WorkItemArtifactView,
    ): Result<ByteArray> = runCatching {
        apiClient.downloadWorkItemArtifactBytes(host, itemId, artifact)
    }.onFailure { handleAuthFailure(host, it) }

    private suspend fun persistDetailSnapshot(hostProfileId: String, detail: WorkItemDetailView) {
        val latestProgressPct = detail.comments
            .lastOrNull { it.kind == "progress" && it.progress?.percent != null }
            ?.progress
            ?.percent
        val resolvedPr = detail.resolveGitHubPrDisplay()

        val summaryEntity = WorkItemEntity(
            hostProfileId = hostProfileId,
            id = detail.id,
            ownerBotId = detail.ownerBotId,
            ownerBotName = detail.ownerBotName.removePrefix("@"),
            originBotId = detail.originBotId,
            originBotName = detail.originBotName?.removePrefix("@"),
            title = detail.title,
            description = detail.description,
            status = detail.status.wireValue,
            priority = detail.priority.wireValue,
            doneMeans = detail.doneMeans,
            waitingNote = detail.waitingNote,
            waitingSince = detail.waitingSince,
            pendingInboxCount = detail.pendingInboxCount,
            sessionId = detail.sessionId,
            sourceSessionId = detail.source?.sessionId,
            sourceNodeId = detail.source?.nodeId,
            sourceSeq = detail.source?.seq,
            artifactCount = detail.artifacts.size,
            progressPercent = latestProgressPct,
            prNumber = resolvedPr?.number?.takeIf { it > 0 },
            prState = resolvedPr?.state?.takeIf { it.isNotBlank() },
            prCiStatus = resolvedPr?.ciStatus?.takeIf { it.isNotBlank() },
            prUrl = resolvedPr?.url?.takeIf { it.isNotBlank() },
            revision = detail.revision,
            createdAt = detail.createdAt,
            updatedAt = detail.updatedAt,
        )
        workItemDao.upsertWorkItems(listOf(summaryEntity))

        workItemDao.upsertDetailCache(
            WorkItemDetailCacheEntity(
                hostProfileId = hostProfileId,
                itemId = detail.id,
                detailJson = ElloJson.encodeToString(WorkItemDetailView.serializer(), detail),
                updatedAtMs = System.currentTimeMillis(),
            ),
        )

        val artifactEntities = detail.artifacts.map { it.toEntity(hostProfileId) }
        workItemDao.replaceArtifactsForItem(hostProfileId, detail.id, artifactEntities)
    }

    private suspend fun readCachedDetailOrNull(
        hostProfileId: String,
        itemId: String,
    ): WorkItemDetailView? {
        val raw = workItemDao.getDetailCache(hostProfileId, itemId)?.detailJson ?: return null
        return runCatching {
            ElloJson.decodeFromString(WorkItemDetailView.serializer(), raw)
        }.getOrNull()
    }

    private suspend fun handleAuthFailure(host: HostProfile, err: Throwable) {
        if (err is CancellationException) throw err
        if (err is ApiHttpException && err.isUnauthorized) {
            hostCoordinator.handleUnauthorized401(host.id)
        }
    }

    private fun WorkItemArtifactView.toEntity(hostProfileId: String) = WorkItemArtifactEntity(
        hostProfileId = hostProfileId,
        itemId = itemId,
        relPath = relPath,
        filename = filename,
        contentType = contentType,
        sizeBytes = sizeBytes,
        source = source,
        uri = uri,
        createdAt = createdAt,
    )
}
