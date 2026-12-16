package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// CompiledMessagePayload holds the normalized text, structured parts, and
// ordered mention/command/skill indexes derived from Composer segments[].
type CompiledMessagePayload struct {
	RenderedText       string
	FullText           string
	Parts              []json.RawMessage
	SerializedSegments []json.RawMessage
	MentionedBots      []ResolvedBotMention
	FileMentions       []ResolvedFileMention
	ChatMentions       []ResolvedChatMention
	Commands           []string
	Skills             []string
	HasImages          bool
}

type segmentAcc struct {
	pieces        []string
	serialized    []json.RawMessage
	mentionedBots []ResolvedBotMention
	fileMentions  []ResolvedFileMention
	chatMentions  []ResolvedChatMention
	commands      []string
	skills        []string
	imageRefs     []int
}

type textSegmentWire struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type botSegmentWire struct {
	Type  string `json:"type"`
	BotID string `json:"bot_id"`
	Name  string `json:"name"`
}

type fileSegmentWire struct {
	Type      string  `json:"type"`
	Path      string  `json:"path"`
	ProjectID *string `json:"project_id"`
	URI       *string `json:"uri"`
	StartLine *int    `json:"start_line"`
	EndLine   *int    `json:"end_line"`
}

type chatSegmentWire struct {
	Type      string  `json:"type"`
	SessionID string  `json:"session_id"`
	NodeID    *string `json:"node_id"`
	URI       string  `json:"uri"`
	Title     *string `json:"title"`
}

type cmdSegmentWire struct {
	Type string `json:"type"`
	Name string `json:"name"`
	Args string `json:"args"`
}

type skillSegmentWire struct {
	Type   string  `json:"type"`
	Name   string  `json:"name"`
	Source *string `json:"source"`
}

type imageRefSegmentWire struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	AttachmentID string `json:"attachment_id"`
}

type inputTextPartWire struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type structuredPartHeader struct {
	Type json.RawMessage `json:"type"`
	Text json.RawMessage `json:"text"`
}

// CompileMessagePayload compiles order-preserving segments[] and structured
// parts[] into a normalized RunInput payload.
func CompileMessagePayload(
	ctx context.Context,
	db *dal.DBPair,
	sessRow *model.Session,
	segments []MessageSegment,
	parts []json.RawMessage,
) (*CompiledMessagePayload, error) {
	if len(segments) == 0 && len(parts) == 0 {
		return nil, errno.ValidationError.WithMessage("Message requires non-empty 'segments' or 'parts'.")
	}
	acc := &segmentAcc{
		pieces:        make([]string, 0, len(segments)),
		serialized:    make([]json.RawMessage, 0, len(segments)),
		mentionedBots: []ResolvedBotMention{},
		fileMentions:  []ResolvedFileMention{},
		chatMentions:  []ResolvedChatMention{},
		commands:      []string{},
		skills:        []string{},
	}
	for pos, seg := range segments {
		if err := compileSingleSegment(ctx, db, sessRow.ProjectID, pos, seg, acc); err != nil {
			return nil, err
		}
	}

	normParts, imageCount, err := normalizeStructuredParts(parts)
	if err != nil {
		return nil, err
	}
	for _, refIdx := range acc.imageRefs {
		if refIdx < 1 || refIdx > imageCount {
			return nil, errno.InvalidRequest.WithMessage(
				fmt.Sprintf("ImageRefSegment index %d exceeds input_image count (%d) in parts.", refIdx, imageCount),
			)
		}
	}

	onlyImageRefs := len(segments) > 0 && len(acc.imageRefs) == len(segments)
	rendered, fullText, mergedParts := mergeTextAndParts(strings.Join(acc.pieces, ""), normParts, onlyImageRefs)
	if len(mergedParts) == 0 {
		return nil, errno.InvalidRequest.WithMessage("Message payload contains no text or structured parts.")
	}

	return &CompiledMessagePayload{
		RenderedText:       rendered,
		FullText:           fullText,
		Parts:              mergedParts,
		SerializedSegments: acc.serialized,
		MentionedBots:      acc.mentionedBots,
		FileMentions:       acc.fileMentions,
		ChatMentions:       acc.chatMentions,
		Commands:           acc.commands,
		Skills:             acc.skills,
		HasImages:          imageCount > 0,
	}, nil
}

func appendSerializedSegment(acc *segmentAcc, seg any) error {
	raw, err := marshalCanonicalJSONBytes(seg)
	if err != nil {
		return fmt.Errorf("marshal message segment: %w", err)
	}
	acc.serialized = append(acc.serialized, json.RawMessage(raw))
	return nil
}

func compileSingleSegment(
	ctx context.Context,
	db *dal.DBPair,
	defaultProjectID *string,
	pos int,
	seg MessageSegment,
	acc *segmentAcc,
) error {
	switch seg.Type {
	case "text":
		acc.pieces = append(acc.pieces, seg.Text)
		return appendSerializedSegment(acc, textSegmentWire{Type: "text", Text: seg.Text})
	case "bot":
		return compileBotSegment(ctx, db, pos, seg, acc)
	case "file":
		return compileFileSegment(defaultProjectID, pos, seg, acc)
	case "chat":
		return compileChatSegment(pos, seg, acc)
	case "cmd":
		return compileCommandSegment(seg, acc)
	case "skill":
		return compileSkillSegment(seg, acc)
	case "image_ref":
		if seg.Index < 1 || strings.TrimSpace(seg.AttachmentID) == "" {
			return errno.InvalidRequest.WithMessage("ImageRefSegment requires index >= 1 and non-empty attachment_id.")
		}
		acc.imageRefs = append(acc.imageRefs, seg.Index)
		acc.pieces = append(acc.pieces, fmt.Sprintf("[Image #%d]", seg.Index))
		return appendSerializedSegment(acc, imageRefSegmentWire{
			Type:         "image_ref",
			Index:        seg.Index,
			AttachmentID: seg.AttachmentID,
		})
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported message segment type %q.", seg.Type))
	}
}

func compileBotSegment(ctx context.Context, db *dal.DBPair, pos int, seg MessageSegment, acc *segmentAcc) error {
	var botRow *model.Bot
	var err error
	b := db.ReaderQuery.Bot
	switch {
	case seg.BotID != nil && strings.TrimSpace(*seg.BotID) != "":
		botRow, err = b.WithContext(ctx).Where(b.ID.Eq(strings.TrimSpace(*seg.BotID))).First()
	case seg.Name != nil && strings.TrimSpace(*seg.Name) != "":
		cleanName := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(*seg.Name), "@"))
		botRow, err = b.WithContext(ctx).Where(b.NameKey.Eq(cleanName)).First()
	default:
		return errno.ValidationError.WithMessage("Bot mention segment requires 'bot_id' or 'name'.")
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage("Mentioned bot was not found.")
		}
		return fmt.Errorf("resolve bot mention: %w", err)
	}
	acc.pieces = append(acc.pieces, "@"+botRow.Name)
	acc.mentionedBots = append(acc.mentionedBots, ResolvedBotMention{
		Position: pos,
		BotID:    botRow.ID,
		Name:     botRow.Name,
	})
	return appendSerializedSegment(acc, botSegmentWire{
		Type:  "bot",
		BotID: botRow.ID,
		Name:  botRow.Name,
	})
}

func compileFileSegment(defaultProjectID *string, pos int, seg MessageSegment, acc *segmentAcc) error {
	if strings.TrimSpace(seg.Path) == "" {
		return errno.ValidationError.WithMessage("File mention segment requires non-empty path.")
	}
	if seg.EndLine != nil && seg.StartLine == nil {
		return errno.ValidationError.WithMessage("end_line requires start_line in file mention segment.")
	}
	if seg.StartLine != nil && seg.EndLine != nil && *seg.EndLine < *seg.StartLine {
		return errno.ValidationError.WithMessage("end_line must be >= start_line in file mention segment.")
	}
	pid := defaultProjectID
	if seg.ProjectID != nil && strings.TrimSpace(*seg.ProjectID) != "" {
		pid = seg.ProjectID
	}
	var uriPtr *string
	lineSuffix := formatLineSuffix(seg.StartLine, seg.EndLine)
	if pid != nil && strings.TrimSpace(*pid) != "" {
		cleanPath := strings.TrimPrefix(strings.ReplaceAll(seg.Path, `\`, "/"), "/")
		candidate := "ello://projects/" + strings.TrimSpace(*pid) + "/files/" + cleanPath + lineSuffix
		if _, err := netguard.ParseElloURI(candidate); err != nil {
			return errno.InvalidRequest.WithMessage(err.Error())
		}
		uriPtr = &candidate
	}
	acc.pieces = append(acc.pieces, "@"+seg.Path+lineSuffix)
	acc.fileMentions = append(acc.fileMentions, ResolvedFileMention{
		Position:  pos,
		Path:      seg.Path,
		URI:       uriPtr,
		StartLine: seg.StartLine,
		EndLine:   seg.EndLine,
	})
	return appendSerializedSegment(acc, fileSegmentWire{
		Type:      "file",
		Path:      seg.Path,
		ProjectID: pid,
		URI:       uriPtr,
		StartLine: seg.StartLine,
		EndLine:   seg.EndLine,
	})
}

func compileChatSegment(pos int, seg MessageSegment, acc *segmentAcc) error {
	if strings.TrimSpace(seg.SessionID) == "" {
		return errno.ValidationError.WithMessage("Chat mention segment requires non-empty session_id.")
	}
	nodeID := ""
	if seg.NodeID != nil {
		nodeID = strings.TrimSpace(*seg.NodeID)
	}
	uri := FormatSessionURI(strings.TrimSpace(seg.SessionID), nodeID)
	if _, err := netguard.ParseElloURI(uri); err != nil {
		return errno.InvalidRequest.WithMessage(err.Error())
	}
	nodeSuffix := ""
	if nodeID != "" {
		nodeSuffix = "#" + nodeID
	}
	acc.pieces = append(acc.pieces, "@chat:"+seg.SessionID+nodeSuffix)
	acc.chatMentions = append(acc.chatMentions, ResolvedChatMention{
		Position:  pos,
		SessionID: seg.SessionID,
		NodeID:    cloneStringPtr(seg.NodeID),
		URI:       uri,
		Title:     cloneStringPtr(seg.Title),
	})
	return appendSerializedSegment(acc, chatSegmentWire{
		Type:      "chat",
		SessionID: seg.SessionID,
		NodeID:    seg.NodeID,
		URI:       uri,
		Title:     seg.Title,
	})
}

func compileCommandSegment(seg MessageSegment, acc *segmentAcc) error {
	raw := ""
	if seg.Name != nil {
		raw = *seg.Name
	}
	name := strings.TrimSpace(strings.TrimLeft(raw, "/"))
	if name == "" {
		return errno.InvalidRequest.WithMessage("Command segment name must not be empty.")
	}
	acc.commands = append(acc.commands, name)
	acc.pieces = append(acc.pieces, strings.TrimRight("/"+name+" "+seg.Args, " "))
	return appendSerializedSegment(acc, cmdSegmentWire{
		Type: "cmd",
		Name: name,
		Args: seg.Args,
	})
}

func compileSkillSegment(seg MessageSegment, acc *segmentAcc) error {
	raw := ""
	if seg.Name != nil {
		raw = strings.TrimSpace(*seg.Name)
	}
	raw = strings.TrimPrefix(raw, "/skill:")
	name := strings.TrimSpace(strings.TrimLeft(raw, "$/"))
	if name == "" {
		return errno.InvalidRequest.WithMessage("Skill segment name must not be empty.")
	}
	acc.skills = append(acc.skills, name)
	acc.pieces = append(acc.pieces, "$"+name)
	return appendSerializedSegment(acc, skillSegmentWire{
		Type:   "skill",
		Name:   name,
		Source: seg.Source,
	})
}

func formatLineSuffix(startLine, endLine *int) string {
	if startLine == nil {
		return ""
	}
	if endLine != nil {
		return fmt.Sprintf("#L%d-L%d", *startLine, *endLine)
	}
	return fmt.Sprintf("#L%d", *startLine)
}

func normalizeStructuredParts(parts []json.RawMessage) ([]json.RawMessage, int, error) {
	out := make([]json.RawMessage, 0, len(parts))
	imageCount := 0
	for _, raw := range parts {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' || !json.Valid(trimmed) {
			return nil, 0, errno.InvalidRequest.WithMessage("Structured part must not be null.")
		}
		var hdr structuredPartHeader
		if err := json.Unmarshal(trimmed, &hdr); err != nil {
			return nil, 0, errno.InvalidRequest.WithMessage("Structured part must be a valid JSON object.")
		}
		pType, _ := extractStrictJSONString(hdr.Type)
		switch pType {
		case "input_text", "text":
			text, ok := extractStrictJSONString(hdr.Text)
			if !ok {
				return nil, 0, errno.InvalidRequest.WithMessage("input_text part requires string 'text'.")
			}
			encoded, err := marshalCanonicalJSONBytes(inputTextPartWire{Type: "input_text", Text: text})
			if err != nil {
				return nil, 0, fmt.Errorf("marshal input_text part: %w", err)
			}
			out = append(out, json.RawMessage(encoded))
		case "input_image":
			imageCount++
			out = append(out, cloneRawJSON(trimmed))
		default:
			if strings.TrimSpace(pType) == "" {
				return nil, 0, errno.InvalidRequest.WithMessage("Structured part requires non-empty 'type'.")
			}
			out = append(out, cloneRawJSON(trimmed))
		}
	}
	return out, imageCount, nil
}

func mergeTextAndParts(
	renderedText string,
	normParts []json.RawMessage,
	onlyImageRefs bool,
) (rendered, fullText string, merged []json.RawMessage) {
	hasTextPart := false
	for _, p := range normParts {
		if partTypeOfRaw(p) == "input_text" {
			hasTextPart = true
			break
		}
	}
	merged = normParts
	if !hasTextPart && renderedText != "" && (!onlyImageRefs || len(normParts) == 0) {
		if encoded, err := marshalCanonicalJSONBytes(inputTextPartWire{Type: "input_text", Text: renderedText}); err == nil {
			merged = append([]json.RawMessage{json.RawMessage(encoded)}, normParts...)
		}
	}
	var fragments []string
	for _, p := range merged {
		if txt, ok := extractInputTextPart(p); ok {
			fragments = append(fragments, txt)
		}
	}
	if len(fragments) > 0 {
		fullText = strings.Join(fragments, "\n\n")
	} else {
		fullText = renderedText
	}
	if renderedText != "" {
		rendered = renderedText
	} else {
		rendered = fullText
	}
	return rendered, fullText, merged
}

func partTypeOfRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var hdr structuredPartHeader
	if err := json.Unmarshal(trimmed, &hdr); err != nil {
		return ""
	}
	t, _ := extractStrictJSONString(hdr.Type)
	return t
}

func extractInputTextPart(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	var hdr structuredPartHeader
	if err := json.Unmarshal(trimmed, &hdr); err != nil {
		return "", false
	}
	t, ok := extractStrictJSONString(hdr.Type)
	if !ok || t != "input_text" {
		return "", false
	}
	return extractStrictJSONString(hdr.Text)
}

func cloneRawJSON(raw []byte) json.RawMessage {
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return json.RawMessage(cp)
}
