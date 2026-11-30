package engine

import (
	"fmt"
	"strings"
	"testing"
)

func TestShippedTracePrices(t *testing.T) {
	list, err := loadTracePrices("")
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"claude-sonnet-4-6", "claude-haiku-5-5", "gpt-6.2-sol"} {
		if list.Models[model].CacheWriteLong.Rat == nil {
			t.Errorf("missing cache lifetime price for %s", model)
		}
	}
	for model, want := range map[string]string{
		"claude-sonnet-4-5-20250929": "claude-sonnet-4-5",
		"opus[1m]":                   "claude-opus-5-5",
		"gpt-6.2-sol-2026-11-12":     "gpt-6.2-sol",
	} {
		if id, _, ok := list.model(model); !ok || id != want {
			t.Errorf("%s matched %s, %t; want %s", model, id, ok, want)
		}
	}
	if _, _, ok := list.model("gpt-6.2-sol-mini"); ok {
		t.Fatal("unpriced variant matched a priced model")
	}
}

func TestTraceDatedPriceValidation(t *testing.T) {
	for _, tt := range []struct{ changes, want string }{
		{`{"date":"2027-01-01","input":2},{"date":"2026-12-01","output":4}`, "is out of order"},
		{`{"date":"2026-12-01","input":2},{"date":"2026-12-01","output":4}`, "duplicate rate date 2026-12-01"},
		{`{"date":"2026-02-30","input":2}`, `rate date "2026-02-30" must be YYYY-MM-DD`},
		{`{"date":"2026-12-01","cache_read":-1}`, "got -1"},
		{`{"date":"2026-12-01","cache_write_long":4}`, "long cache write price without a short one"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			data := fmt.Sprintf(`{"date":"2026-11-30","sources":["example"],"models":{"example":{"input":1,"cache_read":0.1,"output":2,"from":[%s]}}}`, tt.changes)
			if _, err := decodeTracePrices([]byte(data)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("decode error = %v, want %q", err, tt.want)
			}
		})
	}
}
