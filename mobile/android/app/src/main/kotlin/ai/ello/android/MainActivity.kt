package ai.ello.android

import ai.ello.android.core.designsystem.ElloAppTheme
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.data.ActiveHostCoordinator
import ai.ello.android.navigation.ElloRootApp
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.getValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import dagger.hilt.android.AndroidEntryPoint
import javax.inject.Inject

/** Single-activity edge-to-edge Jetpack Compose host for the Ello Android companion app. */
@AndroidEntryPoint
class MainActivity : ComponentActivity() {

    @Inject
    lateinit var hostCoordinator: ActiveHostCoordinator

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent {
            val themeMode by hostCoordinator.themeMode.collectAsStateWithLifecycle()
            val darkTheme = when (themeMode) {
                ThemeMode.LIGHT -> false
                ThemeMode.DARK -> true
                ThemeMode.SYSTEM -> isSystemInDarkTheme()
            }
            ElloAppTheme(darkTheme = darkTheme) {
                ElloRootApp(hostCoordinator = hostCoordinator)
            }
        }
    }
}
