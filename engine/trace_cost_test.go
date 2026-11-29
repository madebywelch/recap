package engine

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestTraceResponseCost(t *testing.T) {
	for _, tt := range []struct {
		file, model string
		want        []string
	}{
		// 64 fresh at $4/M, 640 short writes at $5/M, 200 long writes
		// at $8/M and 125 output (including 24 reasoning) at $20/M.
		{"claude", "claude-sonnet-example", []string{"0.000256", "0", "0.0048", "0.0025", "0.007556"}},
		// 280 input includes 128 cache hits, and 42 output includes 21
		// reasoning. Prices are $2, $0.50 and $10 per million respectively.
		{"codex", "codex-example", []string{"0.000304", "0.000064", "0", "0.00042", "0.000788"}},
	} {
		t.Run(tt.file, func(t *testing.T) {
			f, err := os.Open("../testdata/trace-" + tt.file + ".jsonl")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			trace, err := ParseTraceWithPrices(f, false, "../testdata/trace-test-prices.json")
			if err != nil {
				t.Fatal(err)
			}
			var summed TraceCost
			var priced int
			found := false
			for _, e := range trace.Events {
				if e.Cost == nil {
					continue
				}
				priced++
				summed.add(*e.Cost)
				c := *e.Cost
				var parts traceAmount
				for _, part := range []traceAmount{c.Input, c.CacheRead, c.CacheWrite, c.Output} {
					parts.add(part)
				}
				if parts.decimal() != c.Total.decimal() {
					t.Fatalf("event %s total %s differs from sum %s", e.ID, c.Total.decimal(), parts.decimal())
				}
				got := []string{c.Input.decimal(), c.CacheRead.decimal(), c.CacheWrite.decimal(), c.Output.decimal(), c.Total.decimal()}
				found = found || slices.Equal(got, tt.want)
			}
			h := trace.Header.Cost
			if !found || priced != h.Responses || summed.Total.decimal() != h.Total.decimal() || h.ByModel[tt.model].Total.decimal() != h.Total.decimal() {
				t.Fatalf("wanted response %v and matching totals, got %+v", tt.want, h)
			}
		})
	}
}

func TestTraceCostModifiers(t *testing.T) {
	const session = `{"type":"session_meta","payload":{"model":"codex-example"}}
{"type":"turn_context","payload":{"model":"codex-example","service_tier":"priority"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Answer"}]}}
{"type":"token_usage_record","payload":{"usage":{"input_tokens":110000,"output_tokens":10000,"reasoning_output_tokens":5000,"input_tokens_details":{"cached_tokens":60000,"cache_write_tokens":30000,"cache_write_tokens_details":{"ttl_30m_tokens":20000,"ttl_12h_tokens":10000}}}}}
`
	trace, err := ParseTraceWithPrices(strings.NewReader(session), false, "../testdata/trace-test-prices.json")
	if err != nil {
		t.Fatal(err)
	}
	// Double the input-side rates, multiply output by 1.5, and double all
	// parts for Fast. Fresh $0.16 + read $0.12 + write $0.48 + output $0.30.
	if got := trace.Header.Cost.Total.decimal(); got != "1.06" {
		t.Fatalf("total = %s, want 1.06", got)
	}
	// The response says which rates applied, and its lines carry the changed rates.
	for _, e := range trace.Events {
		if e.Cost == nil {
			continue
		}
		if want := []string{"Fast tier: 200% of standard rates; Long-context rates: input 200%, output 150%"}; !slices.Equal(e.Cost.RateNotes, want) {
			t.Fatalf("rate notes %q", e.Cost.RateNotes)
		}
		if line := e.Cost.Lines[len(e.Cost.Lines)-1]; line.Part != "output" || line.PerMillion.decimal() != "30" {
			t.Fatalf("output line %+v", line)
		}
		return
	}
	t.Fatal("no priced response")
}

func TestTraceUnknownCost(t *testing.T) {
	f, err := os.Open("../testdata/trace-codex.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	trace, err := ParseTrace(f, false)
	if err != nil {
		t.Fatal(err)
	}
	h := trace.Header.Cost
	if h.Responses != 0 || h.TraceCost != nil || h.Unpriced["no price for codex-example"] == 0 || trace.Header.Tokens.Input == nil {
		t.Fatalf("unknown model lost its message or tokens: %+v", h)
	}
	for _, e := range trace.Events {
		if e.Cost != nil {
			t.Fatalf("unexpected cost on %s", e.ID)
		}
	}
}

func TestTraceCarriedCost(t *testing.T) {
	for _, cutoff := range []string{"compaction", "shrink"} {
		t.Run(cutoff, func(t *testing.T) {
			var session strings.Builder
			response := func(id, input int, blocks string) {
				fmt.Fprintf(&session, `{"type":"assistant","message":{"id":"r%d","model":"claude-sonnet-example","content":%s,"usage":{"input_tokens":%d,"output_tokens":10}}}`+"\n",
					id, blocks, input)
			}
			const reply = `[{"type":"text","text":"OK"}]`
			session.WriteString(`{"type":"user","message":{"role":"user","content":"First prompt"}}` + "\n")
			response(1, 100, `[{"type":"tool_use","id":"read-1","name":"Read","input":{"file_path":"big.txt"}}]`)
			fmt.Fprintf(&session, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"read-1","content":"%s"}]}}`+"\n", strings.Repeat("x", 900))
			fmt.Fprintf(&session, `{"type":"user","message":{"content":"%s"}}`+"\n", strings.Repeat("x", 100))
			for i := 0; i < 5; i++ {
				response(i+2, 1110+10*i, reply)
			}
			next := 50
			if cutoff == "compaction" {
				session.WriteString(`{"type":"system","subtype":"compact_boundary"}` + "\n")
				next = 2000 // A boundary ends the carry even if the next input is bigger.
			}
			response(7, next, reply)
			response(8, next+10, reply)
			trace, err := ParseTraceWithPrices(strings.NewReader(session.String()), false, "../testdata/trace-test-prices.json")
			if err != nil {
				t.Fatal(err)
			}
			var tool, user *TraceCarriedCost
			for _, e := range trace.Events {
				if e.Call != nil && e.Call.Name == "Read" {
					tool = e.CarriedCost
				}
				if e.Kind == "input" && len(e.Text) == 100 {
					user = e.CarriedCost
				}
			}
			if tool == nil || user == nil {
				t.Fatalf("missing attribution: tool %v, user %v", tool, user)
			}
			// Growth is 1110 - 100 - 10. The tool result gets 90% and
			// is carried for five inputs at $4/M, for $0.018.
			if tool.Tokens != 900 || tool.Reads != 5 || tool.Priced != 5 ||
				tool.Estimate == nil || math.Abs(*tool.Estimate-0.018) > 1e-12 || tool.Kind != "tool_result" {
				t.Fatalf("Read result attribution: %+v", tool)
			}
			if user.Tokens != 100 || user.Reads != 5 || user.Kind != "input" {
				t.Fatalf("prompt attribution: %+v", user)
			}
		})
	}
}

func TestTraceDollars(t *testing.T) {
	for value, want := range map[string]string{
		"0": "$0.00", "0.00004": "under $0.0001", "0.0001": "$0.0001", "0.000057": "under $0.0001",
		"0.00057": "$0.00057", "0.0002": "$0.0002", "0.012": "$0.012", "0.0995": "$0.10",
		"0.44": "$0.44", "0.4": "$0.40", "3.01853775": "$3.02", "12": "$12.00",
	} {
		var a traceAmount
		if err := a.UnmarshalJSON([]byte(value)); err != nil {
			t.Fatal(err)
		}
		if got := a.dollars(); got != want {
			t.Errorf("%s shows %q, want %q", value, got, want)
		}
	}
	if got := traceAboutDollars(0.00002); got != "under $0.0001" {
		t.Errorf("dust estimate %q", got)
	}
	if got := traceAboutDollars(0.0123); got != "about $0.012" {
		t.Errorf("estimate %q", got)
	}
}

func TestTraceCostLines(t *testing.T) {
	f, err := os.Open("../testdata/trace-claude.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	trace, err := ParseTraceWithPrices(f, false, "../testdata/trace-test-prices.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range trace.Events {
		if e.Cost == nil || len(e.Cost.Lines) != 5 {
			continue
		}
		// 640 five-minute writes at $5/M and 200 one-hour writes at $8/M, each on its own line.
		var got []string
		var sum traceAmount
		for _, line := range e.Cost.Lines {
			got = append(got, fmt.Sprintf("%s %d %s %s", line.Part, line.Tokens, line.PerMillion.decimal(), line.Amount.decimal()))
			sum.add(line.Amount)
		}
		want := []string{"input 64 4 0.000256", "cache_read 0 1 0", "cache_write_5m 640 5 0.0032", "cache_write_1h 200 8 0.0016", "output 125 20 0.0025"}
		if !slices.Equal(got, want) || sum.decimal() != e.Cost.Total.decimal() {
			t.Fatalf("lines %v, want %v", got, want)
		}
		if !strings.Contains(e.Cost.details(), "Cache write 1h     200   $8.00   $0.0016") {
			t.Fatalf("terminal table:\n%s", e.Cost.details())
		}
		return
	}
	t.Fatal("no response with split cache writes")
}
