package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const traceNotesSchema = 1

// NotesDocument is the on-disk form. Resolved export IDs are never persisted.
type NotesDocument struct {
	Schema    int         `json:"schema"`
	Revision  uint64      `json:"revision"`
	Tool      string      `json:"tool"`
	SessionID string      `json:"session_id"`
	Notes     []TraceNote `json:"notes"`
}

type ResolvedNotesDocument struct {
	Schema    int                 `json:"schema"`
	Revision  uint64              `json:"revision"`
	Tool      string              `json:"tool"`
	SessionID string              `json:"session_id"`
	Notes     []ResolvedTraceNote `json:"notes"`
}

func (d NotesDocument) Resolve(trace Trace) ResolvedNotesDocument {
	return ResolvedNotesDocument{d.Schema, d.Revision, d.Tool, d.SessionID, trace.ResolveNotes(d.Notes)}
}

type TraceNotesStore struct {
	path         string
	empty        NotesDocument
	writeBlocked bool
}

var traceNotesFilenameID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

// NewTraceNotesStore locates the file without creating it or any directories.
func NewTraceNotesStore(transcript string, trace Trace, override string) (TraceNotesStore, error) {
	source, err := filepath.Abs(transcript)
	if err != nil {
		return TraceNotesStore{}, err
	}
	canonicalSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		return TraceNotesStore{}, err
	}
	id := trace.sessionID
	if id == "" {
		id = "path-" + traceFingerprint([]byte(canonicalSource))
	}
	path := override
	if path == "" {
		dir := os.Getenv("RECAP_NOTES_DIR")
		if dir == "" {
			dir, err = defaultTraceNotesDir()
			if err != nil {
				return TraceNotesStore{}, err
			}
		}
		name := id
		if !traceNotesFilenameID.MatchString(name) {
			name = "id-" + traceFingerprint([]byte(id))
		}
		path = filepath.Join(expandHome(dir), trace.Header.Tool+"-"+name+".json")
	}
	path, err = filepath.Abs(expandHome(path))
	if err != nil {
		return TraceNotesStore{}, err
	}
	dir, err := canonicalNotesDir(filepath.Dir(path))
	if err != nil {
		return TraceNotesStore{}, err
	}
	protected := []string{filepath.Dir(source), filepath.Dir(canonicalSource)}
	if home, err := os.UserHomeDir(); err == nil {
		for _, root := range []string{filepath.Join(home, ".claude"), filepath.Join(home, ".codex"),
			filepath.Join(home, ".gemini"), filepath.Join(home, ".cache", ".gemini"), filepath.Dir(geminiRoot())} {
			protected = append(protected, root)
			if canonical, err := canonicalNotesDir(root); err == nil {
				protected = append(protected, canonical)
			}
		}
	}
	writeBlocked := false
	for _, root := range protected {
		if inNotesDir(root, dir) || inNotesDir(root, filepath.Dir(path)) {
			writeBlocked = true
			break
		}
	}
	return TraceNotesStore{
		path:         filepath.Join(dir, filepath.Base(path)),
		empty:        NotesDocument{Schema: traceNotesSchema, Tool: trace.Header.Tool, SessionID: id, Notes: []TraceNote{}},
		writeBlocked: writeBlocked,
	}, nil
}

func defaultTraceNotesDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		dir, err := os.UserConfigDir()
		return filepath.Join(dir, "recap", "notes"), err
	case "darwin":
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "Application Support", "recap", "notes"), err
	default:
		if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
			return filepath.Join(data, "recap", "notes"), nil
		}
		home, err := os.UserHomeDir()
		return filepath.Join(home, ".local", "share", "recap", "notes"), err
	}
}

func inNotesDir(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Resolve existing ancestors, while allowing new subdirectories in an override.
func canonicalNotesDir(path string) (string, error) {
	dir, err := filepath.EvalSymlinks(path)
	if err == nil {
		return dir, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
		return "", err
	}
	parent, err := canonicalNotesDir(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

func (s TraceNotesStore) Read() (NotesDocument, error) {
	info, err := os.Lstat(s.path)
	if os.IsNotExist(err) {
		return s.empty, nil
	}
	if err != nil {
		return NotesDocument{}, err
	}
	if !info.Mode().IsRegular() {
		return NotesDocument{}, fmt.Errorf("notes file %q must be a regular file", s.path)
	}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s.empty, nil
	}
	if err != nil {
		return NotesDocument{}, err
	}
	var doc NotesDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return NotesDocument{}, fmt.Errorf("read notes file %q: %w", s.path, err)
	}
	if doc.Schema != traceNotesSchema {
		return NotesDocument{}, fmt.Errorf("notes file %q has unsupported schema %d", s.path, doc.Schema)
	}
	if doc.Tool != s.empty.Tool || doc.SessionID != s.empty.SessionID {
		return NotesDocument{}, fmt.Errorf("notes file %q belongs to a different session", s.path)
	}
	if doc.Notes == nil {
		return NotesDocument{}, fmt.Errorf("notes file %q must contain a notes array", s.path)
	}
	if err := checkStoredNotes(doc.Notes); err != nil {
		return NotesDocument{}, fmt.Errorf("read notes file %q: %v", s.path, err)
	}
	return doc, nil
}

func checkStoredNotes(notes []TraceNote) error {
	ids := make(map[string]bool, len(notes))
	for _, n := range notes {
		if n.ID == "" || ids[n.ID] || !n.Anchor.valid() || n.CreatedAt.IsZero() || n.UpdatedAt.IsZero() {
			return errors.New("contains an invalid or duplicate note")
		}
		if err := applyNoteChanges(&n, Trace{}, TraceNoteChanges{}); err != nil {
			return err
		}
		ids[n.ID] = true
	}
	return nil
}

var errNotesUnchanged = errors.New("notes unchanged")

// Import merges notes from another file in the notes file format, such as one
// downloaded from a static trace page. Notes whose ID is already saved are
// skipped. A note without an author gets the default author that Add uses.
func (s TraceNotesStore) Import(revision uint64, data []byte) (doc NotesDocument, added, skipped int, err error) {
	var in NotesDocument
	if err := json.Unmarshal(data, &in); err != nil {
		return NotesDocument{}, 0, 0, fmt.Errorf("%w: the import is not a notes file: %v", ErrNoteInput, err)
	}
	if in.Schema != traceNotesSchema {
		return NotesDocument{}, 0, 0, fmt.Errorf("%w: the import has unsupported schema %d", ErrNoteInput, in.Schema)
	}
	// A static page cannot know the hashed ID used for a transcript without one, so it may leave session_id empty.
	if in.Tool != s.empty.Tool || (in.SessionID != "" && in.SessionID != s.empty.SessionID) {
		return NotesDocument{}, 0, 0, fmt.Errorf("%w: the import belongs to a different session", ErrNoteInput)
	}
	if in.Notes == nil {
		return NotesDocument{}, 0, 0, fmt.Errorf("%w: the import must contain a notes array", ErrNoteInput)
	}
	var author string
	for i := range in.Notes {
		if strings.TrimSpace(in.Notes[i].Author) == "" {
			if author == "" {
				author = noteAuthor()
			}
			in.Notes[i].Author = author
		}
	}
	if err := checkStoredNotes(in.Notes); err != nil {
		return NotesDocument{}, 0, 0, fmt.Errorf("%w: the import %v", ErrNoteInput, err)
	}
	doc, err = s.update(revision, func(notes []TraceNote) ([]TraceNote, error) {
		saved := make(map[string]bool, len(notes))
		for _, n := range notes {
			saved[n.ID] = true
		}
		for _, n := range in.Notes {
			if saved[n.ID] {
				skipped++
				continue
			}
			notes = append(notes, n)
			added++
		}
		if added == 0 {
			return nil, errNotesUnchanged
		}
		return notes, nil
	})
	return doc, added, skipped, err
}

func (s TraceNotesStore) Add(revision uint64, trace Trace, change TraceNoteChanges) (NotesDocument, string, error) {
	if change.Anchor == nil {
		return NotesDocument{}, "", fmt.Errorf("%w: anchor is required", ErrNoteInput)
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return NotesDocument{}, "", err
	}
	now := time.Now().UTC()
	note := TraceNote{ID: "n" + hex.EncodeToString(random[:]), CreatedAt: now, UpdatedAt: now}
	if change.Author == nil {
		note.Author = noteAuthor()
	}
	if err := applyNoteChanges(&note, trace, change); err != nil {
		return NotesDocument{}, "", err
	}
	doc, err := s.update(revision, func(notes []TraceNote) ([]TraceNote, error) {
		return append(notes, note), nil
	})
	return doc, note.ID, err
}

func (s TraceNotesStore) Edit(revision uint64, trace Trace, id string, change TraceNoteChanges) (NotesDocument, error) {
	if change == (TraceNoteChanges{}) {
		return NotesDocument{}, fmt.Errorf("%w: supply at least one field to edit", ErrNoteInput)
	}
	return s.update(revision, func(notes []TraceNote) ([]TraceNote, error) {
		for i, note := range notes {
			if note.ID == id {
				if err := applyNoteChanges(&note, trace, change); err != nil {
					return nil, err
				}
				note.UpdatedAt = time.Now().UTC()
				notes[i] = note
				return notes, nil
			}
		}
		return nil, fmt.Errorf("%w: %q", ErrNoteNotFound, id)
	})
}

func (s TraceNotesStore) Remove(revision uint64, id string) (NotesDocument, error) {
	return s.update(revision, func(notes []TraceNote) ([]TraceNote, error) {
		for i, note := range notes {
			if note.ID == id {
				return slices.Delete(notes, i, i+1), nil
			}
		}
		return nil, fmt.Errorf("%w: %q", ErrNoteNotFound, id)
	})
}

func (s TraceNotesStore) update(revision uint64, change func([]TraceNote) ([]TraceNote, error)) (NotesDocument, error) {
	if s.writeBlocked {
		return NotesDocument{}, fmt.Errorf("%w: notes must be stored outside the transcript directory and agent data directories", ErrNoteInput)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return NotesDocument{}, err
	}
	lock := s.path + ".lock"
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.Mkdir(lock, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return NotesDocument{}, err
		}
		if time.Now().After(deadline) {
			return NotesDocument{}, fmt.Errorf("%w: %q", ErrNoteBusy, lock)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer os.Remove(lock)

	current, err := s.Read()
	if err != nil {
		return NotesDocument{}, err
	}
	if current.Revision != revision {
		return current, fmt.Errorf("%w: expected %d, current %d. List notes and retry", ErrNoteRevision, revision, current.Revision)
	}
	// Keep revisions exactly representable in JavaScript.
	if current.Revision >= 1<<53-1 {
		return current, fmt.Errorf("notes revision is exhausted")
	}
	current.Notes, err = change(current.Notes)
	if errors.Is(err, errNotesUnchanged) {
		return s.Read()
	}
	if err != nil {
		return NotesDocument{}, err
	}
	current.Revision++
	if err := s.write(current); err != nil {
		return NotesDocument{}, err
	}
	return current, nil
}

func (s TraceNotesStore) write(doc NotesDocument) error {
	f, err := os.CreateTemp(filepath.Dir(s.path), ".recap-notes-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(doc)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.path)
}
