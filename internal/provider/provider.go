package provider

import (
	"os"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider/claude"
	"github.com/thevibeworks/ccx/internal/provider/codex"
	"github.com/thevibeworks/ccx/internal/provider/grok"
)

type Backend interface {
	ID() string
	Homes() []string
	DiscoverProjects() ([]*parser.Project, error)
	ListSessions(query catalog.SessionQuery) ([]*parser.Session, error)
	FindProject(name string) (*parser.Project, error)
	FindSession(projectName, sessionID string) (*parser.Session, error)
	ParseSession(filePath string) (*parser.Session, error)
}

// FileFinder is a backend that can tell from file names which transcript
// an id (or the start of one) belongs to, without reading any.
type FileFinder interface {
	FindSessionFiles(prefix string) []parser.SessionFile
}

// Searcher is a backend that can read a transcript for a search alone: the
// structure of the session and the texts that may match, in a fraction of
// the time and the memory of ParseSession, and kept in no cache.
type Searcher interface {
	ParseForSearch(find *parser.Search, filePath string) (*parser.Session, error)
}

// SessionParser is the part of a Backend that reads one transcript.
type SessionParser interface {
	ParseSession(filePath string) (*parser.Session, error)
}

// ParseForSearch asks p for that, or for the whole session if it has no
// shorter way.
func ParseForSearch(p SessionParser, find *parser.Search, filePath string) (*parser.Session, error) {
	if s, ok := p.(Searcher); ok {
		return s.ParseForSearch(find, filePath)
	}
	return p.ParseSession(filePath)
}

func Default() Backend {
	settings := config.Load()
	var backends []Backend

	claudeBackend := claude.New(settings.ClaudeHome)
	codexBackend := codex.New(settings.CodexHome)
	grokBackend := grok.New(settings.GrokHome)
	claudeEnabled := settings.ProviderEnabled("claude-code")
	codexEnabled := settings.ProviderEnabled("codex")
	grokEnabled := settings.ProviderEnabled("grok")

	if claudeEnabled && dirExists(settings.ClaudeHome) {
		backends = append(backends, claudeBackend)
	}
	if codexEnabled && dirExists(settings.CodexHome) {
		backends = append(backends, codexBackend)
	}
	if grokEnabled && dirExists(settings.GrokHome) {
		backends = append(backends, grokBackend)
	}
	if len(backends) == 0 {
		// No provider home exists yet: return every enabled backend so
		// error messages and doctor output stay provider-aware.
		if claudeEnabled {
			backends = append(backends, claudeBackend)
		}
		if codexEnabled {
			backends = append(backends, codexBackend)
		}
		if grokEnabled {
			backends = append(backends, grokBackend)
		}
	}
	if len(backends) == 1 {
		return backends[0]
	}
	return NewMulti(backends...)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
