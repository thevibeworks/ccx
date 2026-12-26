package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
)

func TestReportPrices_NamesWhatHasNoPrice(t *testing.T) {
	session := func(uses ...parser.ModelUse) *parser.Session {
		s := &parser.Session{}
		for _, u := range uses {
			s.Models.Add(u.Model, u.Tokens)
		}
		return s
	}
	projects := func() []*parser.Project {
		return []*parser.Project{
			{Sessions: []*parser.Session{session(parser.ModelUse{Model: "claude-opus-5-6", Tokens: 900_000}, parser.ModelUse{Model: "gpt-7-astra", Tokens: 60_000})}},
			{Sessions: []*parser.Session{session(parser.ModelUse{Model: "gpt-7-astra", Tokens: 30_000}, parser.ModelUse{Model: "", Tokens: 10_000})}},
		}
	}
	t.Cleanup(func() { parser.SetPriceCatalog("") })

	parser.SetPriceCatalog("/nowhere/pricing.json")
	ok, warnings := reportPrices(projects())
	if !strings.Contains(ok, "cover 90.0% of 1.0M tokens") || len(warnings) != 1 ||
		!strings.Contains(warnings[0], "No price for 10.0% of the tokens") ||
		!strings.Contains(warnings[0], "gpt-7-astra (90.0k), (no model named) (10.0k)") || !strings.Contains(warnings[0], "/nowhere/pricing.json") {
		t.Errorf("without a catalog: %q %q", ok, warnings)
	}

	path := filepath.Join(t.TempDir(), "pricing.json")
	if err := os.WriteFile(path, []byte(`{"checkedAt":"2027-02-01T10:00:00Z","catalog":{"gpt-7-astra":{"input":7,"output":35,"cacheRead":0.35}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	parser.SetPriceCatalog(path)
	ok, warnings = reportPrices(projects())
	if !strings.Contains(ok, "cover 99.0%") || !strings.Contains(ok, "gpt-7-astra from cctrace's list of 2027-02-01") || len(warnings) != 1 || strings.Contains(warnings[0], "gpt-7") {
		t.Errorf("with a catalog: %q %q", ok, warnings)
	}
	if ok, warnings = reportPrices(nil); len(warnings) != 0 || strings.Contains(ok, "cover") {
		t.Errorf("with no sessions: %q %q", ok, warnings)
	}
}
