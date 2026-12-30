package system

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/schemadata"
)

func newSchemaCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tag    string
		cursor string
		limit  int
	)
	const hint = "ello schema [query] [--tag <tag>] [--limit 50] [--cursor <offset>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "schema [query]",
		Short: "Inspect embedded offline /v1/ OpenAPI routes and schemas",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if err := clictx.Check(
				clictx.IntRange("--limit", limit, 1, 500),
				clictx.NoControl("--tag", tag),
				clictx.NoControl("--cursor", cursor),
			); err != nil {
				return err
			}

			idx, err := schemadata.LoadIndex()
			if err != nil {
				return clictx.RuntimeErr(
					output.CodeInternalError,
					err.Error(),
					hint,
					map[string]any{"reason": "schema_load_failed"},
				)
			}

			if len(args) == 0 {
				res, listErr := idx.List(tag, cursor, limit)
				if listErr != nil {
					return clictx.ValidationErr(listErr.Error())
				}
				nextCmd := ""
				if res.NextCursor != "" {
					nextCmd = fmt.Sprintf("ello schema --limit %d --cursor %s", limit, res.NextCursor)
					if strings.TrimSpace(tag) != "" {
						nextCmd += " --tag " + strings.TrimSpace(tag)
					}
				}
				return rt.WriteResult(cmd, res, clictx.ResultOptions{
					NextCursor:  res.NextCursor,
					NextCommand: nextCmd,
				})
			}

			query := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.Required("schema query", query),
				clictx.NoControl("query", query),
			); err != nil {
				return err
			}

			res, candidates, err := idx.Query(query, tag, cursor, limit)
			if err != nil {
				if errors.Is(err, schemadata.ErrSchemaNotFound) {
					notFoundHint := "Run 'ello schema' to list available /v1/ routes."
					if len(candidates) > 0 {
						notFoundHint = fmt.Sprintf(
							"No matching route or schema for %q. Closest candidates: %s. Retry with 'ello schema %q' or run 'ello schema' to list all routes.",
							query,
							strings.Join(candidates, ", "),
							candidates[0],
						)
					}
					return clictx.NotFoundErr(
						output.CodeNotFound,
						fmt.Sprintf("No public /v1/ endpoint or schema matched %q.", query),
						notFoundHint,
						map[string]any{
							"entity":      "schema",
							"query":       query,
							"candidates":  candidates,
							"suggestions": candidates,
						},
					)
				}
				return clictx.ValidationErr(err.Error())
			}

			nextCmd := ""
			if res.NextCursor != "" {
				nextCmd = fmt.Sprintf("ello schema %q --limit %d --cursor %s", query, limit, res.NextCursor)
			}
			return rt.WriteResult(cmd, res, clictx.ResultOptions{
				NextCursor:  res.NextCursor,
				NextCommand: nextCmd,
			})
		}),
	}
	cmd.Flags().StringVar(&tag, "tag", "", "Filter routes by OpenAPI tag or resource prefix")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum operations to return per page (1-500)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination offset cursor")
	return cmd
}
