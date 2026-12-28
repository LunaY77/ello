package eventbus

import (
	"container/list"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// Default secret redaction constants.
const (
	DefaultReplacement       = "[REDACTED]"
	DefaultMaxRecursionDepth = 32
	DefaultMaxSecrets        = 1024
	DefaultMinSecretLength   = 4
)

var (
	// PEM private key blocks (RSA/EC/OPENSSH/PKCS8/PGP).
	pemPrivateKeyRe = regexp.MustCompile(
		`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`,
	)

	// Embedded user:password@host credentials across HTTP/WS/FTP/DB/broker DSNs.
	urlUserinfoRe = regexp.MustCompile(
		`(?i)\b(https?|wss?|ftp|postgres(?:ql)?|mysql|mariadb|rediss?|mongodb(?:\+srv)?|amqps?|socks5h?)://([^/\s:@"']+):([^/\s@"']+)@`,
	)

	// Sensitive URL query/fragment parameters (supporting HTML-escaped &amp;).
	urlQuerySecretRe = regexp.MustCompile(
		`(?i)([?&#]|&amp;)(token|code|key|api_key|apikey|access_token|refresh_token|id_token|auth_token|` +
			`session_token|client_secret|secret|password|passwd|pwd|credential|signature|sig)=([^&#\s"'<>)\]}]+)`,
	)

	// Quoted HTTP headers (double- and single-quoted split for RE2 compatibility).
	doubleQuotedHeaderRe = regexp.MustCompile(
		`(?i)(")((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)([^"]+?)(")`,
	)
	singleQuotedHeaderRe = regexp.MustCompile(
		`(?i)(')((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)([^']+?)(')`,
	)

	// Raw JSON sensitive headers/fields (deliberately excluding protocol fields code/key).
	jsonHeaderSecretRe = regexp.MustCompile(
		`(?i)("(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token|` +
			`api_key|apikey|access_token|refresh_token|id_token|auth_token|session_token|run_token|device_token|` +
			`client_secret|secret|private_key|secret_key|password|passwd|pwd)"[ \t]*:[ \t]*")([^"\\]*(?:\\.[^"\\]*)*)(")`,
	)

	// Full-line HTTP sensitive headers.
	headerLineRe = regexp.MustCompile(
		`(?im)^([ \t]*['"]?(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)['"]?[ \t]*:[ \t]*)(.+)$`,
	)

	// Non-line-start inline HTTP headers (e.g. "[INFO] Set-Cookie: sid=abc; HttpOnly").
	inlineHeaderRe = regexp.MustCompile(
		`(?i)(\s)((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)([^\r\n'"]+)`,
	)

	// Environment or dotenv-style sensitive assignments.
	envAssignmentRe = regexp.MustCompile(
		`(?i)\b([A-Z0-9_]*(?:API_KEY|PUBLIC_KEY|ACCESS_TOKEN|REFRESH_TOKEN|RUN_TOKEN|SECRET_KEY|CLIENT_SECRET|` +
			`AUTH_TOKEN|DEVICE_TOKEN|PRIVATE_KEY|PASSWORD|PASSWD))[ \t]*=[ \t]*` +
			`(?:"([^"\n]+)"|'([^'\n]+)'|([^\s'"&;,)}\]]+))`,
	)

	// Bearer / Basic authorization tokens.
	bearerBasicRe = regexp.MustCompile(`(?i)\b(Bearer|Basic)[ \t]+([A-Za-z0-9._~+/=-]{8,})`)

	// Standard 3-segment JWT (eyJ...).
	jwtRe = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\b`)

	// High-confidence platform & LLM provider token patterns.
	apiKeyPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bello_dev_[A-Za-z0-9._-]{8,}\b`),
		regexp.MustCompile(`\bert_[A-Za-z0-9._-]{16,}\b`),
		regexp.MustCompile(`\bept_[A-Za-z0-9._-]{16,}\b`),
		regexp.MustCompile(`\b(?:pk|sk)-lf-[A-Za-z0-9._-]{8,}\b`),
		regexp.MustCompile(`\bsk-ant-(?:api\d+-)?[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
		regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`),
		regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{16,}\b`),
	}

	sensitiveMappingKeys = map[string]struct{}{
		"authorization":       {},
		"proxy_authorization": {},
		"cookie":              {},
		"set_cookie":          {},
		"x_api_key":           {},
		"x_auth_token":        {},
		"x_access_token":      {},
		"api_key":             {},
		"apikey":              {},
		"access_token":        {},
		"refresh_token":       {},
		"id_token":            {},
		"auth_token":          {},
		"session_token":       {},
		"run_token":           {},
		"device_token":        {},
		"client_secret":       {},
		"secret":              {},
		"secret_key":          {},
		"private_key":         {},
		"password":            {},
		"passwd":              {},
		"pwd":                 {},
	}

	readbackSensitiveKeys = map[string]struct{}{
		"value":   {},
		"text":    {},
		"content": {},
		"output":  {},
	}

	sensitiveAttrSegments = map[string]struct{}{
		"authorization":       {},
		"proxy_authorization": {},
		"cookie":              {},
		"set_cookie":          {},
		"x_api_key":           {},
		"x_auth_token":        {},
		"x_access_token":      {},
		"api_key":             {},
		"apikey":              {},
		"access_token":        {},
		"refresh_token":       {},
		"id_token":            {},
		"auth_token":          {},
		"session_token":       {},
		"run_token":           {},
		"device_token":        {},
		"client_secret":       {},
		"secret":              {},
		"secret_key":          {},
		"private_key":         {},
		"password":            {},
		"passwd":              {},
		"pwd":                 {},
		"bearer":              {},
	}
)

// SecretRegistry supplies dynamic plaintext secrets to scrub at runtime.
type SecretRegistry interface {
	// GetSecrets returns a snapshot of currently registered plaintext secrets.
	GetSecrets() []string
}

type compiledSecretCache struct {
	minLen   int
	variants []secretVariant
}

// InMemorySecretRegistry is a thread-safe, bounded LRU secret registry that
// caches compiled dynamic-secret regex variants across mutations so hot-path
// RedactText calls avoid per-call regexp compilation.
type InMemorySecretRegistry struct {
	mu         sync.Mutex
	maxSecrets int
	minLength  int
	order      *list.List
	index      map[string]*list.Element
	version    uint64
	cache      atomic.Pointer[compiledSecretCache]
}

// NewInMemorySecretRegistry constructs a bounded LRU secret registry.
func NewInMemorySecretRegistry(maxSecrets, minLength int, initial ...string) *InMemorySecretRegistry {
	if maxSecrets < 1 {
		maxSecrets = DefaultMaxSecrets
	}
	if minLength < 1 {
		minLength = DefaultMinSecretLength
	}
	reg := &InMemorySecretRegistry{
		maxSecrets: maxSecrets,
		minLength:  minLength,
		order:      list.New(),
		index:      make(map[string]*list.Element, min(maxSecrets, 64)),
	}
	for _, s := range initial {
		reg.Register(s)
	}
	return reg
}

// Register adds or refreshes secret in the LRU registry. Secrets shorter than
// minLength are ignored and return false.
func (r *InMemorySecretRegistry) Register(secret string) bool {
	if len(secret) < r.minLength {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if elem, ok := r.index[secret]; ok {
		r.order.MoveToBack(elem)
		return true
	}
	elem := r.order.PushBack(secret)
	r.index[secret] = elem
	for r.order.Len() > r.maxSecrets {
		oldest := r.order.Front()
		if oldest == nil {
			break
		}
		if val, ok := oldest.Value.(string); ok {
			delete(r.index, val)
		}
		r.order.Remove(oldest)
	}
	r.version++
	r.cache.Store(nil)
	return true
}

// Unregister removes secret from the registry.
func (r *InMemorySecretRegistry) Unregister(secret string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	elem, ok := r.index[secret]
	if !ok {
		return false
	}
	delete(r.index, secret)
	r.order.Remove(elem)
	r.version++
	r.cache.Store(nil)
	return true
}

// Clear removes all secrets from the registry.
func (r *InMemorySecretRegistry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.order.Len() == 0 {
		return
	}
	r.order.Init()
	clear(r.index)
	r.version++
	r.cache.Store(nil)
}

// compiledVariants returns the precompiled secretVariant slice for minLen,
// serving lock-free from the atomic cache when the registry version is unchanged.
func (r *InMemorySecretRegistry) compiledVariants(minLen int) []secretVariant {
	if snap := r.cache.Load(); snap != nil && snap.minLen == minLen {
		return snap.variants
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if snap := r.cache.Load(); snap != nil && snap.minLen == minLen {
		return snap.variants
	}
	secrets := make([]string, 0, r.order.Len())
	for elem := r.order.Front(); elem != nil; elem = elem.Next() {
		if val, ok := elem.Value.(string); ok {
			secrets = append(secrets, val)
		}
	}
	variants := expandSecretVariants(secrets, minLen)
	r.cache.Store(&compiledSecretCache{
		minLen:   minLen,
		variants: variants,
	})
	return variants
}

// GetSecrets returns a snapshot of all active registered secrets.
func (r *InMemorySecretRegistry) GetSecrets() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, r.order.Len())
	for elem := r.order.Front(); elem != nil; elem = elem.Next() {
		if val, ok := elem.Value.(string); ok {
			out = append(out, val)
		}
	}
	return out
}

// Len returns the number of currently registered secrets.
func (r *InMemorySecretRegistry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.order.Len()
}

type secretVariant struct {
	literal string
	re      *regexp.Regexp
}

func normalizeKey(key string) string {
	trimmed := strings.TrimSpace(key)
	needsNorm := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == '-' || (c >= 'A' && c <= 'Z') || c >= 0x80 {
			needsNorm = true
			break
		}
	}
	if !needsNorm {
		return trimmed
	}
	return strings.ReplaceAll(strings.ToLower(trimmed), "-", "_")
}

func isSensitiveAttrKey(key string) bool {
	norm := normalizeKey(key)
	if _, ok := sensitiveAttrSegments[norm]; ok {
		return true
	}
	if idx := strings.LastIndexByte(norm, '.'); idx >= 0 {
		_, ok := sensitiveAttrSegments[norm[idx+1:]]
		return ok
	}
	return false
}

func percentEncodedPattern(encoded string) *regexp.Regexp {
	var b strings.Builder
	b.Grow(len(encoded) * 2)
	for i := 0; i < len(encoded); {
		if encoded[i] == '%' && i+2 < len(encoded) {
			b.WriteString("%(?i:")
			b.WriteString(regexp.QuoteMeta(encoded[i+1 : i+3]))
			b.WriteByte(')')
			i += 3
			continue
		}
		b.WriteString(regexp.QuoteMeta(encoded[i : i+1]))
		i++
	}
	return regexp.MustCompile(b.String())
}

func expandSecretVariants(secrets []string, minLen int) []secretVariant {
	rawSet := make(map[string]struct{}, len(secrets))
	encSet := make(map[string]struct{}, len(secrets))
	for _, s := range secrets {
		if len(s) < minLen {
			continue
		}
		rawSet[s] = struct{}{}
		qPath := url.PathEscape(s)
		qQuery := url.QueryEscape(s)
		// Standard RFC 3986 percent-encoding (no safe exceptions):
		// spaces become %20 while literal '+' stays %2B.
		qRFC3986 := strings.ReplaceAll(qQuery, "+", "%20")
		for _, enc := range []string{qPath, qQuery, qRFC3986} {
			if enc != s {
				encSet[enc] = struct{}{}
			}
		}
	}

	variants := make([]secretVariant, 0, len(rawSet)+len(encSet))
	for raw := range rawSet {
		variants = append(variants, secretVariant{literal: raw})
	}
	for enc := range encSet {
		variants = append(variants, secretVariant{literal: enc, re: percentEncodedPattern(enc)})
	}
	slices.SortFunc(variants, func(a, b secretVariant) int {
		if len(a.literal) != len(b.literal) {
			return len(b.literal) - len(a.literal)
		}
		return strings.Compare(a.literal, b.literal)
	})
	return variants
}
