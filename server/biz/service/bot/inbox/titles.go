package inbox

import (
	"fmt"
	"strings"
)

// DefaultChoiceTitle is the fallback title for kind="choice" Inbox cards.
const DefaultChoiceTitle = "等待你确认事项"

// FormatChoiceTitle returns a concise choice card title, preserving non-empty
// question text and falling back to DefaultChoiceTitle when blank.
func FormatChoiceTitle(question string) string {
	clean := collapseSingleLine(question)
	if clean == "" {
		return DefaultChoiceTitle
	}
	return truncateTitleRunes(clean, 120)
}

// FormatCmdTitle returns the structured Chinese title for kind="cmd" cards:
// "请求执行命令：<简短命令摘要>".
func FormatCmdTitle(toolName, cmdText string) string {
	brief := collapseSingleLine(cmdText)
	if brief == "" {
		brief = collapseSingleLine(toolName)
	}
	if brief == "" {
		brief = "命令"
	}
	return "请求执行命令：" + truncateTitleRunes(brief, 60)
}

// FormatBotOfferTitle returns the structured Chinese title for kind="bot_offer"
// cards: "提议新建 Bot：<bot_name>".
func FormatBotOfferTitle(botName string) string {
	name := collapseSingleLine(botName)
	if name == "" {
		name = "未命名 Bot"
	}
	return "提议新建 Bot：" + truncateTitleRunes(name, 80)
}

// FormatSoulEditTitle returns the structured Chinese title for kind="soul_edit"
// cards: "提议更新 <bot_name> 人设（SOUL.md）".
func FormatSoulEditTitle(botName string) string {
	name := collapseSingleLine(botName)
	if name == "" {
		name = "当前 Bot"
	}
	return fmt.Sprintf("提议更新 %s 人设（SOUL.md）", truncateTitleRunes(name, 80))
}

// FormatMemoryCandidateTitle returns the structured Chinese title for
// kind="memory_candidate" cards: "提议晋升长期记忆：<topic>".
func FormatMemoryCandidateTitle(topic string) string {
	t := collapseSingleLine(topic)
	if t == "" {
		t = "未命名主题"
	}
	return "提议晋升长期记忆：" + truncateTitleRunes(t, 80)
}

// FormatAutomationFailTitle returns the structured Chinese title for automation
// failure cards: "自动化执行异常：<name>".
func FormatAutomationFailTitle(name string) string {
	clean := collapseSingleLine(name)
	if clean == "" {
		clean = "未命名自动化"
	}
	return "自动化执行异常：" + truncateTitleRunes(clean, 80)
}

// FormatOnceWaitFailTitle returns the structured Chinese title for once-wait
// failure cards: "等待任务执行异常：<name>".
func FormatOnceWaitFailTitle(name string) string {
	clean := collapseSingleLine(name)
	if clean == "" {
		clean = "未命名等待任务"
	}
	return "等待任务执行异常：" + truncateTitleRunes(clean, 80)
}

func collapseSingleLine(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

func truncateTitleRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}
