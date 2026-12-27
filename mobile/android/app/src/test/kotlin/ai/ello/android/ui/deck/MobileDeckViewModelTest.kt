package ai.ello.android.ui.deck

import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxResolutionOutcome
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxResolveResponse
import ai.ello.android.core.model.InboxState
import ai.ello.android.data.InboxActionResult
import ai.ello.android.testing.FakeHostStateSource
import ai.ello.android.testing.FakeInboxActionSource
import ai.ello.android.testing.FakeWorkItemDataSource
import ai.ello.android.testing.MainDispatcherRule
import ai.ello.android.testing.sampleBot
import androidx.lifecycle.SavedStateHandle
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

/**
 * Unit tests for `MobileDeckViewModel`:
 * - Rendering projections across all 9 [InboxKind]s (`choice`, `bot_offer`, `soul_edit`, `cmd`,
 *   `browser_handoff`, `browser_write`, `computer_foreground`, `memory_candidate`, `fail`);
 * - Complete 8-state matrix + strict `UNKNOWN` / `UNKNOWN_READONLY` safety (never falls back to
 *   `PENDING` or enables submit);
 * - Exact RFC 9457 three-way `409` state machine (`ParameterChangedNeedsRefresh`,
 *   `AlreadyResolvedElsewhere`, `IdempotencyConflictRetryable` preserving drafts & rotating key);
 * - `choice` multi-select, empty-options open answer, screenshot attachment upload, plain
 *   supplemental comments, and `skip` queue progression.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class MobileDeckViewModelTest {

    @get:Rule
    val mainDispatcherRule = MainDispatcherRule()

    @Test
    fun deckProjectsAllNineApprovalKindsAndAllEightStatesWithUnknownReadOnlySafety() {
        // 1) Verify all 8 canonical states + UNKNOWN_READONLY never fall back to PENDING
        val states = InboxState.entries
        assertEquals(9, states.size)
        for (state in states) {
            val pres = MobileDeckViewModel.describeInboxState(state)
            assertEquals(state, pres.state)
            assertTrue(pres.label.isNotBlank())
            if (state == InboxState.PENDING) {
                assertTrue(pres.countsInNeedsYouBadge)
                assertTrue(pres.isActionableInDeck)
            } else {
                assertFalse("Non-pending state $state must never count in Needs You badge", pres.countsInNeedsYouBadge)
                assertFalse("Non-pending state $state must never be actionable", pres.isActionableInDeck)
            }
        }

        // 2) Verify all 9 InboxKind projections
        val samplePayloads: Map<InboxKind, String> = mapOf(
            InboxKind.CHOICE to """{"question":"启用哪些通知?","multi_select":true,"options":[{"id":"a","label":"审批","recommended":true}]}""",
            InboxKind.BOT_OFFER to """{"offer_id":"off_1","proposer_bot_name":"@研发总控","proposal":{"name":"@代码审查","role":"接口与并发审查","default_model":"Claude Sonnet","default_permission_mode":"read_only","project_ids":["ello"],"connector_ids":["github","linear"]}}""",
            InboxKind.SOUL_EDIT to """{"bot_id":"bot_backend","bot_name":"@后端研发","unified_diff":"-old\n+new","added_lines":1,"removed_lines":1,"reason":"补充冲突准则"}""",
            InboxKind.CMD to """{"tool":"bash","command_or_args":"git status","cwd":"/repo"}""",
            InboxKind.BROWSER_HANDOFF to """{"reason":"2fa","origin":"https://console.example.com","instruction":"请在桌面端 Ello 浏览器窗口完成操作，完成后返回此处继续"}""",
            InboxKind.BROWSER_WRITE to """{"origin":"https://github.com","target_selector":"#submit","action_summary":"提交评审","action_args":{"body":"LGTM"}}""",
            InboxKind.COMPUTER_FOREGROUND to """{"app_name":"Terminal","bundle_id":"com.apple.Terminal","action_summary":"执行窗口操作"}""",
            InboxKind.MEMORY_CANDIDATE to """{"topic_name":"android_rules","confidence":0.92,"proposed_diff":"+ Keep borderless"}""",
            InboxKind.FAIL to """{"failure_source":"automation","ref_id":"auto_9","error_message":"任务执行超时"}""",
        )
        assertEquals(9, samplePayloads.size)

        for ((kind, payloadRaw) in samplePayloads) {
            val view = InboxItemView(
                id = "inb_${kind.wireValue}",
                kind = kind,
                state = InboxState.PENDING,
                botId = "bot_lead",
                title = "Approval ${kind.wireValue}",
                payload = Json.parseToJsonElement(payloadRaw).jsonObject,
                revision = 1L,
                createdAt = "2026-12-27T05:00:00Z",
            )
            val model = MobileDeckViewModel.buildDeckCardModel(
                item = view,
                botName = "@研发总控",
                botAvatarRef = "preset:01",
                relativeTime = "2 分钟前",
            )
            assertEquals("研发总控", model.botName)
            assertTrue("Known pending kind $kind must be submittable", model.canSubmit)
            assertFalse(model.isUnknownReadOnly)
            if (kind == InboxKind.BOT_OFFER) {
                assertEquals(listOf("GitHub", "Linear"), model.botOfferConnectors.map { it.displayName })
                assertTrue(model.botOfferFields.any { it.label == "仓库权限" && it.value == "仅读取" })
            }
        }

        // 3) UNKNOWN kind and UNKNOWN_READONLY state MUST lock out submission
        val unknownKindCard = MobileDeckViewModel.buildDeckCardModel(
            item = InboxItemView(
                id = "inb_unknown_kind",
                kind = InboxKind.UNKNOWN,
                state = InboxState.PENDING,
                botId = "bot_lead",
                title = "未来类型",
                createdAt = "2026-12-27T05:00:00Z",
            ),
            botName = "研发总控",
        )
        assertFalse(unknownKindCard.canSubmit)
        assertTrue(unknownKindCard.isUnknownReadOnly)

        val unknownStateCard = MobileDeckViewModel.buildDeckCardModel(
            item = InboxItemView(
                id = "inb_unknown_state",
                kind = InboxKind.CMD,
                state = InboxState.UNKNOWN_READONLY,
                botId = "bot_lead",
                title = "未来状态",
                createdAt = "2026-12-27T05:00:00Z",
            ),
            botName = "研发总控",
        )
        assertFalse(unknownStateCard.canSubmit)
        assertTrue(unknownStateCard.isUnknownReadOnly)
    }

    @Test
    fun unknownReadOnlyEntitiesAreFilteredAndUnknownKindCannotSubmit() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource()
        val fakeInbox = FakeInboxActionSource()
        val fakeWorkItems = FakeWorkItemDataSource()
        fakeHost.botsFlow.value = listOf(sampleBot(id = "bot_lead", name = "@研发总控"))
        fakeHost.pendingInboxFlow.value = listOf(
            // Non-pending UNKNOWN_READONLY entity must never enter actionable queue
            deckEntity(id = "inb_bad_state", kind = "cmd", state = "future_unrecognized_state"),
            // Pending UNKNOWN kind enters strictly as read-only fallback card
            deckEntity(id = "inb_future_kind", kind = "future_quantum_kind", state = "pending"),
        )

        val vm = MobileDeckViewModel(fakeHost, fakeInbox, fakeWorkItems, SavedStateHandle())
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
        runCurrent()

        assertEquals(1, vm.uiState.value.totalCount)
        val current = vm.uiState.value.currentCard
        assertNotNull(current)
        assertEquals("inb_future_kind", current!!.item.id)
        assertTrue(current.isUnknownReadOnly)
        assertFalse(current.canSubmit)

        // Attempt to invoke resolve on unknown item is strictly ignored
        vm.resolveCmd(current.item, allow = true)
        runCurrent()
        assertTrue(fakeInbox.resolvedRequests.isEmpty())
    }

    @Test
    fun conflict409ThreeWayRoutingLocksOnParamChangeFoldsOnAlreadyResolvedAndPreservesDraftOnIdempotency() =
        runTest(mainDispatcherRule.dispatcher) {
            val fakeHost = FakeHostStateSource()
            val fakeInbox = FakeInboxActionSource()
            val fakeWorkItems = FakeWorkItemDataSource()
            fakeHost.botsFlow.value = listOf(sampleBot(id = "bot_lead", name = "研发总控"))
            fakeHost.pendingInboxFlow.value = listOf(
                deckEntity(
                    id = "inb_choice_1",
                    kind = "choice",
                    state = "pending",
                    payloadJson = """{"question":"选择同步方案","multi_select":true,"work_item_id":"item_1","options":[{"id":"opt_a","label":"方案 A"},{"id":"opt_b","label":"方案 B"}]}""",
                ),
                deckEntity(
                    id = "inb_soul_2",
                    kind = "soul_edit",
                    state = "pending",
                    payloadJson = """{"bot_id":"bot_lead","bot_name":"研发总控","unified_diff":"-a\n+b","added_lines":1,"removed_lines":1}""",
                ),
            )

            val vm = MobileDeckViewModel(fakeHost, fakeInbox, fakeWorkItems, SavedStateHandle())
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
            runCurrent()

            val choiceCard = vm.uiState.value.currentCard!!.item
            vm.toggleChoiceOption(choiceCard.id, "opt_a", multiSelect = true)
            vm.updateChoiceNote(choiceCard.id, "保留这段补充草稿")
            runCurrent()

            // 1) 409 State C: IdempotencyConflictRetryable preserves draft AND rotates idempotency key
            fakeInbox.nextResolveResult = InboxActionResult.IdempotencyConflictRetryable()
            vm.submitChoice(choiceCard)
            runCurrent()

            assertEquals(setOf("opt_a"), vm.uiState.value.activeChoiceDraft.selectedOptionIds)
            assertEquals("保留这段补充草稿", vm.uiState.value.activeChoiceDraft.noteText)
            assertNotNull(vm.uiState.value.activeInlineNotice)
            assertFalse(vm.uiState.value.activeInlineNotice!!.contains("409"))
            val firstKey = fakeInbox.receivedIdempotencyKeys.last()

            // Retry with regenerated idempotency key -> triggers 409 State A (ParameterChangedNeedsRefresh)
            fakeInbox.nextResolveResult = InboxActionResult.ParameterChangedNeedsRefresh(
                refreshedItem = null,
                userMessage = "提案内容已更新，请核对最新内容后再确认",
            )
            vm.submitChoice(choiceCard)
            runCurrent()

            val secondKey = fakeInbox.receivedIdempotencyKeys.last()
            assertNotNull(firstKey)
            assertNotNull(secondKey)
            assertNotEquals("Retry after idempotency conflict must rotate Idempotency-Key", firstKey, secondKey)

            // 2) 409 State A: card stays locked at head with needsRefresh = true (never deleted)
            assertEquals("inb_choice_1", vm.uiState.value.currentCard?.item?.id)
            assertTrue(vm.uiState.value.currentCard!!.needsRefresh)
            assertFalse(vm.uiState.value.activeInlineNotice!!.contains("args_hash"))

            // Refresh resets needsRefresh so user reviews updated content before confirming again
            fakeInbox.nextRefreshItem = choiceCard.copy(revision = 2L)
            vm.refreshCurrentCard()
            runCurrent()
            assertEquals(listOf("inb_choice_1"), fakeInbox.refreshedItemIds)
            assertFalse(vm.uiState.value.currentCard!!.needsRefresh)

            // 3) 409 State B: AlreadyResolvedElsewhere shows quiet green receipt for ~600ms, zero error
            fakeInbox.nextResolveResult = InboxActionResult.AlreadyResolvedElsewhere
            vm.submitChoice(choiceCard)
            fakeHost.pendingInboxFlow.value = fakeHost.pendingInboxFlow.value.filterNot { it.id == "inb_choice_1" }
            runCurrent()

            assertEquals("已在其他设备处理", vm.uiState.value.settledReceipt?.text)
            assertNull(vm.uiState.value.activeInlineNotice)

            advanceTimeBy(MobileDeckViewModel.ALREADY_RESOLVED_SETTLE_MS)
            runCurrent()
            assertNull(vm.uiState.value.settledReceipt)
            assertEquals("inb_soul_2", vm.uiState.value.currentCard?.item?.id)
        }

    @Test
    fun choiceSupportsEmptyOptionsOpenInputAttachmentUploadPlainCommentAndSkipRotation() =
        runTest(mainDispatcherRule.dispatcher) {
            val fakeHost = FakeHostStateSource()
            val fakeInbox = FakeInboxActionSource()
            val fakeWorkItems = FakeWorkItemDataSource()
            fakeHost.botsFlow.value = listOf(sampleBot(id = "bot_lead", name = "研发总控"))
            fakeHost.pendingInboxFlow.value = listOf(
                deckEntity(
                    id = "inb_open_choice",
                    kind = "choice",
                    state = "pending",
                    payloadJson = """{"question":"请给出你的发布说明意见","work_item_id":"item_9","options":[]}""",
                ),
                deckEntity(
                    id = "inb_mem_2",
                    kind = "memory_candidate",
                    state = "pending",
                    payloadJson = """{"topic_name":"testing","confidence":0.88,"proposed_diff":"+ Prefer table tests"}""",
                ),
            )

            val vm = MobileDeckViewModel(fakeHost, fakeInbox, fakeWorkItems, SavedStateHandle())
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
            runCurrent()

            val firstCard = vm.uiState.value.currentCard!!
            val choiceDetails = firstCard.reviewDetails.choiceDetails!!
            assertTrue(choiceDetails.options.isEmpty())

            // Empty open answer keeps primary CTA disabled
            assertFalse(
                MobileDeckViewModel.isChoiceSubmitEnabled(
                    choice = choiceDetails,
                    draft = vm.uiState.value.activeChoiceDraft,
                    isOffline = false,
                    isSubmitting = false,
                    isActionable = true,
                ),
            )
            assertEquals(
                "提交回答",
                MobileDeckViewModel.buildChoiceSubmitLabel(choiceDetails, vm.uiState.value.activeChoiceDraft, false),
            )

            // Attach screenshot + enter note -> enables submission & supports non-interrupting plain comment
            vm.attachChoiceImage(
                cardId = firstCard.item.id,
                workItemId = "item_9",
                filename = "通知权限截图.png",
                contentType = "image/png",
                rawBytes = byteArrayOf(1, 2, 3, 4),
            )
            vm.updateChoiceNote(firstCard.item.id, "先补充说明，别打断当前任务")
            runCurrent()

            assertEquals(1, vm.uiState.value.activeChoiceDraft.attachments.size)
            assertTrue(
                MobileDeckViewModel.isChoiceSubmitEnabled(
                    choice = choiceDetails,
                    draft = vm.uiState.value.activeChoiceDraft,
                    isOffline = false,
                    isSubmitting = false,
                    isActionable = true,
                ),
            )

            // Plain supplemental comment sends `plain = true` without resolving the choice card
            vm.submitChoicePlainSupplementalNote(firstCard.item)
            runCurrent()
            assertEquals(1, fakeWorkItems.addedComments.size)
            assertEquals(Triple("item_9", "先补充说明，别打断当前任务", true), fakeWorkItems.addedComments.first())
            assertTrue(fakeInbox.resolvedRequests.isEmpty())
            assertEquals("已补充说明，任务未被打断", vm.uiState.value.activePositiveNotice)

            // Skip moves current card to tail and advances deck counter `1 / 2` -> `2 / 2`
            assertEquals(1, vm.uiState.value.currentIndex)
            vm.skipCurrentCard()
            runCurrent()
            assertEquals(2, vm.uiState.value.currentIndex)
            assertEquals("inb_mem_2", vm.uiState.value.currentCard?.item?.id)

            // Memory candidate inline edit submits `edit_accept` with edited_body
            val memItem = vm.uiState.value.currentCard!!.item
            vm.startEditingMemory(memItem.id, "+ Prefer table tests")
            vm.updateMemoryDraft(memItem.id, "+ Always use table-driven tests")
            fakeInbox.nextResolveResult = InboxActionResult.Resolved(
                InboxResolveResponse(
                    item = memItem.copy(state = InboxState.RESOLVED),
                    outcome = InboxResolutionOutcome.APPROVED,
                ),
            )
            vm.resolveMemoryCandidate(memItem, action = "edit_accept")
            runCurrent()

            val (_, sentReq) = fakeInbox.resolvedRequests.single()
            assertTrue(sentReq is InboxResolveRequest.MemoryCandidate)
            val memReq = sentReq as InboxResolveRequest.MemoryCandidate
            assertEquals("edit_accept", memReq.action)
            assertEquals("+ Always use table-driven tests", memReq.editedBody)
        }

    @Test
    fun deckIndexStaysStableUnderDynamicSseAndRestoresDraftsAndBotOfferRejectReasonAcrossProcessDeath() =
        runTest(mainDispatcherRule.dispatcher) {
            val savedState = SavedStateHandle()
            val fakeHost = FakeHostStateSource()
            val fakeInbox = FakeInboxActionSource()
            val fakeWorkItems = FakeWorkItemDataSource()
            fakeHost.botsFlow.value = listOf(sampleBot(id = "bot_lead", name = "研发总控"))
            val entityA = deckEntity(
                id = "inb_a",
                kind = "choice",
                state = "pending",
                payloadJson = """{"question":"选型","multi_select":true,"options":[{"id":"opt_1","label":"A"},{"id":"opt_2","label":"B"}]}""",
            )
            val entityB = deckEntity(
                id = "inb_b",
                kind = "bot_offer",
                state = "pending",
                payloadJson = """{"offer_id":"off_9","proposer_bot_name":"研发总控","proposal":{"name":"代码审查","role":"审查","default_permission_mode":"read_only","connector_ids":["github"]}}""",
            )
            val entityC = deckEntity(id = "inb_c", kind = "cmd", state = "pending", payloadJson = """{"tool":"bash","command_or_args":"ls"}""")
            fakeHost.pendingInboxFlow.value = listOf(entityA, entityB)

            val vm1 = MobileDeckViewModel(fakeHost, fakeInbox, fakeWorkItems, savedState)
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm1.uiState.collect {} }
            runCurrent()

            // Edit choice draft + plainMode on A, then skip to B (2 / 2)
            vm1.toggleChoiceOption("inb_a", "opt_1", multiSelect = true)
            vm1.updateChoiceNote("inb_a", "保留选择草稿")
            vm1.toggleChoicePlainMode("inb_a")
            vm1.skipCurrentCard()
            runCurrent()
            assertEquals("inb_b", vm1.uiState.value.currentCard?.item?.id)
            assertEquals(2, vm1.uiState.value.currentIndex)

            // SSE dynamically appends C while user reviews B -> focus stays pinned on B (`2 / 3`)
            fakeHost.pendingInboxFlow.value = listOf(entityA, entityB, entityC)
            runCurrent()
            assertEquals("inb_b", vm1.uiState.value.currentCard?.item?.id)
            assertEquals(2, vm1.uiState.value.currentIndex)
            assertEquals(3, vm1.uiState.value.totalCount)

            // Enter optional reject reason on bot_offer B
            vm1.updateBotOfferRejectReason("inb_b", "暂不需要新建审查 Bot")
            runCurrent()

            // Simulate Process Death with the same SavedStateHandle -> restores focus + drafts!
            val vm2 = MobileDeckViewModel(fakeHost, fakeInbox, fakeWorkItems, savedState)
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm2.uiState.collect {} }
            runCurrent()

            assertEquals("inb_b", vm2.uiState.value.currentCard?.item?.id)
            assertEquals("暂不需要新建审查 Bot", vm2.uiState.value.activeBotOfferRejectReason)
            assertEquals(setOf("opt_1"), vm2.uiState.value.choiceDrafts["inb_a"]?.selectedOptionIds)
            assertEquals("保留选择草稿", vm2.uiState.value.choiceDrafts["inb_a"]?.noteText)
            assertTrue(vm2.uiState.value.choiceDrafts["inb_a"]?.plainMode == true)

            // Reject bot_offer sends stored optional reject reason
            val offerItem = vm2.uiState.value.currentCard!!.item
            fakeInbox.nextResolveResult = InboxActionResult.Resolved(
                InboxResolveResponse(
                    item = offerItem.copy(state = InboxState.REJECTED),
                    outcome = InboxResolutionOutcome.REJECTED,
                ),
            )
            vm2.resolveBotOffer(offerItem, approve = false)
            runCurrent()

            val (_, sentReq) = fakeInbox.resolvedRequests.single()
            assertTrue(sentReq is InboxResolveRequest.BotOffer)
            val botOfferReq = sentReq as InboxResolveRequest.BotOffer
            assertEquals("deny", botOfferReq.decision)
            assertEquals("reject", botOfferReq.action)
            assertEquals("暂不需要新建审查 Bot", botOfferReq.note)
        }

    private fun deckEntity(
        id: String,
        kind: String,
        state: String,
        payloadJson: String = "{}",
    ) = InboxItemEntity(
        hostProfileId = "host_1",
        id = id,
        kind = kind,
        state = state,
        botId = "bot_lead",
        title = "Title $id",
        summary = "Summary $id",
        payloadJson = payloadJson,
        revision = 1L,
        argsHash = "sha256:test",
        sessionId = "ses_1",
        expiresAt = null,
        createdAt = "2026-12-27T05:00:00Z",
    )
}
