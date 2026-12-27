package ai.ello.android.navigation

import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloPrimaryTab
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.FloatingCapsuleDock
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.HostAuthInvalidDialog
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.data.ActiveHostCoordinator
import ai.ello.android.ui.chats.BotListScreen
import ai.ello.android.ui.chats.ChatSessionScreen
import ai.ello.android.ui.hosts.HostsDashboardScreen
import ai.ello.android.ui.inbox.InboxHubScreen
import ai.ello.android.ui.onboarding.OnboardingScreen
import ai.ello.android.ui.scanner.QrScannerScreen
import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument

private object Routes {
    const val ONBOARDING = "onboarding"
    const val CHATS = "tab_chats"
    const val INBOX = "tab_inbox"
    const val HOSTS = "tab_hosts"
    const val CHAT_SESSION = "chat/{botId}/{botName}"
    const val QR_SCANNER = "scanner?paste={paste}"

    fun chatSession(botId: String, botName: String): String =
        "chat/${Uri.encode(botId)}/${Uri.encode(botName.removePrefix("@"))}"

    fun scanner(openPaste: Boolean = false): String = "scanner?paste=$openPaste"
}

/**
 * Root navigation shell connecting Onboarding, top-level tabs, ChatSession, QrScanner,
 * borderless Host Switcher sheet, and single-host HTTP 401 isolation dialog.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ElloRootApp(
    hostCoordinator: ActiveHostCoordinator,
) {
    val hosts by hostCoordinator.hosts.collectAsStateWithLifecycle()
    val activeHost by hostCoordinator.activeHost.collectAsStateWithLifecycle()
    val calmState by hostCoordinator.calmConnectionState.collectAsStateWithLifecycle()
    val pendingInboxCount by hostCoordinator.pendingInboxCount.collectAsStateWithLifecycle(initialValue = 0)
    val keystoreResetNotice by hostCoordinator.keystoreResetNotice.collectAsStateWithLifecycle()

    val navController = rememberNavController()
    val navBackStackEntry by navController.currentBackStackEntryAsState()
    val currentRoute = navBackStackEntry?.destination?.route

    var showHostSwitcher by remember { mutableStateOf(false) }
    var dismissedOffline401HostId by remember { mutableStateOf<String?>(null) }

    val isScannerRoute = currentRoute?.startsWith("scanner") == true
    val isOnboardingRoute = currentRoute == Routes.ONBOARDING
    val showBottomBar = hosts.isNotEmpty() && currentRoute in setOf(Routes.CHATS, Routes.INBOX, Routes.HOSTS)

    LaunchedEffect(activeHost?.id, calmState) {
        if (calmState !is CalmConnectionState.Unauthorized401) {
            dismissedOffline401HostId = null
        }
    }

    LaunchedEffect(hosts.isEmpty(), currentRoute) {
        if (hosts.isEmpty() && currentRoute != null && !isOnboardingRoute && !isScannerRoute) {
            navController.navigate(Routes.ONBOARDING) {
                popUpTo(0) { inclusive = true }
                launchSingleTop = true
            }
        } else if (hosts.isNotEmpty() && isOnboardingRoute) {
            navController.navigate(Routes.CHATS) {
                popUpTo(Routes.ONBOARDING) { inclusive = true }
                launchSingleTop = true
            }
        }
    }

    val selectedDockTab = when (currentRoute) {
        Routes.INBOX -> ElloPrimaryTab.TASKS
        Routes.HOSTS -> ElloPrimaryTab.NOW
        else -> ElloPrimaryTab.BOTS
    }

    Box(modifier = Modifier.fillMaxSize()) {
        Scaffold(
            containerColor = MaterialTheme.colorScheme.background,
            bottomBar = {
                if (showBottomBar) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .navigationBarsPadding()
                            .padding(horizontal = 16.dp, vertical = 10.dp),
                    ) {
                        FloatingCapsuleDock(
                            selectedTab = selectedDockTab,
                            needsYouCount = pendingInboxCount,
                            onSelectTab = { tab ->
                                val targetRoute = when (tab) {
                                    ElloPrimaryTab.NOW -> Routes.HOSTS
                                    ElloPrimaryTab.BOTS -> Routes.CHATS
                                    ElloPrimaryTab.TASKS -> Routes.INBOX
                                }
                                if (currentRoute != targetRoute) {
                                    navController.navigate(targetRoute) {
                                        popUpTo(Routes.CHATS) { saveState = true }
                                        launchSingleTop = true
                                        restoreState = true
                                    }
                                }
                            },
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
            },
        ) { innerPadding ->
            NavHost(
                navController = navController,
                startDestination = if (hosts.isEmpty()) Routes.ONBOARDING else Routes.CHATS,
                modifier = Modifier
                    .fillMaxSize()
                    .then(
                        if (isScannerRoute || isOnboardingRoute) {
                            Modifier
                        } else {
                            Modifier
                                .statusBarsPadding()
                                .padding(bottom = innerPadding.calculateBottomPadding())
                        },
                    ),
            ) {
                composable(Routes.ONBOARDING) {
                    OnboardingScreen(
                        onOpenScanner = { navController.navigate(Routes.scanner(openPaste = false)) },
                        onOpenPasteUri = { navController.navigate(Routes.scanner(openPaste = true)) },
                    )
                }
                composable(Routes.CHATS) {
                    BotListScreen(
                        onOpenHostSwitcher = { showHostSwitcher = true },
                        onOpenBotChat = { botId, botName ->
                            navController.navigate(Routes.chatSession(botId, botName))
                        },
                    )
                }
                composable(Routes.INBOX) {
                    InboxHubScreen()
                }
                composable(Routes.HOSTS) {
                    HostsDashboardScreen(
                        onOpenScanner = { navController.navigate(Routes.scanner(openPaste = false)) },
                    )
                }
                composable(
                    route = Routes.CHAT_SESSION,
                    arguments = listOf(
                        navArgument("botId") { type = NavType.StringType },
                        navArgument("botName") { type = NavType.StringType },
                    ),
                ) { entry ->
                    val botId = Uri.decode(entry.arguments?.getString("botId").orEmpty())
                    val botName = Uri.decode(entry.arguments?.getString("botName").orEmpty())
                    ChatSessionScreen(
                        botId = botId,
                        botName = botName,
                        onBack = { navController.popBackStack() },
                        onRetrySync = hostCoordinator::retrySync,
                    )
                }
                composable(
                    route = Routes.QR_SCANNER,
                    arguments = listOf(
                        navArgument("paste") {
                            type = NavType.BoolType
                            defaultValue = false
                        },
                    ),
                ) { entry ->
                    val openPaste = entry.arguments?.getBoolean("paste") ?: false
                    QrScannerScreen(
                        openPasteImmediately = openPaste,
                        onBack = { navController.popBackStack() },
                        onPairedSuccess = {
                            navController.navigate(Routes.CHATS) {
                                popUpTo(0) { inclusive = true }
                                launchSingleTop = true
                            }
                        },
                    )
                }
            }
        }

        // Single-host HTTP 401 isolation modal covering the floating Dock
        val authHost = activeHost
        if (
            calmState is CalmConnectionState.Unauthorized401 &&
            authHost != null &&
            dismissedOffline401HostId != authHost.id &&
            !isScannerRoute
        ) {
            HostAuthInvalidDialog(
                hostName = authHost.serverName,
                hasOtherHosts = hosts.size > 1,
                onRescanQr = { navController.navigate(Routes.scanner(openPaste = false)) },
                onSecondaryAction = {
                    if (hosts.size > 1) {
                        showHostSwitcher = true
                    } else {
                        dismissedOffline401HostId = authHost.id
                    }
                },
            )
        }

        // Borderless Keystore recovery modal if OEM ROM update corrupted the Tink keyset
        if (keystoreResetNotice && !isScannerRoute) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(MaterialTheme.colorScheme.scrim)
                    .padding(horizontal = 24.dp),
                contentAlignment = Alignment.Center,
            ) {
                BorderlessListGroup(
                    containerColor = ElloTheme.colors.surfaceFloating,
                    contentPadding = PaddingValues(22.dp),
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        StatusDot(kind = StatusDotKind.WARNING)
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = "本地加密凭据已安全重置",
                            style = MaterialTheme.typography.titleLarge,
                            color = MaterialTheme.colorScheme.onSurface,
                        )
                    }
                    Spacer(Modifier.height(16.dp))
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        ElloPrimaryButton(
                            text = "重新扫码配对",
                            onClick = {
                                hostCoordinator.dismissKeystoreResetNotice()
                                navController.navigate(Routes.scanner(openPaste = false))
                            },
                            modifier = Modifier.fillMaxWidth(),
                        )
                        ElloSecondaryButton(
                            text = "稍后处理",
                            onClick = hostCoordinator::dismissKeystoreResetNotice,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
            }
        }
    }

    if (showHostSwitcher) {
        ModalBottomSheet(
            onDismissRequest = { showHostSwitcher = false },
            containerColor = ElloTheme.colors.surfaceFloating,
            scrimColor = MaterialTheme.colorScheme.scrim,
            tonalElevation = 0.dp,
            shape = RoundedCornerShape(
                topStart = ElloRadii.ModalAndDeckCard,
                topEnd = ElloRadii.ModalAndDeckCard,
            ),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .padding(horizontal = 16.dp, vertical = 8.dp),
            ) {
                Text(
                    text = "切换主机",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 6.dp),
                )
                Spacer(Modifier.height(8.dp))
                BorderlessListGroup(containerColor = ElloTheme.colors.wellSurface) {
                    hosts.forEachIndexed { index, host ->
                        if (index > 0) {
                            IndentedHairlineDivider(startIndent = HairlineIndents.StatusDot7)
                        }
                        val isCurrent = host.id == activeHost?.id
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 52.dp)
                                .clickable {
                                    showHostSwitcher = false
                                    hostCoordinator.switchHost(host.id)
                                }
                                .padding(horizontal = 16.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                StatusDot(kind = if (isCurrent) StatusDotKind.SUCCESS else StatusDotKind.IDLE)
                                Spacer(Modifier.width(12.dp))
                                Text(
                                    text = host.serverName,
                                    style = MaterialTheme.typography.titleSmall,
                                    color = MaterialTheme.colorScheme.onSurface,
                                )
                            }
                            if (isCurrent) {
                                Icon(
                                    imageVector = Icons.Rounded.Check,
                                    contentDescription = "当前活跃主机",
                                    tint = ElloTheme.colors.link,
                                )
                            }
                        }
                    }
                }
                Spacer(Modifier.height(14.dp))
                ElloSecondaryButton(
                    text = "扫码配对新主机",
                    onClick = {
                        showHostSwitcher = false
                        navController.navigate(Routes.scanner(openPaste = false))
                    },
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(18.dp))
            }
        }
    }
}
