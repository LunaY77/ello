package ai.ello.android.ui.voice

import android.content.Context
import android.content.Intent
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import java.util.Locale

/** Available system speech recognition capability on the current Android device. */
enum class SpeechCapability {
    /** Native streaming `SpeechRecognizer` service is available. */
    LIVE_RECOGNIZER,

    /** Only system activity-based `ACTION_RECOGNIZE_SPEECH` intent is available. */
    INTENT_FALLBACK,

    /** Neither streaming recognizer nor speech intent exists (e.g. stripped ROM without speech engine). */
    UNAVAILABLE,
}

/** Safe Android speech capability detector and localized error translator. */
object VoiceSpeechSupport {
    fun detectCapability(context: Context): SpeechCapability {
        val hasLive = runCatching { SpeechRecognizer.isRecognitionAvailable(context) }.getOrDefault(false)
        if (hasLive) return SpeechCapability.LIVE_RECOGNIZER

        val intent = buildRecognizerIntent()
        val hasIntent = runCatching {
            intent.resolveActivity(context.packageManager) != null
        }.getOrDefault(false)
        return if (hasIntent) SpeechCapability.INTENT_FALLBACK else SpeechCapability.UNAVAILABLE
    }

    fun buildRecognizerIntent(languageTag: String = Locale.getDefault().toLanguageTag()): Intent =
        Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            putExtra(RecognizerIntent.EXTRA_LANGUAGE, languageTag)
        }

    fun errorNoticeForCode(errorCode: Int): String = when (errorCode) {
        SpeechRecognizer.ERROR_AUDIO -> "麦克风采集异常，请重试"
        SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS -> "需要麦克风权限才能语音口述"
        SpeechRecognizer.ERROR_NETWORK,
        SpeechRecognizer.ERROR_NETWORK_TIMEOUT,
        -> "语音识别网络超时，请改用文字编辑"
        SpeechRecognizer.ERROR_NO_MATCH,
        SpeechRecognizer.ERROR_SPEECH_TIMEOUT,
        -> "未检测到语音，点击麦克风再说一次"
        SpeechRecognizer.ERROR_RECOGNIZER_BUSY -> "语音服务繁忙，请稍候"
        else -> "暂无法使用系统语音识别，点右侧编辑改为文字输入"
    }
}
