package auth

import (
	"context"
	"fmt"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// EventsService handles incremental polling for GET /v1/events/changes.
type EventsService struct {
	store ChangeEventStore
}

// NewEventsService constructs an EventsService backed by store.
func NewEventsService(store ChangeEventStore) *EventsService {
	return &EventsService{store: store}
}

// ListChanges returns a page of incremental change events after cursor afterSeq.
func (s *EventsService) ListChanges(ctx context.Context, after int32, limit int32) (*authmodel.ChangeEventsResponse, error) {
	if after < 0 {
		return nil, errno.ValidationError.WithMessage("after must be >= 0.")
	}
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 500 {
		return nil, errno.ValidationError.WithMessage("limit must be between 1 and 500.")
	}
	if s.store == nil {
		return &authmodel.ChangeEventsResponse{
			Items:          []*authmodel.ChangeEventItem{},
			LatestSeq:      0,
			HasMore:        false,
			ResyncRequired: false,
		}, nil
	}

	records, earliest, latest, hasMore, err := s.store.ListChangesAfter(ctx, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list change events: %w", err)
	}
	resyncRequired := after > 0 && earliest != nil && *earliest > after+1

	items := make([]*authmodel.ChangeEventItem, 0, len(records))
	for _, r := range records {
		scope := r.Scope
		if scope == nil {
			scope = map[string]string{}
		}
		items = append(items, &authmodel.ChangeEventItem{
			Seq:       r.Seq,
			Entity:    r.Entity,
			Action:    r.Action,
			EntityId:  r.EntityID,
			Scope:     scope,
			Revision:  cloneInt32Ptr(r.Revision),
			Patch:     cloneStringMap(r.Patch),
			CreatedAt: r.CreatedAt,
		})
	}
	return &authmodel.ChangeEventsResponse{
		Items:          items,
		LatestSeq:      latest,
		HasMore:        hasMore,
		ResyncRequired: resyncRequired,
	}, nil
}
