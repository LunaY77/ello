package collab

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

const askWaitTimeoutBuffer = 120 * time.Second

type askCmdOpts struct {
	itemID             string
	question           string
	options            []string
	recommended        string
	note               string
	replaceInboxItemID string
	multi              bool
	wait               bool
	timeoutSeconds     float64
	cancelOnTimeout    bool
}

func newAskCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &askCmdOpts{timeoutSeconds: 300}
	const hint = "ello ask [--item <item_id>] --question '<question>' [--option '<A>' --option '<B>'] [--multi] [--recommended '<A|1>'] [--replace <inbox_item_id>] [--wait] [--timeout 300] [--cancel-on-timeout] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Send a Needs You decision card bound to a work item (Agent Run)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runAskCmd(cmd, rt, opts, hint)
		}),
	}
	cmd.Flags().StringVar(&opts.itemID, "item", "", "Target work item ID (auto-creates a work item when omitted)")
	cmd.Flags().StringVarP(&opts.question, "question", "q", "", "Question to present to the user")
	cmd.Flags().StringArrayVar(&opts.options, "option", nil, "Candidate choice option, optionally 'label | description' (repeatable)")
	cmd.Flags().StringVar(&opts.recommended, "recommended", "", "Recommended option label or 1-based option number")
	cmd.Flags().StringVar(&opts.note, "note", "", "Additional background context note")
	cmd.Flags().StringVar(&opts.replaceInboxItemID, "replace", "", "Existing pending inbox_item_id to replace atomically (omitted by default to queue concurrently)")
	cmd.Flags().BoolVar(&opts.multi, "multi", false, "Allow selecting multiple options (requires at least 2 --option values)")
	cmd.Flags().BoolVar(&opts.wait, "wait", false, "Wait for user resolution with real-time inline wakeup")
	cmd.Flags().Float64Var(&opts.timeoutSeconds, "timeout", 300, "Wait timeout in seconds (1-3600); only takes effect when --wait is set")
	cmd.Flags().BoolVar(&opts.cancelOnTimeout, "cancel-on-timeout", false, "Automatically cancel the pending ask card if --wait times out")
	return cmd
}

func runAskCmd(cmd *cobra.Command, rt *clictx.Runtime, opts *askCmdOpts, hint string) error {
	timeoutChanged := cmd.Flags().Changed("timeout")
	if err := clictx.Check(
		clictx.OptionalResourceID("--item", opts.itemID),
		clictx.OptionalResourceID("--replace", opts.replaceInboxItemID),
		clictx.Required("--question", opts.question),
		clictx.TextInput("--question", opts.question),
		clictx.TextInput("--note", opts.note),
		clictx.When(timeoutChanged, clictx.FloatPositiveRange("--timeout", opts.timeoutSeconds, 3600, "seconds")),
		func() error { return validateAskOptionChoices(opts) },
	); err != nil {
		return err
	}

	req := &api.AskUserRequest{
		ItemId:             api.NonEmptyPtr(opts.itemID),
		Question:           strings.TrimSpace(opts.question),
		Options:            opts.options,
		Recommended:        api.NonEmptyPtr(opts.recommended),
		Note:               api.NonEmptyPtr(opts.note),
		ReplaceInboxItemId: api.NonEmptyPtr(opts.replaceInboxItemID),
		MultiSelect:        opts.multi,
		Wait:               opts.wait,
	}
	if opts.cancelOnTimeout {
		req.CancelOnTimeout = api.Ptr(true)
	}
	var waitCap float64
	if opts.wait {
		waitCap = 300.0
		if timeoutChanged {
			waitCap = opts.timeoutSeconds
		}
		req.TimeoutSeconds = api.Ptr(waitCap)
	} else if timeoutChanged {
		req.TimeoutSeconds = api.Ptr(opts.timeoutSeconds)
	}

	var httpTimeout time.Duration
	if opts.wait {
		httpTimeout = time.Duration(waitCap*float64(time.Second)) + askWaitTimeoutBuffer
	}
	return rt.ExecMutation(cmd, hint, clictx.MutationSpec{
		Method:    http.MethodPost,
		Path:      "/v1/ask",
		Body:      req,
		AgentOnly: true,
		Timeout:   httpTimeout,
	}, func(client *api.Client, _ clictx.CallerContext) (any, clictx.ResultOptions, error) {
		resp, err := client.AskUser(cmd.Context(), req)
		if err != nil {
			return nil, clictx.ResultOptions{}, err
		}
		resOpts := clictx.ResultOptions{}
		if strings.TrimSpace(resp.Status) == "pending" {
			id := strings.TrimSpace(resp.InboxItemId)
			resOpts.Guidance = "Decision card submitted for human approval. Present the approval item clearly to the owner and end this turn to wait for wakeup."
			if id != "" {
				resOpts.NextActions = []output.NextAction{
					{Command: "ello approvals show " + id, Description: "Inspect decision card status"},
					{Command: "ello approvals cancel " + id, Description: "Cancel pending decision card"},
				}
			}
		}
		return resp, resOpts, nil
	})
}

func validateAskOptionChoices(opts *askCmdOpts) error {
	if len(opts.options) > 0 {
		if len(opts.options) < 2 {
			return fmt.Errorf("at least 2 --option values are required when --option is specified")
		}
		seen := make(map[string]struct{}, len(opts.options))
		for _, raw := range opts.options {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return fmt.Errorf("--option must not contain empty labels")
			}
			label := trimmed
			if left, _, ok := strings.Cut(trimmed, " | "); ok {
				label = strings.TrimSpace(left)
			}
			if label == "" {
				return fmt.Errorf("--option label must not be empty")
			}
			norm := strings.ToLower(label)
			if _, dup := seen[norm]; dup {
				return fmt.Errorf("duplicate --option label %q", label)
			}
			seen[norm] = struct{}{}
		}
	}
	if opts.multi && len(opts.options) < 2 {
		return fmt.Errorf("--multi requires at least 2 --option values")
	}
	if strings.TrimSpace(opts.recommended) != "" {
		if len(opts.options) == 0 {
			return fmt.Errorf("--recommended cannot be specified when no --option values are provided")
		}
		if !matchesAskRecommended(opts.recommended, opts.options) {
			return fmt.Errorf("--recommended must match one of the provided --option values or its 1-based index")
		}
	}
	return nil
}

func matchesAskRecommended(rec string, options []string) bool {
	trimmedRec := strings.TrimSpace(rec)
	for i, raw := range options {
		trimmedOpt := strings.TrimSpace(raw)
		label := trimmedOpt
		if left, _, ok := strings.Cut(trimmedOpt, " | "); ok && strings.TrimSpace(left) != "" {
			label = strings.TrimSpace(left)
		}
		if trimmedRec == trimmedOpt ||
			trimmedRec == label ||
			trimmedRec == fmt.Sprintf("%d", i+1) ||
			trimmedRec == fmt.Sprintf("opt_%d", i+1) {
			return true
		}
	}
	return false
}
