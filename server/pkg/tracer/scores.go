package tracer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	// LangfuseScoresAPIPath is the Langfuse public score ingestion endpoint.
	LangfuseScoresAPIPath = "/api/public/scores"
	// DefaultScoresTimeout caps outbound Langfuse score submission requests.
	DefaultScoresTimeout = 5 * time.Second
)

// ScoreDataType enumerates valid Langfuse score data types.
type ScoreDataType string

// Supported Langfuse score data types.
const (
	ScoreDataTypeNumeric     ScoreDataType = "NUMERIC"
	ScoreDataTypeBoolean     ScoreDataType = "BOOLEAN"
	ScoreDataTypeCategorical ScoreDataType = "CATEGORICAL"
)

// SanitizeLangfuseBaseURL strips userinfo, query parameters, fragments, and
// trailing slashes from rawURL so credentials are never exposed in responses.
func SanitizeLangfuseBaseURL(rawURL string) *string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return nil
	}
	host := parsed.Hostname()
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if port := parsed.Port(); port != "" {
		host += ":" + port
	}
	cleanPath := strings.TrimRight(parsed.Path, "/")
	sanitized := fmt.Sprintf("%s://%s%s", strings.ToLower(parsed.Scheme), host, cleanPath)
	return &sanitized
}

// LangfuseTraceURLTemplate builds `<base_url>/trace/{trace_id}` from a sanitized base URL.
func LangfuseTraceURLTemplate(baseURL *string) *string {
	if baseURL == nil {
		return nil
	}
	clean := SanitizeLangfuseBaseURL(*baseURL)
	if clean == nil {
		return nil
	}
	tmpl := *clean + "/trace/{trace_id}"
	return &tmpl
}

// ScoreSubmission carries a strongly typed Langfuse score payload.
type ScoreSubmission struct {
	TraceID       string
	Name          string
	Value         any
	DataType      ScoreDataType
	ObservationID *string
	Comment       *string
	MetadataJSON  json.RawMessage
	ScoreID       string
}

// ScoreResult reports the outcome of forwarding a score to Langfuse.
type ScoreResult struct {
	Delivered  bool
	StatusCode int
	ScoreID    string
	Error      *string
}

// LangfuseScoresClient submits scores to Langfuse `POST /api/public/scores`
// with Basic authentication and fault-safe degraded error reporting.
type LangfuseScoresClient struct {
	baseURL    string
	authHeader string
	client     *http.Client
	redactor   SecretRedactor
	secrets    []string
}

// LangfuseScoresConfig configures LangfuseScoresClient.
type LangfuseScoresConfig struct {
	BaseURL    string
	PublicKey  string
	SecretKey  string
	Timeout    time.Duration
	HTTPClient *http.Client
	Redactor   SecretRedactor
	Policy     *netguard.OutboundPolicy
}

// NewLangfuseScoresClient validates configuration and returns a scores client.
func NewLangfuseScoresClient(cfg LangfuseScoresConfig) (*LangfuseScoresClient, error) {
	clean := SanitizeLangfuseBaseURL(cfg.BaseURL)
	if clean == nil {
		return nil, fmt.Errorf("langfuse base_url must be a valid HTTP/HTTPS URL")
	}
	pk := strings.TrimSpace(cfg.PublicKey)
	sk := strings.TrimSpace(cfg.SecretKey)
	if pk == "" || sk == "" {
		return nil, fmt.Errorf("langfuse public_key and secret_key must not be empty")
	}
	policy := netguard.OutboundPolicy{
		HasCredentials:     true,
		AllowCleartextMode: netguard.BindModeLoopback,
	}
	if cfg.Policy != nil {
		policy = *cfg.Policy
	}
	parsedURL, err := netguard.ValidateOutboundURL(*clean, policy)
	if err != nil {
		return nil, fmt.Errorf("invalid langfuse base_url: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultScoresTimeout
	}
	client := newHardenedNoRedirectHTTPClient(cfg.HTTPClient, parsedURL, timeout)
	token := base64.StdEncoding.EncodeToString([]byte(pk + ":" + sk))
	return &LangfuseScoresClient{
		baseURL:    *clean,
		authHeader: "Basic " + token,
		client:     client,
		redactor:   cfg.Redactor,
		secrets:    []string{sk, pk},
	}, nil
}

// BaseURL returns the sanitized Langfuse base URL.
func (c *LangfuseScoresClient) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.baseURL
}

type langfuseScoreWirePayload struct {
	ID            string          `json:"id,omitempty"`
	TraceID       string          `json:"traceId"`
	Name          string          `json:"name"`
	Value         any             `json:"value"`
	DataType      ScoreDataType   `json:"dataType"`
	ObservationID *string         `json:"observationId,omitempty"`
	Comment       *string         `json:"comment,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
}

// SubmitScore forwards a score to Langfuse; network or HTTP failures degrade
// cleanly into ScoreResult{Delivered: false, Error: sanitized} without panics.
func (c *LangfuseScoresClient) SubmitScore(ctx context.Context, sub ScoreSubmission) ScoreResult {
	if c == nil {
		msg := "Langfuse scores client is not configured"
		return ScoreResult{Delivered: false, Error: &msg}
	}
	wireValue, err := normalizeScoreWireValue(sub.Value, sub.DataType)
	if err != nil {
		msg := c.redact(err.Error())
		return ScoreResult{Delivered: false, Error: &msg}
	}
	wire := langfuseScoreWirePayload{
		ID:            sub.ScoreID,
		TraceID:       sub.TraceID,
		Name:          c.redact(sub.Name),
		Value:         wireValue,
		DataType:      sub.DataType,
		ObservationID: sub.ObservationID,
	}
	if sub.Comment != nil {
		cleaned := c.redact(*sub.Comment)
		wire.Comment = &cleaned
	}
	if len(bytes.TrimSpace(sub.MetadataJSON)) > 0 {
		wire.Metadata = sub.MetadataJSON
	}

	var bodyBuf bytes.Buffer
	enc := json.NewEncoder(&bodyBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(wire); err != nil {
		msg := c.redact(err.Error())
		return ScoreResult{Delivered: false, Error: &msg}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+LangfuseScoresAPIPath, bytes.NewReader(bodyBuf.Bytes()))
	if err != nil {
		msg := c.redact(err.Error())
		return ScoreResult{Delivered: false, Error: &msg}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.authHeader)

	resp, err := c.client.Do(req)
	if err != nil {
		msg := truncateRunes(c.redact(err.Error()), maxSanitizedErrorRunes)
		return ScoreResult{Delivered: false, Error: &msg}
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		returnedID := extractReturnedScoreID(respBody)
		if returnedID == "" {
			returnedID = sub.ScoreID
		}
		return ScoreResult{
			Delivered:  true,
			StatusCode: resp.StatusCode,
			ScoreID:    returnedID,
		}
	}
	preview := truncateRunes(c.redact(strings.TrimSpace(string(respBody))), maxSanitizedErrorRunes)
	errText := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if preview != "" {
		errText += ": " + preview
	}
	return ScoreResult{
		Delivered:  false,
		StatusCode: resp.StatusCode,
		Error:      &errText,
	}
}

func (c *LangfuseScoresClient) redact(text string) string {
	cleaned := text
	if c.redactor != nil {
		cleaned = c.redactor.RedactText(cleaned, c.secrets...)
	}
	for _, secret := range c.secrets {
		if secret != "" {
			cleaned = strings.ReplaceAll(cleaned, secret, "[REDACTED]")
		}
	}
	return cleaned
}

func extractReturnedScoreID(body []byte) string {
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.ID)
}

func normalizeScoreWireValue(val any, dataType ScoreDataType) (any, error) {
	switch dataType {
	case ScoreDataTypeBoolean:
		return normalizeBoolScoreValue(val)
	case ScoreDataTypeNumeric:
		return normalizeNumericScoreValue(val)
	case ScoreDataTypeCategorical:
		if val == nil {
			return nil, fmt.Errorf("categorical score value must not be nil")
		}
		s := strings.TrimSpace(fmt.Sprint(val))
		if s == "" {
			return nil, fmt.Errorf("categorical score value must not be empty")
		}
		return s, nil
	default:
		return nil, fmt.Errorf("unsupported score data_type %q", dataType)
	}
}

func normalizeBoolScoreValue(val any) (int, error) {
	switch v := val.(type) {
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("invalid non-finite boolean score value")
		}
		if v == 1 {
			return 1, nil
		}
		if v == 0 {
			return 0, nil
		}
		return 0, fmt.Errorf("boolean score numeric value must be 0 or 1, got %v", v)
	case int64:
		if v == 1 {
			return 1, nil
		}
		if v == 0 {
			return 0, nil
		}
		return 0, fmt.Errorf("boolean score integer value must be 0 or 1, got %d", v)
	case int:
		if v == 1 {
			return 1, nil
		}
		if v == 0 {
			return 0, nil
		}
		return 0, fmt.Errorf("boolean score integer value must be 0 or 1, got %d", v)
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "up", "pass", "passed":
			return 1, nil
		case "0", "false", "no", "down", "fail", "failed":
			return 0, nil
		default:
			return 0, fmt.Errorf("invalid boolean score value %q", v)
		}
	default:
		return 0, fmt.Errorf("invalid boolean score value of type %T", val)
	}
}

func normalizeNumericScoreValue(val any) (float64, error) {
	switch v := val.(type) {
	case bool:
		if v {
			return 1.0, nil
		}
		return 0.0, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("invalid non-finite numeric score value")
		}
		return v, nil
	case int64:
		return float64(v), nil
	case int:
		return float64(v), nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, fmt.Errorf("invalid numeric score value %q", v)
		}
		return f, nil
	default:
		return 0, fmt.Errorf("invalid numeric score value of type %T", val)
	}
}
