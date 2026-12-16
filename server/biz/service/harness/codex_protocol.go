package harness

import (
	"encoding/json"

	"github.com/LunaY77/ello/server/biz/service/permission"
)

// MinCodexVersion is the recommended minimum Codex CLI version.
const MinCodexVersion = "0.20.0"

// DefaultCodexCommands lists canonical Codex slash commands.
var DefaultCodexCommands = []SlashCommandSpec{
	{Name: "/compact", Description: "Compact active Codex thread context", Source: "provider"},
	{Name: "/diff", Description: "Inspect workspace git diff", Source: "provider"},
	{Name: "/review", Description: "Run Codex code review on changes", Source: "provider"},
	{Name: "/model", Description: "Switch Codex model", Source: "provider"},
}

// DefaultCodexModels lists default Codex models when live model/list is unavailable.
var DefaultCodexModels = []ModelCapabilitySchema{
	{
		ModelID:          "gpt-5.4",
		DisplayName:      "GPT-5.4",
		RoutingGroup:     strPtr("Codex"),
		ContextWindow:    400_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 2.5, "output": 10.0, "cache_read": 0.25},
		ProviderCommands: DefaultCodexCommands,
	},
	{
		ModelID:          "gpt-5.3-codex",
		DisplayName:      "GPT-5.3 Codex",
		RoutingGroup:     strPtr("Codex"),
		ContextWindow:    272_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 1.5, "output": 6.0, "cache_read": 0.15},
		ProviderCommands: DefaultCodexCommands,
	},
}

// CodexApprovalPolicy maps unified Ello permission modes to Codex app-server
// approvalPolicy and sandbox values.
func CodexApprovalPolicy(mode permission.Mode) (approvalPolicy, sandbox string) {
	switch mode {
	case permission.ModeAsk:
		return "untrusted", "workspace-write"
	case permission.ModeAcceptEdits:
		return "on-request", "workspace-write"
	case permission.ModeSmartAuto:
		return "on-failure", "workspace-write"
	case permission.ModeFullAccess:
		return "never", "danger-full-access"
	default:
		return "on-request", "workspace-write"
	}
}

type codexClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type codexInitializeParams struct {
	ClientInfo codexClientInfo `json:"clientInfo"`
}

type codexEmptyParams struct{}

type codexTextInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codexThreadResumeParams struct {
	ThreadID       string `json:"threadId"`
	CWD            string `json:"cwd"`
	ApprovalPolicy string `json:"approvalPolicy"`
	Sandbox        string `json:"sandbox"`
}

type codexThreadStartParams struct {
	CWD                   string `json:"cwd"`
	ApprovalPolicy        string `json:"approvalPolicy"`
	Sandbox               string `json:"sandbox"`
	Model                 string `json:"model,omitempty"`
	DeveloperInstructions string `json:"developerInstructions,omitempty"`
}

type codexTurnStartParams struct {
	ThreadID string           `json:"threadId"`
	Input    []codexTextInput `json:"input"`
	Model    string           `json:"model,omitempty"`
	Effort   string           `json:"effort,omitempty"`
}

type codexTurnSteerParams struct {
	ThreadID string           `json:"threadId"`
	TurnID   string           `json:"turnId"`
	Input    []codexTextInput `json:"input"`
}

type codexTurnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type codexNestedID struct {
	ID json.RawMessage `json:"id"`
}

type codexTurnStartResult struct {
	TurnID json.RawMessage `json:"turnId"`
	Turn   json.RawMessage `json:"turn"`
}

type codexThreadResult struct {
	ThreadID json.RawMessage `json:"threadId"`
	ID       json.RawMessage `json:"id"`
	Thread   json.RawMessage `json:"thread"`
}

func extractCodexThreadID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var res codexThreadResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	t1, _ := extractStrictJSONString(res.ThreadID)
	t2 := extractNestedJSONID(res.Thread)
	t3, _ := extractStrictJSONString(res.ID)
	return firstNonEmpty(t1, t2, t3)
}

func extractCodexTurnID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var res codexTurnStartResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	t1, _ := extractStrictJSONString(res.TurnID)
	t2 := extractNestedJSONID(res.Turn)
	return firstNonEmpty(t1, t2)
}

func extractNestedJSONID(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var nested codexNestedID
	if err := json.Unmarshal(raw, &nested); err != nil {
		return ""
	}
	id, _ := extractStrictJSONString(nested.ID)
	return id
}
