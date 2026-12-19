package ai.ello.android.core.database

import android.content.Context
import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * Verifies strict `host_profile_id` isolation across Room tables so multi-host switching
 * and host removal never leak or overwrite cached state from another Ello brain.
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
    fun botsSessionsInboxWorkItemsAndCursorsAreStrictlyIsolatedByHostProfileId() = runTest {
        val hostA = "host_windows_home"
        val hostB = "host_mac_studio"

        db.botDao().upsertBots(
            listOf(
                sampleBot(hostA, "bot_1", "lead"),
                sampleBot(hostB, "bot_1", "lead-mac"),
            ),
        )
        db.inboxDao().upsertItems(
            listOf(
                sampleInbox(hostA, "inb_1", "Run gradle"),
                sampleInbox(hostB, "inb_1", "Deploy macOS"),
            ),
        )
        db.sessionDao().upsertRecords(
            listOf(
                SessionRecordEntity(hostA, "ses_1", "n1", 1L, "message", "assistant", null, "{}", "2026-12-15T00:00:00Z"),
                SessionRecordEntity(hostB, "ses_1", "n1", 9L, "message", "assistant", null, "{}", "2026-12-15T00:00:00Z"),
            ),
        )
        db.syncCursorDao().upsertCursor(SyncCursorEntity(hostA, "global", 42L, 1000L))
        db.syncCursorDao().upsertCursor(SyncCursorEntity(hostB, "global", 99L, 1000L))

        val botsA = db.botDao().observeBots(hostA).first()
        val botsB = db.botDao().observeBots(hostB).first()
        assertEquals(listOf("lead"), botsA.map { it.name })
        assertEquals(listOf("lead-mac"), botsB.map { it.name })

        val inboxA = db.inboxDao().observePending(hostA).first()
        val inboxB = db.inboxDao().observePending(hostB).first()
        assertEquals(listOf("Run gradle"), inboxA.map { it.title })
        assertEquals(listOf("Deploy macOS"), inboxB.map { it.title })

        assertEquals(1L, db.sessionDao().getLatestRecordSeq(hostA, "ses_1"))
        assertEquals(9L, db.sessionDao().getLatestRecordSeq(hostB, "ses_1"))

        assertEquals(42L, db.syncCursorDao().getCursor(hostA, "global"))
        assertEquals(99L, db.syncCursorDao().getCursor(hostB, "global"))

        // Purging hostA leaves hostB completely intact
        cleaner.clearHost(hostA)
        assertEquals(emptyList<BotEntity>(), db.botDao().observeBots(hostA).first())
        assertEquals(0, db.inboxDao().observePendingCount(hostA).first())
        assertNull(db.syncCursorDao().getCursor(hostA, "global"))

        assertEquals(listOf("lead-mac"), db.botDao().observeBots(hostB).first().map { it.name })
        assertEquals(1, db.inboxDao().observePendingCount(hostB).first())
        assertEquals(99L, db.syncCursorDao().getCursor(hostB, "global"))
    }

    private fun sampleBot(hostId: String, id: String, name: String) = BotEntity(
        hostProfileId = hostId,
        id = id,
        name = name,
        role = "coordinator",
        icon = "bot",
        color = "#56585F",
        enabled = true,
        paused = false,
        muted = false,
        folderId = null,
        folderPosition = 0,
        defaultHarnessId = "native",
        defaultModel = "auto",
        activeRunCount = 0,
        pendingInboxCount = 0,
        unreadSessionCount = 0,
        revision = 1,
    )

    private fun sampleInbox(hostId: String, id: String, title: String) = InboxItemEntity(
        hostProfileId = hostId,
        id = id,
        kind = "cmd",
        state = "pending",
        botId = "bot_1",
        title = title,
        summary = title,
        payloadJson = "{}",
        revision = 1,
        argsHash = "hash",
        sessionId = "ses_1",
        expiresAt = null,
        createdAt = "2026-12-15T00:00:00Z",
    )
}
