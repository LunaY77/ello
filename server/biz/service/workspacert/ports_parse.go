package workspacert

import (
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	lsofHexEscapeRe = regexp.MustCompile(`\\x([0-9a-fA-F]{2})`)
	listenSuffixRe  = regexp.MustCompile(`(?i)\s*\(LISTEN\)\s*$`)
)

// BuildPortURL formats a listening host/port pair as an openable http(s) URL.
func BuildPortURL(host string, port int) string {
	scheme := "http"
	if port == 443 {
		scheme = "https"
	}
	stripped := strings.TrimSpace(host)
	if strings.HasPrefix(stripped, "[") && strings.HasSuffix(stripped, "]") {
		stripped = stripped[1 : len(stripped)-1]
	}
	if idx := strings.IndexByte(stripped, '%'); idx >= 0 {
		stripped = stripped[:idx]
	}
	if isUnspecifiedHost(stripped) {
		return fmt.Sprintf("%s://localhost:%d", scheme, port)
	}
	if strings.ContainsRune(stripped, ':') {
		return fmt.Sprintf("%s://[%s]:%d", scheme, stripped, port)
	}
	return fmt.Sprintf("%s://%s:%d", scheme, stripped, port)
}

func isUnspecifiedHost(host string) bool {
	if host == "" || host == "*" || strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsUnspecified()
}

// ParseLsofOutput parses both machine-readable `lsof -F pcn` and table output.
func ParseLsofOutput(output string) []RawListeningSocket {
	rawLines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	first := lines[0]
	if len(first) >= 2 && first[0] == 'p' && isDigitsOnly(first[1:]) {
		return parseLsofFieldFormat(lines)
	}
	out := make([]RawListeningSocket, 0, len(lines))
	for _, l := range lines {
		if sock, ok := parseLsofTableLine(l); ok {
			out = append(out, sock)
		}
	}
	return out
}

func parseLsofFieldFormat(lines []string) []RawListeningSocket {
	var results []RawListeningSocket
	curPID := 0
	curCmd := ""
	for _, line := range lines {
		tag, val := line[0], line[1:]
		switch tag {
		case 'p':
			if pid, err := strconv.Atoi(val); err == nil && pid > 0 {
				curPID = pid
			} else {
				curPID = 0
			}
			curCmd = ""
		case 'c':
			curCmd = strings.TrimSpace(val)
		case 'n':
			if curPID <= 0 {
				continue
			}
			if host, port, ok := parseHostPortToken(val); ok {
				results = append(results, RawListeningSocket{
					PID:         curPID,
					ProcessName: curCmd,
					Host:        host,
					Port:        port,
				})
			}
		}
	}
	return results
}

func parseLsofTableLine(line string) (RawListeningSocket, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "COMMAND ") || !strings.Contains(strings.ToUpper(trimmed), "(LISTEN)") {
		return RawListeningSocket{}, false
	}
	parts := strings.Fields(trimmed)
	if len(parts) < 9 {
		return RawListeningSocket{}, false
	}
	pid, err := strconv.Atoi(parts[1])
	if err != nil || pid < 1 {
		return RawListeningSocket{}, false
	}
	var addrTok string
	for i := len(parts) - 1; i >= 2; i-- {
		if !strings.EqualFold(parts[i], "(LISTEN)") && strings.ContainsRune(parts[i], ':') {
			addrTok = parts[i]
			break
		}
	}
	if addrTok == "" {
		return RawListeningSocket{}, false
	}
	host, port, ok := parseHostPortToken(addrTok)
	if !ok {
		return RawListeningSocket{}, false
	}
	return RawListeningSocket{
		PID:         pid,
		ProcessName: unescapeLsofCommand(parts[0]),
		Host:        host,
		Port:        port,
	}, true
}

func parseHostPortToken(raw string) (string, int, bool) {
	cleaned := strings.TrimSpace(listenSuffixRe.ReplaceAllString(strings.TrimSpace(raw), ""))
	if cleaned == "" || strings.Contains(cleaned, "->") {
		return "", 0, false
	}
	var hostPart, portPart string
	if strings.HasPrefix(cleaned, "[") {
		idx := strings.Index(cleaned, "]:")
		if idx <= 1 {
			return "", 0, false
		}
		hostPart = cleaned[1:idx]
		portPart = cleaned[idx+2:]
	} else if idx := strings.LastIndexByte(cleaned, ':'); idx >= 0 {
		hostPart = cleaned[:idx]
		portPart = cleaned[idx+1:]
	} else {
		return "", 0, false
	}
	if !isDigitsOnly(portPart) {
		return "", 0, false
	}
	port, err := strconv.Atoi(portPart)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	host := strings.TrimSpace(hostPart)
	if host == "" {
		host = "*"
	}
	if strings.ContainsAny(host, `/\ `+"\t") {
		return "", 0, false
	}
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	return host, port, true
}

func unescapeLsofCommand(name string) string {
	return lsofHexEscapeRe.ReplaceAllStringFunc(name, func(m string) string {
		if len(m) != 4 {
			return m
		}
		v, err := strconv.ParseUint(m[2:], 16, 8)
		if err != nil {
			return m
		}
		return string(rune(v))
	})
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sortedPIDKeys(m map[int]*string) []int {
	out := make([]int, 0, len(m))
	for pid := range m {
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
}

func chunkInts(values []int, batchSize int) [][]int {
	if batchSize <= 0 {
		batchSize = defaultPIDBatchSize
	}
	var out [][]int
	for i := 0; i < len(values); i += batchSize {
		end := min(i+batchSize, len(values))
		out = append(out, values[i:end])
	}
	return out
}

func joinIntCSV(values []int) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ",")
}
