package ai.ello.android.ui.tasks

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemDetailView
import ai.ello.android.data.HostStateSource
import ai.ello.android.data.WorkItemDataSource
import androidx.lifecycle.SavedStateHandle
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import javax.inject.Inject

/** Active full-screen preview state for a shared artifact inside `04-task-detail-artifacts`. */
sealed class ArtifactPreviewState {
    data class Loading(val filename: String) : ArtifactPreviewState()
    data class Markdown(val filename: String, val content: String) : ArtifactPreviewState()
    class Image(val filename: String, val bytes: ByteArray) : ArtifactPreviewState()
}

/** One-shot file share/open event after downloading a non-previewable artifact attachment. */
class DownloadedArtifactEvent(
    val filename: String,
    val contentType: String,
    val bytes: ByteArray,
)

/** Immutable UI state for `04-task-detail-artifacts`. */
data class TaskDetailUiState(
    val currentItemId: String = "",
    val siblingIds: List<String> = emptyList(),
    val currentIndex: Int = 1,
    val totalCount: Int = 1,
    val detail: WorkItemDetailView? = null,
    val botAvatarById: Map<String, String?> = emptyMap(),
    val botNameById: Map<String, String> = emptyMap(),
    val isLoading: Boolean = true,
    val isOffline: Boolean = false,
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val composerText: String = "",
    val plainSupplementalMode: Boolean = false,
    val isSubmittingComment: Boolean = false,
    val errorMessage: String? = null,
    val artifactPreview: ArtifactPreviewState? = null,
) {
    val canGoPrevious: Boolean
        get() = siblingIds.size > 1 && currentIndex > 1

    val canGoNext: Boolean
        get() = siblingIds.size > 1 && currentIndex < totalCount
}

/**
 * ViewModel for `04-task-detail-artifacts`: loads flat WorkItem details with Room offline cache
 * fallback, supports `k / N` + `↑ / ↓` paging through filtered sibling tasks, previews Markdown
 * reports and image screenshots, downloads attachments, and appends normal or `plain = true` comments.
 */
@HiltViewModel
class TaskDetailViewModel @Inject constructor(
    private val hostState: HostStateSource,
    private val workItemData: WorkItemDataSource,
    private val savedStateHandle: SavedStateHandle,
) : ViewModel() {

    private val _uiState = MutableStateFlow(
        TaskDetailUiState(
            composerText = savedStateHandle.get<String>(KEY_COMPOSER_TEXT).orEmpty(),
            plainSupplementalMode = savedStateHandle.get<Boolean>(KEY_PLAIN_MODE) ?: false,
        ),
    )
    val uiState: StateFlow<TaskDetailUiState> = _uiState.asStateFlow()

    private val _downloadEvents = MutableSharedFlow<DownloadedArtifactEvent>(extraBufferCapacity = 2)
    val downloadEvents: SharedFlow<DownloadedArtifactEvent> = _downloadEvents.asSharedFlow()

    private var boundInitialId: String? = null

    init {
        viewModelScope.launch {
            hostState.calmConnectionState.collect { calm ->
                _uiState.update {
                    it.copy(
                        calmConnectionState = calm,
                        isOffline = calm is CalmConnectionState.OfflineCached ||
                            calm is CalmConnectionState.Unauthorized401,
                    )
                }
            }
        }
        viewModelScope.launch {
            hostState.bots.collect { bots: List<BotEntity> ->
                _uiState.update {
                    it.copy(
                        botAvatarById = bots.associate { b -> b.id to b.avatarRef },
                        botNameById = bots.associate { b -> b.id to b.name.removePrefix("@") },
                    )
                }
            }
        }
        viewModelScope.launch {
            hostState.workItems.collect { cachedItems ->
                _uiState.update { state ->
                    if (state.siblingIds.size > 1 || state.currentItemId.isBlank()) {
                        state
                    } else {
                        val allIds = cachedItems.map { it.id }
                        if (allIds.contains(state.currentItemId) && allIds.size > 1) {
                            val idx = allIds.indexOf(state.currentItemId)
                            state.copy(
                                siblingIds = allIds,
                                currentIndex = idx + 1,
                                totalCount = allIds.size,
                            )
                        } else {
                            state
                        }
                    }
                }
            }
        }
    }

    fun bind(itemId: String, siblingIds: List<String>) {
        if (boundInitialId == itemId && _uiState.value.currentItemId.isNotBlank()) return
        boundInitialId = itemId
        val normalizedSiblings = siblingIds.filter { it.isNotBlank() }.distinct().let { list ->
            if (itemId in list) list else listOf(itemId) + list
        }
        val savedInitialId = savedStateHandle.get<String>(KEY_INITIAL_ITEM_ID)
        val restoredCurrentId = if (savedInitialId == itemId) {
            savedStateHandle.get<String>(KEY_CURRENT_ITEM_ID)?.takeIf { it in normalizedSiblings }
        } else {
            null
        }
        val targetId = restoredCurrentId ?: itemId
        savedStateHandle[KEY_INITIAL_ITEM_ID] = itemId
        savedStateHandle[KEY_CURRENT_ITEM_ID] = targetId
        if (savedInitialId != null && savedInitialId != itemId) {
            savedStateHandle[KEY_COMPOSER_TEXT] = ""
            _uiState.update { it.copy(composerText = "") }
        }
        val idx = normalizedSiblings.indexOf(targetId).coerceAtLeast(0)
        _uiState.update {
            it.copy(
                currentItemId = targetId,
                siblingIds = normalizedSiblings,
                currentIndex = idx + 1,
                totalCount = normalizedSiblings.size.coerceAtLeast(1),
            )
        }
        loadItem(targetId)
    }

    fun navigatePrevious() {
        val state = _uiState.value
        if (!state.canGoPrevious) return
        val nextIdx = (state.currentIndex - 2).coerceIn(0, state.siblingIds.lastIndex)
        val targetId = state.siblingIds[nextIdx]
        savedStateHandle[KEY_CURRENT_ITEM_ID] = targetId
        savedStateHandle[KEY_COMPOSER_TEXT] = ""
        _uiState.update {
            it.copy(
                currentItemId = targetId,
                currentIndex = nextIdx + 1,
                composerText = "",
                errorMessage = null,
                artifactPreview = null,
            )
        }
        loadItem(targetId)
    }

    fun navigateNext() {
        val state = _uiState.value
        if (!state.canGoNext) return
        val nextIdx = state.currentIndex.coerceIn(0, state.siblingIds.lastIndex)
        val targetId = state.siblingIds[nextIdx]
        savedStateHandle[KEY_CURRENT_ITEM_ID] = targetId
        savedStateHandle[KEY_COMPOSER_TEXT] = ""
        _uiState.update {
            it.copy(
                currentItemId = targetId,
                currentIndex = nextIdx + 1,
                composerText = "",
                errorMessage = null,
                artifactPreview = null,
            )
        }
        loadItem(targetId)
    }

    fun updateComposerText(text: String) {
        savedStateHandle[KEY_COMPOSER_TEXT] = text
        _uiState.update { it.copy(composerText = text) }
    }

    fun togglePlainSupplementalMode() {
        val next = !_uiState.value.plainSupplementalMode
        savedStateHandle[KEY_PLAIN_MODE] = next
        _uiState.update { it.copy(plainSupplementalMode = next) }
    }

    fun clearError() {
        _uiState.update { it.copy(errorMessage = null) }
    }

    fun retrySync() {
        hostState.retrySync()
        val id = _uiState.value.currentItemId
        if (id.isNotBlank()) loadItem(id)
    }

    fun submitComment() {
        val host = hostState.activeHost.value ?: return
        val state = _uiState.value
        val body = state.composerText.trim()
        if (body.isEmpty() || state.isOffline || state.isSubmittingComment || state.currentItemId.isBlank()) return

        _uiState.update { it.copy(isSubmittingComment = true, errorMessage = null) }
        viewModelScope.launch {
            val result = workItemData.addComment(
                host = host,
                itemId = state.currentItemId,
                body = body,
                plain = state.plainSupplementalMode,
            )
            result.onSuccess {
                savedStateHandle[KEY_COMPOSER_TEXT] = ""
                _uiState.update { it.copy(composerText = "", isSubmittingComment = false) }
                loadItem(state.currentItemId)
            }.onFailure { err ->
                if (err is CancellationException) throw err
                _uiState.update {
                    it.copy(
                        isSubmittingComment = false,
                        errorMessage = err.message ?: "评论提交失败，请稍后重试",
                    )
                }
            }
        }
    }

    fun uploadImageAttachment(filename: String, contentType: String, rawBytes: ByteArray) {
        val host = hostState.activeHost.value ?: return
        val itemId = _uiState.value.currentItemId
        if (itemId.isBlank() || _uiState.value.isOffline) return

        viewModelScope.launch {
            workItemData.uploadAttachment(host, itemId, filename, contentType, rawBytes)
                .onSuccess { uploaded ->
                    workItemData.addComment(
                        host = host,
                        itemId = itemId,
                        body = "已上传附件：${uploaded.filename}",
                        plain = _uiState.value.plainSupplementalMode,
                        attachments = listOf(uploaded.uri),
                    )
                    loadItem(itemId)
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    _uiState.update { it.copy(errorMessage = err.message ?: "上传附件失败") }
                }
        }
    }

    fun openMarkdownArtifact(artifact: WorkItemArtifactView) {
        val host = hostState.activeHost.value ?: return
        val itemId = _uiState.value.currentItemId
        if (itemId.isBlank()) return
        _uiState.update { it.copy(artifactPreview = ArtifactPreviewState.Loading(artifact.filename), errorMessage = null) }
        viewModelScope.launch {
            workItemData.readArtifactText(host, itemId, artifact.relPath)
                .onSuccess { text ->
                    _uiState.update {
                        it.copy(artifactPreview = ArtifactPreviewState.Markdown(artifact.filename, text))
                    }
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    _uiState.update {
                        it.copy(
                            artifactPreview = null,
                            errorMessage = err.message ?: "无法读取报告内容",
                        )
                    }
                }
        }
    }

    fun openImageArtifact(artifact: WorkItemArtifactView) {
        val host = hostState.activeHost.value ?: return
        val itemId = _uiState.value.currentItemId
        if (itemId.isBlank()) return
        _uiState.update { it.copy(artifactPreview = ArtifactPreviewState.Loading(artifact.filename), errorMessage = null) }
        viewModelScope.launch {
            workItemData.downloadArtifactBytes(host, itemId, artifact)
                .onSuccess { bytes ->
                    _uiState.update {
                        it.copy(artifactPreview = ArtifactPreviewState.Image(artifact.filename, bytes))
                    }
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    _uiState.update {
                        it.copy(
                            artifactPreview = null,
                            errorMessage = err.message ?: "无法加载图片产物",
                        )
                    }
                }
        }
    }

    fun downloadAndShareArtifact(artifact: WorkItemArtifactView) {
        val host = hostState.activeHost.value ?: return
        val itemId = _uiState.value.currentItemId
        if (itemId.isBlank()) return
        viewModelScope.launch {
            workItemData.downloadArtifactBytes(host, itemId, artifact)
                .onSuccess { bytes ->
                    _downloadEvents.tryEmit(
                        DownloadedArtifactEvent(
                            filename = artifact.filename,
                            contentType = artifact.contentType,
                            bytes = bytes,
                        ),
                    )
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    _uiState.update { it.copy(errorMessage = err.message ?: "无法下载该附件") }
                }
        }
    }

    fun dismissArtifactPreview() {
        _uiState.update { it.copy(artifactPreview = null) }
    }

    private fun loadItem(itemId: String) {
        val host = hostState.activeHost.value ?: run {
            _uiState.update { it.copy(isLoading = false, errorMessage = "未连接主机") }
            return
        }
        _uiState.update { it.copy(isLoading = true, errorMessage = null) }
        viewModelScope.launch {
            workItemData.loadWorkItemDetail(host, itemId)
                .onSuccess { detail ->
                    if (_uiState.value.currentItemId == itemId) {
                        _uiState.update { it.copy(detail = detail, isLoading = false, errorMessage = null) }
                    }
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    if (_uiState.value.currentItemId == itemId) {
                        _uiState.update {
                            it.copy(
                                isLoading = false,
                                errorMessage = err.message ?: "无法加载任务详情",
                            )
                        }
                    }
                }
        }
    }

    companion object {
        private const val KEY_INITIAL_ITEM_ID = "task_detail_initial_item_id"
        private const val KEY_CURRENT_ITEM_ID = "task_detail_current_item_id"
        private const val KEY_COMPOSER_TEXT = "task_detail_composer_text"
        private const val KEY_PLAIN_MODE = "task_detail_plain_mode"
    }
}
