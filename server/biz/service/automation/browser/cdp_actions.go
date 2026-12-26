// Native headless Chromium CDP action execution and DOM helper scripts.
//
// This file implements per-action CDP execution for goto, screenshot, eval,
// snapshot, dialog, and DOM interactions (click, fill, type, select, press,
// scroll, hover, wait, read).
//
// Protocol and Safety Invariants:
//   - Every goto validates its target URL via validateDriverURLArg as defense
//     in depth even though HeadlessDriver already validates before dispatch.
//   - Navigations that convert into downloads or abort never overwrite cached
//     tab URL/title metadata.
//   - ActionDialog and any action invoked while a JS modal dialog is active
//     bypass Runtime.evaluate (using cachedPageMeta instead) so dialog handling
//     can immediately execute Page.handleJavaScriptDialog without deadlocking.
//   - Actions capable of synchronously triggering alert()/confirm()/prompt()
//     (goto, eval, DOM actions) race their CDP RPC against dialogOpenedCh and
//     return immediately with effects.dialogs populated.
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// executeAction serializes one browser action under execMu without initial tab
// URL synchronization.
func (s *cdpSession) executeAction(
	ctx context.Context,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	return s.executeActionWithInitialNav(ctx, req, resolvedSecret, hasSecret, headlessInitialNav{})
}

// executeActionWithInitialNav serializes one browser action under execMu,
// triggers automatic initial navigation when a tab opened with a non-blank URL
// attaches to a headless session (or still sits on about:blank), enforces
// optional expect_url checks, and dispatches to the action-specific CDP handler.
func (s *cdpSession) executeActionWithInitialNav(
	ctx context.Context,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
	initNav headlessInitialNav,
) (DriverOutput, error) {
	s.execMu.Lock()
	defer s.execMu.Unlock()

	timeout := time.Duration(req.EffectiveTimeoutMS()) * time.Millisecond
	if timeout < time.Second {
		timeout = time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var extraSecrets []string
	if hasSecret && resolvedSecret != "" {
		extraSecrets = []string{resolvedSecret}
	}

	// Never call Runtime.evaluate (currentPageMeta) for ActionDialog or while a
	// modal JS dialog is currently open; Chromium blocks Runtime.evaluate until
	// Page.handleJavaScriptDialog dismisses or accepts the dialog.
	var prevURL, prevTitle string
	if req.Action == ActionDialog || s.isDialogOpen() {
		prevURL, prevTitle = s.cachedPageMeta()
	} else {
		prevURL, prevTitle = s.currentPageMeta(runCtx)
	}

	// When a tab was opened with a non-blank URL via OpenTab/CreateTab and the
	// first headless action is not goto/dialog, navigate and wait for load first
	// so screenshot/snapshot/eval/DOM actions never silently operate on about:blank.
	if req.Action != ActionGoto &&
		req.Action != ActionDialog &&
		!s.isDialogOpen() &&
		!isBlankPageURL(initNav.url) &&
		(initNav.force || isBlankPageURL(prevURL)) {
		navURL := strings.TrimSpace(initNav.url)
		navOut, navErr := s.execGoto(
			runCtx,
			ActionRequest{
				Action:    ActionGoto,
				URL:       &navURL,
				TimeoutMS: req.EffectiveTimeoutMS(),
			},
			prevURL,
			prevTitle,
			s.resetActionEvents(),
			extraSecrets,
		)
		if navErr != nil {
			return DriverOutput{}, navErr
		}
		if !navOut.OK || s.isDialogOpen() {
			return navOut, nil
		}
		prevURL = ports.FirstNonEmpty(navOut.URL, navURL)
		prevTitle = navOut.Title
		if prevTitle == "" {
			curURL, curTitle := s.currentPageMeta(runCtx)
			prevURL = ports.FirstNonEmpty(curURL, prevURL)
			prevTitle = curTitle
		}
	}

	if req.ExpectURL != nil && strings.TrimSpace(*req.ExpectURL) != "" && prevURL != strings.TrimSpace(*req.ExpectURL) {
		code := "BROWSER_EXPECTED_URL_MISMATCH"
		msg := fmt.Sprintf("Expected URL %q, got %q", strings.TrimSpace(*req.ExpectURL), prevURL)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []DownloadEffect{},
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	ch := s.resetActionEvents()

	switch req.Action {
	case ActionGoto:
		return s.execGoto(runCtx, req, prevURL, prevTitle, ch, extraSecrets)
	case ActionScreenshot:
		return s.execScreenshot(runCtx, req, prevURL, prevTitle, extraSecrets)
	case ActionEval:
		return s.execEval(runCtx, req, prevURL, prevTitle, ch, extraSecrets)
	case ActionSnapshot:
		return s.execSnapshot(runCtx, req, prevURL, prevTitle, extraSecrets)
	case ActionDialog:
		return s.execDialog(runCtx, req, prevURL, prevTitle, ch, extraSecrets)
	default:
		return s.execDOMAction(runCtx, req, resolvedSecret, hasSecret, prevURL, prevTitle, ch, extraSecrets)
	}
}

func (s *cdpSession) execGoto(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	ch cdpActionChannels,
	extraSecrets []string,
) (DriverOutput, error) {
	if req.URL == nil || strings.TrimSpace(*req.URL) == "" {
		return DriverOutput{}, errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
	}
	target := strings.TrimSpace(*req.URL)
	if err := validateDriverURLArg("url", target, false); err != nil {
		return DriverOutput{}, err
	}
	raw, openedDlg, err := s.callOrDialog(ctx, "Page.navigate", map[string]any{"url": target}, ch.dialogOpenedCh)
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP Page.navigate failed: %v", err))
	}
	if openedDlg != "" {
		return s.dialogShortCircuitOutput(prevURL, prevTitle, openedDlg, extraSecrets), nil
	}
	var navRes struct {
		ErrorText string `json:"errorText"`
	}
	_ = json.Unmarshal(raw, &navRes)

	if navRes.ErrorText != "" {
		if strings.Contains(navRes.ErrorText, "ERR_ABORTED") && !s.hasAnyDownload() {
			timer := time.NewTimer(600 * time.Millisecond)
			select {
			case <-ch.dlBeginCh:
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
		}
		if s.hasAnyDownload() {
			s.waitForDownloads(ctx, ch.dlDoneCh, cdpDownloadWaitTimeout)
			consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
			return DriverOutput{
				OK:            true,
				Output:        fmt.Sprintf("Download triggered (%d file(s))", len(dls)),
				URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
				Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
				Navigated:     false,
				ConsoleErrors: consoleErrs,
				Dialogs:       dialogs,
				Downloads:     dls,
				NewTabIDs:     []string{},
			}, nil
		}
		consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
		code := "NAVIGATION_FAILED"
		msg := ports.SanitizeText(s.redactor, navRes.ErrorText, extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			Navigated:     false,
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	// Wait for document load, download initiation, or a modal onload dialog.
	loadTimer := time.NewTimer(cdpNavLoadTimeout)
	select {
	case <-ch.loadCh:
	case <-ch.dlBeginCh:
	case <-ch.dialogOpenedCh:
		loadTimer.Stop()
		return s.dialogShortCircuitOutput(target, prevTitle, s.currentDialogSummary(), extraSecrets), nil
	case <-loadTimer.C:
	case <-ctx.Done():
	}
	loadTimer.Stop()

	if s.hasAnyDownload() {
		s.waitForDownloads(ctx, ch.dlDoneCh, cdpDownloadWaitTimeout)
	} else if !s.isDialogOpen() {
		settleTimer := time.NewTimer(cdpEventSettleDelay)
		select {
		case <-ch.dialogOpenedCh:
		case <-settleTimer.C:
		case <-ctx.Done():
		}
		settleTimer.Stop()
	}

	if s.isDialogOpen() {
		return s.dialogShortCircuitOutput(target, prevTitle, s.currentDialogSummary(), extraSecrets), nil
	}

	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	curURL, curTitle := s.currentPageMeta(ctx)
	if len(dls) > 0 && (curURL == "" || curURL == prevURL || isDownloadURL(curURL, dls)) {
		return DriverOutput{
			OK:            true,
			Output:        fmt.Sprintf("Download triggered (%d file(s))", len(dls)),
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			Navigated:     false,
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
		}, nil
	}
	if curURL == "" {
		curURL = target
	}
	s.setCachedPageMeta(curURL, curTitle)
	return DriverOutput{
		OK:            true,
		Output:        ports.SanitizeText(s.redactor, "Navigated to "+curURL, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Navigated:     true,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execScreenshot(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	extraSecrets []string,
) (DriverOutput, error) {
	shotParams := map[string]any{"format": "png"}
	if targetRef := strings.TrimSpace(ports.DerefStr(req.Ref)); targetRef != "" || strings.TrimSpace(ports.DerefStr(req.Selector)) != "" {
		boundsArgs, _ := json.Marshal(map[string]any{
			"ref":      targetRef,
			"selector": strings.TrimSpace(ports.DerefStr(req.Selector)),
		})
		boundsRaw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
			"expression":    buildCDPElementClipScript(string(boundsArgs)),
			"returnByValue": true,
		})
		if err != nil {
			return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP resolve screenshot selector failed: %v", err))
		}
		var boundsOut struct {
			Result struct {
				Value struct {
					OK           bool    `json:"ok"`
					X            float64 `json:"x"`
					Y            float64 `json:"y"`
					Width        float64 `json:"width"`
					Height       float64 `json:"height"`
					ErrorCode    string  `json:"error_code"`
					ErrorMessage string  `json:"error_message"`
				} `json:"value"`
			} `json:"result"`
		}
		_ = json.Unmarshal(boundsRaw, &boundsOut)
		val := boundsOut.Result.Value
		if !val.OK || val.Width <= 0 || val.Height <= 0 {
			code := ports.FirstNonEmpty(val.ErrorCode, "ELEMENT_NOT_FOUND")
			msg := ports.SanitizeText(s.redactor, ports.FirstNonEmpty(val.ErrorMessage, "Screenshot target element not found or has zero size"), extraSecrets)
			consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
			return DriverOutput{
				OK:            false,
				URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
				Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
				Navigated:     false,
				ConsoleErrors: consoleErrs,
				Dialogs:       dialogs,
				Downloads:     dls,
				NewTabIDs:     []string{},
				ErrorCode:     &code,
				ErrorMessage:  &msg,
			}, nil
		}
		shotParams["clip"] = map[string]any{
			"x":      val.X,
			"y":      val.Y,
			"width":  val.Width,
			"height": val.Height,
			"scale":  1,
		}
	}
	raw, err := s.call(ctx, "Page.captureScreenshot", shotParams)
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP Page.captureScreenshot failed: %v", err))
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &shot); err != nil || shot.Data == "" {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage("CDP Page.captureScreenshot returned empty image data.")
	}
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	return DriverOutput{
		OK:            true,
		Output:        "data:image/png;base64," + shot.Data,
		URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
		Navigated:     false,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func buildCDPElementClipScript(serializedArgs string) string {
	return `(function(args) {
		var REG_SYM = Symbol.for('ello.cdpRefs');
		var refMap = window[REG_SYM] instanceof Map ? window[REG_SYM] : null;
		var el = null;
		if (args.ref && refMap) {
			var found = refMap.get(args.ref);
			if (found && found.isConnected) el = found;
		}
		if (!el && args.selector) {
			try { el = document.querySelector(args.selector); } catch (e) {
				return { ok: false, error_code: 'INVALID_SELECTOR', error_message: String(e) };
			}
		}
		if (!el) {
			return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector || '(none)') };
		}
		if (typeof el.scrollIntoView === 'function') {
			el.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
		}
		var rect = el.getBoundingClientRect();
		if (!rect || rect.width <= 0 || rect.height <= 0) {
			return { ok: false, error_code: 'EMPTY_ELEMENT_RECT', error_message: 'Target element has zero visible area' };
		}
		return {
			ok: true,
			x: Math.max(0, rect.left + (window.scrollX || 0)),
			y: Math.max(0, rect.top + (window.scrollY || 0)),
			width: rect.width,
			height: rect.height
		};
	})(` + serializedArgs + `)`
}

func (s *cdpSession) execEval(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	ch cdpActionChannels,
	extraSecrets []string,
) (DriverOutput, error) {
	expr := ports.DerefStr(req.Value)
	if strings.TrimSpace(expr) == "" {
		code := "INVALID_PARAMS"
		msg := `Action "eval" requires a non-empty "value" expression.`
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []DownloadEffect{},
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	raw, openedDlg, err := s.callOrDialog(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	}, ch.dialogOpenedCh)
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP Runtime.evaluate failed: %v", err))
	}
	if openedDlg != "" {
		return s.dialogShortCircuitOutput(prevURL, prevTitle, openedDlg, extraSecrets), nil
	}

	var evalRes struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &evalRes); err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Decode CDP eval response: %v", err))
	}

	if s.hasAnyDownload() {
		s.waitForDownloads(ctx, ch.dlDoneCh, cdpDownloadWaitTimeout)
	} else {
		settleTimer := time.NewTimer(cdpEventSettleDelay)
		select {
		case <-settleTimer.C:
		case <-ctx.Done():
		}
		settleTimer.Stop()
	}

	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	curURL, curTitle := s.currentPageMeta(ctx)
	if curURL == "" || (len(dls) > 0 && isDownloadURL(curURL, dls)) {
		curURL = prevURL
		curTitle = prevTitle
	}

	if len(bytes.TrimSpace(evalRes.ExceptionDetails)) > 0 && !bytes.Equal(bytes.TrimSpace(evalRes.ExceptionDetails), []byte("null")) {
		detail := extractStructuredExceptionDetail(evalRes.ExceptionDetails)
		if detail == "" {
			detail = "Uncaught JavaScript exception"
		}
		code := "EVAL_EXCEPTION"
		msg := ports.SanitizeText(s.redactor, detail, extraSecrets)
		consoleErrs = ports.SanitizeSlice(s.redactor, mergeUniqueErrors(consoleErrs, []string{msg}), extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
			Navigated:     curURL != "" && curURL != prevURL,
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	var rendered string
	switch {
	case evalRes.Result.Type == "undefined":
		rendered = "undefined"
	case evalRes.Result.Value != nil:
		if str, ok := evalRes.Result.Value.(string); ok {
			rendered = str
		} else if b, mErr := json.Marshal(evalRes.Result.Value); mErr == nil {
			rendered = string(b)
		} else {
			rendered = fmt.Sprint(evalRes.Result.Value)
		}
	default:
		rendered = evalRes.Result.Description
	}
	return DriverOutput{
		OK:            true,
		Output:        ports.SanitizeText(s.redactor, rendered, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Navigated:     curURL != "" && curURL != prevURL && len(dls) == 0,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execSnapshot(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	extraSecrets []string,
) (DriverOutput, error) {
	optsJSON, _ := json.Marshal(map[string]any{
		"interactiveOnly": req.EffectiveInteractiveOnly(),
		"compact":         req.EffectiveCompact(),
		"selector":        targetSelector(req),
	})
	expr := buildCDPSnapshotScript(string(optsJSON))
	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
	})
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP snapshot failed: %v", err))
	}
	var out struct {
		Result struct {
			Value struct {
				Snapshot string `json:"snapshot"`
				URL      string `json:"url"`
				Title    string `json:"title"`
			} `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &out)
	snapText := ports.SanitizeText(s.redactor, out.Result.Value.Snapshot, extraSecrets)
	curURL := ports.FirstNonEmpty(out.Result.Value.URL, prevURL)
	curTitle := ports.FirstNonEmpty(out.Result.Value.Title, prevTitle)
	s.setCachedPageMeta(curURL, curTitle)
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	return DriverOutput{
		OK:            true,
		Output:        snapText,
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Snapshot:      &snapText,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

// execDialog resolves an active modal JS alert/confirm/prompt dialog without
// issuing any Runtime.evaluate calls prior to Page.handleJavaScriptDialog.
func (s *cdpSession) execDialog(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	ch cdpActionChannels,
	extraSecrets []string,
) (DriverOutput, error) {
	act, err := validateDriverDialogAction(ports.DerefStr(req.Value))
	if err != nil {
		return DriverOutput{}, err
	}
	accept := act == "accept"
	dialogParams := map[string]any{"accept": accept}
	if accept && req.ExtraArgs != nil && req.ExtraArgs.PromptText != "" {
		dialogParams["promptText"] = req.ExtraArgs.PromptText
	}
	if _, err := s.call(ctx, "Page.handleJavaScriptDialog", dialogParams); err != nil {
		code := "DIALOG_FAILED"
		msg := ports.SanitizeText(s.redactor, err.Error(), extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []DownloadEffect{},
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}
	// Wait briefly for Chromium to emit Page.javascriptDialogClosed so the page
	// main thread is completely unblocked before the next action runs.
	if s.isDialogOpen() {
		timer := time.NewTimer(cdpDialogCloseWaitTimeout)
		select {
		case <-ch.dialogClosedCh:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
	s.markDialogClosed()
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	return DriverOutput{
		OK:            true,
		Output:        "Handled dialog: " + act,
		URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execDOMAction(
	ctx context.Context,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
	prevURL, prevTitle string,
	ch cdpActionChannels,
	extraSecrets []string,
) (DriverOutput, error) {
	val := ports.DerefStr(req.Value)
	if hasSecret {
		val = resolvedSecret
	}
	if req.Action == ActionWait && targetSelector(req) == "" {
		ms := 500
		if req.ExtraArgs != nil && req.ExtraArgs.MS > 0 {
			ms = req.ExtraArgs.MS
		}
		if parsed, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && parsed > 0 {
			ms = parsed
		}
		if ms > 30000 {
			ms = 30000
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return DriverOutput{}, ctx.Err()
		}
		timer.Stop()
		consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
		curURL, curTitle := s.currentPageMeta(ctx)
		return DriverOutput{
			OK:            true,
			Output:        fmt.Sprintf("Waited %dms", ms),
			URL:           ports.SanitizeText(s.redactor, ports.FirstNonEmpty(curURL, prevURL), extraSecrets),
			Title:         ports.SanitizeText(s.redactor, ports.FirstNonEmpty(curTitle, prevTitle), extraSecrets),
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
		}, nil
	}

	dir := "down"
	amt := 400
	if req.Action == ActionScroll {
		var sErr error
		dir, amt, sErr = resolveScrollArgs(req)
		if sErr != nil {
			return DriverOutput{}, sErr
		}
	} else if req.ExtraArgs != nil {
		if req.ExtraArgs.Direction != "" {
			dir = req.ExtraArgs.Direction
		}
		if req.ExtraArgs.Amount > 0 {
			amt = req.ExtraArgs.Amount
		}
	}
	payloadJSON, _ := json.Marshal(map[string]any{
		"action":    string(req.Action),
		"ref":       strings.TrimSpace(ports.DerefStr(req.Ref)),
		"selector":  strings.TrimSpace(ports.DerefStr(req.Selector)),
		"value":     val,
		"key":       ports.FirstNonEmpty(ports.DerefStr(req.Key), val, "Enter"),
		"direction": dir,
		"amount":    amt,
	})
	raw, openedDlg, err := s.callOrDialog(ctx, "Runtime.evaluate", map[string]any{
		"expression":    buildCDPDOMActionScript(string(payloadJSON)),
		"returnByValue": true,
		"userGesture":   true,
	}, ch.dialogOpenedCh)
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP DOM action failed: %v", err))
	}
	if openedDlg != "" {
		return s.dialogShortCircuitOutput(prevURL, prevTitle, openedDlg, extraSecrets), nil
	}

	var out struct {
		Result struct {
			Value struct {
				OK           bool   `json:"ok"`
				Output       string `json:"output"`
				ErrorCode    string `json:"error_code"`
				ErrorMessage string `json:"error_message"`
			} `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	_ = json.Unmarshal(raw, &out)

	// Allow triggered downloads, console errors, or async dialogs to arrive before draining.
	settleTimer := time.NewTimer(cdpEventSettleDelay)
	select {
	case <-ch.dlBeginCh:
	case <-ch.dialogOpenedCh:
	case <-settleTimer.C:
	case <-ctx.Done():
	}
	settleTimer.Stop()
	if s.hasAnyDownload() {
		s.waitForDownloads(ctx, ch.dlDoneCh, cdpDownloadWaitTimeout)
	}

	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	curURL, curTitle := prevURL, prevTitle
	if !s.isDialogOpen() {
		curURL, curTitle = s.currentPageMeta(ctx)
	}
	if curURL == "" || (len(dls) > 0 && isDownloadURL(curURL, dls)) {
		curURL = prevURL
		curTitle = prevTitle
	}
	if len(bytes.TrimSpace(out.ExceptionDetails)) > 0 && !bytes.Equal(bytes.TrimSpace(out.ExceptionDetails), []byte("null")) {
		code := "ACTION_EXCEPTION"
		msg := ports.SanitizeText(s.redactor, extractStructuredExceptionDetail(out.ExceptionDetails), extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	res := out.Result.Value
	var errCode, errMsg *string
	if !res.OK {
		c := ports.FirstNonEmpty(res.ErrorCode, "ACTION_FAILED")
		m := ports.SanitizeText(s.redactor, ports.FirstNonEmpty(res.ErrorMessage, "Browser action failed"), extraSecrets)
		errCode = &c
		errMsg = &m
	}
	return DriverOutput{
		OK:            res.OK,
		Output:        ports.SanitizeText(s.redactor, res.Output, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Navigated:     curURL != "" && curURL != prevURL && len(dls) == 0,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
		ErrorCode:     errCode,
		ErrorMessage:  errMsg,
	}, nil
}

// dialogShortCircuitOutput returns an immediate, non-deadlocking DriverOutput
// when an action triggers a synchronous JavaScript modal dialog, surfacing the
// dialog in effects.dialogs so callers can follow up with ActionDialog.
func (s *cdpSession) dialogShortCircuitOutput(
	pageURL, pageTitle, dialogSummary string,
	extraSecrets []string,
) DriverOutput {
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	sanitizedDlg := ports.SanitizeText(s.redactor, dialogSummary, extraSecrets)
	if sanitizedDlg != "" && len(dialogs) == 0 {
		dialogs = []string{sanitizedDlg}
	}
	return DriverOutput{
		OK:            true,
		Output:        ports.SanitizeText(s.redactor, "JavaScript dialog opened: "+dialogSummary, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, pageURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, pageTitle, extraSecrets),
		Navigated:     false,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}
}

func buildCDPSnapshotScript(serializedOpts string) string {
	return `(function(opts) {
		var REG_SYM = Symbol.for('ello.cdpRefs');
		var refMap = new Map();
		window[REG_SYM] = refMap;
		var root = opts.selector ? document.querySelector(opts.selector) : (document.body || document.documentElement);
		var pageUrl = window.location.href || '';
		var pageTitle = document.title || '';
		if (!root) {
			return { snapshot: '', url: pageUrl, title: pageTitle };
		}
		var INTERACTIVE = new Set(['A', 'BUTTON', 'INPUT', 'SELECT', 'TEXTAREA', 'SUMMARY']);
		var lines = ['page "' + pageTitle.replace(/"/g, '\\"') + '" url=' + pageUrl];
		var seq = 0;
		var walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
		var cur = root;
		while (cur && lines.length < 300) {
			if (cur instanceof Element) {
				var interactive = INTERACTIVE.has(cur.tagName) || cur.getAttribute('role') === 'button' || cur.getAttribute('role') === 'textbox';
				var txt = String(cur.getAttribute('aria-label') || cur.getAttribute('placeholder') || cur.innerText || cur.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 120);
				if (interactive) {
					seq += 1;
					var ref = '@e' + seq;
					refMap.set(ref, cur);
					lines.push('- ' + cur.tagName.toLowerCase() + (txt ? ' "' + txt.replace(/"/g, '\\"') + '"' : '') + ' [ref=' + ref + ']');
				} else if (!opts.interactiveOnly && txt) {
					lines.push('- ' + cur.tagName.toLowerCase() + ' "' + txt.replace(/"/g, '\\"') + '"');
				}
			}
			cur = walker.nextNode();
		}
		if (seq === 0) {
			var bodyTxt = String(root.innerText || root.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 1200);
			if (bodyTxt) lines.push('- text "' + bodyTxt.replace(/"/g, '\\"') + '"');
		}
		return { snapshot: lines.join('\n'), url: pageUrl, title: pageTitle };
	})(` + serializedOpts + `)`
}

func buildCDPDOMActionScript(serializedArgs string) string {
	return `(function(args) {
		var REG_SYM = Symbol.for('ello.cdpRefs');
		var refMap = window[REG_SYM] instanceof Map ? window[REG_SYM] : null;
		function findTarget() {
			if (args.ref && refMap) {
				var el = refMap.get(args.ref);
				if (el && el.isConnected) return el;
			}
			if (args.selector) {
				try { return document.querySelector(args.selector); } catch (e) { return { __err: String(e) }; }
			}
			return null;
		}
		if (args.action === 'read') {
			var rt = findTarget();
			if (rt && rt.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: rt.__err };
			var src = rt || document.body || document.documentElement;
			return { ok: true, output: src ? String(src.innerText || src.textContent || '').slice(0, 48000) : '' };
		}
		if (args.action === 'scroll') {
			var dx = 0, dy = 0;
			if (args.direction === 'up') dy = -args.amount;
			else if (args.direction === 'left') dx = -args.amount;
			else if (args.direction === 'right') dx = args.amount;
			else dy = args.amount;
			if (args.ref || args.selector) {
				var st = findTarget();
				if (st && st.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: st.__err };
				if (!st) return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
				if (typeof st.scrollBy === 'function' && (st.scrollHeight > st.clientHeight || st.scrollWidth > st.clientWidth)) {
					st.scrollBy(dx, dy);
					return { ok: true, output: 'Scrolled ' + (args.ref || args.selector) + ' ' + args.direction + ' ' + args.amount + 'px' };
				}
				if (typeof st.scrollIntoView === 'function') st.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
				window.scrollBy(dx, dy);
				return { ok: true, output: 'Scrolled ' + (args.ref || args.selector) + ' ' + args.direction + ' ' + args.amount + 'px' };
			}
			window.scrollBy(dx, dy);
			return { ok: true, output: 'Scrolled ' + args.direction + ' ' + args.amount + 'px' };
		}
		if (args.action === 'press') {
			var pe = null;
			if (args.ref || args.selector) {
				pe = findTarget();
				if (pe && pe.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: pe.__err };
				if (!pe) return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector) };
				if (pe.disabled || pe.getAttribute('aria-disabled') === 'true') {
					return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Target element is disabled' };
				}
				if (typeof pe.focus !== 'function') {
					return { ok: false, error_code: 'ELEMENT_NOT_FOCUSABLE', error_message: 'Target element does not support focus()' };
				}
				pe.focus();
				var activeAfter = document.activeElement;
				if (!activeAfter || (activeAfter !== pe && !pe.contains(activeAfter))) {
					return { ok: false, error_code: 'ELEMENT_NOT_FOCUSABLE', error_message: 'Target element refused keyboard focus' };
				}
			} else {
				pe = document.activeElement;
				if (!pe || pe === document.body || pe === document.documentElement) {
					return { ok: false, error_code: 'FOCUS_TARGET_MISSING', error_message: 'No focused element for press action' };
				}
				if (pe.disabled || pe.getAttribute('aria-disabled') === 'true') {
					return { ok: false, error_code: 'ELEMENT_DISABLED', error_message: 'Currently focused element is disabled' };
				}
			}
			pe.dispatchEvent(new KeyboardEvent('keydown', { key: args.key, bubbles: true, cancelable: true }));
			pe.dispatchEvent(new KeyboardEvent('keyup', { key: args.key, bubbles: true, cancelable: true }));
			return { ok: true, output: 'Pressed ' + args.key };
		}
		var target = findTarget();
		if (target && target.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__err };
		if (!target) return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector || '(none)') };
		if (args.action === 'wait') return { ok: true, output: 'Element ready' };
		if (args.action === 'hover') {
			target.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
			return { ok: true, output: 'Hovered ' + (args.ref || args.selector) };
		}
		if (args.action === 'click') {
			if (typeof target.click === 'function') target.click();
			else target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
			return { ok: true, output: 'Clicked ' + (args.ref || args.selector) };
		}
		if (args.action === 'fill' || args.action === 'type') {
			if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
				var proto = target instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
				var desc = Object.getOwnPropertyDescriptor(proto, 'value');
				var nextVal = args.action === 'type' ? (target.value + args.value) : args.value;
				if (desc && typeof desc.set === 'function') desc.set.call(target, nextVal);
				else target.value = nextVal;
				target.dispatchEvent(new Event('input', { bubbles: true }));
				target.dispatchEvent(new Event('change', { bubbles: true }));
				return { ok: true, output: (args.action === 'fill' ? 'Filled ' : 'Typed ') + (args.ref || args.selector) };
			}
			return { ok: false, error_code: 'ELEMENT_NOT_EDITABLE', error_message: 'Target element is not editable' };
		}
		if (args.action === 'select') {
			if (!(target instanceof HTMLSelectElement)) return { ok: false, error_code: 'ELEMENT_NOT_SELECT', error_message: 'Target is not a <select>' };
			var desired = String(args.value == null ? '' : args.value);
			var matched = Array.from(target.options).find(function(opt) {
				return opt.value === desired || String(opt.textContent || '').trim() === desired;
			});
			if (!matched) {
				return { ok: false, error_code: 'OPTION_NOT_FOUND', error_message: 'Option not found: ' + desired };
			}
			if (matched.disabled) {
				return { ok: false, error_code: 'OPTION_DISABLED', error_message: 'Option is disabled: ' + desired };
			}
			var selDesc = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value');
			if (selDesc && typeof selDesc.set === 'function') selDesc.set.call(target, matched.value);
			else target.value = matched.value;
			target.dispatchEvent(new Event('input', { bubbles: true }));
			target.dispatchEvent(new Event('change', { bubbles: true }));
			return { ok: true, output: 'Selected ' + matched.value };
		}
		return { ok: false, error_code: 'UNSUPPORTED_ACTION', error_message: 'Unsupported action: ' + args.action };
	})(` + serializedArgs + `)`
}
