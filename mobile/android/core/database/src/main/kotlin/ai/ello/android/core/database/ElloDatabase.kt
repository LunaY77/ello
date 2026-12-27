package ai.ello.android.core.database

import android.content.Context
import androidx.room.Database
import androidx.room.Room
import androidx.room.RoomDatabase
import androidx.room.withTransaction
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Room database caching per-host Ello state for offline viewing and SSE resume.
 *
 * Every table uses `host_profile_id` as the leading column of its composite primary key.
 */
@Database(
    entities = [
        BotFolderEntity::class,
        BotEntity::class,
        SessionEntity::class,
        SessionDelegationEntity::class,
        SessionRecordEntity::class,
        InboxItemEntity::class,
        WorkItemEntity::class,
        WorkItemDetailCacheEntity::class,
        WorkItemArtifactEntity::class,
        SyncCursorEntity::class,
    ],
    version = 2,
    exportSchema = false,
)
abstract class ElloDatabase : RoomDatabase() {
    abstract fun botDao(): BotDao
    abstract fun sessionDao(): SessionDao
    abstract fun inboxDao(): InboxDao
    abstract fun workItemDao(): WorkItemDao
    abstract fun syncCursorDao(): SyncCursorDao
}

/**
 * Atomically purges all cached tables belonging to a single [hostProfileId] inside one
 * Room transaction without affecting any other paired hosts.
 */
@Singleton
class HostCacheCleaner @Inject constructor(
    private val database: ElloDatabase,
) {
    suspend fun clearHost(hostProfileId: String) {
        database.withTransaction {
            database.botDao().clearBotsForHost(hostProfileId)
            database.botDao().clearFoldersForHost(hostProfileId)
            database.sessionDao().clearRecordsForHost(hostProfileId)
            database.sessionDao().clearDelegationsForHost(hostProfileId)
            database.sessionDao().clearSessionsForHost(hostProfileId)
            database.inboxDao().clearAllForHost(hostProfileId)
            database.workItemDao().clearArtifactsForHost(hostProfileId)
            database.workItemDao().clearDetailsForHost(hostProfileId)
            database.workItemDao().clearWorkItemsForHost(hostProfileId)
            database.syncCursorDao().clearCursorsForHost(hostProfileId)
        }
    }
}

@Module
@InstallIn(SingletonComponent::class)
object DatabaseModule {
    @Provides
    @Singleton
    fun provideElloDatabase(@ApplicationContext context: Context): ElloDatabase =
        Room.databaseBuilder(
            context,
            ElloDatabase::class.java,
            "ello_companion.db",
        ).fallbackToDestructiveMigration().build()

    @Provides
    fun provideBotDao(db: ElloDatabase): BotDao = db.botDao()

    @Provides
    fun provideSessionDao(db: ElloDatabase): SessionDao = db.sessionDao()

    @Provides
    fun provideInboxDao(db: ElloDatabase): InboxDao = db.inboxDao()

    @Provides
    fun provideWorkItemDao(db: ElloDatabase): WorkItemDao = db.workItemDao()

    @Provides
    fun provideSyncCursorDao(db: ElloDatabase): SyncCursorDao = db.syncCursorDao()
}
