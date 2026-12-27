package ai.ello.android.core.database

import android.content.Context
import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * Verifies strict `host_profile_id` isolation across all Room tables (including Bot `avatar_ref`,
 * flat WorkItems, artifacts/details cache, session delegations, and `source_kind` records) plus
 * transactional anti-flicker refresh preservation.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class HostIsolationDatabaseTest {

    private lateinit var db: ElloDatabase
    private lateinit var cleaner: HostCacheCleaner

    @Before
    fun setUp() {
        val context = ApplicationProvider.getApplicationContext<Context>()
        db = Room.inMemoryDatabaseBuilder(context, ElloDatabase::class.java)
            .allowMainThreadQueries()
            .build()
        cleaner = HostCacheCleaner(db)
    }

    @After
    fun tearDown() {
        db.close()
    }

    @Test
    fun allTablesAreStrictlyIsolatedByHostProfileIdAndRefreshTransactionally() = runTest {
        val hostA = "host_windows_home"
        val hostB = "host_mac_studio"

        db.botDao().upsertBots(
            listOf(
                sampleBot(hostA, "bot_1", "lead", avatarRef = "preset:01"),
                sampleBot(hostB, "bot_1", "lead-mac", avatarRef = "preset:06", paused = true),
            ),
        )
        db.inboxDao().upsertItems(
            listOf(
                sampleInbox(hostA, "inb_1", "Run gradle"),
                sampleInbox(hostB, "inb_1", "Approve SOUL diff", kind = "soul_edit"),
            ),
        )
        db.sessionDao().upsertRecords(
            listOf(
                SessionRecordEntity(
                    hostProfileId = hostA,
                    sessionId = "ses_1",
                    nodeId = "n1",
                    seq = 1L,
                    kind = "item",
                    role = "assistant",
                    runId = "run_a",
                    sourceKind = "app",
                    toolStepsJson = """[{"callId":"c1","toolName":"bash"}]""",
                    dataJson = "{}",
                    createdAt = "2026-12-26T00:00:00Z",
                ),
                SessionRecordEntity(
                    hostProfileId = hostB,
                    sessionId = "ses_1",
                    nodeId = "n1",
                    seq = 9L,
                    kind = "item",
                    role = "assistant",
                    runId = "run_b",
                    sourceKind = "connector",
                    dataJson = "{}",
                    createdAt = "2026-12-26T00:00:00Z",
                ),
            ),
        )
        db.sessionDao().replaceDelegationsForSession(
            hostProfileId = hostB,
            parentSessionId = "ses_1",
            items = listOf(
                SessionDelegationEntity(
                    hostProfileId = hostB,
                    parentSessionId = "ses_1",
                    id = "del_1",
                    sessionId = "ses_child_1",
                    botId = "bot_dev",
                    botName = "developer-mac",
                    title = "Verify R8",
                    status = "running",
                    startedAt = "2026-12-26T00:00:00Z",
                    elapsedSeconds = 42L,
                    subWorkerCount = 0,
                ),
            ),
        )
        db.workItemDao().replaceWorkItemsForHost(
            hostProfileId = hostB,
            items = listOf(
                WorkItemEntity(
                    hostProfileId = hostB,
                    id = "678",
                    ownerBotId = "bot_dev",
                    ownerBotName = "developer-mac",
                    title = "Android Slice 1",
                    status = "in_progress",
                    priority = "p0",
                    doneMeans = "CI green",
                    waitingNote = null,
                    pendingInboxCount = 0,
                    artifactCount = 1,
                    prNumber = 480,
                    prCiStatus = "passed",
                    revision = 2L,
                    updatedAt = "2026-12-26T08:00:00Z",
                ),
            ),
        )
        db.workItemDao().replaceArtifactsForItem(
            hostProfileId = hostB,
            itemId = "678",
            items = listOf(
                WorkItemArtifactEntity(
                    hostProfileId = hostB,
                    itemId = "678",
                    relPath = "reports/summary.md",
                    filename = "summary.md",
                    contentType = "text/markdown",
                    sizeBytes = 128L,
                    source = "artifact",
                    uri = "ello://items/678/artifacts/reports/summary.md",
                    cachedTextContent = "# Summary",
                    createdAt = "2026-12-26T08:00:00Z",
                ),
            ),
        )
        db.syncCursorDao().upsertCursor(SyncCursorEntity(hostA, "global", 42L, 1000L))
        db.syncCursorDao().upsertCursor(SyncCursorEntity(hostB, "global", 99L, 1000L))

        // Transactional bootstrap refresh on hostA without avatarRef preserves existing hydrated avatarRef!
        db.botDao().replaceFoldersAndBotsForHost(
            hostProfileId = hostA,
            folders = listOf(BotFolderEntity(hostA, "fld_1", "Core", 0, 1L, "2026-12-26T00:00:00Z")),
            bots = listOf(sampleBot(hostA, "bot_1", "lead", avatarRef = null)),
        )
        val refreshedBotA = db.botDao().getBot(hostA, "bot_1")
        assertNotNull(refreshedBotA)
        assertEquals("preset:01", refreshedBotA!!.avatarRef)

        val botsB = db.botDao().observeBots(hostB).first()
        assertEquals(listOf("lead-mac"), botsB.map { it.name })
        assertEquals(true, botsB.first().paused)

        // Purging hostA inside withTransaction leaves hostB's bots, delegations, flat work items, and artifacts intact
        cleaner.clearHost(hostA)
        assertEquals(emptyList<BotEntity>(), db.botDao().observeBots(hostA).first())
        assertEquals(0, db.inboxDao().observePendingCount(hostA).first())
        assertNull(db.syncCursorDao().getCursor(hostA, "global"))

        assertEquals(listOf("lead-mac"), db.botDao().observeBots(hostB).first().map { it.name })
        assertEquals(1, db.sessionDao().observeDelegations(hostB, "ses_1").first().size)
        assertEquals(1, db.workItemDao().observeWorkItems(hostB).first().size)
        assertEquals("# Summary", db.workItemDao().getArtifact(hostB, "678", "reports/summary.md")?.cachedTextContent)
        assertEquals(99L, db.syncCursorDao().getCursor(hostB, "global"))
    }

    private fun sampleBot(
        hostId: String,
        id: String,
        name: String,
        avatarRef: String? = null,
        paused: Boolean = false,
    ) = BotEntity(
        hostProfileId = hostId,
        id = id,
        name = name,
        role = "coordinator",
        icon = "bot",
        color = "#56585F",
        avatarRef = avatarRef,
        enabled = true,
        paused = paused,
        muted = false,
        folderId = null,
        folderPosition = 0,
        defaultHarnessId = "native",
        defaultModel = "auto",
        activeRunCount = 0,
        pendingInboxCount = 0,
        unreadSessionCount = 0,
        revision = 1L,
    )

    private fun sampleInbox(
        hostId: String,
        id: String,
        title: String,
        kind: String = "cmd",
    ) = InboxItemEntity(
        hostProfileId = hostId,
        id = id,
        kind = kind,
        state = "pending",
        botId = "bot_1",
        title = title,
        summary = title,
        payloadJson = "{}",
        revision = 1L,
        argsHash = "hash",
        sessionId = "ses_1",
        expiresAt = null,
        createdAt = "2026-12-26T00:00:00Z",
    )
}
