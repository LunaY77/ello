package automation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	safeProfileIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	botOwnerRe      = regexp.MustCompile(`^bot:[A-Za-z0-9._-]+$`)
	validActions    = map[BrowserActionKind]struct{}{
		ActionGoto: {}, ActionClick: {}, ActionFill: {}, ActionType: {},
		ActionSelect: {}, ActionPress: {}, ActionScroll: {}, ActionHover: {},
		ActionWait: {}, ActionUpload: {}, ActionDialog: {}, ActionEval: {},
		ActionRead: {}, ActionScreenshot: {}, ActionSnapshot: {},
	}
	windowsReservedProfileNames = map[string]struct{}{
		"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
		"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
		"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
		"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
		"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
	}
)

// ValidateProfileID enforces strict single-segment identifier syntax for
// browser profile IDs, rejecting traversal, Windows reserved names, and spaces.
func ValidateProfileID(profileID string) (string, error) {
	if profileID == "" || profileID != strings.TrimSpace(profileID) {
		return "", errno.InvalidProfileID.WithMessage("Browser profile_id must not be blank or padded with spaces.")
	}
	if !safeProfileIDRe.MatchString(profileID) {
		return "", errno.InvalidProfileID.
			WithMessage(fmt.Sprintf("Browser profile_id %q contains forbidden characters.", profileID)).
			WithDetails(map[string]string{"profile_id": profileID})
	}
	if _, reserved := windowsReservedProfileNames[strings.ToUpper(profileID)]; reserved {
		return "", errno.InvalidProfileID.
			WithMessage(fmt.Sprintf("Browser profile_id %q uses a reserved device name.", profileID)).
			WithDetails(map[string]string{"profile_id": profileID})
	}
	return profileID, nil
}

// ValidateProfileScope checks that scope is one of global, project, or bot.
func ValidateProfileScope(scope BrowserProfileScope) error {
	switch scope {
	case ProfileScopeGlobal, ProfileScopeProject, ProfileScopeBot:
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser profile scope_kind %q.", scope))
	}
}

// ValidateHostKind checks that hostKind is desktop or headless.
func ValidateHostKind(hostKind BrowserHostKind) error {
	switch hostKind {
	case HostKindDesktop, HostKindHeadless:
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser host_kind %q.", hostKind))
	}
}

// ValidateBrowserTabID enforces the canonical btab_ prefix for browser_tab_id.
func ValidateBrowserTabID(tabID string) (string, error) {
	cleaned := strings.TrimSpace(tabID)
	if !strings.HasPrefix(cleaned, constants.PrefixBrowserTab) || len(cleaned) <= len(constants.PrefixBrowserTab) {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("browser_tab_id must start with %q, got %q.", constants.PrefixBrowserTab, tabID),
		)
	}
	return cleaned, nil
}

// ValidateOpenedBy enforces that tab ownership actors are either "user" or
// "bot:<id>".
func ValidateOpenedBy(actor string) (string, error) {
	cleaned := strings.TrimSpace(actor)
	if cleaned == "user" || botOwnerRe.MatchString(cleaned) {
		return cleaned, nil
	}
	return "", errno.ValidationError.WithMessage(fmt.Sprintf("opened_by must be 'user' or 'bot:<id>', got %q.", actor))
}

// ValidateActionKind verifies that action is a supported browser action.
func ValidateActionKind(action BrowserActionKind) error {
	if _, ok := validActions[action]; !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported browser action %q.", action))
	}
	return nil
}

// Validate checks single-step browser action invariants and navigation URLs.
func (r BrowserActionRequest) Validate(allowedRoots []string) error {
	if err := ValidateActionKind(r.Action); err != nil {
		return err
	}
	if err := r.validateSecretFields(); err != nil {
		return err
	}
	if err := r.validateActionURL(allowedRoots); err != nil {
		return err
	}
	if r.ExpectURL != nil && strings.TrimSpace(*r.ExpectURL) != "" {
		if err := ValidateNavigationURL(*r.ExpectURL, allowedRoots, true); err != nil {
			return err
		}
	}
	if r.ExtraArgs != nil && strings.TrimSpace(r.ExtraArgs.Direction) != "" {
		if _, err := validateDriverDirection(r.ExtraArgs.Direction); err != nil {
			return err
		}
	}
	if r.TimeoutMS != 0 && (r.TimeoutMS < 100 || r.TimeoutMS > 120_000) {
		return errno.ValidationError.WithMessage("timeout_ms must be between 100 and 120000.")
	}
	return nil
}

func (r BrowserActionRequest) validateSecretFields() error {
	if r.SecretRef == nil {
		return nil
	}
	if r.Value != nil {
		return errno.ValidationError.WithMessage("Cannot specify both plaintext 'value' and 'secret_ref' in the same action.")
	}
	if strings.TrimSpace(r.SecretRef.SecretRef) == "" {
		return errno.ValidationError.WithMessage("secret_ref must not be empty.")
	}
	if r.Action != ActionFill && r.Action != ActionType {
		return errno.ValidationError.WithMessage("'secret_ref' is only permitted for 'fill' or 'type' actions.")
	}
	return nil
}

func (r BrowserActionRequest) validateActionURL(allowedRoots []string) error {
	if r.Action == ActionGoto {
		if r.URL == nil || strings.TrimSpace(*r.URL) == "" {
			return errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
		}
		return ValidateNavigationURL(*r.URL, allowedRoots, false)
	}
	if r.URL != nil && strings.TrimSpace(*r.URL) != "" {
		return ValidateNavigationURL(*r.URL, allowedRoots, false)
	}
	return nil
}

// Validate checks batch step count, expect_url, and validates every step.
func (b BrowserBatchRequest) Validate(allowedRoots []string) error {
	if len(b.Steps) == 0 || len(b.Steps) > 50 {
		return errno.ValidationError.WithMessage("Batch request requires between 1 and 50 steps.")
	}
	if b.ExpectURL != nil && strings.TrimSpace(*b.ExpectURL) != "" {
		if err := ValidateNavigationURL(*b.ExpectURL, allowedRoots, true); err != nil {
			return err
		}
	}
	for i, step := range b.Steps {
		if err := step.Validate(allowedRoots); err != nil {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid batch step[%d]: %v", i, err))
		}
	}
	return nil
}

// RejectBrowserPageIDJSON scans arbitrary JSON recursively and returns 422
// VALIDATION_ERROR if any object contains "browser_page_id" in any letter case.
func RejectBrowserPageIDJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	return scanJSONForForbiddenKey(trimmed)
}

func scanJSONForForbiddenKey(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil
		}
		for k, v := range obj {
			if strings.EqualFold(k, "browser_page_id") {
				return errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
			}
			if err := scanJSONForForbiddenKey(v); err != nil {
				return err
			}
		}
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil
		}
		for _, item := range arr {
			if err := scanJSONForForbiddenKey(item); err != nil {
				return err
			}
		}
	}
	return nil
}
