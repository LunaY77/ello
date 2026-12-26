package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxOutputBytes caps a single CLI stdout JSON payload at 16 KiB to protect
// Agent context windows against unbounded responses.
const MaxOutputBytes = 16 * 1024

// TruncateOptions controls boundary-safe 16 KiB output truncation and
// continuation hints.
type TruncateOptions struct {
	MaxBytes    int
	NextCursor  string
	NextCommand string
	Guidance    string
}

var (
	primaryCollectionKeys = []string{"items", "entries", "tasks", "terminals", "leases", "worktrees", "hits", "checks"}
	envelopeMetaKeys      = map[string]struct{}{
		"ok":             {},
		"next_cursor":    {},
		"has_more":       {},
		"total":          {},
		"total_matched":  {},
		"count":          {},
		"truncated":      {},
		"total_items":    {},
		"returned_items": {},
		"next_command":   {},
		"guidance":       {},
		"next_actions":   {},
		"item_id":        {},
		"artifacts_dir":  {},
		"scope":          {},
		"bot_id":         {},
		"project_id":     {},
		"session_id":     {},
		"worktree_id":    {},
		"log_dir":        {},
		"stream":         {},
		"files_scanned":  {},
		"corrupt_lines":  {},
		"warnings":       {},
	}
	preferredTextTruncateKeys = []string{
		"output",
		"tail_output",
		"content",
		"body",
		"output_summary",
		"unified_diff",
		"description",
		"prompt",
	}
)

// ParseFields validates and splits a comma-separated `--fields` specification
// (supporting dot-separated nested paths like `id,owner.name`).
func ParseFields(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		field := strings.TrimSpace(part)
		if field == "" {
			return nil, errors.New("--fields must not contain empty field names")
		}
		if err := validateFieldPath(field); err != nil {
			return nil, err
		}
		if _, dup := seen[field]; dup {
			continue
		}
		seen[field] = struct{}{}
		out = append(out, field)
	}
	return out, nil
}

func validateFieldPath(field string) error {
	if strings.Contains(field, "..") || strings.HasPrefix(field, ".") || strings.HasSuffix(field, ".") {
		return fmt.Errorf("invalid --fields path %q", field)
	}
	for i := range len(field) {
		b := field[i]
		if b < 0x20 || b == 0x7f || b == '?' || b == '#' || b == '%' || b == '/' || b == '\\' {
			return fmt.Errorf("invalid character in --fields path %q", field)
		}
	}
	return nil
}

// ProjectFields filters a JSON-encodable payload down to the requested field
// paths. On list envelopes (objects containing a primary array such as
// `items`, `tasks`, or `terminals`), item-level field paths are projected
// across each element while preserving envelope pagination metadata.
func ProjectFields(v any, fields []string) (any, error) {
	if len(fields) == 0 {
		return v, nil
	}
	norm, err := toGenericJSONValue(v)
	if err != nil {
		return nil, err
	}
	obj, ok := norm.(map[string]any)
	if !ok {
		return norm, nil
	}

	listKey := detectPrimaryCollectionKey(obj)
	if listKey != "" && shouldProjectCollectionElements(obj, listKey, fields) {
		elemFields := stripCollectionPrefix(fields, listKey)
		arr, _ := obj[listKey].([]any)
		projected := make([]any, 0, len(arr))
		for _, elem := range arr {
			if elemObj, isObj := elem.(map[string]any); isObj {
				projected = append(projected, projectObject(elemObj, elemFields))
			} else {
				projected = append(projected, elem)
			}
		}
		out := make(map[string]any, 8)
		for k, val := range obj {
			if _, isMeta := envelopeMetaKeys[k]; isMeta {
				out[k] = val
			}
		}
		for _, f := range fields {
			if f == listKey || strings.HasPrefix(f, listKey+".") {
				continue
			}
			segs := strings.Split(f, ".")
			if val, found := lookupPath(obj, segs); found {
				assignPath(out, segs, val)
			}
		}
		out[listKey] = projected
		return out, nil
	}

	projected := projectObject(obj, fields)
	if okVal, exists := obj["ok"]; exists {
		if _, hasOK := projected["ok"]; !hasOK {
			projected["ok"] = okVal
		}
	}
	return projected, nil
}

func detectPrimaryCollectionKey(obj map[string]any) string {
	for _, key := range primaryCollectionKeys {
		if _, ok := obj[key].([]any); ok {
			return key
		}
	}
	return ""
}

func shouldProjectCollectionElements(obj map[string]any, listKey string, fields []string) bool {
	prefix := listKey + "."
	arr, _ := obj[listKey].([]any)
	for _, f := range fields {
		if f == listKey || strings.HasPrefix(f, prefix) {
			return true
		}
		rootSeg := f
		if idx := strings.IndexByte(f, '.'); idx >= 0 {
			rootSeg = f[:idx]
		}
		if _, existsAtTop := obj[rootSeg]; !existsAtTop {
			return true
		}
		if collectionElementsHaveField(arr, f) {
			return true
		}
	}
	return false
}

func collectionElementsHaveField(arr []any, field string) bool {
	segs := strings.Split(field, ".")
	for _, elem := range arr {
		elemObj, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		if _, found := lookupPath(elemObj, segs); found {
			return true
		}
	}
	return false
}

func stripCollectionPrefix(fields []string, listKey string) []string {
	prefix := listKey + "."
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f == listKey {
			continue
		}
		out = append(out, strings.TrimPrefix(f, prefix))
	}
	return out
}

func projectObject(src map[string]any, fields []string) map[string]any {
	if len(fields) == 0 {
		return src
	}
	out := make(map[string]any, len(fields))
	for _, path := range fields {
		val, found := lookupPath(src, strings.Split(path, "."))
		if !found {
			continue
		}
		assignPath(out, strings.Split(path, "."), val)
	}
	return out
}

func lookupPath(cur any, segs []string) (any, bool) {
	if len(segs) == 0 {
		return cur, true
	}
	obj, ok := cur.(map[string]any)
	if !ok {
		return nil, false
	}
	next, exists := obj[segs[0]]
	if !exists {
		return nil, false
	}
	return lookupPath(next, segs[1:])
}

func assignPath(dst map[string]any, segs []string, val any) {
	if len(segs) == 0 {
		return
	}
	if len(segs) == 1 {
		dst[segs[0]] = val
		return
	}
	child, ok := dst[segs[0]].(map[string]any)
	if !ok {
		child = make(map[string]any)
		dst[segs[0]] = child
	}
	assignPath(child, segs[1:], val)
}

// TruncateToBudget guarantees that the compact JSON encoding of v fits within
// opts.MaxBytes (defaulting to MaxOutputBytes = 16 KiB). When truncation is
// required, it truncates cleanly on item or UTF-8 string boundaries and adds
// `"truncated": true` along with continuation metadata.
func TruncateToBudget(v any, opts TruncateOptions) (any, error) {
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MaxOutputBytes
	}
	raw, err := marshalCompact(v)
	if err != nil {
		return nil, err
	}
	if len(raw) <= maxBytes {
		return v, nil
	}

	norm, err := toGenericJSONValue(v)
	if err != nil {
		return nil, err
	}
	obj, ok := norm.(map[string]any)
	if !ok {
		return map[string]any{
			"ok":             true,
			"truncated":      true,
			"original_bytes": len(raw),
			"guidance":       defaultTruncationGuidance(opts),
		}, nil
	}

	origBytes := len(raw)
	if listKey := detectPrimaryCollectionKey(obj); listKey != "" {
		if arr, isArr := obj[listKey].([]any); isArr && len(arr) > 0 {
			return truncateCollectionObject(obj, listKey, arr, origBytes, maxBytes, opts)
		}
	}

	if truncated, ok := truncateTextObject(obj, origBytes, maxBytes, opts); ok {
		return truncated, nil
	}

	return truncateGenericObject(obj, origBytes, maxBytes, opts)
}

func truncateCollectionObject(
	obj map[string]any,
	listKey string,
	arr []any,
	origBytes, maxBytes int,
	opts TruncateOptions,
) (map[string]any, error) {
	applyTruncationMeta(obj, origBytes, opts)
	obj["total_items"] = len(arr)

	// Binary search for the largest prefix 0..k that fits within maxBytes.
	lo, hi, best := 0, len(arr), 0
	for lo <= hi {
		mid := (lo + hi) / 2
		obj[listKey] = arr[:mid]
		obj["returned_items"] = mid
		if mid < len(arr) {
			obj["has_more"] = true
		}
		b, err := marshalCompact(obj)
		if err != nil {
			return nil, err
		}
		if len(b) <= maxBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}

	if best > 0 {
		obj[listKey] = arr[:best]
		obj["returned_items"] = best
		obj["has_more"] = true
		return obj, nil
	}

	// Even a single item exceeds budget: try truncating strings inside arr[0].
	firstClone := cloneGenericValue(arr[0])
	if firstMap, ok := firstClone.(map[string]any); ok {
		shrinkStringsInMap(firstMap, maxBytes/2)
		obj[listKey] = []any{firstMap}
		obj["returned_items"] = 1
		obj["has_more"] = true
		if b, err := marshalCompact(obj); err == nil && len(b) <= maxBytes {
			return obj, nil
		}
	}

	obj[listKey] = []any{}
	obj["returned_items"] = 0
	obj["has_more"] = true
	if b, err := marshalCompact(obj); err == nil && len(b) <= maxBytes {
		return obj, nil
	}
	return minimalTruncatedEnvelope(origBytes, maxBytes, opts), nil
}

func truncateTextObject(obj map[string]any, origBytes, maxBytes int, opts TruncateOptions) (map[string]any, bool) {
	targetKey := findLargestTextKey(obj)
	if targetKey == "" {
		return nil, false
	}
	fullText, _ := obj[targetKey].(string)
	applyTruncationMeta(obj, origBytes, opts)

	// Keep duplicate mirrored output/tail_output keys synchronized if present.
	mirrorKey := ""
	switch targetKey {
	case "output":
		if _, ok := obj["tail_output"].(string); ok {
			mirrorKey = "tail_output"
		}
	case "tail_output":
		if _, ok := obj["output"].(string); ok {
			mirrorKey = "output"
		}
	}

	lo, hi := 0, len(fullText)
	best := 0
	for lo <= hi {
		mid := (lo + hi) / 2
		clipped := clipUTF8Safe(fullText, mid)
		obj[targetKey] = clipped
		if mirrorKey != "" {
			obj[mirrorKey] = clipped
		}
		obj["returned_bytes"] = len(clipped)
		b, err := marshalCompact(obj)
		if err != nil {
			return nil, false
		}
		if len(b) <= maxBytes {
			best = len(clipped)
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	finalClip := clipUTF8Safe(fullText, best)
	obj[targetKey] = finalClip
	if mirrorKey != "" {
		obj[mirrorKey] = finalClip
	}
	obj["returned_bytes"] = len(finalClip)
	if b, err := marshalCompact(obj); err == nil && len(b) <= maxBytes {
		return obj, true
	}
	return nil, false
}

func truncateGenericObject(obj map[string]any, origBytes, maxBytes int, opts TruncateOptions) (map[string]any, error) {
	applyTruncationMeta(obj, origBytes, opts)
	for limit := maxBytes / 2; limit >= 128; limit /= 2 {
		shrinkStringsInMap(obj, limit)
		if b, err := marshalCompact(obj); err == nil && len(b) <= maxBytes {
			return obj, nil
		}
	}
	// Drop non-essential largest keys in deterministic order until within budget.
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if _, keep := envelopeMetaKeys[k]; keep {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		bi, _ := marshalCompact(obj[keys[i]])
		bj, _ := marshalCompact(obj[keys[j]])
		if len(bi) != len(bj) {
			return len(bi) > len(bj)
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		delete(obj, k)
		if b, err := marshalCompact(obj); err == nil && len(b) <= maxBytes {
			return obj, nil
		}
	}
	return minimalTruncatedEnvelope(origBytes, maxBytes, opts), nil
}

func findLargestTextKey(obj map[string]any) string {
	for _, k := range preferredTextTruncateKeys {
		if s, ok := obj[k].(string); ok && len(s) > 256 {
			return k
		}
	}
	bestKey := ""
	bestLen := 256
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := obj[k].(string); ok && len(s) > bestLen {
			bestKey = k
			bestLen = len(s)
		}
	}
	return bestKey
}

func applyTruncationMeta(obj map[string]any, origBytes int, opts TruncateOptions) {
	obj["truncated"] = true
	obj["original_bytes"] = origBytes
	if opts.NextCursor != "" {
		if cur, ok := obj["next_cursor"].(string); !ok || strings.TrimSpace(cur) == "" {
			obj["next_cursor"] = opts.NextCursor
		}
	}
	if opts.NextCommand != "" {
		obj["next_command"] = opts.NextCommand
	}
	if _, exists := obj["guidance"]; !exists {
		obj["guidance"] = defaultTruncationGuidance(opts)
	}
}

func defaultTruncationGuidance(opts TruncateOptions) string {
	if strings.TrimSpace(opts.Guidance) != "" {
		return strings.TrimSpace(opts.Guidance)
	}
	if strings.TrimSpace(opts.NextCommand) != "" {
		return fmt.Sprintf("Output exceeded 16 KiB limit and was safely truncated. Narrow fields with --fields or continue with: %s", opts.NextCommand)
	}
	return "Output exceeded 16 KiB limit and was safely truncated. Pass --fields or a smaller --limit / --cursor to inspect remaining data."
}

func minimalTruncatedEnvelope(origBytes, maxBytes int, opts TruncateOptions) map[string]any {
	out := map[string]any{
		"ok":             true,
		"truncated":      true,
		"original_bytes": origBytes,
		"guidance":       clipUTF8Safe(defaultTruncationGuidance(opts), maxBytes/4),
	}
	if opts.NextCursor != "" {
		out["next_cursor"] = opts.NextCursor
	}
	if opts.NextCommand != "" {
		out["next_command"] = clipUTF8Safe(opts.NextCommand, maxBytes/4)
	}
	return out
}

func clipUTF8Safe(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	// Prefer a newline boundary within the final 10% when clipping multiline logs.
	if nl := strings.LastIndexByte(s[:end], '\n'); nl > 0 && end-nl <= maxBytes/10+64 {
		end = nl
	}
	return s[:end]
}

func shrinkStringsInMap(m map[string]any, maxStrBytes int) {
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			if len(tv) > maxStrBytes {
				m[k] = clipUTF8Safe(tv, maxStrBytes)
			}
		case map[string]any:
			shrinkStringsInMap(tv, maxStrBytes)
		case []any:
			for i, elem := range tv {
				if sub, ok := elem.(map[string]any); ok {
					shrinkStringsInMap(sub, maxStrBytes)
				} else if s, ok := elem.(string); ok && len(s) > maxStrBytes {
					tv[i] = clipUTF8Safe(s, maxStrBytes)
				}
			}
		}
	}
}

func cloneGenericValue(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return v
	}
	return out
}

func toGenericJSONValue(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
