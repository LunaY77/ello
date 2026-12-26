package commands

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

const maxArtifactUploadBytes = 50 << 20

type artifactListJSONOutput struct {
	ItemID       string                     `json:"item_id"`
	ArtifactsDir string                     `json:"artifacts_dir"`
	Items        []api.WorkItemArtifactView `json:"items"`
}

func newItemsArtifactsCmd(rt *cliRuntime) *cobra.Command {
	artCmd := &cobra.Command{
		Use:   "artifacts",
		Short: "List, register, and inspect shared files in items/<item_id>/artifacts/",
	}
	artCmd.AddCommand(
		newItemsArtifactsListCmd(rt),
		newItemsArtifactsRegisterCmd(rt),
		newItemsArtifactsInfoCmd(rt),
	)
	return artCmd
}

func newItemsArtifactsListCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "list <item_id>",
		Short: "List shared artifacts stored under items/<item_id>/artifacts/",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items artifacts list <item_id> [--fields <cols>]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListWorkItemArtifacts(cmd.Context(), &api.ListWorkItemArtifactsRequest{ItemId: itemID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			items := resp.Items
			if items == nil {
				items = []api.WorkItemArtifactView{}
			}
			return rt.writeResult(cmd, artifactListJSONOutput{
				ItemID:       resp.ItemId,
				ArtifactsDir: resp.ArtifactsDir,
				Items:        items,
			})
		},
	}
}

func newItemsArtifactsRegisterCmd(rt *cliRuntime) *cobra.Command {
	var (
		relPath     string
		localFile   string
		contentType string
	)
	cmd := &cobra.Command{
		Use:   "register <item_id>",
		Short: "Write or register a shared artifact file under items/<item_id>/artifacts/",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items artifacts register <item_id> --path 'reports/summary.md' [--file './summary.md'] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanPath := strings.TrimSpace(relPath)
			if cleanPath == "" {
				return rt.failValidation("--path is required.", hint)
			}
			if err := validateRelativeSubPath(cleanPath, "--path"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(contentType, "--content-type"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			var dataB64 string
			if strings.TrimSpace(localFile) != "" {
				raw, err := readSafeRegularFile(strings.TrimSpace(localFile), maxArtifactUploadBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("failed to read --file %q: %v", localFile, err), hint)
				}
				dataB64 = base64.StdEncoding.EncodeToString(raw)
			}

			req := &api.RegisterWorkItemArtifactRequest{
				ItemId:      itemID,
				RelPath:     cleanPath,
				ContentType: strings.TrimSpace(contentType),
				DataBase64:  dataB64,
			}
			if rt.isDryRun() {
				preview := map[string]any{
					"rel_path":     req.RelPath,
					"content_type": req.ContentType,
					"has_data":     dataB64 != "",
				}
				return rt.emitDryRun(cmd, "POST", "/v1/items/"+itemID+"/artifacts", nil, nil, preview)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.RegisterWorkItemArtifact(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&relPath, "path", "", "Relative path inside items/<item_id>/artifacts/")
	cmd.Flags().StringVar(&localFile, "file", "", "Optional local file to upload into items/<item_id>/artifacts/<path>")
	cmd.Flags().StringVar(&contentType, "content-type", "", "Optional MIME content type")
	return cmd
}

func newItemsArtifactsInfoCmd(rt *cliRuntime) *cobra.Command {
	var relPath string
	cmd := &cobra.Command{
		Use:   "info <item_id>",
		Short: "Inspect read-only metadata for a shared artifact",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items artifacts info <item_id> --path 'reports/summary.md' [--fields <cols>]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanPath := strings.TrimSpace(relPath)
			if cleanPath == "" {
				return rt.failValidation("--path is required.", hint)
			}
			if err := validateRelativeSubPath(cleanPath, "--path"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItemArtifactMetadata(cmd.Context(), &api.GetWorkItemArtifactMetadataRequest{
				ItemId: itemID,
				Path:   cleanPath,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&relPath, "path", "", "Relative artifact path")
	return cmd
}
