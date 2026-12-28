package ai.ello.android.ui.tasks

import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemDetailView
import ai.ello.android.core.model.WorkItemStatus
import ai.ello.android.data.WorkItemPageResult
import ai.ello.android.data.WorkItemPaginationCursor
import ai.ello.android.testing.FakeHostStateSource
import ai.ello.android.testing.FakeWorkItemDataSource
import ai.ello.android.testing.MainDispatcherRule
import ai.ello.android.testing.sampleBot
import ai.ello.android.testing.sampleWorkItemEntity
import ai.ello.android.ui.common.ArtifactDisplayKind
import ai.ello.android.ui.common.ElloUiFormatters
import androidx.lifecycle.SavedStateHandle
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import java.time.Instant
import java.time.ZoneOffset

/** Unit tests for `TasksListViewModel`, `TaskDetailViewModel` paging, and `ElloUiFormatters`. */
@OptIn(ExperimentalCoroutinesApi::class)
class TasksListViewModelTest {

    @get:Rule
    val mainDispatcherRule = MainDispatcherRule()

    @Test
    fun flatTaskListFiltersByStatusBotAndSearchAndProducesCleanMetaLine() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource()
        fakeHost.botsFlow.value = listOf(
            sampleBot(id = "bot_lead", name = "@研发总控"),
            sampleBot(id = "bot_backend", name = "后端研发"),
        )
        fakeHost.workItemsFlow.value = listOf(
            sampleWorkItemEntity(
                id = "w1",
                title = "确认移动端默认实时通知渠道",
                status = "needs_you",
                ownerBotId = "bot_lead",
                ownerBotName = "@研发总控",
                pendingInboxCount = 1,
                artifactCount = 2,
            ),
            sampleWorkItemEntity(
                id = "w2",
                title = "补全配对接口刷新与参数冲突测试",
                status = "in_progress",
                ownerBotId = "bot_backend",
                ownerBotName = "后端研发",
                artifactCount = 3,
                progressPercent = 60,
                prNumber = 218,
            ),
            sampleWorkItemEntity(
                id = "w3",
                title = "审查设备配对加密签名与权限边界",
                status = "done",
                ownerBotId = "bot_backend",
                ownerBotName = "后端研发",
                prNumber = 209,
            ),
        )

        val viewModel = TasksListViewModel(fakeHost, FakeWorkItemDataSource(), SavedStateHandle())
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { viewModel.uiState.collect {} }
        runCurrent()

        assertEquals(listOf("w1", "w2", "w3"), viewModel.uiState.value.filteredItemIds)
        val w2Row = viewModel.uiState.value.items.first { it.id == "w2" }
        assertTrue(w2Row.metaLine.startsWith("后端研发 · "))
        assertTrue(w2Row.metaLine.contains("3 份产物"))
        assertTrue(w2Row.metaLine.contains("PR #218"))
        assertFalse(viewModel.uiState.value.items.first { it.id == "w1" }.metaLine.contains("@"))

        viewModel.selectStatus(TaskStatusFilter.NEEDS_YOU)
        runCurrent()
        assertEquals(listOf("w1"), viewModel.uiState.value.filteredItemIds)

        viewModel.selectStatus(TaskStatusFilter.ALL)
        viewModel.selectBot("bot_backend")
        runCurrent()
        assertEquals(listOf("w2", "w3"), viewModel.uiState.value.filteredItemIds)
        assertEquals("后端研发", viewModel.uiState.value.selectedBotName)

        viewModel.clearAllFilters()
        runCurrent()
        assertEquals(listOf("w1", "w2", "w3"), viewModel.uiState.value.filteredItemIds)
    }

    @Test
    fun taskDetailStepsThroughSiblingTasksAndSupportsPlainSupplementalComments() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource()
        val fakeWorkItems = FakeWorkItemDataSource(
            mutableMapOf(
                "w1" to WorkItemDetailView(
                    id = "w1",
                    ownerBotId = "bot_lead",
                    ownerBotName = "研发总控",
                    title = "任务一",
                    status = WorkItemStatus.NEEDS_YOU,
                    createdAt = "2026-12-27T04:00:00Z",
                    updatedAt = "2026-12-27T05:00:00Z",
                ),
                "w2" to WorkItemDetailView(
                    id = "w2",
                    ownerBotId = "bot_backend",
                    ownerBotName = "后端研发",
                    title = "任务二",
                    status = WorkItemStatus.IN_PROGRESS,
                    createdAt = "2026-12-27T04:00:00Z",
                    updatedAt = "2026-12-27T05:00:00Z",
                ),
            ),
        )

        val vm = TaskDetailViewModel(fakeHost, fakeWorkItems, SavedStateHandle())
        vm.bind("w1", listOf("w1", "w2"))
        runCurrent()

        assertEquals(1, vm.uiState.value.currentIndex)
        assertEquals(2, vm.uiState.value.totalCount)
        assertFalse(vm.uiState.value.canGoPrevious)
        assertTrue(vm.uiState.value.canGoNext)
        assertEquals("任务一", vm.uiState.value.detail?.title)

        vm.navigateNext()
        runCurrent()
        assertEquals(2, vm.uiState.value.currentIndex)
        assertTrue(vm.uiState.value.canGoPrevious)
        assertFalse(vm.uiState.value.canGoNext)
        assertEquals("任务二", vm.uiState.value.detail?.title)

        vm.togglePlainSupplementalMode()
        vm.updateComposerText("补充说明：不打断当前运行")
        vm.submitComment()
        runCurrent()

        assertEquals(1, fakeWorkItems.addedComments.size)
        assertEquals(Triple("w2", "补充说明：不打断当前运行", true), fakeWorkItems.addedComments.first())
        assertEquals("", vm.uiState.value.composerText)
    }

    @Test
    fun formattersClassifyArtifactsAndRelativeTimeDeterministically() {
        val now = Instant.parse("2026-12-27T10:00:00Z")
        assertEquals(
            "刚刚",
            ElloUiFormatters.formatRelativeTime("2026-12-27T09:59:35Z", now, ZoneOffset.UTC),
        )
        assertEquals(
            "5 分钟前",
            ElloUiFormatters.formatRelativeTime("2026-12-27T09:55:00Z", now, ZoneOffset.UTC),
        )
        assertEquals(
            "昨天",
            ElloUiFormatters.formatRelativeTime("2026-12-26T14:20:00Z", now, ZoneOffset.UTC),
        )
        assertEquals("24 KB", ElloUiFormatters.formatFileSize(24 * 1024L))
        assertEquals(
            ArtifactDisplayKind.MARKDOWN,
            ElloUiFormatters.classifyArtifact("text/markdown", "report.md"),
        )
        assertEquals(
            ArtifactDisplayKind.IMAGE,
            ElloUiFormatters.classifyArtifact("image/png", "verify.png"),
        )
        assertEquals(
            ArtifactDisplayKind.ATTACHMENT,
            ElloUiFormatters.classifyArtifact("text/plain", "trace.log"),
        )
    }

    @Test
    fun tasksListSupportsCursorPaginationAndSavedStateRestorationAcrossProcessDeath() =
        runTest(mainDispatcherRule.dispatcher) {
            val savedState = SavedStateHandle()
            val fakeHost = FakeHostStateSource()
            val fakeWorkItems = FakeWorkItemDataSource()
            fakeHost.workItemsFlow.value = listOf(
                sampleWorkItemEntity(id = "w1", title = "第一页任务", status = "in_progress"),
            )
            fakeHost.workItemsPaginationFlow.value = WorkItemPaginationCursor(
                hostProfileId = "host_1",
                hasMore = true,
                nextCursor = "cursor_page_2",
            )
            fakeWorkItems.nextPageProvider = { _, _, _, cursor ->
                if (cursor == "cursor_page_2") {
                    Result.success(
                        WorkItemPageResult(
                            items = listOf(
                                sampleWorkItemEntity(id = "w2", title = "第二页任务", status = "done"),
                            ),
                            hasMore = false,
                            nextCursor = null,
                        ),
                    )
                } else {
                    Result.success(WorkItemPageResult(emptyList(), false, null))
                }
            }

            val vm1 = TasksListViewModel(fakeHost, fakeWorkItems, savedState)
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm1.uiState.collect {} }
            runCurrent()

            assertTrue(vm1.uiState.value.hasMore)
            vm1.loadNextPage()
            vm1.loadNextPage() // Guarded against duplicate trigger while loading / after exhaustion
            runCurrent()

            assertEquals(listOf("cursor_page_2"), fakeWorkItems.requestedCursors)
            assertEquals(listOf("w1", "w2"), vm1.uiState.value.filteredItemIds)
            assertFalse(vm1.uiState.value.hasMore)

            // Persist filter + search state across Process Death
            vm1.selectStatus(TaskStatusFilter.DONE)
            vm1.selectBot("bot_backend")
            vm1.toggleSearch()
            vm1.updateSearchQuery("第二页")
            runCurrent()

            val vm2 = TasksListViewModel(fakeHost, fakeWorkItems, savedState)
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm2.uiState.collect {} }
            runCurrent()
            assertEquals(TaskStatusFilter.DONE, vm2.uiState.value.selectedStatus)
            assertEquals("bot_backend", vm2.uiState.value.selectedBotId)
            assertTrue(vm2.uiState.value.searchExpanded)
            assertEquals("第二页", vm2.uiState.value.searchQuery)
        }

    @Test
    fun taskDetailRestoresSiblingPositionAndDraftAndDownloadsSubdirectoryArtifacts() =
        runTest(mainDispatcherRule.dispatcher) {
            val savedState = SavedStateHandle()
            val fakeHost = FakeHostStateSource()
            val subdirImg = WorkItemArtifactView(
                itemId = "w2",
                relPath = "screenshots/01.png",
                filename = "01.png",
                contentType = "image/png",
                sizeBytes = 1024L,
                source = "artifacts",
                uri = "/v1/items/w2/artifacts/screenshots/01.png",
            )
            val fakeWorkItems = FakeWorkItemDataSource(
                mutableMapOf(
                    "w1" to WorkItemDetailView(
                        id = "w1",
                        ownerBotId = "bot_lead",
                        ownerBotName = "研发总控",
                        title = "任务一",
                        status = WorkItemStatus.NEEDS_YOU,
                        createdAt = "2026-12-27T04:00:00Z",
                        updatedAt = "2026-12-27T05:00:00Z",
                    ),
                    "w2" to WorkItemDetailView(
                        id = "w2",
                        ownerBotId = "bot_backend",
                        ownerBotName = "后端研发",
                        title = "任务二",
                        status = WorkItemStatus.IN_PROGRESS,
                        artifacts = listOf(subdirImg),
                        createdAt = "2026-12-27T04:00:00Z",
                        updatedAt = "2026-12-27T05:00:00Z",
                    ),
                ),
            )

            val vm1 = TaskDetailViewModel(fakeHost, fakeWorkItems, savedState)
            vm1.bind("w1", listOf("w1", "w2"))
            runCurrent()
            vm1.navigateNext()
            runCurrent()
            vm1.updateComposerText("待发送的任务二评论草稿")

            // Recreate ViewModel after Process Death -> restores w2 position and comment draft!
            val vm2 = TaskDetailViewModel(fakeHost, fakeWorkItems, savedState)
            vm2.bind("w1", listOf("w1", "w2"))
            runCurrent()
            assertEquals("w2", vm2.uiState.value.currentItemId)
            assertEquals(2, vm2.uiState.value.currentIndex)
            assertEquals("待发送的任务二评论草稿", vm2.uiState.value.composerText)

            // Opening subdirectory image artifact invokes downloadArtifactBytes preserving relPath
            vm2.openImageArtifact(subdirImg)
            runCurrent()
            assertEquals(1, fakeWorkItems.downloadedArtifacts.size)
            assertEquals("screenshots/01.png", fakeWorkItems.downloadedArtifacts.single().second.relPath)
            assertTrue(vm2.uiState.value.artifactPreview is ArtifactPreviewState.Image)
        }
}
