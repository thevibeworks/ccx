package render

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ResultText is a tool result as text. Results are a string, a list of
// content blocks, or an object: the blocks are joined, an object is
// opened where it holds an output and is JSON where it does not. It is
// never a Go value.
func ResultText(result any) string {
	switch v := result.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if text := ResultText(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		str := func(k string) string { s, _ := v[k].(string); return s }
		if text := str("text"); text != "" {
			return text
		}
		switch str("type") {
		case "text":
			return ""
		case "image":
			return "[image]"
		case "tool_reference":
			return str("tool_name")
		}
		// Codex shell and patch events.
		if out := str("output"); out != "" {
			return out
		}
		if _, shell := v["stdout"]; shell {
			return strings.TrimSpace(str("stdout") + "\n" + str("stderr"))
		}
		return indentedJSON(v)
	}
	return indentedJSON(result)
}

func indentedJSON(v any) string {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}
