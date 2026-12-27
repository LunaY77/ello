package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/genai"

	"github.com/LunaY77/ello/server/pkg/agent"
)

func TestOpenAIProviderChatStreamingAndToolCallAccumulation(t *testing.T) {
	t.Parallel()
	const secretKey = "sk-test-secret-openai-999999999999"

	var gotAuth string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"kimi-k3","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"step 1"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"kimi-k3","choices":[{"index":0,"delta":{"content":"Hello "},"finish_reason":null}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"kimi-k3","choices":[{"index":0,"delta":{"content":"world"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"kimi-k3","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"file_path\":"}}]},"finish_reason":null}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"kimi-k3","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"kimi-k3","choices":[],"usage":{"prompt_tokens":120,"completion_tokens":45,"total_tokens":165,"prompt_tokens_details":{"cached_tokens":80}}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		APIKey:       secretKey,
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "kimi-k3",
		HTTPClient:   srv.Client(),
	})

	turn, err := CollectStreamWithRetry(
		context.Background(),
		p,
		agent.StreamRequest{
			Messages:       []agent.Message{agent.NewSystemMessage("be brief"), agent.NewUserMessage("hi")},
			PromptCacheKey: "sess_1",
		},
		DefaultRetryPolicy(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Bearer "+secretKey {
		t.Fatalf("expected bearer auth header, got %q", gotAuth)
	}
	if !strings.HasSuffix(gotPath, "/chat/completions") {
		t.Fatalf("unexpected request path %q", gotPath)
	}
	if turn.Message.Content != "Hello world" {
		t.Fatalf("expected text 'Hello world', got %q", turn.Message.Content)
	}
	if turn.Message.Reasoning != "step 1" {
		t.Fatalf("expected reasoning 'step 1', got %q", turn.Message.Reasoning)
	}
	if len(turn.Message.ToolCalls) != 1 || turn.Message.ToolCalls[0].ID != "call_1" || turn.Message.ToolCalls[0].Arguments != `{"file_path":"a.txt"}` {
		t.Fatalf("unexpected tool calls: %+v", turn.Message.ToolCalls)
	}
	if turn.Message.Usage == nil || turn.Message.Usage.InputTokens != 120 || turn.Message.Usage.CachedTokens != 80 {
		t.Fatalf("unexpected usage: %+v", turn.Message.Usage)
	}
	if turn.StopReason != agent.StopReasonToolUse {
		t.Fatalf("expected StopReasonToolUse, got %q", turn.StopReason)
	}
}

func TestOpenAIProviderResponsesStreaming(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := []struct {
			name string
			data string
		}{
			{"response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","delta":"thinking...","output_index":0}`},
			{"response.output_text.delta", `{"type":"response.output_text.delta","delta":"Resp OK","output_index":1}`},
			{"response.completed", `{"type":"response.completed","response":{"id":"resp_1","model":"gpt-5","usage":{"input_tokens":50,"output_tokens":10,"input_tokens_details":{"cached_tokens":20},"output_tokens_details":{"reasoning_tokens":4}}}}`},
		}
		for _, ev := range events {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data)
		}
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		APIKey:          "sk-resp-test-1234567890",
		BaseURL:         srv.URL + "/v1",
		DefaultModel:    "gpt-5",
		UseResponsesAPI: true,
		HTTPClient:      srv.Client(),
	})

	turn, err := CollectStreamWithRetry(
		context.Background(),
		p,
		agent.StreamRequest{Messages: []agent.Message{agent.NewUserMessage("ping")}},
		DefaultRetryPolicy(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if turn.Message.Content != "Resp OK" || turn.Message.Reasoning != "thinking..." {
		t.Fatalf("unexpected message: %+v", turn.Message)
	}
	if turn.Message.Usage == nil || turn.Message.Usage.ReasoningTokens != 4 || turn.Message.Usage.CachedTokens != 20 {
		t.Fatalf("unexpected usage: %+v", turn.Message.Usage)
	}
}

func TestAnthropicProviderStreamingThinkingToolUseAndCaching(t *testing.T) {
	t.Parallel()
	const secretKey = "sk-ant-api03-secret-token-12345678901234567890"
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		events := []struct {
			ev   string
			data string
		}{
			{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4","usage":{"input_tokens":200,"output_tokens":1,"cache_read_input_tokens":150,"cache_creation_input_tokens":30}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan A"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Done!"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":1}`},
			{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"glob","input":{}}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"pattern\":\"*.go\"}"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":2}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		for _, item := range events {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", item.ev, item.data)
		}
	}))
	defer srv.Close()

	p := NewAnthropicProvider(AnthropicConfig{
		APIKey:       secretKey,
		BaseURL:      srv.URL,
		DefaultModel: "claude-sonnet-4",
		HTTPClient:   srv.Client(),
	})

	turn, err := CollectStreamWithRetry(
		context.Background(),
		p,
		agent.StreamRequest{
			Messages:        []agent.Message{agent.NewSystemMessage("sys"), agent.NewUserMessage("go")},
			ReasoningEffort: "low",
			CacheControl:    &agent.CacheControl{Type: "ephemeral"},
			Tools: []agent.ToolDefinition{
				{Name: "glob", Description: "find files", Parameters: json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`)},
			},
		},
		DefaultRetryPolicy(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if turn.Message.Content != "Done!" || turn.Message.Reasoning != "plan A" {
		t.Fatalf("unexpected content/reasoning: %+v", turn.Message)
	}
	if len(turn.Message.ToolCalls) != 1 || turn.Message.ToolCalls[0].ID != "toolu_1" || turn.Message.ToolCalls[0].Arguments != `{"pattern":"*.go"}` {
		t.Fatalf("unexpected tool calls: %+v", turn.Message.ToolCalls)
	}
	if turn.Message.Usage == nil || turn.Message.Usage.CachedTokens != 150 || turn.Message.Usage.CacheWriteTokens != 30 || turn.Message.Usage.OutputTokens != 42 {
		t.Fatalf("unexpected usage: %+v", turn.Message.Usage)
	}
	if gotBody["cache_control"] == nil {
		t.Fatalf("expected cache_control in Anthropic request payload: %+v", gotBody)
	}
}

func TestGeminiProviderStreamingAndFunctionCall(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`{"responseId":"g_1","modelVersion":"gemini-2.5-pro","candidates":[{"content":{"role":"model","parts":[{"text":"deep thought","thought":true},{"text":"Answer: "}]}}]}`,
			`{"responseId":"g_1","modelVersion":"gemini-2.5-pro","candidates":[{"content":{"role":"model","parts":[{"text":"42"},{"functionCall":{"id":"fc_1","name":"read","args":{"file_path":"README.md"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":88,"candidatesTokenCount":19,"cachedContentTokenCount":40,"thoughtsTokenCount":12}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
		}
	}))
	defer srv.Close()

	p, err := NewGeminiProvider(context.Background(), GeminiConfig{
		APIKey:       "AIzaSyTestSecretKey12345678901234567",
		BaseURL:      srv.URL,
		DefaultModel: "gemini-2.5-pro",
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewGeminiProvider failed: %v", err)
	}

	turn, err := CollectStreamWithRetry(
		context.Background(),
		p,
		agent.StreamRequest{
			Messages:        []agent.Message{agent.NewSystemMessage("sys"), agent.NewUserMessage("solve")},
			ReasoningEffort: "medium",
			Tools: []agent.ToolDefinition{
				{Name: "read", Description: "read file", Parameters: json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"}}}`)},
			},
		},
		DefaultRetryPolicy(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if turn.Message.Reasoning != "deep thought" || turn.Message.Content != "Answer: 42" {
		t.Fatalf("unexpected gemini turn: %+v", turn.Message)
	}
	if len(turn.Message.ToolCalls) != 1 || turn.Message.ToolCalls[0].Name != "read" {
		t.Fatalf("unexpected gemini tool calls: %+v", turn.Message.ToolCalls)
	}
	if turn.Message.Usage == nil || turn.Message.Usage.InputTokens != 88 || turn.Message.Usage.CachedTokens != 40 || turn.Message.Usage.ReasoningTokens != 12 {
		t.Fatalf("unexpected gemini usage: %+v", turn.Message.Usage)
	}
}

func TestAPIKeyNeverLeaksInErrorsOrProfileSerialization(t *testing.T) {
	t.Parallel()
	const secret = "sk-proj-supersecretapikey1234567890abcdef"
	profile := ModelProfile{
		Name:     "prod",
		Vendor:   VendorOpenAI,
		APIModel: "gpt-5",
		BaseURL:  "https://api.openai.com/v1",
		APIKey:   secret,
	}
	if strings.Contains(profile.String(), secret) {
		t.Fatalf("ModelProfile.String leaked API key")
	}
	rawJSON, err := json.Marshal(profile)
	if err != nil {
		t.Fatalf("marshal profile: %v", err)
	}
	if strings.Contains(string(rawJSON), secret) {
		t.Fatalf("ModelProfile JSON leaked API key: %s", rawJSON)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"Incorrect API key provided: %s"}}`, secret)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		APIKey:       secret,
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "gpt-5",
		HTTPClient:   srv.Client(),
	})
	_, err = CollectStreamWithRetry(
		context.Background(),
		p,
		agent.StreamRequest{Messages: []agent.Message{agent.NewUserMessage("hi")}},
		RetryPolicy{RequestMaxRetries: 0},
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("expected auth error")
	}
	if !agent.IsKind(err, agent.ErrKindAuth) {
		t.Fatalf("expected ErrKindAuth, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked API key: %v", err)
	}
}

func TestRetryBackoffWithSynctestVirtualClock(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sp := NewScriptedProvider(
			ScriptTurn{Err: &agent.RuntimeError{Kind: agent.ErrKindRateLimited, StatusCode: 429, Retryable: true, Message: "rate limited"}},
			ScriptTurn{Err: &agent.RuntimeError{Kind: agent.ErrKindProvider, StatusCode: 503, Retryable: true, Message: "unavailable"}},
			ScriptTurn{Deltas: []agent.StreamDelta{{TextDelta: "recovered", Done: true}}},
		)

		policy := RetryPolicy{
			RequestMaxRetries: 3,
			StreamMaxRetries:  1,
			BaseDelay:         1 * time.Second,
			MaxDelay:          10 * time.Second,
			JitterFn:          func() float64 { return 1.0 },
		}

		var retries []RetryEvent
		start := time.Now()
		turn, err := CollectStreamWithRetry(
			context.Background(),
			sp,
			agent.StreamRequest{Messages: []agent.Message{agent.NewUserMessage("retry me")}},
			policy,
			nil,
			func(ev RetryEvent) { retries = append(retries, ev) },
		)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("expected retry recovery, got %v", err)
		}
		if turn.Message.Content != "recovered" {
			t.Fatalf("expected 'recovered', got %q", turn.Message.Content)
		}
		if len(retries) != 2 {
			t.Fatalf("expected 2 retries, got %d", len(retries))
		}
		if retries[0].Delay != 1*time.Second || retries[1].Delay != 2*time.Second {
			t.Fatalf("unexpected retry delays: %+v", retries)
		}
		if elapsed != 3*time.Second {
			t.Fatalf("expected exact 3s virtual elapsed time, got %v", elapsed)
		}
	})
}

func TestMapResolverAndContextOverflowClassification(t *testing.T) {
	t.Parallel()
	resolver := NewMapResolver(
		map[string]ModelProfile{
			"fast": {
				Name:     "fast",
				Vendor:   VendorOpenAI,
				APIModel: "kimi-k3",
				BaseURL:  "https://api.example.com/v1",
				APIKey:   "sk-dummy-1234567890",
			},
		},
		map[string]string{"default": "fast"},
	)
	resolved, err := resolver.Resolve(context.Background(), "default")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if resolved.Profile.APIModel != "kimi-k3" || resolved.Provider == nil {
		t.Fatalf("unexpected resolved model: %+v", resolved)
	}
	if !IsContextOverflow(http.StatusBadRequest, "This model's maximum context length is 128000 tokens") {
		t.Fatal("expected context overflow detection")
	}
	if IsRetryable(&agent.RuntimeError{Kind: agent.ErrKindContextOverflow, StatusCode: 400, Message: "prompt is too long"}) {
		t.Fatal("context overflow must never be retryable")
	}
}

func TestAnthropicAndGeminiCoalesceParallelToolResultsAndAdjacentUsers(t *testing.T) {
	t.Parallel()
	msgs := []agent.Message{
		agent.NewUserMessage("[Compaction Checkpoint] summary"),
		agent.NewUserMessage("run parallel tools"),
		agent.NewAssistantMessage("",
			agent.ToolCall{ID: "tu_1", Name: "read", Arguments: `{"file_path":"a.go"}`},
			agent.ToolCall{ID: "tu_2", Name: "read", Arguments: `{"file_path":"b.go"}`},
			agent.ToolCall{ID: "tu_3", Name: "glob", Arguments: `{"pattern":"*.go"}`},
		),
		agent.NewToolMessage("tu_1", "read", "content A", agent.OutcomeSuccess, nil),
		agent.NewToolMessage("tu_2", "read", "content B", agent.OutcomeSuccess, nil),
		agent.NewToolMessage("tu_3", "glob", "a.go\nb.go", agent.OutcomeSuccess, nil),
	}

	// Anthropic: expect exactly 3 messages: [user(2 text blocks), assistant(3 tool_use), user(3 tool_result)].
	_, antMsgs := mapAnthropicMessages(msgs, nil)
	antRaw, err := json.Marshal(antMsgs)
	if err != nil {
		t.Fatalf("marshal anthropic messages: %v", err)
	}
	var antDecoded []struct {
		Role    string           `json:"role"`
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(antRaw, &antDecoded); err != nil {
		t.Fatalf("unmarshal anthropic messages: %v", err)
	}
	if len(antDecoded) != 3 {
		t.Fatalf("expected 3 coalesced Anthropic messages, got %d: %s", len(antDecoded), antRaw)
	}
	for i := 1; i < len(antDecoded); i++ {
		if antDecoded[i].Role == antDecoded[i-1].Role {
			t.Fatalf("Anthropic emitted consecutive same-role messages at %d: %q", i, antDecoded[i].Role)
		}
	}
	if len(antDecoded[0].Content) != 2 {
		t.Fatalf("expected 2 coalesced user blocks in msg[0], got %d", len(antDecoded[0].Content))
	}
	if len(antDecoded[2].Content) != 3 {
		t.Fatalf("expected 3 coalesced tool_result blocks in msg[2], got %d", len(antDecoded[2].Content))
	}
	for i, blk := range antDecoded[2].Content {
		if blk["type"] != "tool_result" {
			t.Fatalf("expected tool_result at block[%d], got %+v", i, blk)
		}
	}

	// Gemini: expect exactly 3 Contents: [user(2 text), model(3 functionCall), user(3 functionResponse)].
	gemContents, _ := buildGeminiRequest(agent.StreamRequest{Messages: msgs})
	if len(gemContents) != 3 {
		t.Fatalf("expected 3 coalesced Gemini contents, got %d", len(gemContents))
	}
	for i := 1; i < len(gemContents); i++ {
		if gemContents[i].Role == gemContents[i-1].Role {
			t.Fatalf("Gemini emitted consecutive same-role contents at %d: %q", i, gemContents[i].Role)
		}
	}
	if len(gemContents[0].Parts) != 2 {
		t.Fatalf("expected 2 coalesced user parts in content[0], got %d", len(gemContents[0].Parts))
	}
	if len(gemContents[2].Parts) != 3 {
		t.Fatalf("expected 3 coalesced functionResponse parts in content[2], got %d", len(gemContents[2].Parts))
	}
	for i, part := range gemContents[2].Parts {
		if part.FunctionResponse == nil {
			t.Fatalf("expected FunctionResponse at part[%d], got %+v", i, part)
		}
	}
}

func TestAnthropicThinkingBudgetStrictlyLessThanMaxTokens(t *testing.T) {
	t.Parallel()
	efforts := []string{"none", "low", "medium", "high"}
	maxes := []int{512, 1024, 2048, 4096, 8192}
	for _, maxTok := range maxes {
		for _, effort := range efforts {
			budget := thinkingBudgetTokens(effort, maxTok)
			if maxTok <= 1024 || effort == "none" {
				if budget != 0 {
					t.Fatalf("maxTokens=%d effort=%q: expected budget=0, got %d", maxTok, effort, budget)
				}
				continue
			}
			if budget < 1024 || budget >= maxTok {
				t.Fatalf("maxTokens=%d effort=%q: invalid thinking budget %d (must be in [1024, %d))", maxTok, effort, budget, maxTok)
			}
		}
	}
	// Verify serialized Anthropic payload omits thinking when maxTokens <= 1024.
	params := buildAnthropicParams("claude-sonnet-4", 4096, agent.StreamRequest{
		MaxOutputTokens: 1024,
		ReasoningEffort: "low",
		Messages:        []agent.Message{agent.NewUserMessage("hi")},
	})
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if strings.Contains(string(raw), `"thinking"`) {
		t.Fatalf("expected thinking omitted when max_tokens=1024, got %s", raw)
	}
}

func TestOpenAIResponsesFieldsAndFailedErrorSSEEvents(t *testing.T) {
	t.Parallel()
	temp := 0.3
	topP := 0.9
	params := buildOpenAIResponsesParams("gpt-5", agent.StreamRequest{
		Messages:        []agent.Message{agent.NewUserMessage("hello")},
		MaxOutputTokens: 2048,
		Temperature:     &temp,
		TopP:            &topP,
		ReasoningEffort: "high",
		ToolChoice:      "required",
		Tools: []agent.ToolDefinition{
			{
				Name:        "read",
				Description: "Read a workspace file",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"}}}`),
			},
		},
	})
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal responses params: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["temperature"] != 0.3 || payload["top_p"] != 0.9 {
		t.Fatalf("missing temperature/top_p in Responses payload: %s", raw)
	}
	if payload["tool_choice"] != "required" {
		t.Fatalf("missing tool_choice in Responses payload: %s", raw)
	}
	reasoning, _ := payload["reasoning"].(map[string]any)
	if reasoning["effort"] != "high" {
		t.Fatalf("missing reasoning.effort in Responses payload: %s", raw)
	}
	toolsList, _ := payload["tools"].([]any)
	if len(toolsList) != 1 {
		t.Fatalf("expected 1 tool, got %s", raw)
	}
	tool0, _ := toolsList[0].(map[string]any)
	if tool0["description"] != "Read a workspace file" {
		t.Fatalf("missing tool description in Responses payload: %s", raw)
	}

	// Verify both response.failed and error SSE events return sanitized errors (never err=nil).
	const secretKey = "sk-responses-secret-probe-999999"
	cases := []struct {
		name      string
		sse       string
		wantKind  agent.ErrorKind
		retryable bool
	}{
		{
			name:      "response.failed",
			sse:       fmt.Sprintf("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_f\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream boom with %s\"}}}\n\n", secretKey),
			wantKind:  agent.ErrKindProvider,
			retryable: true,
		},
		{
			name:      "error",
			sse:       fmt.Sprintf("event: error\ndata: {\"type\":\"error\",\"code\":\"rate_limit_exceeded\",\"message\":\"quota hit for %s\"}\n\n", secretKey),
			wantKind:  agent.ErrKindRateLimited,
			retryable: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, tc.sse)
			}))
			defer srv.Close()

			p := NewOpenAIProvider(OpenAIConfig{
				APIKey:          secretKey,
				BaseURL:         srv.URL + "/v1",
				DefaultModel:    "gpt-5",
				UseResponsesAPI: true,
				HTTPClient:      srv.Client(),
			})
			_, err := CollectStreamWithRetry(
				context.Background(),
				p,
				agent.StreamRequest{Messages: []agent.Message{agent.NewUserMessage("ping")}},
				RetryPolicy{RequestMaxRetries: 0, StreamMaxRetries: 0},
				nil,
				nil,
			)
			if err == nil {
				t.Fatalf("%s: expected structured error, got nil", tc.name)
			}
			if !agent.IsKind(err, tc.wantKind) {
				t.Fatalf("%s: expected kind %s, got %v", tc.name, tc.wantKind, err)
			}
			if strings.Contains(err.Error(), secretKey) {
				t.Fatalf("%s: leaked secret in error: %v", tc.name, err)
			}
			var re *agent.RuntimeError
			if !errors.As(err, &re) || re.Retryable != tc.retryable {
				t.Fatalf("%s: unexpected retryable flag: %+v", tc.name, err)
			}
		})
	}
}

func TestClassifyErrorWrappedRuntimeErrorScrubsAndClearsCause(t *testing.T) {
	t.Parallel()
	const secret = "sk-secret-probe-999"
	raw := &agent.RuntimeError{
		Kind:  agent.ErrKindProvider,
		Cause: errors.New("raw upstream error with " + secret),
	}
	classified := ClassifyError(raw, secret)
	if strings.Contains(classified.Error(), secret) {
		t.Fatalf("ClassifyError leaked secret in Error(): %v", classified.Error())
	}
	if errors.Unwrap(classified) != nil {
		t.Fatalf("ClassifyError retained unsanitized Cause: %v", errors.Unwrap(classified))
	}
	if !strings.Contains(classified.Message, "[REDACTED]") {
		t.Fatalf("expected redacted placeholder in Message, got %q", classified.Message)
	}
}

func TestMultimodalImagePartsAcrossAllProviders(t *testing.T) {
	t.Parallel()
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x01}
	imgPart := agent.ContentPart{Type: agent.PartTypeImage, MediaType: "image/png", Data: pngBytes}
	userImgMsg := agent.Message{
		Role:    agent.RoleUser,
		Content: "inspect this screenshot",
		Parts:   []agent.ContentPart{imgPart},
	}
	toolImgMsg := agent.Message{
		Role:       agent.RoleTool,
		ToolCallID: "call_img_1",
		ToolName:   "read",
		Content:    "Image shot.png (image/png, 10 bytes)",
		Parts: []agent.ContentPart{
			{Type: agent.PartTypeText, Text: "Image shot.png (image/png, 10 bytes)"},
			imgPart,
		},
		Outcome: agent.OutcomeSuccess,
	}
	history := []agent.Message{
		userImgMsg,
		agent.NewAssistantMessage("", agent.ToolCall{ID: "call_img_1", Name: "read", Arguments: `{"file_path":"shot.png"}`}),
		toolImgMsg,
	}

	// 1. Anthropic
	_, antMsgs := mapAnthropicMessages(history, nil)
	antRaw, err := json.Marshal(antMsgs)
	if err != nil {
		t.Fatalf("marshal anthropic messages: %v", err)
	}
	if !strings.Contains(string(antRaw), `"type":"image"`) || !strings.Contains(string(antRaw), `"media_type":"image/png"`) {
		t.Fatalf("Anthropic payload missing multimodal image block: %s", antRaw)
	}

	// 2. Gemini
	gemContents, _ := buildGeminiRequest(agent.StreamRequest{Messages: history})
	if len(gemContents) != 3 {
		t.Fatalf("expected 3 Gemini contents, got %d", len(gemContents))
	}
	hasUserInline := false
	for _, p := range gemContents[0].Parts {
		if p.InlineData != nil && p.InlineData.MIMEType == "image/png" {
			hasUserInline = true
		}
	}
	if !hasUserInline {
		t.Fatalf("Gemini user content missing InlineData image: %+v", gemContents[0].Parts)
	}
	var toolResp *genai.FunctionResponse
	for _, p := range gemContents[2].Parts {
		if p.FunctionResponse != nil {
			toolResp = p.FunctionResponse
		}
	}
	if toolResp == nil || len(toolResp.Parts) != 1 || toolResp.Parts[0].InlineData == nil {
		t.Fatalf("Gemini FunctionResponse missing multimodal image part: %+v", toolResp)
	}

	// 3. OpenAI Chat Completions
	chatMsgs := mapOpenAIChatMessages(history)
	chatRaw, err := json.Marshal(chatMsgs)
	if err != nil {
		t.Fatalf("marshal openai chat messages: %v", err)
	}
	if !strings.Contains(string(chatRaw), `"type":"image_url"`) || !strings.Contains(string(chatRaw), `data:image/png;base64,`) {
		t.Fatalf("OpenAI Chat payload missing multimodal image_url: %s", chatRaw)
	}

	// 4. OpenAI Responses API
	respParams := buildOpenAIResponsesParams("gpt-5", agent.StreamRequest{Messages: history})
	respRaw, err := json.Marshal(respParams)
	if err != nil {
		t.Fatalf("marshal openai responses params: %v", err)
	}
	if !strings.Contains(string(respRaw), `"type":"input_image"`) || !strings.Contains(string(respRaw), `data:image/png;base64,`) {
		t.Fatalf("OpenAI Responses payload missing input_image: %s", respRaw)
	}
}

func TestProviderPayloadByteDeterminismAcross20Iterations(t *testing.T) {
	t.Parallel()

	tools := []agent.ToolDefinition{
		{
			Name:        "memory_search",
			Description: "Search memory",
			Parameters: json.RawMessage(`{
				"additionalProperties": false,
				"required": ["query"],
				"type": "object",
				"properties": {
					"scope": {"type": "string", "enum": ["bot", "project"]},
					"query": {"type": "string", "minLength": 1},
					"limit": {"type": "integer", "minimum": 1, "maximum": 50},
					"include_archive": {"type": "boolean"}
				}
			}`),
		},
		{
			Name:        "edit",
			Description: "Edit file",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"replace_all": {"type": "boolean"},
					"new_string": {"type": "string"},
					"old_string": {"type": "string"},
					"file_path": {"type": "string"}
				},
				"required": ["file_path", "old_string", "new_string"],
				"additionalProperties": false
			}`),
		},
	}
	msgs := []agent.Message{
		agent.NewSystemMessage("Frozen host system prompt prefix."),
		agent.NewUserMessage("Inspect memory."),
		agent.NewAssistantMessage("", agent.ToolCall{
			ID:        "call_det_1",
			Name:      "memory_search",
			Arguments: `{"query":"sqlite","scope":"bot","limit":5}`,
		}),
		agent.NewToolMessage("call_det_1", "memory_search", "1 match", agent.OutcomeSuccess, nil),
		agent.NewUserMessage("[Ello memory update]\n<<<\nAdded:\n- fact\n>>>\n\nNext question"),
	}
	req := agent.StreamRequest{
		Model:           "claude-sonnet-4-5",
		Messages:        msgs,
		Tools:           tools,
		MaxOutputTokens: 4096,
		ReasoningEffort: "medium",
		CacheControl:    &agent.CacheControl{Type: "ephemeral"},
		ExtraHeaders: map[string]string{
			"X-Zeta":  "3",
			"X-Alpha": "1",
			"X-Mid":   "2",
		},
	}

	var (
		refAnt    string
		refChat   string
		refResp   string
		refGemini string
		refHdrs   string
	)
	for iter := range 20 {
		antBytes, err := json.Marshal(buildAnthropicParams(req.Model, 4096, req))
		if err != nil {
			t.Fatalf("iter %d marshal anthropic: %v", iter, err)
		}
		chatBytes, err := json.Marshal(buildOpenAIChatParams("gpt-5", req))
		if err != nil {
			t.Fatalf("iter %d marshal openai chat: %v", iter, err)
		}
		respBytes, err := json.Marshal(buildOpenAIResponsesParams("gpt-5", req))
		if err != nil {
			t.Fatalf("iter %d marshal openai responses: %v", iter, err)
		}
		gemContents, gemCfg := buildGeminiRequest(req)
		gemBytes, err := json.Marshal(struct {
			Contents []*genai.Content             `json:"contents"`
			Config   *genai.GenerateContentConfig `json:"config"`
		}{Contents: gemContents, Config: gemCfg})
		if err != nil {
			t.Fatalf("iter %d marshal gemini: %v", iter, err)
		}
		hdrKeys := strings.Join(sortedHeaderKeys(req.ExtraHeaders), ",")

		if iter == 0 {
			refAnt = string(antBytes)
			refChat = string(chatBytes)
			refResp = string(respBytes)
			refGemini = string(gemBytes)
			refHdrs = hdrKeys
			if !strings.Contains(refAnt, `"cache_control":{"type":"ephemeral"}`) {
				t.Fatalf("expected ephemeral cache_control in Anthropic payload: %s", refAnt)
			}
			continue
		}
		if string(antBytes) != refAnt {
			t.Fatalf("Anthropic payload drifted at iter %d:\ngot:  %s\nwant: %s", iter, antBytes, refAnt)
		}
		if string(chatBytes) != refChat {
			t.Fatalf("OpenAI Chat payload drifted at iter %d:\ngot:  %s\nwant: %s", iter, chatBytes, refChat)
		}
		if string(respBytes) != refResp {
			t.Fatalf("OpenAI Responses payload drifted at iter %d:\ngot:  %s\nwant: %s", iter, respBytes, refResp)
		}
		if string(gemBytes) != refGemini {
			t.Fatalf("Gemini payload drifted at iter %d:\ngot:  %s\nwant: %s", iter, gemBytes, refGemini)
		}
		if hdrKeys != refHdrs || hdrKeys != "X-Alpha,X-Mid,X-Zeta" {
			t.Fatalf("Header key order drifted at iter %d: %q", iter, hdrKeys)
		}
	}
}
