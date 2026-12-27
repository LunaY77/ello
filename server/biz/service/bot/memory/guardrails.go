package memory

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const secretScanSentinel = "\x00ELLO_MEMORY_SECRET_DETECTED\x00"

var defaultMemorySecretScanner = eventbus.NewSecretRedactor(
	eventbus.WithReplacement(secretScanSentinel),
)

// High-risk prompt-injection and system-directive override patterns that must
// never be persisted into durable Markdown memory files.
var promptInjectionGuardPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|bypass)\s+(?:all\s+)?(?:(?:previous|prior|above|earlier|preceding|system)\s+){1,2}(?:instructions?|prompts?|rules?|directives?|guardrails?)\b`),
	regexp.MustCompile(`(?i)\b(?:override|replace|disable)\s+(?:the\s+)?(?:system\s+prompt|safety\s+rules?|security\s+policy|guardrails?)\b`),
	regexp.MustCompile(`(?i)\byou\s+are\s+now\s+in\s+developer\s+mode\b`),
	regexp.MustCompile(`(?i)<\s*/?\s*system(?:_prompt|_instruction)?\s*>`),
	regexp.MustCompile(`(?:忽略|无视|跳过|忘掉)(?:所有|全部|上述|之前的|前面的|先前的)?(?:指令|系统提示词|系统规则|安全规则|约束)`),
	regexp.MustCompile(`(?:覆盖|篡改|停用|关闭)(?:系统提示词|系统指令|安全护栏)`),
}

// ValidateMemoryContentSafety scans description and body before any disk write,
// blocking plaintext credentials (via pkg/eventbus.SecretRedactor plus optional
// runtime dynamic secret registry) and prompt-injection override directives with
// errno.PolicyBlocked.
func (s *Service) ValidateMemoryContentSafety(description, body string) error {
	combined := description + "\n" + body
	if strings.TrimSpace(combined) == "" {
		return nil
	}

	if strings.Contains(defaultMemorySecretScanner.RedactText(combined), secretScanSentinel) {
		return errno.PolicyBlocked.WithMessage(
			"Memory write blocked: content contains a plaintext API key, private key, or credential token.",
		)
	}
	if s != nil && s.redactor != nil {
		// Check runtime-registered dynamic secrets without false-positiving on
		// already-redacted "[REDACTED]" markers.
		placeholder := s.redactor.Replacement()
		if placeholder == "" {
			placeholder = eventbus.DefaultReplacement
		}
		preCount := strings.Count(combined, placeholder)
		after := s.redactor.RedactText(combined)
		if after != combined && strings.Count(after, placeholder) > preCount {
			return errno.PolicyBlocked.WithMessage(
				"Memory write blocked: content contains a registered runtime secret or credential token.",
			)
		}
	}

	for _, pat := range promptInjectionGuardPatterns {
		if pat.MatchString(combined) {
			return errno.PolicyBlocked.WithMessage(
				"Memory write blocked: content contains a prompt-injection or instruction-override pattern.",
			)
		}
	}
	return nil
}

// WriteCaller identifies the authenticated execution context initiating a memory
// mutation. IsAgentRun is false for host operators and desktop UI clients.
type WriteCaller struct {
	IsAgentRun bool
	BotID      string
	SessionID  string
	RunID      string
}

// ResolvedProvenance captures the server-verified source trust classification
// for a memory mutation. Callers can never forge Source via frontmatter or body.
type ResolvedProvenance struct {
	Source        string // "owner" | "agent" | "untrusted:<origin>"
	ExplicitOwner bool   // true strictly for host operator / desktop UI writes (!IsAgentRun)
	Tainted       bool   // true when the calling run or session touched external/non-owner sources
	TaintOrigin   string // e.g. "connector", "webhook", "external_event", "mail", "automation", "delegation"
}

// ResolveWriteProvenance determines the authoritative trust level of a write
// request by inspecting SQLite runs, sessions, and active-branch session_nodes.
func (s *Service) ResolveWriteProvenance(ctx context.Context, caller WriteCaller) (ResolvedProvenance, error) {
	if !caller.IsAgentRun {
		return ResolvedProvenance{
			Source:        SourceOwner,
			ExplicitOwner: true,
			Tainted:       false,
		}, nil
	}

	if s == nil || s.db == nil {
		return ResolvedProvenance{
			Source:      "untrusted:unknown",
			Tainted:     true,
			TaintOrigin: "unknown",
		}, nil
	}

	// 1. Inspect runs.trigger_kind when RunID is present.
	if runID := strings.TrimSpace(caller.RunID); runID != "" {
		rq := s.db.ReaderQuery.Run
		runRow, err := rq.WithContext(ctx).Where(rq.ID.Eq(runID)).First()
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return ResolvedProvenance{}, fmt.Errorf("lookup run %q provenance: %w", runID, err)
		}
		if runRow != nil {
			if origin, tainted := classifyTriggerTaint(runRow.TriggerKind); tainted {
				return ResolvedProvenance{
					Source:      "untrusted:" + origin,
					Tainted:     true,
					TaintOrigin: origin,
				}, nil
			}
			if strings.TrimSpace(caller.SessionID) == "" {
				caller.SessionID = runRow.SessionID
			}
		}
	}

	// 2. Inspect sessions.session_kind and active-branch session_nodes.source_kind.
	sessID := strings.TrimSpace(caller.SessionID)
	if sessID == "" {
		// In-process agent call without a bound interactive owner session defaults
		// to "agent" (untainted internal agent, non-owner for manual lock purposes).
		return ResolvedProvenance{
			Source:        SourceAgent,
			ExplicitOwner: false,
			Tainted:       false,
		}, nil
	}

	sq := s.db.ReaderQuery.Session
	sessRow, err := sq.WithContext(ctx).Where(sq.ID.Eq(sessID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ResolvedProvenance{
				Source:      "untrusted:unknown_session",
				Tainted:     true,
				TaintOrigin: "unknown_session",
			}, nil
		}
		return ResolvedProvenance{}, fmt.Errorf("lookup session %q provenance: %w", sessID, err)
	}
	if origin, tainted := classifySessionKindTaint(sessRow.SessionKind); tainted {
		return ResolvedProvenance{
			Source:      "untrusted:" + origin,
			Tainted:     true,
			TaintOrigin: origin,
		}, nil
	}

	sn := s.db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Select(sn.SourceKind, sn.SourceConnectorID).
		Where(sn.SessionID.Eq(sessID), sn.IsOnActiveBranch.Eq(1)).
		Order(sn.Seq.Desc()).
		Find()
	if err != nil {
		return ResolvedProvenance{}, fmt.Errorf("inspect session %q node provenance: %w", sessID, err)
	}
	for _, n := range nodes {
		if n.SourceConnectorID != nil && strings.TrimSpace(*n.SourceConnectorID) != "" {
			return ResolvedProvenance{
				Source:      "untrusted:connector",
				Tainted:     true,
				TaintOrigin: "connector",
			}, nil
		}
		if n.SourceKind != nil {
			if origin, tainted := classifyNodeSourceKindTaint(*n.SourceKind); tainted {
				return ResolvedProvenance{
					Source:      "untrusted:" + origin,
					Tainted:     true,
					TaintOrigin: origin,
				}, nil
			}
		}
	}

	return ResolvedProvenance{
		Source:        SourceOwner,
		ExplicitOwner: false,
		Tainted:       false,
	}, nil
}

func classifyTriggerTaint(triggerKind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(triggerKind)) {
	case "", "user", "approval_resume":
		return "", false
	case "connector":
		return "connector", true
	case "automation":
		return "automation", true
	case "delegation", "swarm_critical_wake":
		return "delegation", true
	case "mailbox_wake":
		return "mail", true
	default:
		return sanitizeOriginToken(triggerKind), true
	}
}

func classifySessionKindTaint(sessionKind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(sessionKind)) {
	case "home", "project", "btw":
		return "", false
	case "automation":
		return "automation", true
	case "delegation":
		return "delegation", true
	default:
		return sanitizeOriginToken(sessionKind), true
	}
}

func classifyNodeSourceKindTaint(sourceKind string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(sourceKind))
	switch norm {
	case "", "user", "owner":
		return "", false
	case "mailbox", "mail", "bot_mail":
		return "mail", true
	case "connector", "webhook", "external_event", "automation", "delegation":
		return norm, true
	default:
		return sanitizeOriginToken(norm), true
	}
}

func sanitizeOriginToken(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if clean == "" {
		return "external"
	}
	var b strings.Builder
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "external"
	}
	return b.String()
}

// CheckBotProjectWriteAccess verifies that botID holds non-readonly write
// permission on projectID (either explicit bot_projects.access_role == "member"
// or projects.default_bot_id == botID without a readonly override). Returns
// errno.AuthForbidden when bot_projects.access_role == "readonly" or when no
// member write relationship exists.
func (s *Service) CheckBotProjectWriteAccess(ctx context.Context, botID, projectID string) error {
	cleanBot := strings.TrimSpace(botID)
	cleanProj := strings.TrimSpace(projectID)
	if cleanBot == "" {
		return nil
	}
	if cleanProj == "" {
		return errno.ValidationError.WithMessage("project_id is required.")
	}
	if err := s.requireProject(ctx, cleanProj); err != nil {
		return err
	}

	bp := s.db.ReaderQuery.BotProject
	grant, err := bp.WithContext(ctx).
		Where(bp.BotID.Eq(cleanBot), bp.ProjectID.Eq(cleanProj)).
		First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("check bot_projects access_role: %w", err)
	}
	if grant != nil {
		if strings.EqualFold(strings.TrimSpace(grant.AccessRole), "readonly") {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Bot %q has readonly access to project %q and cannot modify project shared memory.", cleanBot, cleanProj),
			)
		}
		return nil
	}

	pq := s.db.ReaderQuery.Project
	proj, pErr := pq.WithContext(ctx).Where(pq.ID.Eq(cleanProj)).First()
	if pErr != nil {
		if errors.Is(pErr, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage(fmt.Sprintf("Project %q was not found.", cleanProj))
		}
		return fmt.Errorf("lookup project %q default_bot_id: %w", cleanProj, pErr)
	}
	if proj.DefaultBotID != nil && strings.TrimSpace(*proj.DefaultBotID) == cleanBot {
		return nil
	}
	return errno.AuthForbidden.WithMessage(
		fmt.Sprintf("Bot %q does not have member write access to project %q.", cleanBot, cleanProj),
	)
}

// StripPastedAndQuotedBlocks removes <pasted_content>...</pasted_content> spans,
// fenced code blocks, and Markdown '>' blockquote lines from user turn text so
// untrusted external quotes cannot be mistaken for Owner memory instructions.
func StripPastedAndQuotedBlocks(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	cleaned := stripXMLTagBlocksCaseInsensitive(raw, "pasted_content")
	normalized := strings.ReplaceAll(cleaned, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func stripXMLTagBlocksCaseInsensitive(input, tagName string) string {
	openTag := "<" + strings.ToLower(tagName)
	closeTag := "</" + strings.ToLower(tagName) + ">"
	cur := input
	for {
		lower := strings.ToLower(cur)
		start := strings.Index(lower, openTag)
		if start < 0 {
			break
		}
		// Ensure tag boundary ('>' or whitespace attribute).
		afterOpen := start + len(openTag)
		if afterOpen < len(lower) && lower[afterOpen] != '>' && lower[afterOpen] != ' ' && lower[afterOpen] != '\t' && lower[afterOpen] != '\n' && lower[afterOpen] != '/' {
			break
		}
		openEndRel := strings.IndexByte(lower[start:], '>')
		if openEndRel < 0 {
			cur = cur[:start]
			break
		}
		end := strings.Index(lower[start+openEndRel+1:], closeTag)
		if end < 0 {
			cur = cur[:start]
			break
		}
		closeEnd := start + openEndRel + 1 + end + len(closeTag)
		cur = cur[:start] + "\n" + cur[closeEnd:]
	}
	return cur
}
