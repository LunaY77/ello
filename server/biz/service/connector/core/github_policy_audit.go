package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// GitHubPolicyModeAll authorizes every Bot to invoke host GitHub credentials.
	GitHubPolicyModeAll = "all"
	// GitHubPolicyModeAllowlist restricts GitHub invocation strictly to Bots listed
	// in connector_bot_acl on the built-in GitHub connector.
	GitHubPolicyModeAllowlist = "allowlist"

	githubPolicyConfigKey     = "bot_access_mode"
	githubBuiltinConnectorKey = "github"
	maxAuditDetailRunes       = 512
)

// AuditOutcome enumerates persisted connector_audit_logs.outcome values.
type AuditOutcome string

// Supported audit outcome constants persisted in connector_audit_logs.outcome.
const (
	AuditOutcomeAllowed AuditOutcome = "allowed"
	AuditOutcomeDenied  AuditOutcome = "denied"
	AuditOutcomeError   AuditOutcome = "error"
)

// ErrGitHubBotForbidden is returned when a Bot attempts to invoke GitHub bridge
// operations while the GitHub access policy is set to allowlist without granting
// that Bot access.
var ErrGitHubBotForbidden = errno.AuthForbidden.
	WithMessage("Bot is not authorized to use GitHub credentials under the current allowlist policy.").
	WithDetails(map[string]string{"scope_kind": "github_bot_allowlist"}).
	WithDiagnosis(errno.CategoryAuth, errno.StagePolicyGuard, "github_bot_forbidden")

// GitHubAccessPolicy describes the effective per-Bot GitHub credential policy.
type GitHubAccessPolicy struct {
	ConnectorID   string   `json:"connector_id"`
	Mode          string   `json:"mode"`
	AllowedBotIDs []string `json:"allowed_bot_ids"`
	Revision      int64    `json:"revision"`
	UpdatedAt     string   `json:"updated_at"`
}

// GitHubAccessCheckResult reports whether a Bot is permitted to invoke GitHub
// along with metadata used for recording connector_audit_logs.
type GitHubAccessCheckResult struct {
	Allowed     bool
	Mode        string
	ConnectorID *string
	BotName     string
}

// AuditLogInput carries the fields persisted to connector_audit_logs.
type AuditLogInput struct {
	ConnectorID   *string
	ConnectorKind string
	BotID         string
	BotName       string
	SessionID     *string
	RunID         *string
	Operation     string
	TargetRef     *string
	Outcome       AuditOutcome
	Detail        string
}

// AuditLogView is the read-only projection of a connector_audit_logs record.
type AuditLogView struct {
	ID            string  `json:"id"`
	ConnectorID   *string `json:"connector_id,omitempty"`
	ConnectorKind string  `json:"connector_kind"`
	BotID         string  `json:"bot_id"`
	BotName       string  `json:"bot_name"`
	SessionID     *string `json:"session_id,omitempty"`
	RunID         *string `json:"run_id,omitempty"`
	Operation     string  `json:"operation"`
	TargetRef     *string `json:"target_ref,omitempty"`
	Outcome       string  `json:"outcome"`
	Detail        string  `json:"detail"`
	CreatedAt     string  `json:"created_at"`
}

// AuditLogFilter narrows keyset-paginated connector_audit_logs queries.
type AuditLogFilter struct {
	Kind        string
	ConnectorID string
	BotID       string
	Outcome     string
	Cursor      string
	Limit       int
}

// AuditLogPage returns keyset-paginated connector audit entries.
type AuditLogPage struct {
	Items      []AuditLogView `json:"items"`
	NextCursor *string        `json:"next_cursor,omitempty"`
	HasMore    bool           `json:"has_more"`
}

// GetGitHubPolicy reads the active per-Bot GitHub credential access policy.
// When no GitHub connector row exists yet, it returns the out-of-the-box
// default mode="all" without mutating database state.
func (m *Manager) GetGitHubPolicy(ctx context.Context) (*GitHubAccessPolicy, error) {
	return GetGitHubPolicyFromDB(ctx, m.db)
}

// GetGitHubPolicyFromDB reads the active per-Bot GitHub credential access policy
// from the primary kind="github" connector row and its connector_bot_acl entries.
func GetGitHubPolicyFromDB(ctx context.Context, db *dal.DBPair) (*GitHubAccessPolicy, error) {
	if db == nil {
		return &GitHubAccessPolicy{Mode: GitHubPolicyModeAll, AllowedBotIDs: []string{}}, nil
	}
	conn, found, err := findPrimaryGitHubConnector(ctx, db)
	if err != nil {
		return nil, err
	}
	if !found {
		return &GitHubAccessPolicy{
			Mode:          GitHubPolicyModeAll,
			AllowedBotIDs: []string{},
		}, nil
	}
	mode := parseGitHubPolicyMode(conn.ConfigJSON)
	allowed, err := listConnectorAllowedBots(ctx, db, conn.ID)
	if err != nil {
		return nil, err
	}
	return &GitHubAccessPolicy{
		ConnectorID:   conn.ID,
		Mode:          mode,
		AllowedBotIDs: allowed,
		Revision:      conn.Revision,
		UpdatedAt:     conn.UpdatedAt,
	}, nil
}

// UpdateGitHubPolicy atomically persists the per-Bot GitHub access policy mode
// ("all" | "allowlist") and replaces connector_bot_acl on the built-in GitHub
// connector (auto-creating the built-in GitHub connector record if absent).
func (m *Manager) UpdateGitHubPolicy(ctx context.Context, mode string, botIdentifiers []string) (*GitHubAccessPolicy, error) {
	if err := m.assertAccepting(); err != nil {
		return nil, err
	}
	cleanMode := strings.ToLower(strings.TrimSpace(mode))
	if cleanMode != GitHubPolicyModeAll && cleanMode != GitHubPolicyModeAllowlist {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid GitHub policy mode %q; allowed: all, allowlist.", mode))
	}

	resolvedBotIDs, err := resolveDistinctBotIDs(ctx, m.db, botIdentifiers)
	if err != nil {
		return nil, err
	}

	now := m.db.NowISO()
	var updatedConn *model.Connector
	if err := m.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		c := tx.Connector
		existing, findErr := c.WithContext(ctx).
			Where(c.Kind.Eq(githubBuiltinConnectorKey)).
			Order(c.CreatedAt.Asc(), c.ID.Asc()).
			First()
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("load github connector for policy update: %w", findErr)
		}

		action := dal.ChangeActionUpdated
		if existing == nil {
			cid, idErr := constants.NewPrefixedID(constants.PrefixConnector)
			if idErr != nil {
				return nil, idErr
			}
			cfgJSON, cfgErr := withGitHubPolicyMode(`{"auth_mode":"gh_cli","host":"github.com"}`, cleanMode)
			if cfgErr != nil {
				return nil, cfgErr
			}
			existing = &model.Connector{
				ID:              cid,
				Kind:            githubBuiltinConnectorKey,
				Name:            "GitHub",
				Mark:            "",
				Enabled:         1,
				ConfigJSON:      cfgJSON,
				ConnectionState: string(StateDisconnected),
				Revision:        1,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			if createErr := c.WithContext(ctx).Create(existing); createErr != nil {
				return nil, fmt.Errorf("create built-in github connector: %w", createErr)
			}
			action = dal.ChangeActionCreated
		} else {
			cfgJSON, cfgErr := withGitHubPolicyMode(existing.ConfigJSON, cleanMode)
			if cfgErr != nil {
				return nil, cfgErr
			}
			nextRev := existing.Revision + 1
			if _, updErr := c.WithContext(ctx).
				Where(c.ID.Eq(existing.ID)).
				UpdateSimple(
					c.ConfigJSON.Value(cfgJSON),
					c.Revision.Value(nextRev),
					c.UpdatedAt.Value(now),
				); updErr != nil {
				return nil, fmt.Errorf("update github connector policy: %w", updErr)
			}
			existing.ConfigJSON = cfgJSON
			existing.Revision = nextRev
			existing.UpdatedAt = now
		}

		acl := tx.ConnectorBotACL
		if _, delErr := acl.WithContext(ctx).Where(acl.ConnectorID.Eq(existing.ID)).Delete(); delErr != nil {
			return nil, fmt.Errorf("clear github connector bot acl: %w", delErr)
		}
		for _, botID := range resolvedBotIDs {
			if addErr := acl.WithContext(ctx).Create(&model.ConnectorBotACL{
				ConnectorID: existing.ID,
				BotID:       botID,
			}); addErr != nil {
				return nil, fmt.Errorf("grant github connector bot acl %q: %w", botID, addErr)
			}
		}

		updatedConn = existing
		rev := existing.Revision
		return []dal.OutboxEvent{{
			Entity:   "connector",
			Action:   action,
			EntityID: existing.ID,
			Revision: &rev,
			Patch:    connectorOutboxPatch{Kind: existing.Kind, Name: existing.Name},
		}}, nil
	}); err != nil {
		return nil, err
	}

	return &GitHubAccessPolicy{
		ConnectorID:   updatedConn.ID,
		Mode:          cleanMode,
		AllowedBotIDs: resolvedBotIDs,
		Revision:      updatedConn.Revision,
		UpdatedAt:     updatedConn.UpdatedAt,
	}, nil
}

// CheckGitHubBotAccess evaluates whether botID is authorized to invoke GitHub
// bridge operations under the persisted policy and resolves the caller's bot
// display name for audit attribution.
func CheckGitHubBotAccess(ctx context.Context, db *dal.DBPair, botID string) (GitHubAccessCheckResult, error) {
	cleanBotID := strings.TrimSpace(botID)
	res := GitHubAccessCheckResult{
		Allowed: true,
		Mode:    GitHubPolicyModeAll,
	}
	if db == nil {
		return res, nil
	}

	if cleanBotID != "" {
		b := db.ReaderQuery.Bot
		if row, err := b.WithContext(ctx).Select(b.Name).Where(b.ID.Eq(cleanBotID)).First(); err == nil && row != nil {
			res.BotName = row.Name
		}
	}

	conn, found, err := findPrimaryGitHubConnector(ctx, db)
	if err != nil {
		return GitHubAccessCheckResult{}, err
	}
	if !found {
		return res, nil
	}
	cid := conn.ID
	res.ConnectorID = &cid
	res.Mode = parseGitHubPolicyMode(conn.ConfigJSON)
	if res.Mode != GitHubPolicyModeAllowlist {
		res.Allowed = true
		return res, nil
	}
	if cleanBotID == "" {
		res.Allowed = false
		return res, nil
	}
	acl := db.ReaderQuery.ConnectorBotACL
	cnt, err := acl.WithContext(ctx).Where(acl.ConnectorID.Eq(conn.ID), acl.BotID.Eq(cleanBotID)).Count()
	if err != nil {
		return GitHubAccessCheckResult{}, fmt.Errorf("check github bot acl: %w", err)
	}
	res.Allowed = cnt > 0
	return res, nil
}

// RecordAuditLog persists a single connector invocation audit entry in
// connector_audit_logs. Callers should treat persistence errors as best-effort
// warnings so audit logging never masks the primary domain result.
func RecordAuditLog(ctx context.Context, db *dal.DBPair, redactor SecretRedactor, in AuditLogInput) error {
	if db == nil {
		return nil
	}
	id, err := constants.NewPrefixedID(constants.PrefixConnectorAudit)
	if err != nil {
		return err
	}
	detail := strings.TrimSpace(in.Detail)
	if redactor != nil && detail != "" {
		detail = redactor.RedactText(detail)
	}
	detail = truncateRunes(detail, maxAuditDetailRunes)

	kind := strings.ToLower(strings.TrimSpace(in.ConnectorKind))
	if kind == "" {
		kind = githubBuiltinConnectorKey
	}
	outcome := string(in.Outcome)
	if outcome != string(AuditOutcomeAllowed) && outcome != string(AuditOutcomeDenied) && outcome != string(AuditOutcomeError) {
		outcome = string(AuditOutcomeError)
	}

	row := &model.ConnectorAuditLog{
		ID:            id,
		ConnectorID:   CleanOptionalStr(in.ConnectorID),
		ConnectorKind: kind,
		BotID:         strings.TrimSpace(in.BotID),
		BotName:       strings.TrimSpace(in.BotName),
		SessionID:     CleanOptionalStr(in.SessionID),
		RunID:         CleanOptionalStr(in.RunID),
		Operation:     strings.TrimSpace(in.Operation),
		TargetRef:     CleanOptionalStr(in.TargetRef),
		Outcome:       outcome,
		Detail:        detail,
		CreatedAt:     db.NowISO(),
	}
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.ConnectorAuditLog.WithContext(ctx).Create(row)
	}); err != nil {
		slog.Warn("record connector audit log failed", "kind", kind, "bot_id", row.BotID, "op", row.Operation, "err", err)
		return err
	}
	return nil
}

// ListAuditLogs returns keyset-paginated connector invocation audit entries
// ordered newest-first by (created_at DESC, id DESC).
func ListAuditLogs(ctx context.Context, db *dal.DBPair, filter AuditLogFilter) (*AuditLogPage, error) {
	if db == nil {
		return &AuditLogPage{Items: []AuditLogView{}}, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxListLimit))
	}
	cleanOutcome := strings.ToLower(strings.TrimSpace(filter.Outcome))
	if cleanOutcome != "" &&
		cleanOutcome != string(AuditOutcomeAllowed) &&
		cleanOutcome != string(AuditOutcomeDenied) &&
		cleanOutcome != string(AuditOutcomeError) {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid outcome %q; allowed: allowed, denied, error.", filter.Outcome))
	}

	var (
		cursorTS string
		cursorID string
		hasCur   bool
	)
	if rawCur := strings.TrimSpace(filter.Cursor); rawCur != "" {
		ts, id, err := decodeAuditCursor(rawCur)
		if err != nil {
			return nil, errno.ValidationError.WithMessage("Invalid audit log pagination cursor.")
		}
		cursorTS, cursorID, hasCur = ts, id, true
	}

	botIDFilter := strings.TrimSpace(filter.BotID)
	if botIDFilter != "" {
		if resolved, ok := tryResolveBotIDOrKeep(ctx, db, botIDFilter); ok {
			botIDFilter = resolved
		}
	}

	q := db.ReaderDB.WithContext(ctx).Model(&model.ConnectorAuditLog{})
	if kind := strings.ToLower(strings.TrimSpace(filter.Kind)); kind != "" {
		q = q.Where("connector_kind = ?", kind)
	}
	if cid := strings.TrimSpace(filter.ConnectorID); cid != "" {
		q = q.Where("connector_id = ?", cid)
	}
	if botIDFilter != "" {
		q = q.Where("bot_id = ?", botIDFilter)
	}
	if cleanOutcome != "" {
		q = q.Where("outcome = ?", cleanOutcome)
	}
	if hasCur {
		q = q.Where("(created_at < ?) OR (created_at = ? AND id < ?)", cursorTS, cursorTS, cursorID)
	}

	var rows []model.ConnectorAuditLog
	if err := q.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list connector audit logs: %w", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]AuditLogView, 0, len(rows))
	for _, r := range rows {
		items = append(items, AuditLogView{
			ID:            r.ID,
			ConnectorID:   r.ConnectorID,
			ConnectorKind: r.ConnectorKind,
			BotID:         r.BotID,
			BotName:       r.BotName,
			SessionID:     r.SessionID,
			RunID:         r.RunID,
			Operation:     r.Operation,
			TargetRef:     r.TargetRef,
			Outcome:       r.Outcome,
			Detail:        r.Detail,
			CreatedAt:     r.CreatedAt,
		})
	}

	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		enc := encodeAuditCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &AuditLogPage{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// CheckGitHubBotAccess validates per-Bot GitHub access via Manager's DB pair.
func (m *Manager) CheckGitHubBotAccess(ctx context.Context, botID string) (GitHubAccessCheckResult, error) {
	if m == nil {
		return GitHubAccessCheckResult{Allowed: true, Mode: GitHubPolicyModeAll}, nil
	}
	return CheckGitHubBotAccess(ctx, m.db, botID)
}

// RecordAuditLog records a connector audit log row via Manager's DB pair.
func (m *Manager) RecordAuditLog(ctx context.Context, redactor SecretRedactor, in AuditLogInput) error {
	if m == nil {
		return nil
	}
	return RecordAuditLog(ctx, m.db, redactor, in)
}

// ListAuditLogs queries paginated connector audit logs via Manager's DB pair.
func (m *Manager) ListAuditLogs(ctx context.Context, filter AuditLogFilter) (*AuditLogPage, error) {
	if m == nil || m.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Connector storage is not configured.")
	}
	return ListAuditLogs(ctx, m.db, filter)
}

func findPrimaryGitHubConnector(ctx context.Context, db *dal.DBPair) (*model.Connector, bool, error) {
	c := db.ReaderQuery.Connector
	row, err := c.WithContext(ctx).
		Where(c.Kind.Eq(githubBuiltinConnectorKey)).
		Order(c.CreatedAt.Asc(), c.ID.Asc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("query built-in github connector: %w", err)
	}
	return row, true, nil
}

func listConnectorAllowedBots(ctx context.Context, db *dal.DBPair, connectorID string) ([]string, error) {
	acl := db.ReaderQuery.ConnectorBotACL
	rows, err := acl.WithContext(ctx).Where(acl.ConnectorID.Eq(connectorID)).Find()
	if err != nil {
		return nil, fmt.Errorf("list connector bot acl for %q: %w", connectorID, err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.BotID)
	}
	slices.Sort(out)
	return out, nil
}

func parseGitHubPolicyMode(configJSON string) string {
	cfgMap, err := parseConfigMap(json.RawMessage(configJSON))
	if err != nil {
		return GitHubPolicyModeAll
	}
	raw, ok := cfgMap[githubPolicyConfigKey]
	if !ok {
		return GitHubPolicyModeAll
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil {
		return GitHubPolicyModeAll
	}
	if strings.EqualFold(strings.TrimSpace(mode), GitHubPolicyModeAllowlist) {
		return GitHubPolicyModeAllowlist
	}
	return GitHubPolicyModeAll
}

func withGitHubPolicyMode(configJSON, mode string) (string, error) {
	cfgMap, err := parseConfigMap(json.RawMessage(configJSON))
	if err != nil {
		cfgMap = make(map[string]json.RawMessage)
	}
	encoded, err := json.Marshal(mode)
	if err != nil {
		return "", err
	}
	cfgMap[githubPolicyConfigKey] = encoded
	return marshalConfigMap(cfgMap)
}

func resolveDistinctBotIDs(ctx context.Context, db *dal.DBPair, identifiers []string) ([]string, error) {
	seen := make(map[string]struct{}, len(identifiers))
	out := make([]string, 0, len(identifiers))
	b := db.ReaderQuery.Bot
	for _, raw := range identifiers {
		cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if cleaned == "" {
			continue
		}
		var row *model.Bot
		if found, err := b.WithContext(ctx).Select(b.ID).Where(b.ID.Eq(cleaned)).First(); err == nil && found != nil {
			row = found
		} else {
			foundByName, nameErr := b.WithContext(ctx).Select(b.ID).Where(b.NameKey.Eq(strings.ToLower(cleaned)), b.ArchivedAt.IsNull()).First()
			if nameErr != nil {
				if errors.Is(nameErr, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.
						WithMessage(fmt.Sprintf("Bot %q was not found.", raw)).
						WithDetails(map[string]string{"entity": "bot", "entity_id": raw})
				}
				return nil, nameErr
			}
			row = foundByName
		}
		if _, dup := seen[row.ID]; !dup {
			seen[row.ID] = struct{}{}
			out = append(out, row.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

func tryResolveBotIDOrKeep(ctx context.Context, db *dal.DBPair, raw string) (string, bool) {
	cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
	if cleaned == "" || db == nil {
		return "", false
	}
	b := db.ReaderQuery.Bot
	if row, err := b.WithContext(ctx).Select(b.ID).Where(b.ID.Eq(cleaned)).First(); err == nil && row != nil {
		return row.ID, true
	}
	if row, err := b.WithContext(ctx).Select(b.ID).Where(b.NameKey.Eq(strings.ToLower(cleaned)), b.ArchivedAt.IsNull()).First(); err == nil && row != nil {
		return row.ID, true
	}
	return cleaned, true
}

func encodeAuditCursor(createdAt, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt + "\x00" + id))
}

func decodeAuditCursor(raw string) (createdAt, id string, err error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return "", "", err
	}
	ts, rid, ok := strings.Cut(string(decoded), "\x00")
	if !ok || strings.TrimSpace(ts) == "" || strings.TrimSpace(rid) == "" {
		return "", "", errors.New("malformed audit cursor")
	}
	return ts, rid, nil
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
