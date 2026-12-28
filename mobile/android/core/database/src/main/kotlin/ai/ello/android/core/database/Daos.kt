package ai.ello.android.core.database

import androidx.room.Dao
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.Query
import androidx.room.Transaction
import kotlinx.coroutines.flow.Flow

/** Host-scoped DAO for bots and single-level bot folders with anti-flicker atomic refresh. */
@Dao
interface BotDao {
    @Query("SELECT * FROM bot_folders WHERE host_profile_id = :hostProfileId ORDER BY position ASC, name ASC")
    fun observeFolders(hostProfileId: String): Flow<List<BotFolderEntity>>

    @Query("SELECT * FROM bots WHERE host_profile_id = :hostProfileId ORDER BY folder_position ASC, name ASC")
    fun observeBots(hostProfileId: String): Flow<List<BotEntity>>

    @Query("SELECT * FROM bots WHERE host_profile_id = :hostProfileId")
    suspend fun listBotsForHost(hostProfileId: String): List<BotEntity>

    @Query("SELECT * FROM bots WHERE host_profile_id = :hostProfileId AND id = :botId LIMIT 1")
    suspend fun getBot(hostProfileId: String, botId: String): BotEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertFolders(folders: List<BotFolderEntity>)

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertBots(bots: List<BotEntity>)

    @Query(
        "UPDATE bots SET avatar_ref = :avatarRef, paused = :paused " +
            "WHERE host_profile_id = :hostProfileId AND id = :botId",
    )
    suspend fun updateBotAvatarAndPaused(
        hostProfileId: String,
        botId: String,
        avatarRef: String?,
        paused: Boolean,
    )

    @Query(
        "UPDATE bots SET active_run_count = :activeRunCount, current_activity = :currentActivity, " +
            "last_activity_at = CASE WHEN :lastActivityAt != '' THEN :lastActivityAt ELSE last_activity_at END " +
            "WHERE host_profile_id = :hostProfileId AND id = :botId",
    )
    suspend fun updateBotRunActivity(
        hostProfileId: String,
        botId: String,
        activeRunCount: Int,
        currentActivity: String,
        lastActivityAt: String = "",
    )

    @Query(
        "UPDATE bots SET " +
            "last_preview = CASE WHEN :lastPreview != '' THEN :lastPreview ELSE last_preview END, " +
            "last_activity_at = CASE WHEN :lastActivityAt != '' THEN :lastActivityAt ELSE last_activity_at END " +
            "WHERE host_profile_id = :hostProfileId AND id = :botId",
    )
    suspend fun updateBotSessionActivity(
        hostProfileId: String,
        botId: String,
        lastPreview: String,
        lastActivityAt: String,
    )

    @Query("DELETE FROM bot_folders WHERE host_profile_id = :hostProfileId")
    suspend fun clearFoldersForHost(hostProfileId: String)

    @Query("DELETE FROM bots WHERE host_profile_id = :hostProfileId")
    suspend fun clearBotsForHost(hostProfileId: String)

    /**
     * Atomically replaces folders and bots for [hostProfileId] inside a single SQLite transaction,
     * preserving already-hydrated `avatar_ref`, `last_preview`, `last_activity_at`, and live
     * `current_activity` so UI observers never flicker an empty state or lose avatars.
     */
    @Transaction
    suspend fun replaceFoldersAndBotsForHost(
        hostProfileId: String,
        folders: List<BotFolderEntity>,
        bots: List<BotEntity>,
    ) {
        val existingById = listBotsForHost(hostProfileId).associateBy { it.id }
        val mergedBots = bots.map { incoming ->
            val prev = existingById[incoming.id]
            if (prev == null) {
                incoming
            } else {
                incoming.copy(
                    avatarRef = incoming.avatarRef ?: prev.avatarRef,
                    lastPreview = incoming.lastPreview.ifBlank { prev.lastPreview },
                    lastActivityAt = incoming.lastActivityAt.ifBlank { prev.lastActivityAt },
                    currentActivity = if (incoming.activeRunCount > 0) {
                        incoming.currentActivity.ifBlank { prev.currentActivity }
                    } else {
                        ""
                    },
                )
            }
        }
        clearFoldersForHost(hostProfileId)
        if (folders.isNotEmpty()) {
            upsertFolders(folders)
        }
        clearBotsForHost(hostProfileId)
        if (mergedBots.isNotEmpty()) {
            upsertBots(mergedBots)
        }
    }
}

/** Host-scoped DAO for sessions, delegation child sessions, and chat records. */
@Dao
interface SessionDao {
    @Query("SELECT * FROM sessions WHERE host_profile_id = :hostProfileId AND bot_id = :botId ORDER BY updated_at DESC")
    fun observeSessionsForBot(hostProfileId: String, botId: String): Flow<List<SessionEntity>>

    @Query("SELECT * FROM sessions WHERE host_profile_id = :hostProfileId AND id = :sessionId LIMIT 1")
    suspend fun getSession(hostProfileId: String, sessionId: String): SessionEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertSessions(sessions: List<SessionEntity>)

    @Query(
        "SELECT * FROM session_delegations " +
            "WHERE host_profile_id = :hostProfileId AND parent_session_id = :parentSessionId " +
            "ORDER BY started_at DESC",
    )
    fun observeDelegations(
        hostProfileId: String,
        parentSessionId: String,
    ): Flow<List<SessionDelegationEntity>>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertDelegations(items: List<SessionDelegationEntity>)

    @Query(
        "DELETE FROM session_delegations " +
            "WHERE host_profile_id = :hostProfileId AND parent_session_id = :parentSessionId",
    )
    suspend fun clearDelegationsForSession(hostProfileId: String, parentSessionId: String)

    @Transaction
    suspend fun replaceDelegationsForSession(
        hostProfileId: String,
        parentSessionId: String,
        items: List<SessionDelegationEntity>,
    ) {
        clearDelegationsForSession(hostProfileId, parentSessionId)
        if (items.isNotEmpty()) {
            upsertDelegations(items)
        }
    }

    @Query(
        "SELECT * FROM session_records " +
            "WHERE host_profile_id = :hostProfileId AND session_id = :sessionId " +
            "ORDER BY seq ASC",
    )
    fun observeRecords(hostProfileId: String, sessionId: String): Flow<List<SessionRecordEntity>>

    @Query(
        "SELECT MAX(seq) FROM session_records " +
            "WHERE host_profile_id = :hostProfileId AND session_id = :sessionId",
    )
    suspend fun getLatestRecordSeq(hostProfileId: String, sessionId: String): Long?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertRecords(records: List<SessionRecordEntity>)

    @Query("DELETE FROM sessions WHERE host_profile_id = :hostProfileId")
    suspend fun clearSessionsForHost(hostProfileId: String)

    @Query("DELETE FROM session_delegations WHERE host_profile_id = :hostProfileId")
    suspend fun clearDelegationsForHost(hostProfileId: String)

    @Query("DELETE FROM session_records WHERE host_profile_id = :hostProfileId")
    suspend fun clearRecordsForHost(hostProfileId: String)
}

/** Host-scoped DAO for pending and resolved inbox approval cards. */
@Dao
interface InboxDao {
    @Query(
        "SELECT * FROM inbox_items " +
            "WHERE host_profile_id = :hostProfileId AND state = 'pending' " +
            "ORDER BY created_at DESC",
    )
    fun observePending(hostProfileId: String): Flow<List<InboxItemEntity>>

    @Query(
        "SELECT * FROM inbox_items " +
            "WHERE host_profile_id = :hostProfileId AND session_id = :sessionId AND state = 'pending' " +
            "ORDER BY created_at ASC",
    )
    fun observePendingForSession(hostProfileId: String, sessionId: String): Flow<List<InboxItemEntity>>

    @Query("SELECT COUNT(*) FROM inbox_items WHERE host_profile_id = :hostProfileId AND state = 'pending'")
    fun observePendingCount(hostProfileId: String): Flow<Int>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertItems(items: List<InboxItemEntity>)

    @Query("DELETE FROM inbox_items WHERE host_profile_id = :hostProfileId AND id = :itemId")
    suspend fun deleteItem(hostProfileId: String, itemId: String)

    @Query("DELETE FROM inbox_items WHERE host_profile_id = :hostProfileId AND state = 'pending'")
    suspend fun clearPendingForHost(hostProfileId: String)

    @Query("DELETE FROM inbox_items WHERE host_profile_id = :hostProfileId")
    suspend fun clearAllForHost(hostProfileId: String)

    @Transaction
    suspend fun replacePendingForHost(hostProfileId: String, items: List<InboxItemEntity>) {
        clearPendingForHost(hostProfileId)
        if (items.isNotEmpty()) {
            upsertItems(items)
        }
    }
}

/** Host-scoped DAO for flat WorkItems, detail snapshots, and shared artifact caches. */
@Dao
interface WorkItemDao {
    @Query("SELECT * FROM work_items WHERE host_profile_id = :hostProfileId ORDER BY updated_at DESC")
    fun observeWorkItems(hostProfileId: String): Flow<List<WorkItemEntity>>

    @Query("SELECT * FROM work_items WHERE host_profile_id = :hostProfileId AND id = :itemId LIMIT 1")
    fun observeWorkItem(hostProfileId: String, itemId: String): Flow<WorkItemEntity?>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertWorkItems(items: List<WorkItemEntity>)

    @Query("DELETE FROM work_items WHERE host_profile_id = :hostProfileId")
    suspend fun clearWorkItemsForHost(hostProfileId: String)

    @Transaction
    suspend fun replaceWorkItemsForHost(hostProfileId: String, items: List<WorkItemEntity>) {
        clearWorkItemsForHost(hostProfileId)
        if (items.isNotEmpty()) {
            upsertWorkItems(items)
        }
    }

    @Query(
        "SELECT * FROM work_item_details " +
            "WHERE host_profile_id = :hostProfileId AND item_id = :itemId LIMIT 1",
    )
    fun observeDetailCache(hostProfileId: String, itemId: String): Flow<WorkItemDetailCacheEntity?>

    @Query(
        "SELECT * FROM work_item_details " +
            "WHERE host_profile_id = :hostProfileId AND item_id = :itemId LIMIT 1",
    )
    suspend fun getDetailCache(hostProfileId: String, itemId: String): WorkItemDetailCacheEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertDetailCache(cache: WorkItemDetailCacheEntity)

    @Query("DELETE FROM work_item_details WHERE host_profile_id = :hostProfileId")
    suspend fun clearDetailsForHost(hostProfileId: String)

    @Query(
        "SELECT * FROM work_item_artifacts " +
            "WHERE host_profile_id = :hostProfileId AND item_id = :itemId " +
            "ORDER BY created_at DESC, filename ASC",
    )
    fun observeArtifacts(hostProfileId: String, itemId: String): Flow<List<WorkItemArtifactEntity>>

    @Query(
        "SELECT * FROM work_item_artifacts " +
            "WHERE host_profile_id = :hostProfileId AND item_id = :itemId AND rel_path = :relPath LIMIT 1",
    )
    suspend fun getArtifact(hostProfileId: String, itemId: String, relPath: String): WorkItemArtifactEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertArtifacts(items: List<WorkItemArtifactEntity>)

    @Query("DELETE FROM work_item_artifacts WHERE host_profile_id = :hostProfileId AND item_id = :itemId")
    suspend fun clearArtifactsForItem(hostProfileId: String, itemId: String)

    @Query("DELETE FROM work_item_artifacts WHERE host_profile_id = :hostProfileId")
    suspend fun clearArtifactsForHost(hostProfileId: String)

    @Transaction
    suspend fun replaceArtifactsForItem(
        hostProfileId: String,
        itemId: String,
        items: List<WorkItemArtifactEntity>,
    ) {
        val prevTextByPath = items.mapNotNull { incoming ->
            getArtifact(hostProfileId, itemId, incoming.relPath)?.cachedTextContent?.let { incoming.relPath to it }
        }.toMap()
        val merged = items.map { incoming ->
            if (incoming.cachedTextContent == null && prevTextByPath.containsKey(incoming.relPath)) {
                incoming.copy(cachedTextContent = prevTextByPath[incoming.relPath])
            } else {
                incoming
            }
        }
        clearArtifactsForItem(hostProfileId, itemId)
        if (merged.isNotEmpty()) {
            upsertArtifacts(merged)
        }
    }
}

/** Host-scoped DAO for SSE `Last-Event-ID` sync cursors. */
@Dao
interface SyncCursorDao {
    @Query("SELECT last_seq FROM sync_cursors WHERE host_profile_id = :hostProfileId AND channel = :channel LIMIT 1")
    suspend fun getCursor(hostProfileId: String, channel: String): Long?

    @Query("SELECT updated_at_ms FROM sync_cursors WHERE host_profile_id = :hostProfileId AND channel = :channel LIMIT 1")
    fun observeCursorUpdatedAtMs(hostProfileId: String, channel: String): Flow<Long?>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertCursor(cursor: SyncCursorEntity)

    @Query("DELETE FROM sync_cursors WHERE host_profile_id = :hostProfileId")
    suspend fun clearCursorsForHost(hostProfileId: String)
}
