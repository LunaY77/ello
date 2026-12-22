package orchestrate

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	allowedSwarmSpawnItemKeys = map[string]struct{}{
		"to":                  {},
		"title":               {},
		"spec":                {},
		"worktree_id":         {},
		"worktree_mode":       {},
		"work_item_id":        {},
		"depends_on_task_ids": {},
		"verification_policy": {},
		"max_attempts":        {},
	}

	nonNullSwarmSpawnItemKeys = map[string]struct{}{
		"to":                  {},
		"title":               {},
		"spec":                {},
		"worktree_mode":       {},
		"depends_on_task_ids": {},
		"verification_policy": {},
		"max_attempts":        {},
	}
)

// validateStrictSwarmSpawnItems validates every element of the nested items
// array in POST /internal/v1/swarm/spawn: rejects null or non-object elements,
// rejects unknown or case-variant JSON keys, and rejects explicit JSON null on
// non-nullable item fields while allowing nullable fields (worktree_id, work_item_id).
func validateStrictSwarmSpawnItems(fields pack.FieldSet) error {
	rawItemsField, ok := fields["items"]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(rawItemsField)
	if bytes.Equal(trimmed, []byte("null")) {
		return errno.ValidationError.WithMessage(`Field "items" cannot be null.`).
			WithDetails(map[string]string{"field": "items"})
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		return errno.ValidationError.WithMessage(`Field "items" must be a JSON array.`).
			WithDetails(map[string]string{"field": "items"})
	}
	for i, rawItem := range rawItems {
		if err := validateSingleSwarmSpawnItem(i, rawItem); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleSwarmSpawnItem(idx int, rawItem json.RawMessage) error {
	trimmed := bytes.TrimSpace(rawItem)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a non-null JSON object.", idx)).
			WithDetails(map[string]string{"field": fmt.Sprintf("items[%d]", idx)})
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a JSON object.", idx)).
			WithDetails(map[string]string{"field": fmt.Sprintf("items[%d]", idx)})
	}
	for k, v := range obj {
		if _, allowed := allowedSwarmSpawnItemKeys[k]; !allowed {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q in items[%d]", k, idx)).
				WithDetails(map[string]string{"field": fmt.Sprintf("items[%d].%s", idx, k)})
		}
		if _, nonNull := nonNullSwarmSpawnItemKeys[k]; nonNull && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Field %q in items[%d] cannot be null.", k, idx)).
				WithDetails(map[string]string{"field": fmt.Sprintf("items[%d].%s", idx, k)})
		}
	}
	return nil
}
