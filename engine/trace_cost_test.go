package engine

import (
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
	if h.Responses != 0 || h.Unpriced["no price for codex-example"] == 0 || trace.Header.Tokens.Input == nil {
		t.Fatalf("unknown model lost its message or tokens: %+v", h)
	}
	for _, e := range trace.Events {
		if e.Cost != nil {
			t.Fatalf("unexpected cost on %s", e.ID)
		}
	}
}
