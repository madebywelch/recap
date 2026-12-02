package engine

import (
	"encoding/csv"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// WriteTraceCSV exports the recorded facts on each event in timeline order.
func WriteTraceCSV(w io.Writer, trace Trace) error {
	out := csv.NewWriter(w)
	if err := out.Write([]string{
		"id", "parent", "response", "elapsed_ms", "time", "kind", "tool", "summary",
		"status", "exit_code", "duration_ms", "tokens_read", "tokens_written", "cost",
		"files", "lines_added", "lines_removed", "pictures",
		"cache_rebuild", "cache_pause_ms", "cache_lifetime_ms", "cache_waited_on", "cache_tokens_resent", "cache_avoidable_cost",
	}); err != nil {
		return err
	}

	filesByCall := map[string][]string{}
	toolByCall := map[string]string{}
	for _, event := range trace.Events {
		if event.Call != nil {
			toolByCall[event.ID] = event.Call.Name
		}
		if write := event.Write; write != nil && write.Path != "" {
			filesByCall[write.CallEvent] = append(filesByCall[write.CallEvent], write.Path)
		}
	}
	for _, event := range trace.Events {
		row := []string{
			event.ID, "", event.ResponseEvent, traceCSVNumber(event.OffsetMS), "", event.Kind, "", event.Summary,
			"", "", "", "", "", "", "", "", "", "",
			"", "", "", "", "", "",
		}
		if event.Timestamp != nil {
			row[4] = event.Timestamp.UTC().Format(time.RFC3339Nano)
		}
		usage := event.Usage
		if event.Kind == "usage" {
			usage = event.Tokens
		}
		if usage != nil {
			row[11], row[12] = traceCSVNumber(usage.contextSize(trace.Header.Tool)), traceCSVNumber(usage.Output)
		}
		if event.Cost != nil && event.Cost.Total.Rat != nil {
			row[13] = strings.TrimRight(strings.TrimRight(event.Cost.Total.FloatString(12), "0"), ".")
		}
		if c := event.Call; c != nil {
			row[1], row[6], row[8], row[9], row[10] = c.ParentEvent, c.Name, c.Status, traceCSVNumber(c.ExitCode), traceCSVNumber(c.DurationMS)
			var files []string
			for _, id := range append([]string{event.ID}, c.Children...) {
				for _, file := range filesByCall[id] {
					if !slices.Contains(files, file) {
						files = append(files, file)
					}
				}
			}
			row[14] = strings.Join(files, "\n")
		}
		if write := event.Write; write != nil {
			row[1], row[6], row[14] = write.CallEvent, write.Tool, write.Path
			row[15], row[16] = traceCSVNumber(write.LinesAdded), traceCSVNumber(write.LinesRemoved)
		}
		if c := event.Commit; c != nil {
			row[1], row[6], row[14] = c.CallEvent, toolByCall[c.CallEvent], strings.Join(c.Files, "\n")
			row[15], row[16] = traceCSVNumber(c.LinesAdded), traceCSVNumber(c.LinesRemoved)
		}
		if event.ThinkingDurationMS != nil && event.Kind == "thinking" {
			row[10] = traceCSVNumber(event.ThinkingDurationMS)
		}
		row[17] = traceCSVPictures(event.Images)
		if r := event.CacheRebuild; r != nil {
			row[18], row[19], row[20] = r.Reason, traceCSVNumber(r.PauseMS), traceCSVNumber(r.LifetimeMS)
			row[21] = r.WaitedOn.Kind
			if r.WaitedOn.Name != "" {
				row[21] += ": " + r.WaitedOn.Name
			}
			row[22] = strconv.FormatInt(r.Tokens, 10)
			if r.AvoidableCost != nil {
				row[23] = strings.TrimRight(strings.TrimRight(r.AvoidableCost.FloatString(12), "0"), ".")
			}
		}
		if err := out.Write(row); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

func traceCSVNumber(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

// traceCSVPictures names each picture's type, bytes and size, one per line, such as
// "image/png 38625 bytes 2880x1800".
func traceCSVPictures(images []TraceImage) string {
	lines := make([]string, len(images))
	for i, img := range images {
		lines[i] = img.MediaType + " " + strconv.FormatInt(img.Bytes, 10) + " bytes"
		if size := img.Size(); size != "" {
			lines[i] += " " + size
		}
	}
	return strings.Join(lines, "\n")
}
