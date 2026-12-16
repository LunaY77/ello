package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/errno"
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
