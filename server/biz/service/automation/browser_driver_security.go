package automation

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// allowedDriverEnvKeys enumerates the minimal OS runtime environment variables
// forwarded to headless browser driver subprocesses. Parent secrets, API keys,
// tokens, and ELLO_* configuration variables are stripped by default.
var allowedDriverEnvKeys = map[string]struct{}{
	"PATH":                     {},
	"HOME":                     {},
	"TMP":                      {},
	"TMPDIR":                   {},
	"TEMP":                     {},
	"LANG":                     {},
	"LC_ALL":                   {},
	"LC_CTYPE":                 {},
	"TZ":                       {},
	"TERM":                     {},
	"NO_COLOR":                 {},
	"SSL_CERT_FILE":            {},
	"SSL_CERT_DIR":             {},
	"NODE_EXTRA_CA_CERTS":      {},
	"SYSTEMROOT":               {},
	"WINDIR":                   {},
	"COMSPEC":                  {},
	"PATHEXT":                  {},
	"USERPROFILE":              {},
	"HOMEDRIVE":                {},
	"HOMEPATH":                 {},
	"LOCALAPPDATA":             {},
	"APPDATA":                  {},
	"PROGRAMDATA":              {},
	"PROGRAMFILES":             {},
	"PROGRAMFILES(X86)":        {},
	"COMMONPROGRAMFILES":       {},
	"NUMBER_OF_PROCESSORS":     {},
	"OS":                       {},
	"PROCESSOR_ARCHITECTURE":   {},
	"USER":                     {},
	"LOGNAME":                  {},
	"SHELL":                    {},
	"DISPLAY":                  {},
	"WAYLAND_DISPLAY":          {},
	"DBUS_SESSION_BUS_ADDRESS": {},
	"XAUTHORITY":               {},
	"XDG_RUNTIME_DIR":          {},
	"XDG_CONFIG_HOME":          {},
	"XDG_CACHE_HOME":           {},
	"XDG_DATA_HOME":            {},
	"XDG_STATE_HOME":           {},
}

var allowedScrollDirections = map[string]struct{}{
	"up":    {},
	"down":  {},
	"left":  {},
	"right": {},
}

var allowedDialogActions = map[string]struct{}{
	"accept":  {},
	"dismiss": {},
}

// buildCleanDriverEnv filters parentEnv down to the strict allowlist of minimal
// OS runtime variables so parent credentials and ELLO_* secrets never leak into
// headless browser child processes.
func buildCleanDriverEnv(parentEnv []string) []string {
	clean := make([]string, 0, len(allowedDriverEnvKeys))
	for _, entry := range parentEnv {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(entry[:eq])
		if _, ok := allowedDriverEnvKeys[key]; !ok {
			continue
		}
		clean = append(clean, entry)
	}
	return clean
}

func validateDriverBaseArgs(cdpWSURL, profileDir string) error {
	if cdpWSURL != "" {
		if err := validateDriverArg("cdp_ws_url", cdpWSURL); err != nil {
			return err
		}
		parsed, err := url.Parse(cdpWSURL)
		if err != nil || (parsed.Scheme != "ws" && parsed.Scheme != "wss" && parsed.Scheme != "http" && parsed.Scheme != "https") {
			return errno.ValidationError.WithMessage("Invalid CDP endpoint URL.")
		}
	}
	if profileDir != "" {
		if err := validateDriverArg("profile_dir", profileDir); err != nil {
			return err
		}
	}
	return nil
}

// validateDriverArg rejects control characters and leading '-' / '--' CLI flag
// injection payloads on arguments passed to the headless browser CLI.
func validateDriverArg(field, raw string) error {
	if raw == "" {
		return nil
	}
	if hasControlChar(raw) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Driver argument %q must not contain control characters.", field),
		)
	}
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "-") {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Driver argument %q must not start with '-' (CLI flag injection blocked).", field),
		)
	}
	return nil
}

func validateDriverDirection(raw string) (string, error) {
	dir := strings.ToLower(strings.TrimSpace(raw))
	if dir == "" {
		return "down", nil
	}
	if _, ok := allowedScrollDirections[dir]; !ok {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported scroll direction %q; expected one of up, down, left, right.", raw),
		)
	}
	return dir, nil
}

func validateDriverDialogAction(raw string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(raw))
	if act == "" {
		return "accept", nil
	}
	if _, ok := allowedDialogActions[act]; !ok {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported dialog action %q; expected accept or dismiss.", raw),
		)
	}
	return act, nil
}

func validateDriverURLArg(field, raw string, allowAboutBlank bool) error {
	trimmed := strings.TrimSpace(raw)
	if err := validateDriverArg(field, trimmed); err != nil {
		return err
	}
	if strings.EqualFold(trimmed, "about:blank") {
		if allowAboutBlank {
			return nil
		}
		return errno.ValidationError.WithMessage(fmt.Sprintf("%q must not be about:blank.", field))
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid URL in %q.", field))
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https":
		if strings.TrimSpace(parsed.Host) == "" {
			return errno.ValidationError.WithMessage(fmt.Sprintf("URL in %q must include a host.", field))
		}
		return nil
	case "file":
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported URL scheme %q in %q.", scheme, field))
	}
}

func appendBeforeTerminator(subcmd []string, flags ...string) []string {
	if len(flags) == 0 {
		return subcmd
	}
	for i, arg := range subcmd {
		if arg == "--" {
			out := make([]string, 0, len(subcmd)+len(flags))
			out = append(out, subcmd[:i]...)
			out = append(out, flags...)
			out = append(out, subcmd[i:]...)
			return out
		}
	}
	return append(subcmd, flags...)
}

func buildActionSubcommand(req BrowserActionRequest, resolvedSecret string, hasSecret bool) ([]string, []byte, error) {
	target := targetSelector(req)
	if err := validateDriverArg("selector", target); err != nil {
		return nil, nil, err
	}
	switch req.Action {
	case ActionFill, ActionType:
		return buildFillTypeSubcommand(req, target, resolvedSecret, hasSecret)
	case ActionSnapshot:
		return buildSnapshotSubcommand(req, target), nil, nil
	case ActionGoto:
		return buildGotoSubcommand(req.URL)
	case ActionScreenshot:
		return buildScreenshotSubcommand(req.ExtraArgs), nil, nil
	default:
		sub, err := buildSimpleActionSubcommand(req, target)
		return sub, nil, err
	}
}

func buildFillTypeSubcommand(req BrowserActionRequest, target, resolvedSecret string, hasSecret bool) ([]string, []byte, error) {
	if hasSecret {
		return []string{string(req.Action), "--value-stdin", "--", target}, []byte(resolvedSecret), nil
	}
	val := derefStr(req.Value)
	if err := validateDriverArg("value", val); err != nil {
		return nil, nil, err
	}
	return []string{string(req.Action), "--", target, val}, nil, nil
}

func buildSnapshotSubcommand(req BrowserActionRequest, target string) []string {
	cmd := []string{"snapshot"}
	if req.EffectiveInteractiveOnly() {
		cmd = append(cmd, "-i")
	}
	if req.EffectiveCompact() {
		cmd = append(cmd, "-c")
	}
	if req.EffectiveDelta() {
		cmd = append(cmd, "--delta")
	}
	if target != "" {
		cmd = append(cmd, "--selector", target)
	}
	return cmd
}

func buildGotoSubcommand(rawURL *string) ([]string, []byte, error) {
	if rawURL == nil || strings.TrimSpace(*rawURL) == "" {
		return nil, nil, errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
	}
	if err := validateDriverURLArg("url", *rawURL, false); err != nil {
		return nil, nil, err
	}
	return []string{"open", "--", strings.TrimSpace(*rawURL)}, nil, nil
}

func buildScreenshotSubcommand(extra *BrowserActionExtraArgs) []string {
	cmd := []string{"screenshot"}
	if extra != nil && extra.Annotate {
		cmd = append(cmd, "--annotate")
	}
	return cmd
}

func buildSimpleActionSubcommand(req BrowserActionRequest, target string) ([]string, error) {
	switch req.Action {
	case ActionClick:
		return []string{"click", "--", target}, nil
	case ActionHover:
		return []string{"hover", "--", target}, nil
	case ActionSelect, ActionUpload:
		return buildTargetValueSubcommand(string(req.Action), target, derefStr(req.Value))
	case ActionPress:
		key := firstNonEmpty(derefStr(req.Key), derefStr(req.Value), "Enter")
		return buildSingleValueSubcommand("press", "key", key)
	case ActionScroll:
		return buildScrollSubcommand(req.ExtraArgs)
	case ActionWait:
		return buildWaitSubcommand(target, req.ExtraArgs), nil
	case ActionDialog:
		act, err := validateDriverDialogAction(derefStr(req.Value))
		if err != nil {
			return nil, err
		}
		return []string{"dialog", "--", act}, nil
	case ActionEval:
		return buildSingleValueSubcommand("eval", "value", derefStr(req.Value))
	default:
		return []string{"read"}, nil
	}
}

func buildTargetValueSubcommand(cmd, target, val string) ([]string, error) {
	if err := validateDriverArg("value", val); err != nil {
		return nil, err
	}
	return []string{cmd, "--", target, val}, nil
}

func buildSingleValueSubcommand(cmd, field, val string) ([]string, error) {
	if err := validateDriverArg(field, val); err != nil {
		return nil, err
	}
	return []string{cmd, "--", val}, nil
}

func buildScrollSubcommand(extra *BrowserActionExtraArgs) ([]string, error) {
	rawDir := ""
	amt := 400
	if extra != nil {
		rawDir = extra.Direction
		if extra.Amount > 0 {
			amt = extra.Amount
		}
	}
	dir, err := validateDriverDirection(rawDir)
	if err != nil {
		return nil, err
	}
	return []string{"scroll", "--", dir, strconv.Itoa(amt)}, nil
}

func buildWaitSubcommand(target string, extra *BrowserActionExtraArgs) []string {
	if target != "" {
		return []string{"wait", "--", target}
	}
	ms := 500
	if extra != nil && extra.MS > 0 {
		ms = extra.MS
	}
	return []string{"wait", "--", strconv.Itoa(ms)}
}

func targetSelector(req BrowserActionRequest) string {
	if req.Ref != nil && strings.TrimSpace(*req.Ref) != "" {
		return strings.TrimSpace(*req.Ref)
	}
	if req.Selector != nil {
		return strings.TrimSpace(*req.Selector)
	}
	return ""
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
