package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"  // Register GIF for picture dimensions.
	_ "image/jpeg" // Register JPEG for picture dimensions.
	_ "image/png"  // Register PNG for picture dimensions.
	"regexp"
	"strconv"
	"strings"
)

// TraceImage describes a picture a tool returned to the model, or one pasted
// into a prompt. Data carries the picture as a data URI only when the caller
// asks for it (recap trace --format json --image-data).
type TraceImage struct {
	MediaType      string `json:"media_type"`
	Bytes          int64  `json:"bytes"`
	Width          *int64 `json:"width,omitempty"`
	Height         *int64 `json:"height,omitempty"`
	OriginalWidth  *int64 `json:"original_width,omitempty"`
	OriginalHeight *int64 `json:"original_height,omitempty"`
	OriginalBytes  *int64 `json:"original_bytes,omitempty"`
	Data           string `json:"data,omitempty"`
	data           string
}

// DataURI returns the picture as a data URI, or "" when the bytes were not recorded.
func (img TraceImage) DataURI() string {
	if img.data == "" {
		return ""
	}
	return "data:" + img.MediaType + ";base64," + img.data
}

// Size is the picture's shown size, such as "2880x1800", preferring the original size.
func (img TraceImage) Size() string {
	w, h := img.OriginalWidth, img.OriginalHeight
	if w == nil || h == nil {
		w, h = img.Width, img.Height
	}
	if w == nil || h == nil {
		return ""
	}
	return fmt.Sprintf("%dx%d", *w, *h)
}

// WithImageData fills Data on every picture so a JSON export carries the bytes.
func (t *Trace) WithImageData() {
	for i := range t.Events {
		for j := range t.Events[i].Images {
			img := &t.Events[i].Images[j]
			img.Data = img.DataURI()
		}
	}
}

// WithoutImages drops the recorded bytes, keeping each picture's type and size.
func (t *Trace) WithoutImages() {
	t.Header.ImagesOmitted = true
	for i := range t.Events {
		for j := range t.Events[i].Images {
			t.Events[i].Images[j].data = ""
		}
	}
}

func traceImageSummary(images []TraceImage) string {
	if len(images) == 0 {
		return ""
	}
	size := images[0].Size()
	s := "picture"
	if size != "" {
		s += " " + size
	}
	if len(images) > 1 {
		s = fmt.Sprintf("%d pictures", len(images))
	}
	return s
}

// newTraceImage decodes recorded base64 enough to know its size and dimensions.
func newTraceImage(mediaType, data string) (TraceImage, bool) {
	data = strings.TrimSpace(data)
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) == 0 {
		return TraceImage{}, false
	}
	img := TraceImage{MediaType: mediaType, Bytes: int64(len(raw)), data: data}
	if config, format, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil {
		img.Width, img.Height = traceNumber(int64(config.Width)), traceNumber(int64(config.Height))
		if img.MediaType == "" {
			img.MediaType = "image/" + format
		}
	}
	if img.MediaType == "" {
		img.MediaType = "application/octet-stream"
	}
	return img, true
}

var traceDataURI = regexp.MustCompile(`^data:([a-z0-9.+/-]+);base64,(.*)$`)

// traceImageBlock reads a Claude Code `image` block or a Codex `input_image` item.
func traceImageBlock(block map[string]json.RawMessage) (TraceImage, bool) {
	kind, _ := traceString(block["type"])
	switch kind {
	case "image":
		var source struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
		}
		if json.Unmarshal(block["source"], &source) != nil || source.Type != "base64" {
			return TraceImage{}, false
		}
		return newTraceImage(source.MediaType, source.Data)
	case "input_image":
		url, _ := traceString(block["image_url"])
		if m := traceDataURI.FindStringSubmatch(url); m != nil {
			return newTraceImage(m[1], m[2])
		}
	}
	return TraceImage{}, false
}

// claudeImageFile adds the original size Claude Code saves beside a picture it scaled down.
func claudeImageFile(images []TraceImage, raw json.RawMessage) {
	if len(images) == 0 || len(raw) == 0 {
		return
	}
	var result struct {
		Type string `json:"type"`
		File struct {
			OriginalSize *int64 `json:"originalSize"`
			Dimensions   struct {
				OriginalWidth  *int64 `json:"originalWidth"`
				OriginalHeight *int64 `json:"originalHeight"`
				DisplayWidth   *int64 `json:"displayWidth"`
				DisplayHeight  *int64 `json:"displayHeight"`
			} `json:"dimensions"`
		} `json:"file"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Type != "image" {
		return
	}
	img := &images[0]
	d := result.File.Dimensions
	if img.Width == nil && d.DisplayWidth != nil {
		img.Width, img.Height = d.DisplayWidth, d.DisplayHeight
	}
	if d.OriginalWidth != nil && d.OriginalHeight != nil && (img.Width == nil || *d.OriginalWidth != *img.Width || *d.OriginalHeight != *img.Height) {
		img.OriginalWidth, img.OriginalHeight = d.OriginalWidth, d.OriginalHeight
	}
	if result.File.OriginalSize != nil && *result.File.OriginalSize != img.Bytes {
		img.OriginalBytes = result.File.OriginalSize
	}
}

// Claude Code follows a picture it scaled down with a note to the model, such as
// "[Image: original 2880x1800, displayed at 2000x1250. Multiply coordinates by 1.44 ...]".
var claudeImageNote = regexp.MustCompile(`^\[Image: original (\d+)x(\d+), displayed at (\d+)x(\d+)\b`)

// claudeImageNoteFor folds that note into the call whose result held the picture.
// It reports false when the note has no known result to belong to.
func (b *traceBuilder) claudeImageNoteFor(l traceLine, e traceEntry, text string) bool {
	m := claudeImageNote.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return false
	}
	id, ok := b.imageResults[l.ParentUUID]
	if !ok {
		return false
	}
	n := func(s string) *int64 {
		v, _ := strconv.ParseInt(s, 10, 64)
		return &v
	}
	b.imageNotes[id] = append(b.imageNotes[id], traceImageNote{
		source: TraceEventSource{Source: e.Source, Kind: "input"},
		width:  n(m[1]), height: n(m[2]), line: e.Source.Line,
	})
	b.foldRecord(e.Source.Line)
	return true
}

type traceImageNote struct {
	source        TraceEventSource
	width, height *int64
	line          int
}

// attachImageNotes keeps each folded note's source on its call, so notes written on the
// old Input row still find it, and fills in an original size the result did not save.
func (b *traceBuilder) attachImageNotes(event *traceEntry, id string) {
	for _, note := range b.imageNotes[id] {
		event.FoldedSources = append(event.FoldedSources, note.source)
		if len(event.Images) != 0 && event.Images[0].OriginalWidth == nil &&
			(event.Images[0].Width == nil || *event.Images[0].Width != *note.width) {
			event.Images[0].OriginalWidth, event.Images[0].OriginalHeight = note.width, note.height
		}
	}
	delete(b.imageNotes, id)
}

// TraceReportedCost is the session cost Claude Code saved for itself in its
// `cost-state` record, shown beside recap's own estimate.
type TraceReportedCost struct {
	Source             string             `json:"source"`
	TotalUSD           float64            `json:"total_usd"`
	APIDurationMS      *int64             `json:"api_duration_ms,omitempty"`
	ToolDurationMS     *int64             `json:"tool_duration_ms,omitempty"`
	DurationMS         *int64             `json:"duration_ms,omitempty"`
	LinesAdded         *int64             `json:"lines_added,omitempty"`
	LinesRemoved       *int64             `json:"lines_removed,omitempty"`
	ByModel            map[string]float64 `json:"by_model,omitempty"`
	UnknownModelPrices bool               `json:"unknown_model_prices,omitempty"`
}

type claudeCostState struct {
	TotalCostUSD      *float64 `json:"totalCostUSD"`
	TotalAPIDuration  *float64 `json:"totalAPIDuration"`
	TotalToolDuration *float64 `json:"totalToolDuration"`
	TotalDuration     *float64 `json:"totalDuration"`
	TotalLinesAdded   *float64 `json:"totalLinesAdded"`
	TotalLinesRemoved *float64 `json:"totalLinesRemoved"`
	ModelUsage        map[string]struct {
		CostUSD *float64 `json:"costUSD"`
	} `json:"modelUsage"`
	HasUnknownModelCost bool `json:"hasUnknownModelCost"`
}

// claudeCost reads a `cost-state` record. Claude Code rewrites it as the session
// runs and the last one wins. It has no timestamp and never becomes a row.
func (b *traceBuilder) claudeCost(raw []byte, line int) bool {
	var state claudeCostState
	if json.Unmarshal(raw, &state) != nil || state.TotalCostUSD == nil {
		return false
	}
	ms := func(v *float64) *int64 {
		if v == nil {
			return nil
		}
		n := int64(*v + 0.5)
		return &n
	}
	cost := &TraceReportedCost{
		Source: "Claude Code", TotalUSD: *state.TotalCostUSD,
		APIDurationMS: ms(state.TotalAPIDuration), ToolDurationMS: ms(state.TotalToolDuration), DurationMS: ms(state.TotalDuration),
		LinesAdded: ms(state.TotalLinesAdded), LinesRemoved: ms(state.TotalLinesRemoved), UnknownModelPrices: state.HasUnknownModelCost,
	}
	for model, usage := range state.ModelUsage {
		if usage.CostUSD == nil {
			continue
		}
		if cost.ByModel == nil {
			cost.ByModel = map[string]float64{}
		}
		cost.ByModel[model] = *usage.CostUSD
	}
	b.Header.ReportedCost = cost
	b.foldRecord(line)
	return true
}

// claudeBackground reports a Claude Code Bash call started with run_in_background.
// Its result returns at once; the process keeps running and its end is not recorded.
func claudeBackground(input string) bool {
	var args struct {
		Background bool `json:"run_in_background"`
	}
	return json.Unmarshal([]byte(input), &args) == nil && args.Background
}
