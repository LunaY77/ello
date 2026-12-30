package collab

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

const maxArtifactUploadBytes = 50 << 20

type artifactListJSONOutput struct {
	ItemID       string                     `json:"item_id"`
	ArtifactsDir string                     `json:"artifacts_dir"`
	Items        []api.WorkItemArtifactView `json:"items"`
}

func newItemsArtifactsCmd(rt *clictx.Runtime) *cobra.Command {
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

func newItemsArtifactsListCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello items artifacts list <item_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "list <item_id>",
		Short: "List shared artifacts stored under items/<item_id>/artifacts/",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("item_id", itemID)); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListWorkItemArtifacts(cmd.Context(), &api.ListWorkItemArtifactsRequest{ItemId: itemID})
			if err != nil {
				return err
			}
			items := resp.Items
			if items == nil {
				items = []api.WorkItemArtifactView{}
			}
			return rt.WriteResult(cmd, artifactListJSONOutput{
				ItemID:       resp.ItemId,
				ArtifactsDir: resp.ArtifactsDir,
				Items:        items,
			})
		}),
	}
}

func newItemsArtifactsRegisterCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		relPath     string
		localFile   string
		contentType string
	)
	const hint = "ello items artifacts register <item_id> --path 'reports/summary.md' [--file './summary.md'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "register <item_id>",
		Short: "Write or register a shared artifact file under items/<item_id>/artifacts/",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			cleanPath := strings.TrimSpace(relPath)
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.Required("--path", cleanPath),
				clictx.RelativeSubPath("--path", cleanPath),
				clictx.NoControl("--content-type", contentType),
			); err != nil {
				return err
			}

			var dataB64 string
			if strings.TrimSpace(localFile) != "" {
				raw, err := clictx.ReadSafeRegularFile(strings.TrimSpace(localFile), maxArtifactUploadBytes)
				if err != nil {
					return clictx.ValidationErr(fmt.Sprintf("failed to read --file %q: %v", localFile, err))
				}
				dataB64 = base64.StdEncoding.EncodeToString(raw)
			}

			req := &api.RegisterWorkItemArtifactRequest{
				ItemId:      itemID,
				RelPath:     cleanPath,
				ContentType: api.NonEmptyPtr(contentType),
				DataBase64:  api.NonEmptyPtr(dataB64),
			}
			preview := map[string]any{
				"rel_path":     req.RelPath,
				"content_type": strings.TrimSpace(contentType),
				"has_data":     dataB64 != "",
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPost,
				Path:    "/v1/items/" + itemID + "/artifacts",
				Body:    preview,
				Timeout: 60 * time.Second,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.RegisterWorkItemArtifact(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&relPath, "path", "", "Relative path inside items/<item_id>/artifacts/")
	cmd.Flags().StringVar(&localFile, "file", "", "Optional local file to upload into items/<item_id>/artifacts/<path>")
	cmd.Flags().StringVar(&contentType, "content-type", "", "Optional MIME content type")
	return cmd
}

func newItemsArtifactsInfoCmd(rt *clictx.Runtime) *cobra.Command {
	var relPath string
	const hint = "ello items artifacts info <item_id> --path 'reports/summary.md' [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "info <item_id>",
		Short: "Inspect read-only metadata for a shared artifact",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			cleanPath := strings.TrimSpace(relPath)
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.Required("--path", cleanPath),
				clictx.RelativeSubPath("--path", cleanPath),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItemArtifactMetadata(cmd.Context(), &api.GetWorkItemArtifactMetadataRequest{
				ItemId: itemID,
				Path:   cleanPath,
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&relPath, "path", "", "Relative artifact path")
	return cmd
}
