// Package workspacert implements thin Hertz HTTP handlers for the public
// Workspace Runtime control-plane routes: line-level Code Comments, managed
// PTY Terminals and Listening Ports, sandboxed Worktree Files/Tree/Search,
// and Workbench command acknowledgements.
package workspacert

import (
	"fmt"

	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Handler wires Workspace Runtime routes to domain services via explicit
// constructor injection.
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

func boundedInt(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	v := int(*raw)
	if v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func nonEmptyPtr(val string) *string {
	if val == "" {
		return nil
	}
	return &val
}

func boolOrDefault(val *bool, defaultVal bool) bool {
	if val == nil {
		return defaultVal
	}
	return *val
}
