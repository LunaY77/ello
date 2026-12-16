package automation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type wireDriverOutput struct {
	OK             *bool                      `json:"ok"`
	Output         string                     `json:"output"`
	Text           string                     `json:"text"`
	Content        string                     `json:"content"`
	URL            string                     `json:"url"`
	Title          string                     `json:"title"`
	Navigated      bool                       `json:"navigated"`
	Snapshot       *string                    `json:"snapshot"`
	Delta          *string                    `json:"delta"`
	ConsoleErrors  []string                   `json:"console_errors"`
	ConsoleErrAlt  []string                   `json:"consoleErrors"`
	Dialogs        []string                   `json:"dialogs"`
	Popups         []string                   `json:"popups"`
	Downloads      []string                   `json:"downloads"`
	NewTabIDs      []string                   `json:"new_tab_ids"`
	NewTabsAlt     []string                   `json:"newTabs"`
	BlockedPrint   bool                       `json:"blocked_print"`
	BlockedPrtAlt  bool                       `json:"blockedPrint"`
	Signals        map[string]json.RawMessage `json:"signals"`
	ErrorCode      string                     `json:"error_code"`
	Error          string                     `json:"error"`
	ErrorMessage   string                     `json:"error_message"`
	Index          *int                       `json:"index"`
	Results        []json.RawMessage          `json:"results"`
	PasskeyReq     json.RawMessage            `json:"passkey_request"`
	PasskeyReqAlt  json.RawMessage            `json:"passkeyRequest"`
	FileChooser    json.RawMessage            `json:"file_chooser_opened"`
	FileChooserAlt json.RawMessage            `json:"fileChooserOpened"`
	PermPrompt     json.RawMessage            `json:"permission_prompt"`
	PermPromptAlt  json.RawMessage            `json:"permissionPrompt"`
	ExtProtocol    json.RawMessage            `json:"external_protocol"`
	ClientCert     json.RawMessage            `json:"client_cert_prompt"`
	ManualTakeover json.RawMessage            `json:"manual_takeover"`
	PwdManager     json.RawMessage            `json:"password_manager_dialog"`
	HandoffCat     json.RawMessage            `json:"handoff_category"`
}

func (d *HeadlessDriver) parseSingleResult(
	res SubprocessResult,
	isSnapshot bool,
	resolvedSecret string,
	hasSecret bool,
) DriverOutput {
	var extra []string
	if hasSecret && resolvedSecret != "" {
		extra = []string{resolvedSecret}
	}
	return parseDriverPayload(d.redactor, res, isSnapshot, extra)
}

func (d *HeadlessDriver) parseBatchResult(res SubprocessResult, extraSecrets []string) []DriverBatchStepOutput {
	trimmed := bytes.TrimSpace([]byte(res.Stdout))
	var envelope wireDriverOutput
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &envelope) == nil && len(envelope.Results) > 0 {
		out := make([]DriverBatchStepOutput, 0, len(envelope.Results))
		for i, itemRaw := range envelope.Results {
			var step wireDriverOutput
			if err := json.Unmarshal(itemRaw, &step); err != nil {
				continue
			}
			idx := i
			if step.Index != nil {
				idx = *step.Index
			}
			parsed := wireToDriverOutput(d.redactor, step, true, extraSecrets)
			out = append(out, DriverBatchStepOutput{
				Index:         idx,
				OK:            parsed.OK,
				Output:        parsed.Output,
				URL:           parsed.URL,
				Title:         parsed.Title,
				Navigated:     parsed.Navigated,
				Snapshot:      parsed.Snapshot,
				ConsoleErrors: parsed.ConsoleErrors,
				Dialogs:       parsed.Dialogs,
				Downloads:     parsed.Downloads,
				BlockedPrint:  parsed.BlockedPrint,
				Signals:       parsed.Signals,
				ErrorCode:     parsed.ErrorCode,
				ErrorMessage:  parsed.ErrorMessage,
			})
		}
		if len(out) > 0 {
			return out
		}
	}
	single := parseDriverPayload(d.redactor, res, false, extraSecrets)
	return []DriverBatchStepOutput{{
		Index:         0,
		OK:            single.OK,
		Output:        single.Output,
		URL:           single.URL,
		Title:         single.Title,
		Navigated:     single.Navigated,
		Snapshot:      single.Snapshot,
		ConsoleErrors: single.ConsoleErrors,
		Dialogs:       single.Dialogs,
		Downloads:     single.Downloads,
		BlockedPrint:  single.BlockedPrint,
		Signals:       single.Signals,
		ErrorCode:     single.ErrorCode,
		ErrorMessage:  single.ErrorMessage,
	}}
}

func parseDriverPayload(
	redactor *eventbus.SecretRedactor,
	res SubprocessResult,
	isSnapshot bool,
	extraSecrets []string,
) DriverOutput {
	trimmed := bytes.TrimSpace([]byte(res.Stdout))
	var parsed wireDriverOutput
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &parsed) != nil {
		cleanOut := sanitizeText(redactor, strings.TrimSpace(res.Stdout), extraSecrets)
		cleanErr := sanitizeText(redactor, strings.TrimSpace(res.Stderr), extraSecrets)
		ok := res.ExitCode == 0
		var snap *string
		if ok && isSnapshot {
			snap = &cleanOut
		}
		var errCode, errMsg *string
		if !ok {
			code := "DRIVER_NONZERO_EXIT"
			errCode = &code
			msg := cleanErr
			if msg == "" {
				msg = fmt.Sprintf("agent-browser exited with code %d", res.ExitCode)
			}
			errMsg = &msg
		}
		return DriverOutput{
			OK:            ok,
			Output:        cleanOut,
			Snapshot:      snap,
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []string{},
			NewTabIDs:     []string{},
			ErrorCode:     errCode,
			ErrorMessage:  errMsg,
		}
	}
	return wireToDriverOutput(redactor, parsed, res.ExitCode == 0, extraSecrets)
}

func parseRPCDriverOutput(redactor *eventbus.SecretRedactor, raw json.RawMessage, extraSecrets []string) DriverOutput {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return DriverOutput{
			OK:            true,
			Output:        sanitizeText(redactor, string(trimmed), extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []string{},
			NewTabIDs:     []string{},
		}
	}
	var parsed wireDriverOutput
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return DriverOutput{
			OK:            true,
			Output:        sanitizeText(redactor, string(trimmed), extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []string{},
			NewTabIDs:     []string{},
		}
	}
	return wireToDriverOutput(redactor, parsed, true, extraSecrets)
}

func wireToDriverOutput(
	redactor *eventbus.SecretRedactor,
	w wireDriverOutput,
	defaultOK bool,
	extraSecrets []string,
) DriverOutput {
	ok := defaultOK
	if w.OK != nil {
		ok = *w.OK
	}
	rawOutput := firstNonEmpty(w.Output, w.Text, w.Content)
	var snap *string
	if w.Snapshot != nil {
		s := sanitizeText(redactor, *w.Snapshot, extraSecrets)
		snap = &s
	} else if w.Delta != nil {
		s := sanitizeText(redactor, *w.Delta, extraSecrets)
		snap = &s
	}
	var errCode, errMsg *string
	if strings.TrimSpace(w.ErrorCode) != "" {
		c := strings.TrimSpace(w.ErrorCode)
		errCode = &c
	}
	if rawErr := firstNonEmpty(w.Error, w.ErrorMessage); rawErr != "" {
		m := sanitizeText(redactor, rawErr, extraSecrets)
		errMsg = &m
	}
	consoleErrs := w.ConsoleErrors
	if len(consoleErrs) == 0 {
		consoleErrs = w.ConsoleErrAlt
	}
	dialogs := w.Dialogs
	if len(dialogs) == 0 {
		dialogs = w.Popups
	}
	newTabs := w.NewTabIDs
	if len(newTabs) == 0 {
		newTabs = w.NewTabsAlt
	}
	if newTabs == nil {
		newTabs = []string{}
	}
	return DriverOutput{
		OK:            ok,
		Output:        sanitizeText(redactor, rawOutput, extraSecrets),
		URL:           sanitizeText(redactor, w.URL, extraSecrets),
		Title:         sanitizeText(redactor, w.Title, extraSecrets),
		Navigated:     w.Navigated,
		Snapshot:      snap,
		ConsoleErrors: sanitizeSlice(redactor, consoleErrs, extraSecrets),
		Dialogs:       sanitizeSlice(redactor, dialogs, extraSecrets),
		Downloads:     sanitizeSlice(redactor, w.Downloads, extraSecrets),
		NewTabIDs:     newTabs,
		BlockedPrint:  w.BlockedPrint || w.BlockedPrtAlt,
		Signals:       extractHandoffSignals(w),
		ErrorCode:     errCode,
		ErrorMessage:  errMsg,
	}
}

func extractHandoffSignals(w wireDriverOutput) HandoffSignals {
	sig := HandoffSignals{
		ActiveFlags: make(map[string]bool),
	}
	applySignalEntry := func(key string, raw json.RawMessage) {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return
		}
		var b bool
		if json.Unmarshal(trimmed, &b) == nil {
			if b {
				sig.ActiveFlags[key] = true
			}
			return
		}
		var s string
		if json.Unmarshal(trimmed, &s) == nil && strings.TrimSpace(s) != "" {
			if key == "handoff_category" || key == "permission_prompt" || key == "permissionPrompt" {
				sig.ExplicitValues = append(sig.ExplicitValues, s)
			}
			sig.ActiveFlags[key] = true
		}
	}
	for k, v := range w.Signals {
		applySignalEntry(k, v)
	}
	if w.BlockedPrint {
		sig.ActiveFlags["blocked_print"] = true
	}
	if w.BlockedPrtAlt {
		sig.ActiveFlags["blockedPrint"] = true
	}
	topLevel := []struct {
		key string
		raw json.RawMessage
	}{
		{"passkey_request", w.PasskeyReq},
		{"passkeyRequest", w.PasskeyReqAlt},
		{"file_chooser_opened", w.FileChooser},
		{"fileChooserOpened", w.FileChooserAlt},
		{"permission_prompt", w.PermPrompt},
		{"permissionPrompt", w.PermPromptAlt},
		{"external_protocol", w.ExtProtocol},
		{"client_cert_prompt", w.ClientCert},
		{"manual_takeover", w.ManualTakeover},
		{"password_manager_dialog", w.PwdManager},
		{"handoff_category", w.HandoffCat},
	}
	for _, entry := range topLevel {
		applySignalEntry(entry.key, entry.raw)
	}
	return sig
}

func driverOutputToEffects(out DriverOutput) BrowserActionEffects {
	return normalizedEffects(BrowserActionEffects{
		URL:           out.URL,
		Title:         out.Title,
		Navigated:     out.Navigated,
		NewTabIDs:     out.NewTabIDs,
		ConsoleErrors: out.ConsoleErrors,
		Dialogs:       out.Dialogs,
		Downloads:     out.Downloads,
		BlockedPrint:  out.BlockedPrint,
		DeltaSnapshot: cloneStrPtr(out.Snapshot),
	})
}

func sanitizeText(redactor *eventbus.SecretRedactor, text string, extraSecrets []string) string {
	if text == "" {
		return ""
	}
	r := redactor
	if r == nil {
		r = eventbus.NewSecretRedactor()
	}
	return NormalizePasswordMasks(r.RedactText(text, extraSecrets...))
}

func sanitizeSlice(redactor *eventbus.SecretRedactor, items []string, extraSecrets []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = sanitizeText(redactor, item, extraSecrets)
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
