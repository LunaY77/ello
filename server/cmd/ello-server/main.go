// Command ello-server runs the Ello control-plane HTTP/SSE/WS daemon and
// local direct-SQLite maintenance subcommands.
package main

import (
	"fmt"
	"os"

	"github.com/LunaY77/ello/server/biz/app"
)

// Version is injected at release build time via ldflags.
var Version = "0.1.0"

func main() {
	root := app.NewCLI(Version, os.Stdout, os.Stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "ello-server error: %v\n", err)
		os.Exit(1)
	}
}
