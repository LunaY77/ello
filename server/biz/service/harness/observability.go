package harness

// Run observability status reporting and local + optional Langfuse run score
// auditing for GET /v1/observability/status and POST /v1/runs/{run_id}/score.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

const (
	defaultScoreAuditCapacity = 1000
	defaultScoreName          = "user_feedback"
	defaultScoreSource        = "user"
	maxRunIDRunes             = 128
	maxScoreNameRunes         = 128
	maxCommentRunes           = 4096
)

var validScoreSources = map[string]struct{}{
	"user":     {},
	"verifier": {},
	"eval":     {},
	"system":   {},
}

// ExportHealthView is the JSON payload for process-level trace export health.
type ExportHealthView struct {
	ExportedSpans int64   `json:"exported_spans"`
	FailedExports int64   `json:"failed_exports"`
	DroppedSpans  int64   `json:"dropped_spans"`
	LastError     *string `json:"last_error"`
	LastExportAt  *string `json:"last_export_at"`
	LastErrorAt   *string `json:"last_error_at"`
}

// ObservabilityStatusResponse is the response payload for GET /v1/observability/status.
type ObservabilityStatusResponse struct {
	Exporter           tracer.ExporterKind  `json:"exporter"`
	ContentPolicy      tracer.ContentPolicy `json:"content_policy"`
	LangfuseConfigured bool                 `json:"langfuse_configured"`
	LangfuseBaseURL    *string              `json:"langfuse_base_url"`
	TraceURLTemplate   *string              `json:"trace_url_template"`
	ExportHealth       ExportHealthView     `json:"export_health"`
}

// ScoreValueKind discriminates the strongly typed scalar score value.
type ScoreValueKind string

// Supported scalar score value kinds.
const (
	ScoreValueNumber ScoreValueKind = "number"
	ScoreValueBool   ScoreValueKind = "bool"
	ScoreValueString ScoreValueKind = "string"
)

// ScoreValue carries a validated numeric, boolean, or string score value.
type ScoreValue struct {
	Kind   ScoreValueKind
	Number float64
	Bool   bool
	String string
}

// InferDataType maps a ScoreValue into its default Langfuse ScoreDataType.
func (v ScoreValue) InferDataType() tracer.ScoreDataType {
	switch v.Kind {
	case ScoreValueBool:
		return tracer.ScoreDataTypeBoolean
	case ScoreValueNumber:
		return tracer.ScoreDataTypeNumeric
	default:
		return tracer.ScoreDataTypeCategorical
	}
}

// Raw returns the underlying Go scalar value for JSON encoding and forwarding.
func (v ScoreValue) Raw() any {
	switch v.Kind {
	case ScoreValueBool:
		return v.Bool
	case ScoreValueNumber:
		return v.Number
	default:
		return v.String
	}
}

// RunScoreInput carries validated fields for POST /v1/runs/{run_id}/score.
type RunScoreInput struct {
	RunID          string
	Name           string
	NameProvided   bool
	Value          ScoreValue
	DataType       *tracer.ScoreDataType
	Source         string
	SourceProvided bool
	TraceID        *string
	ObservationID  *string
	Comment        *string
	MetadataJSON   json.RawMessage
}

// RunScoreAuditRecord is persisted locally (in-memory ring buffer + JSONL file).
type RunScoreAuditRecord struct {
	ScoreID       string               `json:"score_id"`
	RunID         string               `json:"run_id"`
	TraceID       string               `json:"trace_id"`
	ObservationID *string              `json:"observation_id,omitempty"`
	Name          string               `json:"name"`
	Value         any                  `json:"value"`
	DataType      tracer.ScoreDataType `json:"data_type"`
	Source        string               `json:"source"`
	Comment       *string              `json:"comment,omitempty"`
	Metadata      json.RawMessage      `json:"metadata"`
	RecordedAt    string               `json:"recorded_at"`
}

// RunScoreResponse is the response payload for POST /v1/runs/{run_id}/score.
type RunScoreResponse struct {
	ScoreID           string               `json:"score_id"`
	RunID             string               `json:"run_id"`
	TraceID           string               `json:"trace_id"`
	Name              string               `json:"name"`
	DataType          tracer.ScoreDataType `json:"data_type"`
	RecordedLocally   bool                 `json:"recorded_locally"`
	LangfuseForwarded bool                 `json:"langfuse_forwarded"`
	LangfuseError     *string              `json:"langfuse_error"`
}

// ObservabilityOptions configures ObservabilityService dependencies.
type ObservabilityOptions struct {
	DB               *dal.DBPair
	DataDir          string
	Health           *tracer.ExportHealth
	ScoresClient     *tracer.LangfuseScoresClient
	Redactor         *eventbus.SecretRedactor
	Exporter         tracer.ExporterKind
	ContentPolicy    tracer.ContentPolicy
	LangfuseBaseURL  string
	AuditCapacity    int
	Clock            func() time.Time
	StateProvider    func() tracer.StateSnapshot
	ExtraSecretTerms []string
}

// ObservabilityService serves GET /v1/observability/status and
// POST /v1/runs/{run_id}/score with redacted local persistence and optional
// Langfuse forwarding.
type ObservabilityService struct {
	db              *dal.DBPair
	dataDir         string
	auditFilePath   string
	health          *tracer.ExportHealth
	scoresClient    *tracer.LangfuseScoresClient
	redactor        *eventbus.SecretRedactor
	exporter        tracer.ExporterKind
	contentPolicy   tracer.ContentPolicy
	langfuseBaseURL string
	stateProvider   func() tracer.StateSnapshot
	clock           func() time.Time
	extraSecrets    []string

	mu       sync.Mutex
	capacity int
	records  []RunScoreAuditRecord
}

// NewObservabilityService constructs an ObservabilityService.
func NewObservabilityService(opts ObservabilityOptions) *ObservabilityService {
	capLimit := opts.AuditCapacity
	if capLimit <= 0 {
		capLimit = defaultScoreAuditCapacity
	}
	health := opts.Health
	if health == nil {
		health = tracer.ProcessExportHealth()
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	var auditPath string
	if dataDir != "" {
		auditPath = filepath.Join(dataDir, "observability", "run_scores.jsonl")
	}
	return &ObservabilityService{
		db:              opts.DB,
		dataDir:         dataDir,
		auditFilePath:   auditPath,
		health:          health,
		scoresClient:    opts.ScoresClient,
		redactor:        core.DefaultRedactor(opts.Redactor),
		exporter:        opts.Exporter,
		contentPolicy:   opts.ContentPolicy,
		langfuseBaseURL: opts.LangfuseBaseURL,
		stateProvider:   opts.StateProvider,
		clock:           clock,
		extraSecrets:    opts.ExtraSecretTerms,
		capacity:        capLimit,
		records:         make([]RunScoreAuditRecord, 0, 32),
	}
}

// ResolveSkillScopeRoots translates optional `bot_id` and `project_id` query
// identifiers on GET /v1/skills into validated absolute `bot_root` and
// `project_root` directories using SQLite metadata and the configured ELLO_HOME.
func (s *ObservabilityService) ResolveSkillScopeRoots(
	ctx context.Context,
	botID, projectID string,
) (botRoot, projectRoot string, err error) {
	if s == nil {
		return "", "", nil
	}
	if trimmedBot := strings.TrimSpace(botID); trimmedBot != "" {
		if err := validateSafeScopeID("bot_id", trimmedBot); err != nil {
			return "", "", err
		}
		if s.db != nil {
			bTbl := s.db.ReaderQuery.Bot
			if _, qErr := bTbl.WithContext(ctx).Where(bTbl.ID.Eq(trimmedBot)).First(); qErr != nil {
				if errors.Is(qErr, gorm.ErrRecordNotFound) {
					return "", "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q not found.", trimmedBot))
				}
				return "", "", qErr
			}
		}
		if s.dataDir != "" {
			if absData, absErr := filepath.Abs(s.dataDir); absErr == nil {
				botRoot = filepath.Join(absData, "bots", trimmedBot)
			}
		}
	}
	if trimmedProj := strings.TrimSpace(projectID); trimmedProj != "" {
		if err := validateSafeScopeID("project_id", trimmedProj); err != nil {
			return "", "", err
		}
		if s.db != nil {
			pTbl := s.db.ReaderQuery.Project
			proj, qErr := pTbl.WithContext(ctx).Where(pTbl.ID.Eq(trimmedProj)).First()
			if qErr != nil {
				if errors.Is(qErr, gorm.ErrRecordNotFound) {
					return "", "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q not found.", trimmedProj))
				}
				return "", "", qErr
			}
			projectRoot = strings.TrimSpace(proj.RootPath)
		}
	}
	return botRoot, projectRoot, nil
}

func validateSafeScopeID(label, raw string) error {
	if raw == "." || raw == ".." || strings.ContainsAny(raw, `/\:`) || utf8.RuneCountInString(raw) > maxRunIDRunes {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid %s.", label))
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid %s.", label))
		}
	}
	return nil
}

// GetStatus returns sanitized tracing configuration, deep-link template, and
// process-level span export health counters.
func (s *ObservabilityService) GetStatus(_ context.Context) ObservabilityStatusResponse {
	st := s.resolveState()
	var sanitizedBase *string
	if st.LangfuseBaseURL != nil {
		cleaned := s.redactText(*st.LangfuseBaseURL)
		sanitizedBase = tracer.SanitizeLangfuseBaseURL(cleaned)
	}
	snap := s.health.Snapshot()
	var safeErr *string
	if snap.LastError != nil {
		cleaned := s.redactText(*snap.LastError)
		safeErr = &cleaned
	}
	return ObservabilityStatusResponse{
		Exporter:           st.Exporter,
		ContentPolicy:      st.ContentPolicy,
		LangfuseConfigured: st.LangfuseConfigured,
		LangfuseBaseURL:    sanitizedBase,
		TraceURLTemplate:   tracer.LangfuseTraceURLTemplate(sanitizedBase),
		ExportHealth: ExportHealthView{
			ExportedSpans: snap.ExportedSpans,
			FailedExports: snap.FailedExports,
			DroppedSpans:  snap.DroppedSpans,
			LastError:     safeErr,
			LastExportAt:  snap.LastExportAt,
			LastErrorAt:   snap.LastErrorAt,
		},
	}
}

// CreateRunScore validates and persists a redacted run score locally and
// optionally forwards it to Langfuse without failing the local record on network errors.
func (s *ObservabilityService) CreateRunScore(ctx context.Context, in RunScoreInput) (RunScoreResponse, error) {
	if err := validateRunScoreInput(&in); err != nil {
		return RunScoreResponse{}, err
	}
	traceID := s.resolveTraceID(ctx, in.RunID, in.TraceID)
	dataType := in.Value.InferDataType()
	if in.DataType != nil {
		dataType = *in.DataType
	}
	scoreID := "score_" + strings.ReplaceAll(uuid.NewString(), "-", "")

	safeName := s.redactText(in.Name)
	var safeComment *string
	if in.Comment != nil {
		cleaned := s.redactText(*in.Comment)
		safeComment = &cleaned
	}
	safeValue := in.Value.Raw()
	if in.Value.Kind == ScoreValueString {
		safeValue = s.redactText(in.Value.String)
	}
	safeMeta, err := s.mergeAndRedactMetadata(in.MetadataJSON, in.RunID, in.Source)
	if err != nil {
		return RunScoreResponse{}, err
	}

	record := RunScoreAuditRecord{
		ScoreID:       scoreID,
		RunID:         in.RunID,
		TraceID:       traceID,
		ObservationID: in.ObservationID,
		Name:          safeName,
		Value:         safeValue,
		DataType:      dataType,
		Source:        in.Source,
		Comment:       safeComment,
		Metadata:      safeMeta,
		RecordedAt:    s.clock().UTC().Format("2006-01-02T15:04:05.000000Z"),
	}
	if err := s.persistAuditRecord(record); err != nil {
		return RunScoreResponse{}, fmt.Errorf("persist run score audit record: %w", err)
	}

	resp := RunScoreResponse{
		ScoreID:         scoreID,
		RunID:           in.RunID,
		TraceID:         traceID,
		Name:            safeName,
		DataType:        dataType,
		RecordedLocally: true,
	}
	if s.scoresClient != nil {
		fwd := s.scoresClient.SubmitScore(ctx, tracer.ScoreSubmission{
			TraceID:       traceID,
			Name:          safeName,
			Value:         safeValue,
			DataType:      dataType,
			ObservationID: in.ObservationID,
			Comment:       safeComment,
			MetadataJSON:  safeMeta,
			ScoreID:       scoreID,
		})
		if fwd.ScoreID != "" {
			resp.ScoreID = fwd.ScoreID
		}
		resp.LangfuseForwarded = fwd.Delivered
		if fwd.Error != nil {
			cleaned := s.redactText(*fwd.Error)
			resp.LangfuseError = &cleaned
		}
	}
	return resp, nil
}

// RecentScores returns a snapshot of recently recorded local score audit entries.
func (s *ObservabilityService) RecentScores(runID string) []RunScoreAuditRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RunScoreAuditRecord, 0, len(s.records))
	for _, rec := range s.records {
		if runID == "" || rec.RunID == runID {
			out = append(out, rec)
		}
	}
	return out
}

func (s *ObservabilityService) resolveState() tracer.StateSnapshot {
	var st tracer.StateSnapshot
	if s.stateProvider != nil {
		st = s.stateProvider()
	} else {
		st = tracer.ActiveState()
	}
	if s.exporter != "" {
		st.Exporter = s.exporter
	}
	if s.contentPolicy != "" {
		st.ContentPolicy = s.contentPolicy
	}
	if s.langfuseBaseURL != "" {
		st.LangfuseBaseURL = tracer.SanitizeLangfuseBaseURL(s.langfuseBaseURL)
	}
	if s.scoresClient != nil {
		base := s.scoresClient.BaseURL()
		if base != "" {
			st.LangfuseBaseURL = &base
		}
		if st.Exporter == tracer.ExporterLangfuse || st.Exporter == tracer.ExporterBoth || st.Exporter == tracer.ExporterNone {
			st.LangfuseConfigured = true
		}
	}
	if st.Exporter == "" {
		st.Exporter = tracer.ExporterNone
	}
	if st.ContentPolicy == "" {
		st.ContentPolicy = tracer.ContentPolicyMetadata
	}
	return st
}

func (s *ObservabilityService) resolveTraceID(ctx context.Context, runID string, explicit *string) string {
	if explicit != nil && strings.TrimSpace(*explicit) != "" {
		return strings.TrimSpace(*explicit)
	}
	if s.db != nil {
		r := s.db.ReaderQuery.Run
		row, err := r.WithContext(ctx).Where(r.ID.Eq(runID)).First()
		if err == nil && row != nil && row.TraceID != nil && strings.TrimSpace(*row.TraceID) != "" {
			return strings.TrimSpace(*row.TraceID)
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			slog.WarnContext(ctx, "failed to look up run trace_id; falling back to heuristics", "run_id", runID, "error", err)
		}
	}
	if tracer.IsValidTraceID(runID) {
		return runID
	}
	if active := tracer.ActiveTraceID(ctx); active != "" {
		return active
	}
	return runID
}

func (s *ObservabilityService) persistAuditRecord(rec RunScoreAuditRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.records) >= s.capacity {
		copy(s.records, s.records[1:])
		s.records[len(s.records)-1] = rec
	} else {
		s.records = append(s.records, rec)
	}
	if s.auditFilePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.auditFilePath), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rec); err != nil {
		return err
	}
	f, err := os.OpenFile(s.auditFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Write(buf.Bytes())
	return err
}

func (s *ObservabilityService) mergeAndRedactMetadata(raw json.RawMessage, runID, source string) (json.RawMessage, error) {
	fields := make(map[string]json.RawMessage, 4)
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
			return nil, errno.ValidationError.WithMessage("metadata must be a JSON object.")
		}
	}
	runIDRaw, _ := json.Marshal(runID)
	srcRaw, _ := json.Marshal(source)
	fields["run_id"] = runIDRaw
	fields["source"] = srcRaw
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, errno.ValidationError.WithMessage("failed to encode score metadata.")
	}
	return sse.RedactEventPayload(s.redactor, encoded), nil
}

func (s *ObservabilityService) redactText(text string) string {
	return s.redactor.RedactText(text, s.extraSecrets...)
}

func validateRunScoreInput(in *RunScoreInput) error {
	in.RunID = strings.TrimSpace(in.RunID)
	if in.RunID == "" || utf8.RuneCountInString(in.RunID) > maxRunIDRunes {
		return errno.ValidationError.WithMessage("run_id length must be between 1 and 128 characters.")
	}
	if err := validateScoreNameAndSource(in); err != nil {
		return err
	}
	if in.DataType != nil {
		switch *in.DataType {
		case tracer.ScoreDataTypeNumeric, tracer.ScoreDataTypeBoolean, tracer.ScoreDataTypeCategorical:
		default:
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid data_type %q.", *in.DataType))
		}
	}
	if err := validateOptionalScoreRef("trace_id", in.TraceID); err != nil {
		return err
	}
	if err := validateOptionalScoreRef("observation_id", in.ObservationID); err != nil {
		return err
	}
	if in.Comment != nil && utf8.RuneCountInString(*in.Comment) > maxCommentRunes {
		return errno.ValidationError.WithMessage("comment length must be at most 4096 characters.")
	}
	if in.Value.Kind == "" {
		return errno.ValidationError.WithMessage("value is required.")
	}
	return nil
}

func validateScoreNameAndSource(in *RunScoreInput) error {
	if strings.TrimSpace(in.Name) == "" {
		if in.NameProvided {
			return errno.ValidationError.WithMessage("name must be a non-empty string.")
		}
		in.Name = defaultScoreName
	} else if utf8.RuneCountInString(in.Name) > maxScoreNameRunes {
		return errno.ValidationError.WithMessage("name length must be between 1 and 128 characters.")
	}
	if strings.TrimSpace(in.Source) == "" {
		if in.SourceProvided {
			return errno.ValidationError.WithMessage("source must be a valid non-empty score source.")
		}
		in.Source = defaultScoreSource
	} else if _, ok := validScoreSources[in.Source]; !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid score source %q.", in.Source))
	}
	return nil
}

func validateOptionalScoreRef(field string, val *string) error {
	if val == nil {
		return nil
	}
	if l := utf8.RuneCountInString(strings.TrimSpace(*val)); l < 1 || l > maxRunIDRunes {
		return errno.ValidationError.WithMessage(field + " length must be between 1 and 128 characters.")
	}
	return nil
}
