package ai.ello.android.navigation

import ai.ello.android.core.designsystem.BorderlessAvatar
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
import ai.ello.android.core.designsystem.QuickVoiceFab
import ai.ello.android.core.designsystem.StatusDot
import ai.ello.android.core.designsystem.StatusDotKind
import ai.ello.android.core.designsystem.VoiceTargetBotOption
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.data.ActiveHostCoordinator
import ai.ello.android.data.HostsLoadState
import ai.ello.android.ui.bots.BotsDirectoryScreen
import ai.ello.android.ui.chats.ChatSessionScreen
import ai.ello.android.ui.deck.MobileDeckScreen
import ai.ello.android.ui.hosts.HostsSettingsScreen
import ai.ello.android.ui.now.NowHomeScreen
import ai.ello.android.ui.onboarding.OnboardingScreen
import ai.ello.android.ui.scanner.QrScannerScreen
import ai.ello.android.ui.tasks.TaskDetailScreen
import ai.ello.android.ui.tasks.TasksListScreen
import ai.ello.android.ui.voice.VoiceDispatchViewModel
import ai.ello.android.ui.voice.VoiceQuickDispatchOverlay
import android.net.Uri
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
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
import androidx.compose.material3.Surface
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
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.hilt.navigation.compose.hiltViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument

internal object Routes {
    const val ONBOARDING = "onboarding"
    const val NOW = "tab_now"
    const val BOTS = "tab_bots"
    const val TASKS = "tab_tasks?botId={botId}"
    const val TASK_DETAIL = "task/{itemId}?siblings={siblings}"
    const val CHAT_SESSION = "chat/{botId}/{botName}?sessionId={sessionId}&aroundSeq={aroundSeq}&draft={draft}"
    const val DECK = "deck?focusItemId={focusItemId}"
    const val HOSTS_SETTINGS = "hosts_settings"
    const val QR_SCANNER = "scanner?paste={paste}"

    fun tasks(botId: String? = null): String =
        if (botId.isNullOrBlank()) "tab_tasks?botId=" else "tab_tasks?botId=${Uri.encode(botId)}"

    fun taskDetail(itemId: String, siblingIds: List<String> = emptyList()): String {
        val siblingsParam = Uri.encode(siblingIds.take(40).joinToString(","))
        return "task/${Uri.encode(itemId)}?siblings=$siblingsParam"
    }

    fun chatSession(
        botId: String,
        botName: String,
        sessionId: String? = null,
        aroundSeq: Long? = null,
        draft: String? = null,
    ): String {
        val encodedBotId = Uri.encode(botId)
        val encodedName = Uri.encode(botName.removePrefix("@"))
        val encodedSid = Uri.encode(sessionId.orEmpty())
        val seqVal = aroundSeq ?: 0L
        val encodedDraft = Uri.encode(draft.orEmpty())
        return "chat/$encodedBotId/$encodedName?sessionId=$encodedSid&aroundSeq=$seqVal&draft=$encodedDraft"
    }

    fun deck(focusItemId: String? = null): String =
        if (focusItemId.isNullOrBlank()) "deck?focusItemId=" else "deck?focusItemId=${Uri.encode(focusItemId)}"

    fun scanner(openPaste: Boolean = false): String = "scanner?paste=$openPaste"
}

/** Deterministic root navigation action guarding Process Death and cold-start Onboarding transitions. */
internal enum class RootNavigationDecision {
    HOLD_SPLASH,
    STAY,
    NAVIGATE_TO_ONBOARDING,
    NAVIGATE_TO_NOW,
}

/**
 * Computes root navigation transitions strictly after DataStore emits [HostsLoadState.Ready].
 *
 * Never wipes a restored Process Death back stack (`ChatSession`, `TaskDetail`, `MobileDeck`,
 * `HostsSettings`) while DataStore is still loading or when paired hosts exist.
 */
internal fun resolveRootNavigationDecision(
    loadState: HostsLoadState,
    currentRoute: String?,
): RootNavigationDecision {
    val ready = loadState as? HostsLoadState.Ready ?: return RootNavigationDecision.HOLD_SPLASH
    val isOnboarding = currentRoute == Routes.ONBOARDING
    val isScanner = currentRoute?.startsWith("scanner") == true
    return when {
        ready.hosts.isEmpty() && currentRoute != null && !isOnboarding && !isScanner ->
            RootNavigationDecision.NAVIGATE_TO_ONBOARDING
        ready.hosts.isNotEmpty() && isOnboarding ->
            RootNavigationDecision.NAVIGATE_TO_NOW
        else ->
            RootNavigationDecision.STAY
    }
}

/**
 * Navigation A root shell:
 * - Renders soft bottom gradient fade + [FloatingCapsuleDock] (`此刻` · `Bot` · `任务`) +
 *   standalone [QuickVoiceFab] exclusively on the 3 primary tabs;
 * - Automatically hides the bottom Dock on secondary destinations (`Chat`, `TaskDetail`, `Deck`,
 *   `HostsSettings`, `QrScanner`);
 * - Coordinates `View source ↗` (`sessionId` + `around_seq`) deep links, `08-voice-quick-dispatch`,
 *   long-press recent-3 Bot quick picker, borderless Host Switcher, and global HTTP `401` isolation.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ElloRootApp(
    hostCoordinator: ActiveHostCoordinator,
    voiceDispatchViewModel: VoiceDispatchViewModel = hiltViewModel(),
) {
    val hostsLoadState by hostCoordinator.hostsLoadState.collectAsStateWithLifecycle()
    val activeHost by hostCoordinator.activeHost.collectAsStateWithLifecycle()
    val calmState by hostCoordinator.calmConnectionState.collectAsStateWithLifecycle()
    val pendingInboxCount by hostCoordinator.pendingInboxCount.collectAsStateWithLifecycle(initialValue = 0)
    val keystoreResetNotice by hostCoordinator.keystoreResetNotice.collectAsStateWithLifecycle()
    val pendingApprovalDeepLink by hostCoordinator.pendingApprovalDeepLink.collectAsStateWithLifecycle()
    val voiceState by voiceDispatchViewModel.uiState.collectAsStateWithLifecycle()

    // Always remember NavController in the same composition slot so Jetpack Navigation
    // preserves its restored Process Death back stack until HostsLoadState.Ready mounts NavHost.
    val navController = rememberNavController()
    val navBackStackEntry by navController.currentBackStackEntryAsState()
    val currentRoute = navBackStackEntry?.destination?.route
    val elloColors = ElloTheme.colors

    var showHostSwitcher by remember { mutableStateOf(false) }
    var showQuickBotBubble by remember { mutableStateOf(false) }
    var dismissedOffline401HostId by remember { mutableStateOf<String?>(null) }

    val readyHostsState = hostsLoadState as? HostsLoadState.Ready
    if (readyHostsState == null) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(elloColors.groupedPage),
        )
        return
    }
    val hosts = readyHostsState.hosts

    val isScannerRoute = currentRoute?.startsWith("scanner") == true
    val isOnboardingRoute = currentRoute == Routes.ONBOARDING
    val isDeckRoute = currentRoute?.startsWith("deck") == true
    val isPrimaryTabRoute = currentRoute == Routes.NOW ||
        currentRoute == Routes.BOTS ||
        currentRoute?.startsWith("tab_tasks") == true
    val showFloatingDock = hosts.isNotEmpty() && isPrimaryTabRoute

    LaunchedEffect(activeHost?.id, calmState) {
        if (calmState !is CalmConnectionState.Unauthorized401) {
            dismissedOffline401HostId = null
        }
    }

    LaunchedEffect(isPrimaryTabRoute) {
        if (!isPrimaryTabRoute) {
            showQuickBotBubble = false
        }
    }

    LaunchedEffect(hostsLoadState, currentRoute) {
        when (resolveRootNavigationDecision(hostsLoadState, currentRoute)) {
            RootNavigationDecision.NAVIGATE_TO_ONBOARDING -> {
                navController.navigate(Routes.ONBOARDING) {
                    popUpTo(0) { inclusive = true }
                    launchSingleTop = true
                }
            }
            RootNavigationDecision.NAVIGATE_TO_NOW -> {
                navController.navigate(Routes.NOW) {
                    popUpTo(Routes.ONBOARDING) { inclusive = true }
                    launchSingleTop = true
                }
            }
            RootNavigationDecision.HOLD_SPLASH,
            RootNavigationDecision.STAY,
            -> Unit
        }
    }

    LaunchedEffect(pendingApprovalDeepLink, hosts) {
        val deepLink = pendingApprovalDeepLink ?: return@LaunchedEffect
        if (hosts.isEmpty()) return@LaunchedEffect
        if (hosts.any { it.id == deepLink.hostProfileId } && activeHost?.id != deepLink.hostProfileId) {
            hostCoordinator.switchHost(deepLink.hostProfileId)
        }
        navController.navigate(Routes.deck(focusItemId = deepLink.inboxItemId)) {
            launchSingleTop = true
        }
        hostCoordinator.consumeApprovalDeepLink(deepLink.nonce)
    }

    val selectedDockTab = when {
        currentRoute == Routes.BOTS -> ElloPrimaryTab.BOTS
        currentRoute?.startsWith("tab_tasks") == true -> ElloPrimaryTab.TASKS
        else -> ElloPrimaryTab.NOW
    }

    val initialStartDestination = remember {
        if (hosts.isEmpty()) Routes.ONBOARDING else Routes.NOW
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(elloColors.groupedPage),
    ) {
        NavHost(
            navController = navController,
            startDestination = initialStartDestination,
            modifier = Modifier
                .fillMaxSize()
                .then(
                    if (isScannerRoute || isOnboardingRoute || isDeckRoute) {
                        Modifier
                    } else {
                        Modifier.statusBarsPadding()
                    },
                ),
        ) {
            composable(Routes.ONBOARDING) {
                OnboardingScreen(
                    onOpenScanner = { navController.navigate(Routes.scanner(openPaste = false)) },
                    onOpenPasteUri = { navController.navigate(Routes.scanner(openPaste = true)) },
                )
            }

            composable(Routes.NOW) {
                NowHomeScreen(
                    onOpenDeck = { navController.navigate(Routes.deck()) },
                    onOpenHostSwitcher = { showHostSwitcher = true },
                    onOpenHostsSettings = { navController.navigate(Routes.HOSTS_SETTINGS) },
                    onOpenBotChat = { botId, botName, sessionId ->
                        navController.navigate(Routes.chatSession(botId, botName, sessionId = sessionId))
                    },
                )
            }

            composable(Routes.BOTS) {
                BotsDirectoryScreen(
                    onOpenHostsSettings = { navController.navigate(Routes.HOSTS_SETTINGS) },
                    onOpenBotChat = { botId, botName ->
                        navController.navigate(Routes.chatSession(botId, botName))
                    },
                )
            }

            composable(
                route = Routes.TASKS,
                arguments = listOf(
                    navArgument("botId") {
                        type = NavType.StringType
                        defaultValue = ""
                    },
                ),
            ) { entry ->
                val rawBotId = entry.arguments?.getString("botId").orEmpty()
                val decodedBotId = rawBotId.takeIf { it.isNotBlank() }
                TasksListScreen(
                    initialBotFilterId = decodedBotId,
                    onOpenHostsSettings = { navController.navigate(Routes.HOSTS_SETTINGS) },
                    onOpenTaskDetail = { itemId, siblingIds ->
                        navController.navigate(Routes.taskDetail(itemId, siblingIds))
                    },
                )
            }

            composable(
                route = Routes.TASK_DETAIL,
                arguments = listOf(
                    navArgument("itemId") { type = NavType.StringType },
                    navArgument("siblings") {
                        type = NavType.StringType
                        defaultValue = ""
                    },
                ),
            ) { entry ->
                val itemId = entry.arguments?.getString("itemId").orEmpty()
                val rawSiblings = entry.arguments?.getString("siblings").orEmpty()
                val siblingIds = remember(rawSiblings) {
                    rawSiblings.split(',').map { it.trim() }.filter { it.isNotEmpty() }
                }
                TaskDetailScreen(
                    itemId = itemId,
                    siblingIds = siblingIds,
                    onBack = { navController.popBackStack() },
                    onOpenSourceChat = { botId, botName, sessionId, aroundSeq ->
                        navController.navigate(
                            Routes.chatSession(
                                botId = botId,
                                botName = botName,
                                sessionId = sessionId,
                                aroundSeq = aroundSeq,
                            ),
                        )
                    },
                )
            }

            composable(
                route = Routes.CHAT_SESSION,
                arguments = listOf(
                    navArgument("botId") { type = NavType.StringType },
                    navArgument("botName") { type = NavType.StringType },
                    navArgument("sessionId") {
                        type = NavType.StringType
                        defaultValue = ""
                    },
                    navArgument("aroundSeq") {
                        type = NavType.LongType
                        defaultValue = 0L
                    },
                    navArgument("draft") {
                        type = NavType.StringType
                        defaultValue = ""
                    },
                ),
            ) { entry ->
                val botId = entry.arguments?.getString("botId").orEmpty()
                val botName = entry.arguments?.getString("botName").orEmpty()
                val sessionId = entry.arguments?.getString("sessionId").orEmpty()
                    .takeIf { it.isNotBlank() }
                val aroundSeq = entry.arguments?.getLong("aroundSeq")?.takeIf { it > 0L }
                val draft = entry.arguments?.getString("draft").orEmpty()
                    .takeIf { it.isNotBlank() }
                ChatSessionScreen(
                    botId = botId,
                    botName = botName,
                    initialSessionId = sessionId,
                    aroundSeq = aroundSeq,
                    initialDraft = draft,
                    onBack = { navController.popBackStack() },
                    onRetrySync = hostCoordinator::retrySync,
                    onOpenDeck = { navController.navigate(Routes.deck()) },
                    onOpenBotTasks = { targetBotId ->
                        navController.navigate(Routes.tasks(botId = targetBotId)) {
                            popUpTo(Routes.NOW) { saveState = true }
                            launchSingleTop = true
                        }
                    },
                )
            }

            composable(
                route = Routes.DECK,
                arguments = listOf(
                    navArgument("focusItemId") {
                        type = NavType.StringType
                        defaultValue = ""
                    },
                ),
            ) { entry ->
                val focusItemId = entry.arguments?.getString("focusItemId").orEmpty()
                    .takeIf { it.isNotBlank() }
                MobileDeckScreen(
                    focusItemId = focusItemId,
                    onBack = { navController.popBackStack() },
                    onOpenSourceChat = { botId, botName, sessionId ->
                        navController.navigate(
                            Routes.chatSession(
                                botId = botId,
                                botName = botName,
                                sessionId = sessionId,
                            ),
                        )
                    },
                )
            }

            composable(Routes.HOSTS_SETTINGS) {
                HostsSettingsScreen(
                    onBack = { navController.popBackStack() },
                    onOpenScanner = { navController.navigate(Routes.scanner(openPaste = false)) },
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
                        navController.navigate(Routes.NOW) {
                            popUpTo(0) { inclusive = true }
                            launchSingleTop = true
                        }
                    },
                )
            }
        }

        // Long-press recent-3 Bot quick-pick bubble above QuickVoiceFab
        if (showQuickBotBubble && showFloatingDock && voiceState.recentBots.isNotEmpty()) {
            val dismissInteraction = remember { MutableInteractionSource() }
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .clickable(
                        interactionSource = dismissInteraction,
                        indication = null,
                        onClick = { showQuickBotBubble = false },
                    ),
            ) {
                QuickVoiceRecentBotsBubble(
                    recentBots = voiceState.recentBots,
                    onPickBot = { picked ->
                        showQuickBotBubble = false
                        voiceDispatchViewModel.open(initialBotId = picked.id)
                    },
                    modifier = Modifier
                        .align(Alignment.BottomEnd)
                        .navigationBarsPadding()
                        .padding(end = 16.dp, bottom = 84.dp),
                )
            }
        }

        // Navigation A floating Dock + standalone QuickVoiceFab (primary tabs only)
        AnimatedVisibility(
            visible = showFloatingDock && !voiceState.isOpen,
            enter = fadeIn(),
            exit = fadeOut(),
            modifier = Modifier.align(Alignment.BottomCenter),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(
                        Brush.verticalGradient(
                            colors = listOf(
                                Color.Transparent,
                                elloColors.groupedPage.copy(alpha = 0.88f),
                                elloColors.groupedPage,
                            ),
                        ),
                    )
                    .navigationBarsPadding()
                    .padding(horizontal = 16.dp, vertical = 12.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    FloatingCapsuleDock(
                        selectedTab = selectedDockTab,
                        needsYouCount = pendingInboxCount,
                        onSelectTab = { tab ->
                            showQuickBotBubble = false
                            val targetRoute = when (tab) {
                                ElloPrimaryTab.NOW -> Routes.NOW
                                ElloPrimaryTab.BOTS -> Routes.BOTS
                                ElloPrimaryTab.TASKS -> Routes.tasks(botId = null)
                            }
                            if (selectedDockTab != tab) {
                                navController.navigate(targetRoute) {
                                    popUpTo(Routes.NOW) { saveState = true }
                                    launchSingleTop = true
                                    restoreState = true
                                }
                            }
                        },
                        modifier = Modifier.weight(1f),
                    )
                    QuickVoiceFab(
                        onShortClick = {
                            showQuickBotBubble = false
                            voiceDispatchViewModel.open()
                        },
                        onLongPress = {
                            if (voiceState.recentBots.isNotEmpty()) {
                                showQuickBotBubble = true
                            } else {
                                voiceDispatchViewModel.open()
                            }
                        },
                    )
                }
            }
        }

        // 08-voice-quick-dispatch full-screen Paseo dictation overlay
        VoiceQuickDispatchOverlay(
            viewModel = voiceDispatchViewModel,
            onOpenChatWithDraft = { botId, botName, draft ->
                navController.navigate(
                    Routes.chatSession(
                        botId = botId,
                        botName = botName,
                        draft = draft,
                    ),
                )
            },
            onDispatchedToSession = { botId, botName, sessionId ->
                navController.navigate(
                    Routes.chatSession(
                        botId = botId,
                        botName = botName,
                        sessionId = sessionId,
                    ),
                )
            },
        )

        // Single-host HTTP 401 isolation modal (`14-auth-401-modal`) covering the floating Dock
        val auth401State = calmState as? CalmConnectionState.Unauthorized401
        val authHost = auth401State?.let { err401 ->
            hosts.firstOrNull { it.id == err401.hostProfileId }
        } ?: activeHost
        if (
            auth401State != null &&
            authHost != null &&
            dismissedOffline401HostId != authHost.id &&
            !isScannerRoute &&
            !showHostSwitcher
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
                    containerColor = elloColors.surfaceFloating,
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
            containerColor = elloColors.surfaceFloating,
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
                BorderlessListGroup(containerColor = elloColors.wellSurface) {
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
                                    tint = elloColors.link,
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

@Composable
private fun QuickVoiceRecentBotsBubble(
    recentBots: List<VoiceTargetBotOption>,
    onPickBot: (VoiceTargetBotOption) -> Unit,
    modifier: Modifier = Modifier,
) {
    val elloColors = ElloTheme.colors
    Surface(
        modifier = modifier,
        shape = RoundedCornerShape(20.dp),
        color = elloColors.surfaceFloating,
        tonalElevation = 0.dp,
        shadowElevation = 0.dp,
    ) {
        Row(
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            recentBots.take(3).forEach { bot ->
                Column(
                    modifier = Modifier
                        .clip(RoundedCornerShape(12.dp))
                        .clickable { onPickBot(bot) }
                        .padding(horizontal = 6.dp, vertical = 4.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    BorderlessAvatar(
                        name = bot.name,
                        avatarRef = bot.avatarRef,
                        size = 36.dp,
                    )
                    Text(
                        text = bot.name.removePrefix("@"),
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurface,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}
