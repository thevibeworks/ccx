package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/redact"
)

// What ccx derives from a transcript is piped into other agents, saved
// and shared, so credentials in it are replaced unless --no-redact asks
// for them. `ccx view` and the web pages show a transcript to the person
// who owns it, and show it as it is.

var noRedact bool

func addRedactFlag(cmds ...*cobra.Command) {
	for _, cmd := range cmds {
		cmd.Flags().BoolVar(&noRedact, "no-redact", false, "keep credentials found in the transcript (default: print [redacted:<kind>])")
	}
}

func init() {
	addRedactFlag(traceCmd, exportCmd, logCmd, insightCmd, searchCmd, sessionsCmd, relatedCmd)
}

func redactor() redact.Redactor { return redact.Redactor{Off: noRedact} }

// noteRedacted says on stderr that something was replaced: a reader who
// needs the value has to know that it was there.
func noteRedacted(c redact.Counts) {
	if n := c.Total(); n > 0 && !noRedact {
		fmt.Fprintf(os.Stderr, "ccx: %d redacted (%s); --no-redact keeps them\n", n, c)
	}
}

// redactingBackend hands out sessions without credentials, for analyses
// that quote other sessions.
type redactingBackend struct {
	provider.Backend
	red redact.Redactor
}

func (b redactingBackend) ParseSession(path string) (*parser.Session, error) {
	s, err := b.Backend.ParseSession(path)
	return b.red.Session(s, redact.Parts{}), err
}
