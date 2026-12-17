package github_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	gh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func openGHTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	pair, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })
	return pair
}

type stubRunner struct {
	runFn func(ctx context.Context, argv []string, env []string, timeout time.Duration) (gh.CommandResult, error)
}

func (r *stubRunner) Run(ctx context.Context, argv []string, env []string, timeout time.Duration) (gh.CommandResult, error) {
	return r.runFn(ctx, argv, env, timeout)
}

type rtFunc func(req *http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGitHubGraphQLAndGitPushGuards(t *testing.T) {
	t.Parallel()

	// POST /graphql without body or with mutation must fail closed.
	blockedGraphQL := []struct {
		path string
		body string
	}{
		{"/graphql", ""},
		{"/api/graphql", ""},
		{"/graphql", `{"query":"mutation { mergePullRequest(input:{pullRequestId:\"1\"}) { clientMutationId } }"}`},
		{"/api/graphql", `{"query":"mutation MergePR { deleteRepository(input:{repositoryId:\"1\"}) { clientMutationId } }"}`},
		{"/graphql", `mutation { updateBranchProtectionRule(input:{}) { clientMutationId } }`},
	}
	for _, tc := range blockedGraphQL {
		if err := gh.AssertGitHubHTTPOperationAllowedWithBody("POST", tc.path, false, []byte(tc.body)); !errors.Is(err, errno.GitHubForbiddenOperation) {
			t.Errorf("POST %s body=%q err=%v, want GitHubForbiddenOperation", tc.path, tc.body, err)
		}
	}

	// Read-only GraphQL queries (including string/comment mentioning "mutation") are allowed.
	allowedGraphQL := []string{
		`{"query":"query { viewer { login } }"}`,
		`{"query":"# mutation in comment\nquery { repository(owner:\"a\", name:\"mutation\") { id } }"}`,
		`{"query":"{ viewer { login } }"}`,
	}
	for _, body := range allowedGraphQL {
		if err := gh.AssertGitHubHTTPOperationAllowedWithBody("POST", "/graphql", false, []byte(body)); err != nil {
			t.Errorf("read-only GraphQL body=%q rejected: %v", body, err)
		}
	}

	// CLI guards must block GraphQL mutations, opaque file inputs (-F query=@... / --input),
	// and implicit/bulk/wildcard git push refspecs.
	blockedCLI := [][]string{
		{"gh", "api", "graphql", "-f", "query=mutation { mergePullRequest(input:{}) { clientMutationId } }"},
		{"gh", "api", "graphql", "-fquery=mutation { mergePullRequest(input:{}) { clientMutationId } }"},
		{"gh", "api", "graphql", "-F", "query=@{evil}.gql"},
		{"gh", "api", "graphql", "--field=query=@{evil}.gql"},
		{"gh", "api", "graphql", "-Fquery=@{evil}.gql"},
		{"gh", "api", "graphql", "-F", "query=@-"},
		{"gh", "api", "graphql", "--input", "/tmp/payload.json"},
		{"gh", "api", "-X", "POST", "/graphql"},
		{"gh", "api", "-X", "PATCH", "/repos/LunaY77/ello/git/refs/heads/feat/x", "-F", "force=@flag.txt"},
		{"git", "push"},
		{"git", "push", "origin"},
		{"git", "push", "--all", "origin"},
		{"git", "push", "--branches", "origin"},
		{"git", "push", "--mirror", "origin"},
		{"git", "push", "origin", "HEAD"},
		{"git", "push", "origin", "+HEAD"},
		{"git", "push", "origin", "@"},
		{"git", "push", "origin", "feat/x:HEAD"},
		{"git", "push", "origin", ":"},
		{"git", "push", "origin", "HEAD:"},
		{"git", "push", "origin", "refs/heads/*:refs/heads/*"},
		{"git", "push", "origin", "refs/heads/*"},
		{"git", "push", "origin", "feat/x:refs/heads/main"},
	}
	for _, argv := range blockedCLI {
		if err := gh.AssertGitHubCLIArgvAllowed(argv); !errors.Is(err, errno.GitHubForbiddenOperation) {
			t.Errorf("AssertGitHubCLIArgvAllowed(%v) = %v, want GitHubForbiddenOperation", argv, err)
		}
	}

	allowedCLI := [][]string{
		{"gh", "api", "graphql", "-f", "query=query { viewer { login } }"},
		{"gh", "api", "graphql", "-F", "query=query { viewer { login } }", "-F", "variables=@vars.json"},
		{"git", "push", "origin", "feat/safe-branch"},
		{"git", "push", "origin", "HEAD:feat/safe-branch"},
		{"git", "push", "origin", "HEAD:refs/heads/feat/safe-branch"},
	}
	for _, argv := range allowedCLI {
		if err := gh.AssertGitHubCLIArgvAllowed(argv); err != nil {
			t.Errorf("AssertGitHubCLIArgvAllowed(%v) = %v, want nil", argv, err)
		}
	}
}

func TestGitHubAdapterConnectFailsClosedAndWebhookRollsBackOnFailure(t *testing.T) {
	ctx := context.Background()
	db := openGHTestDB(t)
	vault, _ := core.NewAESGCMVault(db, []byte("gh-adapter-key"))
	store, _ := core.NewPluggableSecretStore(vault)

	// Missing gh binary returns ServiceUnavailable; Connect must fail closed instead of faking StateConnected.
	notFoundRunner := &stubRunner{
		runFn: func(_ context.Context, _ []string, _ []string, _ time.Duration) (gh.CommandResult, error) {
			return gh.CommandResult{}, exec.ErrNotFound
		},
	}
	authSvc := gh.NewGhAuthService(notFoundRunner, nil, db.Now)
	ghSvc := gh.NewGitHubService(db, authSvc, nil, nil)

	secretRef, _ := store.Put(ctx, "con_gh_rb:encrypt_key", "whsec_rollback_test")
	cfgBytes, _ := json.Marshal(map[string]string{
		core.EncryptKeyRefField: secretRef,
		"host":                  "github.com",
	})

	var failOnce atomic.Bool
	failOnce.Store(true)
	var delivered atomic.Int32
	adapter, err := gh.NewGitHubAdapter(core.RuntimeConfig{
		ConnectorID: "con_gh_rb",
		Kind:        gh.KindGitHub,
		Name:        "GitHub",
		Enabled:     true,
		ConfigJSON:  cfgBytes,
	}, store, ghSvc, func(_ context.Context, _ gh.NormalizedEvent) error {
		if failOnce.Swap(false) {
			return errors.New("downstream bus unavailable")
		}
		delivered.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("NewGitHubAdapter: %v", err)
	}

	// Connect must return ServiceUnavailable (missing gh) and set StateError.
	if err := adapter.Connect(ctx, core.RuntimeContext{ConnectorID: "con_gh_rb"}); !errors.Is(err, errno.ServiceUnavailable) {
		t.Fatalf("Connect with missing gh err = %v, want ServiceUnavailable", err)
	}
	if h := adapter.Health(ctx); h.State != core.StateError || h.Ready {
		t.Fatalf("Health after failed Connect = %+v, want StateError ready=false", h)
	}

	// Probe capabilities must not advertise unimplemented "polling".
	probe := adapter.Probe(ctx)
	if slices.Contains(probe.Capabilities, "polling") {
		t.Fatalf("Probe capabilities must not include polling: %v", probe.Capabilities)
	}

	// BuildStatus must default transport_mode to "webhook" (not "polling").
	status, err := ghSvc.BuildStatus(ctx, gh.StatusOptions{})
	if err != nil {
		t.Fatalf("BuildStatus: %v", err)
	}
	if status.TransportMode != "webhook" {
		t.Fatalf("BuildStatus TransportMode = %q, want webhook", status.TransportMode)
	}

	// Webhook failure must roll back LRU + SQLite idempotency so retry succeeds.
	body := []byte(`{"action":"closed","repository":{"full_name":"LunaY77/ello","html_url":"https://github.com/LunaY77/ello"},"sender":{"id":42,"login":"alice"},"pull_request":{"number":9,"title":"Rollback","body":"desc","html_url":"https://github.com/LunaY77/ello/pull/9","state":"closed","merged":true,"head":{"sha":"abc"},"base":{"ref":"dev"}}}`)
	sig := gh.ComputeGitHubSignature256("whsec_rollback_test", body)

	if _, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-rollback-1", sig, nil); err == nil || !strings.Contains(err.Error(), "downstream bus unavailable") {
		t.Fatalf("first HandleWebhook err = %v, want downstream bus unavailable", err)
	}
	resRetry, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-rollback-1", sig, nil)
	if err != nil || !resRetry.Accepted || resRetry.Duplicate || resRetry.EmittedCount != 1 {
		t.Fatalf("retry HandleWebhook = (%+v, %v), want accepted non-duplicate 1 event", resRetry, err)
	}
	resDup, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-rollback-1", sig, nil)
	if err != nil || !resDup.Accepted || !resDup.Duplicate || delivered.Load() != 1 {
		t.Fatalf("duplicate HandleWebhook = (%+v, %v, delivered=%d)", resDup, err, delivered.Load())
	}
}

func TestGitHubGHESMappingsPATViewPRAndBoundedETagCache(t *testing.T) {
	ctx := context.Background()
	db := openGHTestDB(t)
	now := db.NowISO()

	ghesRemote := "https://git.corp.example.com/team/app.git"
	otherRemote := "https://gitlab.example.org/team/other.git"
	boundRemote := "git@ghe.internal.local:infra/core.git"
	boundAccount := `{"host":"ghe.internal.local","user":"bot"}`
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, p := range []*model.Project{
			{ID: constants.MustNewPrefixedID(constants.PrefixProject), Name: "GHES", RootPath: "/tmp/ghes", RepoRemote: &ghesRemote, CreatedAt: now, UpdatedAt: now},
			{ID: constants.MustNewPrefixedID(constants.PrefixProject), Name: "BoundGHE", RootPath: "/tmp/bound-ghe", RepoRemote: &boundRemote, GHAccountJSON: &boundAccount, CreatedAt: now, UpdatedAt: now},
			{ID: constants.MustNewPrefixedID(constants.PrefixProject), Name: "GitLab", RootPath: "/tmp/gitlab", RepoRemote: &otherRemote, CreatedAt: now, UpdatedAt: now},
		} {
			if cErr := tx.Project.WithContext(ctx).Create(p); cErr != nil {
				return nil, cErr
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed projects: %v", err)
	}

	vault, _ := core.NewAESGCMVault(db, []byte("pat-key"))
	store, _ := core.NewPluggableSecretStore(vault)
	patRef, _ := store.Put(ctx, "gh:pat", "ghp_pat_token_42")

	var checkRateLimited atomic.Bool
	httpClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Authorization") != "Bearer ghp_pat_token_42" {
				return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
			}
			switch req.URL.Path {
			case "/repos/LunaY77/ello/pulls/55":
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"number":55,"title":"PAT PR","html_url":"https://github.com/LunaY77/ello/pull/55","state":"open","head":{"sha":"s55"},"base":{"ref":"dev"}}`)),
				}, nil
			case "/repos/LunaY77/ello/commits/s55/check-runs":
				if checkRateLimited.Load() {
					return &http.Response{
						StatusCode: 429,
						Header:     http.Header{"Retry-After": []string{"15"}},
						Body:       io.NopCloser(bytes.NewBufferString(`{}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"check_runs":[{"status":"completed","conclusion":"success"}]}`)),
				}, nil
			case "/repos/LunaY77/ello/pulls/55/reviews":
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`[]`)),
				}, nil
			default:
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
			}
		}),
	}
	ghSvc := gh.NewGitHubService(db, nil, gh.NewGitHubHTTPClient(httpClient, gh.NewGitHubRateLimitTracker(50, db.Now), nil), nil)

	// ListProjectRepoMappings includes explicit GHES host + project-bound host, excluding GitLab.
	mappings, err := ghSvc.ListProjectRepoMappings(ctx, "git.corp.example.com")
	if err != nil {
		t.Fatalf("ListProjectRepoMappings: %v", err)
	}
	if len(mappings) != 2 {
		t.Fatalf("mappings len = %d, want 2: %+v", len(mappings), mappings)
	}

	// ViewPRWithOptions works with PAT auth mode and propagates 429 on check-runs.
	prRes, err := ghSvc.ViewPRWithOptions(ctx, gh.ViewPROptions{
		Ref:       "LunaY77/ello#55",
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   store,
		SecretRef: &patRef,
	})
	if err != nil || prRes.Snapshot.Title != "PAT PR" || prRes.Snapshot.CIStatus != "passed" {
		t.Fatalf("ViewPRWithOptions(PAT) = (%+v, %v)", prRes, err)
	}

	checkRateLimited.Store(true)
	if _, err := ghSvc.ViewPRWithOptions(ctx, gh.ViewPROptions{
		Ref:         "LunaY77/ello#55",
		BypassCache: true,
		AuthMode:    gh.GitHubAuthPAT,
		Secrets:     store,
		SecretRef:   &patRef,
	}); !errors.Is(err, errno.GitHubRateLimited) {
		t.Fatalf("ViewPRWithOptions rate-limited check-runs err = %v, want GitHubRateLimited", err)
	}

	// BoundedETagCache enforces maxEntryBytes, maxTotalBytes, and key overwrite accounting.
	cache := gh.NewBoundedETagCache(10, 1024, 600)
	if cache.Put("too-big", `"e0"`, make([]byte, 601)) {
		t.Fatalf("expected Put > maxEntryBytes to return false")
	}
	if !cache.Put("k1", `"e1"`, make([]byte, 500)) {
		t.Fatalf("expected Put k1 to succeed")
	}
	if !cache.Put("k2", `"e2"`, make([]byte, 500)) {
		t.Fatalf("expected Put k2 to succeed")
	}
	// Overwriting k2 with 500 bytes must not evict k1 (total stays 1000 <= 1024).
	if !cache.Put("k2", `"e2b"`, make([]byte, 500)) {
		t.Fatalf("expected overwrite k2 to succeed")
	}
	if _, _, ok := cache.Get("k1"); !ok {
		t.Fatalf("expected k1 to survive k2 overwrite within byte cap")
	}
	// Adding k3 (500 bytes) must evict LRU entry (k2, since k1 was just touched by Get).
	if !cache.Put("k3", `"e3"`, make([]byte, 500)) {
		t.Fatalf("expected Put k3 to succeed")
	}
	if _, _, ok := cache.Get("k2"); ok {
		t.Fatalf("expected LRU k2 to be evicted when exceeding maxTotalBytes")
	}
	if _, _, ok := cache.Get("k1"); !ok {
		t.Fatalf("expected recently-used k1 to remain cached")
	}
}
