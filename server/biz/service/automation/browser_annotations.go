package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// PageAnnotationView is the read-only projection of a Design Mode page annotation.
type PageAnnotationView struct {
	ID           string          `json:"id"`
	SessionID    string          `json:"session_id"`
	BrowserTabID *string         `json:"browser_tab_id"`
	Intent       string          `json:"intent"`
	Priority     string          `json:"priority"`
	Payload      json.RawMessage `json:"payload"`
	Status       string          `json:"status"`
	Revision     int64           `json:"revision"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
}

// CreateAnnotationInput captures validated inputs for creating a page annotation.
type CreateAnnotationInput struct {
	SessionID    string
	BrowserTabID *string
	Intent       string
	Priority     string
	Payload      json.RawMessage
}

// UpdateAnnotationInput captures partial updates for a page annotation with
// optimistic concurrency revision checks.
type UpdateAnnotationInput struct {
	ExpectedRevision  int64
	Intent            *string
	Priority          *string
	Payload           json.RawMessage
	Status            *string
	BrowserTabID      *string
	ClearBrowserTabID bool
}

type designOutboxScope struct {
	SessionID string `json:"session_id"`
}

type designOutboxPatch struct {
	BrowserTabID *string `json:"browser_tab_id,omitempty"`
	Intent       string  `json:"intent,omitempty"`
	Status       string  `json:"status,omitempty"`
}

// CreateAnnotation validates payload anchor fields, persists a page_annotations
// row with atomic design Outbox emission, and broadcasts design.annotations_changed.
func (s *BrowserService) CreateAnnotation(ctx context.Context, in CreateAnnotationInput) (PageAnnotationView, error) {
	if strings.TrimSpace(in.SessionID) == "" {
		return PageAnnotationView{}, errno.ValidationError.WithMessage("session_id must not be empty.")
	}
	if in.BrowserTabID != nil && strings.TrimSpace(*in.BrowserTabID) != "" {
		validTabID, err := ValidateBrowserTabID(*in.BrowserTabID)
		if err != nil {
			return PageAnnotationView{}, err
		}
		in.BrowserTabID = &validTabID
	}
	if err := validateAnnotationPayload(in.Payload); err != nil {
		return PageAnnotationView{}, err
	}
	intent := strings.TrimSpace(in.Intent)
	if intent == "" {
		intent = "change"
	}
	priority := strings.TrimSpace(in.Priority)
	if priority == "" {
		priority = "normal"
	}

	aid, err := constants.NewPrefixedID(constants.PrefixPageAnnotation)
	if err != nil {
		return PageAnnotationView{}, fmt.Errorf("generate page annotation id: %w", err)
	}
	now := s.db.NowISO()
	rev := int64(1)
	row := &model.PageAnnotation{
		ID:           aid,
		SessionID:    strings.TrimSpace(in.SessionID),
		BrowserTabID: cloneStrPtr(in.BrowserTabID),
		Intent:       intent,
		Priority:     priority,
		PayloadJSON:  string(in.Payload),
		Status:       "draft",
		Revision:     rev,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.PageAnnotation.WithContext(ctx).Create(row); cErr != nil {
			return nil, cErr
		}
		return []dal.OutboxEvent{{
			Entity:   "design",
			Action:   dal.ChangeActionCreated,
			EntityID: aid,
			Scope:    designOutboxScope{SessionID: row.SessionID},
			Revision: &rev,
			Patch:    designOutboxPatch{BrowserTabID: row.BrowserTabID, Intent: intent, Status: "draft"},
		}}, nil
	})
	if err != nil {
		return PageAnnotationView{}, err
	}
	view := annotationRowToView(row)
	s.broadcastAnnotationChanged(ctx, dal.ChangeActionCreated, view)
	return view, nil
}

// UpdateAnnotation updates a page annotation with optimistic revision locking,
// GORM Gen UpdateSimple + col.Null() for nullable browser_tab_id, and broadcasts
// design.annotations_changed.
func (s *BrowserService) UpdateAnnotation(ctx context.Context, annotationID string, in UpdateAnnotationInput) (PageAnnotationView, error) {
	if err := prepareUpdateAnnotationInput(&in); err != nil {
		return PageAnnotationView{}, err
	}
	updated, err := s.updateAnnotationTx(ctx, annotationID, in)
	if err != nil {
		return PageAnnotationView{}, err
	}
	view := annotationRowToView(updated)
	s.broadcastAnnotationChanged(ctx, dal.ChangeActionUpdated, view)
	return view, nil
}

func prepareUpdateAnnotationInput(in *UpdateAnnotationInput) error {
	if len(in.Payload) > 0 {
		if err := validateAnnotationPayload(in.Payload); err != nil {
			return err
		}
	}
	if in.BrowserTabID != nil && strings.TrimSpace(*in.BrowserTabID) != "" {
		validTabID, err := ValidateBrowserTabID(*in.BrowserTabID)
		if err != nil {
			return err
		}
		in.BrowserTabID = &validTabID
	}
	return nil
}

func (s *BrowserService) updateAnnotationTx(ctx context.Context, annotationID string, in UpdateAnnotationInput) (*model.PageAnnotation, error) {
	now := s.db.NowISO()
	var updated *model.PageAnnotation
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, gErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).First()
		if gErr != nil {
			if errors.Is(gErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Page annotation %q was not found.", annotationID))
			}
			return nil, gErr
		}
		if existing.Revision != in.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Page annotation %q revision mismatch.", annotationID))
		}
		nextRev := existing.Revision + 1
		assigns := buildAnnotationUpdateAssigns(tx, in, nextRev, now)
		res, uErr := tx.PageAnnotation.WithContext(ctx).
			Where(tx.PageAnnotation.ID.Eq(annotationID), tx.PageAnnotation.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, uErr
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent update on page annotation %q.", annotationID))
		}
		reloaded, rErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).First()
		if rErr != nil {
			return nil, rErr
		}
		updated = reloaded
		return []dal.OutboxEvent{{
			Entity:   "design",
			Action:   dal.ChangeActionUpdated,
			EntityID: annotationID,
			Scope:    designOutboxScope{SessionID: reloaded.SessionID},
			Revision: &reloaded.Revision,
			Patch:    designOutboxPatch{BrowserTabID: reloaded.BrowserTabID, Intent: reloaded.Intent, Status: reloaded.Status},
		}}, nil
	})
	return updated, err
}

func buildAnnotationUpdateAssigns(tx *query.Query, in UpdateAnnotationInput, nextRev int64, now string) []field.AssignExpr {
	assigns := make([]field.AssignExpr, 0, 7)
	assigns = append(assigns, tx.PageAnnotation.Revision.Value(nextRev), tx.PageAnnotation.UpdatedAt.Value(now))
	if in.Intent != nil {
		assigns = append(assigns, tx.PageAnnotation.Intent.Value(*in.Intent))
	}
	if in.Priority != nil {
		assigns = append(assigns, tx.PageAnnotation.Priority.Value(*in.Priority))
	}
	if len(in.Payload) > 0 {
		assigns = append(assigns, tx.PageAnnotation.PayloadJSON.Value(string(in.Payload)))
	}
	if in.Status != nil {
		assigns = append(assigns, tx.PageAnnotation.Status.Value(*in.Status))
	}
	if in.ClearBrowserTabID {
		assigns = append(assigns, tx.PageAnnotation.BrowserTabID.Null())
	} else if in.BrowserTabID != nil {
		assigns = append(assigns, tx.PageAnnotation.BrowserTabID.Value(*in.BrowserTabID))
	}
	return assigns
}

// DeleteAnnotation deletes a page annotation, emits design Outbox, and
// broadcasts design.annotations_changed.
func (s *BrowserService) DeleteAnnotation(ctx context.Context, annotationID string) error {
	var removed *model.PageAnnotation
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, gErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).First()
		if gErr != nil {
			if errors.Is(gErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Page annotation %q was not found.", annotationID))
			}
			return nil, gErr
		}
		removed = existing
		if _, dErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).Delete(); dErr != nil {
			return nil, dErr
		}
		return []dal.OutboxEvent{{
			Entity:   "design",
			Action:   dal.ChangeActionDeleted,
			EntityID: annotationID,
			Scope:    designOutboxScope{SessionID: existing.SessionID},
		}}, nil
	})
	if err != nil {
		return err
	}
	s.broadcastAnnotationChanged(ctx, dal.ChangeActionDeleted, annotationRowToView(removed))
	return nil
}

func (s *BrowserService) broadcastAnnotationChanged(ctx context.Context, op string, view PageAnnotationView) {
	if s.realtime == nil {
		return
	}
	s.realtime.PublishDesignAnnotationsChanged(ctx, op, DesignAnnotationsChangedEvent{
		AnnotationID: view.ID,
		SessionID:    view.SessionID,
		BrowserTabID: cloneStrPtr(view.BrowserTabID),
		Intent:       view.Intent,
		Priority:     view.Priority,
		Status:       view.Status,
		Revision:     view.Revision,
	})
}

func validateAnnotationPayload(raw json.RawMessage) error {
	if len(raw) == 0 || !json.Valid(raw) {
		return errno.ValidationError.WithMessage("Page annotation payload must be a valid JSON object.")
	}
	if err := RejectBrowserPageIDJSON(raw); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errno.ValidationError.WithMessage("Page annotation payload must be a JSON object.")
	}
	anchor, ok := fields["anchor"]
	if !ok || len(anchor) == 0 || anchor[0] != '{' {
		return errno.ValidationError.WithMessage("Page annotation payload requires an 'anchor' JSON object.")
	}
	return nil
}

func annotationRowToView(row *model.PageAnnotation) PageAnnotationView {
	return PageAnnotationView{
		ID:           row.ID,
		SessionID:    row.SessionID,
		BrowserTabID: cloneStrPtr(row.BrowserTabID),
		Intent:       row.Intent,
		Priority:     row.Priority,
		Payload:      json.RawMessage(row.PayloadJSON),
		Status:       row.Status,
		Revision:     row.Revision,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}
