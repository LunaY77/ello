package ai.ello.android.data

import android.app.Activity
import android.app.Application
import android.os.Bundle
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/** Observable process foreground/background transitions consumed by sync recovery. */
interface ForegroundObserver {
    val isForeground: StateFlow<Boolean>
    val foregroundEvents: SharedFlow<Unit>
}

/**
 * Zero-dependency process foreground tracker backed by [Application.ActivityLifecycleCallbacks].
 *
 * Emits on [foregroundEvents] strictly when `startedCount` transitions `0 -> 1` after an initial
 * activity start, ignoring configuration changes (rotation / dark-mode toggle) so recovery checks
 * only run on genuine background-to-foreground returns.
 */
@Singleton
class AppForegroundMonitor @Inject constructor() :
    ForegroundObserver,
    Application.ActivityLifecycleCallbacks {

    private val _isForeground = MutableStateFlow(false)
    override val isForeground: StateFlow<Boolean> = _isForeground.asStateFlow()

    private val _foregroundEvents = MutableSharedFlow<Unit>(extraBufferCapacity = 4)
    override val foregroundEvents: SharedFlow<Unit> = _foregroundEvents.asSharedFlow()

    private var startedCount: Int = 0
    private var hasStartedOnce: Boolean = false
    private var isChangingConfigurations: Boolean = false

    override fun onActivityStarted(activity: Activity) {
        val wasZero = startedCount == 0
        startedCount += 1
        if (wasZero) {
            _isForeground.value = true
            if (hasStartedOnce && !isChangingConfigurations) {
                _foregroundEvents.tryEmit(Unit)
            }
            hasStartedOnce = true
            isChangingConfigurations = false
        }
    }

    override fun onActivityStopped(activity: Activity) {
        isChangingConfigurations = activity.isChangingConfigurations
        startedCount = (startedCount - 1).coerceAtLeast(0)
        if (startedCount == 0 && !isChangingConfigurations) {
            _isForeground.value = false
        }
    }

    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) = Unit
    override fun onActivityResumed(activity: Activity) = Unit
    override fun onActivityPaused(activity: Activity) = Unit
    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) = Unit
    override fun onActivityDestroyed(activity: Activity) = Unit
}
