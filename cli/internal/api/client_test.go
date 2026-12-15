package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/cli/internal/transport"
)

func TestGeneratedCLIClientOverLoopbackAndUDS(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/bots", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("folder_id") != "bf_1" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"INVALID_REQUEST","message":"missing folder_id","retryable":false}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(ListBotsResponse{
			Items: []BotSummary{{Id: "bot_01", Name: "developer", Role: "fullstack", Revision: 1}},
			Page:  &PageMeta{HasMore: false, Total: 1},
		})
	})
	mux.HandleFunc("GET /v1/bots/{bot_id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("bot_id")
		if id == "missing" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"RESOURCE_NOT_FOUND","message":"bot not found","retryable":false}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(GetBotResponse{
			Bot: &BotSummary{Id: id, Name: "developer"},
		})
	})
	mux.HandleFunc("POST /internal/v1/memory/search", func(w http.ResponseWriter, r *http.Request) {
		var req MemorySearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(MemorySearchResponse{
			Hits: []MemoryHit{{Path: "MEMORY.md", Snippet: req.Query, Score: 0.99}},
		})
	})

	// 1. Loopback HTTP 127.0.0.1:0 test
	srv := httptest.NewServer(mux)
	defer srv.Close()

	tr, err := transport.NewClient(transport.Config{BaseURL: srv.URL, Token: "tok-1"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client := NewClient(tr)

	listResp, err := client.ListBots(context.Background(), &ListBotsRequest{FolderId: "bf_1", Limit: 10})
	if err != nil {
		t.Fatalf("ListBots: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Id != "bot_01" {
		t.Fatalf("unexpected ListBots response: %+v", listResp)
	}

	_, err = client.GetBot(context.Background(), &GetBotRequest{BotId: "missing"})
	var apiErr *transport.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "RESOURCE_NOT_FOUND" || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected structured RESOURCE_NOT_FOUND error, got: %v", err)
	}

	// 2. AF_UNIX socket test for internal bridge endpoint (keep path <= 96 bytes for sockaddr_un).
	var sockPath string
	for _, base := range []string{os.TempDir(), `C:\Windows\Temp`, "/tmp"} {
		dir, mkErr := os.MkdirTemp(base, "ea-")
		if mkErr != nil {
			continue
		}
		cand := filepath.Join(dir, "b.sock")
		if len(cand) <= 96 {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			sockPath = cand
			break
		}
		_ = os.RemoveAll(dir)
	}
	if sockPath == "" {
		sockPath = filepath.Join(t.TempDir(), "b.sock")
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %q failed: %v", sockPath, err)
	}
	defer func() {
		_ = ln.Close()
	}()
	udsSrv := &http.Server{Handler: mux}
	go func() {
		_ = udsSrv.Serve(ln)
	}()
	defer func() {
		_ = udsSrv.Close()
	}()

	udsTr, err := transport.NewClient(transport.Config{
		BaseURL: "unix://" + filepath.ToSlash(sockPath),
		Token:   "tok-uds",
	})
	if err != nil {
		t.Fatalf("NewClient UDS: %v", err)
	}
	udsClient := NewClient(udsTr)
	memResp, err := udsClient.SearchMemory(context.Background(), &MemorySearchRequest{Query: "hertz", Limit: 5})
	if err != nil {
		t.Fatalf("SearchMemory over UDS: %v", err)
	}
	if len(memResp.Hits) != 1 || memResp.Hits[0].Snippet != "hertz" {
		t.Fatalf("unexpected SearchMemory response: %+v", memResp)
	}
}

func TestGeneratedCLIClientRejectsUnsafePathParams(t *testing.T) {
	hitServer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitServer = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tr, err := transport.NewClient(transport.Config{BaseURL: srv.URL, Token: "tok-1"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client := NewClient(tr)

	cases := []struct {
		name string
		req  *GetBotRequest
	}{
		{name: "nil request", req: nil},
		{name: "empty bot_id", req: &GetBotRequest{BotId: ""}},
		{name: "dot bot_id", req: &GetBotRequest{BotId: "."}},
		{name: "dotdot bot_id", req: &GetBotRequest{BotId: ".."}},
		{name: "slash in bot_id", req: &GetBotRequest{BotId: "a/b"}},
		{name: "backslash in bot_id", req: &GetBotRequest{BotId: `a\b`}},
		{name: "query in bot_id", req: &GetBotRequest{BotId: "bot?admin=1"}},
		{name: "hash in bot_id", req: &GetBotRequest{BotId: "bot#frag"}},
		{name: "control char in bot_id", req: &GetBotRequest{BotId: "bot\r\n"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.GetBot(context.Background(), tc.req); err == nil {
				t.Fatalf("expected GetBot(%+v) to fail, got nil", tc.req)
			}
		})
	}
	if hitServer {
		t.Fatal("unsafe path parameter request reached HTTP server")
	}
}
