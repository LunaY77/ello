package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	mux.HandleFunc("POST /v1/memory/search", func(w http.ResponseWriter, r *http.Request) {
		var req PublicMemorySearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(PublicMemorySearchResponse{
			Ok:    true,
			Scope: "bot",
			Hits:  []PublicMemorySearchHit{{Path: "MEMORY.md", Snippet: req.Query, Score: 0.99}},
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

	listResp, err := client.ListBots(context.Background(), &ListBotsRequest{FolderId: "bf_1", Limit: Ptr(int32(10))})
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

	// 2. AF_UNIX socket test for unified /v1/ control-plane endpoint (keep path <= 96 bytes for sockaddr_un).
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
	memResp, err := udsClient.SearchPublicMemory(context.Background(), &PublicMemorySearchRequest{Query: "hertz", Limit: Ptr(int32(5))})
	if err != nil {
		t.Fatalf("SearchPublicMemory over UDS: %v", err)
	}
	if len(memResp.Hits) != 1 || memResp.Hits[0].Snippet != "hertz" {
		t.Fatalf("unexpected SearchPublicMemory response: %+v", memResp)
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

// TestGeneratedCLIClientRenameDeviceExcludesPathParamFromJSONBody verifies that
// RenameDevice sends device_id solely in the URL path and emits only {"name":...}
// in the JSON request body so strict DisallowUnknownFields() servers return 200
// instead of 422 VALIDATION_ERROR.
func TestGeneratedCLIClientRenameDeviceExcludesPathParamFromJSONBody(t *testing.T) {
	var seenPath string
	var seenRawBody string

	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /v1/devices/{device_id}", func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		seenRawBody = string(raw)

		// Mirror server/biz/handler/auth.Handler.RenameDevice strict decoding.
		var body struct {
			Name string `json:"name"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":      "VALIDATION_ERROR",
					"message":   err.Error(),
					"retryable": false,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(DeviceView{
			Id:   r.PathValue("device_id"),
			Name: body.Name,
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	tr, err := transport.NewClient(transport.Config{BaseURL: srv.URL, Token: "tok-admin"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client := NewClient(tr)

	resp, err := client.RenameDevice(context.Background(), &RenameDeviceRequest{
		DeviceId: "dev_01JTEST000000000000000001",
		Name:     "Pixel 9 Pro",
	})
	if err != nil {
		t.Fatalf("Client.RenameDevice failed (want 200): %v (rawBody=%s)", err, seenRawBody)
	}
	if seenPath != "/v1/devices/dev_01JTEST000000000000000001" {
		t.Fatalf("request path = %q, want /v1/devices/dev_01JTEST000000000000000001", seenPath)
	}
	if strings.Contains(seenRawBody, "device_id") {
		t.Fatalf("path param device_id leaked into JSON request body: %s", seenRawBody)
	}
	if resp.Id != "dev_01JTEST000000000000000001" || resp.Name != "Pixel 9 Pro" {
		t.Fatalf("unexpected DeviceView response: %+v", resp)
	}
}

func TestGeneratedCLIDTOsPreserveEmptySlicesAndZeroCounters(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/items", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
	})
	mux.HandleFunc("GET /v1/sessions/{sid}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + r.PathValue("sid") + `","session_kind":"home","bot_id":"bot_1","bot_name":"dev","harness_id":"claude","title":"Home","queued_count":0,"pending_inbox_count":0,"pending_ask_count":0,"work_item_count":0,"side_chats":[]}`))
	})
	mux.HandleFunc("GET /v1/worktrees/ps", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"total":0,"has_more":false}`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	tr, err := transport.NewClient(transport.Config{BaseURL: srv.URL, Token: "tok-admin"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client := NewClient(tr)

	itemsResp, err := client.ListWorkItems(context.Background(), &ListWorkItemsRequest{})
	if err != nil {
		t.Fatalf("ListWorkItems: %v", err)
	}
	rawItems, err := json.Marshal(itemsResp)
	if err != nil {
		t.Fatalf("marshal WorkItemListResponse: %v", err)
	}
	if !strings.Contains(string(rawItems), `"items":[]`) || !strings.Contains(string(rawItems), `"has_more":false`) {
		t.Fatalf("WorkItemListResponse lost empty slice or zero bool: %s", string(rawItems))
	}

	sessResp, err := client.GetSession(context.Background(), &GetSessionRequest{Sid: "sess_zero"})
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	rawSess, err := json.Marshal(sessResp)
	if err != nil {
		t.Fatalf("marshal SessionView: %v", err)
	}
	for _, want := range []string{`"queued_count":0`, `"pending_inbox_count":0`, `"pending_ask_count":0`, `"work_item_count":0`, `"side_chats":[]`} {
		if !strings.Contains(string(rawSess), want) {
			t.Fatalf("SessionView JSON missing %s: %s", want, string(rawSess))
		}
	}

	psResp, err := client.ListWorktreePs(context.Background(), &ListWorktreePsRequest{})
	if err != nil {
		t.Fatalf("ListWorktreePs: %v", err)
	}
	rawPS, err := json.Marshal(psResp)
	if err != nil {
		t.Fatalf("marshal WorktreePsResponse: %v", err)
	}
	for _, want := range []string{`"items":[]`, `"total":0`, `"has_more":false`} {
		if !strings.Contains(string(rawPS), want) {
			t.Fatalf("WorktreePsResponse JSON missing %s: %s", want, string(rawPS))
		}
	}

	progRaw, err := json.Marshal(&WorkItemProgressPayload{Percent: 0, Note: "init"})
	if err != nil {
		t.Fatalf("marshal WorkItemProgressPayload: %v", err)
	}
	if !strings.Contains(string(progRaw), `"percent":0`) {
		t.Fatalf("WorkItemProgressPayload dropped percent=0: %s", string(progRaw))
	}
}
