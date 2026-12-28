package ai.ello.android.data

import ai.ello.android.core.model.MessageSegment
import org.junit.Assert.assertEquals
import org.junit.Test

/** Unit tests for chat composer `@bot` mention extraction into OpenAPI `MessageSegment`s. */
class ChatSegmentParserTest {

    @Test
    fun extractsKnownBotMentionsWhileKeepingUnknownTokensAsText() {
        val knownBots = mapOf("lead" to "bot_lead", "developer" to "bot_dev")
        val segments = ChatRepository.parseMessageSegments(
            rawText = "Hi @lead please coordinate with @developer and @unknown",
            knownBotsByName = knownBots,
        )

        assertEquals(
            listOf(
                MessageSegment.Text("Hi "),
                MessageSegment.BotMention(botId = "bot_lead", name = "lead"),
                MessageSegment.Text(" please coordinate with "),
                MessageSegment.BotMention(botId = "bot_dev", name = "developer"),
                MessageSegment.Text(" and @unknown"),
            ),
            segments,
        )
    }

    @Test
    fun preservesPlainMessageAsSingleTextSegment() {
        val segments = ChatRepository.parseMessageSegments(
            rawText = "检查最新 PR 状态",
            knownBotsByName = emptyMap(),
        )
        assertEquals(listOf(MessageSegment.Text("检查最新 PR 状态")), segments)
    }
}
