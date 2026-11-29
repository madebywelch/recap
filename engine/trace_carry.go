package engine

import (
	"math"
	"sort"
)

type TraceCarriedCost struct {
	Kind     string   `json:"kind"`
	Tokens   int64    `json:"tokens_added"`
	Reads    int      `json:"responses_read"`
	Priced   int      `json:"priced_reads"`
	Estimate *float64 `json:"estimated_cost,omitempty"`
}

type traceCarryObservation struct {
	entry *traceEntry
	order int
	bytes int
	kind  string
}

type traceCarryAddition struct {
	event   *TraceEvent
	kind    string
	tokens  int64
	reads   int
	priced  int
	rateSum float64
}

type traceCarryContext struct {
	previous  *TraceTokens
	pending   []traceCarryObservation
	additions []traceCarryAddition
	reads     int
	priced    int
	rateSum   float64
}

func (c *traceCarryContext) finish() {
	for _, a := range c.additions {
		carry := &TraceCarriedCost{
			Kind: a.kind, Tokens: a.tokens, Reads: c.reads - a.reads, Priced: c.priced - a.priced,
		}
		if carry.Priced > 0 {
			value := float64(a.tokens) * (c.rateSum - a.rateSum)
			carry.Estimate = &value
		}
		a.event.CarriedCost = carry
	}
	*c = traceCarryContext{}
}

func (b *traceBuilder) attributeCarry(byID map[string]int) {
	observations := make([]traceCarryObservation, 0, len(b.entries))
	for _, e := range b.entries {
		o := traceCarryObservation{entry: e, order: e.order, kind: e.Kind}
		switch e.Kind {
		case "usage":
			if e.responseStart != nil {
				o.order = e.responseStart.order
			}
		case "compaction":
		case "input", "context":
			o.bytes = len(e.Text)
		case "tool_result":
			o.bytes = e.resultBytes
		case "tool":
			// Runtime items describe individual commands inside a Codex tool.
			// Its response_item output is the result delivered to the model.
			if e.RecordType == "event_msg.item_completed" || e.resultOrder == 0 {
				continue
			}
			o.order, o.bytes, o.kind = e.resultOrder, e.resultBytes, "tool_result"
		default:
			continue
		}
		observations = append(observations, o)
	}
	// File order puts paired results at delivery and late usage snapshots at
	// their response. Exported event times can instead mark a tool's start.
	sort.SliceStable(observations, func(i, j int) bool {
		a, c := observations[i], observations[j]
		if a.order != c.order {
			return a.order < c.order
		}
		// Gemini can save the result in the response that requested the tool.
		return b.Header.Tool == "gemini" && a.kind != "tool_result" && c.kind == "tool_result"
	})
	contexts := make(map[string]*traceCarryContext)
	for _, o := range observations {
		e := o.entry
		c := contexts[e.Agent]
		if c == nil {
			c = &traceCarryContext{}
			contexts[e.Agent] = c
		}
		switch o.kind {
		case "compaction":
			c.finish()
		case "usage":
			size := e.Tokens.contextSize(b.Header.Tool)
			if size == nil {
				c.finish()
				continue
			}
			if c.previous != nil {
				previousSize := *c.previous.contextSize(b.Header.Tool)
				if *size < previousSize {
					c.finish()
				} else if c.previous.Output != nil {
					c.addGrowth(*size-previousSize-*c.previous.Output, b.Events, byID)
				}
			}
			c.pending = c.pending[:0]
			c.previous = e.Tokens
			id := e.ID
			if e.response != nil {
				id = e.response.ID
			}
			c.recordRead(*size, b.Events[byID[id]].Cost)
		default:
			if o.bytes > 0 {
				c.pending = append(c.pending, o)
			}
		}
	}
	for _, c := range contexts {
		c.finish()
	}
}

func (c *traceCarryContext) addGrowth(growth int64, events []TraceEvent, byID map[string]int) {
	if growth <= 0 || len(c.pending) == 0 {
		return
	}
	bytes := 0
	for _, o := range c.pending {
		bytes += o.bytes
	}
	cumulativeBytes, assigned := 0, int64(0)
	for _, o := range c.pending {
		cumulativeBytes += o.bytes
		target := int64(math.Round(float64(growth) * (float64(cumulativeBytes) / float64(bytes))))
		tokens := target - assigned
		assigned = target
		if tokens > 0 {
			c.additions = append(c.additions, traceCarryAddition{
				event: &events[byID[o.entry.ID]], kind: o.kind, tokens: tokens,
				reads: c.reads, priced: c.priced, rateSum: c.rateSum,
			})
		}
	}
}

func (c *traceCarryContext) recordRead(size int64, cost *TraceCost) {
	c.reads++
	if cost == nil || size <= 0 {
		return
	}
	input := cost.Input
	input.add(cost.CacheRead)
	input.add(cost.CacheWrite)
	if input.Rat != nil {
		rate, _ := input.Float64()
		c.rateSum += rate / float64(size)
	}
	c.priced++
}
