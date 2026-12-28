package codex

import (
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// usageMeter turns the running totals of a rollout back into requests, and
// prices each. Codex writes one token_count event per request.
type usageMeter struct {
	seen     tokenUsageTotals
	cost     float64
	unpriced int // tokens of models without a price
	speed    string
	models   parser.ModelUses
	spent    parser.Spending
}

// read returns what was used since the last event, priced as model's. total
// is the thread's own (see ownUsage), last the request the event is about.
func (m *usageMeter) read(total tokenUsageTotals, last *tokenUsageTotals, model string, at time.Time) parser.MessageUsage {
	input := clampNonNegative(total.InputTokens - m.seen.InputTokens)
	cached := clampNonNegative(total.CachedInputTokens - m.seen.CachedInputTokens)
	used := parser.MessageUsage{
		InputTokens:     clampNonNegative(input - cached),
		OutputTokens:    clampNonNegative(total.OutputTokens - m.seen.OutputTokens),
		CacheReadTokens: cached,
		Speed:           m.speed,
		ReasoningTokens: clampNonNegative(total.ReasoningOutputTokens - m.seen.ReasoningOutputTokens),
	}
	// Use max() as the new floor so a running-total regression doesn't
	// double-count on recovery: 100->200->150->250 should emit deltas
	// 100, 0, 50 - not 100, 0, 100.
	m.seen.InputTokens = maxInt(m.seen.InputTokens, total.InputTokens)
	m.seen.OutputTokens = maxInt(m.seen.OutputTokens, total.OutputTokens)
	m.seen.CachedInputTokens = maxInt(m.seen.CachedInputTokens, total.CachedInputTokens)
	m.seen.ReasoningOutputTokens = maxInt(m.seen.ReasoningOutputTokens, total.ReasoningOutputTokens)

	// The first event of a resumed session counts everything before it.
	// How long the request was is said beside the totals.
	length := input
	if last != nil && last.InputTokens > 0 {
		length = last.InputTokens
	}
	parser.PriceRequest(&used, model, length)
	m.cost += used.CostUSD
	m.spent.Add(at, used.CostUSD)
	if !used.Priced {
		m.unpriced += used.Total()
	}
	m.models.Add(model, used.Total())
	return used
}
