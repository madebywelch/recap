package engine

import (
	"fmt"
	"time"
	_ "time/tzdata"
)

// TraceClock controls the wall-clock times in the human-readable exports.
// Its zero value uses 12-hour US Eastern time.
type TraceClock struct {
	zone     string
	location *time.Location
	hour12   bool
}

func NewTraceClock(zone, clock string) (TraceClock, error) {
	c := TraceClock{zone: zone, hour12: clock == "12"}
	switch clock {
	case "12", "24":
	default:
		return TraceClock{}, fmt.Errorf("invalid trace clock %q (expected 12 or 24)", clock)
	}
	switch zone {
	case "utc":
		c.zone, c.location = "UTC", time.UTC
	case "local":
		c.location = time.Local
	case "", "Local":
		return TraceClock{}, fmt.Errorf("invalid trace time zone %q (expected an IANA zone, utc or local)", zone)
	default:
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return TraceClock{}, fmt.Errorf("invalid trace time zone %q: %w", zone, err)
		}
		c.location = loc
	}
	return c, nil
}

func (c TraceClock) withDefaults() TraceClock {
	if c.location == nil {
		c, _ = NewTraceClock("America/New_York", "12")
	}
	return c
}

func (c TraceClock) wallTime(t *time.Time, date bool) string {
	if t == nil {
		return "Unavailable"
	}
	layout := "15:04:05 MST"
	if c.hour12 {
		layout = "3:04:05 PM MST"
	}
	if date {
		layout = "2006-01-02 " + layout
	}
	return t.In(c.location).Format(layout)
}

type traceZoneAt struct {
	Offset int    `json:"offset"`
	Zone   string `json:"zone"`
}

type traceZoneTransition struct {
	UnixMS int64 `json:"unix_ms"`
	traceZoneAt
}

type traceClockData struct {
	Zone        string                 `json:"zone"`
	Hour12      bool                   `json:"hour12"`
	Instants    map[string]traceZoneAt `json:"instants,omitempty"`
	Transitions []traceZoneTransition  `json:"transitions,omitempty"`
}

func (c TraceClock) pageClock(trace Trace) traceClockData {
	data := traceClockData{Zone: c.zone, Hour12: c.hour12}
	if c.location == time.UTC {
		return data
	}
	// Range edges can fall between events, including across a clock change.
	if trace.Header.Start != nil && trace.Header.DurationMS != nil {
		start := trace.Header.Start.In(c.location)
		end := start.Add(time.Duration(*trace.Header.DurationMS) * time.Millisecond)
		for at := start; !at.After(end); {
			zone, offset := at.Zone()
			data.Transitions = append(data.Transitions, traceZoneTransition{at.UnixMilli(), traceZoneAt{offset, zone}})
			_, next := at.ZoneBounds()
			if !next.After(at) {
				break
			}
			at = next
		}
	}
	// Keep the recorded abbreviation even where Intl uses a GMT offset.
	// The offset also supports local zones with no IANA name.
	data.Instants = make(map[string]traceZoneAt)
	add := func(t *time.Time) {
		if t != nil {
			zone, offset := t.In(c.location).Zone()
			data.Instants[t.Format(time.RFC3339Nano)] = traceZoneAt{offset, zone}
		}
	}
	add(trace.Header.Start)
	for _, e := range trace.Events {
		add(e.Timestamp)
		if e.Call != nil {
			add(e.Call.ResultAt)
		}
	}
	return data
}
