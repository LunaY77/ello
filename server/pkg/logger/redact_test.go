package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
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

type panickingError struct{}

func (panickingError) Error() string {
	panic("boom in Error()")
}

func TestRedactionTypedNilErrorNoPanic(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l, err := New(Config{
		Level:         "debug",
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	var pathErr *os.PathError
	type errHolder struct {
		LastErr *os.PathError `json:"last_err"`
		Name    string        `json:"name"`
	}

	ctx := context.Background()
	l.ErrorErr(ctx, "typed nil via ErrorErr", pathErr)
	l.Info(ctx, "typed nil via zap.Error", zap.Error(pathErr))
	l.Info(ctx, "typed nil via kv", "err", pathErr, "token", pathErr)
	l.Info(ctx, "typed nil in struct", "payload", errHolder{LastErr: pathErr, Name: "ok"})
	l.ErrorErr(ctx, "panicking error safely recovered", panickingError{})

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 5 {
		t.Fatalf("got %d records, want 5", len(recs))
	}
	if _, hasErr := recs[0]["error"]; hasErr {
		t.Fatalf("typed-nil ErrorErr should omit error field, got %v", recs[0])
	}
	if _, hasErr := recs[1]["error"]; hasErr {
		t.Fatalf("typed-nil zap.Error should omit error field, got %v", recs[1])
	}
	if _, hasErr := recs[2]["err"]; hasErr {
		t.Fatalf("typed-nil kv error should omit err field, got %v", recs[2])
	}
	payload, ok := recs[3]["payload"].(map[string]any)
	if !ok || payload["last_err"] != nil || payload["name"] != "ok" {
		t.Fatalf("unexpected struct payload for typed-nil error: %v", recs[3]["payload"])
	}
	if recs[4]["error"] != "<nil>" {
		t.Fatalf("panicking error should recover cleanly, got %v", recs[4]["error"])
	}
}

type richFormatterError struct {
	basic   string
	verbose string
}

func (e richFormatterError) Error() string {
	return e.basic
}

func (e richFormatterError) Format(s fmt.State, verb rune) {
	if verb == 'v' && s.Flag('+') {
		_, _ = io.WriteString(s, e.verbose)
		return
	}
	_, _ = io.WriteString(s, e.basic)
}

type richMultiError struct {
	summary string
	causes  []error
}

func (e richMultiError) Error() string {
	return e.summary
}

func (e richMultiError) Errors() []error {
	return e.causes
}

func TestRedactionRichFormatterAndErrorGroup(t *testing.T) {
	t.Parallel()

	const (
		verboseSecret = "formatter-secret-token-99999"
		causeSecret   = "group-cause-secret-88888"
		nestedSecret  = "nested-verbose-secret-77777"
	)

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

	// Error() itself has zero secrets, while %+v embeds an Authorization header.
	fmtErr := richFormatterError{
		basic:   "upstream call failed",
		verbose: "upstream call failed\nAuthorization: Bearer " + verboseSecret + "\nstack frame",
	}

	// Outer Error() has zero secrets, while Errors() holds secret causes and a typed-nil.
	var typedNil *os.PathError
	groupErr := richMultiError{
		summary: "batch execution failed",
		causes: []error{
			typedNil,
			errors.New("child failure Bearer " + causeSecret),
			richFormatterError{
				basic:   "child verbose failure",
				verbose: "child verbose failure\nAuthorization: Bearer " + nestedSecret,
			},
		},
	}

	ctx := context.Background()
	l.ErrorErr(ctx, "formatter error", fmtErr)
	l.ErrorErr(ctx, "group error", groupErr)

	raw := buf.String()
	for _, secret := range []string{verboseSecret, causeSecret, nestedSecret} {
		if strings.Contains(raw, secret) {
			t.Fatalf("rich error secret %q leaked into output: %s", secret, raw)
		}
	}

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2", len(recs))
	}
	verboseStr, _ := recs[0]["errorVerbose"].(string)
	if !strings.Contains(verboseStr, RedactedPlaceholder) {
		t.Fatalf("expected redacted errorVerbose, got %v", recs[0])
	}
	causes, ok := recs[1]["errorCauses"].([]any)
	if !ok || len(causes) != 2 {
		t.Fatalf("expected 2 non-nil errorCauses, got %v", recs[1]["errorCauses"])
	}
}

type rawPayloadBytes []byte

type customJSONStruct struct {
	Token string
	Safe  string
}

func (c customJSONStruct) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{
		"token": c.Token,
		"safe":  c.Safe,
	})
}

func TestRedactionRawJSONNamedBytesURLAndTextMarshaler(t *testing.T) {
	t.Parallel()

	const (
		rawSecret     = "raw-json-secret-123456"
		invalidSecret = "broken-raw-secret-654321"
		namedSecret   = "named-bytes-secret-999999"
		fixedSecret   = "fixed-arr-secret-111111"
		urlPass       = "url-pass-secret"
		firstQuery    = "short_oauth_secret"
		secondQuery   = "second_secret"
		valQuery      = "val_oauth_secret"
		jmSecret      = "json-marshaler-secret"
	)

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

	rawMsg := json.RawMessage(`{"Authorization":"Bearer ` + rawSecret + `","nested":{"password":"pw","safe":"ok"}}`)
	origRawCopy := append([]byte(nil), rawMsg...)
	invalidRaw := json.RawMessage("not-json Bearer " + invalidSecret)
	namedBytes := rawPayloadBytes("Authorization: Bearer " + namedSecret)
	origNamedCopy := append([]byte(nil), namedBytes...)

	var fixedArr [32]byte
	copy(fixedArr[:], "Bearer "+fixedSecret)

	parsedPtr, err := url.Parse("https://alice:" + urlPass + "@example.com/cb?token=" + firstQuery + "&code=" + secondQuery + "&state=ok")
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	parsedVal := *parsedPtr
	parsedVal.RawQuery = "token=" + valQuery + "&state=keep"

	type container struct {
		Endpoint    *url.URL         `json:"endpoint"`
		EndpointVal url.URL          `json:"endpoint_val"`
		NilURL      *url.URL         `json:"nil_url"`
		IP          netip.Addr       `json:"ip"`
		AddrPort    netip.AddrPort   `json:"addr_port"`
		Raw         json.RawMessage  `json:"raw"`
		InvalidRaw  json.RawMessage  `json:"invalid_raw"`
		Named       rawPayloadBytes  `json:"named"`
		Fixed       [32]byte         `json:"fixed"`
		CustomJSON  customJSONStruct `json:"custom_json"`
	}

	l.Info(context.Background(), "structured container",
		"data", container{
			Endpoint:    parsedPtr,
			EndpointVal: parsedVal,
			NilURL:      nil,
			IP:          netip.MustParseAddr("127.0.0.1"),
			AddrPort:    netip.MustParseAddrPort("100.64.0.1:8451"),
			Raw:         rawMsg,
			InvalidRaw:  invalidRaw,
			Named:       namedBytes,
			Fixed:       fixedArr,
			CustomJSON:  customJSONStruct{Token: jmSecret, Safe: "visible"},
		},
	)

	rawOutput := buf.String()
	for _, secret := range []string{
		rawSecret, invalidSecret, namedSecret, fixedSecret,
		urlPass, firstQuery, secondQuery, valQuery, jmSecret,
	} {
		if strings.Contains(rawOutput, secret) {
			t.Fatalf("secret %q leaked into structured output: %s", secret, rawOutput)
		}
	}

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	data, ok := recs[0]["data"].(map[string]any)
	if !ok {
		t.Fatalf("expected data object, got %T", recs[0]["data"])
	}

	// json.RawMessage must decode as a redacted object, not an integer array.
	rawObj, ok := data["raw"].(map[string]any)
	if !ok {
		t.Fatalf("json.RawMessage should be redacted object, got %T (%v)", data["raw"], data["raw"])
	}
	if rawObj["Authorization"] != RedactedPlaceholder {
		t.Fatalf("json.RawMessage Authorization = %v, want %q", rawObj["Authorization"], RedactedPlaceholder)
	}
	if nested, ok := rawObj["nested"].(map[string]any); !ok || nested["password"] != RedactedPlaceholder || nested["safe"] != "ok" {
		t.Fatalf("json.RawMessage nested = %v", rawObj["nested"])
	}

	// Invalid json.RawMessage, named []byte, and [32]byte must be redacted strings, never integer arrays.
	if invStr, ok := data["invalid_raw"].(string); !ok || !strings.Contains(invStr, RedactedPlaceholder) {
		t.Fatalf("invalid json.RawMessage should be redacted string, got %T (%v)", data["invalid_raw"], data["invalid_raw"])
	}
	if namedStr, ok := data["named"].(string); !ok || !strings.Contains(namedStr, RedactedPlaceholder) {
		t.Fatalf("named []byte should be redacted string, got %T (%v)", data["named"], data["named"])
	}
	if fixedStr, ok := data["fixed"].(string); !ok || !strings.Contains(fixedStr, RedactedPlaceholder) {
		t.Fatalf("[32]byte should be redacted string, got %T (%v)", data["fixed"], data["fixed"])
	}

	// *url.URL and url.URL must serialize via String() with all query secrets redacted and safe params preserved.
	epStr, ok := data["endpoint"].(string)
	if !ok || !strings.Contains(epStr, "state=ok") || !strings.Contains(epStr, "token="+RedactedPlaceholder) || !strings.Contains(epStr, "code="+RedactedPlaceholder) {
		t.Fatalf("endpoint URL redaction unexpected: %T (%v)", data["endpoint"], data["endpoint"])
	}
	epValStr, ok := data["endpoint_val"].(string)
	if !ok || !strings.Contains(epValStr, "state=keep") || !strings.Contains(epValStr, "token="+RedactedPlaceholder) {
		t.Fatalf("endpoint_val URL redaction unexpected: %T (%v)", data["endpoint_val"], data["endpoint_val"])
	}
	if data["nil_url"] != nil {
		t.Fatalf("nil_url should be nil, got %v", data["nil_url"])
	}

	// encoding.TextMarshaler values (netip.Addr / netip.AddrPort) must preserve text instead of becoming {}.
	if data["ip"] != "127.0.0.1" {
		t.Fatalf("netip.Addr = %v (%T), want 127.0.0.1", data["ip"], data["ip"])
	}
	if data["addr_port"] != "100.64.0.1:8451" {
		t.Fatalf("netip.AddrPort = %v (%T), want 100.64.0.1:8451", data["addr_port"], data["addr_port"])
	}

	// Custom json.Marshaler must be decoded and redacted recursively.
	jmObj, ok := data["custom_json"].(map[string]any)
	if !ok || jmObj["token"] != RedactedPlaceholder || jmObj["safe"] != "visible" {
		t.Fatalf("custom json.Marshaler redaction unexpected: %v", data["custom_json"])
	}

	// Verify caller byte slices were not mutated.
	if !bytes.Equal(rawMsg, origRawCopy) {
		t.Fatalf("caller json.RawMessage was mutated")
	}
	if !bytes.Equal(namedBytes, origNamedCopy) {
		t.Fatalf("caller named []byte was mutated")
	}
}
