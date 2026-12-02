package engine

import (
	"sort"
	"time"
)

type TraceWallTime struct {
	ModelMS    *int64 `json:"model_ms"`
	CommandsMS *int64 `json:"commands_ms"`
	OtherMS    *int64 `json:"other_ms"`
	ToolMS     *int64 `json:"tool_ms"`
}

type traceInterval struct{ start, end time.Time }

func traceUnion(intervals []traceInterval) []traceInterval {
	sort.Slice(intervals, func(i, j int) bool { return intervals[i].start.Before(intervals[j].start) })
	union := intervals[:0]
	for _, span := range intervals {
		if len(union) > 0 && !span.start.After(union[len(union)-1].end) {
			last := &union[len(union)-1]
			if span.end.After(last.end) {
				last.end = span.end
			}
		} else {
			union = append(union, span)
		}
	}
	return union
}

func traceIntervalLength(spans []traceInterval) int64 {
	var duration time.Duration
	for _, span := range spans {
		duration += span.end.Sub(span.start)
	}
	return duration.Milliseconds()
}

func (b *traceBuilder) measureTraceTime() {
	type checkpoint struct {
		agent string
		order int
		time  time.Time
	}
	var checkpoints []checkpoint
	var model, commands, tools []traceInterval
	interval := func(to *[]traceInterval, start, end time.Time) {
		if start.Before(b.start) {
			start = b.start
		}
		if end.After(b.end) {
			end = b.end
		}
		if end.After(start) {
			*to = append(*to, traceInterval{start, end})
		}
	}
	addCheckpoint := func(e *traceEntry, order int, at *time.Time) {
		if at != nil {
			checkpoints = append(checkpoints, checkpoint{e.Agent, order, *at})
		}
	}
	for _, e := range b.entries {
		if e.response == e {
			b.Header.Responses++
		}
		if e.Kind == "input" || e.Kind == "session_start" || e.Setup || e.Kind == "tool_result" {
			addCheckpoint(e, e.order, e.Timestamp)
		}
		c := e.Call
		if c == nil {
			if e.response == e || e.Kind == "output" || e.Kind == "thinking" {
				addCheckpoint(e, e.order, e.Timestamp)
			}
			continue
		}
		if e.parent == nil && e.RecordType != "event_msg.item_completed" {
			addCheckpoint(e, max(e.order, e.resultOrder), c.ResultAt)
			if c.DurationMS != nil && e.Timestamp != nil && c.ResultAt != nil {
				interval(&tools, *e.Timestamp, *c.ResultAt)
			}
		}
		if c.Command != "" && e.Timestamp != nil {
			end := c.EndedAt
			if end == nil {
				end = c.ResultAt
			}
			if end != nil && c.DurationMS != nil {
				interval(&commands, *e.Timestamp, *end)
			}
		}
	}
	if b.start.IsZero() {
		return
	}
	sort.SliceStable(checkpoints, func(i, j int) bool { return checkpoints[i].order < checkpoints[j].order })
	before := map[string]time.Time{}
	i := 0
	for _, e := range traceSortedEntries(b.entries) {
		if e.response == nil || e.response.responseStart != e {
			continue
		}
		first := e.Timestamp
		last := e.response.responseEnd.Timestamp
		for i < len(checkpoints) && checkpoints[i].order < e.order {
			c := checkpoints[i]
			if c.time.After(before[c.agent]) {
				before[c.agent] = c.time
			}
			i++
		}
		ready := before[e.Agent]
		if ready.IsZero() || first == nil || first.Before(ready) {
			continue
		}
		if last == nil || last.Before(*first) {
			last = first
		}
		e.response.WaitMS = traceElapsed(&ready, last)
		start := ready
		e.response.requestStart = &start
		interval(&model, ready, *last)
	}
	modelMS := traceIntervalLength(traceUnion(model))
	busy := traceIntervalLength(traceUnion(append(model, commands...)))
	b.Header.Time = TraceWallTime{
		ModelMS: traceNumber(modelMS), CommandsMS: traceNumber(busy - modelMS),
		OtherMS: traceNumber(b.end.Sub(b.start).Milliseconds() - busy),
		ToolMS:  traceNumber(traceIntervalLength(traceUnion(tools))),
	}
}
