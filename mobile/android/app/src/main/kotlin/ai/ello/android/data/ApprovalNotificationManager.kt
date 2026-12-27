package ai.ello.android.data

import ai.ello.android.MainActivity
import ai.ello.android.R
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import android.Manifest
import android.annotation.SuppressLint
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import dagger.hilt.android.qualifiers.ApplicationContext
import java.util.concurrent.atomic.AtomicLong
import javax.inject.Inject
import javax.inject.Singleton

/** Deep-link navigation target extracted from an approval arrival notification tap. */
data class ApprovalDeepLink(
    val hostProfileId: String,
    val inboxItemId: String,
    val nonce: Long = nonceGenerator.incrementAndGet(),
) {
    companion object {
        private val nonceGenerator = AtomicLong(0L)
    }
}

/** Platform boundary for dispatching and cancelling Android system approval notifications. */
interface ApprovalNotifier {
    fun ensureChannel()
    fun canPostNotifications(): Boolean
    fun notifyNewApproval(
        hostProfileId: String,
        hostName: String,
        botName: String,
        item: InboxItemView,
    )

    fun cancelApproval(hostProfileId: String, inboxItemId: String)
    fun cancelAllForHost(hostProfileId: String)
}

/**
 * Pure coordinator managing cold-start pending baseline seeding, strict per-`inboxItemId`
 * deduplication, newly-arrived approval alerts, and automatic notification cancellation when
 * items resolve on mobile, desktop, or CLI.
 */
@Singleton
class ApprovalNotificationCoordinator @Inject constructor(
    private val notifier: ApprovalNotifier,
) {
    private val lock = Any()
    private val seededHosts = HashSet<String>()
    private val knownPendingIdsByHost = HashMap<String, Set<String>>()
    private val notifiedIdsByHost = HashMap<String, MutableSet<String>>()

    /**
     * Reconciles a fresh pending Inbox snapshot for [hostProfileId]:
     * - First snapshot per host records existing pending IDs as the cold-start baseline without
     *   emitting notifications (preventing cold-start notification storms);
     * - Subsequent snapshots auto-cancel any previously notified IDs that left `PENDING` and
     *   notify strictly newly arrived `PENDING` approvals when [alertsEnabled] and OS permission allow.
     */
    fun onPendingInboxSnapshot(
        hostProfileId: String,
        hostName: String,
        botNamesById: Map<String, String>,
        pendingItems: List<InboxItemView>,
        alertsEnabled: Boolean,
    ) {
        val actionable = pendingItems.filter { it.state.isActionablePending }
        val currentIds = actionable.mapTo(LinkedHashSet()) { it.id }

        val toCancel: List<String>
        val toNotify: List<InboxItemView>

        synchronized(lock) {
            if (hostProfileId !in seededHosts) {
                seededHosts += hostProfileId
                knownPendingIdsByHost[hostProfileId] = currentIds
                return
            }

            val prevKnown = knownPendingIdsByHost[hostProfileId].orEmpty()
            val notified = notifiedIdsByHost.getOrPut(hostProfileId) { LinkedHashSet() }

            toCancel = notified.filter { it !in currentIds }
            notified.removeAll(toCancel.toSet())

            val newlyArrived = actionable.filter { it.id !in prevKnown }
            knownPendingIdsByHost[hostProfileId] = currentIds

            if (alertsEnabled && notifier.canPostNotifications()) {
                toNotify = newlyArrived.filter { it.id !in notified }
                toNotify.forEach { notified += it.id }
            } else {
                toNotify = emptyList()
            }
        }

        for (resolvedId in toCancel) {
            notifier.cancelApproval(hostProfileId, resolvedId)
        }
        for (item in toNotify) {
            val botName = (botNamesById[item.botId] ?: item.botId).removePrefix("@")
            notifier.notifyNewApproval(
                hostProfileId = hostProfileId,
                hostName = hostName,
                botName = botName,
                item = item,
            )
        }
    }

    /** Immediately cancels the system notification for a single resolved approval item. */
    fun onApprovalResolved(hostProfileId: String, inboxItemId: String) {
        val shouldCancel = synchronized(lock) {
            knownPendingIdsByHost[hostProfileId] =
                knownPendingIdsByHost[hostProfileId].orEmpty() - inboxItemId
            notifiedIdsByHost[hostProfileId]?.remove(inboxItemId) == true
        }
        if (shouldCancel) {
            notifier.cancelApproval(hostProfileId, inboxItemId)
        }
    }

    /** Cancels all active notifications across all hosts when the user turns off arrival alerts. */
    fun onAlertsDisabled() {
        val hostIds = synchronized(lock) {
            val ids = notifiedIdsByHost.keys.toList()
            notifiedIdsByHost.clear()
            ids
        }
        for (hostId in hostIds) {
            notifier.cancelAllForHost(hostId)
        }
    }

    /** Clears all baseline state and cancels notifications when a host is removed or re-paired. */
    fun onHostRemoved(hostProfileId: String) {
        synchronized(lock) {
            seededHosts -= hostProfileId
            knownPendingIdsByHost.remove(hostProfileId)
            notifiedIdsByHost.remove(hostProfileId)
        }
        notifier.cancelAllForHost(hostProfileId)
    }
}

/**
 * Android [NotificationCompat] / [NotificationManagerCompat] implementation of [ApprovalNotifier].
 *
 * Uses `ello_approvals` (`IMPORTANCE_HIGH`), strips credential patterns before displaying text,
 * tags every notification by `(hostProfileId, inboxItemId)` to avoid ID collisions, and attaches
 * a `FLAG_UPDATE_CURRENT | FLAG_IMMUTABLE` [PendingIntent] deep-linking straight to `MobileDeck`.
 */
@Singleton
class AndroidApprovalNotifier @Inject constructor(
    @ApplicationContext private val context: Context,
) : ApprovalNotifier {

    private val activeTagsByHost = HashMap<String, MutableSet<String>>()

    override fun ensureChannel() {
        val manager = context.getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            "审批到达通知",
            NotificationManager.IMPORTANCE_HIGH,
        ).apply {
            description = "当新的 Bot 审批或待拍板请求到达时立即提醒"
        }
        manager.createNotificationChannel(channel)
    }

    override fun canPostNotifications(): Boolean {
        val manager = NotificationManagerCompat.from(context)
        if (!manager.areNotificationsEnabled()) return false
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(
                context,
                Manifest.permission.POST_NOTIFICATIONS,
            ) == PackageManager.PERMISSION_GRANTED
            if (!granted) return false
        }
        return true
    }

    @SuppressLint("MissingPermission")
    override fun notifyNewApproval(
        hostProfileId: String,
        hostName: String,
        botName: String,
        item: InboxItemView,
    ) {
        if (!canPostNotifications()) return
        ensureChannel()

        val tag = notificationTag(hostProfileId, item.id)
        val notificationId = tag.hashCode()
        val intent = Intent(context, MainActivity::class.java).apply {
            action = ACTION_OPEN_APPROVAL_DECK
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            putExtra(EXTRA_HOST_PROFILE_ID, hostProfileId)
            putExtra(EXTRA_INBOX_ITEM_ID, item.id)
        }
        val pendingIntent = PendingIntent.getActivity(
            context,
            notificationId,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val cleanBotName = botName.removePrefix("@").ifBlank { "Ello Bot" }
        val title = "$cleanBotName · ${kindLabel(item.kind)}"
        val safeBody = sanitizeNotificationSummary(item.title.ifBlank { item.summary })

        val notification = NotificationCompat.Builder(context, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_launcher_foreground)
            .setContentTitle(title)
            .setContentText(safeBody)
            .setSubText(hostName)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setAutoCancel(true)
            .setContentIntent(pendingIntent)
            .build()

        runCatching {
            NotificationManagerCompat.from(context).notify(tag, notificationId, notification)
            synchronized(activeTagsByHost) {
                activeTagsByHost.getOrPut(hostProfileId) { LinkedHashSet() } += tag
            }
        }
    }

    override fun cancelApproval(hostProfileId: String, inboxItemId: String) {
        val tag = notificationTag(hostProfileId, inboxItemId)
        runCatching {
            NotificationManagerCompat.from(context).cancel(tag, tag.hashCode())
        }
        synchronized(activeTagsByHost) {
            activeTagsByHost[hostProfileId]?.remove(tag)
        }
    }

    override fun cancelAllForHost(hostProfileId: String) {
        val tags = synchronized(activeTagsByHost) {
            activeTagsByHost.remove(hostProfileId)?.toList().orEmpty()
        }
        val manager = NotificationManagerCompat.from(context)
        for (tag in tags) {
            runCatching { manager.cancel(tag, tag.hashCode()) }
        }
    }

    companion object {
        const val CHANNEL_ID = "ello_approvals"
        const val ACTION_OPEN_APPROVAL_DECK = "ai.ello.android.action.OPEN_APPROVAL_DECK"
        const val EXTRA_HOST_PROFILE_ID = "extra_host_profile_id"
        const val EXTRA_INBOX_ITEM_ID = "extra_inbox_item_id"

        private val elloTokenPattern = Regex("ello_(?:dev|run|srv)_[A-Za-z0-9._-]+")
        private val bearerTokenPattern = Regex("(?i)Bearer\\s+[A-Za-z0-9._~+/=-]+")
        private val apiKeyPattern = Regex("\\b(?:sk|ghp|gho|glpat)-[A-Za-z0-9_-]{8,}\\b")

        internal fun notificationTag(hostProfileId: String, inboxItemId: String): String =
            "$hostProfileId:$inboxItemId"

        internal fun sanitizeNotificationSummary(raw: String): String {
            val cleaned = raw.trim()
                .replace(elloTokenPattern, "[已脱敏]")
                .replace(bearerTokenPattern, "Bearer [已脱敏]")
                .replace(apiKeyPattern, "[已脱敏]")
                .replace(Regex("\\s+"), " ")
            return cleaned.take(120).ifBlank { "有一条新的待确认审批，点击查看详情" }
        }

        internal fun kindLabel(kind: InboxKind): String = when (kind) {
            InboxKind.CMD -> "命令执行审批"
            InboxKind.CHOICE -> "待你处理"
            InboxKind.BOT_OFFER -> "新建 Bot 提案"
            InboxKind.SOUL_EDIT -> "人设修改"
            InboxKind.BROWSER_HANDOFF -> "桌面浏览器接力"
            InboxKind.BROWSER_WRITE -> "浏览器写操作审批"
            InboxKind.COMPUTER_FOREGROUND -> "桌面应用操作审批"
            InboxKind.MEMORY_CANDIDATE -> "长期记忆入库"
            InboxKind.FAIL -> "运行异常需处理"
            InboxKind.UNKNOWN -> "审批通知"
        }
    }
}
