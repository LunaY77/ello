package ai.ello.android.core.database

import androidx.room.Dao
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.Query
import kotlinx.coroutines.flow.Flow

/** Host-scoped DAO for bots and single-level bot folders. */
@Dao
interface BotDao {
    @Query("SELECT * FROM bot_folders WHERE host_profile_id = :hostProfileId ORDER BY position ASC, name ASC")
    fun observeFolders(hostProfileId: String): Flow<List<BotFolderEntity>>

    @Query("SELECT * FROM bots WHERE host_profile_id = :hostProfileId ORDER BY folder_position ASC, name ASC")
    fun observeBots(hostProfileId: String): Flow<List<BotEntity>>

    @Query("SELECT * FROM bots WHERE host_profile_id = :hostProfileId AND id = :botId LIMIT 1")
    suspend fun getBot(hostProfileId: String, botId: String): BotEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertFolders(folders: List<BotFolderEntity>)

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertBots(bots: List<BotEntity>)

    @Query("DELETE FROM bot_folders WHERE host_profile_id = :hostProfileId")
    suspend fun clearFoldersForHost(hostProfileId: String)

    @Query("DELETE FROM bots WHERE host_profile_id = :hostProfileId")
    suspend fun clearBotsForHost(hostProfileId: String)
}

/** Host-scoped DAO for sessions and chat records. */
@Dao
interface SessionDao {
    @Query("SELECT * FROM sessions WHERE host_profile_id = :hostProfileId AND bot_id = :botId ORDER BY updated_at DESC")
    fun observeSessionsForBot(hostProfileId: String, botId: String): Flow<List<SessionEntity>>

    @Query("SELECT * FROM sessions WHERE host_profile_id = :hostProfileId AND id = :sessionId LIMIT 1")
    suspend fun getSession(hostProfileId: String, sessionId: String): SessionEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertSessions(sessions: List<SessionEntity>)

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
}

/** Host-scoped DAO for read-only work items triage list. */
@Dao
interface WorkItemDao {
    @Query("SELECT * FROM work_items WHERE host_profile_id = :hostProfileId ORDER BY updated_at DESC")
    fun observeWorkItems(hostProfileId: String): Flow<List<WorkItemEntity>>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertWorkItems(items: List<WorkItemEntity>)

    @Query("DELETE FROM work_items WHERE host_profile_id = :hostProfileId")
    suspend fun clearWorkItemsForHost(hostProfileId: String)
}

/** Host-scoped DAO for SSE `Last-Event-ID` sync cursors. */
@Dao
interface SyncCursorDao {
    @Query("SELECT last_seq FROM sync_cursors WHERE host_profile_id = :hostProfileId AND channel = :channel LIMIT 1")
    suspend fun getCursor(hostProfileId: String, channel: String): Long?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertCursor(cursor: SyncCursorEntity)

    @Query("DELETE FROM sync_cursors WHERE host_profile_id = :hostProfileId")
    suspend fun clearCursorsForHost(hostProfileId: String)
}
