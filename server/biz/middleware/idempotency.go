package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// IdempotencyKeyHeader is the HTTP header carrying the caller's idempotency token.
	IdempotencyKeyHeader = "Idempotency-Key"
	// IdempotencyReplayHeader marks responses replayed from the idempotency store.
	IdempotencyReplayHeader = "X-Idempotent-Replay"
)

// IdempotencyRecord captures the request fingerprint and cached HTTP response
// bound to a single Idempotency-Key.
type IdempotencyRecord struct {
	Key         string
	Method      string
	Route       string
	BodySHA256  string
	StatusCode  int
	ContentType string
	Response    []byte
}

// IdempotencyStore is the narrow persistence seam consumed by the Idempotency
// middleware so DAL implementations can plug in without import coupling.
type IdempotencyStore interface {
	Get(ctx context.Context, key string) (*IdempotencyRecord, bool, error)
	Save(ctx context.Context, record IdempotencyRecord) error
}

// MemoryIdempotencyStore is a concurrency-safe in-memory IdempotencyStore
// suitable for tests and standalone wiring.
type MemoryIdempotencyStore struct {
	mu      sync.RWMutex
	records map[string]IdempotencyRecord
}

// NewMemoryIdempotencyStore initializes an empty MemoryIdempotencyStore.
func NewMemoryIdempotencyStore() *MemoryIdempotencyStore {
	return &MemoryIdempotencyStore{
		records: make(map[string]IdempotencyRecord),
	}
}

// Get retrieves an existing record by idempotency key.
func (s *MemoryIdempotencyStore) Get(_ context.Context, key string) (*IdempotencyRecord, bool, error) {
	s.mu.RLock()
	rec, ok := s.records[key]
	s.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	copied := rec
	copied.Response = append([]byte(nil), rec.Response...)
	return &copied, true, nil
}

// Save stores record under record.Key.
func (s *MemoryIdempotencyStore) Save(_ context.Context, record IdempotencyRecord) error {
	copied := record
	copied.Response = append([]byte(nil), record.Response...)
	s.mu.Lock()
	s.records[record.Key] = copied
	s.mu.Unlock()
	return nil
}

// CanonicalBodySHA256 hashes a request body deterministically. When body is
// valid JSON, it canonicalizes object key ordering and removes insignificant
// whitespace so semantically identical JSON payloads yield the same SHA-256 hex
// digest.
func CanonicalBodySHA256(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err == nil {
		// Ensure there are no trailing tokens or garbage bytes after the first JSON value.
		var extra any
		if err := dec.Decode(&extra); errors.Is(err, io.EOF) {
			if canonical, mErr := marshalCanonicalJSON(decoded); mErr == nil {
				sum := sha256.Sum256(canonical)
				return hex.EncodeToString(sum[:])
			}
		}
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func marshalCanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// keyLocker provides per-Idempotency-Key mutual exclusion so concurrent retries
// of the same key wait for the first execution to finish and replay its cached
// response instead of double-executing side effects. Reference counting removes
// map entries as soon as the last waiter unlocks, keeping memory bounded.
type keyLocker struct {
	mu    sync.Mutex
	locks map[string]*keyLockEntry
}

type keyLockEntry struct {
	mu   sync.Mutex
	refs int
}

func newKeyLocker() *keyLocker {
	return &keyLocker{locks: make(map[string]*keyLockEntry)}
}

func (kl *keyLocker) lock(key string) func() {
	kl.mu.Lock()
	entry, ok := kl.locks[key]
	if !ok {
		entry = &keyLockEntry{}
		kl.locks[key] = entry
	}
	entry.refs++
	kl.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		kl.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(kl.locks, key)
		}
		kl.mu.Unlock()
	}
}

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// Idempotency enforces Idempotency-Key binding to (method, route,
// canonical_body_sha256) on mutating HTTP methods. Reusing the same key with a
// different method, route, or canonical payload returns 409 common.idempotency_conflict.
func Idempotency(store IdempotencyStore) app.HandlerFunc {
	if store == nil {
		return func(ctx context.Context, c *app.RequestContext) {
			c.Next(ctx)
		}
	}
	locker := newKeyLocker()
	return func(ctx context.Context, c *app.RequestContext) {
		handleIdempotentRequest(ctx, c, store, locker)
	}
}

func handleIdempotentRequest(ctx context.Context, c *app.RequestContext, store IdempotencyStore, locker *keyLocker) {
	method := strings.ToUpper(string(c.Request.Header.Method()))
	if !isWriteMethod(method) {
		c.Next(ctx)
		return
	}
	idemKey := strings.TrimSpace(string(c.Request.Header.Peek(IdempotencyKeyHeader)))
	if idemKey == "" {
		c.Next(ctx)
		return
	}
	if len(idemKey) > 256 {
		WriteError(ctx, c, errno.InvalidRequest.
			WithMessage("Idempotency-Key exceeds maximum length.").
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "idempotency_key_too_long"))
		return
	}

	route := resolveIdempotencyRoute(c)
	bodyHash := CanonicalBodySHA256(c.Request.Body())

	unlock := locker.lock(idemKey)
	defer unlock()

	if handled := tryReplayIdempotent(ctx, c, store, idemKey, method, route, bodyHash); handled {
		return
	}

	c.Next(ctx)
	saveIdempotentResponse(ctx, c, store, idemKey, method, route, bodyHash)
}

func resolveIdempotencyRoute(c *app.RequestContext) string {
	rawPath := string(c.Request.URI().Path())
	if rawPath == "" {
		return "/"
	}
	cleaned := path.Clean(rawPath)
	if !strings.HasPrefix(cleaned, "/") {
		return "/" + cleaned
	}
	return cleaned
}

func tryReplayIdempotent(
	ctx context.Context,
	c *app.RequestContext,
	store IdempotencyStore,
	idemKey, method, route, bodyHash string,
) bool {
	existing, found, err := store.Get(ctx, idemKey)
	if err != nil {
		WriteError(ctx, c, err)
		return true
	}
	if !found || existing == nil {
		return false
	}
	if existing.Method != method || existing.Route != route || existing.BodySHA256 != bodyHash {
		WriteError(ctx, c, errno.IdempotencyConflict.
			WithMessage("Idempotency-Key was reused with conflicting request parameters.").
			WithDetails(map[string]string{"idem_key": idemKey}).
			WithDiagnosis(errno.CategoryConflict, errno.StageService, "idempotency_payload_mismatch"))
		return true
	}
	replayIdempotentResponse(c, existing)
	return true
}

func saveIdempotentResponse(
	ctx context.Context,
	c *app.RequestContext,
	store IdempotencyStore,
	idemKey, method, route, bodyHash string,
) {
	status := c.Response.StatusCode()
	if status < 200 || status >= 500 {
		return
	}
	rec := IdempotencyRecord{
		Key:         idemKey,
		Method:      method,
		Route:       route,
		BodySHA256:  bodyHash,
		StatusCode:  status,
		ContentType: string(c.Response.Header.ContentType()),
		Response:    append([]byte(nil), c.Response.Body()...),
	}
	_ = store.Save(ctx, rec)
}

func replayIdempotentResponse(c *app.RequestContext, rec *IdempotencyRecord) {
	if rec.ContentType != "" {
		c.Response.Header.Set("Content-Type", rec.ContentType)
	}
	c.Response.Header.Set(IdempotencyReplayHeader, "true")
	c.SetStatusCode(rec.StatusCode)
	if len(rec.Response) > 0 {
		c.Response.SetBody(rec.Response)
	}
	c.Abort()
}
