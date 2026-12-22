package browser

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

// HandoffDetection describes a matched human-handoff boundary event with
// end-user readable labels and initiating actor attribution metadata.
type HandoffDetection struct {
	Category           HandoffCategory       `json:"category"`
	Reason             string                `json:"reason"`
	ReasonLabel        string                `json:"reason_label"`
	InboxReason        string                `json:"inbox_reason"`
	RealtimeReason     RealtimeHandoffReason `json:"realtime_reason"`
	Origin             string                `json:"origin"`
	Domain             string                `json:"domain,omitempty"`
	TriggerAction      string                `json:"trigger_action,omitempty"`
	TriggerSelector    string                `json:"trigger_selector,omitempty"`
	MatchedRule        string                `json:"matched_rule,omitempty"`
	InitiatedByBotID   string                `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName string                `json:"initiated_by_bot_name,omitempty"`
	MatchedSignal      string                `json:"matched_signal"`
	Instruction        string                `json:"instruction"`
}

// CloneHandoffDetection returns a shallow copy of d, or nil when d is nil.
func CloneHandoffDetection(d *HandoffDetection) *HandoffDetection {
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

// HandoffSignals holds strongly typed driver/host handoff hints extracted from
// browser RPC or subprocess responses.
type HandoffSignals struct {
	ExplicitValues []string
	ActiveFlags    map[string]bool
}

// HandoffDetectInput aggregates all inspection channels evaluated by HandoffDetector.
// When Action is ActionScreenshot, OutputText is unconditionally excluded from
// text pattern scanning so encoded image payloads never trigger false positives.
type HandoffDetectInput struct {
	Action       ActionKind
	Selector     string
	BotID        string
	BotName      string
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
	reasonLabel    string
	realtimeReason RealtimeHandoffReason
	instructionFmt string
	signalKeys     []string
	signalValues   []string
	urlPatterns    []*regexp.Regexp
	textPatterns   []*regexp.Regexp
}

// dataBase64URIRe matches inline data:<mime>[;params];base64,<payload> URIs so
// arbitrary binary/image base64 data is stripped before handoff text scanning.
var dataBase64URIRe = regexp.MustCompile(`(?i)data:[^,\s;]+(?:;[^,\s;]+)*;base64,[A-Za-z0-9+/=_\r\n-]+`)

// StripBase64DataURIs removes inline data:<mime>;base64,... payloads from s so
// random base64 substrings cannot trigger text-based handoff rules.
func StripBase64DataURIs(s string) string {
	if s == "" || !strings.Contains(strings.ToLower(s), "base64,") {
		return s
	}
	return dataBase64URIRe.ReplaceAllString(s, "")
}

// ExtractDomain extracts the normalized lowercase domain/hostname from rawURL.
func ExtractDomain(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.EqualFold(trimmed, "about:blank") {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if host := strings.ToLower(strings.TrimSpace(parsed.Hostname())); host != "" {
		return host
	}
	if strings.EqualFold(parsed.Scheme, "file") {
		return "localhost"
	}
	return ""
}

// ReasonLabelForCategory returns the user-facing Chinese reason label for cat.
func ReasonLabelForCategory(cat HandoffCategory) string {
	for _, spec := range allHandoffSpecs {
		if spec.category == cat {
			return spec.reasonLabel
		}
	}
	return "需要人工介入确认"
}

func ci(pattern string) *regexp.Regexp {
	return regexp.MustCompile("(?i)" + pattern)
}

var allHandoffSpecs = []handoffSpec{
	{
		category:       HandoffPasskeyWebAuthn,
		inboxReason:    "passkey",
		reasonLabel:    "需完成通行密钥验证",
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
		reasonLabel:    "需完成单点登录授权",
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
		reasonLabel:    "需登录或双重认证",
		realtimeReason: RealtimeReasonLogin,
		instructionFmt: "Enter your 2FA / OTP verification code on %s, then click Resume.",
		signalKeys:     []string{"otp_required", "two_factor_prompt"},
		signalValues:   []string{"2fa", "two_factor_otp", "mfa", "otp", "totp"},
		urlPatterns:    []*regexp.Regexp{ci(`/(?:2fa|mfa|two-factor|otp|verify-code)(?:/|$|\?)`)},
		textPatterns: []*regexp.Regexp{
			ci(`\b(?:two-?factor\s+(?:auth(?:entication)?|code|verification|login|prompt|required)|multi-?factor\s+(?:auth(?:entication)?|code|verification|login|prompt|required)|authenticator\s+app|one-?time\s+(?:code|passcode|password))\b`),
			ci(`\b(?:enter\s+(?:the\s+)?6-?digit\s+code|verification\s+code|sms\s+code)\b`),
			ci(`(?:enter|verify|input|submit|textbox|label|field|prompt|require(?:d|s)?|complete|confirm|code|passcode|token|login|sign\s+in|auth(?:entication)?)[^.\n]{0,40}\b(?:2fa|mfa|otp)\b`),
			ci(`\b(?:2fa|mfa|otp)\b[^.\n]{0,40}(?:code|passcode|token|pin|verification|verify|auth(?:entication)?|prompt|challenge|required|input|textbox|field)`),
		},
	},
	{
		category:       HandoffCaptchaTurnstile,
		inboxReason:    "captcha",
		reasonLabel:    "需完成人机验证",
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
		reasonLabel:    "命中支付确认规则",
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
			ci(`\b(?:credit\s+card\s+number|card\s+number|3d\s+secure|complete\s+purchase|pay\s+now)\b`),
			ci(`\b(?:apple\s+pay|google\s+pay|stripe\s+checkout|place\s+order)\b`),
			ci(`(?:credit|debit|card|payment|billing|checkout|security\s+code|expir(?:y|ation)|textbox|input|label|field|enter|verify)[^.\n]{0,60}\b(?:cvv|cvc)\b`),
			ci(`\b(?:cvv|cvc)\b[^.\n]{0,60}(?:code|number|digits?|card|credit|debit|payment|expir(?:y|ation)|billing|security|textbox|input|field)`),
		},
	},
	{
		category:       HandoffFilePicker,
		inboxReason:    "permission",
		reasonLabel:    "需选择本地文件",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Select the local file in the file picker on %s (or supply an upload path), then click Resume.",
		signalKeys:     []string{"file_chooser_opened", "fileChooserOpened"},
		signalValues:   []string{"file_picker", "file_chooser", "browser_file_chooser_opened"},
		textPatterns:   []*regexp.Regexp{ci(`browser_file_chooser_opened|native\s+file\s+(?:chooser|picker)\s+opened`)},
	},
	{
		category:       HandoffOSPermissionNotifications,
		inboxReason:    "permission",
		reasonLabel:    "需确认通知权限",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the browser notifications permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_notifications"},
		signalValues:   []string{"notifications", "os_permission_notifications"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+show\s+notifications|permission_prompt:\s*notifications`)},
	},
	{
		category:       HandoffOSPermissionGeolocation,
		inboxReason:    "permission",
		reasonLabel:    "需确认位置权限",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the browser geolocation permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_geolocation"},
		signalValues:   []string{"location", "geolocation", "os_permission_geolocation"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+know\s+your\s+location|permission_prompt:\s*(?:geo)?location`)},
	},
	{
		category:       HandoffOSPermissionCamera,
		inboxReason:    "permission",
		reasonLabel:    "需确认摄像头权限",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the camera access permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_camera"},
		signalValues:   []string{"camera", "os_permission_camera"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+use\s+your\s+camera|permission_prompt:\s*camera`)},
	},
	{
		category:       HandoffOSPermissionMicrophone,
		inboxReason:    "permission",
		reasonLabel:    "需确认麦克风权限",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the microphone access permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_microphone"},
		signalValues:   []string{"microphone", "os_permission_microphone"},
		textPatterns:   []*regexp.Regexp{ci(`wants\s+to\s+use\s+your\s+microphone|permission_prompt:\s*microphone`)},
	},
	{
		category:       HandoffOSPermissionClipboard,
		inboxReason:    "permission",
		reasonLabel:    "需确认剪贴板权限",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the clipboard access permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_clipboard"},
		signalValues:   []string{"clipboard", "clipboard_read", "os_permission_clipboard"},
		textPatterns:   []*regexp.Regexp{ci(`see\s+text\s+and\s+images\s+copied\s+to\s+the\s+clipboard|permission_prompt:\s*clipboard`)},
	},
	{
		category:       HandoffOSPermissionUSBBluetooth,
		inboxReason:    "permission",
		reasonLabel:    "需确认外设连接权限",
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
		reasonLabel:    "需确认本地网络或屏幕共享权限",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Respond to the local network / screen sharing permission prompt on %s, then click Resume.",
		signalKeys:     []string{"permission_local_network", "permission_screen_share"},
		signalValues:   []string{"local_network_access", "screen_share", "midi", "permission_prompt", "os_permission_local_network"},
		textPatterns:   []*regexp.Regexp{ci(`local\s+network\s+access|choose\s+what\s+to\s+share|permission_prompt:\s*(?:local_network|screen_share|midi)`)},
	},
	{
		category:       HandoffPasswordManagerDialog,
		inboxReason:    "login",
		reasonLabel:    "需处理密码管理器弹窗",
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
		reasonLabel:    "需登录或双重认证",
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
		reasonLabel:    "需处理系统打印或外部应用弹窗",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Handle the native print or external application launch dialog on %s, then click Resume.",
		signalKeys:     []string{"blocked_print", "blockedPrint", "external_protocol"},
		signalValues:   []string{"print", "native_dialog_print", "external_protocol", "protocol_handler"},
		textPatterns:   []*regexp.Regexp{ci(`blocked_print|window\.print\(\)\s+blocked|open\s+external\s+application\s+handler`)},
	},
	{
		category:       HandoffCertificateClientAuth,
		inboxReason:    "permission",
		reasonLabel:    "需确认客户端证书或安全警告",
		realtimeReason: RealtimeReasonPermission,
		instructionFmt: "Select the TLS client certificate or confirm security warning on %s, then click Resume.",
		signalKeys:     []string{"client_cert_prompt", "certificate_error"},
		signalValues:   []string{"client_cert", "certificate_client_auth", "mtls", "cert_interstitial"},
		textPatterns:   []*regexp.Regexp{ci(`select\s+a\s+certificate|err_cert_|your\s+connection\s+is\s+not\s+private|client\s+certificate\s+required`)},
	},
	{
		category:       HandoffManualTakeover,
		inboxReason:    "other",
		reasonLabel:    "人工已主动接管当前标签",
		realtimeReason: RealtimeReasonOther,
		instructionFmt: "Human control is active on %s; finish your edits and click Resume when ready.",
		signalKeys:     []string{"manual_takeover", "user_in_control"},
		signalValues:   []string{"manual_takeover", "user_in_control", "human_takeover"},
		textPatterns:   []*regexp.Regexp{ci(`manual_takeover|user_in_control|human_takeover`)},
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
// the first matched HandoffDetection enriched with attribution metadata, or nil
// when no boundary is hit.
//
// Invariant: ActionScreenshot outputs and all data:<mime>;base64,... payloads
// are unconditionally excluded from text regex scanning to prevent random
// base64 substrings (such as "+cvv+" or "/cvc/") from tripping payment rules.
func (d *HandoffDetector) Detect(in HandoffDetectInput) *HandoffDetection {
	origin := ExtractOrigin(in.URL)
	if hit := d.matchSignals(in.Signals, origin); hit != nil {
		return applyDetectionAttribution(hit, in)
	}
	if hit := d.matchURL(in.URL, origin); hit != nil {
		return applyDetectionAttribution(hit, in)
	}
	outputText := in.OutputText
	if in.Action == ActionScreenshot {
		outputText = ""
	}
	parts := make([]string, 0, 4)
	for _, raw := range []string{in.Title, in.SnapshotText, outputText, in.ErrorText} {
		cleaned := strings.TrimSpace(StripBase64DataURIs(raw))
		if cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	hit := d.matchText(strings.Join(parts, "\n"), origin)
	if hit == nil {
		return nil
	}
	return applyDetectionAttribution(hit, in)
}

func applyDetectionAttribution(hit *HandoffDetection, in HandoffDetectInput) *HandoffDetection {
	if hit == nil {
		return nil
	}
	hit.Domain = ExtractDomain(in.URL)
	if in.Action != "" {
		hit.TriggerAction = string(in.Action)
	}
	hit.TriggerSelector = strings.TrimSpace(in.Selector)
	hit.InitiatedByBotID = strings.TrimSpace(in.BotID)
	hit.InitiatedByBotName = strings.TrimPrefix(strings.TrimSpace(in.BotName), "@")
	if hit.MatchedRule == "" {
		hit.MatchedRule = hit.MatchedSignal
	}
	return hit
}

func (d *HandoffDetector) matchSignals(signals HandoffSignals, origin string) *HandoffDetection {
	for _, spec := range d.specs {
		for _, rawVal := range signals.ExplicitValues {
			norm := strings.ToLower(strings.TrimSpace(rawVal))
			if norm != "" && (norm == string(spec.category) || containsString(spec.signalValues, norm)) {
				return buildDetection(spec, origin, "signal:"+norm)
			}
		}
	}
	for _, spec := range d.specs {
		for _, k := range spec.signalKeys {
			if signals.ActiveFlags[k] {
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
		Reason:         spec.inboxReason,
		ReasonLabel:    spec.reasonLabel,
		InboxReason:    spec.inboxReason,
		RealtimeReason: spec.realtimeReason,
		Origin:         origin,
		MatchedRule:    matchedSignal,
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
