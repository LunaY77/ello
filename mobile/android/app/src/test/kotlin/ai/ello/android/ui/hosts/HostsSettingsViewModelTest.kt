package ai.ello.android.ui.hosts

import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.AgyQuotaBucketView
import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DevicePlatform
import ai.ello.android.core.model.DeviceRole
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.ElloJson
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

    @Test
    fun realGoUsagePayloadFiltersConcurrentRunsDeduplicatesAgyBucketsAndShowsByHarness() {
        val now = Instant.parse("2026-12-27T10:00:00Z")
        // Real Go GET /v1/usage JSON matching server/biz/service/session/usage.go
        val realUsageJson = """
            {
              "window": "24h",
              "total_tokens": 125000,
              "cost_usd_est": 0.42,
              "run_count": 6,
              "by_harness": [
                {"harness": "native", "total_tokens": 95000, "cost_usd_est": 0.30, "token_share": 0.76, "run_count": 4},
                {"harness": "claude_code", "total_tokens": 30000, "cost_usd_est": 0.12, "token_share": 0.24, "run_count": 2},
                {"harness": "codex", "total_tokens": 0, "cost_usd_est": 0.0, "token_share": 0.0, "run_count": 0}
              ],
              "limits": [
                {"id": "native_concurrency", "label": "Ello Native 并发", "harness": "native", "used": 0, "limit": 4, "unit": "concurrent_runs", "used_percent": 0},
                {"id": "claude_concurrency", "label": "Claude 并发", "harness": "claude_code", "used": 0, "limit": 2, "unit": "concurrent_runs", "used_percent": 0},
                {"id": "codex_concurrency", "label": "Codex 并发", "harness": "codex", "used": 0, "limit": 2, "unit": "concurrent_runs", "used_percent": 0},
                {"id": "gemini_concurrency", "label": "Gemini 并发", "harness": "gemini", "used": 0, "limit": 2, "unit": "concurrent_runs", "used_percent": 0},
                {"id": "agy_concurrency", "label": "AGY 并发", "harness": "agy", "used": 0, "limit": 2, "unit": "concurrent_runs", "used_percent": 0},
                {"id": "agy:claude_sonnet", "label": "Claude · Claude Sonnet", "harness": "agy", "used": 38, "limit": 100, "unit": "quota_percent", "used_percent": 38, "resets_at": "2026-12-27T15:00:00Z"}
              ]
            }
        """.trimIndent()
        val realAgyJson = """
            {
              "status": "ok",
              "buckets": [
                {"id": "claude_sonnet", "group": "Claude", "label": "Claude Sonnet", "window": "5h", "window_minutes": 300, "remaining_fraction": 0.62, "used_percent": 38, "resets_at": "2026-12-27T15:00:00Z"}
              ]
            }
        """.trimIndent()

        val usageReport = ElloJson.decodeFromString(UsageReportResponse.serializer(), realUsageJson)
        val agyQuota = ElloJson.decodeFromString(AgyQuotaSnapshotView.serializer(), realAgyJson)
        val rows = HostsSettingsViewModel.buildEngineUsageRows(usageReport, agyQuota, now, ZoneOffset.UTC)

        // 0 concurrent_runs rows, 1 deduplicated AGY quota row (NOT 2!), + 2 active by_harness rows
        assertFalse("concurrent_runs must be filtered out", rows.any { it.providerName.contains("并发") })
        assertEquals(1, rows.count { it.id == "quota_claude_sonnet" })
        assertEquals(3, rows.size)
        assertEquals("Claude Sonnet", rows[0].providerName)
        assertEquals(38, rows[0].usedPercent)
        assertEquals("5 小时后重置", rows[0].resetHint)
        assertEquals("Ello Native", rows[1].providerName)
        assertEquals(76, rows[1].usedPercent)
        assertTrue(rows[1].resetHint.contains("95.0K tok"))
        assertEquals("Claude", rows[2].providerName)
        assertEquals(24, rows[2].usedPercent)
    }

    @Test
    fun offlineOr401DeadHostCanBeRemovedLocallyWithoutAffectingOtherHostsAndPermissionDenialKeepsAlertOff() =
        runTest(mainDispatcherRule.dispatcher) {
            val hostDead = sampleHostProfile("host_dead", "已卸载旧电脑").copy(deviceId = "dev_dead")
            val hostAlive = sampleHostProfile("host_alive", "Studio 主力机").copy(deviceId = "dev_alive")
            val fakeSettings = FakeHostSettingsSource(
                initialHosts = listOf(hostDead, hostAlive),
                initialActiveHost = hostDead,
                initialCalmState = CalmConnectionState.Unauthorized401("host_dead"),
            )
            fakeSettings.canPostNotificationsResult = false

            val vm = HostsSettingsViewModel(fakeSettings)
            backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { vm.uiState.collect {} }
            runCurrent()

            // Trying to enable alerts when OS permission is denied keeps toggle OFF
            vm.setBackgroundApprovalAlerts(true)
            runCurrent()
            assertFalse(vm.uiState.value.backgroundApprovalAlerts)
            assertNotNull(vm.uiState.value.errorMessage)

            // 401/offline host exposes local-only removal directly and preserves hostAlive
            vm.requestRemoveHost("host_dead")
            runCurrent()
            val pending = vm.uiState.value.pendingRemoveHost
            assertNotNull(pending)
            assertFalse("401 dead host must not require remote unbind", pending!!.canTryRemoteUnbind)

            vm.confirmRemoveHost(localOnly = true)
            runCurrent()
            assertEquals(listOf("host_dead"), fakeSettings.removedLocallyHostIds)
            assertTrue(fakeSettings.revokedHostDevices.isEmpty())
            assertEquals(listOf("host_alive"), vm.uiState.value.hostRows.map { it.id })
            assertEquals("host_alive", vm.uiState.value.activeHostId)
        }
}
