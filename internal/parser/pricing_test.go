package parser

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Transcripts name a model in many ways. All of them must come down to its
// own row, and to no other model's.
func TestLookupPricing_NamesOneModelEach(t *testing.T) {
	for name, want := range map[string]string{
		"claude-opus-5-6":                              "claude-opus-5-6",
		"claude-opus-5-5":                              "claude-opus-5-5",
		"claude-opus-5":                                "claude-opus-5",
		"claude-opus-5[1m]":                            "claude-opus-5",
		"claude-opus-5-20260601":                       "claude-opus-5",
		"claude-opus-4-20250514":                       "claude-opus-4",
		"claude-opus-4-0":                              "claude-opus-4",
		"claude-opus-4-1-20250805":                     "claude-opus-4-1",
		"CLAUDE-HAIKU-4-5-20251001":                    "claude-haiku-4-5",
		"claude-sonnet-4-5@20250929":                   "claude-sonnet-4-5",
		"claude-3-5-haiku-latest":                      "claude-3-5-haiku",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0": "claude-sonnet-4-5",
		"anthropic.claude-opus-4-6-v1":                 "claude-opus-4-6",
		"anthropic/claude-opus-4.5":                    "claude-opus-4-5",
		"gpt-6.3-astra":                                "gpt-6.3-astra",
		"openai/gpt-5.6-terra":                         "gpt-5.6-terra",
		"gpt-5.6":                                      "gpt-5.6-sol",
		"gpt-5-2025-08-07":                             "gpt-5",
		"gpt-5-codex":                                  "gpt-5-codex",
	} {
		if p := LookupPricing(name); p == nil || p.Model != want {
			t.Errorf("LookupPricing(%q) = %+v, want the row of %s", name, p, want)
		}
	}
	// A new version of a family is a new model with a price of its own.
	for _, name := range []string{"", "<synthetic>", "claude-opus-5-7", "claude-opus-6", "claude-fable-5-3", "claude-opus-42", "claude-opus-5-fast",
		"gpt-7-astra", "gpt-5.6-nova", "gpt-51", "gpt-5o-mini", "gpt-5.4-pro", "gpt-4", "grok-4.5", "kimi-k2-thinking", "llama-3-70b"} {
		if p := LookupPricing(name); p != nil {
			t.Errorf("LookupPricing(%q) = %+v, want no price", name, p)
		}
	}
}

// Spot checks of the table against the vendors' pages: input, output, cache
// read, cache write, 1-hour cache write.
func TestPricingTable_MatchesThePages(t *testing.T) {
	for name, want := range map[string][5]float64{
		"claude-fable-5-2": {8, 40, 0.20, 10, 16},
		"claude-fable-5-1": {10, 50, 0.25, 12.5, 20},
		"claude-opus-5-6":  {4, 20, 0.20, 5, 8},
		"claude-opus-5":    {5, 25, 0.50, 6.25, 10},
		"claude-opus-4-1":  {15, 75, 1.50, 18.75, 30},
		"claude-sonnet-5":  {2, 10, 0.20, 2.5, 4},
		"claude-haiku-5-5": {0.10, 0.50, 0.01, 0.125, 0.20},
		"gpt-6.3-astra":    {8, 40, 0.40, 10, 0},
		"gpt-5.6-sol":      {5, 30, 0.50, 6.25, 0},
		"gpt-5.4":          {2.50, 15, 0.25, 0, 0},
		"gpt-5":            {1.25, 10, 0.125, 0, 0},
	} {
		p := LookupPricing(name)
		if got := [5]float64{p.InputPer1M, p.OutputPer1M, p.CacheReadPer1M, p.CacheWritePer1M, p.CacheWrite1hPer1M}; got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

func TestPriceRequest_LongRequestsCostMore(t *testing.T) {
	cost := func(model string, u MessageUsage) float64 { return priceUsage(&u, model).CostUSD }
	const M = 1e6
	for _, c := range []struct {
		name  string
		model string
		usage MessageUsage
		want  float64
	}{
		{"at the limit", "claude-haiku-5-5", MessageUsage{InputTokens: 10_000, CacheReadTokens: 90_000, OutputTokens: 1000}, (10_000*0.10 + 90_000*0.01 + 1000*0.50) / M},
		{"over it with cached tokens", "claude-haiku-5-5", MessageUsage{InputTokens: 10_001, CacheReadTokens: 90_000, OutputTokens: 1000}, (10_001*0.50 + 90_000*0.05 + 1000*2.50) / M},
		{"input doubles, output does not", "gpt-6.3-astra", MessageUsage{InputTokens: 100_000, CacheReadTokens: 200_000, OutputTokens: 1000}, (100_000*16 + 200_000*0.80 + 1000*60) / M},
		{"one price for every length", "claude-opus-5-6", MessageUsage{InputTokens: 900_000, OutputTokens: 1000}, (900_000*4 + 1000*20) / M},
	} {
		if got := cost(c.model, c.usage); math.Abs(got-c.want) > 1e-12 {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPriceCatalog_FillsInWhatTheTableDoesNotKnow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pricing.json")
	catalog := `{"checkedAt":"2027-02-01T10:00:00Z","catalog":{
		"claude-opus-5-7":{"input":3,"output":15,"cacheRead":0.15,"cacheWrite":3.75},
		"gpt-7-astra":{"input":7,"output":35,"cacheRead":0.35},
		"claude-opus-5-6":{"input":99,"output":99,"cacheRead":99},
		"gpt-7-free":{"input":0,"output":0,"cacheRead":0},
		"gpt-7-half":{"input":1,"output":5},
		"grok-4.5":{"input":2,"output":6,"cacheRead":0.3},
		"kimi-k2-thinking":{"input":0.4,"output":2.5,"cacheRead":0.4}}}`
	if err := os.WriteFile(path, []byte(catalog), 0o600); err != nil {
		t.Fatal(err)
	}
	var uses ModelUses
	uses.Add("claude-opus-5-7", 10)
	uses.Add("claude-opus-5-6", 10)
	t.Cleanup(func() { SetPriceCatalog("") })
	SetPriceCatalog(path)

	if p := LookupPricing("claude-opus-5-7-20270115"); p == nil || p.InputPer1M != 3 || p.CacheWrite1hPer1M != 6 {
		t.Errorf("a new Claude model = %+v, want the catalog's price and Anthropic's rule for cache writes", p)
	}
	if p := LookupPricing("gpt-7-astra"); p == nil || p.OutputPer1M != 35 {
		t.Errorf("a new GPT model = %+v, want the catalog's price", p)
	}
	if p := LookupPricing("claude-opus-5-6"); p.InputPer1M != 4 {
		t.Errorf("the catalog replaced a row of the table: %+v", p)
	}
	for _, name := range []string{"gpt-7-free", "gpt-7-half", "grok-4.5", "kimi-k2-thinking", "gpt-8"} {
		if p := LookupPricing(name); p != nil {
			t.Errorf("LookupPricing(%q) = %+v, want no price", name, p)
		}
	}
	// What was cached without a price is out of date now.
	if uses.Current() {
		t.Error("a price has appeared, and the cache would keep the old cost")
	}
	if uses = uses[1:]; !uses.Current() {
		t.Error("a model whose price is the same must not be read again")
	}
	SetPriceCatalog(filepath.Join(t.TempDir(), "missing.json"))
	if p := LookupPricing("gpt-7-astra"); p != nil {
		t.Errorf("without a catalog: %+v", p)
	}
}

// A cost in the cache is worth as much as the prices behind it. New prices
// must reach sessions whose files have not changed.
func TestMetaCache_ForgetsCostsAtOtherPrices(t *testing.T) {
	InitMetaCache("")
	at := time.Now()
	good, old := &Session{ID: "a"}, &Session{ID: "b"}
	good.Models.Add("claude-opus-5-6", 5)
	old.Models.Add("claude-opus-5-6", 5)
	old.Models[0].Rate.InputPer1M = 5
	MetaStore("a", at, 1, good)
	MetaStore("b", at, 1, old)
	if _, hit := MetaLookup("a", at, 1); !hit {
		t.Error("a session at today's prices should come from the cache")
	}
	if _, hit := MetaLookup("b", at, 1); hit {
		t.Error("a session at other prices must be read again")
	}
}

func TestComputeCost_ReasoningTokensNotBilledSeparately(t *testing.T) {
	// Codex reasoning tokens are a SUBSET of output tokens (OpenAI
	// output_tokens_details) at the same rate — the output term already
	// bills them. A separate reasoning term would double-bill.
	pricing := &ModelPricing{InputPer1M: 10, OutputPer1M: 80}
	usage := &MessageUsage{
		InputTokens:     1_000_000, // $10
		OutputTokens:    1_000_000, // $80, of which 500k is reasoning
		ReasoningTokens: 500_000,   // informational only
	}
	got := ComputeCost(usage, pricing)
	want := 10.0 + 80.0 // 90 USD
	if got != want {
		t.Errorf("ComputeCost = %v, want %v", got, want)
	}
}

func TestComputeCost_AllCategories(t *testing.T) {
	pricing := &ModelPricing{
		InputPer1M: 3.00, OutputPer1M: 15.00, CacheReadPer1M: 0.30, CacheWritePer1M: 3.75,
	}
	usage := &MessageUsage{
		InputTokens:       1_000_000,
		OutputTokens:      1_000_000,
		CacheReadTokens:   1_000_000,
		CacheCreateTokens: 1_000_000,
	}
	got := ComputeCost(usage, pricing)
	want := 3.00 + 15.00 + 0.30 + 3.75 // 22.05 USD
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("ComputeCost = %v, want %v", got, want)
	}
}

func TestComputeCost_SmallNumbersScaleCorrectly(t *testing.T) {
	pricing := &ModelPricing{InputPer1M: 3.00, OutputPer1M: 15.00}
	usage := &MessageUsage{InputTokens: 500, OutputTokens: 200}
	got := ComputeCost(usage, pricing)
	want := 500*3.00/1_000_000.0 + 200*15.00/1_000_000.0
	if math.Abs(got-want) > 1e-12 {
		t.Errorf("ComputeCost = %v, want %v", got, want)
	}
}

func TestComputeCost_NilPricingReturnsZero(t *testing.T) {
	usage := &MessageUsage{InputTokens: 1000, OutputTokens: 1000}
	if got := ComputeCost(usage, nil); got != 0 {
		t.Errorf("ComputeCost(usage, nil) = %v, want 0", got)
	}
}

func TestComputeCost_NilUsageReturnsZero(t *testing.T) {
	pricing := &ModelPricing{InputPer1M: 3.00, OutputPer1M: 15.00}
	if got := ComputeCost(nil, pricing); got != 0 {
		t.Errorf("ComputeCost(nil, pricing) = %v, want 0", got)
	}
}

func TestKnownModels_DeterministicOrder(t *testing.T) {
	a := KnownModels()
	b := KnownModels()
	if len(a) != len(b) {
		t.Fatalf("KnownModels length mismatch: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("KnownModels[%d]: %q vs %q (non-deterministic)", i, a[i], b[i])
		}
	}
}

func TestSessionStats_CostStatusSeparatesUnpricedFromFree(t *testing.T) {
	cases := []struct {
		name  string
		stats SessionStats
		want  string
	}{
		{"no usage", SessionStats{}, ""},
		{"all priced", SessionStats{InputTokens: 10, OutputTokens: 5, CostUSD: 0.01}, "priced"},
		{"all unpriced", SessionStats{InputTokens: 10, OutputTokens: 5, UnpricedTokens: 15}, "unpriced"},
		{"mixed models", SessionStats{InputTokens: 10, OutputTokens: 10, CacheReadTokens: 80, UnpricedTokens: 30, CostUSD: 0.02}, "partial"},
	}
	for _, c := range cases {
		if got := c.stats.CostStatus(); got != c.want {
			t.Errorf("%s: CostStatus() = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestComputeCost_SplitsCacheWriteByTTL(t *testing.T) {
	pricing := &ModelPricing{InputPer1M: 5, OutputPer1M: 25, CacheReadPer1M: 0.5, CacheWritePer1M: 6.25, CacheWrite1hPer1M: 10}
	usage := &MessageUsage{CacheCreateTokens: 1_000_000, CacheCreate1hTokens: 250_000}
	if got, want := ComputeCost(usage, pricing), 750_000*6.25/1e6+250_000*10/1e6; got != want {
		t.Errorf("ComputeCost = %v, want %v", got, want)
	}
	// A vendor with one write rate bills every write token at it.
	flat := &ModelPricing{CacheWritePer1M: 6.25}
	if got, want := ComputeCost(usage, flat), 6.25; got != want {
		t.Errorf("ComputeCost (no 1h rate) = %v, want %v", got, want)
	}
	// The 1h subset can never exceed the total.
	over := &MessageUsage{CacheCreateTokens: 100, CacheCreate1hTokens: 500}
	if got, want := ComputeCost(over, pricing), 100*10/1e6; got != want {
		t.Errorf("ComputeCost (1h > total) = %v, want %v", got, want)
	}
}
