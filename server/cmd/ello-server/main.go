// Command ello-server runs the Ello control-plane HTTP/SSE/WS daemon and
// local direct-SQLite maintenance subcommands (serve, db migrate, devices
// list/revoke, telemetry export, and version).
//
// Architectural boundary: main.go stays a thin Cobra entrypoint (<= 120 lines);
// subcommand definitions and offline maintenance helpers live alongside it in
// cmd/ello-server, while server/biz/app remains a pure composition root and
// daemon runtime lifecycle package with zero CLI flag parsing dependencies.
package main

import (
	"fmt"
	"os"
)

// Build metadata injected at release build time via -ldflags.
var (
	Version   = "0.1.0"
	Commit    = "dev"
	BuildTime = "unknown"
)

func main() {
	root := newCLIWithMeta(buildMeta{
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
	}, os.Stdout, os.Stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "ello-server error: %v\n", err)
		os.Exit(1)
	}
}
