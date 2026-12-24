package journal

import (
	"encoding/json"
	"regexp"
	"strings"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// MaxMessagePreviewRunes bounds the persisted sessions.last_message_preview
// length after secret redaction and Markdown stripping.
const MaxMessagePreviewRunes = 120

// MaxOriginSnippetRunes bounds the single-line origin snippet derived from a
// parent session's fork anchor message for btw side-chat provenance headers.
const MaxOriginSnippetRunes = 100

var (
	previewCodeFenceRe   = regexp.MustCompile("(?m)^[ \t]*(?:```|~~~)[^\\n]*$")
	previewImageLinkRe   = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	previewMarkdownURLRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	previewLinePrefixRe  = regexp.MustCompile(`(?m)^[ \t]*(?:#{1,6}[ \t]+|>[ \t]*|[-*+][ \t]+|\d+\.[ \t]+)`)
	previewHorizRuleRe   = regexp.MustCompile(`(?m)^[ \t]*(?:[-*_][ \t]*){3,}$`)
	previewInlineCodeRe  = regexp.MustCompile("`+([^`]*)`+")
	previewBoldStrikeRe  = regexp.MustCompile(`(\*\*|__|~~)`)
	previewItalicStarRe  = regexp.MustCompile(`\*([^*\n]+)\*`)
)

// FormatMessagePreview converts raw user/assistant Markdown dialogue text into
// a redacted, single-line plain-text preview capped at MaxMessagePreviewRunes.
//
// Security invariant: SecretRedactor runs BEFORE Markdown stripping (so secret
// patterns containing underscores, asterisks, or URL userinfo are scrubbed
// intact) and again inside RedactAndTruncate (so secrets cannot form across
// stripped delimiters and placeholders like "[REDACTED]" are never sliced in
// half at the truncation boundary).
func FormatMessagePreview(rawText string, redactor *eventbus.SecretRedactor) string {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return ""
	}
	r := redactor
	if r == nil {
		r = eventbus.NewSecretRedactor()
	}
	redacted := r.RedactText(trimmed)
	stripped := stripMarkdownForPreview(redacted)
	collapsed := collapseSingleLine(stripped)
	if collapsed == "" {
		return ""
	}
	return r.RedactAndTruncate(collapsed, MaxMessagePreviewRunes)
}

// FormatOriginSnippet extracts the first non-empty visible line from rawText,
// scrubs secrets before Markdown stripping, and caps the result at
// MaxOriginSnippetRunes so side-chat provenance headers stay single-line and
// safe to display verbatim.
func FormatOriginSnippet(rawText string, redactor *eventbus.SecretRedactor) string {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return ""
	}
	r := redactor
	if r == nil {
		r = eventbus.NewSecretRedactor()
	}
	redacted := r.RedactText(trimmed)
	for _, rawLine := range strings.Split(strings.ReplaceAll(redacted, "\r\n", "\n"), "\n") {
		stripped := strings.TrimSpace(stripMarkdownForPreview(rawLine))
		collapsed := collapseSingleLine(stripped)
		if collapsed != "" {
			return r.RedactAndTruncate(collapsed, MaxOriginSnippetRunes)
		}
	}
	return FormatMessagePreview(trimmed, r)
}

func stripMarkdownForPreview(text string) string {
	out := previewCodeFenceRe.ReplaceAllString(text, " ")
	out = previewHorizRuleRe.ReplaceAllString(out, " ")
	out = previewImageLinkRe.ReplaceAllString(out, "$1")
	out = previewMarkdownURLRe.ReplaceAllString(out, "$1")
	out = previewLinePrefixRe.ReplaceAllString(out, "")
	out = previewInlineCodeRe.ReplaceAllString(out, "$1")
	out = previewBoldStrikeRe.ReplaceAllString(out, "")
	out = previewItalicStarRe.ReplaceAllString(out, "$1")
	out = strings.ReplaceAll(out, "`", "")
	return out
}

// ExtractVisibleDialogueText extracts visible plain dialogue text from a
// persisted KindItem JSON payload strictly for user and assistant message
// items. Reasoning, function_call, function_call_output, and tool items return
// ("", false) so sidebar previews never leak internal tool chatter.
func ExtractVisibleDialogueText(role string, rawData json.RawMessage) (string, bool) {
	if role != "user" && role != "assistant" {
		return "", false
	}
	var payload storedJournalItemEnvelope
	if err := json.Unmarshal(rawData, &payload); err != nil || payload.Item == nil {
		return "", false
	}
	switch payload.Item.Type {
	case "reasoning", "function_call", "function_call_output":
		return "", false
	}
	itemRole := payload.Item.Role
	if itemRole != "" && itemRole != "user" && itemRole != "assistant" {
		return "", false
	}
	text := strings.TrimSpace(ExtractContentText(payload.Item.Content))
	if text == "" {
		return "", false
	}
	return text, true
}

// ComputeLatestPreview scans an ordered (ascending seq) slice of active branch
// nodes and their aligned journal records in reverse to compute the latest
// user/assistant visible message preview. Returns "" when no visible dialogue
// item exists.
func ComputeLatestPreview(
	nodes []*model.SessionNode,
	records []*daljournal.Record,
	redactor *eventbus.SecretRedactor,
) string {
	n := min(len(nodes), len(records))
	for i := n - 1; i >= 0; i-- {
		node := nodes[i]
		rec := records[i]
		if node == nil || rec == nil || node.Kind != daljournal.KindItem || node.Role == nil {
			continue
		}
		if text, ok := ExtractVisibleDialogueText(*node.Role, rec.Data); ok {
			if preview := FormatMessagePreview(text, redactor); preview != "" {
				return preview
			}
		}
	}
	return ""
}
