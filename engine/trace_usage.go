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
	claude := map[string][]*traceEntry{}
	codex := map[string][]*traceEntry{}
	byResponseID := map[string][]*traceEntry{}
	for _, e := range b.entries {
		if traceResponseRank(e.Kind) == 0 {
			continue
		}
		if e.responseKey != "" {
			claude[e.responseKey] = append(claude[e.responseKey], e)
		}
		if e.responseID != "" {
			id := e.Agent + "\x00" + e.responseID
			byResponseID[id] = append(byResponseID[id], e)
		}
	}
	for _, e := range b.entries {
		if e.Kind == "usage" {
			parts := claude[e.responseKey]
			if b.Header.Tool == "codex" {
				parts = byResponseID[e.Agent+"\x00"+e.responseID]
				if len(parts) == 0 {
					parts = codex[e.Agent]
				}
				delete(codex, e.Agent)
			}
			var response *traceEntry
			for _, part := range parts {
				response = tracePreferredResponse(response, part)
			}
			if response != nil && response.Usage == nil {
				response.Usage = e.Tokens
				response.ModelContextWindow = e.ModelContextWindow
				e.response, e.responseStart = response, parts[0]
				for _, part := range parts {
					if part != response && part.Call != nil {
						part.response = response
					}
				}
			}
			continue
		}
		if b.Header.Tool != "codex" {
			continue
		}
		switch {
		case e.Kind == "turn_start" || e.Kind == "turn_end" || (e.Kind == "input" && !e.Injected):
			delete(codex, e.Agent)
		case strings.HasPrefix(e.RecordType, "response_item.") && traceResponseRank(e.Kind) > 0:
			codex[e.Agent] = append(codex[e.Agent], e)
		}
	}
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
