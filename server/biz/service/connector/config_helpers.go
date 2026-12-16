package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func toRuntimeConfig(row *model.Connector) RuntimeConfig {
	var tm *TransportMode
	if row.TransportMode != nil && *row.TransportMode != "" {
		v := TransportMode(*row.TransportMode)
		tm = &v
	}
	return RuntimeConfig{
		ConnectorID:   row.ID,
		Kind:          row.Kind,
		Name:          row.Name,
		Enabled:       row.Enabled != 0,
		TransportMode: tm,
		Endpoint:      row.Endpoint,
		AppID:         row.AppID,
		SecretRef:     row.SecretRef,
		ConfigJSON:    json.RawMessage(row.ConfigJSON),
		DefaultBotID:  row.DefaultBotID,
	}
}

func requiresReload(before, after *model.Connector) bool {
	return !equalStrPtr(before.AppID, after.AppID) ||
		!equalStrPtr(before.SecretRef, after.SecretRef) ||
		!equalStrPtr(before.Endpoint, after.Endpoint) ||
		!equalStrPtr(before.TransportMode, after.TransportMode) ||
		!equalStrPtr(before.DefaultBotID, after.DefaultBotID) ||
		before.ConfigJSON != after.ConfigJSON
}

func equalStrPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func validateCreateInput(in CreateInput) error {
	if strings.TrimSpace(in.Kind) == "" {
		return errno.ConnectorInvalidConfig.WithMessage("Connector kind is required.")
	}
	if strings.TrimSpace(in.Name) == "" {
		return errno.ConnectorInvalidConfig.WithMessage("Connector name must not be blank.")
	}
	if in.TransportMode != nil && !IsValidTransportMode(*in.TransportMode) {
		return errno.ConnectorInvalidConfig.WithMessage(fmt.Sprintf("Unsupported transport_mode %q.", *in.TransportMode))
	}
	if in.AppSecret != nil && in.SecretRef != nil {
		return errno.ConnectorInvalidConfig.WithMessage("Provide either 'app_secret' or 'secret_ref', not both.")
	}
	if in.EncryptKey != nil && in.EncryptKeyRef != nil {
		return errno.ConnectorInvalidConfig.WithMessage("Provide either 'encrypt_key' or 'encrypt_key_ref', not both.")
	}
	return nil
}

func validateUpdateInput(in UpdateInput) error {
	if in.ExpectedRevision < 1 {
		return errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.HasName && (in.Name == nil || strings.TrimSpace(*in.Name) == "") {
		return errno.ConnectorInvalidConfig.WithMessage("Connector name must not be blank.")
	}
	if in.HasTransportMode && in.TransportMode != nil && !IsValidTransportMode(*in.TransportMode) {
		return errno.ConnectorInvalidConfig.WithMessage(fmt.Sprintf("Unsupported transport_mode %q.", *in.TransportMode))
	}
	if countTrue(in.AppSecret != nil, in.SecretRef != nil, in.ClearSecret) > 1 {
		return errno.ConnectorInvalidConfig.WithMessage("Specify at most one of 'app_secret', 'secret_ref', or 'clear_secret'.")
	}
	if countTrue(in.EncryptKey != nil, in.EncryptKeyRef != nil, in.ClearEncryptKey) > 1 {
		return errno.ConnectorInvalidConfig.WithMessage("Specify at most one of 'encrypt_key', 'encrypt_key_ref', or 'clear_encrypt_key'.")
	}
	return nil
}

func countTrue(flags ...bool) int {
	n := 0
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

func parseConfigMap(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return make(map[string]json.RawMessage), nil
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, errno.ConnectorInvalidConfig.WithMessage("Connector config must be a valid JSON object.")
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, errno.ConnectorInvalidConfig.WithMessage("Connector config must be a valid JSON object.")
	}
	if out == nil {
		out = make(map[string]json.RawMessage)
	}
	return out, nil
}

func marshalConfigMap(m map[string]json.RawMessage) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", errno.ConnectorInvalidConfig.WithMessage("Failed to serialize connector config.").WithCause(err)
	}
	return string(b), nil
}

func extractEncryptKeyRef(configJSON string) *string {
	m, err := parseConfigMap(json.RawMessage(configJSON))
	if err != nil {
		return nil
	}
	raw, ok := m[EncryptKeyRefField]
	if !ok {
		return nil
	}
	var ref string
	if err := json.Unmarshal(raw, &ref); err != nil || ref == "" {
		return nil
	}
	return &ref
}

func publicConfigJSON(configJSON string) json.RawMessage {
	m, err := parseConfigMap(json.RawMessage(configJSON))
	if err != nil {
		return json.RawMessage("{}")
	}
	delete(m, EncryptKeyRefField)
	if len(m) == 0 {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(b)
}

func mergeUpdatedConfig(existingJSON string, hasConfig bool, incoming json.RawMessage) (map[string]json.RawMessage, error) {
	oldMap, err := parseConfigMap(json.RawMessage(existingJSON))
	if err != nil {
		oldMap = make(map[string]json.RawMessage)
	}
	if !hasConfig {
		return oldMap, nil
	}
	if err := AssertConfigHasNoPlaintextSecrets(incoming); err != nil {
		return nil, err
	}
	merged, err := parseConfigMap(incoming)
	if err != nil {
		return nil, err
	}
	if encRaw, ok := oldMap[EncryptKeyRefField]; ok {
		merged[EncryptKeyRefField] = encRaw
	}
	return merged, nil
}

func applyEncryptKeyRef(cfg map[string]json.RawMessage, encRef *string) (string, error) {
	if encRef == nil || *encRef == "" {
		delete(cfg, EncryptKeyRefField)
	} else {
		raw, err := json.Marshal(*encRef)
		if err != nil {
			return "", err
		}
		cfg[EncryptKeyRefField] = raw
	}
	return marshalConfigMap(cfg)
}

func storeInitialSecret(ctx context.Context, store SecretStore, cid, slot string, plaintext, explicitRef *string) (string, error) {
	if plaintext != nil {
		return store.Put(ctx, cid+":"+slot, *plaintext)
	}
	if explicitRef != nil {
		return ValidateSecretRef(*explicitRef)
	}
	return "", nil
}

func resolveUpdatedSecret(
	ctx context.Context,
	store SecretStore,
	cid, slot string,
	currentRef, plaintext, explicitRef *string,
	clear bool,
) (newRef, oldToDelete *string, err error) {
	if clear {
		if store.SourceOf(currentRef) == SecretSourceVault {
			return nil, currentRef, nil
		}
		return nil, nil, nil
	}
	if plaintext != nil {
		ref, putErr := store.Put(ctx, cid+":"+slot, *plaintext)
		if putErr != nil {
			return nil, nil, putErr
		}
		if currentRef != nil && *currentRef != ref && store.SourceOf(currentRef) == SecretSourceVault {
			return &ref, currentRef, nil
		}
		return &ref, nil, nil
	}
	if explicitRef != nil {
		validated, valErr := ValidateSecretRef(*explicitRef)
		if valErr != nil {
			return nil, nil, valErr
		}
		if currentRef != nil && *currentRef != validated && store.SourceOf(currentRef) == SecretSourceVault {
			return &validated, currentRef, nil
		}
		return &validated, nil, nil
	}
	return currentRef, nil, nil
}

func cleanupSecretsOnCreateFailure(ctx context.Context, store SecretStore, refs ...*string) {
	for _, ref := range refs {
		if ref != nil {
			_, _ = store.Delete(ctx, ref)
		}
	}
}

func buildConnectorUpdateAssigns(
	tx *query.Query,
	in UpdateInput,
	secretRef *string,
	cfgJSON string,
	nextRev int64,
	now string,
) []field.AssignExpr {
	tbl := tx.Connector
	assigns := []field.AssignExpr{
		nullableStringAssign(tbl.SecretRef, secretRef),
		tbl.ConfigJSON.Value(cfgJSON),
		tbl.Revision.Value(nextRev),
		tbl.UpdatedAt.Value(now),
	}
	if in.HasName && in.Name != nil {
		assigns = append(assigns, tbl.Name.Value(strings.TrimSpace(*in.Name)))
	}
	if in.HasMark && in.Mark != nil {
		assigns = append(assigns, tbl.Mark.Value(strings.TrimSpace(*in.Mark)))
	}
	if in.HasEnabled && in.Enabled != nil {
		assigns = append(assigns, tbl.Enabled.Value(boolToInt64(*in.Enabled)))
	}
	if in.HasTransportMode {
		assigns = append(assigns, nullableStringAssign(tbl.TransportMode, transportModePtrToString(in.TransportMode)))
	}
	if in.HasEndpoint {
		assigns = append(assigns, nullableStringAssign(tbl.Endpoint, cleanOptionalStr(in.Endpoint)))
	}
	if in.HasAppID {
		assigns = append(assigns, nullableStringAssign(tbl.AppID, cleanOptionalStr(in.AppID)))
	}
	if in.HasDefaultBotID {
		assigns = append(assigns, nullableStringAssign(tbl.DefaultBotID, cleanOptionalStr(in.DefaultBotID)))
	}
	return assigns
}
