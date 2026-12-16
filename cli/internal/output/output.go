// Package output renders structured JSON and tabular CLI output.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
)

// ErrorEnvelope is the uniform structured error format printed by ello CLI
// when a command or API call fails.
type ErrorEnvelope struct {
	OK        bool           `json:"ok"`
	ErrorCode string         `json:"error_code"`
	Message   string         `json:"message"`
	UsageHint string         `json:"usage_hint,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// Printer writes command results to stdout/stderr in JSON or plain table format.
type Printer struct {
	Out      io.Writer
	Err      io.Writer
	JSONMode bool
	IsTTY    bool
}

// DetectTTY reports whether w is backed by an interactive character device.
func DetectTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// NewPrinter constructs a Printer. JSONMode defaults to true for predictable
// automation and Agent consumption.
func NewPrinter(out, errOut io.Writer, jsonMode, isTTY bool) *Printer {
	return &Printer{
		Out:      out,
		Err:      errOut,
		JSONMode: jsonMode,
		IsTTY:    isTTY,
	}
}

// WriteJSON encodes v as formatted JSON onto Out.
func (p *Printer) WriteJSON(v any) error {
	enc := json.NewEncoder(p.Out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// WriteError emits a structured ErrorEnvelope. In JSONMode it prints JSON to
// Err; otherwise it writes a concise human-readable line with optional hint.
func (p *Printer) WriteError(code, message, usageHint string) error {
	return p.WriteErrorWithDetails(code, message, usageHint, nil)
}

// WriteErrorWithDetails emits a structured ErrorEnvelope with optional details.
func (p *Printer) WriteErrorWithDetails(code, message, usageHint string, details map[string]any) error {
	env := ErrorEnvelope{
		OK:        false,
		ErrorCode: code,
		Message:   message,
		UsageHint: usageHint,
		Details:   details,
	}
	if p.JSONMode {
		enc := json.NewEncoder(p.Err)
		enc.SetEscapeHTML(false)
		return enc.Encode(env)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "error [%s]: %s\n", env.ErrorCode, env.Message)
	if env.UsageHint != "" {
		fmt.Fprintf(&b, "hint: %s\n", env.UsageHint)
	}
	_, err := io.WriteString(p.Err, b.String())
	return err
}

// WriteLine writes a single plain-text line to Out.
func (p *Printer) WriteLine(line string) error {
	_, err := fmt.Fprintln(p.Out, line)
	return err
}

// WriteKV renders aligned key-value pairs using text/tabwriter without ANSI
// decoration when IsTTY is false.
func (p *Printer) WriteKV(pairs [][2]string) error {
	rows := make([][]string, 0, len(pairs))
	for _, pair := range pairs {
		rows = append(rows, []string{pair[0], pair[1]})
	}
	return p.WriteTable(nil, rows)
}

// WriteTable renders headers and rows via text/tabwriter without ANSI escape
// sequences when IsTTY is false.
func (p *Printer) WriteTable(headers []string, rows [][]string) error {
	tw := tabwriter.NewWriter(p.Out, 0, 4, 2, ' ', 0)
	if len(headers) > 0 {
		if _, err := fmt.Fprintln(tw, strings.Join(headers, "\t")); err != nil {
			return err
		}
		if p.IsTTY {
			sep := make([]string, len(headers))
			for i, h := range headers {
				sep[i] = strings.Repeat("-", len(h))
			}
			if _, err := fmt.Fprintln(tw, strings.Join(sep, "\t")); err != nil {
				return err
			}
		}
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(tw, strings.Join(row, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}
