package ai.ello.android

import ai.ello.android.data.AppForegroundMonitor
import ai.ello.android.data.ApprovalNotifier
import android.app.Application
import dagger.hilt.android.HiltAndroidApp
import javax.inject.Inject

@HiltAndroidApp
class ElloApplication : Application() {

    @Inject
    lateinit var foregroundMonitor: AppForegroundMonitor

    @Inject
    lateinit var approvalNotifier: ApprovalNotifier

    override fun onCreate() {
        super.onCreate()
        registerActivityLifecycleCallbacks(foregroundMonitor)
        approvalNotifier.ensureChannel()
    }
}
