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

func TestTraceDatedGeminiRates(t *testing.T) {
	const beforeDecember = "2026-12-01T05:00:00Z"
	const fromDecember = "2026-12-01T08:00:00Z"
	const beforeJanuary = "2027-01-01T07:59:59Z"
	const fromJanuary = "2027-01-01T08:00:00Z"
	const throughNovember = "Rates through 2026-11-30"
	const sinceDecember = "Rates from 2026-12-01"
	const throughDecember = "Rates through 2026-12-31"
	const sinceJanuary = "Rates from 2027-01-01"

	type response struct{ timestamp, total, note string }
	for _, tt := range []struct {
		model     string
		input     int
		responses []response
	}{
		{"gemini-4-carbon", 120000, []response{
			{beforeDecember, "0.302", throughNovember},
			{fromDecember, "0.604", sinceDecember},
			{"", "0.302", throughNovember},
		}},
		{"gemini-4-argon", 120000, []response{
			{beforeDecember, "0.302", throughNovember},
			{fromDecember, "0.604", sinceDecember},
		}},
		{"gemini-3.8-flash", 120000, []response{
			{beforeJanuary, "0.114", throughDecember},
			{fromJanuary, "0.228", sinceJanuary},
		}},
		{"gemini-3.6-flash", 120000, []response{
			{beforeJanuary, "0.114", throughDecember},
			{fromJanuary, "0.228", sinceJanuary},
		}},
		{"gemini-2.5-pro", 220000, []response{
			{beforeDecember, "0.655", throughNovember + "; Long-context rates: input 200%, output 150%"},
			{fromDecember, "0.189", sinceDecember},
			{fromJanuary, "0.378", sinceJanuary},
		}},
		{"gemini-2.5-flash", 120000, []response{
			{beforeDecember, "0.0556", ""},
			{fromDecember, "0.0556", ""},
		}},
	} {
		t.Run(tt.model, func(t *testing.T) {
			var session strings.Builder
			session.WriteString(`{"sessionId":"dated-rates","projectHash":"example","startTime":"2026-11-30T22:00:00Z","kind":"main"}` + "\n")
			want := make(map[string]response)
			for i, r := range tt.responses {
				reply := fmt.Sprintf("Response %d", i+1)
				want[reply] = r
				fmt.Fprintf(&session, `{"id":"r%d","timestamp":%q,"type":"gemini","content":%q,"tokens":{"input":%d,"cached":20000,"output":8000,"thoughts":2000},"model":%q}`+"\n",
					i+1, r.timestamp, reply, tt.input, tt.model)
			}
			trace, err := ParseTrace(strings.NewReader(session.String()), false)
			if err != nil {
				t.Fatal(err)
			}
			var sum traceAmount
			for _, event := range trace.Events {
				if event.Cost == nil {
					continue
				}
				r, ok := want[event.Text]
				var notes []string
				if r.note != "" {
					notes = []string{r.note}
				}
				if !ok || event.Cost.Total.decimal() != r.total || !slices.Equal(event.Cost.RateNotes, notes) {
					t.Fatalf("%s: total %s and notes %q, want %s and %q", event.Text, event.Cost.Total.decimal(), event.Cost.RateNotes, r.total, r.note)
				}
				if r.timestamp == "" && event.Timestamp != nil {
					t.Fatal("fallback response has a timestamp")
				}
				delete(want, event.Text)
				sum.add(event.Cost.Total)
			}
			h := trace.Header.Cost
			if len(want) != 0 || h == nil || h.TraceCost == nil || h.Responses != len(tt.responses) || h.PriceListDate != "2026-11-29" || sum.Cmp(h.Total.Rat) != 0 {
				t.Fatalf("missing responses %v or wrong header cost %+v", want, h)
			}
		})
	}
}

func TestTraceDatedRateNotes(t *testing.T) {
	list, err := decodeTracePrices([]byte(`{
		"date":"2026-11-29","sources":["example"],"models":{
			"example":{"input":1,"cache_read":0.1,"output":5,"from":[
				{"date":"2026-12-01","input":1.00},{"date":"2027-01-01","output":10}
			]},
			"repeat":{"input":1,"cache_read":0.1,"output":5,"from":[
				{"date":"2026-12-01","output":10},{"date":"2027-01-01","output":10.0}
			]},
			"long":{"input":1,"cache_read":0.1,"output":5,
				"long_context":{"above":200000,"input_percent":200,"output_percent":150},
				"from":[{"date":"2026-12-01","clear_long_context":true}]},
			"flat":{"input":1,"cache_read":0.1,"output":5,
				"long_context":{"above":200000,"input_percent":100,"output_percent":100},
				"from":[{"date":"2026-12-01","clear_long_context":true}]}
		}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ model, date, note string }{
		{"example", "2026-11-30", "Rates through 2026-12-31"},
		{"example", "2026-12-01", "Rates through 2026-12-31"},
		{"example", "2027-01-01", "Rates from 2027-01-01"},
		{"repeat", "2026-11-30", "Rates through 2026-11-30"},
		{"repeat", "2026-12-01", "Rates from 2026-12-01"},
		{"repeat", "2027-01-01", "Rates from 2026-12-01"},
		{"long", "2026-11-30", "Rates through 2026-11-30"},
		{"long", "2026-12-01", "Rates from 2026-12-01"},
		{"flat", "2026-11-30", ""},
		{"flat", "2026-12-01", ""},
	} {
		if _, note := list.Models[tt.model].ratesAt(tt.date); note != tt.note {
			t.Errorf("%s on %s: note %q, want %q", tt.model, tt.date, note, tt.note)
		}
	}
}

func TestTraceDatedRatesWithModifiers(t *testing.T) {
	list, err := decodeTracePrices([]byte(`{
		"date":"2026-12-02","sources":["example"],"models":{"example":{
			"input":1,"cache_read":0.1,"cache_write":1.25,"output":5,
			"long_context":{"above":200000,"input_percent":200,"output_percent":150},
			"tiers":{"batch":50},"regional_percent":110,
			"from":[{"date":"2026-12-01","input":2,"cache_write_long":4},{"date":"2026-12-02","output":10}]
		}}}`))
	if err != nil {
		t.Fatal(err)
	}
	tokens := TraceTokens{Input: traceNumber(300000), Cached: traceNumber(100000), CacheWrite: traceNumber(50000),
		CacheWriteLong: traceNumber(20000), Output: traceNumber(10000)}
	cost, unavailable := list.Models["example"].charge(tokens, "codex", traceBilling{ServiceTier: "batch", InferenceGeo: "us"}, list.Date, false)
	if cost == nil {
		t.Fatal(unavailable)
	}
	// Check that the dated input and long write carry forward to December 2
	// and that each effective rate includes the applicable modifiers.
	var rates []string
	for _, line := range cost.Lines {
		rates = append(rates, line.PerMillion.decimal())
	}
	if want := []string{"2.2", "0.11", "1.375", "4.4", "8.25"}; !slices.Equal(rates, want) {
		t.Fatalf("rates %v, want %v", rates, want)
	}
	if want := []string{"Rates from 2026-12-02; Batch tier: 50% of standard rates; Regional processing: 110% of list rates; Long-context rates: input 200%, output 150%"}; !slices.Equal(cost.RateNotes, want) {
		t.Fatalf("notes %q, want %q", cost.RateNotes, want)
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
