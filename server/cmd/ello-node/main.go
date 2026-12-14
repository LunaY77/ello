// Command ello-node runs the stateless RFC-3A remote execution node.
// By architectural rule (enforced by depguard), ello-node MUST NEVER import
// server/biz/dal, gorm, or SQLite.
package main

import (
	"fmt"
	"net/netip"
	"os"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// Version is injected at release build time via ldflags.
var Version = "0.1.0-m0"

func main() {
	root := newRootCmd()
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "ello-node error: %v\n", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "ello-node",
		Short: "Stateless Ello RFC-3A remote execution node (zero SQLite)",
	}
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print ello-node build version",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Printf("ello-node %s\n", Version)
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "probe",
		Short: "Verify local process-tree guard and network boundary primitives",
		RunE: func(_ *cobra.Command, _ []string) error {
			guard, err := proc.NewTreeGuard()
			if err != nil {
				return err
			}
			defer func() {
				_ = guard.Close()
			}()
			loopback := netguard.IsLoopback(netip.MustParseAddr("127.0.0.1"))
			fmt.Printf("ello-node probe ok (loopback=%v)\n", loopback)
			return nil
		},
	})
	return root
}
