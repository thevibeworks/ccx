package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
)

// reportPrices says how much of the recorded use ccx can price, and names
// what it cannot. The table in the binary goes stale with every new model;
// the reader should hear that from ccx and not from a bill.
func reportPrices(projects []*parser.Project) (ok string, warnings []string) {
	var used parser.ModelUses
	for _, p := range projects {
		for _, s := range p.Sessions {
			used = used.With(s.Models)
		}
	}
	catalog, path := parser.PriceCatalogInUse()
	sort.SliceStable(used, func(i, j int) bool { return used[i].Tokens > used[j].Tokens })

	total, unpriced, vendor := 0, 0, 0
	var unknown, fromCatalog []string
	for _, u := range used {
		total += u.Tokens
		switch parser.PriceSource(u.Model) {
		case parser.PriceUnknown:
			unpriced += u.Tokens
			name := cleanDisplayText(u.Model)
			if name == "" {
				name = "(no model named)"
			}
			unknown = append(unknown, fmt.Sprintf("%s (%s)", name, formatTokenCount(u.Tokens)))
		case parser.PriceFromVendor:
			vendor += u.Tokens
		case parser.PriceFromCatalog:
			fromCatalog = append(fromCatalog, cleanDisplayText(u.Model))
		}
	}

	ok = "Prices: list prices of " + parser.PricesReadOn
	if total > 0 {
		ok += fmt.Sprintf(" cover %s of %s tokens", shareOf(total-unpriced, total), formatTokenCount(total))
	}
	if vendor > 0 {
		ok += fmt.Sprintf("; Claude at Anthropic's own list of %s, which Claude Code keeps", parser.OfficialPricesInUse().Day)
	}
	if len(fromCatalog) > 0 {
		ok += fmt.Sprintf("; %s from cctrace's list of %.10s", strings.Join(fromCatalog, ", "), catalog.CheckedAt)
	}
	if len(unknown) > 0 {
		advice := "A newer ccx may know them"
		if len(catalog.Models) == 0 {
			advice += ", and so may cctrace: ccx reads the price list it keeps at " + path
		}
		warnings = append(warnings, fmt.Sprintf("No price for %s of the tokens, whose cost shows as unknown: %s. %s",
			shareOf(unpriced, total), strings.Join(unknown, ", "), advice))
	}
	return ok, warnings
}

// shareOf rounds so that "100%" and "0%" mean all and none.
func shareOf(part, whole int) string {
	percent := 100 * float64(part) / float64(whole)
	switch {
	case part == whole:
		return "100%"
	case percent > 99.9:
		return "over 99.9%"
	case part > 0 && percent < 0.1:
		return "under 0.1%"
	}
	return fmt.Sprintf("%.1f%%", percent)
}

func formatTokenCount(n int) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}
