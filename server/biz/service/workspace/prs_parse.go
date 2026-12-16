package workspace

import (
	"bytes"
	"encoding/json"
	"strings"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
)

type ghPRPayload struct {
	Number            int32               `json:"number"`
	Title             string              `json:"title"`
	State             string              `json:"state"`
	IsDraft           bool                `json:"isDraft"`
	URL               string              `json:"url"`
	HeadRefName       string              `json:"headRefName"`
	BaseRefName       string              `json:"baseRefName"`
	UpdatedAt         string              `json:"updatedAt"`
	StatusCheckRollup []ghStatusCheckItem `json:"statusCheckRollup"`
	Mergeable         json.RawMessage     `json:"mergeable"`
	ReviewThreads     json.RawMessage     `json:"reviewThreads"`
}

type ghStatusCheckItem struct {
	Name         string `json:"name"`
	Context      string `json:"context"`
	WorkflowName string `json:"workflowName"`
	DetailsURL   string `json:"detailsUrl"`
	TargetURL    string `json:"targetUrl"`
	Conclusion   string `json:"conclusion"`
	State        string `json:"state"`
	Status       string `json:"status"`
}

type ghReviewThreadNode struct {
	IsResolved bool `json:"isResolved"`
}

type ghReviewThreadConnection struct {
	Nodes []ghReviewThreadNode `json:"nodes"`
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseGHPRListOutput(stdout string) *wsmodel.PrListResult {
	rawOut := strings.TrimSpace(stdout)
	if rawOut == "" {
		rawOut = "[]"
	}
	var rawItems []ghPRPayload
	if err := json.Unmarshal([]byte(rawOut), &rawItems); err != nil {
		return unavailablePRResult("offline")
	}
	items := make([]*wsmodel.PrItem, 0, len(rawItems))
	for _, raw := range rawItems {
		if parsed := parseGHPRItem(raw); parsed != nil {
			items = append(items, parsed)
		}
	}
	return &wsmodel.PrListResult{
		Available: true,
		Items:     items,
		Cached:    false,
	}
}

func classifyGHError(stderr string) string {
	lower := strings.ToLower(stderr)
	authTokens := []string{
		"not logged into",
		"gh auth login",
		"authentication",
		"bad credentials",
		"no oauth token",
		"http 401",
		"http 403",
		"token",
		"unauthorized",
	}
	for _, tok := range authTokens {
		if strings.Contains(lower, tok) {
			return "gh_not_authenticated"
		}
	}
	unsupportedTokens := []string{
		"none of the git remotes",
		"not a git repository",
		"could not determine base repository",
		"unsupported",
		"no git remotes",
	}
	for _, tok := range unsupportedTokens {
		if strings.Contains(lower, tok) {
			return "unsupported_provider"
		}
	}
	return "offline"
}

func parseGHPRItem(raw ghPRPayload) *wsmodel.PrItem {
	if raw.Number < 1 || strings.TrimSpace(raw.URL) == "" {
		return nil
	}
	return &wsmodel.PrItem{
		Number:            raw.Number,
		Title:             raw.Title,
		Status:            normalizePRStatus(raw.State, raw.IsDraft),
		Url:               strings.TrimSpace(raw.URL),
		HeadBranch:        raw.HeadRefName,
		BaseBranch:        raw.BaseRefName,
		UpdatedAt:         NormalizeUTCISO(raw.UpdatedAt),
		Checks:            parseGHChecks(raw.StatusCheckRollup),
		Mergeable:         parseGHMergeable(raw.Mergeable),
		UnresolvedThreads: parseGHUnresolvedThreads(raw.ReviewThreads),
	}
}

func normalizePRStatus(state string, isDraft bool) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "MERGED":
		return "merged"
	case "CLOSED":
		return "closed"
	default:
		if isDraft {
			return "draft"
		}
		return "open"
	}
}

func parseGHChecks(list []ghStatusCheckItem) []*wsmodel.PrCheckItem {
	out := make([]*wsmodel.PrCheckItem, 0, len(list))
	for _, item := range list {
		name := firstNonBlank(item.Name, item.Context, item.WorkflowName)
		if name == "" {
			name = "check"
		}
		var urlPtr *string
		if u := firstNonBlank(item.DetailsURL, item.TargetURL); u != "" {
			urlPtr = &u
		}
		out = append(out, &wsmodel.PrCheckItem{
			Name:   name,
			Status: normalizeGHCheckStatus(item),
			Url:    urlPtr,
		})
	}
	return out
}

func normalizeGHCheckStatus(item ghStatusCheckItem) string {
	conclusion := strings.ToUpper(strings.TrimSpace(item.Conclusion))
	state := strings.ToUpper(strings.TrimSpace(item.State))
	status := strings.ToUpper(strings.TrimSpace(item.Status))

	terminal := conclusion
	if terminal == "" {
		terminal = state
	}
	switch terminal {
	case "SUCCESS", "PASS":
		return "passed"
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "FAIL":
		return "failed"
	case "SKIPPED":
		return "skipped"
	case "NEUTRAL", "STALE":
		return "neutral"
	case "CANCELLED":
		return "cancelled"
	default:
		if status == "COMPLETED" {
			return "passed"
		}
		return "pending"
	}
}

// parseGHMergeable normalizes GitHub's boolean or enum mergeable payload into
// "mergeable", "conflicted", or "unknown". JSON null and empty tokens explicitly
// map to "unknown" rather than decoding into bool false ("conflicted").
func parseGHMergeable(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "unknown"
	}
	switch trimmed[0] {
	case 't', 'f':
		var b bool
		if err := json.Unmarshal(trimmed, &b); err == nil {
			if b {
				return "mergeable"
			}
			return "conflicted"
		}
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			switch strings.ToUpper(strings.TrimSpace(s)) {
			case "MERGEABLE":
				return "mergeable"
			case "CONFLICTING", "DIRTY":
				return "conflicted"
			}
		}
	}
	return "unknown"
}

// parseGHUnresolvedThreads extracts the count of unresolved review threads from
// GitHub's GraphQL connection, flat node array, or numeric count payloads.
func parseGHUnresolvedThreads(raw json.RawMessage) int32 {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	switch trimmed[0] {
	case '[':
		var nodes []ghReviewThreadNode
		if err := json.Unmarshal(trimmed, &nodes); err == nil {
			return countUnresolvedThreadNodes(nodes)
		}
	case '{':
		var conn ghReviewThreadConnection
		if err := json.Unmarshal(trimmed, &conn); err == nil {
			return countUnresolvedThreadNodes(conn.Nodes)
		}
	default:
		var countFloat float64
		if err := json.Unmarshal(trimmed, &countFloat); err == nil && countFloat > 0 {
			return int32(countFloat)
		}
	}
	return 0
}

func countUnresolvedThreadNodes(nodes []ghReviewThreadNode) int32 {
	var count int32
	for _, node := range nodes {
		if !node.IsResolved {
			count++
		}
	}
	return count
}
