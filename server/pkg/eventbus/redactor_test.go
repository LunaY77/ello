package eventbus

import (
	"strings"
	"testing"
)

func TestSecretRedactorAllPatterns(t *testing.T) {
	reg := NewInMemorySecretRegistry(16, 4, "my/dynamic+secret=val")
	r := NewSecretRedactor(WithRegistry(reg))

	cases := []struct {
		name   string
		input  string
		leaked string
	}{
		{"ello device token", "token is ello_dev_01JXYZABC123.secretPayload987654321", "ello_dev_01JXYZABC123"},
		{"anthropic api key", "key=sk-ant-api03-abcdefghijklmnopqrstuvwxyz12345", "sk-ant-api03"},
		{"openai proj key", "key=sk-proj-abcdefghijklmnopqrstuvwxyz12345", "sk-proj-"},
		{"github classic pat", "ghp_1234567890abcdefghijklmnopqrstuv", "ghp_1234567890"},
		{"github fine-grained pat", "github_pat_11ABCDEFG0123456789_abcdefghijk", "github_pat_11ABCDEFG"},
		{"google gemini key", "AIzaSyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe", "AIzaSyDaGmWKa"},
		{"aws access key", "AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPLE"},
		{"slack bot token", "xoxb-1234567890-abcdef123456", "xoxb-1234567890"},
		{"stripe live key", "sk_live_51H7abcDEF1234567890", "sk_live_51H7abcDEF"},
		{"bearer token", "Bearer eySomeOpaqueTokenValue12345", "eySomeOpaqueTokenValue12345"},
		{"jwt token", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "dozjgNryP4J3jVmNHl0w5N"},
		{"pem private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAsecret\n-----END RSA PRIVATE KEY-----", "MIIEpAIBAAKCAQEAsecret"},
		{"postgres dsn password", "postgres://admin:SuperSecretPass@db.internal:5432/ello", "SuperSecretPass"},
		{"redis dsn password", "rediss://default:RedisPass123@cache.local:6379/0", "RedisPass123"},
		{"url query secret", "https://api.example.com/cb?access_token=tok_secret_999&amp;password=pw123", "tok_secret_999"},
		{"quoted curl header", `curl -H "Authorization: Bearer secret_curl_header_12345" https://x`, "secret_curl_header_12345"},
		{"inline log cookie", "[INFO] Set-Cookie: session_id=supersecretcookie; HttpOnly", "supersecretcookie"},
		{"env assignment", "OPENAI_API_KEY=plain_env_secret_value", "plain_env_secret_value"},
		{"json secret field", `{"api_key": "json_secret_9999", "code": "OK"}`, "json_secret_9999"},
		{"dynamic secret raw", "leaked my/dynamic+secret=val here", "my/dynamic+secret=val"},
		{"dynamic secret percent encoded", "url?x=my%2fdynamic%2bsecret%3dval", "my%2fdynamic"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := r.RedactText(tc.input)
			if strings.Contains(got, tc.leaked) {
				t.Fatalf("secret %q leaked in output: %q", tc.leaked, got)
			}
			if !strings.Contains(got, DefaultReplacement) {
				t.Fatalf("expected %q placeholder in output: %q", DefaultReplacement, got)
			}
		})
	}

	// Verify protocol field "code" inside JSON is NOT falsely redacted.
	safeJSON := r.RedactText(`{"code": "SUCCESS", "key": "Enter"}`)
	if safeJSON != `{"code": "SUCCESS", "key": "Enter"}` {
		t.Fatalf("non-secret protocol JSON fields were unexpectedly altered: %q", safeJSON)
	}

	// Verify Redact convenience wrapper matches RedactText.
	out := r.Redact("Authorization: Bearer super_secret_token_1234567890 key=sk-abcdefghijklmnopqrst")
	if strings.Contains(out, "super_secret_token") || strings.Contains(out, "sk-abcdefghijklmnopqrst") {
		t.Fatalf("secret leaked after Redact: %q", out)
	}
}

func TestSecretRedactorIsSensitiveKeyAndDynamicVariantCache(t *testing.T) {
	reg := NewInMemorySecretRegistry(16, 4)
	r := NewSecretRedactor(WithRegistry(reg))

	var nilRedactor *SecretRedactor
	if nilRedactor.IsSensitiveKey("api_key") {
		t.Fatal("nil SecretRedactor must report IsSensitiveKey == false")
	}

	sensitive := []string{"api_key", "API-KEY", "  Authorization ", "x-api-key", "password", "refresh_token", "client_secret"}
	for _, k := range sensitive {
		if !r.IsSensitiveKey(k) {
			t.Fatalf("expected IsSensitiveKey(%q) == true", k)
		}
	}
	nonSensitive := []string{"delta", "item_index", "call_id", "code", "key", "status", "output"}
	for _, k := range nonSensitive {
		if r.IsSensitiveKey(k) {
			t.Fatalf("expected IsSensitiveKey(%q) == false", k)
		}
	}

	// Register -> cache compiles once and scrubs both literal and percent-encoded forms.
	reg.Register("alpha/beta+1")
	if got := r.RedactText("v=alpha%2Fbeta%2B1"); strings.Contains(got, "alpha") {
		t.Fatalf("registered secret leaked: %q", got)
	}
	snap1 := reg.cache.Load()
	if snap1 == nil {
		t.Fatal("expected compiled dynamic secret cache to be populated")
	}
	// Repeating RedactText reuses the exact cached pointer (zero recompilation).
	_ = r.RedactText("v=alpha/beta+1")
	if snap2 := reg.cache.Load(); snap2 != snap1 {
		t.Fatal("expected dynamic secret cache pointer to be reused across RedactText calls")
	}

	// Registering a new secret invalidates cache and immediately scrubs the new value.
	reg.Register("gamma=delta")
	if got := r.RedactText("q=gamma%3ddelta"); strings.Contains(got, "gamma") {
		t.Fatalf("newly registered secret leaked: %q", got)
	}

	// Unregister invalidates cache so removed secret is no longer scrubbed.
	reg.Unregister("gamma=delta")
	if got := r.RedactText("q=gamma=delta"); got != "q=gamma=delta" {
		t.Fatalf("unregistered secret should not be scrubbed, got %q", got)
	}

	// Clear invalidates cache for all remaining secrets.
	reg.Clear()
	if got := r.RedactText("v=alpha/beta+1"); got != "v=alpha/beta+1" {
		t.Fatalf("cleared secret should not be scrubbed, got %q", got)
	}
}

func TestSecretRedactorSafeTruncation(t *testing.T) {
	r := NewSecretRedactor()
	// Place secret straddling the truncation boundary (rune 25).
	raw := "prefix-text-here sk-proj-ABCDEFGHIJKLMNOPQRSTUVWXYZ12345 suffix"
	truncated := r.RedactAndTruncate(raw, 25)
	if strings.Contains(truncated, "sk-proj") || strings.Contains(truncated, "ABCDE") {
		t.Fatalf("truncation leaked partial secret: %q", truncated)
	}
	if len([]rune(truncated)) > 25 {
		t.Fatalf("truncated length %d exceeds maxRunes 25: %q", len([]rune(truncated)), truncated)
	}
	if strings.Contains(truncated, "[RED") && !strings.Contains(truncated, DefaultReplacement) {
		t.Fatalf("truncation split [REDACTED] token in half: %q", truncated)
	}
}

func TestSecretRedactorRecursiveAndSpanAttributes(t *testing.T) {
	r := NewSecretRedactor(WithMaxDepth(3))
	input := map[string]any{
		"api_key": "raw_api_key_value",
		"nested": map[string]any{
			"note":     "hello ello_dev_01JABC.secretTokenValue123456",
			"password": "my-password",
		},
		"safe": "ok",
	}
	cleaned, ok := r.RedactValue(input, nil, nil).(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", cleaned)
	}
	if input["api_key"] != "raw_api_key_value" {
		t.Fatal("RedactValue mutated input map in place")
	}
	if cleaned["api_key"] != DefaultReplacement || cleaned["safe"] != "ok" {
		t.Fatalf("unexpected top-level redaction: %+v", cleaned)
	}
	nested := cleaned["nested"].(map[string]any)
	if nested["password"] != DefaultReplacement || strings.Contains(nested["note"].(string), "ello_dev_") {
		t.Fatalf("unexpected nested redaction: %+v", nested)
	}

	// Sensitive tool readback masks value/content/output fields completely.
	readback := r.RedactToolOutput("browser.read", map[string]any{
		"value": "hunter2",
		"tag":   "input",
	}, ToolRedactionMeta{InputType: "password"}).(map[string]any)
	if readback["value"] != DefaultReplacement || readback["tag"] != "input" {
		t.Fatalf("unexpected password readback redaction: %+v", readback)
	}

	// SpanAttributeRedactor masks dotted sensitive keys and JSON tool args.
	spanRedactor := NewSpanAttributeRedactor(r)
	attrs := spanRedactor.RedactAttributes(map[string]any{
		"http.request.header.authorization": "Bearer abcdefgh12345678",
		"llm.api_key":                       "raw-key",
		"http.status_code":                  200,
		"nil_attr":                          nil,
	})
	if attrs["http.request.header.authorization"] != DefaultReplacement || attrs["llm.api_key"] != DefaultReplacement {
		t.Fatalf("expected sensitive span attributes redacted: %+v", attrs)
	}
	if _, exists := attrs["nil_attr"]; exists {
		t.Fatal("nil span attribute should be omitted")
	}
	argsJSON := spanRedactor.RedactToolArguments(`{"password":"secret-pw","url":"https://u:p@host.local"}`)
	if strings.Contains(argsJSON, "secret-pw") || strings.Contains(argsJSON, ":p@") {
		t.Fatalf("span tool arguments leaked secret: %q", argsJSON)
	}
}

// TestSecretRedactorRFC3986StructuredSpansAndDollarReplacement verifies
// RFC 3986 (%20 + %2B) dynamic secret encoding, structured span attributes
// (map[string]string, []any, []map[string]any), and custom replacement strings
// containing '$'.
func TestSecretRedactorRFC3986StructuredSpansAndDollarReplacement(t *testing.T) {
	// 1. Dynamic secret containing both space and '+' in RFC 3986 & QueryEscape forms.
	reg := NewInMemorySecretRegistry(16, 4, "my secret+val")
	r := NewSecretRedactor(WithRegistry(reg))
	encodedInputs := []string{
		"https://example.com/?x=my%20secret%2Bval",
		"https://example.com/?x=my%20secret%2bval",
		"https://example.com/?x=my+secret%2Bval",
		"https://example.com/path/my%20secret+val",
	}
	for _, in := range encodedInputs {
		out := r.RedactText(in)
		if strings.Contains(out, "secret") || !strings.Contains(out, DefaultReplacement) {
			t.Fatalf("dynamic secret leaked for %q -> %q", in, out)
		}
	}

	// 2. SpanAttributeRedactor recursively redacts structured maps and slices.
	spanRedactor := NewSpanAttributeRedactor(r)
	structuredCases := []struct {
		name  string
		value any
		leak  []string
	}{
		{
			name:  "map[string]string",
			value: map[string]string{"api_key": "plain-key-value", "password": "plain-pw-value", "ok": "visible"},
			leak:  []string{"plain-key-value", "plain-pw-value"},
		},
		{
			name: "[]any containing nested map",
			value: []any{
				map[string]any{"password": "plain-pw-value", "secret": "plain-secret-val"},
				map[string]string{"api_key": "nested-str-map-key"},
			},
			leak: []string{"plain-pw-value", "plain-secret-val", "nested-str-map-key"},
		},
		{
			name:  "[]map[string]any",
			value: []map[string]any{{"password": "slice-map-pw", "safe": "ok"}},
			leak:  []string{"slice-map-pw"},
		},
		{
			name:  "[]map[string]string",
			value: []map[string]string{{"client_secret": "slice-strmap-secret"}},
			leak:  []string{"slice-strmap-secret"},
		},
	}
	for _, tc := range structuredCases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := spanRedactor.RedactAttribute("tool.payload", tc.value)
			if !ok {
				t.Fatal("expected RedactAttribute ok=true")
			}
			gotStr, isStr := got.(string)
			if !isStr {
				t.Fatalf("expected JSON string output, got %T (%v)", got, got)
			}
			for _, l := range tc.leak {
				if strings.Contains(gotStr, l) {
					t.Fatalf("span attribute %s leaked %q in %q", tc.name, l, gotStr)
				}
			}
			if !strings.Contains(gotStr, DefaultReplacement) {
				t.Fatalf("expected %q in %q", DefaultReplacement, gotStr)
			}
		})
	}

	// 3. Custom replacement containing '$' must not be eaten by regex group expansion.
	dollarRedactor := NewSecretRedactor(WithRegistry(reg), WithReplacement("$MASK$1"))
	urlOut := dollarRedactor.RedactText("https://user:pw123@host.local/path?token=tok_abc")
	if urlOut != "https://user:$MASK$1@host.local/path?token=$MASK$1" {
		t.Fatalf("dollar replacement mangled URL: got %q", urlOut)
	}
	dynOut := dollarRedactor.RedactText("https://example.com/?x=my%20secret%2Bval")
	if dynOut != "https://example.com/?x=$MASK$1" {
		t.Fatalf("dollar replacement mangled dynamic secret: got %q", dynOut)
	}
	keyOut := dollarRedactor.RedactText("key=sk-proj-abcdefghijklmnopqrstuvwxyz12345")
	if keyOut != "key=$MASK$1" {
		t.Fatalf("dollar replacement mangled api key: got %q", keyOut)
	}
}
