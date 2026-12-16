package realtime

import (
	"bytes"
	"encoding/json"
)

func encodeGlobalEventPayload(payload any) json.RawMessage {
	if payload == nil {
		return json.RawMessage("{}")
	}
	if raw, ok := payload.(json.RawMessage); ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return trimmed
		}
		return json.RawMessage("{}")
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(raw)
}

type cancelStreamResponse struct {
	Cancelled bool   `json:"cancelled"`
	StreamID  string `json:"stream_id"`
}

type ptyExitFrame struct {
	Type string `json:"type"`
	Code int    `json:"code"`
}

type ptyReplayDoneFrame struct {
	Type       string `json:"type"`
	TerminalID string `json:"terminal_id"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	Status     string `json:"status"`
}

type ptyPongFrame struct {
	Type string `json:"type"`
}

type ptyErrorFrame struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ptyProcessFrame struct {
	Type   string `json:"type"`
	Active bool   `json:"active"`
	Label  string `json:"label,omitempty"`
}

type ptyControlFrame struct {
	Type   json.RawMessage `json:"type"`
	Data   json.RawMessage `json:"data"`
	Cols   json.RawMessage `json:"cols"`
	Rows   json.RawMessage `json:"rows"`
	Signal json.RawMessage `json:"signal"`
}

func decodeJSONString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", false
	}
	return out, true
}

func decodePositiveIntRaw(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		return 0, false
	}
	n := int(f)
	if float64(n) != f || n < 1 {
		return 0, false
	}
	return n, true
}
