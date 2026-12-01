package engine

import (
	"errors"
	"fmt"
	"os/user"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrNoteInput    = errors.New("invalid note")
	ErrNoteNotFound = errors.New("note not found")
	ErrNoteRevision = errors.New("stale notes revision")
	ErrNoteBusy     = errors.New("notes file is locked")
)

type TraceNote struct {
	ID        string          `json:"id"`
	Anchor    TraceNoteAnchor `json:"anchor"`
	Text      string          `json:"text"`
	Tags      []string        `json:"tags,omitempty"`
	Author    string          `json:"author"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type TraceNoteAnchor struct {
	Kind      string       `json:"kind"`
	OffsetMS  *int64       `json:"offset_ms"`
	EndMS     *int64       `json:"end_ms,omitempty"`
	Source    *TraceSource `json:"source,omitempty"`
	EventKind string       `json:"event_kind,omitempty"`
}

// TraceNoteTarget uses an export's event ID and is converted to a stored anchor.
type TraceNoteTarget struct {
	Kind     string `json:"kind"`
	EventID  string `json:"event_id,omitempty"`
	OffsetMS *int64 `json:"offset_ms,omitempty"`
	EndMS    *int64 `json:"end_ms,omitempty"`
}

// TraceNoteChanges uses pointers so an edit can leave individual fields alone.
type TraceNoteChanges struct {
	Anchor *TraceNoteTarget `json:"anchor,omitempty"`
	Text   *string          `json:"text,omitempty"`
	Tags   *[]string        `json:"tags,omitempty"`
	Author *string          `json:"author,omitempty"`
}

type ResolvedTraceNote struct {
	TraceNote
	EventID  string `json:"event_id,omitempty"`
	Orphaned bool   `json:"orphaned,omitempty"`
	OffsetMS *int64 `json:"offset_ms"`
}

func noteAnchor(trace Trace, target TraceNoteTarget) (TraceNoteAnchor, error) {
	anchor := TraceNoteAnchor{Kind: target.Kind, OffsetMS: target.OffsetMS, EndMS: target.EndMS}
	if target.Kind == "event" {
		if target.EventID == "" || target.OffsetMS != nil || target.EndMS != nil {
			return anchor, fmt.Errorf("%w: an event anchor requires only event_id", ErrNoteInput)
		}
		for _, e := range trace.Events {
			if e.ID == target.EventID {
				anchor.Source, anchor.EventKind, anchor.OffsetMS = &e.Source, e.Kind, e.OffsetMS
				return anchor, nil
			}
		}
		return anchor, fmt.Errorf("%w: event %q is absent from this export", ErrNoteInput, target.EventID)
	}
	if target.EventID != "" || !anchor.valid() {
		return anchor, fmt.Errorf("%w: use a nonnegative offset_ms for a moment, or offset_ms and a later end_ms for a period", ErrNoteInput)
	}
	return anchor, nil
}

func (a TraceNoteAnchor) valid() bool {
	if a.OffsetMS != nil && *a.OffsetMS < 0 {
		return false
	}
	if a.Kind == "event" {
		return a.Source != nil && a.Source.Part != "" && a.Source.Line >= 0 && a.EventKind != "" && a.EndMS == nil
	}
	if a.Source != nil || a.EventKind != "" || a.OffsetMS == nil {
		return false
	}
	switch a.Kind {
	case "moment":
		return a.EndMS == nil
	case "period":
		return a.EndMS != nil && *a.EndMS > *a.OffsetMS
	}
	return false
}

func applyNoteChanges(note *TraceNote, trace Trace, change TraceNoteChanges) error {
	if change.Anchor != nil {
		anchor, err := noteAnchor(trace, *change.Anchor)
		if err != nil {
			return err
		}
		note.Anchor = anchor
	}
	if change.Text != nil {
		note.Text = *change.Text
	}
	if change.Tags != nil {
		note.Tags = *change.Tags
	}
	if change.Author != nil {
		note.Author = *change.Author
	}
	if !validNoteText(note.Text) {
		return fmt.Errorf("%w: text must be nonblank UTF-8", ErrNoteInput)
	}
	if !validNoteText(note.Author) {
		return fmt.Errorf("%w: author must be nonblank UTF-8", ErrNoteInput)
	}
	for _, tag := range note.Tags {
		if !validNoteText(tag) {
			return fmt.Errorf("%w: tags must be nonblank UTF-8", ErrNoteInput)
		}
	}
	return nil
}

func validNoteText(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s)
}

func noteAuthor() string {
	if u, err := user.Current(); err == nil {
		if u.Name != "" {
			return u.Name
		}
		if u.Username != "" {
			return u.Username
		}
	}
	return "unknown"
}

// ResolveNotes attaches export-local IDs and offsets without changing stored anchors.
func (t Trace) ResolveNotes(notes []TraceNote) []ResolvedTraceNote {
	type sourceKey struct {
		line                    int
		part, fingerprint, kind string
	}
	keyFor := func(source TraceSource, kind string) sourceKey {
		return sourceKey{source.Line, source.Part, source.Fingerprint, kind}
	}
	var exact, moved map[sourceKey]*TraceEvent
	resolved := make([]ResolvedTraceNote, 0, len(notes))
	for _, note := range notes {
		item := ResolvedTraceNote{TraceNote: note, OffsetMS: note.Anchor.OffsetMS}
		if note.Anchor.Kind == "event" {
			if exact == nil {
				exact = make(map[sourceKey]*TraceEvent, len(t.Events))
				moved = make(map[sourceKey]*TraceEvent, len(t.Events))
				add := func(e *TraceEvent, source TraceSource, kind string) {
					key := keyFor(source, kind)
					exact[key] = e
					if key.line != 0 {
						key.line = 0
						if previous, exists := moved[key]; exists && previous != e {
							moved[key] = nil
						} else {
							moved[key] = e
						}
					}
				}
				for i := range t.Events {
					e := &t.Events[i]
					add(e, e.Source, e.Kind)
					for _, alias := range e.FoldedSources {
						add(e, alias.Source, alias.Kind)
					}
				}
			}
			key := keyFor(*note.Anchor.Source, note.Anchor.EventKind)
			event := exact[key]
			if event == nil && key.line != 0 {
				key.line = 0
				event = moved[key]
			}
			if event != nil {
				item.EventID, item.OffsetMS = event.ID, event.OffsetMS
			} else {
				item.Orphaned = true
			}
		}
		resolved = append(resolved, item)
	}
	return resolved
}
