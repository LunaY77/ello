// Package bot implements thin Hertz HTTP handlers for the 47 M1-B2b public
// control-plane routes (/v1/bot-folders/*, /v1/bots/*, /v1/projects/*/memory/*,
// /v1/items/*, /v1/inbox/*) plus the streaming WorkItem attachment Range
// endpoint (/v1/items/:item_id/attachments/:filename). Handlers strictly bind
// and validate inputs, delegate to biz/service/bot, and map pkg/errno without
// ever importing biz/dal.
package bot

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
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const utf8JSONContentType = "application/json; charset=utf-8"

// Handler wires public Bot, Folder, Memory, WorkItem (+Range), and Inbox
// endpoints to their corresponding biz/service/bot domain services.
type Handler struct {
	bots    *botsvc.Service
	folders *botsvc.FolderService
	memory  *botsvc.MemoryService
	items   *botsvc.WorkItemService
	inbox   *botsvc.InboxService
	waiters *botsvc.AskWaiterRegistry
}

// NewHandler constructs a thin public Bot control-plane Handler.
func NewHandler(
	bots *botsvc.Service,
	folders *botsvc.FolderService,
	memory *botsvc.MemoryService,
	items *botsvc.WorkItemService,
	inbox *botsvc.InboxService,
	waiters *botsvc.AskWaiterRegistry,
) *Handler {
	return &Handler{
		bots:    bots,
		folders: folders,
		memory:  memory,
		items:   items,
		inbox:   inbox,
		waiters: waiters,
	}
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated package
// route functions in bot_service.go.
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

func decodeOptionalStrictJSON(body []byte, dst any) (map[string]json.RawMessage, bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	rawMap, err := decodeStrictJSON(trimmed, dst)
	if err != nil {
		return nil, false, err
	}
	return rawMap, true, nil
}

func parseBoolQuery(c *app.RequestContext, name string, defaultVal bool) (bool, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	return val, nil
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

func parseOptionalPositiveInt64Query(c *app.RequestContext, name string) (*int64, error) {
	if !c.QueryArgs().Has(name) {
		return nil, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 1 {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be an integer >= 1.", name))
	}
	return &v, nil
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

func hasRawField(raw map[string]json.RawMessage, key string) bool {
	_, ok := raw[key]
	return ok
}

func requireService(c *app.RequestContext, configured bool, name string) bool {
	if !configured {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage(name+" is not configured."))
		return false
	}
	return true
}
