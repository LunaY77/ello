// Command ello is the lightweight, server-independent control-plane and Agent CLI.
package main

import (
	"os"

	"github.com/LunaY77/ello/cli/internal/commands"
)

func main() {
	root := commands.NewRootCmd(os.Stdout, os.Stderr)
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}
