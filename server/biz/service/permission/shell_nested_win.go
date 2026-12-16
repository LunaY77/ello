package permission

import (
	"encoding/base64"
	"strings"
	"unicode/utf16"
)

type pwshValueFlagSpec struct {
	minPrefix string
	canonical string
}

var pwshValueFlagSpecs = []pwshValueFlagSpec{
	{"ex", "executionpolicy"},
	{"w", "windowstyle"},
	{"wo", "workingdirectory"},
	{"inp", "inputformat"},
	{"o", "outputformat"},
	{"v", "version"},
	{"con", "configurationname"},
	{"configurationf", "configurationfile"},
	{"se", "settingsfile"},
	{"cu", "custompipename"},
	{"ps", "psconsolefile"},
	{"encodeda", "encodedarguments"},
}

var pwshValueFlagAliases = map[string]struct{}{
	"ep": {}, "wd": {}, "if": {}, "of": {}, "ea": {},
}

func extractCmdNestedScripts(args []string) []string {
	for i, arg := range args {
		lower := strings.ToLower(arg)
		if lower == "/c" || lower == "/k" {
			if i+1 < len(args) {
				rem := args[i+1:]
				if len(rem) == 1 {
					return []string{rem[0]}
				}
				return []string{strings.Join(rem, " ")}
			}
			return nil
		}
		if (strings.HasPrefix(lower, "/c") || strings.HasPrefix(lower, "/k")) && len(arg) > 2 {
			tail := make([]string, 0, len(args)-i)
			tail = append(tail, arg[2:])
			tail = append(tail, args[i+1:]...)
			return []string{strings.Join(tail, " ")}
		}
	}
	return nil
}

func decodePowerShellEncodedCommand(payload string) string {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(trimmed, "="))
		if err != nil {
			return ""
		}
	}
	if len(raw) < 2 {
		return ""
	}
	n := len(raw) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	// Strip leading UTF-16LE BOM (U+FEFF) so BOM-prefixed payloads cannot hide
	// an L3 executable name such as "\ufeffop item get secret".
	for len(u16) > 0 && u16[0] == 0xFEFF {
		u16 = u16[1:]
	}
	decoded := strings.TrimLeft(string(utf16.Decode(u16)), "\ufeff")
	return strings.TrimSpace(decoded)
}

func splitPowerShellFlag(arg string) (name string, inlineVal *string, ok bool) {
	if arg == "-" || arg == "--" || arg == "/" {
		return "", nil, false
	}
	var body string
	switch {
	case strings.HasPrefix(arg, "--"):
		body = arg[2:]
	case strings.HasPrefix(arg, "-"):
		body = arg[1:]
	case strings.HasPrefix(arg, "/") && !strings.ContainsRune(arg[1:], '/'):
		body = arg[1:]
	default:
		return "", nil, false
	}
	if body == "" {
		return "", nil, false
	}
	sepIdx := strings.IndexAny(body, "=:")
	if sepIdx >= 0 {
		name = strings.ToLower(body[:sepIdx])
		val := body[sepIdx+1:]
		inlineVal = &val
	} else {
		name = strings.ToLower(body)
	}
	if name == "" || (!isASCIIAlpha(name[0]) && name != "?") {
		return "", nil, false
	}
	return name, inlineVal, true
}

func isPwshCommandFlag(name string) bool {
	return name == "cmd" || (name != "" && strings.HasPrefix("command", name))
}

func isPwshEncodedCommandFlag(name string) bool {
	return name == "ec" || (name != "" && strings.HasPrefix("encodedcommand", name))
}

func isPwshFileFlag(name string) bool {
	return name != "" && strings.HasPrefix("file", name)
}

func isPwshValueFlag(name string) bool {
	if _, ok := pwshValueFlagAliases[name]; ok {
		return true
	}
	for _, spec := range pwshValueFlagSpecs {
		if strings.HasPrefix(name, spec.minPrefix) && strings.HasPrefix(spec.canonical, name) {
			return true
		}
	}
	return false
}

func joinPowerShellTail(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return strings.Join(args, " ")
}

func extractPwshExplicitScript(flagName string, inlineVal *string, tail []string) (stop bool, script string) {
	if isPwshCommandFlag(flagName) {
		if inlineVal != nil {
			return true, *inlineVal
		}
		if len(tail) > 0 {
			return true, joinPowerShellTail(tail)
		}
		return true, ""
	}
	if isPwshEncodedCommandFlag(flagName) {
		payload := ""
		if inlineVal != nil {
			payload = *inlineVal
		} else if len(tail) > 0 {
			payload = tail[0]
		}
		return true, decodePowerShellEncodedCommand(payload)
	}
	if isPwshFileFlag(flagName) {
		return true, ""
	}
	return false, ""
}

func extractPowerShellNestedScripts(args []string) []string {
	idx := 0
	for idx < len(args) {
		arg := args[idx]
		if arg == "--" {
			if idx+1 < len(args) {
				return []string{joinPowerShellTail(args[idx+1:])}
			}
			return nil
		}
		flagName, inlineVal, ok := splitPowerShellFlag(arg)
		if !ok {
			return []string{joinPowerShellTail(args[idx:])}
		}
		stop, script := extractPwshExplicitScript(flagName, inlineVal, args[idx+1:])
		if stop {
			if script != "" {
				return []string{script}
			}
			return nil
		}
		if inlineVal == nil && isPwshValueFlag(flagName) && idx+1 < len(args) {
			idx += 2
		} else {
			idx++
		}
	}
	return nil
}
