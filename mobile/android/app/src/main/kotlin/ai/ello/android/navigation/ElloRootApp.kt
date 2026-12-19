package ai.ello.android.navigation

import ai.ello.android.core.designsystem.ElloPrimaryButton
import ai.ello.android.core.designsystem.ElloSecondaryButton
import ai.ello.android.core.designsystem.ElloTagPill
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.SecuritySurfaceCard
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.SyncConnectionState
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
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.Inbox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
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

private data class BottomTabItem(
    val route: String,
    val label: String,
    val icon: ImageVector,
)

/**
 * Root navigation container wiring Onboarding, the 3-Tab shell (对话 / 待我处理 / 主机),
 * detail screens (ChatSession / QrScanner), Host Switcher sheet, and HTTP 401 modal.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ElloRootApp(
    hostCoordinator: ActiveHostCoordinator,
) {
    val hosts by hostCoordinator.hosts.collectAsStateWithLifecycle()
    val activeHost by hostCoordinator.activeHost.collectAsStateWithLifecycle()
    val connectionState by hostCoordinator.connectionState.collectAsStateWithLifecycle()
    val pendingInboxCount by hostCoordinator.pendingInboxCount.collectAsStateWithLifecycle(initialValue = 0)
    val keystoreResetNotice by hostCoordinator.keystoreResetNotice.collectAsStateWithLifecycle()

    val navController = rememberNavController()
    val navBackStackEntry by navController.currentBackStackEntryAsState()
    val currentRoute = navBackStackEntry?.destination?.route

    var showHostSwitcher by remember { mutableStateOf(false) }

    val bottomTabs = remember {
        listOf(
            BottomTabItem(Routes.CHATS, "对话", Icons.Outlined.ChatBubbleOutline),
            BottomTabItem(Routes.INBOX, "待我处理", Icons.Outlined.Inbox),
            BottomTabItem(Routes.HOSTS, "主机", Icons.Outlined.Dns),
        )
    }

    val isScannerRoute = currentRoute?.startsWith("scanner") == true
    val isOnboardingRoute = currentRoute == Routes.ONBOARDING
    val showBottomBar = hosts.isNotEmpty() && currentRoute in setOf(Routes.CHATS, Routes.INBOX, Routes.HOSTS)

    // Redirect cleanly between Onboarding and Chats whenever paired host count changes.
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

    Box(modifier = Modifier.fillMaxSize()) {
        Scaffold(
            containerColor = MaterialTheme.colorScheme.background,
            bottomBar = {
                if (showBottomBar) {
                    ElloBottomNavBar(
                        tabs = bottomTabs,
                        currentRoute = currentRoute,
                        pendingInboxCount = pendingInboxCount,
                        onSelectTab = { route ->
                            if (currentRoute != route) {
                                navController.navigate(route) {
                                    popUpTo(Routes.CHATS) { saveState = true }
                                    launchSingleTop = true
                                    restoreState = true
                                }
                            }
                        },
                    )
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

        // Monochrome HTTP 401 revoked-token modal (stops backoff reconnect & preserves other hosts)
        if (connectionState is SyncConnectionState.Unauthorized401 && activeHost != null && !isScannerRoute) {
            TokenRevoked401Overlay(
                host = activeHost!!,
                hasOtherHosts = hosts.size > 1,
                onSwitchHost = { showHostSwitcher = true },
                onRescan = { navController.navigate(Routes.scanner(openPaste = false)) },
            )
        }

        // Monochrome Keystore recovery modal if OEM ROM update corrupted the Tink keyset
        if (keystoreResetNotice && !isScannerRoute) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(Color(0x99000000))
                    .padding(horizontal = 24.dp),
                contentAlignment = Alignment.Center,
            ) {
                SecuritySurfaceCard {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        StatusDot(kind = StatusDotKind.WARNING)
                        Spacer(Modifier.width(8.dp))
                        Text(
                            text = "本地加密凭据已安全重置",
                            style = MaterialTheme.typography.titleMedium,
                            color = MaterialTheme.colorScheme.onBackground,
                        )
                    }
                    Spacer(Modifier.height(14.dp))
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        ElloSecondaryButton(
                            text = "关闭",
                            onClick = hostCoordinator::dismissKeystoreResetNotice,
                            modifier = Modifier.weight(1f),
                        )
                        ElloPrimaryButton(
                            text = "重新扫码",
                            onClick = {
                                hostCoordinator.dismissKeystoreResetNotice()
                                navController.navigate(Routes.scanner(openPaste = false))
                            },
                            modifier = Modifier.weight(1f),
                        )
                    }
                }
            }
        }
    }

    if (showHostSwitcher) {
        ModalBottomSheet(
            onDismissRequest = { showHostSwitcher = false },
            containerColor = MaterialTheme.colorScheme.surfaceContainerHigh,
            shape = RoundedCornerShape(topStart = 18.dp, topEnd = 18.dp),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 18.dp, vertical = 8.dp),
            ) {
                Text(
                    text = "切换主脑",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onBackground,
                )
                Spacer(Modifier.height(10.dp))
                hosts.forEach { host ->
                    val isCurrent = host.id == activeHost?.id
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .clickable {
                                showHostSwitcher = false
                                hostCoordinator.switchHost(host.id)
                            }
                            .padding(vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            StatusDot(kind = if (isCurrent) StatusDotKind.SUCCESS else StatusDotKind.IDLE)
                            Spacer(Modifier.width(10.dp))
                            Text(
                                text = host.serverName,
                                style = MaterialTheme.typography.bodyLarge,
                                color = MaterialTheme.colorScheme.onBackground,
                            )
                        }
                        if (isCurrent) {
                            ElloTagPill(text = "当前")
                        }
                    }
                }
                Spacer(Modifier.height(10.dp))
                ElloSecondaryButton(
                    text = "+ 扫码添加主脑",
                    onClick = {
                        showHostSwitcher = false
                        navController.navigate(Routes.scanner(openPaste = false))
                    },
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(24.dp))
            }
        }
    }
}

/** 62dp monochrome 3-Tab BottomBar with `52x28dp` active pill and Inbox pending count badge. */
@Composable
private fun ElloBottomNavBar(
    tabs: List<BottomTabItem>,
    currentRoute: String?,
    pendingInboxCount: Int,
    onSelectTab: (String) -> Unit,
) {
    val elloColors = ElloTheme.colors
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(MaterialTheme.colorScheme.surfaceContainer)
            .navigationBarsPadding(),
    ) {
        HorizontalDivider(thickness = 1.dp, color = MaterialTheme.colorScheme.outlineVariant)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(62.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            tabs.forEach { tab ->
                val selected = currentRoute == tab.route
                Column(
                    modifier = Modifier
                        .weight(1f)
                        .clickable { onSelectTab(tab.route) }
                        .padding(vertical = 6.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .width(52.dp)
                            .height(28.dp)
                            .clip(RoundedCornerShape(14.dp))
                            .background(if (selected) elloColors.accentSurface else Color.Transparent),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = tab.icon,
                            contentDescription = tab.label,
                            tint = if (selected) {
                                MaterialTheme.colorScheme.onBackground
                            } else {
                                MaterialTheme.colorScheme.onSurfaceVariant
                            },
                            modifier = Modifier.size(20.dp),
                        )
                        if (tab.route == Routes.INBOX && pendingInboxCount > 0) {
                            Box(
                                modifier = Modifier
                                    .align(Alignment.TopEnd)
                                    .padding(top = 1.dp, end = 7.dp)
                                    .size(16.dp)
                                    .clip(CircleShape)
                                    .background(elloColors.dotWarning),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    text = if (pendingInboxCount > 9) "9+" else pendingInboxCount.toString(),
                                    style = MaterialTheme.typography.labelSmall.copy(
                                        fontSize = 9.5.sp,
                                        fontWeight = FontWeight.Bold,
                                        color = Color(0xFF141416),
                                    ),
                                )
                            }
                        }
                    }
                    Spacer(Modifier.height(3.dp))
                    Text(
                        text = tab.label,
                        style = MaterialTheme.typography.labelSmall,
                        color = if (selected) {
                            MaterialTheme.colorScheme.onBackground
                        } else {
                            MaterialTheme.colorScheme.onSurfaceVariant
                        },
                    )
                }
            }
        }
    }
}

/** Monochrome HTTP 401 modal matching `12-token-401-modal.png` 1:1. */
@Composable
private fun TokenRevoked401Overlay(
    host: HostProfile,
    hasOtherHosts: Boolean,
    onSwitchHost: () -> Unit,
    onRescan: () -> Unit,
) {
    val elloColors = ElloTheme.colors
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Color(0xA6000000))
            .padding(horizontal = 24.dp),
        contentAlignment = Alignment.Center,
    ) {
        SecuritySurfaceCard {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    StatusDot(kind = StatusDotKind.ERROR)
                    Spacer(Modifier.width(8.dp))
                    Text(
                        text = "该设备访问权限已失效",
                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.onBackground,
                    )
                }
                ElloTagPill(text = "401", monospace = true)
            }

            Spacer(Modifier.height(12.dp))

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(elloColors.secCodeBg, RoundedCornerShape(10.dp))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("目标主脑", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    Text(host.serverName, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onBackground)
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("设备标识", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    Text(
                        text = "ello_dev_${host.tokenPrefix}",
                        style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace),
                        color = MaterialTheme.colorScheme.onBackground,
                    )
                }
            }

            Spacer(Modifier.height(14.dp))

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                if (hasOtherHosts) {
                    ElloSecondaryButton(
                        text = "切换主机",
                        onClick = onSwitchHost,
                        modifier = Modifier.weight(1f),
                    )
                }
                ElloPrimaryButton(
                    text = "重新扫码",
                    onClick = onRescan,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}
