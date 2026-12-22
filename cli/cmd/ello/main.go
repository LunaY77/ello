// Command ello is the lightweight, server-independent control-plane and Agent CLI.
package main

import (
	"errors"
	"os"

	"github.com/LunaY77/ello/cli/internal/commands"
)

func main() {
	if err := commands.Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		var exitErr *commands.ExitError
		if errors.As(err, &exitErr) && exitErr.Code > 0 {
			os.Exit(exitErr.Code)
		}
		os.Exit(1)
	}
}
