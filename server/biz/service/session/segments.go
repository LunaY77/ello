package session

import (
	"context"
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
	Parts              []map[string]any
	SerializedSegments []map[string]any
	MentionedBots      []ResolvedBotMention
	FileMentions       []ResolvedFileMention
	ChatMentions       []ResolvedChatMention
	Commands           []string
	Skills             []string
	HasImages          bool
}

type segmentAcc struct {
	pieces        []string
	serialized    []map[string]any
	mentionedBots []ResolvedBotMention
	fileMentions  []ResolvedFileMention
	chatMentions  []ResolvedChatMention
	commands      []string
	skills        []string
	imageRefs     []int
}

// CompileMessagePayload compiles order-preserving segments[] and structured
// parts[] into a normalized RunInput payload.
func CompileMessagePayload(
	ctx context.Context,
	db *dal.DBPair,
	sessRow *model.Session,
	segments []MessageSegment,
	parts []map[string]any,
) (*CompiledMessagePayload, error) {
	if len(segments) == 0 && len(parts) == 0 {
		return nil, errno.ValidationError.WithMessage("Message requires non-empty 'segments' or 'parts'.")
	}
	acc := &segmentAcc{
		pieces:        make([]string, 0, len(segments)),
		serialized:    make([]map[string]any, 0, len(segments)),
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
		acc.serialized = append(acc.serialized, map[string]any{"type": "text", "text": seg.Text})
		return nil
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
		acc.serialized = append(acc.serialized, map[string]any{
			"type":          "image_ref",
			"index":         seg.Index,
			"attachment_id": seg.AttachmentID,
		})
		return nil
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
	acc.serialized = append(acc.serialized, map[string]any{
		"type":   "bot",
		"bot_id": botRow.ID,
		"name":   botRow.Name,
	})
	return nil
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
	acc.serialized = append(acc.serialized, map[string]any{
		"type":       "file",
		"path":       seg.Path,
		"project_id": pid,
		"uri":        uriPtr,
		"start_line": seg.StartLine,
		"end_line":   seg.EndLine,
	})
	return nil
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
	acc.serialized = append(acc.serialized, map[string]any{
		"type":       "chat",
		"session_id": seg.SessionID,
		"node_id":    seg.NodeID,
		"uri":        uri,
		"title":      seg.Title,
	})
	return nil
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
	acc.serialized = append(acc.serialized, map[string]any{
		"type": "cmd",
		"name": name,
		"args": seg.Args,
	})
	return nil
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
	acc.serialized = append(acc.serialized, map[string]any{
		"type":   "skill",
		"name":   name,
		"source": seg.Source,
	})
	return nil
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

func normalizeStructuredParts(parts []map[string]any) ([]map[string]any, int, error) {
	out := make([]map[string]any, 0, len(parts))
	imageCount := 0
	for _, raw := range parts {
		if raw == nil {
			return nil, 0, errno.InvalidRequest.WithMessage("Structured part must not be null.")
		}
		pType, _ := raw["type"].(string)
		switch pType {
		case "input_text", "text":
			text, ok := raw["text"].(string)
			if !ok {
				return nil, 0, errno.InvalidRequest.WithMessage("input_text part requires string 'text'.")
			}
			out = append(out, map[string]any{"type": "input_text", "text": text})
		case "input_image":
			imageCount++
			out = append(out, clonePayloadMap(raw))
		default:
			if strings.TrimSpace(pType) == "" {
				return nil, 0, errno.InvalidRequest.WithMessage("Structured part requires non-empty 'type'.")
			}
			out = append(out, clonePayloadMap(raw))
		}
	}
	return out, imageCount, nil
}

func mergeTextAndParts(
	renderedText string,
	normParts []map[string]any,
	onlyImageRefs bool,
) (rendered string, fullText string, merged []map[string]any) {
	hasTextPart := false
	for _, p := range normParts {
		if t, _ := p["type"].(string); t == "input_text" {
			hasTextPart = true
			break
		}
	}
	merged = normParts
	if !hasTextPart && renderedText != "" && (!onlyImageRefs || len(normParts) == 0) {
		merged = append([]map[string]any{{"type": "input_text", "text": renderedText}}, normParts...)
	}
	var fragments []string
	for _, p := range merged {
		if t, _ := p["type"].(string); t == "input_text" {
			if txt, ok := p["text"].(string); ok {
				fragments = append(fragments, txt)
			}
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
