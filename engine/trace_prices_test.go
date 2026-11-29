package engine

import "testing"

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
