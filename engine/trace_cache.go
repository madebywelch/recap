package engine

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

/*
	Cache rebuilds: responses whose prompt cache was lost, so the context went

back to the provider at the write or full input price. Detection uses only the
recorded token counts. The reason and what the agent waited on are inferred
from timing. See docs/trace-json.md#cache-rebuilds for the rule.
*/

//go:embed trace_cache_lifetimes.json
var shippedCacheLifetimes []byte

type traceCacheProvider struct {
	Name         string   `json:"name"`
	Models       []string `json:"models"`
	ShortMS      int64    `json:"short_ms"`
	LongMS       int64    `json:"long_ms"`
	TypicalMinMS int64    `json:"typical_min_ms"`
	Uncovered    bool     `json:"uncovered"`
	Source       string   `json:"source"`
	Read         string   `json:"read"`
	Note         string   `json:"note"`
}

type traceCacheLifetimes struct {
	Date      string               `json:"date"`
	Providers []traceCacheProvider `json:"providers"`
}

var cacheLifetimes = func() traceCacheLifetimes {
	var list traceCacheLifetimes
	decoder := json.NewDecoder(bytes.NewReader(shippedCacheLifetimes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&list); err != nil || !tracePriceDate(list.Date) {
		panic(fmt.Sprintf("embedded cache lifetimes: %v", err))
	}
	return list
}()

// provider finds the first entry whose model prefix matches the price list's ID for the model.
func (list traceCacheLifetimes) provider(model string) *traceCacheProvider {
	model = strings.ToLower(model)
	for i, p := range list.Providers {
		for _, prefix := range p.Models {
			if strings.HasPrefix(model, prefix) {
				return &list.Providers[i]
			}
		}
	}
	return nil
}

// Thresholds of the shipped rule. A full rebuild reads under a tenth of the prompt the cache
// held. A partial one reads under half of what the previous response read. Losses under
// traceRebuildFloor tokens are left out.
const (
	traceRebuildFullPercent    = 10
	traceRebuildPartialPercent = 50
	traceRebuildFloor          = 1024
)

type TraceCacheRebuild struct {
	Reason          string         `json:"reason"`
	Expected        bool           `json:"expected"`
	Partial         bool           `json:"partial"`
	PauseMS         *int64         `json:"pause_ms"`
	PauseStart      *time.Time     `json:"pause_start,omitempty"`
	PauseEnd        *time.Time     `json:"pause_end,omitempty"`
	LifetimeMS      *int64         `json:"lifetime_ms"`
	LifetimeBasis   string         `json:"lifetime_basis,omitempty"`
	WaitedOn        TraceCacheWait `json:"waited_on"`
	PreviousEvent   string         `json:"previous_response"`
	PreviousPrompt  int64          `json:"previous_prompt_tokens"`
	PreviousRead    int64          `json:"previous_read_tokens"`
	Prompt          int64          `json:"prompt_tokens"`
	Read            int64          `json:"read_tokens"`
	Tokens          int64          `json:"tokens"`
	ChargedAs       string         `json:"charged_as"`
	AvoidableCost   *traceAmount   `json:"avoidable_cost,omitempty"`
	CostUnavailable string         `json:"cost_unavailable,omitempty"`
	Sentence        string         `json:"sentence"`
	fromModel       string
	toModel         string
	provider        *traceCacheProvider
	priced          map[string]int64
}

// TraceCacheWait is what filled the pause before a rebuild.
type TraceCacheWait struct {
	Kind       string `json:"kind"`
	Name       string `json:"name,omitempty"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
	Event      string `json:"event,omitempty"`
}

type TraceCacheRebuilds struct {
	Basis           string                 `json:"basis"`
	AfterPause      TraceCacheRebuildTotal `json:"after_pause"`
	AfterCompaction TraceCacheRebuildTotal `json:"after_compaction"`
	Other           TraceCacheRebuildTotal `json:"other"`
	ShareOfEstimate *float64               `json:"share_of_estimate,omitempty"`
	LifetimesDate   string                 `json:"lifetimes_date"`
}

type TraceCacheRebuildTotal struct {
	Count         int          `json:"count"`
	Tokens        int64        `json:"tokens"`
	AvoidableCost *traceAmount `json:"avoidable_cost,omitempty"`
	Unpriced      int          `json:"unpriced,omitempty"`
}

func (t *TraceCacheRebuildTotal) add(r *TraceCacheRebuild) {
	t.Count++
	t.Tokens += r.Tokens
	if r.AvoidableCost == nil {
		t.Unpriced++
		return
	}
	if t.AvoidableCost == nil {
		t.AvoidableCost = &traceAmount{new(big.Rat)}
	}
	t.AvoidableCost.add(*r.AvoidableCost)
}

type traceCacheAgent struct {
	row, usage        *traceEntry
	prompt, read      int64
	model             string
	writeShort, write int64
	wrote             bool
	compacted         bool
}

// findCacheRebuilds walks each agent's responses in timeline order. Every agent keeps its own cache.
func (b *traceBuilder) findCacheRebuilds(prices tracePriceList) {
	if b.Header.Tool == "gemini" {
		return
	}
	byID := make(map[string]int, len(b.Events))
	for i, e := range b.Events {
		byID[e.ID] = i
	}
	agents := map[string]*traceCacheAgent{}
	summary := TraceCacheRebuilds{Basis: traceCostBasis, LifetimesDate: cacheLifetimes.Date}
	responses := 0
	for _, e := range b.entries {
		if e.Kind == "compaction" {
			if state := agents[e.Agent]; state != nil {
				state.compacted = true
			}
			continue
		}
		if e.Kind != "usage" || e.Tokens == nil {
			continue
		}
		row := e
		if e.response != nil {
			row = e.response
		}
		size := e.Tokens.contextSize(b.Header.Tool)
		state := agents[e.Agent]
		next := &traceCacheAgent{row: row, usage: e, model: traceResponseModel(e)}
		if state != nil {
			next.writeShort, next.write, next.wrote = state.writeShort, state.write, state.wrote
		}
		if w := traceCount(e.Tokens.CacheWrite); w > 0 {
			next.write, next.writeShort, next.wrote = w, w-traceCount(e.Tokens.CacheWriteLong), true
		}
		responses++
		if size == nil {
			agents[e.Agent] = next // A missing input count breaks the comparison.
			next.prompt = -1
			continue
		}
		next.prompt, next.read = *size, traceCount(e.Tokens.Cached)
		agents[e.Agent] = next
		if state == nil || state.prompt < 0 {
			continue
		}
		rebuild := b.cacheRebuild(state, next, prices)
		if rebuild == nil {
			continue
		}
		event := &b.Events[byID[row.ID]]
		rebuild.price(event, b.Header.Tool)
		rebuild.PreviousEvent = state.row.ID
		rebuild.Sentence = rebuild.sentence()
		event.CacheRebuild = rebuild
		switch {
		case rebuild.Expected:
			summary.AfterCompaction.add(rebuild)
		case rebuild.Reason == "pause":
			summary.AfterPause.add(rebuild)
		default:
			summary.Other.add(rebuild)
		}
	}
	if responses < 2 {
		return
	}
	if cost := b.Header.Cost; cost != nil && cost.TraceCost != nil && cost.Total.Rat != nil && cost.Total.Sign() > 0 && summary.AfterPause.AvoidableCost != nil {
		share, _ := new(big.Rat).Quo(summary.AfterPause.AvoidableCost.Rat, cost.Total.Rat).Float64()
		share = float64(int64(share*10000+0.5)) / 10000
		summary.ShareOfEstimate = &share
	}
	b.Header.CacheRebuilds = &summary
}

// cacheRebuild applies the rule to one response against the agent's previous one.
func (b *traceBuilder) cacheRebuild(prev, cur *traceCacheAgent, prices tracePriceList) *TraceCacheRebuild {
	held := min(prev.prompt, cur.prompt)
	lost := held - cur.read
	full := cur.read*100 < held*traceRebuildFullPercent
	partial := !full && cur.read*100 < prev.read*traceRebuildPartialPercent
	if lost < traceRebuildFloor || !full && !partial {
		return nil
	}
	r := &TraceCacheRebuild{
		Partial: partial, PreviousPrompt: prev.prompt, PreviousRead: prev.read,
		Prompt: cur.prompt, Read: cur.read, Tokens: lost, fromModel: prev.model, toModel: cur.model,
	}
	id, _, _ := prices.model(cur.model) // An alias or dated snapshot resolves to the listed ID.
	r.provider = cacheLifetimes.provider(id)
	if p := r.provider; p != nil {
		switch {
		case p.ShortMS > 0 && prev.wrote && prev.writeShort == 0 && p.LongMS > 0:
			r.LifetimeMS, r.LifetimeBasis = traceNumber(p.LongMS), "recorded"
		case p.ShortMS > 0 && prev.wrote:
			r.LifetimeMS, r.LifetimeBasis = traceNumber(p.ShortMS), "recorded"
		case p.ShortMS > 0:
			r.LifetimeMS, r.LifetimeBasis = traceNumber(p.ShortMS), "provider_default"
		}
	}
	start := prev.row.requestStart
	if start == nil {
		start = prev.row.Timestamp
		if prev.row.responseStart != nil && prev.row.responseStart.Timestamp != nil {
			start = prev.row.responseStart.Timestamp
		}
	}
	r.PauseMS = traceElapsed(start, cur.row.requestStart)
	if r.PauseMS != nil {
		r.PauseStart, r.PauseEnd = start, cur.row.requestStart
	}
	switch {
	case prev.compacted || cur.prompt < prev.prompt:
		r.Reason, r.Expected = "compaction", true
	case prev.model != "" && cur.model != "" && prev.model != cur.model:
		r.Reason = "model_changed"
	case r.PauseMS == nil:
		r.Reason = "unknown"
	case r.LifetimeMS != nil && *r.PauseMS > *r.LifetimeMS,
		r.LifetimeMS == nil && r.provider != nil && r.provider.TypicalMinMS > 0 && *r.PauseMS >= r.provider.TypicalMinMS:
		r.Reason = "pause"
	default:
		r.Reason = "prefix_changed"
	}
	r.WaitedOn = TraceCacheWait{Kind: "not_recorded"}
	if r.Reason == "pause" || r.Reason == "prefix_changed" {
		r.WaitedOn = b.cacheWait(prev.row, cur.row, *start, *cur.row.requestStart, r)
	}
	return r
}

// cacheWait names the longest thing inside the pause: the previous response itself, a tool
// call it made (a command, a child agent or another tool), or a person typing the next prompt.
func (b *traceBuilder) cacheWait(prev, cur *traceEntry, from, to time.Time, r *TraceCacheRebuild) TraceCacheWait {
	best := TraceCacheWait{Kind: "not_recorded"}
	var longest time.Duration
	consider := func(kind, name, event string, start, end time.Time, shown *int64) {
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if d := end.Sub(start); d > longest {
			longest = d
			if shown == nil {
				shown = traceNumber(d.Milliseconds())
			}
			best = TraceCacheWait{Kind: kind, Name: name, DurationMS: shown, Event: event}
		}
	}
	prevEnd := from
	if prev.responseEnd != nil && prev.responseEnd.Timestamp != nil && prev.responseEnd.Timestamp.After(from) {
		prevEnd = *prev.responseEnd.Timestamp
	} else if prev.Timestamp != nil && prev.Timestamp.After(from) {
		prevEnd = *prev.Timestamp
	}
	consider("response", "", prev.ID, from, prevEnd, nil)
	lastResult := prevEnd
	for _, e := range b.entries {
		if e.Agent != cur.Agent || e.Timestamp == nil || e.Timestamp.Before(from) || e.Timestamp.After(to) {
			continue
		}
		if e.Kind == "input" && !e.Injected && e.Agent == "main" && e.Call == nil && e.Timestamp.After(prevEnd) {
			consider("person", "", e.ID, lastResult, *e.Timestamp, nil)
			continue
		}
		c := e.Call
		if c == nil || e.parent != nil || c.ResultAt == nil {
			continue
		}
		if c.ResultAt.After(lastResult) {
			lastResult = *c.ResultAt
		}
		kind, name := "tool", c.Name
		switch {
		case c.Name == "Task" || c.Name == "Agent":
			kind = "agent"
			name = traceAgentLabel(c.Input, c.Name)
		case c.Command != "":
			kind, name = "command", traceCommandName(c.Command)
		default:
			var longestChild *traceEntry
			for _, child := range e.children {
				if child.Call != nil && child.Call.Command != "" && (longestChild == nil || traceCount(child.Call.DurationMS) > traceCount(longestChild.Call.DurationMS)) {
					longestChild = child
				}
			}
			if longestChild != nil {
				kind, name = "command", traceCommandName(longestChild.Call.Command)
			}
		}
		consider(kind, name, e.ID, *e.Timestamp, *c.ResultAt, c.DurationMS)
	}
	return best
}

func traceAgentLabel(input, fallback string) string {
	var args struct {
		Description  string `json:"description"`
		SubagentType string `json:"subagent_type"`
	}
	if json.Unmarshal([]byte(input), &args) == nil {
		if args.Description != "" {
			return limitTraceRunes(traceFirstLine(args.Description), 60)
		}
		if args.SubagentType != "" {
			return args.SubagentType
		}
	}
	return fallback
}

func traceCommandName(command string) string {
	return limitTraceRunes(traceFirstLine(command), 60)
}

// price splits the lost tokens over what the response was charged for them. A 1-hour write
// sits before a 5-minute one in the prompt, and both before fresh input, so the lost prefix
// fills them in that order. Each part costs its effective rate minus the cache read rate.
func (r *TraceCacheRebuild) price(event *TraceEvent, tool string) {
	t := event.Usage
	if t == nil {
		t = event.Tokens
	}
	if event.Cost == nil {
		r.CostUnavailable = event.CostUnavailable
		if r.CostUnavailable == "" {
			r.CostUnavailable = "response not priced"
		}
	}
	tokens := map[string]int64{}
	rates := map[string]*traceAmount{}
	if event.Cost != nil {
		for _, line := range event.Cost.Lines {
			tokens[line.Part], rates[line.Part] = line.Tokens, line.PerMillion
		}
	} else if t != nil {
		comparable := t.comparable(tool)
		tokens["cache_write_1h"] = traceCount(t.CacheWriteLong)
		tokens["cache_write_5m"] = traceCount(t.CacheWrite) - traceCount(t.CacheWriteLong)
		tokens["input"] = traceCount(comparable.FreshInput)
	}
	left := r.Tokens
	r.priced = map[string]int64{}
	for _, part := range []string{"cache_write_1h", "cache_write_5m", "input"} {
		n := min(left, max(0, tokens[part]))
		if n > 0 {
			r.priced[part] = n
			left -= n
		}
	}
	r.Tokens -= left // Never count more than the response was charged for.
	writes := r.priced["cache_write_1h"] + r.priced["cache_write_5m"]
	switch {
	case writes > 0 && r.priced["input"] > 0:
		r.ChargedAs = "cache_write_and_input"
	case writes > 0:
		r.ChargedAs = "cache_write"
	default:
		r.ChargedAs = "input"
	}
	if event.Cost == nil {
		return
	}
	read := rates["cache_read"]
	if read == nil {
		r.CostUnavailable = "no cache read rate"
		return
	}
	total := new(big.Rat)
	for part, n := range r.priced {
		rate := rates[part]
		if rate == nil {
			r.CostUnavailable = "no rate for " + traceCostLineLabels[part]
			return
		}
		diff := new(big.Rat).Sub(rate.Rat, read.Rat)
		total.Add(total, diff.Mul(diff, big.NewRat(n, 1_000_000)))
	}
	r.AvoidableCost = &traceAmount{total}
}

// traceSpokenDuration says a length of time as "8 min 12 s".
func traceSpokenDuration(ms int64) string {
	seconds := (ms + 500) / 1000
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + " ms"
	}
	h, m, s := seconds/3600, seconds/60%60, seconds%60
	var parts []string
	if h > 0 {
		parts = append(parts, strconv.FormatInt(h, 10)+" h")
	}
	if m > 0 {
		parts = append(parts, strconv.FormatInt(m, 10)+" min")
	}
	if s > 0 && h == 0 {
		parts = append(parts, strconv.FormatInt(s, 10)+" s")
	}
	return strings.Join(parts, " ")
}

func traceThousands(n int64) string {
	text := strconv.FormatInt(n, 10)
	for i := len(text) - 3; i > 0 && text[i-1] != '-'; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

func (w TraceCacheWait) words() string {
	took := ""
	if w.DurationMS != nil {
		took = ", " + traceSpokenDuration(*w.DurationMS)
	}
	switch w.Kind {
	case "command":
		return "a command (" + w.Name + took + ")"
	case "agent":
		return "a child agent (" + w.Name + took + ")"
	case "tool":
		return "a tool call (" + w.Name + took + ")"
	case "person":
		return "a person: the next thing was a typed prompt"
	case "response":
		return "the previous response itself, which ran " + strings.TrimPrefix(took, ", ")
	}
	return "something the file does not record"
}

// Label names a rebuild in a few words for marks and filters.
func (r *TraceCacheRebuild) Label() string {
	label := "Cache rebuilt"
	if r.Partial {
		label = "Cache partly rebuilt"
	}
	switch r.Reason {
	case "pause":
		if r.PauseMS != nil {
			return label + " after " + traceSpokenDuration(*r.PauseMS)
		}
	case "compaction":
		return label + " after compaction"
	case "model_changed":
		return label + ", model changed"
	case "prefix_changed":
		return label + " with no pause"
	}
	return label
}

func (r *TraceCacheRebuild) sentence() string {
	var s string
	what := "Cache rebuilt"
	if r.Partial {
		what = "Cache partly rebuilt"
	}
	life := ""
	if r.LifetimeMS != nil {
		life = traceSpokenDuration(*r.LifetimeMS)
	}
	switch r.Reason {
	case "pause":
		s = what + " after " + traceSpokenDuration(*r.PauseMS)
		if life != "" {
			s += ", longer than its " + life + " lifetime,"
		}
		s += " waiting on " + r.WaitedOn.words() + "."
		if life == "" {
			s += " This model's cache has no fixed lifetime."
		}
	case "compaction":
		s = what + " after the context was compacted or shrank, which is expected."
	case "model_changed":
		s = what + " because the model changed from " + r.fromModel + " to " + r.toModel + ", and each model keeps its own cache."
	case "prefix_changed":
		s = what + " with no pause: " + traceSpokenDuration(*r.PauseMS) + " since the last request"
		if life != "" {
			s += ", within the " + life + " lifetime"
		}
		s += ". The start of the prompt changed and the file does not say why."
	default:
		s = what + ". The file does not record when the request began."
	}
	price := map[string]string{"cache_write": "the write price", "input": "the full input price", "cache_write_and_input": "the write and input prices"}[r.ChargedAs]
	s += fmt.Sprintf(" %s %s sent again at %s", traceThousands(r.Tokens), map[bool]string{true: "token was", false: "tokens were"}[r.Tokens == 1], price)
	if r.AvoidableCost != nil {
		value, _ := r.AvoidableCost.Float64()
		s += ": " + traceAboutDollars(value) + " more than a cache read."
	} else {
		s += ". No estimate: " + r.CostUnavailable + "."
	}
	return s
}

// headline is the header line of the terminal output, or "" when nothing was rebuilt.
func (s *TraceCacheRebuilds) headline() string {
	if s == nil {
		return ""
	}
	if s.AfterPause.Count+s.Other.Count+s.AfterCompaction.Count == 0 {
		return "Cache rebuilds · none found"
	}
	money := func(t TraceCacheRebuildTotal) string {
		if t.AvoidableCost == nil {
			return ""
		}
		value, _ := t.AvoidableCost.Float64()
		return ", " + traceAboutDollars(value) + " more than cache reads"
	}
	line := fmt.Sprintf("Cache rebuilds · %d after %s%s", s.AfterPause.Count, traceNoun(s.AfterPause.Count, "pause"), money(s.AfterPause))
	if s.ShareOfEstimate != nil {
		line += fmt.Sprintf(" (%s of the estimate)", tracePercent(*s.ShareOfEstimate))
	}
	if n := s.Other.Count; n > 0 {
		line += fmt.Sprintf(" · %d with no pause or a model change%s", n, money(s.Other))
	}
	if n := s.AfterCompaction.Count; n > 0 {
		line += fmt.Sprintf(" · %d after compaction, expected", n)
	}
	return line + " · estimate at list prices"
}

func tracePercent(share float64) string {
	percent := share * 100
	if percent > 0 && percent < 1 {
		return "under 1%"
	}
	return strconv.FormatFloat(percent, 'f', 0, 64) + "%"
}
