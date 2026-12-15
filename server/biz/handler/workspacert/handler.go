// Package workspacert implements thin Hertz HTTP handlers for the 21 public
// Workspace Runtime routes: line-level Code Comments (HTTP-046..051), managed
// PTY Terminals & Listening Ports (HTTP-155..157, 186, 189, 190), os.Root
// Worktree Files/Tree/Search (HTTP-192..199), and Workbench Ack (HTTP-159).
package workspacert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/mw"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const utf8JSONContentType = "application/json; charset=utf-8"

// Handler wires the 21 public Workspace Runtime routes to biz/service/workspacert.
type Handler struct {
	comments  *wsrt.CodeCommentService
	files     *wsrt.FileService
	search    *wsrt.SearchService
	terminals *wsrt.TerminalService
	ports     *wsrt.PortScanner
	workbench *wsrt.WorkbenchService
}

// NewHandler constructs a thin Workspace Runtime HTTP handler.
func NewHandler(
	comments *wsrt.CodeCommentService,
	files *wsrt.FileService,
	search *wsrt.SearchService,
	terminals *wsrt.TerminalService,
	ports *wsrt.PortScanner,
	workbench *wsrt.WorkbenchService,
) *Handler {
	return &Handler{
		comments:  comments,
		files:     files,
		search:    search,
		terminals: terminals,
		ports:     ports,
		workbench: workbench,
	}
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated package
// route functions in workspace_runtime_service.go.
func ConfigureDefault(h *Handler) {
	defaultHandlerMu.Lock()
	defaultHandler = h
	defaultHandlerMu.Unlock()
}

func currentHandler() *Handler {
	defaultHandlerMu.RLock()
	h := defaultHandler
	defaultHandlerMu.RUnlock()
	return h
}

func writeJSON(c *app.RequestContext, status int, payload any) {
	c.Response.Header.Set("Content-Type", utf8JSONContentType)
	c.JSON(status, payload)
}

func requireService(c *app.RequestContext, ready bool, name string) bool {
	if ready {
		return true
	}
	mw.WriteError(c, errno.ServiceUnavailable.WithMessage(name+" is not configured."))
	return false
}

func decodeStrictJSON(body []byte, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errno.ValidationError.WithMessage("Request JSON body is required.")
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return nil, errno.ValidationError.WithMessage("Invalid JSON request body.")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, errno.ValidationError.WithMessage(err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errno.ValidationError.WithMessage("Unexpected trailing tokens in JSON body.")
	}
	return rawMap, nil
}

func decodeOptionalStrictJSON(body []byte, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}
	return decodeStrictJSON(trimmed, dst)
}

func hasRawField(raw map[string]json.RawMessage, key string) bool {
	_, ok := raw[key]
	return ok
}

func parseBoolQuery(c *app.RequestContext, name string, defaultVal bool) (bool, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	return v, nil
}

func parseIntQuery(c *app.RequestContext, name string, defaultVal, minVal, maxVal int) (int, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func optionalQueryString(c *app.RequestContext, name string) *string {
	if !c.QueryArgs().Has(name) {
		return nil
	}
	val := string(c.QueryArgs().Peek(name))
	if val == "" {
		return nil
	}
	return &val
}
