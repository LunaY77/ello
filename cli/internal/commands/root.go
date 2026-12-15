// Package commands wires the Cobra command tree for the standalone ello CLI.
// It deliberately excludes daemon/SQLite operations (serve, db migrate) which
// belong exclusively to ello-server.
package commands

import (
	"errors"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// Version is overridden via ldflags at release build time.
var Version = "0.1.0-m0"

// GlobalFlags holds CLI flags shared across all ello subcommands.
type GlobalFlags struct {
	BaseURL  string
	Token    string
	JSONMode bool
}

// NewRootCmd constructs the standalone ello control-plane CLI command tree.
func NewRootCmd(out, errOut io.Writer) *cobra.Command {
	flags := &GlobalFlags{
		BaseURL:  envOrDefault("ELLO_BASE_URL", "http://127.0.0.1:18421"),
		Token:    os.Getenv("ELLO_TOKEN"),
		JSONMode: true,
	}

	root := &cobra.Command{
		Use:           "ello",
		Short:         "Ello lightweight control-plane and Agent CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.SetErr(errOut)

	root.PersistentFlags().StringVar(&flags.BaseURL, "base-url", flags.BaseURL, "Control-plane HTTP or unix:// endpoint")
	root.PersistentFlags().StringVar(&flags.Token, "token", flags.Token, "Bearer token for control-plane authentication")
	root.PersistentFlags().BoolVar(&flags.JSONMode, "json", flags.JSONMode, "Emit machine-readable JSON output")

	root.AddCommand(newVersionCmd(out, errOut, flags))
	root.AddCommand(newBotCmd(out, errOut, flags))
	return root
}

func newVersionCmd(out, errOut io.Writer, flags *GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print ello CLI version metadata",
		RunE: func(_ *cobra.Command, _ []string) error {
			printer := output.NewPrinter(out, errOut, flags.JSONMode, false)
			return printer.WriteJSON(map[string]any{
				"binary":  "ello",
				"version": Version,
			})
		},
	}
}

func newBotCmd(out, errOut io.Writer, flags *GlobalFlags) *cobra.Command {
	botCmd := &cobra.Command{
		Use:   "bot",
		Short: "Manage control-plane Bots",
	}

	var folderID string
	var limit int32
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List Bots from the control-plane API",
		RunE: func(cmd *cobra.Command, _ []string) error {
			printer := output.NewPrinter(out, errOut, flags.JSONMode, false)
			tr, err := transport.NewClient(transport.Config{
				BaseURL: flags.BaseURL,
				Token:   flags.Token,
			})
			if err != nil {
				_ = printer.WriteError("INVALID_BASE_URL", err.Error(), "Use http://127.0.0.1:<port>, https://<host>, or unix://<path>.")
				return err
			}
			client := api.NewClient(tr)
			resp, err := client.ListBots(cmd.Context(), &api.ListBotsRequest{
				FolderId: folderID,
				Limit:    limit,
			})
			if err != nil {
				var apiErr *transport.APIError
				if errors.As(err, &apiErr) {
					_ = printer.WriteError(apiErr.Code, apiErr.Message, "Verify control-plane token and endpoint reachability.")
					return err
				}
				_ = printer.WriteError("REQUEST_FAILED", err.Error(), "Ensure ello-server is running and reachable.")
				return err
			}
			if flags.JSONMode {
				return printer.WriteJSON(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				rows = append(rows, []string{item.Id, item.Name, item.Role})
			}
			return printer.WriteTable([]string{"ID", "NAME", "ROLE"}, rows)
		},
	}
	listCmd.Flags().StringVar(&folderID, "folder-id", "", "Filter by folder ID")
	listCmd.Flags().Int32Var(&limit, "limit", 50, "Maximum number of bots to return")
	botCmd.AddCommand(listCmd)
	return botCmd
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
