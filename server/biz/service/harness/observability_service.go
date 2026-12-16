package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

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
	var auditPath string
	if dir := strings.TrimSpace(opts.DataDir); dir != "" {
		auditPath = filepath.Join(dir, "observability", "run_scores.jsonl")
	}
	return &ObservabilityService{
		db:              opts.DB,
		auditFilePath:   auditPath,
		health:          health,
		scoresClient:    opts.ScoresClient,
		redactor:        defaultRedactor(opts.Redactor),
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
		if st.Exporter == tracer.ExporterLangfuse || st.Exporter == tracer.ExporterNone {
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
			// Best-effort lookup; fall through to trace ID heuristics.
			_ = err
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
	return session.RedactEventPayload(s.redactor, encoded), nil
}

func (s *ObservabilityService) redactText(text string) string {
	return s.redactor.RedactText(text, s.extraSecrets...)
}
