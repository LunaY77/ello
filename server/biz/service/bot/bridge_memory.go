package bot

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalMemorySearchItem represents a single topic match returned to internal agent runs.
type InternalMemorySearchItem struct {
	Topic       string `json:"topic"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Revision    string `json:"revision"`
	URI         string `json:"uri"`
	Scope       string `json:"scope"`
}

// InternalMemorySearchResult is returned by POST /internal/v1/memory/search.
type InternalMemorySearchResult struct {
	OK    bool                       `json:"ok"`
	Scope string                     `json:"scope"`
	Items []InternalMemorySearchItem `json:"items"`
}

// InternalMemoryReadData holds the strongly typed topic document returned by internal memory read.
type InternalMemoryReadData struct {
	Topic       string `json:"topic"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Body        string `json:"body"`
	Revision    string `json:"revision"`
	Maintenance string `json:"maintenance"`
	URI         string `json:"uri"`
	Scope       string `json:"scope"`
}

// InternalMemoryReadResult is returned by POST /internal/v1/memory/read.
type InternalMemoryReadResult struct {
	OK    bool                   `json:"ok"`
	Scope string                 `json:"scope"`
	Topic string                 `json:"topic"`
	Data  InternalMemoryReadData `json:"data"`
}

// InternalMemoryWriteData holds the strongly typed receipt returned by internal memory write.
type InternalMemoryWriteData struct {
	Topic    string `json:"topic"`
	Revision string `json:"revision"`
	URI      string `json:"uri"`
	Scope    string `json:"scope"`
}

// InternalMemoryWriteResult is returned by POST /internal/v1/memory/write.
type InternalMemoryWriteResult struct {
	OK    bool                    `json:"ok"`
	Scope string                  `json:"scope"`
	Topic string                  `json:"topic"`
	Data  InternalMemoryWriteData `json:"data"`
}

// ResolveInternalMemoryScope strictly enforces fail-closed scope resolution:
// "personal" is rejected (never downgraded), "project" requires an active
// projectID in the Run token scope, and "bot" (or empty) targets Bot memory.
func ResolveInternalMemoryScope(rawScope string, projectID *string) (scope, resolvedProjectID string, err error) {
	s := strings.TrimSpace(rawScope)
	if s == "" {
		s = "bot"
	}
	switch s {
	case "bot":
		return "bot", "", nil
	case "project":
		if projectID == nil || strings.TrimSpace(*projectID) == "" {
			return "", "", errno.InvalidRequest.WithMessage("Memory scope 'project' requires an active project_id in the run context.")
		}
		return "project", strings.TrimSpace(*projectID), nil
	case "personal":
		return "", "", errno.InvalidRequest.WithMessage("Memory scope 'personal' is not supported; use 'bot' or 'project'.")
	default:
		return "", "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Unsupported memory scope: %q", s))
	}
}

// InternalSearch searches topics visible to the calling Run in the requested scope.
func (s *MemoryService) InternalSearch(
	ctx context.Context,
	botID string,
	projectID *string,
	queryText string,
	limit int,
	rawScope string,
) (*InternalMemorySearchResult, error) {
	scope, pid, err := ResolveInternalMemoryScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	var items []MemoryTopicItem
	if scope == "project" {
		listing, lErr := s.ListProjectMemory(ctx, pid, "", 200, true)
		if lErr != nil {
			return nil, lErr
		}
		items = listing.Items
	} else {
		listing, lErr := s.ListBotMemory(ctx, botID, "", 200, true)
		if lErr != nil {
			return nil, lErr
		}
		items = listing.Items
	}
	needle := strings.ToLower(strings.TrimSpace(queryText))
	matches := make([]InternalMemorySearchItem, 0, min(len(items), limit))
	for _, it := range items {
		haystack := strings.ToLower(it.Name + " " + it.Description + " " + string(it.Type))
		if needle == "" || strings.Contains(haystack, needle) {
			matches = append(matches, InternalMemorySearchItem{
				Topic:       it.Name,
				Description: it.Description,
				Type:        string(it.Type),
				Revision:    it.Revision,
				URI:         it.URI,
				Scope:       scope,
			})
			if len(matches) >= limit {
				break
			}
		}
	}
	return &InternalMemorySearchResult{OK: true, Scope: scope, Items: matches}, nil
}

// InternalRead reads a full topic visible to the calling Run in the requested scope.
func (s *MemoryService) InternalRead(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, rawScope string,
) (*InternalMemoryReadResult, error) {
	scope, pid, err := ResolveInternalMemoryScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	var detail *MemoryTopicDetail
	if scope == "project" {
		detail, err = s.GetProjectTopic(ctx, pid, topic)
	} else {
		detail, err = s.GetBotTopic(ctx, botID, topic)
	}
	if err != nil {
		return nil, err
	}
	return &InternalMemoryReadResult{
		OK:    true,
		Scope: scope,
		Topic: topic,
		Data: InternalMemoryReadData{
			Topic:       detail.Name,
			Description: detail.Description,
			Type:        string(detail.Type),
			Body:        detail.Body,
			Revision:    detail.Revision,
			Maintenance: string(detail.Maintenance),
			URI:         detail.URI,
			Scope:       scope,
		},
	}, nil
}

// InternalWrite writes or updates a topic visible to the calling Run in the requested scope.
func (s *MemoryService) InternalWrite(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, content string,
	expectedRev *string,
	rawScope string,
) (*InternalMemoryWriteResult, error) {
	scope, pid, err := ResolveInternalMemoryScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	desc := extractMemoryDescription(content, topic)
	var detail *MemoryTopicDetail
	if scope == "project" {
		detail, err = s.PutProjectTopic(ctx, pid, topic, PutTopicInput{
			Description:      desc,
			Type:             MemoryTypeProject,
			Body:             content,
			ExpectedRevision: expectedRev,
		})
	} else {
		detail, err = s.PutBotTopic(ctx, botID, topic, PutTopicInput{
			Description:      desc,
			Type:             MemoryTypeReference,
			Body:             content,
			ExpectedRevision: expectedRev,
		})
	}
	if err != nil {
		return nil, err
	}
	return &InternalMemoryWriteResult{
		OK:    true,
		Scope: scope,
		Topic: topic,
		Data: InternalMemoryWriteData{
			Topic:    detail.Name,
			Revision: detail.Revision,
			URI:      detail.URI,
			Scope:    scope,
		},
	}, nil
}

func extractMemoryDescription(content, fallback string) string {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			runes := []rune(trimmed)
			if len(runes) > 110 {
				return string(runes[:110])
			}
			return trimmed
		}
	}
	return fallback
}
