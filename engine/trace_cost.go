package engine

import (
	"encoding/json"
	"fmt"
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

/*
	dollars shows an amount the same way everywhere: whole cents from $1 up,

two significant digits below that with trailing zeros past the cents dropped,
and "under $0.0001" for anything smaller. The page's money() follows the same rule.
*/
func (a traceAmount) dollars() string {
	if a.Rat == nil || a.Sign() == 0 {
		return "$0.00"
	}
	value, _ := a.Float64()
	if value < traceDust {
		return "under $0.0001"
	}
	return traceTrimCents(a.FloatString(traceDollarDigits(value)))
}

const traceDust = 0.0001

func traceDollarDigits(value float64) int {
	if value <= 0 {
		return 2
	}
	return max(2, 1-int(math.Floor(math.Log10(value))))
}

func traceTrimCents(text string) string {
	if dot := strings.IndexByte(text, '.'); dot >= 0 {
		for len(text) > dot+3 && text[len(text)-1] == '0' {
			text = text[:len(text)-1]
		}
	}
	return "$" + text
}

// traceRateText shows a rate per million tokens exactly, with at least whole cents.
func traceRateText(rate traceAmount) string {
	text := rate.decimal()
	dot := strings.IndexByte(text, '.')
	if dot < 0 {
		return "$" + text + ".00"
	}
	return "$" + text + strings.Repeat("0", max(0, dot+3-len(text)))
}

// traceAboutDollars words an estimate: "about $0.012", or "under $0.0001".
func traceAboutDollars(value float64) string {
	if value > 0 && value < traceDust {
		return "under $0.0001"
	}
	return "about " + traceTrimCents(strconv.FormatFloat(value, 'f', traceDollarDigits(value), 64))
}

type TraceCost struct {
	Input      traceAmount `json:"input"`
	CacheRead  traceAmount `json:"cache_read"`
	CacheWrite traceAmount `json:"cache_write"`
	Output     traceAmount `json:"output"`
	Total      traceAmount `json:"total"`
	// Lines and RateNotes explain one response's charge. Summaries leave them out.
	Lines     []TraceCostLine `json:"lines,omitempty"`
	RateNotes []string        `json:"rate_notes,omitempty"`
}

// TraceCostLine is one row of a response's charge: the billed tokens of a part,
// the rate applied per million tokens after any dated, tier, regional or
// long-context change, and the amount.
type TraceCostLine struct {
	Part       string       `json:"part"`
	Tokens     int64        `json:"tokens"`
	PerMillion *traceAmount `json:"per_million,omitempty"`
	Amount     traceAmount  `json:"amount"`
}

var traceCostLineLabels = map[string]string{
	"input": "Fresh input", "cache_read": "Cache read", "cache_write_5m": "Cache write 5m",
	"cache_write_1h": "Cache write 1h", "output": "Output",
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

// details is the terminal's cost table: part, tokens, rate per million, amount, and a total.
func (c TraceCost) details() string {
	rows := [][4]string{{"", "Tokens", "Per 1M", "Amount"}}
	for _, line := range c.Lines {
		rate := ""
		if line.PerMillion != nil {
			rate = traceRateText(*line.PerMillion)
		}
		rows = append(rows, [4]string{traceCostLineLabels[line.Part], strconv.FormatInt(line.Tokens, 10), rate, line.Amount.dollars()})
	}
	rows = append(rows, [4]string{"Total", "", "", c.Total.dollars()})
	widths := [4]int{}
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], len([]rune(cell)))
		}
	}
	lines := make([]string, len(rows), len(rows)+len(c.RateNotes))
	for r, row := range rows {
		line := fmt.Sprintf("%-*s", widths[0], row[0])
		for i := 1; i < 4; i++ {
			line += fmt.Sprintf("  %*s", widths[i], row[i])
		}
		lines[r] = strings.TrimRight(line, " ")
	}
	return strings.Join(append(lines, c.RateNotes...), "\n")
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
	if t.Input == nil && t.Cached == nil && t.CacheWrite == nil && t.Output == nil && (tool != "gemini" || t.Reasoning == nil) {
		return nil, "no billable token counts recorded"
	}
	longWrite := traceCount(t.CacheWriteLong)
	if tool == "codex" && t.Input != nil {
		input -= read + written
	}
	if tool == "gemini" && t.Input != nil {
		input -= read
	}
	if min(input, read, written, output, longWrite, traceCount(t.CacheWriteShort)) < 0 || longWrite+traceCount(t.CacheWriteShort) > written {
		return nil, "inconsistent recorded token counts"
	}
	if tool == "gemini" {
		thinking := traceCount(t.Reasoning)
		if thinking < 0 || output > math.MaxInt64-thinking {
			return nil, "inconsistent recorded token counts"
		}
		output += thinking
	}
	price, rateNote := price.ratesAt(date)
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
	line := func(part string, n int64, rate traceRate, percent int64) TraceCostLine {
		l := TraceCostLine{Part: part, Tokens: n, Amount: traceCharge(n, rate, tierPercent, regional, percent)}
		if rate.Rat != nil {
			perMillion := traceCharge(1_000_000, rate, tierPercent, regional, percent)
			l.PerMillion = &perMillion
		}
		return l
	}
	c := TraceCost{Lines: []TraceCostLine{
		line("input", input, price.Input, inputPercent),
		line("cache_read", read, price.CacheRead, inputPercent),
	}}
	if shortWrite > 0 || longWrite == 0 && tool != "gemini" {
		c.Lines = append(c.Lines, line("cache_write_5m", shortWrite, price.CacheWrite, inputPercent))
	}
	if longWrite > 0 {
		c.Lines = append(c.Lines, line("cache_write_1h", longWrite, price.CacheWriteLong, inputPercent))
	}
	c.Lines = append(c.Lines, line("output", output, price.Output, outputPercent))
	for _, l := range c.Lines {
		switch l.Part {
		case "input":
			c.Input = l.Amount
		case "cache_read":
			c.CacheRead = l.Amount
		case "output":
			c.Output = l.Amount
		default:
			c.CacheWrite.add(l.Amount)
		}
		c.Total.add(l.Amount)
	}
	if rateNote != "" {
		c.RateNotes = append(c.RateNotes, rateNote)
	}
	if tierPercent != 100 {
		c.RateNotes = append(c.RateNotes, fmt.Sprintf("%s%s tier: %d%% of standard rates", strings.ToUpper(tier[:1]), strings.ReplaceAll(tier[1:], "_", " "), tierPercent))
	}
	if regional != 100 {
		c.RateNotes = append(c.RateNotes, fmt.Sprintf("Regional processing: %d%% of list rates", regional))
	}
	if inputPercent != 100 || outputPercent != 100 {
		c.RateNotes = append(c.RateNotes, fmt.Sprintf("Long-context rates: input %d%%, output %d%%", inputPercent, outputPercent))
	}
	if len(c.RateNotes) > 1 {
		c.RateNotes = []string{strings.Join(c.RateNotes, "; ")}
	}
	if tool == "gemini" && traceCount(t.Tool) > 0 {
		c.RateNotes = append(c.RateNotes, "Tool-use prompt tokens are unpriced because the session does not identify how they were billed.")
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

func traceResponseDate(usage *traceEntry, listDate string) string {
	if usage.response != nil {
		usage = usage.response
	}
	if usage.Timestamp != nil {
		return usage.Timestamp.In(tracePacific).Format(time.DateOnly)
	}
	return listDate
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
			effective, _ := price.ratesAt(traceResponseDate(e, prices.Date))
			if effective.LongContext != nil {
				longSessions[id] = true
			}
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
			date := traceResponseDate(e, prices.Date)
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
