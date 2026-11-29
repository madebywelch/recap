package engine

import (
	"encoding/json"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

const traceCostBasis = "Estimate at list prices in USD"

/*
	traceAmount keeps decimal prices and sums exact until display rounding. The

price list allows six decimal places, with up to three percentage modifiers.
*/
type traceAmount struct{ *big.Rat }

func (a traceAmount) decimal() string {
	if a.Rat == nil {
		return "0"
	}
	return strings.TrimRight(strings.TrimRight(a.FloatString(18), "0"), ".")
}

func (a traceAmount) MarshalJSON() ([]byte, error) { return []byte(a.decimal()), nil }

func (a *traceAmount) UnmarshalJSON(data []byte) error {
	if n, ok := new(big.Rat).SetString(string(data)); ok {
		a.Rat = n
		return nil
	}
	return &json.UnmarshalTypeError{Value: string(data), Type: reflect.TypeOf(traceAmount{})}
}

func (a *traceAmount) add(b traceAmount) {
	if a.Rat == nil {
		a.Rat = b.Rat
	} else if b.Rat != nil {
		a.Rat = new(big.Rat).Add(a.Rat, b.Rat)
	}
}

func (a traceAmount) dollars() string {
	if a.Rat == nil || a.Sign() == 0 {
		return "$0.00"
	}
	value, _ := a.Float64()
	return "$" + a.FloatString(traceDollarDigits(value))
}

func traceDollarDigits(value float64) int {
	if value <= 0 {
		return 2
	}
	return max(2, 1-int(math.Floor(math.Log10(value))))
}

func traceEstimatedDollars(value float64) string {
	return "$" + strconv.FormatFloat(value, 'f', traceDollarDigits(value), 64)
}

type TraceCost struct {
	Input      traceAmount `json:"input"`
	CacheRead  traceAmount `json:"cache_read"`
	CacheWrite traceAmount `json:"cache_write"`
	Output     traceAmount `json:"output"`
	Total      traceAmount `json:"total"`
}

type TraceCostSummary struct {
	*TraceCost
	Basis         string                `json:"basis"`
	PriceListDate string                `json:"price_list_date"`
	BasePriceDate string                `json:"base_price_list_date,omitempty"`
	ByModel       map[string]*TraceCost `json:"by_model"`
	ByTurn        []*traceTurnCost      `json:"by_turn,omitempty"`
	Unpriced      map[string]int        `json:"unpriced,omitempty"`
	Responses     int                   `json:"responses_priced"`
}

type traceTurnCost struct {
	*TraceCost
	Event string `json:"event,omitempty"`
}

func (c *TraceCost) add(other TraceCost) {
	c.Input.add(other.Input)
	c.CacheRead.add(other.CacheRead)
	c.CacheWrite.add(other.CacheWrite)
	c.Output.add(other.Output)
	c.Total.add(other.Total)
}

func (c TraceCost) details() string {
	return "Fresh input " + c.Input.dollars() + "\nCache read " + c.CacheRead.dollars() +
		"\nCache write " + c.CacheWrite.dollars() + "\nOutput " + c.Output.dollars()
}

type traceBilling struct {
	ServiceTier  string `json:"service_tier"`
	Speed        string `json:"speed"`
	InferenceGeo string `json:"inference_geo"`
}

func (b traceBilling) withFallback(fallback traceBilling) traceBilling {
	if b.ServiceTier == "" && b.Speed == "" {
		b.ServiceTier, b.Speed = fallback.ServiceTier, fallback.Speed
	}
	if b.InferenceGeo == "" {
		b.InferenceGeo = fallback.InferenceGeo
	}
	return b
}

func (b traceBilling) addSettings(settings TraceSettings) {
	settings.set("service_tier", b.ServiceTier)
	settings.set("speed", b.Speed)
	settings.set("inference_geo", b.InferenceGeo)
}

func traceBillingFromSettings(settings TraceSettings) traceBilling {
	tier, _ := settings["service_tier"].(string)
	speed, _ := settings["speed"].(string)
	geo, _ := settings["inference_geo"].(string)
	return traceBilling{ServiceTier: tier, Speed: speed, InferenceGeo: geo}
}

func (s codexTraceSettings) billing() traceBilling {
	return s.traceBilling.withFallback(traceBilling{ServiceTier: s.ModelServiceTier})
}

func (b traceBilling) tier(tool string) string {
	if b.Speed == "fast" || b.Speed == "ultrafast" {
		return b.Speed
	}
	if tool == "codex" && b.ServiceTier == "priority" {
		return "fast"
	}
	if b.ServiceTier != "" {
		return b.ServiceTier
	}
	return b.Speed
}

func traceCount(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

func (t *TraceTokens) fillCacheWrite() {
	if t.CacheWrite == nil && (t.CacheWriteShort != nil || t.CacheWriteLong != nil) {
		t.CacheWrite = traceNumber(traceCount(t.CacheWriteShort) + traceCount(t.CacheWriteLong))
	}
}

func traceCharge(n int64, rate traceRate, percent ...int64) traceAmount {
	if n == 0 {
		return traceAmount{}
	}
	value := new(big.Rat).Mul(rate.Rat, big.NewRat(n, 1_000_000))
	for _, p := range percent {
		value.Mul(value, big.NewRat(p, 100))
	}
	return traceAmount{value}
}

func (price traceModelPrice) charge(t TraceTokens, tool string, billing traceBilling, date string, sessionLong bool) (*TraceCost, string) {
	input, read, written, output := traceCount(t.Input), traceCount(t.Cached), traceCount(t.CacheWrite), traceCount(t.Output)
	if t.Input == nil && t.Cached == nil && t.CacheWrite == nil && t.Output == nil {
		return nil, "no billable token counts recorded"
	}
	longWrite := traceCount(t.CacheWriteLong)
	if tool == "codex" && t.Input != nil {
		input -= read + written
	}
	if min(input, read, written, output, longWrite, traceCount(t.CacheWriteShort)) < 0 || longWrite+traceCount(t.CacheWriteShort) > written {
		return nil, "inconsistent recorded token counts"
	}
	shortWrite := written - longWrite
	if (shortWrite > 0 && price.CacheWrite.Rat == nil) || (longWrite > 0 && price.CacheWriteLong.Rat == nil) {
		return nil, "no price for recorded cache writes"
	}
	tierPercent, regional, inputPercent, outputPercent := int64(100), int64(100), int64(100), int64(100)
	tier := billing.tier(tool)
	switch tier {
	case "", "standard", "standard_only", "default", "auto":
	default:
		tierPercent = price.Tiers[tier]
		if tierPercent == 0 {
			return nil, "no price for tier " + tier
		}
		if tier == "ultrafast" && price.UltrafastPromoThrough != "" && date <= price.UltrafastPromoThrough {
			tierPercent = 300
		}
	}
	isRegional := billing.InferenceGeo == "us" || tool == "codex" && billing.InferenceGeo == "eu"
	if isRegional && price.RegionalPercent > 0 {
		regional = price.RegionalPercent
	}
	if long := price.LongContext; long != nil {
		longPrompt := input+read+written > long.Above
		if long.Session && !traceSessionTier(tier) && longPrompt {
			return nil, "no long-context price for tier " + tier
		}
		if !long.Session && longPrompt || long.Session && traceSessionTier(tier) && sessionLong {
			inputPercent, outputPercent = long.InputPercent, long.OutputPercent
		}
	}
	c := TraceCost{
		Input:      traceCharge(input, price.Input, tierPercent, regional, inputPercent),
		CacheRead:  traceCharge(read, price.CacheRead, tierPercent, regional, inputPercent),
		CacheWrite: traceCharge(shortWrite, price.CacheWrite, tierPercent, regional, inputPercent),
		Output:     traceCharge(output, price.Output, tierPercent, regional, outputPercent),
	}
	c.CacheWrite.add(traceCharge(longWrite, price.CacheWriteLong, tierPercent, regional, inputPercent))
	for _, part := range []traceAmount{c.Input, c.CacheRead, c.CacheWrite, c.Output} {
		c.Total.add(part)
	}
	return &c, ""
}

func traceSessionTier(tier string) bool {
	switch tier {
	case "", "standard", "default", "auto", "batch", "flex":
		return true
	}
	return false
}

func traceResponseModel(usage *traceEntry) string {
	if usage.response != nil && (usage.Model == "" || !usage.modelRecorded && usage.response.modelRecorded) {
		return usage.response.Model
	}
	return usage.Model
}

func traceResponseBilling(usage *traceEntry) traceBilling {
	if usage.response != nil {
		return usage.billing.withFallback(usage.response.billing)
	}
	return usage.billing
}

func (b *traceBuilder) priceResponses(prices tracePriceList) {
	summary := TraceCostSummary{
		Basis: traceCostBasis, PriceListDate: prices.Date, BasePriceDate: prices.baseDate,
		ByModel: make(map[string]*TraceCost), Unpriced: make(map[string]int),
	}
	// Some older API models apply long-context rates across the whole session.
	longSessions := make(map[string]bool)
	for _, e := range b.entries {
		if e.Kind != "usage" {
			continue
		}
		id, price, ok := prices.model(traceResponseModel(e))
		if ok && price.LongContext != nil && price.LongContext.Session && traceSessionTier(traceResponseBilling(e).tier(b.Header.Tool)) &&
			traceCount(e.Tokens.contextSize(b.Header.Tool)) > price.LongContext.Above {
			longSessions[id] = true
		}
	}
	byID := make(map[string]int, len(b.Events))
	turnAt := make(map[string]string, len(b.Events))
	promptForTurn := make(map[string]string)
	turns := make(map[string]*traceTurnCost)
	var prompt string
	for i, e := range b.Events {
		byID[e.ID] = i
		if e.Kind == "input" && e.Agent == "main" && !e.Injected {
			prompt = e.ID
			turns[prompt] = &traceTurnCost{Event: prompt}
			summary.ByTurn = append(summary.ByTurn, turns[prompt])
		}
		if e.Agent == "main" && e.TurnID != "" && prompt != "" &&
			(e.Kind == "input" && !e.Injected || e.Kind == "usage" && promptForTurn[e.TurnID] == "") {
			promptForTurn[e.TurnID] = prompt
		}
		turnAt[e.ID] = prompt
	}
	for _, e := range b.entries {
		if e.Kind != "usage" {
			continue
		}
		row := e
		if e.response != nil {
			row = e.response
		}
		model := traceResponseModel(e)
		id, price, known := prices.model(model)
		event := &b.Events[byID[row.ID]]
		if !known {
			if model == "" {
				model = "unknown model"
			}
			event.CostUnavailable = "no price for " + model
		} else {
			date := prices.Date
			if row.Timestamp != nil {
				date = row.Timestamp.In(tracePacific).Format(time.DateOnly)
			}
			billing := traceResponseBilling(e)
			event.Cost, event.CostUnavailable = price.charge(*e.Tokens, b.Header.Tool, billing, date, longSessions[id])
		}
		if event.Cost == nil {
			if b.Header.Redacted {
				event.CostUnavailable = redact(event.CostUnavailable)
			}
			summary.Unpriced[event.CostUnavailable]++
			continue
		}
		cost := *event.Cost
		if summary.TraceCost == nil {
			summary.TraceCost = &TraceCost{}
		}
		summary.Responses++
		summary.TraceCost.add(cost)
		if summary.ByModel[model] == nil {
			summary.ByModel[model] = &TraceCost{}
		}
		summary.ByModel[model].add(cost)
		turn := turnAt[row.ID]
		if root := promptForTurn[e.RootTurnID]; root != "" {
			turn = root
		} else if owner := promptForTurn[e.TurnID]; owner != "" {
			turn = owner
		}
		if turns[turn] == nil {
			turns[turn] = &traceTurnCost{Event: turn}
			summary.ByTurn = append(summary.ByTurn, turns[turn])
		}
		if turns[turn].TraceCost == nil {
			turns[turn].TraceCost = &TraceCost{}
		}
		turns[turn].add(cost)
	}
	sort.SliceStable(summary.ByTurn, func(i, j int) bool {
		a, b := summary.ByTurn[i].Event, summary.ByTurn[j].Event
		return a == "" && b != "" || a != "" && b != "" && byID[a] < byID[b]
	})
	if summary.Responses > 0 || len(summary.Unpriced) > 0 {
		b.Header.Cost = &summary
		b.attributeCarry(byID)
	}
}

var tracePacific = func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.FixedZone("PST", -8*60*60)
	}
	return loc
}()
