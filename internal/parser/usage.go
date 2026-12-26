package parser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Claude Code writes one API response as several transcript records,
// one per content block (thinking, text, tool_use), and every record
// repeats the response's `usage`. Fable records repeat the final
// figure; Opus 5 records carry the figure as it stood when the block
// was cut, so the first record of a response can say output_tokens 1
// while the last says 342. Summing records therefore overcounts cache
// reads by the block count and can over- or undercount output.
//
// The rule that matches the wire (verified against a cctrace capture
// of 2,607 requests): one usage per response id, the last record wins.

// collapseResponseUsage leaves Usage on the last record of every
// response and clears it on the earlier ones, in place. Records with
// no ResponseID are left alone: they are their own response.
func collapseResponseUsage(messages []*Message) {
	last := make(map[string]*Message)
	for _, msg := range messages {
		if msg == nil || msg.ResponseID == "" || msg.Usage == nil {
			continue
		}
		if prev, ok := last[msg.ResponseID]; ok {
			prev.Usage = nil
		}
		last[msg.ResponseID] = msg
	}
}

// toUsage converts one wire usage into MessageUsage, unpriced.
func (u *usageData) toUsage() *MessageUsage {
	if u == nil {
		return nil
	}
	mu := &MessageUsage{
		InputTokens:       u.InputTokens,
		OutputTokens:      u.OutputTokens,
		CacheReadTokens:   u.CacheReadInputTokens,
		CacheCreateTokens: u.CacheCreationInputTokens,
	}
	if u.CacheCreation != nil {
		mu.CacheCreate1hTokens = u.CacheCreation.Ephemeral1h
	}
	return mu
}

// priceUsage fills in the cost of one response.
func priceUsage(mu *MessageUsage, model string) *MessageUsage {
	if mu != nil {
		PriceRequest(mu, model, mu.InputTokens+mu.CacheReadTokens+mu.CacheCreateTokens)
	}
	return mu
}

// responseUsage is the quick-parse counterpart of collapseResponseUsage:
// a single pass keeps the latest usage seen per response id, and the
// roll-up prices each response once. Records without an id are
// counted individually.
type responseUsage struct {
	byID  map[string]responseUsageEntry
	order []string
	loose []responseUsageEntry
}

type responseUsageEntry struct {
	usage *MessageUsage
	model string
}

func (r *responseUsage) set(id string, usage *MessageUsage, model string) {
	if usage == nil {
		return
	}
	if id == "" {
		r.loose = append(r.loose, responseUsageEntry{usage: usage, model: model})
		return
	}
	if r.byID == nil {
		r.byID = make(map[string]responseUsageEntry)
	}
	if _, seen := r.byID[id]; !seen {
		r.order = append(r.order, id)
	}
	r.byID[id] = responseUsageEntry{usage: usage, model: model}
}

func (r *responseUsage) addTo(stats *SessionStats) (models ModelUses) {
	add := func(e responseUsageEntry) {
		mu := priceUsage(e.usage, e.model)
		models.Add(e.model, mu.Total())
		stats.InputTokens += mu.InputTokens
		stats.OutputTokens += mu.OutputTokens
		stats.CacheReadTokens += mu.CacheReadTokens
		stats.CacheCreateTokens += mu.CacheCreateTokens
		stats.CostUSD += mu.CostUSD
		if !mu.Priced {
			stats.UnpricedTokens += mu.Total()
		}
	}
	for _, id := range r.order {
		add(r.byID[id])
	}
	for _, e := range r.loose {
		add(e)
	}
	return models
}

func (a *AgentUsage) add(mu *MessageUsage) {
	if mu == nil {
		return
	}
	a.InputTokens += mu.InputTokens
	a.OutputTokens += mu.OutputTokens
	a.CacheReadTokens += mu.CacheReadTokens
	a.CacheCreateTokens += mu.CacheCreateTokens
	a.CostUSD += mu.CostUSD
	if !mu.Priced {
		a.UnpricedTokens += mu.Total()
	}
}

func (a *AgentUsage) merge(b AgentUsage) {
	a.InputTokens += b.InputTokens
	a.OutputTokens += b.OutputTokens
	a.CacheReadTokens += b.CacheReadTokens
	a.CacheCreateTokens += b.CacheCreateTokens
	a.CostUSD += b.CostUSD
	a.UnpricedTokens += b.UnpricedTokens
}

// Subagent transcripts are cached one by one under their own path, not
// inside the session's entry: an agent can still be writing when the
// main transcript has not changed, and a stale sum would look final.

// quickAgentUsage reads what one subagent transcript spent. Only lines
// that carry usage are decoded; the rest is most of the file.
func quickAgentUsage(filePath string) (AgentUsage, ModelUses, bool) {
	var total AgentUsage
	file, err := os.Open(filePath)
	if err != nil {
		return total, nil, false
	}
	defer file.Close()

	var responses responseUsage
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	marker := []byte(`"usage"`)
	for scanner.Scan() {
		if !bytes.Contains(scanner.Bytes(), marker) {
			continue
		}
		var raw struct {
			Type    string     `json:"type"`
			Usage   *usageData `json:"usage"`
			Message struct {
				ID    string     `json:"id"`
				Model string     `json:"model"`
				Usage *usageData `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &raw) != nil || (raw.Type != "user" && raw.Type != "assistant") {
			continue
		}
		usage := raw.Usage
		if usage == nil {
			usage = raw.Message.Usage
		}
		responses.set(raw.Message.ID, usage.toUsage(), raw.Message.Model)
	}
	var stats SessionStats
	models := responses.addTo(&stats)
	total = AgentUsage{stats.InputTokens, stats.OutputTokens, stats.CacheReadTokens, stats.CacheCreateTokens, stats.CostUSD, stats.UnpricedTokens}
	return total, models, true
}

// quickAgentEntry is quickAgentUsage in the shape the cache holds.
func quickAgentEntry(filePath string) (*Session, bool) {
	used, models, ok := quickAgentUsage(filePath)
	return &Session{Stats: SessionStats{Agents: used}, Models: models}, ok
}

// isAgentFile goes with SubagentFiles: an agent's transcript lies under
// subagents/, directly or in the directory of the workflow that started it.
func isAgentFile(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "agent-") && strings.Contains(filepath.ToSlash(path), "/subagents/")
}

// cachedAgentUsage sums a session's subagents, reading only the
// transcripts that changed since they were last read.
func cachedAgentUsage(mainSessionPath string) (total AgentUsage, models ModelUses) {
	for _, file := range SubagentFiles(mainSessionPath) {
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		entry, hit := MetaLookup(file, info.ModTime(), info.Size())
		if !hit {
			var ok bool
			if entry, ok = quickAgentEntry(file); !ok {
				continue
			}
			MetaStore(file, info.ModTime(), info.Size(), entry)
		}
		if entry != nil {
			total.merge(entry.Stats.Agents)
			models = models.With(entry.Models)
		}
	}
	return total, models
}
