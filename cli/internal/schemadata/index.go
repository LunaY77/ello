package schemadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	defaultMaxRefDepth = 5
	schemaRefPrefix    = "#/components/schemas/"
)

// ErrSchemaNotFound is returned when `ello schema <query>` matches neither any
// public OpenAPI operation nor any component schema definition.
var ErrSchemaNotFound = errors.New("no matching OpenAPI endpoint or schema found")

var (
	indexOnce   sync.Once
	cachedIndex *Index
	cachedErr   error

	pathParamBraceRe = regexp.MustCompile(`\{([^}]+)\}`)
	pathParamColonRe = regexp.MustCompile(`:([A-Za-z0-9_]+)`)
)

// OperationSummary describes one public /v1/ route in the compact overview list.
type OperationSummary struct {
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	OperationID string   `json:"operation_id"`
	Tags        []string `json:"tags"`
	Summary     string   `json:"summary"`
}

// ParameterDetail describes a single path, query, or header parameter.
type ParameterDetail struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required"`
	Description string `json:"description,omitempty"`
	Schema      any    `json:"schema,omitempty"`
}

// BodyDetail describes a JSON request body schema with bounded $ref resolution.
type BodyDetail struct {
	ContentType string `json:"content_type"`
	Required    bool   `json:"required"`
	Schema      any    `json:"schema"`
}

// ResponseDetail describes the primary 2xx response schema of an operation.
type ResponseDetail struct {
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
	Schema      any    `json:"schema,omitempty"`
}

// OperationDetail is the full offline specification of a matched public route.
type OperationDetail struct {
	Method      string            `json:"method"`
	Path        string            `json:"path"`
	OperationID string            `json:"operation_id"`
	Tags        []string          `json:"tags"`
	Summary     string            `json:"summary"`
	Description string            `json:"description,omitempty"`
	Parameters  []ParameterDetail `json:"parameters"`
	RequestBody *BodyDetail       `json:"request_body,omitempty"`
	Response    *ResponseDetail   `json:"response,omitempty"`
	Example     string            `json:"example"`
}

// SchemaDetail is a cycle-safe, bounded-depth view of a component schema.
type SchemaDetail struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Schema      any    `json:"schema"`
}

// ListResult holds the paginated overview output for `ello schema`.
type ListResult struct {
	OK              bool               `json:"ok"`
	OpenAPI         string             `json:"openapi"`
	TotalOperations int                `json:"total_operations"`
	Tags            []string           `json:"tags"`
	Items           []OperationSummary `json:"items"`
	Count           int                `json:"count"`
	HasMore         bool               `json:"has_more"`
	NextCursor      string             `json:"next_cursor,omitempty"`
}

// QueryResult holds matched endpoints and/or schemas for `ello schema <query>`.
type QueryResult struct {
	OK         bool              `json:"ok"`
	Query      string            `json:"query"`
	TotalItems int               `json:"total_items"`
	Items      []OperationDetail `json:"items"`
	Schemas    []SchemaDetail    `json:"schemas,omitempty"`
	Count      int               `json:"count"`
	HasMore    bool              `json:"has_more"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type rawOperation struct {
	method      string
	path        string
	normPath    string
	operationID string
	tags        []string
	summary     string
	description string
	raw         map[string]any
}

// Index is an offline parsed representation of the embedded public OpenAPI spec.
type Index struct {
	version     string
	operations  []rawOperation
	schemas     map[string]map[string]any
	schemaNames []string
	tags        []string
}

// LoadIndex parses and caches the embedded compressed OpenAPI specification.
func LoadIndex() (*Index, error) {
	indexOnce.Do(func() {
		raw, err := RawJSON()
		if err != nil {
			cachedErr = err
			return
		}
		cachedIndex, cachedErr = ParseIndex(raw)
	})
	if cachedErr != nil {
		return nil, cachedErr
	}
	return cachedIndex, nil
}

// ParseIndex builds a searchable offline Index from raw OpenAPI 3.x JSON bytes.
func ParseIndex(raw []byte) (*Index, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse openapi json: %w", err)
	}
	version, _ := doc["openapi"].(string)
	if !strings.HasPrefix(version, "3.") {
		return nil, fmt.Errorf("unsupported openapi version %q", version)
	}

	schemas := make(map[string]map[string]any)
	var schemaNames []string
	if comps, ok := doc["components"].(map[string]any); ok {
		if rawSchemas, ok := comps["schemas"].(map[string]any); ok {
			schemaNames = make([]string, 0, len(rawSchemas))
			for name, val := range rawSchemas {
				if sm, ok := val.(map[string]any); ok {
					schemas[name] = sm
					schemaNames = append(schemaNames, name)
				}
			}
			sort.Strings(schemaNames)
		}
	}

	paths, _ := doc["paths"].(map[string]any)
	tagSet := make(map[string]struct{})
	ops := make([]rawOperation, 0, len(paths))
	for routePath, rawMethods := range paths {
		methodMap, ok := rawMethods.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOp := range methodMap {
			upper := strings.ToUpper(strings.TrimSpace(method))
			if !isOpenAPIHTTPMethod(upper) {
				continue
			}
			opMap, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			tags := extractStringSlice(opMap["tags"])
			if len(tags) == 0 {
				if derived := deriveTagFromPath(routePath); derived != "" {
					tags = []string{derived}
				}
			}
			for _, t := range tags {
				tagSet[t] = struct{}{}
			}
			opID, _ := opMap["operationId"].(string)
			summary, _ := opMap["summary"].(string)
			desc, _ := opMap["description"].(string)
			ops = append(ops, rawOperation{
				method:      upper,
				path:        routePath,
				normPath:    normalizePathPattern(routePath),
				operationID: opID,
				tags:        tags,
				summary:     strings.TrimSpace(summary),
				description: strings.TrimSpace(desc),
				raw:         opMap,
			})
		}
	}

	sort.Slice(ops, func(i, j int) bool {
		if ops[i].path != ops[j].path {
			return ops[i].path < ops[j].path
		}
		return httpMethodRank(ops[i].method) < httpMethodRank(ops[j].method)
	})

	tags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		tags = append(tags, t)
	}
	sort.Strings(tags)

	return &Index{
		version:     version,
		operations:  ops,
		schemas:     schemas,
		schemaNames: schemaNames,
		tags:        tags,
	}, nil
}

// List returns a paginated compact overview of public /v1/ operations.
func (idx *Index) List(tag, cursor string, limit int) (*ListResult, error) {
	offset, err := parseOffsetCursor(cursor)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}

	filtered := make([]rawOperation, 0, len(idx.operations))
	for _, op := range idx.operations {
		if !matchesTagFilter(op, tag) {
			continue
		}
		filtered = append(filtered, op)
	}

	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := min(offset+limit, total)
	items := make([]OperationSummary, 0, end-offset)
	for _, op := range filtered[offset:end] {
		items = append(items, OperationSummary{
			Method:      op.method,
			Path:        op.path,
			OperationID: op.operationID,
			Tags:        nonNilStrings(op.tags),
			Summary:     op.summary,
		})
	}
	hasMore := end < total
	nextCursor := ""
	if hasMore {
		nextCursor = strconv.Itoa(end)
	}
	return &ListResult{
		OK:              true,
		OpenAPI:         idx.version,
		TotalOperations: total,
		Tags:            nonNilStrings(idx.tags),
		Items:           items,
		Count:           len(items),
		HasMore:         hasMore,
		NextCursor:      nextCursor,
	}, nil
}

// Query searches operations and component schemas matching rawQuery by method+path,
// exact path, operationId, schema name, or keyword substring. All $ref links are
// expanded with bounded depth and cycle detection.
func (idx *Index) Query(rawQuery, tag, cursor string, limit int) (*QueryResult, []string, error) {
	offset, err := parseOffsetCursor(cursor)
	if err != nil {
		return nil, nil, err
	}
	if limit <= 0 {
		limit = 20
	}

	q := strings.TrimSpace(rawQuery)
	matchedOps := idx.matchOperations(q, tag)
	matchedSchemas := idx.matchSchemas(q, tag)

	if len(matchedOps) == 0 && len(matchedSchemas) == 0 {
		return nil, idx.suggestAlternatives(q, tag), ErrSchemaNotFound
	}

	totalOps := len(matchedOps)
	if offset > totalOps {
		offset = totalOps
	}
	end := min(offset+limit, totalOps)
	details := make([]OperationDetail, 0, end-offset)
	for _, op := range matchedOps[offset:end] {
		details = append(details, idx.buildOperationDetail(op))
	}

	// Include matched component schemas on the first page (bounded to avoid bloat).
	var schemaDetails []SchemaDetail
	if offset == 0 && len(matchedSchemas) > 0 {
		schemaLimit := min(len(matchedSchemas), max(limit, 5))
		schemaDetails = make([]SchemaDetail, 0, schemaLimit)
		for _, name := range matchedSchemas[:schemaLimit] {
			schemaDetails = append(schemaDetails, idx.buildSchemaDetail(name))
		}
	}

	hasMore := end < totalOps
	nextCursor := ""
	if hasMore {
		nextCursor = strconv.Itoa(end)
	}
	return &QueryResult{
		OK:         true,
		Query:      q,
		TotalItems: totalOps,
		Items:      details,
		Schemas:    schemaDetails,
		Count:      len(details),
		HasMore:    hasMore,
		NextCursor: nextCursor,
	}, nil, nil
}

func (idx *Index) matchOperations(q, tag string) []rawOperation {
	// 1. Check explicit "METHOD /path" format (e.g. "GET /v1/bots").
	if fields := strings.Fields(q); len(fields) == 2 && isOpenAPIHTTPMethod(strings.ToUpper(fields[0])) {
		wantMethod := strings.ToUpper(fields[0])
		wantPath := normalizePathPattern(fields[1])
		var exact, prefix []rawOperation
		for _, op := range idx.operations {
			if !matchesTagFilter(op, tag) || op.method != wantMethod {
				continue
			}
			if strings.EqualFold(op.normPath, wantPath) || strings.EqualFold(op.path, fields[1]) {
				exact = append(exact, op)
			} else if strings.Contains(strings.ToLower(op.path), strings.ToLower(fields[1])) {
				prefix = append(prefix, op)
			}
		}
		if len(exact) > 0 {
			return exact
		}
		if len(prefix) > 0 {
			return prefix
		}
	}

	lowerQ := strings.ToLower(q)
	normQ := strings.ToLower(normalizePathPattern(q))

	// 2. Exact path or exact operationId match.
	var exact []rawOperation
	for _, op := range idx.operations {
		if !matchesTagFilter(op, tag) {
			continue
		}
		if strings.ToLower(op.path) == lowerQ || strings.ToLower(op.normPath) == normQ ||
			strings.ToLower(op.operationID) == lowerQ {
			exact = append(exact, op)
		}
	}
	if len(exact) > 0 {
		return exact
	}

	// 3. Keyword / substring search across path, operationId, tags, and summary.
	var scored []scoredOp
	for _, op := range idx.operations {
		if !matchesTagFilter(op, tag) {
			continue
		}
		score := scoreOperationMatch(op, lowerQ)
		if score > 0 {
			scored = append(scored, scoredOp{op: op, score: score})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].op.path != scored[j].op.path {
			return scored[i].op.path < scored[j].op.path
		}
		return httpMethodRank(scored[i].op.method) < httpMethodRank(scored[j].op.method)
	})
	out := make([]rawOperation, len(scored))
	for i, s := range scored {
		out[i] = s.op
	}
	return out
}

type scoredOp struct {
	op    rawOperation
	score int
}

func scoreOperationMatch(op rawOperation, lowerQ string) int {
	score := 0
	if strings.Contains(strings.ToLower(op.path), lowerQ) {
		score += 40
	}
	if strings.Contains(strings.ToLower(op.operationID), lowerQ) {
		score += 30
	}
	for _, t := range op.tags {
		if strings.EqualFold(t, lowerQ) {
			score += 35
		} else if strings.Contains(strings.ToLower(t), lowerQ) {
			score += 20
		}
	}
	if strings.Contains(strings.ToLower(op.summary), lowerQ) {
		score += 15
	}
	if strings.Contains(strings.ToLower(op.description), lowerQ) {
		score += 5
	}
	return score
}

func (idx *Index) matchSchemas(q, tag string) []string {
	if strings.TrimSpace(tag) != "" || strings.Contains(q, "/") || strings.Contains(q, " ") {
		return nil
	}
	lowerQ := strings.ToLower(q)
	var exact, partial []string
	for _, name := range idx.schemaNames {
		ln := strings.ToLower(name)
		if ln == lowerQ {
			exact = append(exact, name)
		} else if strings.Contains(ln, lowerQ) {
			partial = append(partial, name)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

type rankedCandidate struct {
	label string
	score float64
	dist  int
}

// suggestAlternatives ranks the Top-5 closest OpenAPI component schema names
// or public /v1/ route paths by combined token overlap, prefix affinity, and
// Levenshtein edit distance so unmatched `ello schema <query>` lookups enable
// single-turn self-recovery.
func (idx *Index) suggestAlternatives(q, tag string) []string {
	const topK = 5
	trimmed := strings.TrimSpace(q)
	if trimmed == "" {
		return idx.fallbackCandidates(tag, topK)
	}

	routeOnly := strings.TrimSpace(tag) != "" || strings.Contains(trimmed, "/") || strings.Contains(trimmed, " ")
	hasMethodPrefix := false
	if fields := strings.Fields(trimmed); len(fields) >= 2 && isOpenAPIHTTPMethod(strings.ToUpper(fields[0])) {
		hasMethodPrefix = true
	}

	pool := idx.buildCandidatePool(tag, routeOnly, hasMethodPrefix)
	if len(pool) == 0 {
		return idx.fallbackCandidates(tag, topK)
	}

	qTokens := splitIdentifierTokens(trimmed)
	lowerQ := strings.ToLower(trimmed)
	hasUpperQ := strings.IndexFunc(trimmed, func(r rune) bool { return r >= 'A' && r <= 'Z' }) >= 0

	ranked := make([]rankedCandidate, 0, len(pool))
	for _, cand := range pool {
		score, dist := scoreSchemaCandidate(lowerQ, qTokens, hasUpperQ, routeOnly, cand)
		ranked = append(ranked, rankedCandidate{
			label: cand.label,
			score: score,
			dist:  dist,
		})
	}

	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		if ranked[i].dist != ranked[j].dist {
			return ranked[i].dist < ranked[j].dist
		}
		if len(ranked[i].label) != len(ranked[j].label) {
			return len(ranked[i].label) < len(ranked[j].label)
		}
		return ranked[i].label < ranked[j].label
	})

	limit := min(topK, len(ranked))
	out := make([]string, 0, limit)
	for i := range limit {
		out = append(out, ranked[i].label)
	}
	return out
}

type schemaCandidateItem struct {
	label    string
	compare  string
	isSchema bool
}

func (idx *Index) buildCandidatePool(tag string, routeOnly, hasMethodPrefix bool) []schemaCandidateItem {
	seen := make(map[string]struct{}, len(idx.schemaNames)+len(idx.operations))
	pool := make([]schemaCandidateItem, 0, len(idx.schemaNames)+len(idx.operations))

	if !routeOnly {
		for _, name := range idx.schemaNames {
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			pool = append(pool, schemaCandidateItem{
				label:    name,
				compare:  name,
				isSchema: true,
			})
		}
	}

	addOps := func(useTag bool) {
		for _, op := range idx.operations {
			if useTag && !matchesTagFilter(op, tag) {
				continue
			}
			label := op.path
			compare := op.path
			if hasMethodPrefix {
				label = op.method + " " + op.path
				compare = label
			} else if !routeOnly {
				compare = strings.TrimPrefix(op.path, "/v1/")
			}
			if _, dup := seen[label]; dup {
				continue
			}
			seen[label] = struct{}{}
			pool = append(pool, schemaCandidateItem{
				label:    label,
				compare:  compare,
				isSchema: false,
			})
		}
	}
	addOps(strings.TrimSpace(tag) != "")
	if len(pool) == 0 && strings.TrimSpace(tag) != "" {
		addOps(false)
	}
	return pool
}

func (idx *Index) fallbackCandidates(tag string, limit int) []string {
	out := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for _, op := range idx.operations {
		if strings.TrimSpace(tag) != "" && !matchesTagFilter(op, tag) {
			continue
		}
		if _, dup := seen[op.path]; dup {
			continue
		}
		seen[op.path] = struct{}{}
		out = append(out, op.path)
		if len(out) >= limit {
			return out
		}
	}
	for _, name := range idx.schemaNames {
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
		if len(out) >= limit {
			return out
		}
	}
	return out
}

func scoreSchemaCandidate(
	lowerQ string,
	qTokens []string,
	hasUpperQ bool,
	routeOnly bool,
	cand schemaCandidateItem,
) (float64, int) {
	lowerC := strings.ToLower(cand.compare)
	dist := levenshteinDistance(lowerQ, lowerC)
	maxLen := max(len([]rune(lowerQ)), len([]rune(lowerC)))
	editSim := 0.0
	if maxLen > 0 {
		editSim = 1.0 - float64(dist)/float64(maxLen)
		if editSim < 0 {
			editSim = 0
		}
	}

	prefixSim := 0.0
	if maxLen > 0 {
		prefixSim = float64(commonRunePrefix(lowerQ, lowerC)) / float64(maxLen)
	}

	cTokens := splitIdentifierTokens(cand.compare)
	tokenSim := tokenDiceSimilarity(qTokens, cTokens)

	substrBonus := 0.0
	if strings.Contains(lowerC, lowerQ) || strings.Contains(lowerQ, lowerC) {
		substrBonus = 0.25
	}

	kindBias := 0.0
	if !routeOnly && hasUpperQ && cand.isSchema {
		kindBias = 0.08
	}

	score := 0.45*tokenSim + 0.38*editSim + 0.17*prefixSim + substrBonus + kindBias
	return score, dist
}

func splitIdentifierTokens(s string) []string {
	runes := []rune(s)
	tokens := make([]string, 0, 6)
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range runes {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum {
			flush()
			continue
		}
		isUpper := r >= 'A' && r <= 'Z'
		if isUpper && len(cur) > 0 {
			prev := runes[i-1]
			prevLowerOrDigit := (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9')
			nextLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			if prevLowerOrDigit || nextLower {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return tokens
}

func tokenDiceSimilarity(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	bSet := make(map[string]struct{}, len(b))
	for _, tok := range b {
		bSet[tok] = struct{}{}
	}
	matched := 0.0
	seenA := make(map[string]struct{}, len(a))
	for _, tok := range a {
		if _, dup := seenA[tok]; dup {
			continue
		}
		seenA[tok] = struct{}{}
		if _, exact := bSet[tok]; exact {
			matched += 1.0
			continue
		}
		for bt := range bSet {
			if len(tok) >= 3 && len(bt) >= 3 && (strings.HasPrefix(bt, tok) || strings.HasPrefix(tok, bt)) {
				matched += 0.6
				break
			}
		}
	}
	return (2.0 * matched) / float64(len(seenA)+len(bSet))
}

func commonRunePrefix(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	n := min(len(ra), len(rb))
	i := 0
	for i < n && ra[i] == rb[i] {
		i++
	}
	return i
}

func levenshteinDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := range lb + 1 {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

func (idx *Index) buildOperationDetail(op rawOperation) OperationDetail {
	params := idx.extractParameters(op.raw["parameters"])
	reqBody := idx.extractRequestBody(op.raw["requestBody"])
	resp := idx.extractPrimaryResponse(op.raw["responses"])
	desc := op.description
	if desc == op.summary {
		desc = ""
	}
	return OperationDetail{
		Method:      op.method,
		Path:        op.path,
		OperationID: op.operationID,
		Tags:        nonNilStrings(op.tags),
		Summary:     op.summary,
		Description: desc,
		Parameters:  params,
		RequestBody: reqBody,
		Response:    resp,
		Example:     buildExampleCommand(op.method, op.path, params, reqBody),
	}
}

func (idx *Index) buildSchemaDetail(name string) SchemaDetail {
	rawSchema := idx.schemas[name]
	desc, _ := rawSchema["description"].(string)
	stack := map[string]bool{name: true}
	resolved := idx.resolveSchema(rawSchema, 0, stack)
	return SchemaDetail{
		Name:        name,
		Description: strings.TrimSpace(desc),
		Schema:      resolved,
	}
}

func (idx *Index) extractParameters(raw any) []ParameterDetail {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return []ParameterDetail{}
	}
	out := make([]ParameterDetail, 0, len(list))
	for _, item := range list {
		pm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		in, _ := pm["in"].(string)
		req, _ := pm["required"].(bool)
		desc, _ := pm["description"].(string)
		var schema any
		if rawSchema, exists := pm["schema"]; exists {
			schema = idx.resolveSchema(rawSchema, 0, map[string]bool{})
		}
		out = append(out, ParameterDetail{
			Name:        name,
			In:          in,
			Required:    req,
			Description: strings.TrimSpace(desc),
			Schema:      schema,
		})
	}
	return out
}

func (idx *Index) extractRequestBody(raw any) *BodyDetail {
	bm, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	content, ok := bm["content"].(map[string]any)
	if !ok || len(content) == 0 {
		return nil
	}
	ct := "application/json"
	media, ok := content[ct].(map[string]any)
	if !ok {
		keys := make([]string, 0, len(content))
		for k := range content {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		ct = keys[0]
		media, _ = content[ct].(map[string]any)
	}
	if media == nil {
		return nil
	}
	req, _ := bm["required"].(bool)
	return &BodyDetail{
		ContentType: ct,
		Required:    req,
		Schema:      idx.resolveSchema(media["schema"], 0, map[string]bool{}),
	}
}

func (idx *Index) extractPrimaryResponse(raw any) *ResponseDetail {
	rm, ok := raw.(map[string]any)
	if !ok || len(rm) == 0 {
		return nil
	}
	codes := make([]string, 0, len(rm))
	for code := range rm {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	chosen := ""
	for _, c := range codes {
		if strings.HasPrefix(c, "2") {
			chosen = c
			break
		}
	}
	if chosen == "" {
		chosen = codes[0]
	}
	entry, ok := rm[chosen].(map[string]any)
	if !ok {
		return nil
	}
	desc, _ := entry["description"].(string)
	var schema any
	if content, ok := entry["content"].(map[string]any); ok {
		if media, ok := content["application/json"].(map[string]any); ok {
			schema = idx.resolveSchema(media["schema"], 0, map[string]bool{})
		}
	}
	return &ResponseDetail{
		Status:      chosen,
		Description: strings.TrimSpace(desc),
		Schema:      schema,
	}
}

// resolveSchema expands $ref pointers with bounded depth and ancestor cycle
// detection so recursive schemas (e.g. TreeNodeView.children -> TreeNodeView)
// terminate cleanly without stack overflow or unbounded output.
func (idx *Index) resolveSchema(raw any, depth int, ancestors map[string]bool) any {
	switch v := raw.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, schemaRefPrefix) {
			refName := strings.TrimPrefix(ref, schemaRefPrefix)
			if ancestors[refName] {
				return map[string]any{
					"$ref":   ref,
					"$cycle": true,
					"type":   refName,
				}
			}
			if depth >= defaultMaxRefDepth {
				return map[string]any{
					"$ref":       ref,
					"$truncated": true,
					"type":       refName,
				}
			}
			target, exists := idx.schemas[refName]
			if !exists {
				return map[string]any{"$ref": ref}
			}
			ancestors[refName] = true
			resolved := idx.resolveSchema(target, depth+1, ancestors)
			delete(ancestors, refName)
			if rm, isMap := resolved.(map[string]any); isMap {
				merged := make(map[string]any, len(rm)+2)
				maps.Copy(merged, rm)
				if nullable, ok := v["nullable"]; ok {
					merged["nullable"] = nullable
				}
				if desc, ok := v["description"].(string); ok && strings.TrimSpace(desc) != "" {
					if _, hasDesc := merged["description"]; !hasDesc {
						merged["description"] = strings.TrimSpace(desc)
					}
				}
				return merged
			}
			return resolved
		}

		out := make(map[string]any, len(v))
		for k, val := range v {
			switch k {
			case "properties":
				if pm, ok := val.(map[string]any); ok {
					nextProps := make(map[string]any, len(pm))
					for pk, pv := range pm {
						nextProps[pk] = idx.resolveSchema(pv, depth+1, ancestors)
					}
					out[k] = nextProps
				}
			case "items", "additionalProperties":
				out[k] = idx.resolveSchema(val, depth+1, ancestors)
			case "allOf", "oneOf", "anyOf":
				out[k] = idx.resolveSchema(val, depth+1, ancestors)
			default:
				out[k] = val
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = idx.resolveSchema(elem, depth, ancestors)
		}
		return out
	default:
		return raw
	}
}

func buildExampleCommand(method, routePath string, params []ParameterDetail, reqBody *BodyDetail) string {
	displayPath := pathParamBraceRe.ReplaceAllString(routePath, "<$1>")
	var b strings.Builder
	fmt.Fprintf(&b, "ello api %s %s", method, displayPath)
	for _, p := range params {
		if p.In == "query" && p.Required {
			fmt.Fprintf(&b, " -q %s=<%s>", p.Name, p.Name)
		}
	}
	if reqBody != nil && (method == "POST" || method == "PUT" || method == "PATCH") {
		sample := buildSampleBodyJSON(reqBody.Schema)
		if sample != "" {
			fmt.Fprintf(&b, " -d '%s'", sample)
		}
	}
	return b.String()
}

func buildSampleBodyJSON(schema any) string {
	sm, ok := schema.(map[string]any)
	if !ok {
		return ""
	}
	props, ok := sm["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return "{}"
	}
	sample := make(map[string]any)
	reqKeys := extractStringSlice(sm["required"])
	keys := reqKeys
	if len(keys) == 0 {
		all := make([]string, 0, len(props))
		for k := range props {
			all = append(all, k)
		}
		sort.Strings(all)
		if len(all) > 3 {
			all = all[:3]
		}
		keys = all
	}
	for _, k := range keys {
		pm, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		sample[k] = sampleValueForSchema(pm)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(sample); err != nil {
		return "{}"
	}
	return strings.TrimRight(buf.String(), "\n")
}

func sampleValueForSchema(pm map[string]any) any {
	if enumList, ok := pm["enum"].([]any); ok && len(enumList) > 0 {
		return enumList[0]
	}
	typ, _ := pm["type"].(string)
	switch typ {
	case "boolean":
		return false
	case "integer", "number":
		return 1
	case "array":
		return []any{}
	case "object":
		return map[string]any{}
	default:
		return "<string>"
	}
}

func matchesTagFilter(op rawOperation, tag string) bool {
	trimmed := strings.TrimSpace(tag)
	if trimmed == "" {
		return true
	}
	for _, t := range op.tags {
		if strings.EqualFold(t, trimmed) {
			return true
		}
	}
	return strings.EqualFold(deriveTagFromPath(op.path), trimmed)
}

func deriveTagFromPath(routePath string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(routePath), "/v1/")
	seg, _, _ := strings.Cut(trimmed, "/")
	return seg
}

func normalizePathPattern(p string) string {
	s := strings.TrimSpace(p)
	s = pathParamColonRe.ReplaceAllString(s, "{$1}")
	return pathParamBraceRe.ReplaceAllString(s, "{*}")
}

func isOpenAPIHTTPMethod(m string) bool {
	switch m {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD":
		return true
	default:
		return false
	}
}

func httpMethodRank(m string) int {
	switch m {
	case "GET":
		return 1
	case "POST":
		return 2
	case "PUT":
		return 3
	case "PATCH":
		return 4
	case "DELETE":
		return 5
	case "HEAD":
		return 6
	default:
		return 9
	}
}

func extractStringSlice(raw any) []string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func parseOffsetCursor(cursor string) (int, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid --cursor %q (expected non-negative integer offset)", cursor)
	}
	return n, nil
}
