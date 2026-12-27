package ai.ello.android.ui.voice

import ai.ello.android.core.designsystem.BorderlessAvatar
import ai.ello.android.core.designsystem.BorderlessListGroup
import ai.ello.android.core.designsystem.ElloMotion
import ai.ello.android.core.designsystem.ElloRadii
import ai.ello.android.core.designsystem.ElloTheme
import ai.ello.android.core.designsystem.HairlineIndents
import ai.ello.android.core.designsystem.IndentedHairlineDivider
import ai.ello.android.core.designsystem.PaseoVoiceOverlayBar
import ai.ello.android.core.designsystem.rememberReducedMotionEnabled
import android.Manifest
import android.app.Activity
import android.content.pm.PackageManager
import android.os.Bundle
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Full-screen dimmed quick voice dispatch overlay (`08-voice-quick-dispatch`) rendering
 * [PaseoVoiceOverlayBar], recent-3 Bot quick switcher, all-Bot picker sheet, and graceful
 * Android `SpeechRecognizer` / `RecognizerIntent` fallback for GMS-less devices.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun VoiceQuickDispatchOverlay(
    viewModel: VoiceDispatchViewModel,
    onOpenChatWithDraft: (botId: String, botName: String, draft: String) -> Unit,
    onDispatchedToSession: (botId: String, botName: String, sessionId: String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val elloColors = ElloTheme.colors
    val reducedMotion = rememberReducedMotionEnabled()

    var hasAudioPermission by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.RECORD_AUDIO) ==
                PackageManager.PERMISSION_GRANTED,
        )
    }
    val speechCapability = remember(context) { VoiceSpeechSupport.detectCapability(context) }
    var listenSessionNonce by remember { mutableIntStateOf(0) }

    val audioPermissionLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.RequestPermission(),
    ) { granted ->
        hasAudioPermission = granted
        if (!granted) {
            viewModel.onRecognitionNotice(
                message = "未开启麦克风权限，点右侧编辑改为文字输入",
                listeningActive = false,
            )
        }
    }

    val intentSpeechLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.StartActivityForResult(),
    ) { result ->
        if (result.resultCode == Activity.RESULT_OK) {
            val matches = result.data?.getStringArrayListExtra(RecognizerIntent.EXTRA_RESULTS)
            val text = matches?.firstOrNull().orEmpty()
            if (text.isNotBlank()) {
                viewModel.onFinalTranscript(text)
            }
        }
        viewModel.onRecognitionNotice(
            message = "语音识别已结束，可点编辑或直发",
            listeningActive = false,
        )
    }

    // Request permission or gracefully fall back when opening the overlay
    LaunchedEffect(state.isOpen, hasAudioPermission, speechCapability) {
        if (!state.isOpen) return@LaunchedEffect
        when (speechCapability) {
            SpeechCapability.UNAVAILABLE -> {
                val target = state.targetBot
                if (target != null && !state.showAllBotsSheet) {
                    // Gracefully route straight to target Bot text composer on devices without any speech engine
                    viewModel.dismiss()
                    onOpenChatWithDraft(target.id, target.name, "")
                } else {
                    viewModel.onRecognitionNotice(
                        message = "当前设备未提供系统语音服务，点右侧编辑进入文字输入",
                        listeningActive = false,
                    )
                }
            }

            SpeechCapability.INTENT_FALLBACK -> {
                val intent = VoiceSpeechSupport.buildRecognizerIntent()
                if (intent.resolveActivity(context.packageManager) != null) {
                    runCatching { intentSpeechLauncher.launch(intent) }
                        .onFailure {
                            viewModel.onRecognitionNotice(
                                message = "语音识别启动失败，点右侧编辑进入文字输入",
                                listeningActive = false,
                            )
                        }
                } else {
                    viewModel.onRecognitionNotice(
                        message = "当前设备未提供系统语音服务，点右侧编辑进入文字输入",
                        listeningActive = false,
                    )
                }
            }

            SpeechCapability.LIVE_RECOGNIZER -> {
                if (!hasAudioPermission) {
                    audioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
                }
            }
        }
    }

    // Manage native SpeechRecognizer lifecycle safely when LIVE_RECOGNIZER + permission granted
    DisposableEffect(state.isOpen, hasAudioPermission, speechCapability, listenSessionNonce) {
        if (!state.isOpen || !hasAudioPermission || speechCapability != SpeechCapability.LIVE_RECOGNIZER) {
            onDispose {}
        } else {
            val recognizer = runCatching { SpeechRecognizer.createSpeechRecognizer(context) }.getOrNull()
            if (recognizer == null) {
                viewModel.onRecognitionNotice(
                    message = "无法初始化语音识别，点右侧编辑进入文字输入",
                    listeningActive = false,
                )
                onDispose {}
            } else {
                recognizer.setRecognitionListener(
                    object : RecognitionListener {
                        override fun onReadyForSpeech(params: Bundle?) {
                            viewModel.onListeningStarted()
                        }

                        override fun onBeginningOfSpeech() = Unit
                        override fun onRmsChanged(rmsdB: Float) = Unit
                        override fun onBufferReceived(buffer: ByteArray?) = Unit
                        override fun onEndOfSpeech() = Unit

                        override fun onError(error: Int) {
                            // Android SpeechRecognizer stops recording after any error (including
                            // ERROR_NO_MATCH and ERROR_SPEECH_TIMEOUT). Stop waveform/timer honestly
                            // and surface a one-tap retry mic control.
                            viewModel.onRecognitionNotice(
                                message = VoiceSpeechSupport.errorNoticeForCode(error),
                                listeningActive = false,
                            )
                        }

                        override fun onResults(results: Bundle?) {
                            val best = results
                                ?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
                                ?.firstOrNull()
                                .orEmpty()
                            if (best.isNotBlank()) {
                                viewModel.onFinalTranscript(best)
                            }
                            viewModel.onRecognitionNotice(
                                message = "识别完成，点击麦克风继续补充或直接发送",
                                listeningActive = false,
                            )
                        }

                        override fun onPartialResults(partialResults: Bundle?) {
                            val partial = partialResults
                                ?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
                                ?.firstOrNull()
                                .orEmpty()
                            if (partial.isNotBlank()) {
                                viewModel.onPartialTranscript(partial)
                            }
                        }

                        override fun onEvent(eventType: Int, params: Bundle?) = Unit
                    },
                )
                runCatching {
                    recognizer.startListening(VoiceSpeechSupport.buildRecognizerIntent())
                }.onFailure {
                    viewModel.onRecognitionNotice(
                        message = "语音识别暂不可用，点右侧编辑进入文字输入",
                        listeningActive = false,
                    )
                }
                onDispose {
                    runCatching { recognizer.stopListening() }
                    runCatching { recognizer.cancel() }
                    runCatching { recognizer.destroy() }
                }
            }
        }
    }

    AnimatedVisibility(
        visible = state.isOpen,
        enter = fadeIn(tween(ElloMotion.ModalEnterMillis)),
        exit = fadeOut(tween(ElloMotion.SheetExitMillis)),
        modifier = modifier.fillMaxSize(),
    ) {
        val scrimInteraction = remember { MutableInteractionSource() }
        val targetBot = state.targetBot

        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(MaterialTheme.colorScheme.scrim)
                .clickable(
                    interactionSource = scrimInteraction,
                    indication = null,
                    onClick = viewModel::dismiss,
                ),
        ) {
            if (targetBot != null) {
                AnimatedVisibility(
                    visible = state.isOpen,
                    enter = if (reducedMotion) {
                        fadeIn(tween(ElloMotion.ReducedMotionFadeMillis))
                    } else {
                        slideInVertically(
                            animationSpec = tween(ElloMotion.SheetEnterMillis, easing = ElloMotion.SheetEasing),
                            initialOffsetY = { it / 2 },
                        ) + fadeIn(tween(ElloMotion.SheetEnterMillis))
                    },
                    exit = if (reducedMotion) {
                        fadeOut(tween(ElloMotion.ReducedMotionFadeMillis))
                    } else {
                        slideOutVertically(
                            animationSpec = tween(ElloMotion.SheetExitMillis, easing = ElloMotion.SheetEasing),
                            targetOffsetY = { it / 2 },
                        ) + fadeOut(tween(ElloMotion.SheetExitMillis))
                    },
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .navigationBarsPadding()
                        .padding(bottom = 14.dp),
                ) {
                    PaseoVoiceOverlayBar(
                        targetBot = targetBot,
                        recentBots = state.recentBots,
                        elapsedSeconds = state.elapsedSeconds,
                        transcriptPreview = state.transcript,
                        isListening = state.isListening,
                        canDirectSend = state.transcript.isNotBlank() && !state.isSending,
                        placeholderText = state.placeholderText,
                        onSelectTargetBot = viewModel::selectTargetBot,
                        onExpandAllBots = viewModel::openAllBotsPicker,
                        onCancel = viewModel::dismiss,
                        onEditTranscript = {
                            val draft = state.transcript.trim()
                            viewModel.dismiss()
                            onOpenChatWithDraft(targetBot.id, targetBot.name, draft)
                        },
                        onDirectSend = {
                            viewModel.directSend(
                                onDispatched = onDispatchedToSession,
                                onOfflineDraftFallback = onOpenChatWithDraft,
                            )
                        },
                        onRetryListening = when (speechCapability) {
                            SpeechCapability.LIVE_RECOGNIZER -> {
                                {
                                    if (!hasAudioPermission) {
                                        audioPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
                                    } else {
                                        viewModel.onRestartListening()
                                        listenSessionNonce += 1
                                    }
                                }
                            }
                            SpeechCapability.INTENT_FALLBACK -> {
                                {
                                    val intent = VoiceSpeechSupport.buildRecognizerIntent()
                                    if (intent.resolveActivity(context.packageManager) != null) {
                                        viewModel.onRestartListening()
                                        runCatching { intentSpeechLauncher.launch(intent) }
                                            .onFailure {
                                                viewModel.onRecognitionNotice(
                                                    message = "语音识别启动失败，点右侧编辑进入文字输入",
                                                    listeningActive = false,
                                                )
                                            }
                                    }
                                }
                            }
                            SpeechCapability.UNAVAILABLE -> null
                        },
                    )
                }
            }
        }
    }

    if (state.isOpen && state.showAllBotsSheet) {
        ModalBottomSheet(
            onDismissRequest = viewModel::dismissAllBotsPicker,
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
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 8.dp),
            ) {
                Text(
                    text = "选择发送目标 Bot",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 6.dp),
                )
                Spacer(Modifier.height(8.dp))
                BorderlessListGroup(containerColor = elloColors.wellSurface) {
                    state.allBots.forEachIndexed { idx, bot ->
                        if (idx > 0) {
                            IndentedHairlineDivider(startIndent = HairlineIndents.KeyValue)
                        }
                        val isCurrent = bot.id == state.targetBot?.id
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 52.dp)
                                .clickable { viewModel.selectTargetBot(bot) }
                                .padding(horizontal = 16.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                BorderlessAvatar(
                                    name = bot.name,
                                    avatarRef = bot.avatarRef,
                                    size = 30.dp,
                                )
                                Spacer(Modifier.width(12.dp))
                                Text(
                                    text = bot.name.removePrefix("@"),
                                    style = MaterialTheme.typography.titleSmall.copy(
                                        fontWeight = if (isCurrent) FontWeight.SemiBold else FontWeight.Medium,
                                    ),
                                    color = MaterialTheme.colorScheme.onSurface,
                                )
                            }
                            if (isCurrent) {
                                Icon(
                                    imageVector = Icons.Rounded.Check,
                                    contentDescription = "已选中",
                                    tint = elloColors.link,
                                    modifier = Modifier.size(18.dp),
                                )
                            }
                        }
                    }
                }
                Spacer(Modifier.height(20.dp))
            }
        }
    }
}
