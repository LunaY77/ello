package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// EventsService handles incremental polling for GET /v1/events/changes directly
// over SQLite WAL change_events.
type EventsService struct {
	db *dal.DBPair
}

// NewEventsService constructs an EventsService backed by db.
func NewEventsService(db *dal.DBPair) *EventsService {
	return &EventsService{db: db}
}

// ListChanges returns a consistent snapshot page of incremental change events
// after cursor afterSeq, including resync_required when retained history no
// longer covers afterSeq+1.
func (s *EventsService) ListChanges(ctx context.Context, after, limit int32) (*authmodel.ChangeEventsResponse, error) {
	if after < 0 {
		return nil, errno.ValidationError.WithMessage("after must be >= 0.")
	}
	if limit < 1 || limit > 500 {
		return nil, errno.ValidationError.WithMessage("limit must be between 1 and 500.")
	}
	if s.db == nil {
		return &authmodel.ChangeEventsResponse{
			Items: []*authmodel.ChangeEventItem{},
		}, nil
	}

	page, err := s.db.ChangeEvents().ListPage(ctx, int64(after), int(limit))
	if err != nil {
		return nil, fmt.Errorf("list change events: %w", err)
	}

	items := make([]*authmodel.ChangeEventItem, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, changeEventModelToItem(row))
	}
	return &authmodel.ChangeEventsResponse{
		Items:          items,
		LatestSeq:      int32(page.LatestSeq),
		HasMore:        page.HasMore,
		ResyncRequired: page.ResyncRequired,
	}, nil
}

func changeEventModelToItem(row *model.ChangeEvent) *authmodel.ChangeEventItem {
	var rev *int32
	if row.Revision != nil {
		v := int32(*row.Revision)
		rev = &v
	}
	patch := map[string]string{}
	if row.PatchJSON != nil && strings.TrimSpace(*row.PatchJSON) != "" {
		patch = decodeJSONStringMap(*row.PatchJSON)
	}
	return &authmodel.ChangeEventItem{
		Seq:       int32(row.Seq),
		Entity:    row.Entity,
		Action:    row.Action,
		EntityId:  row.EntityID,
		Scope:     decodeJSONStringMap(row.ScopeJSON),
		Revision:  rev,
		Patch:     patch,
		CreatedAt: row.CreatedAt,
	}
}

func decodeJSONStringMap(raw string) map[string]string {
	out := map[string]string{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return out
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		return out
	}
	for k, v := range fields {
		if string(v) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			out[k] = s
			continue
		}
		out[k] = string(v)
	}
	return out
}
