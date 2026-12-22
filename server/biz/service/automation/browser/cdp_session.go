// Native headless Chromium CDP JSON-RPC transport, event state machine, and
// modal-dialog deadlock avoidance primitives.
//
// Lock Ordering Invariants for cdpSession:
//  1. execMu serializes high-level ExecuteAction calls on a single profile.
//  2. writeMu guards outbound WebSocket JSON frame writes (never nested inside
//     pendingMu or evtMu).
//  3. pendingMu guards the in-flight JSON-RPC waiter map (pending). Only map
//     inserts/deletes/lookups occur under pendingMu; channels are buffered(1)
//     and never awaited while holding pendingMu.
//  4. evtMu guards asynchronous CDP event state (consoleErrors, dialogs,
//     dialogOpen, activeDialog, downloads, lastURL, lastTitle, and event
//     notification channels).
//     - None of writeMu, pendingMu, or evtMu are ever held across blocking I/O,
//     process termination, or channel receives.
//     - close() and terminate() never acquire execMu so a wedged page call can
//     always be unblocked by closing the WebSocket and reaping the TreeGuard.
//
// Modal JavaScript Dialog Protocol Invariant:
//   - In Chromium CDP, whenever alert()/confirm()/prompt() opens a modal JS
//     dialog, the page main thread pauses and any Runtime.evaluate request
//     blocks until Page.handleJavaScriptDialog resolves the dialog.
//   - handleEvent tracks Page.javascriptDialogOpening / Page.javascriptDialogClosed
//     to maintain dialogOpen and signal dialogOpenedCh / dialogClosedCh.
//   - callOrDialog races the JSON-RPC reply against dialogOpenedCh so a click
//     or eval that triggers alert() short-circuits immediately with
//     effects.dialogs populated instead of deadlocking until timeout.
//   - While dialogOpen is true (or during ActionDialog), callers MUST read
//     cachedPageMeta() rather than issuing Runtime.evaluate.
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

type cdpRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type cdpWireMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type cdpResponse struct {
	Result json.RawMessage
	Err    error
}

type cdpTrackedDownload struct {
	guid      string
	filename  string
	url       string
	sizeBytes int64
	completed bool
	canceled  bool
}

// cdpActionChannels holds per-action notification channels wired into evtMu
// before dispatching a CDP command.
type cdpActionChannels struct {
	loadCh         chan struct{}
	dlBeginCh      chan struct{}
	dlDoneCh       chan struct{}
	dialogOpenedCh chan struct{}
	dialogClosedCh chan struct{}
}

// cdpSession manages one live headless Chromium process and its page-target
// CDP WebSocket connection.
type cdpSession struct {
	cmd         *exec.Cmd
	guard       proc.TreeGuard
	conn        *websocket.Conn
	downloadDir string
	redactor    *eventbus.SecretRedactor

	execMu  sync.Mutex
	writeMu sync.Mutex
	nextID  atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan cdpResponse

	evtMu           sync.Mutex
	consoleErrors   []string
	dialogs         []string
	dialogOpen      bool
	activeDialog    string
	lastURL         string
	lastTitle       string
	downloads       map[string]*cdpTrackedDownload
	downloadOrder   []string
	loadNotifyCh    chan struct{}
	dlBeginNotifyCh chan struct{}
	dlDoneNotifyCh  chan struct{}
	dlgOpenNotifyCh chan struct{}
	dlgDoneNotifyCh chan struct{}

	dead     atomic.Bool
	closeOne sync.Once
	readDone chan struct{}
	waitDone chan struct{}
}

func (s *cdpSession) isDead() bool {
	return s.dead.Load()
}

// terminate immediately closes the WebSocket and tears down the underlying
// process tree guard (used during pool eviction when no caller context exists).
func (s *cdpSession) terminate() error {
	var firstErr error
	s.closeOne.Do(func() {
		s.dead.Store(true)
		if s.conn != nil {
			_ = s.conn.Close()
		}
		<-s.readDone
		if s.guard != nil {
			if err := s.guard.Close(); err != nil {
				firstErr = err
			}
		}
		select {
		case <-s.waitDone:
		case <-time.After(defaultProcessStopGrace + 500*time.Millisecond):
		}
	})
	return firstErr
}

// close gracefully shuts down the CDP connection and terminates the guarded
// Chromium process group (SIGTERM -> grace -> SIGKILL / Windows Job Object).
func (s *cdpSession) close(ctx context.Context) error {
	var firstErr error
	s.closeOne.Do(func() {
		s.dead.Store(true)
		if s.conn != nil {
			_ = s.conn.Close()
		}
		<-s.readDone
		if s.guard != nil {
			termCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultProcessStopGrace)
			defer cancel()
			if _, err := s.guard.Terminate(termCtx, defaultProcessStopGrace); err != nil {
				firstErr = err
			}
		}
		select {
		case <-s.waitDone:
		case <-time.After(defaultProcessStopGrace + 500*time.Millisecond):
		}
	})
	return firstErr
}

// readLoop demultiplexes inbound CDP WebSocket messages into pending RPC
// responses and asynchronous page/runtime/download/dialog event handlers.
func (s *cdpSession) readLoop() {
	defer close(s.readDone)
	defer func() {
		s.dead.Store(true)
		s.pendingMu.Lock()
		for id, ch := range s.pending {
			ch <- cdpResponse{Err: errors.New("headless CDP connection closed")}
			delete(s.pending, id)
		}
		s.pendingMu.Unlock()
	}()

	for {
		_, raw, err := s.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg cdpWireMessage
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			s.pendingMu.Lock()
			ch, ok := s.pending[msg.ID]
			if ok {
				delete(s.pending, msg.ID)
			}
			s.pendingMu.Unlock()
			if ok {
				if msg.Error != nil {
					ch <- cdpResponse{Err: fmt.Errorf("CDP error %d: %s", msg.Error.Code, msg.Error.Message)}
				} else {
					ch <- cdpResponse{Result: msg.Result}
				}
			}
			continue
		}
		if msg.Method != "" {
			s.handleEvent(msg.Method, msg.Params)
		}
	}
}

// handleEvent updates session event buffers and modal-dialog state from
// unsolicited CDP notifications.
func (s *cdpSession) handleEvent(method string, params json.RawMessage) {
	switch method {
	case "Page.loadEventFired":
		s.evtMu.Lock()
		notifyNonBlocking(s.loadNotifyCh)
		s.evtMu.Unlock()

	case "Runtime.consoleAPICalled":
		var ev struct {
			Type string `json:"type"`
			Args []struct {
				Type        string `json:"type"`
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.Type != "error" {
			return
		}
		parts := make([]string, 0, len(ev.Args))
		for _, arg := range ev.Args {
			switch {
			case strings.TrimSpace(arg.Description) != "":
				parts = append(parts, strings.TrimSpace(arg.Description))
			case arg.Value != nil:
				parts = append(parts, fmt.Sprint(arg.Value))
			}
		}
		if text := strings.TrimSpace(strings.Join(parts, " ")); text != "" {
			s.evtMu.Lock()
			s.consoleErrors = append(s.consoleErrors, text)
			s.evtMu.Unlock()
		}

	case "Runtime.exceptionThrown":
		var ev struct {
			ExceptionDetails json.RawMessage `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &ev) != nil {
			return
		}
		if detail := extractStructuredExceptionDetail(ev.ExceptionDetails); detail != "" {
			s.evtMu.Lock()
			s.consoleErrors = append(s.consoleErrors, "pageerror: "+detail)
			s.evtMu.Unlock()
		}

	case "Log.entryAdded":
		var ev struct {
			Entry struct {
				Level string `json:"level"`
				Text  string `json:"text"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.Entry.Level != "error" {
			return
		}
		if text := strings.TrimSpace(ev.Entry.Text); text != "" {
			s.evtMu.Lock()
			s.consoleErrors = append(s.consoleErrors, text)
			s.evtMu.Unlock()
		}

	case "Page.javascriptDialogOpening":
		var ev struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(params, &ev) != nil {
			return
		}
		dlgType := strings.TrimSpace(ev.Type)
		if dlgType == "" {
			dlgType = "dialog"
		}
		desc := dlgType
		if msg := strings.TrimSpace(ev.Message); msg != "" {
			desc = fmt.Sprintf("%s: %s", dlgType, msg)
		}
		s.evtMu.Lock()
		s.dialogOpen = true
		s.activeDialog = desc
		s.dialogs = append(s.dialogs, desc)
		notifyNonBlocking(s.dlgOpenNotifyCh)
		s.evtMu.Unlock()

	case "Page.javascriptDialogClosed":
		s.evtMu.Lock()
		s.dialogOpen = false
		s.activeDialog = ""
		notifyNonBlocking(s.dlgDoneNotifyCh)
		s.evtMu.Unlock()

	case "Browser.downloadWillBegin", "Page.downloadWillBegin":
		var ev struct {
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.GUID == "" {
			return
		}
		name := strings.TrimSpace(ev.SuggestedFilename)
		if name == "" {
			name = inferFilenameFromURL(ev.URL)
		}
		s.evtMu.Lock()
		if _, exists := s.downloads[ev.GUID]; !exists {
			s.downloadOrder = append(s.downloadOrder, ev.GUID)
		}
		s.downloads[ev.GUID] = &cdpTrackedDownload{
			guid:     ev.GUID,
			filename: name,
			url:      strings.TrimSpace(ev.URL),
		}
		notifyNonBlocking(s.dlBeginNotifyCh)
		s.evtMu.Unlock()

	case "Browser.downloadProgress", "Page.downloadProgress":
		var ev struct {
			GUID          string  `json:"guid"`
			TotalBytes    float64 `json:"totalBytes"`
			ReceivedBytes float64 `json:"receivedBytes"`
			State         string  `json:"state"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.GUID == "" {
			return
		}
		s.evtMu.Lock()
		dl, ok := s.downloads[ev.GUID]
		if ok {
			sz := int64(ev.ReceivedBytes)
			if int64(ev.TotalBytes) > sz {
				sz = int64(ev.TotalBytes)
			}
			dl.sizeBytes = sz
			switch ev.State {
			case "completed":
				dl.completed = true
			case "canceled":
				dl.canceled = true
			}
		}
		if ev.State == "completed" || ev.State == "canceled" {
			notifyNonBlocking(s.dlDoneNotifyCh)
		}
		s.evtMu.Unlock()
	}
}

func notifyNonBlocking(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// call sends a CDP JSON-RPC command and waits until its reply or ctx cancellation.
func (s *cdpSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, _, err := s.callOrDialog(ctx, method, params, nil)
	return raw, err
}

// callOrDialog sends a CDP JSON-RPC command and races the reply against
// dialogOpenedCh. When a synchronous JS alert/confirm/prompt pauses the page
// mid-evaluation, callOrDialog cleans up the pending waiter immediately and
// returns the dialog summary so the caller can report effects.dialogs and let
// the next ActionDialog unblock the page via Page.handleJavaScriptDialog.
func (s *cdpSession) callOrDialog(
	ctx context.Context,
	method string,
	params any,
	dialogOpenedCh <-chan struct{},
) (json.RawMessage, string, error) {
	if s.isDead() {
		return nil, "", errors.New("headless CDP session is closed")
	}
	id := s.nextID.Add(1)
	ch := make(chan cdpResponse, 1)
	s.pendingMu.Lock()
	s.pending[id] = ch
	s.pendingMu.Unlock()

	s.writeMu.Lock()
	wErr := s.conn.WriteJSON(cdpRequest{ID: id, Method: method, Params: params})
	s.writeMu.Unlock()
	if wErr != nil {
		s.removePending(id)
		return nil, "", wErr
	}

	select {
	case resp := <-ch:
		return resp.Result, "", resp.Err
	case <-dialogOpenedCh:
		s.removePending(id)
		return nil, s.currentDialogSummary(), nil
	case <-ctx.Done():
		s.removePending(id)
		return nil, "", ctx.Err()
	}
}

func (s *cdpSession) removePending(id int64) {
	s.pendingMu.Lock()
	delete(s.pending, id)
	s.pendingMu.Unlock()
}

func (s *cdpSession) isDialogOpen() bool {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	return s.dialogOpen
}

func (s *cdpSession) currentDialogSummary() string {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	if s.activeDialog != "" {
		return s.activeDialog
	}
	if len(s.dialogs) > 0 {
		return s.dialogs[len(s.dialogs)-1]
	}
	return "dialog"
}

func (s *cdpSession) markDialogClosed() {
	s.evtMu.Lock()
	s.dialogOpen = false
	s.activeDialog = ""
	s.evtMu.Unlock()
}

func (s *cdpSession) cachedPageMeta() (string, string) {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	return s.lastURL, s.lastTitle
}

func (s *cdpSession) setCachedPageMeta(pageURL, title string) {
	s.evtMu.Lock()
	if strings.TrimSpace(pageURL) != "" {
		s.lastURL = pageURL
	}
	if title != "" {
		s.lastTitle = title
	}
	s.evtMu.Unlock()
}

// resetActionEvents wires fresh per-action event notification channels while
// preserving buffered asynchronous consoleErrors and active dialog state.
func (s *cdpSession) resetActionEvents() cdpActionChannels {
	ch := cdpActionChannels{
		loadCh:         make(chan struct{}, 2),
		dlBeginCh:      make(chan struct{}, 4),
		dlDoneCh:       make(chan struct{}, 4),
		dialogOpenedCh: make(chan struct{}, 2),
		dialogClosedCh: make(chan struct{}, 2),
	}
	s.evtMu.Lock()
	// Keep asynchronous consoleErrors emitted between actions and keep
	// dialogOpen/activeDialog intact until Page.javascriptDialogClosed arrives.
	s.dialogs = nil
	clear(s.downloads)
	s.downloadOrder = nil
	s.loadNotifyCh = ch.loadCh
	s.dlBeginNotifyCh = ch.dlBeginCh
	s.dlDoneNotifyCh = ch.dlDoneCh
	s.dlgOpenNotifyCh = ch.dialogOpenedCh
	s.dlgDoneNotifyCh = ch.dialogClosedCh
	s.evtMu.Unlock()
	return ch
}

// drainActionEvents atomically snapshots and clears per-action console errors,
// dialogs, and downloads, sanitizing all strings through SecretRedactor.
func (s *cdpSession) drainActionEvents(extraSecrets []string) (consoleErrors, dialogs []string, downloads []DownloadEffect) {
	s.evtMu.Lock()
	rawErrs := append([]string(nil), s.consoleErrors...)
	rawDialogs := append([]string(nil), s.dialogs...)
	tracked := make([]cdpTrackedDownload, 0, len(s.downloadOrder))
	for _, guid := range s.downloadOrder {
		if dl, ok := s.downloads[guid]; ok && !dl.canceled {
			tracked = append(tracked, *dl)
		}
	}
	s.consoleErrors = nil
	s.dialogs = nil
	clear(s.downloads)
	s.downloadOrder = nil
	s.evtMu.Unlock()

	consoleErrors = ports.SanitizeSlice(s.redactor, mergeUniqueErrors(rawErrs), extraSecrets)
	dialogs = ports.SanitizeSlice(s.redactor, rawDialogs, extraSecrets)
	downloads = make([]DownloadEffect, 0, len(tracked))
	for _, dl := range tracked {
		sz := dl.sizeBytes
		mimeType := mime.TypeByExtension(filepath.Ext(dl.filename))
		savedPath := filepath.Join(s.downloadDir, dl.guid)
		if fi, err := os.Stat(savedPath); err == nil && !fi.IsDir() {
			if fi.Size() > sz {
				sz = fi.Size()
			}
			if mimeType == "" {
				if f, oErr := os.Open(savedPath); oErr == nil {
					buf := make([]byte, 512)
					n, _ := f.Read(buf)
					_ = f.Close()
					if n > 0 {
						mimeType = http.DetectContentType(buf[:n])
					}
				}
			}
		}
		if semi := strings.IndexByte(mimeType, ';'); semi >= 0 {
			mimeType = strings.TrimSpace(mimeType[:semi])
		}
		downloads = append(downloads, DownloadEffect{
			Filename:  ports.SanitizeText(s.redactor, dl.filename, extraSecrets),
			URL:       ports.SanitizeText(s.redactor, dl.url, extraSecrets),
			MimeType:  ports.SanitizeText(s.redactor, mimeType, extraSecrets),
			SizeBytes: sz,
		})
	}
	return consoleErrors, dialogs, downloads
}

func (s *cdpSession) hasPendingDownloads() bool {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	for _, dl := range s.downloads {
		if !dl.completed && !dl.canceled {
			return true
		}
	}
	return false
}

func (s *cdpSession) hasAnyDownload() bool {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	return len(s.downloadOrder) > 0
}

func (s *cdpSession) waitForDownloads(ctx context.Context, dlDoneCh <-chan struct{}, limit time.Duration) {
	if !s.hasPendingDownloads() {
		return
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for s.hasPendingDownloads() {
		select {
		case <-dlDoneCh:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// currentPageMeta queries the live page URL and title via Runtime.evaluate and
// updates the cached metadata. Callers MUST NOT invoke currentPageMeta when
// isDialogOpen() is true or while executing ActionDialog, because Chromium
// blocks Runtime.evaluate while a modal JS dialog is open.
func (s *cdpSession) currentPageMeta(ctx context.Context) (pageURL, title string) {
	if s.isDialogOpen() {
		return s.cachedPageMeta()
	}
	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    "({ url: window.location.href || '', title: document.title || '' })",
		"returnByValue": true,
	})
	if err != nil {
		return s.cachedPageMeta()
	}
	var out struct {
		Result struct {
			Value struct {
				URL   string `json:"url"`
				Title string `json:"title"`
			} `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &out) == nil && out.Result.Value.URL != "" {
		s.setCachedPageMeta(out.Result.Value.URL, out.Result.Value.Title)
		return out.Result.Value.URL, out.Result.Value.Title
	}
	return s.cachedPageMeta()
}
