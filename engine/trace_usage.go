package engine

import (
	"fmt"
	"strconv"
	"strings"
)

func traceResponseRank(kind string) int {
	switch kind {
	case "output":
		return 3
	case "tool":
		return 2
	case "thinking":
		return 1
	}
	return 0
}

func tracePreferredResponse(current, next *traceEntry) *traceEntry {
	if current == nil || traceResponseRank(next.Kind) > traceResponseRank(current.Kind) {
		return next
	}
	return current
}

// Claude can save multiple blocks for one message. Codex saves response items
// followed by a usage record, with legacy cumulative snapshots sometimes
// echoing it after the tool result.
func (b *traceBuilder) attachUsage() {
	groups := map[string][]*traceEntry{}
	for _, e := range b.entries {
		if e.responseKey != "" && traceResponseRank(e.Kind) != 0 {
			groups[e.responseKey] = append(groups[e.responseKey], e)
		}
		if e.responseID != "" && traceResponseRank(e.Kind) != 0 {
			key := e.Agent + "\x00response:" + e.responseID
			groups[key] = append(groups[key], e)
		}
	}
	link := func(parts []*traceEntry, usage *traceEntry) {
		var response *traceEntry
		for _, part := range parts {
			if part.response == nil {
				response = tracePreferredResponse(response, part)
			}
		}
		if response == nil {
			if usage != nil {
				usage.response, usage.responseStart, usage.responseEnd = usage, usage, usage
			}
			return
		}
		response.responseStart, response.responseEnd = parts[0], parts[len(parts)-1]
		for _, part := range parts {
			if part.response == nil {
				part.response = response
			}
		}
		if usage == nil {
			return
		}
		response.Usage = usage.Tokens
		if usage.ModelContextWindow != nil {
			response.ModelContextWindow = usage.ModelContextWindow
		}
		usage.response, usage.responseStart = response, parts[0]
		if b.Header.Tool == "claude" && response.anchor.After(usage.anchor) {
			// Put standalone usage at the response and retain its source time.
			usage.ReportedAt, usage.Timestamp = usage.Timestamp, response.Timestamp
			usage.anchor = response.anchor
		}
		if b.Header.Tool != "codex" || usage.Tokens.Reasoning == nil {
			return
		}
		var reasoning *traceEntry
		for _, part := range parts {
			if part.Kind == "thinking" {
				if reasoning != nil {
					return // A response total cannot be divided between blocks.
				}
				reasoning = part
			}
		}
		if reasoning != nil && reasoning.Tokens == nil {
			reasoning.Tokens = &TraceTokens{Reasoning: usage.Tokens.Reasoning}
		}
	}
	pending := map[string][]*traceEntry{}
	for _, e := range traceSortedEntries(b.entries) {
		if e.Kind == "usage" {
			parts := groups[e.responseKey]
			if b.Header.Tool == "codex" {
				parts = groups[e.Agent+"\x00response:"+e.responseID]
				if len(parts) == 0 {
					parts = pending[e.Agent]
				}
				delete(pending, e.Agent)
			}
			link(parts, e)
			continue
		}
		if b.Header.Tool != "codex" {
			continue
		}
		switch {
		case e.Kind == "turn_start" || e.Kind == "turn_end" || e.Kind == "input":
			link(pending[e.Agent], nil)
			delete(pending, e.Agent)
		case strings.HasPrefix(e.RecordType, "response_item.") && traceResponseRank(e.Kind) > 0:
			parts := pending[e.Agent]
			if len(parts) != 0 && parts[len(parts)-1].resultOrder > 0 && parts[len(parts)-1].resultOrder < e.order {
				link(parts, nil)
				parts = nil
			}
			pending[e.Agent] = append(parts, e)
		}
	}
	for _, parts := range pending {
		link(parts, nil)
	}
	for _, parts := range groups {
		link(parts, nil)
	}
	prompts := map[string]*traceEntry{}
	for _, e := range traceSortedEntries(b.entries) {
		if e.Kind == "input" && !e.Injected {
			prompts[e.Agent] = e
		}
		if e.response == e {
			if prompt := prompts[e.Agent]; prompt != nil {
				prompt.response = e
				delete(prompts, e.Agent)
			}
		}
	}
	for _, e := range b.entries {
		if e.parent != nil {
			e.response = e.parent.response
		} else if e.Call != nil && e.response == nil {
			e.response, e.responseStart, e.responseEnd = e, e, e
		}
	}
}

func (t TraceTokens) comparable(tool string) TraceTokens {
	t.CachedInput = t.Cached
	total := t.Input
	if total != nil {
		n := *total
		if tool == "codex" || tool == "gemini" {
			n -= traceCount(t.Cached)
		}
		if tool == "codex" {
			n -= traceCount(t.CacheWrite)
		}
		t.FreshInput = traceNumber(max(0, n))
	}
	return t
}

func (t TraceTokens) contextSize(tool string) *int64 {
	if t.Input == nil {
		return nil
	}
	n := *t.Input
	if tool != "codex" && tool != "gemini" && t.Cached != nil {
		n += *t.Cached
	}
	if tool != "codex" && t.CacheWrite != nil {
		n += *t.CacheWrite
	}
	return &n
}

func traceCompactTokens(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1000), ".0") + "k"
}

func traceUsageLine(t TraceTokens, tool string) string {
	var parts []string
	if n := t.contextSize(tool); n != nil {
		read := "Read " + traceCompactTokens(*n) + " tokens"
		if t.Cached != nil && *t.Cached > 0 {
			read += " (" + traceCompactTokens(*t.Cached) + " from cache)"
		}
		parts = append(parts, read)
	}
	if t.Output != nil {
		verb := "wrote "
		if len(parts) == 0 {
			verb = "Wrote "
		}
		parts = append(parts, verb+traceCompactTokens(*t.Output))
	}
	return strings.Join(parts, ", ")
}

func traceUsageDetails(t TraceTokens, tool string) string {
	input := "input tokens read without a cache hit or cache write"
	if tool == "codex" || tool == "gemini" {
		input = "input tokens, including tokens read from cache"
	}
	var lines []string
	for _, item := range []struct {
		label string
		n     *int64
	}{
		{input, t.Input}, {"output tokens generated", t.Output}, {"tokens read from cache", t.Cached},
		{"input tokens saved to cache", t.CacheWrite}, {"reasoning tokens reported", t.Reasoning},
		{"tool-use prompt tokens reported", t.Tool}, {"total tokens reported by the source", t.Total},
	} {
		if item.n != nil {
			lines = append(lines, fmt.Sprintf("%d %s", *item.n, item.label))
		}
	}
	return strings.Join(lines, "\n")
}
