package engine

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"regexp"
	"strings"
	"time"
)

//go:embed trace_prices.json
var shippedTracePrices []byte

type traceRate struct{ *big.Rat }

func (r traceRate) equal(other traceRate) bool {
	if r.Rat == nil || other.Rat == nil {
		return r.Rat == other.Rat
	}
	return r.Cmp(other.Rat) == 0
}

func (r *traceRate) UnmarshalJSON(data []byte) error {
	n, ok := new(big.Rat).SetString(string(data))
	if !ok || n.Sign() <= 0 || !traceRatePrecision.Match(data) {
		return fmt.Errorf("price must be a positive decimal with up to six decimal places, got %s", data)
	}
	r.Rat = n
	return nil
}

var traceRatePrecision = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,6})?$`)

type traceLongPrice struct {
	Above         int64 `json:"above"`
	InputPercent  int64 `json:"input_percent"`
	OutputPercent int64 `json:"output_percent"`
	Session       bool  `json:"session,omitempty"`
}

type traceTokenRates struct {
	Input          traceRate `json:"input"`
	CacheRead      traceRate `json:"cache_read"`
	CacheWrite     traceRate `json:"cache_write"`
	CacheWriteLong traceRate `json:"cache_write_long"`
	Output         traceRate `json:"output"`
}

type traceDatedPrice struct {
	traceTokenRates
	Date             string `json:"date"`
	ClearLongContext bool   `json:"clear_long_context"`
}

type traceModelPrice struct {
	traceTokenRates
	LongContext           *traceLongPrice   `json:"long_context"`
	Tiers                 map[string]int64  `json:"tiers"`
	RegionalPercent       int64             `json:"regional_percent"`
	UltrafastPromoThrough string            `json:"ultrafast_promo_through"`
	From                  []traceDatedPrice `json:"from"`
}

type tracePriceList struct {
	Date     string                     `json:"date"`
	Sources  []string                   `json:"sources"`
	Replace  bool                       `json:"replace"`
	Models   map[string]traceModelPrice `json:"models"`
	Aliases  map[string]string          `json:"aliases"`
	baseDate string
}

func decodeTracePrices(data []byte) (tracePriceList, error) {
	var list tracePriceList
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&list); err != nil {
		return list, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return list, fmt.Errorf("price list must contain one JSON object")
	}
	if !tracePriceDate(list.Date) || len(list.Models) == 0 || len(list.Sources) == 0 {
		return list, fmt.Errorf("price list needs a YYYY-MM-DD date, sources, and models")
	}
	for _, source := range list.Sources {
		if strings.TrimSpace(source) == "" {
			return list, fmt.Errorf("price list source must be nonempty")
		}
	}
	for id, price := range list.Models {
		if id == "" || price.Input.Rat == nil || price.CacheRead.Rat == nil || price.Output.Rat == nil ||
			(price.CacheWriteLong.Rat != nil && price.CacheWrite.Rat == nil) {
			return list, fmt.Errorf("invalid prices for model %q", id)
		}
		if long := price.LongContext; long != nil && (long.Above <= 0 || long.InputPercent <= 0 || long.OutputPercent <= 0) {
			return list, fmt.Errorf("invalid long context prices for model %q", id)
		}
		for tier, percent := range price.Tiers {
			if tier == "" || percent <= 0 {
				return list, fmt.Errorf("invalid tier prices for model %q", id)
			}
		}
		if price.RegionalPercent < 0 || (price.UltrafastPromoThrough != "" && !tracePriceDate(price.UltrafastPromoThrough)) {
			return list, fmt.Errorf("invalid price modifier for model %q", id)
		}
		previous := ""
		for _, change := range price.From {
			if !tracePriceDate(change.Date) {
				return list, fmt.Errorf("model %q: rate date %q must be YYYY-MM-DD", id, change.Date)
			}
			if change.Date == previous {
				return list, fmt.Errorf("model %q: duplicate rate date %s", id, change.Date)
			}
			if change.Date < previous {
				return list, fmt.Errorf("model %q: rate date %s is out of order after %s", id, change.Date, previous)
			}
			price.applyDatedRates(change)
			if price.CacheWriteLong.Rat != nil && price.CacheWrite.Rat == nil {
				return list, fmt.Errorf("model %q: rates from %s have a long cache write price without a short one", id, change.Date)
			}
			previous = change.Date
		}
	}
	return list, nil
}

func (price *traceModelPrice) applyDatedRates(change traceDatedPrice) {
	if change.Input.Rat != nil {
		price.Input = change.Input
	}
	if change.CacheRead.Rat != nil {
		price.CacheRead = change.CacheRead
	}
	if change.CacheWrite.Rat != nil {
		price.CacheWrite = change.CacheWrite
	}
	if change.CacheWriteLong.Rat != nil {
		price.CacheWriteLong = change.CacheWriteLong
	}
	if change.Output.Rat != nil {
		price.Output = change.Output
	}
	if change.ClearLongContext {
		price.LongContext = nil
	}
}

func (price traceModelPrice) ratesAt(date string) (traceModelPrice, string) {
	var note string
	for _, change := range price.From {
		next := price
		next.applyDatedRates(change)
		if price.sameRates(next) {
			// Keep the current note across dates that leave the rates alone.
			if date >= change.Date {
				price = next
			}
			continue
		}
		if date < change.Date {
			if note == "" {
				start, _ := time.Parse(time.DateOnly, change.Date)
				note = "Rates through " + start.AddDate(0, 0, -1).Format(time.DateOnly)
			}
			break
		}
		price = next
		note = "Rates from " + change.Date
	}
	return price, note
}

func (price traceModelPrice) sameRates(other traceModelPrice) bool {
	return price.Input.equal(other.Input) &&
		price.CacheRead.equal(other.CacheRead) &&
		price.CacheWrite.equal(other.CacheWrite) &&
		price.CacheWriteLong.equal(other.CacheWriteLong) &&
		price.Output.equal(other.Output) &&
		price.LongContext.rateRule() == other.LongContext.rateRule()
}

func (long *traceLongPrice) rateRule() traceLongPrice {
	// A flat per-request rule leaves rates alone. A session rule can also limit tiers.
	if long == nil || !long.Session && long.InputPercent == 100 && long.OutputPercent == 100 {
		return traceLongPrice{}
	}
	return *long
}

func tracePriceDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

func loadTracePrices(path string) (tracePriceList, error) {
	list, err := decodeTracePrices(shippedTracePrices)
	if err != nil {
		return list, fmt.Errorf("embedded trace prices: %w", err)
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return list, err
		}
		override, err := decodeTracePrices(data)
		if err != nil {
			return list, fmt.Errorf("trace prices %q: %w", path, err)
		}
		if override.Replace {
			list = override
		} else {
			for id, price := range override.Models {
				list.Models[id] = price
			}
			for alias, id := range override.Aliases {
				list.Aliases[alias] = id
			}
			list.baseDate, list.Date = list.Date, override.Date
		}
	}
	for alias, id := range list.Aliases {
		if _, ok := list.Models[id]; !ok || alias == "" {
			return list, fmt.Errorf("invalid trace price alias %q for %q", alias, id)
		}
	}
	return list, nil
}

// Model families match only documented snapshot and context suffixes. A name
// with a new variant, such as "-mini", needs its own entry.
var traceModelSuffix = regexp.MustCompile(`(-[0-9]{4}-[0-9]{2}-[0-9]{2}|[-@][0-9]{8})$`)

func (list tracePriceList) model(name string) (string, traceModelPrice, bool) {
	if price, ok := list.Models[name]; ok {
		return name, price, true
	}
	name = strings.ToLower(name)
	if !strings.HasPrefix(name, "gemini-") {
		name = traceModelSuffix.ReplaceAllString(strings.TrimSuffix(name, "[1m]"), "")
	}
	if id, ok := list.Aliases[name]; ok {
		name = id
	}
	price, ok := list.Models[name]
	return name, price, ok
}
