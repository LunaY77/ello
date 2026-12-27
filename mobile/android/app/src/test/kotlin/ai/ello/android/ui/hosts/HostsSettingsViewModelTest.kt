package ai.ello.android.ui.hosts

import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.AgyQuotaBucketView
import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DevicePlatform
import ai.ello.android.core.model.DeviceRole
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.HostInfo
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.UsageByHarnessItemView
import ai.ello.android.core.model.UsageLimitItemView
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.testing.FakeHostSettingsSource
import ai.ello.android.testing.MainDispatcherRule
import ai.ello.android.testing.sampleHostProfile
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import java.time.Instant
import java.time.ZoneOffset

/**
 * Unit tests for `HostsSettingsViewModel` (`12-hosts-usage-settings`):
 * - Multi-host switching across paired autonomous hosts;
 * - Live `ThemeMode` persistence (`跟随` / `浅色` / `深色`) & background alerts toggle;
 * - Dynamic multi-engine 24h usage projection from `/v1/usage` & AGY quota (zero fabricated bars);
 * - Two-step device revocation (`DELETE /v1/devices/{id}`) with local cleanup when revoking self.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class HostsSettingsViewModelTest {

    @get:Rule
    val mainDispatcherRule = MainDispatcherRule()

    @Test
    fun switchesHostsPersistsThemeModeAndTogglesBackgroundAlerts() = runTest(mainDispatcherRule.dispatcher) {
        val hostA = sampleHostProfile("host_a", "MacBook Pro")
        val hostB = sampleHostProfile("host_b", "Studio 工作站")
        val fakeSettings = FakeHostSettingsSource(
            initialHosts = listOf(hostA, hostB),
            initialActiveHost = hostA,
            initialCalmState = CalmConnectionState.Connected,
        )
        fakeSettings.onlineNodesFlow.value = listOf(
            HostInfo(
                hostId = "srv_host_a",
                connectionId = "conn_1",
                displayName = "MacBook Pro",
                os = "macos",
                transport = "direct",
                connectedAt = "2026-12-27T01:00:00Z",
                lastHeartbeatAt = "2026-12-27T05:00:00Z",
            ),
        )

        val vm = HostsSettingsViewModel(fakeSettings)
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
        runCurrent()

        val initial = vm.uiState.value
        assertEquals("host_a", initial.activeHostId)
        assertEquals(2, initial.hostRows.size)
        assertTrue(initial.hostRows[0].isActive)
        assertEquals(StatusDotKind.SUCCESS, initial.hostRows[0].dotKind)
        assertTrue(initial.hostRows[0].subtitle.contains("macOS"))
        assertTrue(initial.hostRows[0].subtitle.contains("Tailscale"))
        assertFalse(initial.hostRows[1].isActive)
        assertEquals(StatusDotKind.IDLE, initial.hostRows[1].dotKind)

        // Switch active host
        vm.switchHost("host_b")
        runCurrent()
        assertEquals("host_b", vm.uiState.value.activeHostId)
        assertTrue(vm.uiState.value.hostRows.first { it.id == "host_b" }.isActive)

        // Persist ThemeMode and background alerts immediately
        vm.setThemeMode(ThemeMode.DARK)
        vm.setBackgroundApprovalAlerts(true)
        runCurrent()
        assertEquals(ThemeMode.DARK, vm.uiState.value.themeMode)
        assertEquals(ThemeMode.DARK, fakeSettings.themeModeFlow.value)
        assertTrue(vm.uiState.value.backgroundApprovalAlerts)
        assertTrue(fakeSettings.bgAlertsFlow.value)

        vm.setThemeMode(ThemeMode.LIGHT)
        runCurrent()
        assertEquals(ThemeMode.LIGHT, fakeSettings.themeModeFlow.value)
    }

    @Test
    fun buildsDynamicMultiEngineUsageWithoutFabricatingEmptyData() = runTest(mainDispatcherRule.dispatcher) {
        val fakeSettings = FakeHostSettingsSource()
        val vm = HostsSettingsViewModel(fakeSettings)
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
        runCurrent()

        // Empty usage must NEVER fabricate fake providers
        assertTrue(vm.uiState.value.usageRows.isEmpty())
        vm.refreshUsage()
        assertEquals(1, fakeSettings.refreshUsageCalls)

        // Populate limits + AGY quota buckets -> dynamically combines multi-provider bars
        val now = Instant.parse("2026-12-27T10:00:00Z")
        val usageReport = UsageReportResponse(
            window = "24h",
            limits = listOf(
                UsageLimitItemView(
                    id = "claude_5h",
                    label = "Claude",
                    harness = "claude",
                    usedPercent = 42.0,
                    resetsAt = "2026-12-27T15:00:00Z",
                ),
                UsageLimitItemView(
                    id = "codex_24h",
                    label = "Codex",
                    harness = "codex",
                    usedPercent = 64.0,
                    resetsAt = "2026-12-27T12:00:00Z",
                ),
            ),
        )
        val agyQuota = AgyQuotaSnapshotView(
            status = "ok",
            buckets = listOf(
                AgyQuotaBucketView(
                    id = "gemini_pro",
                    group = "gemini",
                    label = "Gemini",
                    window = "24h",
                    windowMinutes = 1440,
                    remainingFraction = 0.82,
                    usedPercent = 18,
                    resetsAt = "2026-12-28T00:00:00Z",
                ),
            ),
        )

        val rows = HostsSettingsViewModel.buildEngineUsageRows(
            usageReport = usageReport,
            agyQuota = agyQuota,
            now = now,
            zoneId = ZoneOffset.UTC,
        )
        assertEquals(listOf("Claude", "Codex", "Gemini"), rows.map { it.providerName })
        assertEquals(listOf(42, 64, 18), rows.map { it.usedPercent })
        assertEquals("5 小时后重置", rows[0].resetHint)
        assertEquals("2 小时后重置", rows[1].resetHint)
        assertEquals("明日 00:00 重置", rows[2].resetHint)

        // Fallback to by_harness token shares when no explicit quota limits are returned
        val harnessOnly = UsageReportResponse(
            window = "24h",
            byHarness = listOf(
                UsageByHarnessItemView(harness = "claude", totalTokens = 128_500L, tokenShare = 0.72),
                UsageByHarnessItemView(harness = "codex", totalTokens = 50_000L, tokenShare = 0.28),
            ),
        )
        val harnessRows = HostsSettingsViewModel.buildEngineUsageRows(harnessOnly, null, now, ZoneOffset.UTC)
        assertEquals(listOf("Claude", "Codex"), harnessRows.map { it.providerName })
        assertEquals(listOf(72, 28), harnessRows.map { it.usedPercent })
        assertEquals("128.5K tok", harnessRows[0].resetHint)
    }

    @Test
    fun deviceRevocationRequiresConfirmationAndCleansUpLocalHostWhenRevokingSelf() =
        runTest(mainDispatcherRule.dispatcher) {
            val hostA = sampleHostProfile("host_a", "MacBook Pro").copy(deviceId = "dev_self")
            val hostB = sampleHostProfile("host_b", "Studio 工作站").copy(deviceId = "dev_other_host")
            val fakeSettings = FakeHostSettingsSource(
                initialHosts = listOf(hostA, hostB),
                initialActiveHost = hostA,
            )
            fakeSettings.pairedDevicesFlow.value = listOf(
                DeviceView(
                    id = "dev_other",
                    name = "iPad Pro",
                    role = DeviceRole.UI_CLIENT,
                    tokenPrefix = "01JOTHER",
                    platform = DevicePlatform.WEB,
                    createdAt = "2026-12-18T10:00:00Z",
                ),
                DeviceView(
                    id = "dev_self",
                    name = "Pixel 9 Pro",
                    role = DeviceRole.UI_CLIENT,
                    tokenPrefix = "01JSELF1",
                    platform = DevicePlatform.ANDROID,
                    createdAt = "2026-12-20T10:00:00Z",
                ),
            )

            val vm = HostsSettingsViewModel(fakeSettings)
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
            runCurrent()

            // Current device sorts first and never exposes raw token prefixes in subtitle
            assertEquals("dev_self", vm.uiState.value.deviceRows.first().id)
            assertTrue(vm.uiState.value.deviceRows.first().subtitle.startsWith("本机"))
            assertFalse(vm.uiState.value.deviceRows.first().subtitle.contains("01JSELF1"))

            // 1) Revoke another device -> does NOT remove local active host
            vm.requestRevokeDevice("dev_other")
            runCurrent()
            assertEquals("dev_other", vm.uiState.value.pendingRevokeDevice?.id)

            vm.confirmRevokeDevice()
            runCurrent()
            assertEquals(listOf("dev_other"), fakeSettings.revokedDeviceIds)
            assertTrue(fakeSettings.removedHostIds.isEmpty())
            assertNull(vm.uiState.value.pendingRevokeDevice)

            // 2) Revoke self device -> calls DELETE /v1/devices/dev_self and removes local hostA, falling back to hostB
            vm.requestRevokeDevice("dev_self")
            runCurrent()
            assertNotNull(vm.uiState.value.pendingRevokeDevice)
            assertTrue(vm.uiState.value.pendingRevokeDevice!!.isCurrentDevice)

            vm.confirmRevokeDevice()
            runCurrent()
            assertEquals(listOf("dev_other", "dev_self"), fakeSettings.revokedDeviceIds)
            assertEquals(listOf("host_a"), fakeSettings.removedHostIds)
            assertEquals("host_b", vm.uiState.value.activeHostId)
        }
}
