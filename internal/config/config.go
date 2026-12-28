package config

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

func DefaultClaudeHome() string {
	if env := os.Getenv("CLAUDE_CODE_HOME"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func DefaultCodexHome() string {
	if env := os.Getenv("CODEX_HOME"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

func DefaultGrokHome() string {
	if env := os.Getenv("GROK_HOME"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".grok")
}

func ClaudeHome() string {
	if v := viper.GetString("claude_code_home"); v != "" {
		return expandPath(v)
	}
	return DefaultClaudeHome()
}

func GrokHome() string {
	if v := viper.GetString("grok_home"); v != "" {
		return expandPath(v)
	}
	return DefaultGrokHome()
}

func CodexHome() string {
	if v := viper.GetString("codex_home"); v != "" {
		return expandPath(v)
	}
	return DefaultCodexHome()
}

func Theme() string {
	return viper.GetString("theme")
}

// Locale is the configured UI language: auto, en, or zh-CN.
// Empty and "auto" mean "detect from the request".
func Locale() string {
	return viper.GetString("locale")
}

func SyntaxHighlight() bool {
	return viper.GetBool("rendering.syntax_highlight")
}

func ShowThinking() string {
	return viper.GetString("rendering.show_thinking")
}

func CodeTheme() string {
	return viper.GetString("rendering.code_theme")
}

func DefaultExportFormat() string {
	return viper.GetString("export.default_format")
}

// AllowHosts lists the names "ccx web" answers to besides local ones:
// allow_hosts in the config, or CCX_ALLOW_HOSTS with commas between.
func AllowHosts() []string {
	if list, ok := viper.Get("allow_hosts").(string); ok {
		return strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' })
	}
	return viper.GetStringSlice("allow_hosts")
}

func DataDir() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(expandPath(xdg), "ccx")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".ccx", "data")
	}
	return filepath.Join(home, ".local", "share", "ccx")
}

// PriceCatalogPath is where cctrace keeps the prices it looks up.
func PriceCatalogPath() string {
	dir := os.Getenv("CCTRACE_DATA_DIR")
	if dir == "" {
		dir = filepath.Join(filepath.Dir(DataDir()), "cctrace")
	}
	return filepath.Join(expandPath(dir), "pricing.json")
}

// ClaudeStatePaths is where Claude Code may keep its state file: beside its
// home (~/.claude.json), or in it when CLAUDE_CONFIG_DIR moved it.
func ClaudeStatePaths() []string {
	home := filepath.Clean(ClaudeHome())
	return []string{filepath.Join(filepath.Dir(home), ".claude.json"), filepath.Join(home, ".claude.json")}
}

func expandPath(path string) string {
	if len(path) > 0 && path[0] == '~' {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return filepath.Join(home, path[1:])
	}
	return path
}
