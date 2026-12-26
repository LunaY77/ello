package commands

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/schemadata"
)

func newSchemaCmd(rt *cliRuntime) *cobra.Command {
	var (
		tag    string
		cursor string
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "schema [query]",
		Short: "Inspect embedded offline /v1/ OpenAPI routes and schemas",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello schema [query] [--tag <tag>] [--limit 50] [--cursor <offset>] [--fields <cols>]"
			if limit < 1 || limit > 500 {
				return rt.failValidation("--limit must be between 1 and 500.", hint)
			}
			if err := validateNoControlChars(tag, "--tag"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			idx, err := schemadata.LoadIndex()
			if err != nil {
				return rt.fail("SCHEMA_LOAD_FAILED", err.Error(), hint, 1, nil)
			}

			if len(args) == 0 {
				res, err := idx.List(tag, cursor, limit)
				if err != nil {
					return rt.failValidation(err.Error(), hint)
				}
				nextCmd := ""
				if res.NextCursor != "" {
					nextCmd = fmt.Sprintf("ello schema --limit %d --cursor %s", limit, res.NextCursor)
					if strings.TrimSpace(tag) != "" {
						nextCmd += " --tag " + strings.TrimSpace(tag)
					}
				}
				return rt.writeResult(cmd, res, resultOptions{
					NextCursor:  res.NextCursor,
					NextCommand: nextCmd,
				})
			}

			query := strings.TrimSpace(args[0])
			if query == "" {
				return rt.failValidation("schema query must not be empty.", hint)
			}
			if err := validateNoControlChars(query, "query"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			res, suggestions, err := idx.Query(query, tag, cursor, limit)
			if err != nil {
				if errors.Is(err, schemadata.ErrSchemaNotFound) {
					notFoundHint := "Run 'ello schema' to list available /v1/ routes."
					if len(suggestions) > 0 {
						notFoundHint = fmt.Sprintf("No matching route or schema for %q. Try 'ello schema' or search tags: %s", query, strings.Join(suggestions, ", "))
					}
					return rt.failNotFound(
						"SCHEMA_NOT_FOUND",
						fmt.Sprintf("No public /v1/ endpoint or schema matched %q.", query),
						notFoundHint,
						map[string]any{"query": query, "suggestions": suggestions},
					)
				}
				return rt.failValidation(err.Error(), hint)
			}

			nextCmd := ""
			if res.NextCursor != "" {
				nextCmd = fmt.Sprintf("ello schema %q --limit %d --cursor %s", query, limit, res.NextCursor)
			}
			return rt.writeResult(cmd, res, resultOptions{
				NextCursor:  res.NextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&tag, "tag", "", "Filter routes by OpenAPI tag or resource prefix")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum operations to return per page (1-500)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination offset cursor")
	return cmd
}
