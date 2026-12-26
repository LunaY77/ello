package commands

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

const maxArtifactUploadBytes = 50 << 20

type artifactListJSONOutput[T any] struct {
	ItemID       string `json:"item_id"`
	ArtifactsDir string `json:"artifacts_dir"`
	Items        []T    `json:"items"`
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
			const hint = "ello items artifacts list <item_id> --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalListWorkItemArtifacts(cmd.Context(), &api.InternalListWorkItemArtifactsRequest{ItemId: itemID})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				items := resp.Items
				if items == nil {
					items = []api.InternalWorkItemArtifactView{}
				}
				if rt.isJSON() {
					return rt.writeJSONOK(artifactListJSONOutput[api.InternalWorkItemArtifactView]{
						ItemID:       resp.ItemId,
						ArtifactsDir: resp.ArtifactsDir,
						Items:        items,
					})
				}
				rows := make([][]string, 0, len(items))
				for _, a := range items {
					rows = append(rows, []string{a.RelPath, a.Source, fmt.Sprintf("%d", a.SizeBytes), a.ContentType, a.CreatedAt})
				}
				return rt.printer().WriteTable([]string{"PATH", "SOURCE", "SIZE", "CONTENT_TYPE", "CREATED_AT"}, rows)
			}

			client, err := rt.publicClient(cmd, hint)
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
			if rt.isJSON() {
				return rt.writeJSONOK(artifactListJSONOutput[api.WorkItemArtifactView]{
					ItemID:       resp.ItemId,
					ArtifactsDir: resp.ArtifactsDir,
					Items:        items,
				})
			}
			rows := make([][]string, 0, len(items))
			for _, a := range items {
				rows = append(rows, []string{a.RelPath, a.Source, fmt.Sprintf("%d", a.SizeBytes), a.ContentType, a.CreatedAt})
			}
			return rt.printer().WriteTable([]string{"PATH", "SOURCE", "SIZE", "CONTENT_TYPE", "CREATED_AT"}, rows)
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
			const hint = "ello items artifacts register <item_id> --path 'reports/summary.md' [--file './summary.md'] --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" || strings.TrimSpace(relPath) == "" {
				return rt.failValidation("item_id and --path are required.", hint)
			}
			var dataB64 string
			if strings.TrimSpace(localFile) != "" {
				raw, err := readSafeRegularFile(strings.TrimSpace(localFile), maxArtifactUploadBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("failed to read --file %q: %v", localFile, err), hint)
				}
				dataB64 = base64.StdEncoding.EncodeToString(raw)
			}
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalRegisterWorkItemArtifact(cmd.Context(), &api.InternalRegisterWorkItemArtifactRequest{
					ItemId:      itemID,
					RelPath:     strings.TrimSpace(relPath),
					ContentType: strings.TrimSpace(contentType),
					DataBase64:  dataB64,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.writeJSONOK(resp)
				}
				return rt.printer().WriteKV([][2]string{
					{"ITEM_ID", resp.ItemId},
					{"REL_PATH", resp.RelPath},
					{"SIZE_BYTES", fmt.Sprintf("%d", resp.SizeBytes)},
					{"SHA256", resp.Sha256},
				})
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.RegisterWorkItemArtifact(cmd.Context(), &api.RegisterWorkItemArtifactRequest{
				ItemId:      itemID,
				RelPath:     strings.TrimSpace(relPath),
				ContentType: strings.TrimSpace(contentType),
				DataBase64:  dataB64,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ITEM_ID", resp.ItemId},
				{"REL_PATH", resp.RelPath},
				{"SIZE_BYTES", fmt.Sprintf("%d", resp.SizeBytes)},
				{"SHA256", resp.Sha256},
			})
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
			const hint = "ello items artifacts info <item_id> --path 'reports/summary.md' --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" || strings.TrimSpace(relPath) == "" {
				return rt.failValidation("item_id and --path are required.", hint)
			}
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalGetWorkItemArtifactMetadata(cmd.Context(), &api.InternalGetWorkItemArtifactMetadataRequest{
					ItemId: itemID,
					Path:   strings.TrimSpace(relPath),
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.writeJSONOK(resp)
				}
				return rt.printer().WriteKV([][2]string{
					{"ITEM_ID", resp.ItemId},
					{"REL_PATH", resp.RelPath},
					{"SIZE_BYTES", fmt.Sprintf("%d", resp.SizeBytes)},
					{"SHA256", resp.Sha256},
					{"CONTENT_TYPE", resp.ContentType},
				})
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItemArtifactMetadata(cmd.Context(), &api.GetWorkItemArtifactMetadataRequest{
				ItemId: itemID,
				Path:   strings.TrimSpace(relPath),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ITEM_ID", resp.ItemId},
				{"REL_PATH", resp.RelPath},
				{"SIZE_BYTES", fmt.Sprintf("%d", resp.SizeBytes)},
				{"SHA256", resp.Sha256},
				{"CONTENT_TYPE", resp.ContentType},
			})
		},
	}
	cmd.Flags().StringVar(&relPath, "path", "", "Relative artifact path")
	return cmd
}
