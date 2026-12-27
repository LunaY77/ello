package ai.ello.android

import ai.ello.android.core.designsystem.ElloAppTheme
import ai.ello.android.data.ActiveHostCoordinator
import ai.ello.android.data.AndroidApprovalNotifier
import ai.ello.android.navigation.ElloRootApp
import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.annotation.DrawableRes
import androidx.compose.runtime.getValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import dagger.hilt.android.AndroidEntryPoint
import javax.inject.Inject

/**
 * Static reference table keeping all bundled `drawable-nodpi` preset Bot avatars reachable
 * under R8 `isShrinkResources = true`.
 */
object BotAvatarDrawableCatalog {
    @DrawableRes
    val ALL_PRESETS: IntArray = intArrayOf(
        R.drawable.avatar_01_lead,
        R.drawable.avatar_02_researcher,
        R.drawable.avatar_03_designer,
        R.drawable.avatar_04_acceptance,
        R.drawable.avatar_05_ops,
        R.drawable.avatar_06_backend,
        R.drawable.avatar_07_frontend,
        R.drawable.avatar_08_reviewer,
        R.drawable.avatar_09_security,
        R.drawable.avatar_10_studio,
    )
}

/** Single-activity edge-to-edge Jetpack Compose host for the Ello Android companion app. */
@AndroidEntryPoint
class MainActivity : ComponentActivity() {

    @Inject
    lateinit var hostCoordinator: ActiveHostCoordinator

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // Touch static preset resource array so R8 resource shrinking retains all 10 preset avatars.
        check(BotAvatarDrawableCatalog.ALL_PRESETS.isNotEmpty())
        if (savedInstanceState == null) {
            handleApprovalDeepLinkIntent(intent)
        }
        enableEdgeToEdge()
        setContent {
            val themeMode by hostCoordinator.themeMode.collectAsStateWithLifecycle()
            ElloAppTheme(themeMode = themeMode) {
                ElloRootApp(hostCoordinator = hostCoordinator)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleApprovalDeepLinkIntent(intent)
    }

    private fun handleApprovalDeepLinkIntent(intent: Intent?) {
        if (intent == null) return
        val hostProfileId = intent.getStringExtra(AndroidApprovalNotifier.EXTRA_HOST_PROFILE_ID)
            ?.trim()
            ?.takeIf { it.isNotEmpty() }
        val inboxItemId = intent.getStringExtra(AndroidApprovalNotifier.EXTRA_INBOX_ITEM_ID)
            ?.trim()
            ?.takeIf { it.isNotEmpty() }
        if (hostProfileId != null && inboxItemId != null) {
            hostCoordinator.submitApprovalDeepLink(hostProfileId, inboxItemId)
            intent.removeExtra(AndroidApprovalNotifier.EXTRA_HOST_PROFILE_ID)
            intent.removeExtra(AndroidApprovalNotifier.EXTRA_INBOX_ITEM_ID)
        }
    }
}
