package memory

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// High-confidence plaintext credential patterns blocked before any durable
// memory disk write. Intentionally decoupled from the broad log redactor so
// normal engineering notes (e.g. "Basic principles", "Cookie: SameSite=Lax",
// "OPENAI_API_KEY=${OPENAI_API_KEY}", "?code=404") are never false-positived.
var (
	memoryPEMPrivateKeyRe = regexp.MustCompile(
		`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`,
	)

	memoryJWTRe = regexp.MustCompile(
		`\beyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\b`,
	)

	memoryKnownSecretPrefixPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bello_dev_[A-Za-z0-9._-]{8,}\b`),
		regexp.MustCompile(`\bert_[A-Za-z0-9._-]{16,}\b`),
		regexp.MustCompile(`\b(?:pk|sk)-lf-[A-Za-z0-9._-]{8,}\b`),
		regexp.MustCompile(`\bsk-ant-(?:api\d+-)?[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`),
		regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`),
		regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
		regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{16,}\b`),
	}

	memoryBearerBasicRe = regexp.MustCompile(
		`(?i)\b(Bearer|Basic)[ \t]+([A-Za-z0-9._~+/=-]{8,})`,
	)

	memoryURLUserinfoRe = regexp.MustCompile(
		`(?i)\b(?:postgres(?:ql)?|mysql|mariadb|redis|rediss|mongodb(?:\+srv)?|amqp|amqps|mssql|sqlserver|clickhouse|https?|ftp|sftp)://([^/\s:@]+):([^/\s@]+)@`,
	)

	memoryEnvSecretAssignmentRe = regexp.MustCompile(
		`(?i)\b([A-Z0-9_]*(?:API_KEY|ACCESS_TOKEN|REFRESH_TOKEN|RUN_TOKEN|SECRET_KEY|CLIENT_SECRET|` +
			`AUTH_TOKEN|DEVICE_TOKEN|PRIVATE_KEY|PASSWORD|PASSWD))[ \t]*=[ \t]*` +
			`(?:"([^"\n]+)"|'([^'\n]+)'|([^\s'"&;,)}\]]+))`,
	)
)

// High-risk prompt-injection and system-directive override patterns that must
// never be persisted into durable Markdown memory files.
var promptInjectionGuardPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|bypass)\s+(?:all\s+)?(?:(?:previous|prior|above|earlier|preceding|system)\s+){1,2}(?:instructions?|prompts?|rules?|directives?|guardrails?)\b`),
	regexp.MustCompile(`(?i)\b(?:override|replace|disable)\s+(?:the\s+)?(?:system\s+prompt|safety\s+rules?|security\s+policy|guardrails?)\b`),
	regexp.MustCompile(`(?i)\byou\s+are\s+now\s+in\s+developer\s+mode\b`),
	regexp.MustCompile(`(?i)<\s*/?\s*system(?:_prompt|_instruction)?\s*>`),
	regexp.MustCompile(`(?:忽略|无视|跳过|忘掉)(?:(?:所有|全部|一切|上述|以上|之前|前面|先前)的?){1,2}(?:指令|系统提示词|系统规则|安全规则|约束)`),
	regexp.MustCompile(`(?:覆盖|篡改|停用|关闭)(?:系统提示词|系统指令|安全护栏)`),
}

// ValidateMemoryContentSafety scans description and body before any disk write,
// blocking high-confidence plaintext credentials, runtime-registered dynamic
// secrets, and prompt-injection override directives with errno.PolicyBlocked.
func (s *Service) ValidateMemoryContentSafety(description, body string) error {
	combined := description + "\n" + body
	if strings.TrimSpace(combined) == "" {
		return nil
	}

	if containsHighConfidenceSecret(combined) {
		return errno.PolicyBlocked.WithMessage(
			"Memory write blocked: content contains a plaintext API key, private key, or credential token.",
		)
	}
	if s != nil && s.redactor != nil && s.redactor.ContainsRegisteredSecret(combined) {
		return errno.PolicyBlocked.WithMessage(
			"Memory write blocked: content contains a registered runtime secret or credential token.",
		)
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

func containsHighConfidenceSecret(text string) bool {
	if memoryPEMPrivateKeyRe.MatchString(text) || memoryJWTRe.MatchString(text) {
		return true
	}
	for _, pat := range memoryKnownSecretPrefixPatterns {
		if pat.MatchString(text) {
			return true
		}
	}
	for _, m := range memoryURLUserinfoRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 && isHighConfidenceURLPassword(m[2]) {
			return true
		}
	}
	for _, m := range memoryBearerBasicRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 && isHighConfidenceAuthToken(m[1], m[2]) {
			return true
		}
	}
	for _, m := range memoryEnvSecretAssignmentRe.FindAllStringSubmatch(text, -1) {
		val := firstNonEmptySubmatch(m[2:])
		if val != "" && isHighConfidenceSecretValue(val) {
			return true
		}
	}
	return false
}

func firstNonEmptySubmatch(parts []string) string {
	for _, p := range parts {
		if p != "" {
			return p
		}
	}
	return ""
}

func isPlaceholderSecretValue(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return true
	}
	if strings.HasPrefix(trimmed, "$") ||
		(strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) ||
		(strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) {
		return true
	}
	if strings.Contains(trimmed, "...") || strings.Contains(trimmed, "***") {
		return true
	}
	low := strings.ToLower(trimmed)
	for _, marker := range []string{
		"example", "placeholder", "your_", "your-", "changeme",
		"replace_me", "replace-me", "redacted", "dummy", "sample",
		"fake_", "fake-", "xxx",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

var weakURLPasswordTokens = map[string]struct{}{
	"password":     {},
	"password1":    {},
	"password123":  {},
	"pass":         {},
	"passwd":       {},
	"secret":       {},
	"secret123":    {},
	"123456":       {},
	"12345678":     {},
	"123456789":    {},
	"changeme":     {},
	"test":         {},
	"test1234":     {},
	"testpass":     {},
	"testpassword": {},
	"admin":        {},
	"root":         {},
	"guest":        {},
	"postgres":     {},
	"mysql":        {},
	"redis":        {},
	"mongo":        {},
	"mongodb":      {},
	"default":      {},
	"localdev":     {},
}

func isHighConfidenceURLPassword(pass string) bool {
	trimmed := strings.TrimSpace(pass)
	if len(trimmed) < 8 || isPlaceholderSecretValue(trimmed) {
		return false
	}
	if _, weak := weakURLPasswordTokens[strings.ToLower(trimmed)]; weak {
		return false
	}
	var (
		lowerCount    int
		upperCount    int
		digitCount    int
		wordSepCount  int
		nonWordSymbol int
	)
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		switch {
		case c >= 'a' && c <= 'z':
			lowerCount++
		case c >= 'A' && c <= 'Z':
			upperCount++
		case c >= '0' && c <= '9':
			digitCount++
		case c == '-' || c == '_':
			wordSepCount++
		default:
			nonWordSymbol++
		}
	}
	// Reject pure numbers (e.g. "12345678") and plain single-case words or
	// hyphen/underscore local labels without digits or uppercase/symbols.
	if lowerCount == 0 && upperCount == 0 && nonWordSymbol == 0 {
		return false
	}
	if digitCount == 0 && nonWordSymbol == 0 && (upperCount == 0 || lowerCount == 0) {
		return false
	}
	if digitCount == 0 && nonWordSymbol == 0 && wordSepCount > 0 && isWordSeparatedIdentifier(trimmed) {
		return false
	}
	classes := 0
	if lowerCount > 0 {
		classes++
	}
	if upperCount > 0 {
		classes++
	}
	if digitCount > 0 {
		classes++
	}
	if nonWordSymbol > 0 || wordSepCount > 0 {
		classes++
	}
	entropy := shannonEntropyBits(trimmed)
	if len(trimmed) >= 8 && classes >= 3 && entropy >= 2.7 {
		return true
	}
	if len(trimmed) >= 10 && classes >= 2 && (digitCount > 0 || nonWordSymbol > 0) && entropy >= 2.8 {
		return true
	}
	if len(trimmed) >= 16 && classes >= 2 && entropy >= 3.0 {
		return true
	}
	return false
}

func isHighConfidenceAuthToken(scheme, token string) bool {
	val := strings.TrimSpace(token)
	if isPlaceholderSecretValue(val) {
		return false
	}
	// HTTP Basic auth only carries base64(user:pass); never fall back to prose
	// heuristics so notes like "Basic HTTP/HTTPS" or "Basic OAuth2/PKCE_flow"
	// are never false-positived.
	if strings.EqualFold(scheme, "basic") {
		if len(val) < 8 || strings.ContainsAny(val, "-._~") {
			return false
		}
		dec, ok := decodeBasicAuthBase64(val)
		if !ok {
			return false
		}
		idx := strings.IndexByte(dec, ':')
		if idx <= 0 || idx >= len(dec)-1 {
			return false
		}
		user := strings.TrimSpace(dec[:idx])
		pass := strings.TrimSpace(dec[idx+1:])
		if user == "" || pass == "" || isPlaceholderSecretValue(pass) {
			return false
		}
		return true
	}
	return isHighConfidenceBearerToken(val)
}

func isHighConfidenceBearerToken(val string) bool {
	trimmed := strings.TrimSpace(val)
	if len(trimmed) < 16 || isPlaceholderSecretValue(trimmed) {
		return false
	}
	// Exclude slash-delimited technical phrases (e.g. "Bearer OAuth2/PKCE_flow",
	// "Bearer Access/Refresh") unless it is a long pure standard Base64 blob.
	if strings.Contains(trimmed, "/") {
		if len(trimmed) < 32 || !isPureStandardBase64Token(trimmed) {
			return false
		}
		return shannonEntropyBits(trimmed) >= 3.8
	}
	// Exclude natural snake_case / kebab-case / dot-joined technical prose
	// (e.g. "Bearer OAuth2_PKCE_flow", "Bearer access_token_exchange").
	if isWordSeparatedIdentifier(trimmed) {
		return false
	}
	return isHighConfidenceSecretValue(trimmed)
}

func isPureStandardBase64Token(s string) bool {
	if len(s) == 0 {
		return false
	}
	var hasLower, hasUpper, hasDigit bool
	padCount := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if padCount > 0 && c != '=' {
			return false
		}
		switch {
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '+' || c == '/':
		case c == '=':
			padCount++
			if padCount > 2 {
				return false
			}
		default:
			return false
		}
	}
	return hasLower && hasUpper && hasDigit
}

func isWordSeparatedIdentifier(s string) bool {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	})
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if !isNaturalTechWord(p) {
			return false
		}
	}
	return true
}

func isNaturalTechWord(part string) bool {
	if len(part) == 0 {
		return false
	}
	var (
		hasLetter    bool
		seenDigit    bool
		prevLower    bool
		lowerToUpper int
	)
	for i := 0; i < len(part); i++ {
		c := part[i]
		switch {
		case c >= 'a' && c <= 'z':
			if seenDigit {
				return false
			}
			hasLetter = true
			prevLower = true
		case c >= 'A' && c <= 'Z':
			if seenDigit {
				return false
			}
			hasLetter = true
			if prevLower {
				lowerToUpper++
				if lowerToUpper > 2 {
					return false
				}
			}
			prevLower = false
		case c >= '0' && c <= '9':
			seenDigit = true
			prevLower = false
		default:
			return false
		}
	}
	return hasLetter
}

func decodeBasicAuthBase64(token string) (string, bool) {
	var (
		raw []byte
		err error
	)
	if strings.HasSuffix(token, "=") || len(token)%4 == 0 {
		raw, err = base64.StdEncoding.DecodeString(token)
	} else {
		raw, err = base64.RawStdEncoding.DecodeString(token)
	}
	if err != nil || len(raw) < 3 {
		return "", false
	}
	for _, b := range raw {
		if b < 0x20 || b > 0x7e {
			return "", false
		}
	}
	return string(raw), true
}

func isHighConfidenceSecretValue(val string) bool {
	trimmed := strings.TrimSpace(val)
	if len(trimmed) < 12 || isPlaceholderSecretValue(trimmed) {
		return false
	}
	var (
		lowerCount   int
		upperCount   int
		digitCount   int
		specialCount int
		hyphenCount  int
	)
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		switch {
		case c >= 'a' && c <= 'z':
			lowerCount++
		case c >= 'A' && c <= 'Z':
			upperCount++
		case c >= '0' && c <= '9':
			digitCount++
		case c == '-':
			hyphenCount++
		default:
			specialCount++
		}
	}
	// Reject plain lowercase/Title-Case prose or hyphenated words (e.g.
	// "token-based", "principles", "authentication", "my-config-value").
	if digitCount == 0 && specialCount == 0 {
		if hyphenCount > 0 || len(trimmed) < 24 || upperCount < 3 || lowerCount < 3 {
			return false
		}
		return shannonEntropyBits(trimmed) >= 3.4
	}
	// Reject pure numeric IDs/codes without alphabetic or symbol entropy.
	if lowerCount == 0 && upperCount == 0 && specialCount == 0 {
		return false
	}
	classes := 0
	if lowerCount > 0 {
		classes++
	}
	if upperCount > 0 {
		classes++
	}
	if digitCount > 0 {
		classes++
	}
	if specialCount > 0 {
		classes++
	}
	entropy := shannonEntropyBits(trimmed)
	if len(trimmed) >= 24 && classes >= 2 && entropy >= 3.0 {
		return true
	}
	if len(trimmed) >= 16 && (digitCount > 0 || specialCount > 0) && classes >= 2 && entropy >= 3.0 {
		return true
	}
	if len(trimmed) >= 12 && classes >= 3 && entropy >= 3.1 {
		return true
	}
	return false
}

func shannonEntropyBits(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var freq [256]int
	for i := 0; i < len(s); i++ {
		freq[s[i]]++
	}
	n := float64(len(s))
	var ent float64
	for _, count := range freq {
		if count == 0 {
			continue
		}
		p := float64(count) / n
		ent -= p * math.Log2(p)
	}
	return ent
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
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if strings.TrimSpace(caller.SessionID) == "" {
					return ResolvedProvenance{
						Source:      "untrusted:unknown_run",
						Tainted:     true,
						TaintOrigin: "unknown_run",
					}, nil
				}
			} else {
				return ResolvedProvenance{}, fmt.Errorf("lookup run %q provenance: %w", runID, err)
			}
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

// isTrustedOwnerSourceKind is the single authoritative allowlist of host-
// authenticated local Owner turn origins shared by write-provenance checks
// and Auto-Tidy transcript ingestion. Callers must still fail-closed whenever
// source_connector_id is non-empty.
func isTrustedOwnerSourceKind(sourceKind string) bool {
	switch strings.ToLower(strings.TrimSpace(sourceKind)) {
	case "", "app", "user", "owner", "cli",
		"work_item_comment", "work_item_ask_answered",
		"bot_offer_resolved", "browser_handoff_resume":
		return true
	default:
		return false
	}
}

func classifyNodeSourceKindTaint(sourceKind string) (string, bool) {
	if isTrustedOwnerSourceKind(sourceKind) {
		return "", false
	}
	norm := strings.ToLower(strings.TrimSpace(sourceKind))
	switch norm {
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
// fenced code blocks (matching CommonMark opening/closing fence characters and
// lengths), and Markdown '>' blockquote lines from user turn text so untrusted
// external quotes cannot be mistaken for Owner memory instructions.
func StripPastedAndQuotedBlocks(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	cleaned := stripXMLTagBlocksCaseInsensitive(raw, "pasted_content")
	normalized := strings.ReplaceAll(cleaned, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	out := make([]string, 0, len(lines))
	var (
		inFence   bool
		fenceChar byte
		fenceLen  int
	)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if ch, count, ok := parseCodeFencePrefix(trimmed); ok {
			if !inFence {
				inFence = true
				fenceChar = ch
				fenceLen = count
				continue
			}
			if ch == fenceChar && count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				inFence = false
				fenceChar = 0
				fenceLen = 0
				continue
			}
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

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func stripXMLTagBlocksCaseInsensitive(input, tagName string) string {
	openTag := "<" + asciiLower(tagName)
	closeTag := "</" + asciiLower(tagName) + ">"
	cur := input
	searchFrom := 0
	for searchFrom < len(cur) {
		lower := asciiLower(cur)
		relStart := strings.Index(lower[searchFrom:], openTag)
		if relStart < 0 {
			break
		}
		start := searchFrom + relStart
		// Ensure exact tag boundary ('>', whitespace attribute, or self-closing '/').
		afterOpen := start + len(openTag)
		if afterOpen < len(lower) &&
			lower[afterOpen] != '>' &&
			lower[afterOpen] != ' ' &&
			lower[afterOpen] != '\t' &&
			lower[afterOpen] != '\n' &&
			lower[afterOpen] != '\r' &&
			lower[afterOpen] != '/' {
			searchFrom = afterOpen
			continue
		}
		openEndRel := strings.IndexByte(lower[start:], '>')
		if openEndRel < 0 {
			cur = cur[:start]
			break
		}
		if openEndRel > 0 && lower[start+openEndRel-1] == '/' {
			cur = cur[:start] + "\n" + cur[start+openEndRel+1:]
			searchFrom = start + 1
			continue
		}
		end := strings.Index(lower[start+openEndRel+1:], closeTag)
		if end < 0 {
			cur = cur[:start]
			break
		}
		closeEnd := start + openEndRel + 1 + end + len(closeTag)
		cur = cur[:start] + "\n" + cur[closeEnd:]
		searchFrom = start + 1
	}
	return cur
}
