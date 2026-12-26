package parser

import "strings"

// ResumeCommand is the shell line that goes on with a session, in the
// folder it worked in. Empty for an agent ccx knows no such command of.
func ResumeCommand(provider, cwd, id string) string {
	cd := ""
	if cwd != "" {
		cd = "cd " + shellQuote(cwd) + " && "
	}
	switch provider {
	case "codex":
		return cd + "codex resume " + id
	case "claude-code":
		return cd + "claude --resume " + id
	}
	return ""
}

func shellQuote(s string) string {
	if strings.IndexFunc(s, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/._-+:@%", c))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
