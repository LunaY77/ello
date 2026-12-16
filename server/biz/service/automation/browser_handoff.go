package automation

import (
	"net/url"
	"regexp"
	"strings"
)

// HandoffCategory identifies one of the 18 browser boundary conditions that
// require human intervention and pause automated agent execution.
type HandoffCategory string

// All 18 supported browser human-handoff categories.
const (
	HandoffPasskeyWebAuthn           HandoffCategory = "passkey_webauthn"
	HandoffOAuthSSO                  HandoffCategory = "oauth_sso"
	HandoffTwoFactorOTP              HandoffCategory = "two_factor_otp"
	HandoffCaptchaTurnstile          HandoffCategory = "captcha_turnstile"
	HandoffPaymentCheckout           HandoffCategory = "payment_checkout"
	HandoffFilePicker                HandoffCategory = "file_picker"
	HandoffOSPermissionNotifications HandoffCategory = "os_permission_notifications"
	HandoffOSPermissionGeolocation   HandoffCategory = "os_permission_geolocation"
	HandoffOSPermissionCamera        HandoffCategory = "os_permission_camera"
	HandoffOSPermissionMicrophone    HandoffCategory = "os_permission_microphone"
	HandoffOSPermissionClipboard     HandoffCategory = "os_permission_clipboard"
	HandoffOSPermissionUSBBluetooth  HandoffCategory = "os_permission_usb_bluetooth"
	HandoffOSPermissionLocalNetwork  HandoffCategory = "os_permission_local_network"
	HandoffPasswordManagerDialog     HandoffCategory = "password_manager_dialog"
	HandoffLoginWall                 HandoffCategory = "login_wall"
	HandoffNativeDialogPrint         HandoffCategory = "native_dialog_print"
	HandoffCertificateClientAuth     HandoffCategory = "certificate_client_auth"
	HandoffManualTakeover            HandoffCategory = "manual_takeover"
)

// HandoffDetection describes a matched human-handoff boundary event.
type HandoffDetection struct {
	Category       HandoffCategory       `json:"category"`
	InboxReason    string                `json:"inbox_reason"`
	RealtimeReason RealtimeHandoffReason `json:"realtime_reason"`
	Origin         string                `json:"origin"`
	MatchedSignal  string                `json:"matched_signal"`
	Instruction    string                `json:"instruction"`
}

// HandoffSignals holds strongly typed driver/host handoff hints extracted from
// browser RPC or subprocess responses.
type HandoffSignals struct {
	ExplicitValues []string
	ActiveFlags    map[string]bool
}

// HandoffDetectInput aggregates all inspection channels evaluated by HandoffDetector.
type HandoffDetectInput struct {
	URL          string
	Title        string
	SnapshotText string
	OutputText   string
	ErrorText    string
	Signals      HandoffSignals
}

type handoffSpec struct {
	category       HandoffCategory
	inboxReason    string
	realtimeReason RealtimeHandoffReason
	instructionFmt string
	signalKeys     []string
	signalValues   []string
	urlPatterns    []*regexp.Regexp
	textPatterns   []*regexp.Regexp
}

func ci(pattern string) *regexp.Regexp {
	return regexp.MustCompile("(?i)" + pattern)
}

var allHandoffSpecs = []handoffSpec{
	{
		category:       HandoffPasskeyWebAuthn,
		inboxReason:    "passkey",
		realtimeReason: RealtimeReasonPasskey,
		instructionFmt: "Complete Passkey / WebAuthn biometric verification on %s, then click Resume.",
		signalKeys:     []string{"passkey_request", "passkeyRequest", "webauthn_prompt"},
		signalValues:   []string{"passkey", "passkey_webauthn", "webauthn", "fido2"},
		urlPatterns:    []*regexp.Regexp{ci(`/(?:webauthn|passkey|fido2)(?:/|$|\?)`)},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:passkey|webauthn|fido2|security\s+key|touch\s+id|face\s+id|windows\s+hello)\b`),
			ci(`verify\s+your\s+identity\s+with\s+(?:a\s+)?(?:passkey|biometric)`),
		},
	},
	{
		category:       HandoffOAuthSSO,
		inboxReason:    "login",
		realtimeReason: RealtimeReasonLogin,
		instructionFmt: "Complete OAuth / SSO sign-in consent on %s, then click Resume.",
		signalKeys:     []string{"oauth_prompt", "sso_redirect"},
		signalValues:   []string{"oauth", "oauth_sso", "sso", "saml"},
		urlPatterns: []*regexp.Regexp{
			ci(`accounts\.google\.com/(?:o/oauth2|signin|v3/signin)`),
			ci(`github\.com/login/oauth/authorize`),
			ci(`login\.microsoftonline\.com/`),
			ci(`\.okta\.com/(?:oauth2|app/|login)`),
			ci(`/oauth2?/(?:authorize|consent)|/saml2?/(?:sso|login)`),
		},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:single\s+sign-?on|continue\s+with\s+(?:google|github|microsoft|okta|sso))\b`),
			ci(`authorize\s+application|grant\s+oauth\s+access`),
		},
	},
	{
		category:       HandoffTwoFactorOTP,
		inboxReason:    "2fa",
		realtimeReason: RealtimeReasonLogin,
		instructionFmt: "Enter your 2FA / OTP verification code on %s, then click Resume.",
		signalKeys:     []string{"otp_required", "two_factor_prompt"},
		signalValues:   []string{"2fa", "two_factor_otp", "mfa", "otp", "totp"},
		urlPatterns:    []*regexp.Regexp{ci(`/(?:2fa|mfa|two-factor|otp|verify-code)(?:/|$|\?)`)},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:two-?factor|2fa|multi-?factor|mfa|authenticator\s+app|one-?time\s+(?:code|passcode|password))\b`),
			ci(`\b(?:enter\s+(?:the\s+)?6-?digit\s+code|verification\s+code|sms\s+code)\b`),
		},
	},
	{
		category:       HandoffCaptchaTurnstile,
		inboxReason:    "captcha",
		realtimeReason: RealtimeReasonCaptcha,
		instructionFmt: "Complete the CAPTCHA / human verification challenge on %s, then click Resume.",
		signalKeys:     []string{"captcha_detected", "turnstile_challenge"},
		signalValues:   []string{"captcha", "captcha_turnstile", "recaptcha", "hcaptcha", "turnstile"},
		urlPatterns: []*regexp.Regexp{
			ci(`/cdn-cgi/challenge-platform`),
			ci(`challenges\.cloudflare\.com`),
			ci(`(?:recaptcha|hcaptcha|arkoselabs|funcaptcha)`),
		},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:recaptcha|hcaptcha|cloudflare\s+turnstile|captcha|arkose)\b`),
			ci(`verify\s+you\s+are\s+human|i['’]?m\s+not\s+a\s+robot|checking\s+if\s+the\s+site\s+connection\s+is\s+secure`),
		},
	},
	{
		category:       HandoffPaymentCheckout,
		inboxReason:    "payment",
		realtimeReason: RealtimeReasonPayment,
		instructionFmt: "Review and confirm payment / checkout details on %s, then click Resume.",
		signalKeys:     []string{"payment_checkout", "payment_request"},
		signalValues:   []string{"payment", "payment_checkout", "checkout", "3ds", "billing"},
		urlPatterns: []*regexp.Regexp{
			ci(`checkout\.stripe\.com`),
			ci(`paypal\.com/(?:checkoutnow|cgi-bin/webscr)`),
			ci(`/(?:checkout|payment|billing/pay|3d-?secure)(?:/|$|\?)`),
		},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:credit\s+card\s+number|card\s+number|cvv|cvc|3d\s+secure|complete\s+purchase|pay\s+now)\b`),
			ci(`\b(?:apple\s+pay|google\s+pay|stripe\s+checkout|place\s+order)\b`),
		},
	},
	{
		category:       HandoffFilePicker,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Select the local file in the file picker on %s (or supply an upload path), then click Resume.",
		signalKeys:     []string{"file_chooser_opened", "fileChooserOpened"},
		signalValues:   []string{"file_picker", "file_chooser", "browser_file_chooser_opened"},
		textPatterns:   []*regexp.Regexp{ci(`browser_file_chooser_opened|native\s+file\s+(?:chooser|picker)\s+opened`)},
	},
	{
		category:       HandoffOSPermissionNotifications,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the browser notifications permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_notifications"},
		signalValues:   []string{"notifications", "os_permission_notifications"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+show\s+notifications|permission_prompt:\s*notifications`)},
	},
	{
		category:       HandoffOSPermissionGeolocation,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the browser geolocation permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_geolocation"},
		signalValues:   []string{"location", "geolocation", "os_permission_geolocation"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+know\s+your\s+location|permission_prompt:\s*(?:geo)?location`)},
	},
	{
		category:       HandoffOSPermissionCamera,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the camera access permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_camera"},
		signalValues:   []string{"camera", "os_permission_camera"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+use\s+your\s+camera|permission_prompt:\s*camera`)},
	},
	{
		category:       HandoffOSPermissionMicrophone,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the microphone access permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_microphone"},
		signalValues:   []string{"microphone", "os_permission_microphone"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+use\s+your\s+microphone|permission_prompt:\s*microphone`)},
	},
	{
		category:       HandoffOSPermissionClipboard,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the clipboard access permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_clipboard"},
		signalValues:   []string{"clipboard", "clipboard_read", "os_permission_clipboard"},
		textPatterns:   []*regexp.Regexp{ci(`see\s+text\s+and\s+images\s+copied\s+to\s+the\s+clipboard|permission_prompt:\s*clipboard`)},
	},
	{
		category:       HandoffOSPermissionUSBBluetooth,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Approve or dismiss the USB / Bluetooth hardware device chooser on %s, then click Resume.",
		signalKeys:     []string{"permission_usb", "permission_bluetooth"},
		signalValues:   []string{"usb", "bluetooth", "hid", "serial", "os_permission_usb_bluetooth"},
		textPatterns: []*regexp.Regexp{
			ci(`wants\s+to\s+connect\s+to\s+a\s+(?:usb|bluetooth|hid|serial)\s+device`),
			ci(`permission_prompt:\s*(?:usb|bluetooth|hid|serial)`),
		},
	},
	{
		category:       HandoffOSPermissionLocalNetwork,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the local network / screen sharing permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_local_network", "permission_screen_share"},
		signalValues:   []string{"local_network_access", "screen_share", "midi", "permission_prompt", "os_permission_local_network"},
		textPatterns:   []*regexp.Regexp{ci(`local\s+network\s+access|choose\s+what\s+to\s+share|permission_prompt:\s*(?:local_network|screen_share|midi)`)},
	},
	{
		category:       HandoffPasswordManagerDialog,
		inboxReason:    "login",
		realtimeReason: RealtimeReasonLogin,
		instructionFmt: "Handle the password manager / credential autofill dialog on %s, then click Resume.",
		signalKeys:     []string{"password_manager_dialog", "credential_prompt"},
		signalValues:   []string{"password_manager", "password_manager_dialog", "autofill_password"},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:save\s+password\??|unlock\s+(?:1password|bitwarden|keychain|vault)|use\s+saved\s+password)\b`),
			ci(`password\s+manager\s+(?:dialog|prompt)`),
		},
	},
	{
		category:       HandoffLoginWall,
		inboxReason:    "login",
		realtimeReason: RealtimeReasonLogin,
		instructionFmt: "Sign in to %s manually in the browser tab, then click Resume.",
		signalKeys:     []string{"login_required", "auth_wall"},
		signalValues:   []string{"login", "login_wall", "auth_required"},
		urlPatterns:    []*regexp.Regexp{ci(`/(?:login|signin|sign-in|auth/login)(?:/|$|\?)`)},
		textPatterns:   []*regexp.Regexp{ci(`\b(?:sign\s+in\s+to\s+continue|please\s+log\s+in\s+to\s+continue|session\s+expired.*sign\s+in)\b`)},
	},
	{
		category:       HandoffNativeDialogPrint,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Handle the native print or external application launch dialog on %s, then click Resume.",
		signalKeys:     []string{"blocked_print", "blockedPrint", "external_protocol"},
		signalValues:   []string{"print", "native_dialog_print", "external_protocol", "protocol_handler"},
		textPatterns:   []*regexp.Regexp{ci(`blocked_print|window\.print\(\)\s+blocked|open\s+external\s+application\s+handler`)},
	},
	{
		category:       HandoffCertificateClientAuth,
		inboxReason:    "permission",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Select the TLS client certificate or confirm security warning on %s, then click Resume.",
		signalKeys:     []string{"client_cert_prompt", "certificate_error"},
		signalValues:   []string{"client_cert", "certificate_client_auth", "mtls", "cert_interstitial"},
		textPatterns:   []*regexp.Regexp{ci(`select\s+a\s+certificate|err_cert_|your\s+connection\s+is\s+not\s+private|client\s+certificate\s+required`)},
	},
	{
		category:       HandoffManualTakeover,
		inboxReason:    "other",
		realtimeReason: RealtimeReasonOther,
		instructionFmt: "Human control is active on %s; finish your edits and click Resume when ready.",
		signalKeys:     []string{"manual_takeover", "user_in_control"},
		signalValues:   []string{"manual_takeover", "user_in_control", "human_takeover"},
		textPatterns:   []*regexp.Regexp{ci(`manual_takeover|user_in_control|EGO_TASK_SPACE_USER_IN_CONTROL`)},
	},
}

// HandoffDetector inspects structured driver signals, URLs, and page content
// across all 18 human-handoff categories.
type HandoffDetector struct {
	specs []handoffSpec
}

// NewHandoffDetector constructs a HandoffDetector covering all 18 categories.
func NewHandoffDetector() *HandoffDetector {
	return &HandoffDetector{specs: allHandoffSpecs}
}

// SupportedCategories returns a copy of all 18 supported HandoffCategory values.
func (d *HandoffDetector) SupportedCategories() []HandoffCategory {
	out := make([]HandoffCategory, len(d.specs))
	for i, spec := range d.specs {
		out[i] = spec.category
	}
	return out
}

// Detect evaluates signals, URL, and text content in priority order and returns
// the first matched HandoffDetection or nil when no boundary is hit.
func (d *HandoffDetector) Detect(in HandoffDetectInput) *HandoffDetection {
	origin := ExtractOrigin(in.URL)
	if hit := d.matchSignals(in.Signals, origin); hit != nil {
		return hit
	}
	if hit := d.matchURL(in.URL, origin); hit != nil {
		return hit
	}
	parts := make([]string, 0, 4)
	for _, s := range []string{in.Title, in.SnapshotText, in.OutputText, in.ErrorText} {
		if strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return d.matchText(strings.Join(parts, "\n"), origin)
}

func (d *HandoffDetector) matchSignals(signals HandoffSignals, origin string) *HandoffDetection {
	if hit := d.matchExplicitSignals(signals.ExplicitValues, origin); hit != nil {
		return hit
	}
	return d.matchFlagSignals(signals.ActiveFlags, origin)
}

func (d *HandoffDetector) matchExplicitSignals(values []string, origin string) *HandoffDetection {
	if len(values) == 0 {
		return nil
	}
	for _, spec := range d.specs {
		for _, rawVal := range values {
			norm := strings.ToLower(strings.TrimSpace(rawVal))
			if norm != "" && (norm == string(spec.category) || containsString(spec.signalValues, norm)) {
				return buildDetection(spec, origin, "signal:"+norm)
			}
		}
	}
	return nil
}

func (d *HandoffDetector) matchFlagSignals(flags map[string]bool, origin string) *HandoffDetection {
	if len(flags) == 0 {
		return nil
	}
	for _, spec := range d.specs {
		for _, k := range spec.signalKeys {
			if flags[k] {
				return buildDetection(spec, origin, "signal:"+k)
			}
		}
	}
	return nil
}

func (d *HandoffDetector) matchURL(rawURL, origin string) *HandoffDetection {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil
	}
	cleanURL := parsed.Scheme + "://" + parsed.Host + parsed.Path
	for _, spec := range d.specs {
		for _, pat := range spec.urlPatterns {
			if pat.MatchString(cleanURL) {
				return buildDetection(spec, origin, "url:"+string(spec.category))
			}
		}
	}
	return nil
}

func (d *HandoffDetector) matchText(combined, origin string) *HandoffDetection {
	for _, spec := range d.specs {
		for _, pat := range spec.textPatterns {
			if pat.MatchString(combined) {
				return buildDetection(spec, origin, "content:"+string(spec.category))
			}
		}
	}
	return nil
}

func buildDetection(spec handoffSpec, origin, matchedSignal string) *HandoffDetection {
	return &HandoffDetection{
		Category:       spec.category,
		InboxReason:    spec.inboxReason,
		RealtimeReason: spec.realtimeReason,
		Origin:         origin,
		MatchedSignal:  matchedSignal,
		Instruction:    strings.ReplaceAll(spec.instructionFmt, "%s", origin),
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
