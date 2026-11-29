package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/madebywelch/recap/engine"
)

func serveTrace(stdout io.Writer, port int, clock engine.TraceClock, trace engine.Trace, store engine.TraceNotesStore) error {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	handler := traceNotesServer{
		host: listener.Addr().String(), prefix: "/" + hex.EncodeToString(token[:]),
		clock: clock, trace: trace, store: store,
	}
	server := &http.Server{
		Handler: handler, DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if _, err := fmt.Fprintln(stdout, "http://"+handler.host+handler.prefix+"/"); err != nil {
		return err
	}
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			server.Close()
			return err
		}
		if err := <-result; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

type traceNotesServer struct {
	host, prefix string
	clock        engine.TraceClock
	trace        engine.Trace
	store        engine.TraceNotesStore
}

type traceAPIError struct {
	Code     string  `json:"error"`
	Message  string  `json:"message"`
	Revision *uint64 `json:"revision,omitempty"`
}

func (s traceNotesServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	origins := r.Header.Values("Origin")
	if r.Host != s.host || (len(origins) != 0 && (len(origins) != 1 || origins[0] != "http://"+s.host)) {
		writeTraceAPIError(w, http.StatusForbidden, "forbidden", "request Host and Origin must match the server address")
		return
	}
	path := r.URL.EscapedPath()
	apiPath := s.prefix + "/api/notes"
	switch {
	case path == s.prefix+"/":
		if r.Method != http.MethodGet {
			traceMethodNotAllowed(w, "GET")
			return
		}
		doc, err := s.store.Read()
		if err != nil {
			writeTraceNoteError(w, doc, err)
			return
		}
		trace := s.trace
		trace.Notes = trace.ResolveNotes(doc.Notes)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.clock.WriteNotesHTML(w, trace, &engine.TraceNotesPage{URL: apiPath, Revision: doc.Revision}); err != nil {
			writeTraceNoteError(w, doc, err)
		}
	case path == apiPath:
		switch r.Method {
		case http.MethodGet:
			doc, err := s.store.Read()
			if err != nil {
				writeTraceNoteError(w, doc, err)
				return
			}
			writeTraceAPIJSON(w, http.StatusOK, doc.Resolve(s.trace))
		case http.MethodPost:
			s.mutate(w, r, "")
		default:
			traceMethodNotAllowed(w, "GET, POST")
		}
	default:
		if strings.HasPrefix(path, apiPath+"/") {
			// Decode only the item segment. The token and route must match literally.
			id := strings.TrimPrefix(r.URL.Path, apiPath+"/")
			if id != "" && !strings.Contains(id, "/") {
				if r.Method != http.MethodPatch && r.Method != http.MethodDelete {
					traceMethodNotAllowed(w, "PATCH, DELETE")
					return
				}
				s.mutate(w, r, id)
				return
			}
		}
		writeTraceAPIError(w, http.StatusNotFound, "not_found", "route not found")
	}
}

func (s traceNotesServer) mutate(w http.ResponseWriter, r *http.Request, id string) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeTraceAPIError(w, http.StatusUnsupportedMediaType, "content_type", "send application/json")
		return
	}
	const maxNoteRequest = 1 << 20
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxNoteRequest))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeTraceAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "request body exceeds 1 MiB")
		return
	}
	if err != nil || !utf8.Valid(data) {
		writeTraceAPIError(w, http.StatusBadRequest, "invalid_json", "send a UTF-8 JSON body")
		return
	}
	var input struct {
		Revision *uint64 `json:"revision"`
		engine.TraceNoteChanges
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeTraceAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeTraceAPIError(w, http.StatusBadRequest, "invalid_json", "send exactly one JSON object")
		return
	}
	if input.Revision == nil {
		writeTraceAPIError(w, http.StatusBadRequest, "invalid_note", "revision is required")
		return
	}
	var doc engine.NotesDocument
	status := http.StatusOK
	switch r.Method {
	case http.MethodPost:
		doc, _, err = s.store.Add(*input.Revision, s.trace, input.TraceNoteChanges)
		status = http.StatusCreated
	case http.MethodPatch:
		doc, err = s.store.Edit(*input.Revision, s.trace, id, input.TraceNoteChanges)
	case http.MethodDelete:
		if input.TraceNoteChanges != (engine.TraceNoteChanges{}) {
			writeTraceAPIError(w, http.StatusBadRequest, "invalid_note", "DELETE accepts only revision")
			return
		}
		doc, err = s.store.Remove(*input.Revision, id)
	}
	if err != nil {
		writeTraceNoteError(w, doc, err)
		return
	}
	writeTraceAPIJSON(w, status, doc.Resolve(s.trace))
}

func traceMethodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeTraceAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
}

func writeTraceNoteError(w http.ResponseWriter, doc engine.NotesDocument, err error) {
	switch {
	case errors.Is(err, engine.ErrNoteInput):
		writeTraceAPIError(w, http.StatusBadRequest, "invalid_note", err.Error())
	case errors.Is(err, engine.ErrNoteNotFound):
		writeTraceAPIError(w, http.StatusNotFound, "note_not_found", err.Error())
	case errors.Is(err, engine.ErrNoteRevision):
		writeTraceAPIJSON(w, http.StatusConflict, traceAPIError{"stale_revision", err.Error(), &doc.Revision})
	case errors.Is(err, engine.ErrNoteBusy):
		writeTraceAPIError(w, http.StatusServiceUnavailable, "notes_busy", err.Error())
	default:
		writeTraceAPIError(w, http.StatusInternalServerError, "notes_error", err.Error())
	}
}

func writeTraceAPIError(w http.ResponseWriter, status int, code, message string) {
	writeTraceAPIJSON(w, status, traceAPIError{Code: code, Message: message})
}

func writeTraceAPIJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
