package system

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/skillsdata"
	"github.com/LunaY77/ello/cli/internal/transport"
)

const desktopProbeTimeout = 300 * time.Millisecond

var (
	capOpenTagRe      = regexp.MustCompile(`^\s*<!--\s*capability:\s*([^>]+?)\s*-->\s*$`)
	capCloseTagRe     = regexp.MustCompile(`^\s*<!--\s*/capability\s*-->\s*$`)
	numberedHeadingRe = regexp.MustCompile(`^(\s*)(#{2,6})\s+(\d+)\.\s+(.*)$`)
	markdownHeadingRe = regexp.MustCompile(`^\s*(#{1,6})\s+`)
)

// SkillCapabilities captures the evaluated runtime capabilities used to filter
// `<!-- capability: ... -->` sections inside embedded skill manuals.
type SkillCapabilities struct {
	DesktopUI  bool `json:"desktop_ui"`
	BotSession bool `json:"bot_session"`
	HostAdmin  bool `json:"host_admin"`
}

func (c SkillCapabilities) isEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "desktop-ui", "desktop_ui":
		return c.DesktopUI
	case "bot-session", "bot_session":
		return c.BotSession
	case "host-admin", "host_admin":
		return c.HostAdmin
	default:
		return false
	}
}

func newSkillsCmd(rt *clictx.Runtime) *cobra.Command {
	skillsCmd := &cobra.Command{
		Use:   "skills",
		Short: "Read offline CLI manuals and install or update skill stubs",
	}
	skillsCmd.AddCommand(
		newSkillsListCmd(rt),
		newSkillsGetCmd(rt),
		newSkillsInstallCmd(rt),
		newSkillsUpdateCmd(rt),
	)
	return skillsCmd
}

func newSkillsListCmd(rt *clictx.Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List built-in offline skill topics and binary version",
		Args:  cobra.NoArgs,
		RunE: rt.Run("ello skills list [--fields <cols>]", func(cmd *cobra.Command, _ []string) error {
			bundle, err := skillsdata.Load()
			if err != nil {
				return clictx.RuntimeErr(
					output.CodeInternalError,
					err.Error(),
					"Rebuild the ello binary via 'make build'.",
					map[string]any{"reason": "skills_load_failed"},
				)
			}
			items := make([]map[string]any, 0, len(bundle.Topics))
			for _, t := range bundle.Topics {
				refNames := make([]string, 0, len(t.References))
				for _, ref := range t.References {
					refNames = append(refNames, ref.Name)
				}
				items = append(items, map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"stub_sha256": t.StubSHA256,
					"references":  refNames,
				})
			}
			return rt.WriteResult(cmd, map[string]any{
				"ok":      true,
				"version": rt.Version(),
				"items":   items,
			})
		}),
	}
}

func newSkillsGetCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		reference string
		listRefs  bool
		full      bool
	)
	const hint = "ello skills get <topic> [--reference <name> | --references | --full] [--json]"
	cmd := &cobra.Command{
		Use:   "get <topic>",
		Short: "Print live skill Markdown (filtered by active capabilities)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			rawTopic := args[0]
			topicName := strings.TrimSpace(rawTopic)
			modeCount := 0
			if cmd.Flags().Changed("reference") {
				modeCount++
			}
			if listRefs {
				modeCount++
			}
			if full {
				modeCount++
			}
			explicitJSON := cmd.Flags().Changed("json") && rt.Flags() != nil && rt.Flags().JSONMode

			if err := clictx.Check(
				clictx.NoControl("topic", rawTopic),
				clictx.Reject(topicName == "" || strings.Contains(topicName, "..") || strings.ContainsAny(topicName, `/\`), fmt.Sprintf("invalid topic name %q", rawTopic)),
				clictx.Reject(modeCount > 1, "--reference, --references, and --full are mutually exclusive."),
				clictx.When(cmd.Flags().Changed("reference"), func() error { return validateSkillRefArg(reference) }),
				clictx.Reject(!explicitJSON && rt.Flags() != nil && strings.TrimSpace(rt.Flags().Fields) != "", "--fields requires explicit --json on 'ello skills get'."),
			); err != nil {
				return err
			}

			bundle, err := skillsdata.Load()
			if err != nil {
				return clictx.RuntimeErr(
					output.CodeInternalError,
					err.Error(),
					"Rebuild the ello binary via 'make build'.",
					map[string]any{"reason": "skills_load_failed"},
				)
			}
			topic, ok := bundle.TopicByName(topicName)
			if !ok {
				avail := bundle.TopicNames()
				return clictx.NotFoundErr(
					output.CodeNotFound,
					fmt.Sprintf("Unknown skill topic %q.", topicName),
					fmt.Sprintf("Available topics: %s. Run 'ello skills list' to inspect all topics.", strings.Join(avail, ", ")),
					map[string]any{"entity": "skill", "topic": topicName, "available_topics": avail},
				)
			}

			return renderSkillTopic(cmd, rt, topic, reference, listRefs, full, explicitJSON, hint)
		}),
	}
	cmd.Flags().StringVar(&reference, "reference", "", "Load one topic reference (e.g. terminal-and-open or references/terminal-and-open.md)")
	cmd.Flags().BoolVar(&listRefs, "references", false, "List available reference manuals for this topic")
	cmd.Flags().BoolVar(&full, "full", false, "Emit the main guide followed by all visible references")
	return cmd
}

func validateSkillRefArg(raw string) error {
	if err := clictx.ValidateNoControlChars(raw, "--reference"); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("--reference must not be empty")
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "?#%") {
		return fmt.Errorf("--reference %q contains forbidden path or query characters", raw)
	}
	return nil
}

func renderSkillTopic(
	cmd *cobra.Command,
	rt *clictx.Runtime,
	topic skillsdata.Topic,
	reference string,
	listRefs bool,
	full bool,
	explicitJSON bool,
	hint string,
) error {
	if reference != "" {
		ref, ok := topic.ReferenceByName(reference)
		if !ok {
			caps := resolveSkillCapabilities(cmd, rt, topicNeedsDesktopProbe(topic, false))
			avail := visibleReferenceNames(topic, caps)
			return clictx.NotFoundErr(
				output.CodeNotFound,
				fmt.Sprintf("Unknown reference %q for topic %q.", reference, topic.Name),
				fmt.Sprintf("Available references for %s: %s. Run 'ello skills get %s --references'.", topic.Name, strings.Join(avail, ", "), topic.Name),
				map[string]any{"entity": "skill_reference", "topic": topic.Name, "reference": reference, "available_references": avail},
			)
		}
		caps := resolveSkillCapabilities(cmd, rt, hasCapabilityMarker(ref.Content, "desktop-ui"))
		filtered := filterCapabilities(ref.Content, caps)
		if strings.TrimSpace(filtered) == "" {
			return clictx.NotFoundErr(
				output.CodeNotFound,
				fmt.Sprintf("Reference %q is not available under current runtime capabilities.", ref.Name),
				fmt.Sprintf("Run 'ello skills get %s --references' to list references active in this environment. Usage: %s", topic.Name, hint),
				map[string]any{"entity": "skill_reference", "reason": "reference_unavailable", "topic": topic.Name, "reference": ref.Name, "capabilities": caps},
			)
		}
		return writeSkillOutput(cmd, rt, topic.Name, ref.Name, caps, filtered, explicitJSON)
	}

	if listRefs {
		caps := resolveSkillCapabilities(cmd, rt, topicNeedsDesktopProbe(topic, false))
		visible := visibleReferences(topic, caps)
		if explicitJSON {
			items := make([]map[string]any, 0, len(visible))
			for _, ref := range visible {
				items = append(items, map[string]any{
					"name": ref.Name,
					"path": ref.Path,
				})
			}
			return rt.WriteResult(cmd, map[string]any{
				"ok":           true,
				"topic":        topic.Name,
				"reference":    "",
				"capabilities": caps,
				"references":   items,
			})
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "# %s References\n\n", topic.Name)
		if len(visible) == 0 {
			sb.WriteString("(no references available for this topic)\n")
		} else {
			for _, ref := range visible {
				fmt.Fprintf(&sb, "- `%s` (`%s`)\n", ref.Name, ref.Path)
			}
		}
		_, err := fmt.Fprint(rt.Out(), sb.String())
		return err
	}

	if full {
		caps := resolveSkillCapabilities(cmd, rt, topicNeedsDesktopProbe(topic, true))
		parts := make([]string, 0, 1+len(topic.References))
		if guide := strings.TrimSpace(filterCapabilities(topic.Guide, caps)); guide != "" {
			parts = append(parts, guide)
		}
		for _, ref := range topic.References {
			if body := strings.TrimSpace(filterCapabilities(ref.Content, caps)); body != "" {
				parts = append(parts, body)
			}
		}
		combined := strings.Join(parts, "\n\n---\n\n")
		if combined != "" {
			combined += "\n"
		}
		return writeSkillOutput(cmd, rt, topic.Name, "", caps, combined, explicitJSON)
	}

	// Default mode: render main guide filtered by active capabilities.
	caps := resolveSkillCapabilities(cmd, rt, hasCapabilityMarker(topic.Guide, "desktop-ui"))
	filtered := filterCapabilities(topic.Guide, caps)
	return writeSkillOutput(cmd, rt, topic.Name, "", caps, filtered, explicitJSON)
}

func writeSkillOutput(
	cmd *cobra.Command,
	rt *clictx.Runtime,
	topicName, refName string,
	caps SkillCapabilities,
	content string,
	explicitJSON bool,
) error {
	if explicitJSON {
		return rt.WriteResult(cmd, map[string]any{
			"ok":           true,
			"topic":        topicName,
			"reference":    refName,
			"capabilities": caps,
			"content":      content,
		})
	}
	_, err := fmt.Fprint(rt.Out(), content)
	return err
}

func topicNeedsDesktopProbe(topic skillsdata.Topic, includeGuide bool) bool {
	if includeGuide && hasCapabilityMarker(topic.Guide, "desktop-ui") {
		return true
	}
	for _, ref := range topic.References {
		if hasCapabilityMarker(ref.Content, "desktop-ui") {
			return true
		}
	}
	return false
}

func visibleReferences(topic skillsdata.Topic, caps SkillCapabilities) []skillsdata.Reference {
	out := make([]skillsdata.Reference, 0, len(topic.References))
	for _, ref := range topic.References {
		if strings.TrimSpace(filterCapabilities(ref.Content, caps)) != "" {
			out = append(out, ref)
		}
	}
	return out
}

func visibleReferenceNames(topic skillsdata.Topic, caps SkillCapabilities) []string {
	refs := visibleReferences(topic, caps)
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ref.Name)
	}
	return out
}

// resolveSkillCapabilities determines active capability gates with zero
// blocking on offline or unreachable servers:
//   - bot-session: local detection via IsAgentRunEnv (0ms)
//   - host-admin: local detection via !IsHostRestricted (0ms; always false in Agent Runs)
//   - desktop-ui: honors ELLO_DESKTOP_AVAILABLE=1|0; otherwise fires at most
//     one 300ms-bounded GET /healthz probe only when the document contains a
//     desktop-ui capability marker, falling back silently to false on any error.
func resolveSkillCapabilities(cmd *cobra.Command, rt *clictx.Runtime, needsDesktopProbe bool) SkillCapabilities {
	return SkillCapabilities{
		DesktopUI:  resolveDesktopUICapability(cmd, rt, needsDesktopProbe),
		BotSession: rt.IsAgentRunEnv(cmd),
		HostAdmin:  !rt.IsHostRestricted(cmd),
	}
}

func resolveDesktopUICapability(cmd *cobra.Command, rt *clictx.Runtime, needsProbe bool) bool {
	if rawEnv, ok := os.LookupEnv("ELLO_DESKTOP_AVAILABLE"); ok {
		switch strings.ToLower(strings.TrimSpace(rawEnv)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	if !needsProbe {
		return false
	}
	baseURL := rt.ControlPlaneURL(cmd)
	if strings.TrimSpace(baseURL) == "" {
		return false
	}
	if err := clictx.ValidateNoControlChars(baseURL, "--base-url"); err != nil {
		return false
	}
	tr, err := transport.NewClient(transport.Config{
		BaseURL: baseURL,
		Timeout: desktopProbeTimeout,
	})
	if err != nil {
		return false
	}
	baseCtx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		baseCtx = cmd.Context()
	}
	probeCtx, cancel := context.WithTimeout(baseCtx, desktopProbeTimeout)
	defer cancel()

	hz, err := api.NewClient(tr).Healthz(probeCtx)
	if err != nil || hz == nil {
		return false
	}
	return hz.DesktopOnline
}

// hasCapabilityMarker reports whether doc mentions capName inside any
// `<!-- capability: ... -->` directive.
func hasCapabilityMarker(doc, capName string) bool {
	target := strings.ToLower(strings.TrimSpace(capName))
	if target == "" {
		return false
	}
	for _, line := range strings.Split(doc, "\n") {
		m := capOpenTagRe.FindStringSubmatch(line)
		if len(m) != 2 {
			continue
		}
		for _, tok := range splitCapabilityTerms(m[1]) {
			clean := strings.TrimSpace(strings.TrimPrefix(tok, "!"))
			clean = strings.TrimSpace(strings.TrimPrefix(clean, "not "))
			if strings.EqualFold(clean, target) {
				return true
			}
		}
	}
	return false
}

// filterCapabilities evaluates `<!-- capability: <expr> --> ... <!-- /capability -->`
// blocks against caps, stripping marker lines, removing disabled sections, and
// collapsing excess consecutive blank lines.
func filterCapabilities(doc string, caps SkillCapabilities) string {
	norm := strings.ReplaceAll(doc, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	type frame struct {
		visible bool
	}
	stack := make([]frame, 0, 4)
	kept := make([]string, 0, len(lines))

	isVisible := func() bool {
		for _, f := range stack {
			if !f.visible {
				return false
			}
		}
		return true
	}

	for _, line := range lines {
		if m := capOpenTagRe.FindStringSubmatch(line); len(m) == 2 {
			stack = append(stack, frame{visible: evalCapabilityExpr(m[1], caps)})
			continue
		}
		if capCloseTagRe.MatchString(line) {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if isVisible() {
			kept = append(kept, line)
		}
	}

	renumbered := renumberMarkdownSections(kept)
	collapsed := collapseExcessBlankLines(renumbered)
	trimmed := strings.TrimSpace(strings.Join(collapsed, "\n"))
	if trimmed == "" {
		return ""
	}
	return trimmed + "\n"
}

// renumberMarkdownSections re-sequences numbered Markdown section headings
// (e.g. `## 1. ...`, `## 2. ...`) after capability blocks are removed so
// headless or scoped manuals never skip heading numbers, while ignoring lines
// inside fenced code blocks.
func renumberMarkdownSections(lines []string) []string {
	out := make([]string, len(lines))
	copy(out, lines)

	var (
		inFence    bool
		fenceDelim string
		counters   [7]int
	)
	for i, line := range out {
		trimmed := strings.TrimSpace(line)
		if fence := leadingFenceDelimiter(trimmed); fence != "" {
			if !inFence {
				inFence = true
				fenceDelim = fence
			} else if strings.HasPrefix(trimmed, fenceDelim) {
				inFence = false
				fenceDelim = ""
			}
			continue
		}
		if inFence {
			continue
		}
		if m := numberedHeadingRe.FindStringSubmatch(line); len(m) == 5 {
			level := len(m[2])
			counters[level]++
			for sub := level + 1; sub < len(counters); sub++ {
				counters[sub] = 0
			}
			out[i] = fmt.Sprintf("%s%s %d. %s", m[1], m[2], counters[level], m[4])
			continue
		}
		if m := markdownHeadingRe.FindStringSubmatch(line); len(m) == 2 {
			level := len(m[1])
			for sub := level + 1; sub < len(counters); sub++ {
				counters[sub] = 0
			}
		}
	}
	return out
}

func leadingFenceDelimiter(trimmed string) string {
	if strings.HasPrefix(trimmed, "```") {
		return "```"
	}
	if strings.HasPrefix(trimmed, "~~~") {
		return "~~~"
	}
	return ""
}

func evalCapabilityExpr(expr string, caps SkillCapabilities) bool {
	terms := splitCapabilityTerms(expr)
	if len(terms) == 0 {
		return false
	}
	for _, rawTerm := range terms {
		term := strings.TrimSpace(rawTerm)
		if term == "" {
			continue
		}
		negated := false
		if strings.HasPrefix(term, "!") {
			negated = true
			term = strings.TrimSpace(strings.TrimPrefix(term, "!"))
		} else if len(term) >= 4 && strings.EqualFold(term[:4], "not ") {
			negated = true
			term = strings.TrimSpace(term[4:])
		}
		ok := caps.isEnabled(term)
		if negated {
			ok = !ok
		}
		if !ok {
			return false
		}
	}
	return true
}

func splitCapabilityTerms(expr string) []string {
	parts := strings.Split(expr, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func collapseExcessBlankLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	blankRun := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, line)
	}
	return out
}
