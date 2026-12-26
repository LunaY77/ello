package utilityllm_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/utilityllm"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
)

type stubProvider struct {
	mu       sync.Mutex
	requests []agent.StreamRequest
	failOnce atomic.Bool
	reply    string
	delay    time.Duration
}

func (p *stubProvider) Stream(ctx context.Context, req agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()

	if p.delay > 0 {
		timer := time.NewTimer(p.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}

	if p.failOnce.CompareAndSwap(true, false) {
		return nil, &agent.RuntimeError{
			Kind:      agent.ErrKindRateLimited,
			Message:   "transient rate limit",
			Retryable: true,
		}
	}

	ch := make(chan agent.StreamDelta, 2)
	ch <- agent.StreamDelta{TextDelta: p.reply, Model: req.Model}
	ch <- agent.StreamDelta{Done: true, StopReason: agent.StopReasonEndTurn}
	close(ch)
	return ch, nil
}

type mapStubResolver struct {
	models map[string]provider.ResolvedModel
}

func (r mapStubResolver) Resolve(_ context.Context, ref string) (provider.ResolvedModel, error) {
	m, ok := r.models[ref]
	if !ok {
		return provider.ResolvedModel{}, errors.New("model not found: " + ref)
	}
	return m, nil
}

func TestCompleteTextReturnsErrNoUtilityProviderWithoutCredentials(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	emptyEnv := func(string) string { return "" }
	svc := utilityllm.NewService(utilityllm.Options{
		ElloHome:  tmp,
		EnvLookup: emptyEnv,
	})

	_, err := svc.CompleteText(context.Background(), utilityllm.Request{
		Task:       utilityllm.TaskSessionAutoTitle,
		UserPrompt: "Summarize this chat",
	})
	if !errors.Is(err, utilityllm.ErrNoUtilityProvider) {
		t.Fatalf("expected ErrNoUtilityProvider, got %v", err)
	}
}

func TestCompleteTextPrefersLightweightModelAndRetriesTransientFailure(t *testing.T) {
	flashProv := &stubProvider{reply: "Concise distilled summary"}
	flashProv.failOnce.Store(true)
	heavyProv := &stubProvider{reply: "Should not be called"}

	svc := utilityllm.NewService(utilityllm.Options{
		Resolver: mapStubResolver{
			models: map[string]provider.ResolvedModel{
				"claude-opus-4-6": {
					Profile:  provider.ModelProfile{Vendor: provider.VendorAnthropic, APIModel: "claude-opus-4-6"},
					Provider: heavyProv,
				},
				"gemini-2.5-flash": {
					Profile:  provider.ModelProfile{Vendor: provider.VendorGemini, APIModel: "gemini-2.5-flash"},
					Provider: flashProv,
				},
			},
		},
		CandidateModels: []string{"claude-opus-4-6", "gemini-2.5-flash"},
		EnvLookup:       func(string) string { return "" },
	})

	res, err := svc.CompleteText(context.Background(), utilityllm.Request{
		Task:           utilityllm.TaskSideChatDistill,
		PreferredModel: "claude-opus-4-6",
		SystemPrompt:   "Summarize concisely.",
		UserPrompt:     "User: Why WAL?\nAssistant: Non-blocking reads.",
		MaxTokens:      256,
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("CompleteText: %v", err)
	}
	if res.Model != "gemini-2.5-flash" {
		t.Fatalf("expected lightweight flash model, got %q", res.Model)
	}
	if res.Text != "Concise distilled summary" {
		t.Fatalf("unexpected text: %q", res.Text)
	}
	flashProv.mu.Lock()
	gotCalls := len(flashProv.requests)
	gotTools := len(flashProv.requests[0].Tools)
	gotReasoning := flashProv.requests[0].ReasoningEffort
	flashProv.mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("expected 2 attempts after transient retry, got %d", gotCalls)
	}
	if gotTools != 0 || gotReasoning != "" {
		t.Fatalf("expected tool-free non-reasoning call, got tools=%d reasoning=%q", gotTools, gotReasoning)
	}
}

func TestCompleteTextRespectsTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slowProv := &stubProvider{
			reply: "too late",
			delay: 2 * time.Second,
		}
		svc := utilityllm.NewService(utilityllm.Options{
			Resolver: provider.StaticResolver{
				Model: provider.ResolvedModel{
					Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "gpt-4o-mini"},
					Provider: slowProv,
				},
			},
			EnvLookup: func(string) string { return "" },
		})

		_, err := svc.CompleteText(context.Background(), utilityllm.Request{
			Task:       utilityllm.TaskSessionAutoTitle,
			UserPrompt: "Hello",
			Timeout:    40 * time.Millisecond,
		})
		if err == nil {
			t.Fatal("expected timeout error")
		}
	})
}

func TestCompleteTextHotReloadsModelsJSONAndSelectsFastModel(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	var requestedModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		requestedModel = body.Model

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"cmpl_1\",\"object\":\"chat.completion.chunk\",\"model\":\"" + body.Model + "\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"WAL 并发读写分析\"},\"finish_reason\":null}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"cmpl_1\",\"object\":\"chat.completion.chunk\",\"model\":\"" + body.Model + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	var registeredSecret string
	svc := utilityllm.NewService(utilityllm.Options{
		ElloHome:    tmp,
		BaseCatalog: &native.ModelCatalog{},
		HTTPClient:  srv.Client(),
		EnvLookup:   func(string) string { return "" },
		SecretRegistrar: func(secret string) {
			registeredSecret = secret
		},
	})

	// Before models.json exists -> ErrNoUtilityProvider.
	if _, err := svc.CompleteText(context.Background(), utilityllm.Request{
		Task:       utilityllm.TaskSessionAutoTitle,
		UserPrompt: "解释 SQLite WAL",
	}); !errors.Is(err, utilityllm.ErrNoUtilityProvider) {
		t.Fatalf("expected ErrNoUtilityProvider before models.json, got %v", err)
	}

	// Write models.json with both heavy and mini models -> hot-reload picks mini.
	modelsPath := filepath.Join(tmp, "models.json")
	cfg := native.ModelsFile{
		Default: "pro-model",
		BaseURL: srv.URL + "/v1",
		APIKey:  "sk-test-secret-token-12345",
		Models: []native.ModelsFileEntry{
			{ID: "pro-model", Name: "Pro Model"},
			{ID: "gpt-4o-mini", Name: "GPT-4o Mini"},
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal models.json: %v", err)
	}
	if err := os.WriteFile(modelsPath, raw, 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	res, err := svc.CompleteText(context.Background(), utilityllm.Request{
		Task:           utilityllm.TaskSessionAutoTitle,
		PreferredModel: "pro-model",
		UserPrompt:     "解释 SQLite WAL",
		MaxTokens:      64,
	})
	if err != nil {
		t.Fatalf("CompleteText after models.json hot-reload: %v", err)
	}
	if requestedModel != "gpt-4o-mini" || res.Model != "gpt-4o-mini" {
		t.Fatalf("expected gpt-4o-mini selected over pro-model, got req=%q res=%q", requestedModel, res.Model)
	}
	if res.Text != "WAL 并发读写分析" {
		t.Fatalf("unexpected completion text: %q", res.Text)
	}
	if registeredSecret != "sk-test-secret-token-12345" {
		t.Fatalf("expected api_key registered with secret redactor, got %q", registeredSecret)
	}
}

func TestCompleteTextBlocksHTTP3xxRedirectsByDefault(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirectSrv.Close()

	cfg := native.ModelsFile{
		Default: "gpt-4o-mini",
		BaseURL: redirectSrv.URL + "/v1",
		APIKey:  "sk-redirect-test-key",
		Models:  []native.ModelsFileEntry{{ID: "gpt-4o-mini", Name: "GPT-4o Mini"}},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal models.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "models.json"), raw, 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	// Pass HTTPClient: nil to exercise the exact production wiring path.
	svc := utilityllm.NewService(utilityllm.Options{
		ElloHome:    tmp,
		BaseCatalog: &native.ModelCatalog{},
		EnvLookup:   func(string) string { return "" },
	})

	_, callErr := svc.CompleteText(context.Background(), utilityllm.Request{
		Task:       utilityllm.TaskSessionAutoTitle,
		UserPrompt: "Summarize this chat",
		Timeout:    3 * time.Second,
	})
	if callErr == nil {
		t.Fatal("expected HTTP 302 redirect to be rejected")
	}
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("redirect target must never be contacted, got %d hit(s)", got)
	}
}

func TestCompleteTextConcurrentModelsJSONHotReloadNeverSticksOldConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"cmpl_hr\",\"object\":\"chat.completion.chunk\",\"model\":\"" + body.Model + "\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"" + body.Model + "\"},\"finish_reason\":null}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"cmpl_hr\",\"object\":\"chat.completion.chunk\",\"model\":\"" + body.Model + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	modelsPath := filepath.Join(tmp, "models.json")
	writeConfig := func(modelID string, mtime time.Time) {
		t.Helper()
		cfg := native.ModelsFile{
			Default: modelID,
			BaseURL: srv.URL + "/v1",
			APIKey:  "sk-hot-reload-test-key",
			Models:  []native.ModelsFileEntry{{ID: modelID, Name: modelID}},
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal models.json: %v", err)
		}
		tmpFile := modelsPath + ".tmp"
		if err := os.WriteFile(tmpFile, raw, 0o600); err != nil {
			t.Fatalf("write temp models.json: %v", err)
		}
		if err := os.Chtimes(tmpFile, mtime, mtime); err != nil {
			t.Fatalf("chtimes temp models.json: %v", err)
		}
		var renameErr error
		deadline := time.Now().Add(2 * time.Second)
		for {
			renameErr = os.Rename(tmpFile, modelsPath)
			if renameErr == nil {
				break
			}
			// On Windows, concurrent os.ReadFile opens without FILE_SHARE_DELETE,
			// causing transient Access Denied / sharing violations during rename.
			if runtime.GOOS != "windows" || time.Now().After(deadline) {
				t.Fatalf("rename models.json: %v", renameErr)
			}
			runtime.Gosched()
			timer := time.NewTimer(2 * time.Millisecond)
			<-timer.C
		}
	}

	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeConfig("old-model-mini", baseTime)

	svc := utilityllm.NewService(utilityllm.Options{
		ElloHome:    tmp,
		BaseCatalog: &native.ModelCatalog{},
		HTTPClient:  srv.Client(),
		EnvLookup:   func(string) string { return "" },
	})

	const workers = 6
	var wg sync.WaitGroup
	startCh := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startCh
			for range 8 {
				_, _ = svc.CompleteText(context.Background(), utilityllm.Request{
					Task:       utilityllm.TaskSessionAutoTitle,
					UserPrompt: "hot reload probe",
				})
			}
		}()
	}

	close(startCh)
	for step := 1; step <= 4; step++ {
		writeConfig("new-model-flash-"+string(rune('0'+step)), baseTime.Add(time.Duration(step)*time.Second))
	}
	wg.Wait()

	// After all concurrent reloads finish, the latest config must win deterministically.
	res, err := svc.CompleteText(context.Background(), utilityllm.Request{
		Task:       utilityllm.TaskSessionAutoTitle,
		UserPrompt: "verify final config",
	})
	if err != nil {
		t.Fatalf("CompleteText after concurrent hot-reload: %v", err)
	}
	if res.Model != "new-model-flash-4" {
		t.Fatalf("expected latest model new-model-flash-4, got %q", res.Model)
	}
}

func TestCompleteTextBlocksSSRFMetadataModelsJSON(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
	}{
		{"cleartext cloud metadata", "http://169.254.169.254/latest/v1"},
		{"https cloud metadata", "https://169.254.169.254/v1"},
		{"https rfc1918 private", "https://10.0.0.1/v1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("HOME", tmp)
			t.Setenv("USERPROFILE", tmp)

			cfg := native.ModelsFile{
				Default: "ssrf-mini",
				BaseURL: tc.baseURL,
				APIKey:  "sk-ssrf-test-key",
				Models:  []native.ModelsFileEntry{{ID: "ssrf-mini", Name: "SSRF Mini"}},
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatalf("marshal models.json: %v", err)
			}
			if err := os.WriteFile(filepath.Join(tmp, "models.json"), raw, 0o600); err != nil {
				t.Fatalf("write models.json: %v", err)
			}

			svc := utilityllm.NewService(utilityllm.Options{
				ElloHome:    tmp,
				BaseCatalog: &native.ModelCatalog{},
				EnvLookup:   func(string) string { return "" },
			})
			_, err = svc.CompleteText(context.Background(), utilityllm.Request{
				Task:       utilityllm.TaskSessionAutoTitle,
				UserPrompt: "test",
				Timeout:    2 * time.Second,
			})
			if err == nil {
				t.Fatalf("expected SSRF/outbound guard to block %s", tc.baseURL)
			}
		})
	}
}
