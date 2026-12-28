package parser

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ModelPricing holds the per-million-token USD price for each token
// category. It stays comparable: a cache asks with == whether the price it
// used is still the price.
type ModelPricing struct {
	Model           string  // Canonical short model name
	InputPer1M      float64 // USD per 1,000,000 input tokens
	OutputPer1M     float64 // USD per 1,000,000 output tokens
	CacheReadPer1M  float64 // USD per 1,000,000 cache-read input tokens
	CacheWritePer1M float64 // USD per 1,000,000 cache-creation input tokens (5-minute TTL)
	// CacheWrite1hPer1M prices the 1-hour TTL cache write, 2x input on
	// every Anthropic tier. Zero means the vendor has one write rate,
	// and every cache-write token is billed at CacheWritePer1M.
	CacheWrite1hPer1M float64
	// Some models cost more when a request is long. A request with more
	// than LongOver input tokens, cached ones included, pays LongInput
	// times every input rate and LongOutput times the output rate, for all
	// of its tokens. Zero LongOver means one price for every length.
	LongOver              int
	LongInput, LongOutput float64
	// Fast is what the vendor's fast mode costs, as a multiple of every rate
	// above. Zero means the vendor names no price for it. FastShort: it names
	// none for long requests.
	Fast      float64
	FastShort bool
}

// PricesReadOn is when the rows below were last compared with the pages
// they cite.
const PricesReadOn = "2026-12-28"

// claude builds a row from Anthropic's base prices. Cache writes cost 1.25x
// (5 minutes) and 2x (1 hour) the input price on every model; cache reads
// differ by model.
func claude(input, output, cacheRead float64) ModelPricing {
	return ModelPricing{InputPer1M: input, OutputPer1M: output, CacheReadPer1M: cacheRead,
		CacheWritePer1M: input * 1.25, CacheWrite1hPer1M: input * 2}
}

// openai builds a row from OpenAI's short-context prices. Reasoning tokens
// are output tokens. Older models have no price for cache writes.
func openai(input, output, cached, write float64) ModelPricing {
	return ModelPricing{InputPer1M: input, OutputPer1M: output, CacheReadPer1M: cached, CacheWritePer1M: write}
}

func (p ModelPricing) long(over int, input, output float64) ModelPricing {
	p.LongOver, p.LongInput, p.LongOutput = over, input, output
	return p
}

func (p ModelPricing) fast(times float64) ModelPricing {
	p.Fast = times
	return p
}

func (p ModelPricing) fastShort(times float64) ModelPricing {
	p.Fast, p.FastShort = times, true
	return p
}

// pricingTable maps canonical model names to their list price. A model is priced under its own name only: the next version of a
// family has often had another price, and a wrong number is worse than
// "unknown". So a new model needs a row here, taken from the vendor's own
// page and nowhere else.
var pricingTable = map[string]ModelPricing{
	// Anthropic. https://platform.claude.com/docs/en/about-claude/pricing
	"claude-fable-5-2":  claude(8, 40, 0.20).fast(2),
	"claude-fable-5-1":  claude(10, 50, 0.25),
	"claude-fable-5":    claude(10, 50, 1),
	"claude-mythos-5-2": claude(8, 40, 0.20).fast(2),
	"claude-mythos-5-1": claude(10, 50, 0.25),
	"claude-mythos-5":   claude(10, 50, 1),
	"claude-opus-5-6":   claude(4, 20, 0.20).fast(2),
	"claude-opus-5-5":   claude(4, 20, 0.20).fast(2),
	"claude-opus-5":     claude(5, 25, 0.50).fast(2),
	"claude-opus-4-8":   claude(5, 25, 0.50),
	"claude-opus-4-7":   claude(5, 25, 0.50),
	"claude-opus-4-6":   claude(5, 25, 0.50),
	"claude-opus-4-5":   claude(5, 25, 0.50),
	"claude-opus-4-1":   claude(15, 75, 1.50),
	"claude-opus-4":     claude(15, 75, 1.50),
	"claude-sonnet-5-6": claude(2, 10, 0.10),
	"claude-sonnet-5-5": claude(2, 10, 0.10),
	"claude-sonnet-5":   claude(2, 10, 0.20),
	"claude-sonnet-4-6": claude(3, 15, 0.30),
	"claude-sonnet-4-5": claude(3, 15, 0.30),
	"claude-sonnet-4":   claude(3, 15, 0.30),
	"claude-haiku-5-5":  claude(0.10, 0.50, 0.01).long(100_000, 5, 5),
	"claude-haiku-4-5":  claude(1, 5, 0.10),
	// No longer on that page. From modelCost.ts in the Claude Code source,
	// which `make verify-pricing` compares against.
	"claude-3-7-sonnet": claude(3, 15, 0.30),
	"claude-3-5-sonnet": claude(3, 15, 0.30),
	"claude-3-5-haiku":  claude(0.80, 4, 0.08),

	// OpenAI. https://developers.openai.com/api/docs/pricing
	// "Above 272,000 input tokens, Long rates apply to all input and output
	// tokens in that request."
	"gpt-6.3-astra": openai(8, 40, 0.40, 10).long(272_000, 2, 1.5).fast(2),
	"gpt-6.2-astra": openai(8, 40, 0.40, 10).long(272_000, 2, 1.5).fast(2),
	"gpt-6-astra":   openai(10, 50, 1, 12.50).long(272_000, 2, 1.5).fast(2),
	"gpt-6.2-sol":   openai(2, 10, 0.10, 2.50).long(272_000, 2, 1.5).fast(2),
	"gpt-6.1-sol":   openai(2, 10, 0.10, 2.50).long(272_000, 2, 1.5).fast(2),
	"gpt-6-sol":     openai(2, 10, 0.20, 2.50).long(272_000, 2, 1.5).fast(2),
	"gpt-6.1-terra": openai(1, 5, 0.05, 1.25).long(272_000, 2, 1.5).fast(2),
	"gpt-6-luna":    openai(0.10, 0.50, 0.01, 0.125).long(272_000, 2, 1.5).fast(2),
	"gpt-5.6-sol":   openai(5, 30, 0.50, 6.25).long(272_000, 2, 1.5).fast(2),
	"gpt-5.6-terra": openai(2, 12, 0.20, 2.50).long(272_000, 2, 1.5).fast(2),
	"gpt-5.6-luna":  openai(0.20, 1.20, 0.02, 0.25).long(272_000, 2, 1.5).fast(2),
	"gpt-5.5":       openai(5, 30, 0.50, 0).long(272_000, 2, 1.5).fastShort(2.5),
	"gpt-5.4":       openai(2.50, 15, 0.25, 0).long(272_000, 2, 1.5).fastShort(2),
	"gpt-5.4-mini":  openai(0.75, 4.50, 0.075, 0).fast(2),
	"gpt-5.4-nano":  openai(0.20, 1.25, 0.02, 0),
	"gpt-5.3-codex": openai(1.75, 14, 0.175, 0).fast(2),
	"gpt-5.2":       openai(1.75, 14, 0.175, 0).fast(2),
	"gpt-5.1":       openai(1.25, 10, 0.125, 0).fast(2),
	// OpenAI, no longer on that page: each model's own page,
	// https://developers.openai.com/api/docs/models/<model>
	"gpt-5.2-codex":      openai(1.75, 14, 0.175, 0),
	"gpt-5.1-codex-max":  openai(1.25, 10, 0.125, 0),
	"gpt-5.1-codex":      openai(1.25, 10, 0.125, 0),
	"gpt-5.1-codex-mini": openai(0.25, 2, 0.025, 0),
	"gpt-5-codex":        openai(1.25, 10, 0.125, 0),
	"gpt-5":              openai(1.25, 10, 0.125, 0),
	"gpt-5-mini":         openai(0.25, 2, 0.025, 0),
	"gpt-5-nano":         openai(0.05, 0.40, 0.005, 0),
}

// modelAliases are other names the vendors give to a model above.
var modelAliases = map[string]string{
	"claude-opus-4-0":   "claude-opus-4",
	"claude-sonnet-4-0": "claude-sonnet-4",
	"gpt-5.6":           "gpt-5.6-sol",
}

// modelSuffix is what follows a model's name without making it another
// model: a snapshot date, a Bedrock revision.
var modelSuffix = regexp.MustCompile(`(-latest|[-@]\d{8}|-\d{4}-\d{2}-\d{2})?(-v\d+(:\d+)?)?$`)

// CanonicalModel is the name a model has in the table. Transcripts name it
// as it was asked for: with a date, a context size ("[1m]"), or the prefix
// of a gateway or a cloud region.
func CanonicalModel(model string) string {
	name, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(model)), "[")
	name = name[strings.LastIndex(name, "/")+1:]
	if _, after, ok := strings.Cut(name, "anthropic."); ok {
		name = after
	}
	name = modelSuffix.ReplaceAllString(name, "")
	if strings.HasPrefix(name, "claude-") {
		name = strings.ReplaceAll(name, ".", "-") // OpenRouter: claude-opus-4.5
	}
	if to, ok := modelAliases[name]; ok {
		name = to
	}
	return name
}

// LookupPricing returns the price of a model, or nil when ccx does not know
// one: callers treat nil as "cost unavailable" rather than guessing. The
// result is shared; do not change it.
func LookupPricing(model string) *ModelPricing {
	set := prices.Load()
	if known, ok := set.byModel.Load(model); ok {
		return known.(*ModelPricing)
	}
	name := CanonicalModel(model)
	p, ok := set.priceOf(name)
	var found *ModelPricing
	if ok {
		p.Model = name
		found = &p
	}
	set.byModel.Store(model, found)
	return found
}

// priceOf looks in three places. Anthropic's own list, as Claude Code last
// got it, is the vendor speaking and wins from the day after the table was
// read. Then the table, read by hand from the vendors' pages. Then cctrace's
// copy of a third party's list, for models newer than this binary.
func (set *priceSet) priceOf(name string) (ModelPricing, bool) {
	table, inTable := pricingTable[name]
	if p, ok := set.vendorPrice(name); ok {
		if p.Fast == 0 && p.InputPer1M == table.InputPer1M {
			p.Fast = table.Fast // the list leaves it out where Claude Code cannot use it
		}
		return p, true
	}
	if inTable {
		return table, true
	}
	return set.fromCatalog(name)
}

// vendorPrice is what Anthropic's list says of a model, when it is to be
// asked: about a model the table lacks, or once it is newer than the table.
func (set *priceSet) vendorPrice(name string) (ModelPricing, bool) {
	list := set.official()
	p, ok := list.Models[name]
	_, inTable := pricingTable[name]
	return p, ok && (!inTable || list.Day > PricesReadOn)
}

// PriceCatalog is the list cctrace keeps at
// ~/.local/share/cctrace/pricing.json. It learns of new models without an
// upgrade, which this binary cannot: ccx makes no network requests.
type PriceCatalog struct {
	CheckedAt string `json:"checkedAt"`
	Models    map[string]struct {
		Input      float64  `json:"input"`
		Output     float64  `json:"output"`
		CacheRead  *float64 `json:"cacheRead"`
		CacheWrite float64  `json:"cacheWrite"`
	} `json:"catalog"`
}

// priceSet is everything a price is looked up in. It is replaced whole, so a
// reader sees the old prices or the new ones.
type priceSet struct {
	byModel  sync.Map // model as written -> *ModelPricing
	load     func() PriceCatalog
	official func() OfficialPrices
	files    []string // cctrace's list, then where Claude Code may keep its state
	stamp    string   // of the files, when they were named
}

var prices atomic.Pointer[priceSet]

// SetPriceCatalog names the files that know prices the table does not:
// cctrace's list, and Claude Code's state file, which holds Anthropic's. Call
// it at startup. A missing file is no error; both are read when first needed.
func SetPriceCatalog(path string, claudeState ...string) {
	set := &priceSet{files: append([]string{path}, claudeState...)}
	set.stamp = stampFiles(set.files)
	set.load = sync.OnceValue(func() (c PriceCatalog) {
		if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &c) != nil {
			return PriceCatalog{}
		}
		return c
	})
	set.official = sync.OnceValue(func() OfficialPrices {
		for _, file := range claudeState {
			if o := readOfficialPrices(file); len(o.Models) > 0 {
				return o
			}
		}
		return OfficialPrices{}
	})
	prices.Store(set)
}

// ReloadPrices reads the files again if one has changed, so that a server
// that runs for weeks does not go on with the prices of its first day.
func ReloadPrices() {
	if set := prices.Load(); stampFiles(set.files) != set.stamp {
		SetPriceCatalog(set.files[0], set.files[1:]...)
	}
}

func stampFiles(files []string) string {
	var b strings.Builder
	for _, file := range files {
		if info, err := os.Stat(file); err == nil {
			fmt.Fprintf(&b, "%d.%d ", info.ModTime().UnixNano(), info.Size())
		} else {
			b.WriteString("- ")
		}
	}
	return b.String()
}

func init() { SetPriceCatalog("") }

// PriceCatalogInUse returns the catalog and its path. It has no models when
// there is no file.
func PriceCatalogInUse() (PriceCatalog, string) {
	set := prices.Load()
	return set.load(), set.files[0]
}

// OfficialPrices is Anthropic's own price list. Claude Code asks for it when
// it starts and keeps the answer in its state file.
type OfficialPrices struct {
	Day    string // when Claude Code got it, YYYY-MM-DD; "" when there is none
	Models map[string]ModelPricing
}

// OfficialPricesInUse is the list as last read.
func OfficialPricesInUse() OfficialPrices { return prices.Load().official() }

// readOfficialPrices takes the list out of Claude Code's state file. The file
// is not documented, so a row that is not whole is left out, and the table
// goes on answering for it.
func readOfficialPrices(file string) (o OfficialPrices) {
	type rates struct {
		Input   float64 `json:"inputTokens"`
		Output  float64 `json:"outputTokens"`
		Read    float64 `json:"promptCacheReadTokens"`
		Write   float64 `json:"promptCacheWriteTokens"`
		Write1h float64 `json:"promptCacheWrite1hTokens"`
	}
	var state struct {
		At    int64 `json:"additionalModelOptionsAnsweredAt"`
		Costs map[string]struct {
			rates
			Fast *rates `json:"fast"`
			Long *struct {
				rates
				Above int `json:"abovePromptTokens"`
			} `json:"longPrompt"`
		} `json:"additionalModelCostsCache"`
	}
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &state) != nil || state.At <= 0 {
		return o
	}
	o.Day = time.UnixMilli(state.At).UTC().Format(time.DateOnly)
	o.Models = map[string]ModelPricing{}
	for model, c := range state.Costs {
		if !strings.HasPrefix(model, "claude-") || c.Input <= 0 || c.Output <= 0 || c.Read <= 0 || c.Write <= 0 || c.Write1h <= 0 {
			continue
		}
		p := ModelPricing{InputPer1M: c.Input, OutputPer1M: c.Output, CacheReadPer1M: c.Read, CacheWritePer1M: c.Write, CacheWrite1hPer1M: c.Write1h}
		if c.Fast != nil && c.Fast.Input > 0 && c.Fast.Input*c.Output == c.Fast.Output*c.Input {
			p.Fast = c.Fast.Input / c.Input
		}
		if c.Long != nil && c.Long.Above > 0 && c.Long.Input > 0 && c.Long.Output > 0 {
			p = p.long(c.Long.Above, c.Long.Input/c.Input, c.Long.Output/c.Output)
		}
		o.Models[CanonicalModel(model)] = p
	}
	return o
}

// Where the price of a model comes from.
type PriceOrigin int

const (
	PriceUnknown PriceOrigin = iota
	PriceFromTable
	PriceFromVendor // Anthropic's own list
	PriceFromCatalog
)

func PriceSource(model string) PriceOrigin {
	name := CanonicalModel(model)
	if _, ok := prices.Load().vendorPrice(name); ok {
		return PriceFromVendor
	}
	if _, ok := pricingTable[name]; ok {
		return PriceFromTable
	}
	if LookupPricing(model) != nil {
		return PriceFromCatalog
	}
	return PriceUnknown
}

// fromCatalog prices a model only the catalog knows. The table wins where
// both have it: its rows are read from the vendor's page and know about
// long requests, the catalog is a third party's copy and does not. Only
// Claude and GPT models are taken, whose vendors sell them at one list
// price; what an open model costs depends on who runs it, and Grok costs
// are not estimated at all.
func (set *priceSet) fromCatalog(name string) (ModelPricing, bool) {
	anthropic := strings.HasPrefix(name, "claude-")
	if !anthropic && !strings.HasPrefix(name, "gpt-") {
		return ModelPricing{}, false
	}
	m, ok := set.load().Models[name]
	if !ok || m.Input <= 0 || m.Output <= 0 || m.CacheRead == nil {
		return ModelPricing{}, false // free tiers and half a price are no price
	}
	if anthropic {
		return claude(m.Input, m.Output, *m.CacheRead), true
	}
	return openai(m.Input, m.Output, *m.CacheRead, m.CacheWrite), true
}

// forRequest is p for a request with that many input tokens.
func (p *ModelPricing) forRequest(input int) *ModelPricing {
	if p == nil || p.LongOver == 0 || input <= p.LongOver {
		return p
	}
	long := *p
	long.InputPer1M *= p.LongInput
	long.CacheReadPer1M *= p.LongInput
	long.CacheWritePer1M *= p.LongInput
	long.CacheWrite1hPer1M *= p.LongInput
	long.OutputPer1M *= p.LongOutput
	return &long
}

// forRun is the price of one request: at the speed the record names, with that
// many input tokens. nil when the vendor has no such price: the cost is then
// unknown.
func (p *ModelPricing) forRun(speed string, input int) *ModelPricing {
	at := p.atSpeed(speed)
	if at != nil && at != p && p.FastShort && input > p.LongOver {
		return nil
	}
	return at.forRequest(input)
}

func (p *ModelPricing) atSpeed(speed string) *ModelPricing {
	switch strings.ToLower(speed) {
	case "", "standard", "default", "auto":
		return p
	case "fast", "priority": // OpenAI's name for it until July 2026, and still in the record
		if p == nil || p.Fast == 0 {
			return nil
		}
		fast := *p
		fast.InputPer1M *= p.Fast
		fast.OutputPer1M *= p.Fast
		fast.CacheReadPer1M *= p.Fast
		fast.CacheWritePer1M *= p.Fast
		fast.CacheWrite1hPer1M *= p.Fast
		return &fast
	}
	return nil
}

// PriceRequest fills in what one API request cost. input is the length of
// its prompt, cached tokens included. Priced is false when ccx has no price
// for the model, and the figure is then "unknown", never 0.
func PriceRequest(u *MessageUsage, model string, input int) {
	pricing := LookupPricing(model).forRun(u.Speed, input)
	u.CostUSD = ComputeCost(u, pricing)
	u.Priced = pricing != nil
}

// ComputeCost returns USD for the given token usage at the given pricing.
// Returns 0 when pricing is nil.
//
// The four billed categories are disjoint by the MessageUsage contract
// (input excludes cache reads). ReasoningTokens are NOT billed here:
// they are a subset of OutputTokens (OpenAI output_tokens_details) at
// the same rate, so the output term already covers them — adding a
// reasoning term would bill them twice.
func ComputeCost(u *MessageUsage, p *ModelPricing) float64 {
	if u == nil || p == nil {
		return 0
	}
	const perMillion = 1_000_000.0
	cost := 0.0
	cost += float64(u.InputTokens) * p.InputPer1M / perMillion
	cost += float64(u.OutputTokens) * p.OutputPer1M / perMillion
	cost += float64(u.CacheReadTokens) * p.CacheReadPer1M / perMillion
	write5m, write1h := u.CacheCreateTokens, 0
	if p.CacheWrite1hPer1M > 0 && u.CacheCreate1hTokens > 0 {
		write1h = u.CacheCreate1hTokens
		if write1h > write5m {
			write1h = write5m
		}
		write5m -= write1h
	}
	cost += float64(write5m) * p.CacheWritePer1M / perMillion
	cost += float64(write1h) * p.CacheWrite1hPer1M / perMillion
	return cost
}

// ModelUse is how many tokens a session used of one model, and the price
// they were given.
type ModelUse struct {
	Model  string
	Tokens int
	Rate   ModelPricing // zero when the model had no price
}

// ModelUses goes with every cost ccx keeps in a cache. A cost is only as
// good as the price list that was in force, and that changes with the
// binary and with the catalog.
type ModelUses []ModelUse

func (m *ModelUses) Add(model string, tokens int) {
	if tokens == 0 {
		return
	}
	for i := range *m {
		if (*m)[i].Model == model {
			(*m)[i].Tokens += tokens
			return
		}
	}
	*m = append(*m, ModelUse{Model: model, Tokens: tokens, Rate: rateOf(model)})
}

// With returns the uses of both, and changes neither.
func (m ModelUses) With(other ModelUses) ModelUses {
	if len(other) == 0 {
		return m
	}
	sum := append(ModelUses(nil), m...)
	for _, u := range other {
		sum.Add(u.Model, u.Tokens)
	}
	return sum
}

// Current reports whether every price is still the one ccx would use.
func (m ModelUses) Current() bool {
	for _, u := range m {
		if u.Rate != rateOf(u.Model) {
			return false
		}
	}
	return true
}

func rateOf(model string) ModelPricing {
	if p := LookupPricing(model); p != nil {
		return *p
	}
	return ModelPricing{}
}

// KnownModels returns the sorted list of canonical model names with
// pinned pricing. Useful for diagnostics and the doctor command.
func KnownModels() []string {
	names := make([]string, 0, len(pricingTable))
	for name := range pricingTable {
		names = append(names, name)
	}
	// Sort for deterministic output
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && strings.Compare(names[j-1], names[j]) > 0; j-- {
			names[j-1], names[j] = names[j], names[j-1]
		}
	}
	return names
}

// PricingTableCopy returns a defensive copy of the pricing table. Used
// by the ccx-verify-pricing tool to compare against Claude Code source.
func PricingTableCopy() map[string]ModelPricing {
	out := make(map[string]ModelPricing, len(pricingTable))
	for k, v := range pricingTable {
		v.Model = k
		out[k] = v
	}
	return out
}

// PriceDay is the date of the list a model is priced from, "" when it has no
// price.
func PriceDay(model string) string {
	switch PriceSource(model) {
	case PriceFromVendor:
		return OfficialPricesInUse().Day
	case PriceFromTable:
		return PricesReadOn
	case PriceFromCatalog:
		catalog, _ := PriceCatalogInUse()
		return catalog.CheckedAt[:min(len(catalog.CheckedAt), 10)]
	}
	return ""
}

// PromptCost is what it costs to send a prompt of this length again: read
// from the cache, or written to it anew with the given lifetime.
func PromptCost(model, speed string, tokens int, ttl time.Duration) (warm, cold float64, ok bool) {
	p := LookupPricing(model).forRun(speed, tokens)
	if p == nil || p.CacheReadPer1M == 0 || p.CacheWritePer1M == 0 {
		return 0, 0, false
	}
	write := p.CacheWritePer1M
	if ttl > 5*time.Minute && p.CacheWrite1hPer1M > 0 {
		write = p.CacheWrite1hPer1M
	}
	millions := float64(tokens) / 1e6
	return millions * p.CacheReadPer1M, millions * write, true
}
