package logger

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type sampleSecretStruct struct {
	User     string `json:"user"`
	Password string `json:"password"`
	APIKey   string `json:"apiKey"`
}

type sampleObjectMarshaler struct {
	Auth string
	Note string
}

func (s sampleObjectMarshaler) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("Authorization", s.Auth)
	enc.AddString("note", s.Note)
	return nil
}

func TestRedactionSensitiveKeysAndPatterns(t *testing.T) {
	t.Parallel()

	const (
		ertToken   = "ert_0123456789abcdef0123456789abcdef"
		devToken   = "ello_dev_abcdef1234567890"
		bearerTok  = "secret-bearer-token-987654321"
		skKey      = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz1234"
		ghToken    = "ghp_1234567890abcdefghij1234567890"
		jwtSample  = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signaturevalue123456"
		customSec  = "MY_DYNAMIC_SECRET_VALUE_999"
		cookieVal  = "sid=supersecretcookie; HttpOnly"
		rawPassVal = "hunter2-super-secret"
	)

	reg := eventbus.NewInMemorySecretRegistry(16, 4, customSec)
	var buf bytes.Buffer
	l, err := New(Config{
		Level:          "debug",
		Console:        true,
		ConsoleFormat:  ConsoleFormatJSON,
		ConsoleWriter:  &buf,
		SecretRegistry: reg,
		RedactFunc: func(s string) string {
			return strings.ReplaceAll(s, "CUSTOM_PATTERN_XYZ", "[CUSTOM_MASK]")
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	origMap := map[string]any{
		"Authorization": "Bearer " + bearerTok,
		"Cookie":        cookieVal,
		"nested": map[string]any{
			"password":    rawPassVal,
			"bearerToken": "tok-123",
			"safe":        "ok " + ertToken,
		},
	}
	origSlice := []string{"plain", ertToken, skKey}

	ctx := With(context.Background(),
		"Authorization", "Bearer "+bearerTok,
		"x-api-key", "api-key-short",
		"http.headers.cookie", cookieVal,
		"token", "short-tok",
		"password", rawPassVal,
		"bearer", "raw-bearer-val",
	)

	l.ErrorErr(
		ctx,
		"outbound call failed with Bearer "+bearerTok+" "+devToken+" "+ghToken+" "+jwtSample+" "+customSec+" CUSTOM_PATTERN_XYZ",
		errors.New("dial postgres://admin:dbsecret@db.internal:5432/app?token=querysecret "+ertToken),
		"payload", origMap,
		"items", origSlice,
		"struct_val", sampleSecretStruct{User: "alice", Password: "pw1", APIKey: "key1"},
		zap.Dict("headers",
			zap.String("Authorization", "Bearer "+bearerTok),
			zap.String("Set-Cookie", cookieVal),
			zap.String("safe", "ok"),
		),
		zap.Object("marshaled", sampleObjectMarshaler{Auth: "Bearer " + bearerTok, Note: "saw " + ertToken}),
		zap.Strings("zap_strings", origSlice),
		"input_tokens", 1500,
		"output_tokens", 420,
		"max_tokens", 4096,
		"token_count", 1920,
	)

	rawOutput := buf.String()
	forbiddenLeaks := []string{
		ertToken, devToken, bearerTok, skKey, ghToken, jwtSample,
		customSec, cookieVal, rawPassVal, "api-key-short", "short-tok",
		"raw-bearer-val", "dbsecret", "querysecret", "tok-123", "pw1", "key1",
		"CUSTOM_PATTERN_XYZ",
	}
	for _, secret := range forbiddenLeaks {
		if strings.Contains(rawOutput, secret) {
			t.Fatalf("secret %q leaked into log output: %s", secret, rawOutput)
		}
	}
	if !strings.Contains(rawOutput, "[CUSTOM_MASK]") {
		t.Fatalf("custom RedactFunc was not applied: %s", rawOutput)
	}

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	rec := recs[0]

	// Sensitive field keys must become [REDACTED].
	for _, key := range []string{"Authorization", "x-api-key", "http.headers.cookie", "token", "password", "bearer"} {
		if rec[key] != RedactedPlaceholder {
			t.Fatalf("field %q = %v, want %q", key, rec[key], RedactedPlaceholder)
		}
	}

	// Non-secret LLM token usage counters must remain intact.
	if rec["input_tokens"] != float64(1500) || rec["output_tokens"] != float64(420) ||
		rec["max_tokens"] != float64(4096) || rec["token_count"] != float64(1920) {
		t.Fatalf("LLM token count metrics were unexpectedly altered: %v", rec)
	}

	// Verify caller-owned map and slice were NOT mutated.
	if origMap["Authorization"] != "Bearer "+bearerTok {
		t.Fatalf("caller map Authorization was mutated: %v", origMap["Authorization"])
	}
	if origMap["Cookie"] != cookieVal {
		t.Fatalf("caller map Cookie was mutated: %v", origMap["Cookie"])
	}
	nested := origMap["nested"].(map[string]any)
	if nested["password"] != rawPassVal || nested["safe"] != "ok "+ertToken {
		t.Fatalf("caller nested map was mutated: %v", nested)
	}
	if origSlice[1] != ertToken || origSlice[2] != skKey {
		t.Fatalf("caller slice was mutated: %v", origSlice)
	}
}

func TestRedactionPreservesEmptySensitiveField(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l, err := New(Config{
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	l.Info(context.Background(), "empty secret", "password", "", "token", "")
	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	if recs[0]["password"] != "" || recs[0]["token"] != "" {
		t.Fatalf("empty sensitive values should stay empty: %v", recs[0])
	}
}
