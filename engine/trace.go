package engine

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Trace is the versioned timeline of one transcript. See docs/trace-json.md.
type Trace struct {
	Schema    int                 `json:"schema"`
	Header    TraceHeader         `json:"header"`
	Events    []TraceEvent        `json:"events"`
	Notes     []ResolvedTraceNote `json:"notes,omitempty"`
	sessionID string
}

type TraceHeader struct {
	Tool           string                                 `json:"tool"`
	SessionID      string                                 `json:"session_id,omitempty"`
	ProjectHash    string                                 `json:"project_hash,omitempty"`
	Models         []string                               `json:"models"`
	Cwd            string                                 `json:"cwd,omitempty"`
	Start          *time.Time                             `json:"start"`
	DurationMS     *int64                                 `json:"duration_ms"`
	Prompts        int                                    `json:"prompts"`
	Responses      int                                    `json:"responses"`
	CommandsRun    int                                    `json:"commands_run"`
	CommandsFailed int                                    `json:"commands_failed"`
	ScratchFiles   int                                    `json:"scratch_files"`
	Commits        int                                    `json:"commits"`
	Time           TraceWallTime                          `json:"time"`
	Turns          int                                    `json:"turns"`
	ToolCalls      map[string]int                         `json:"tool_calls"`
	FilesWritten   int                                    `json:"files_written"`
	PossibleFiles  int                                    `json:"possible_files"`
	Cost           *TraceCostSummary                      `json:"cost,omitempty"`
	ReportedCost   *TraceReportedCost                     `json:"reported_cost,omitempty"`
	CacheRebuilds  *TraceCacheRebuilds                    `json:"cache_rebuilds,omitempty"`
	Tokens         TraceTokens                            `json:"tokens"`
	MalformedLines int                                    `json:"malformed_lines"`
	Redacted       bool                                   `json:"redacted"`
	RecordSubtypes map[string]map[string]TraceRecordCount `json:"record_subtypes,omitempty"`
	Records        map[string]TraceRecordCount            `json:"records"`
	RunSettings    TraceSettings                          `json:"run_settings,omitempty"`
	BlankLines     int                                    `json:"blank_lines,omitempty"`
	ImagesOmitted  bool                                   `json:"-"`
}

// TraceRecordCount classifies each transcript record once.
type TraceRecordCount struct {
	Reason   string `json:"reason,omitempty"`
	Shown    int    `json:"shown"`
	Folded   int    `json:"folded"`
	NotShown int    `json:"not_shown"`
}

type traceRecord struct {
	kind    string
	subtype string
	folded  bool
	shown   bool
}

type TraceEvent struct {
	ID                 string                   `json:"id"`
	Source             TraceSource              `json:"source"`
	Kind               string                   `json:"kind"`
	Timestamp          *time.Time               `json:"timestamp"`
	OffsetMS           *int64                   `json:"offset_ms"`
	Agent              string                   `json:"agent"`
	RecordType         string                   `json:"record_type"`
	Summary            string                   `json:"summary"`
	Text               string                   `json:"text,omitempty"`
	Group              string                   `json:"group,omitempty"`
	ContextRendered    bool                     `json:"context_rendered,omitempty"`
	ContextLabel       string                   `json:"context_label,omitempty"`
	Injected           bool                     `json:"injected,omitempty"`
	Model              string                   `json:"model,omitempty"`
	Thinking           string                   `json:"thinking,omitempty"`
	Cost               *TraceCost               `json:"cost,omitempty"`
	CostUnavailable    string                   `json:"cost_unavailable,omitempty"`
	CarriedCost        *TraceCarriedCost        `json:"carried_cost,omitempty"`
	Usage              *TraceTokens             `json:"usage,omitempty"`
	Setup              bool                     `json:"setup,omitempty"`
	QueueWaitMS        *int64                   `json:"queue_wait_ms,omitempty"`
	ReportedAt         *time.Time               `json:"reported_at,omitempty"`
	WaitMS             *int64                   `json:"wait_ms,omitempty"`
	Commit             *TraceCommit             `json:"commit,omitempty"`
	FoldedSources      []TraceEventSource       `json:"folded_sources,omitempty"`
	ResponseEvent      string                   `json:"response_event,omitempty"`
	Settings           TraceSettings            `json:"settings,omitempty"`
	StopReason         string                   `json:"stop_reason,omitempty"`
	StopLabel          string                   `json:"stop_label,omitempty"`
	TurnID             string                   `json:"turn_id,omitempty"`
	RootTurnID         string                   `json:"root_turn_id,omitempty"`
	Turn               *TraceTurn               `json:"turn,omitempty"`
	ModelContextWindow *int64                   `json:"model_context_window,omitempty"`
	Quota              json.RawMessage          `json:"quota,omitempty"`
	PermissionDecision *TracePermissionDecision `json:"permission_decision,omitempty"`
	ToolInputStreamMS  *int64                   `json:"tool_input_stream_ms,omitempty"`
	ThinkingDurationMS *int64                   `json:"thinking_duration_ms,omitempty"`
	Tokens             *TraceTokens             `json:"tokens,omitempty"`
	Call               *TraceCall               `json:"call,omitempty"`
	Images             []TraceImage             `json:"images,omitempty"`
	Write              *TraceWrite              `json:"write,omitempty"`
	CacheRebuild       *TraceCacheRebuild       `json:"cache_rebuild,omitempty"`
	brief              string
}

// TraceSource identifies a part of the original record independently of export order.
type TraceSource struct {
	Line        int    `json:"line"`
	Part        string `json:"part"`
	RecordID    string `json:"record_id,omitempty"`
	ItemID      string `json:"item_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

func traceFingerprint(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:16])
}

type TraceEventSource struct {
	Source TraceSource `json:"source"`
	Kind   string      `json:"kind"`
}

type TraceTokens struct {
	FreshInput      *int64 `json:"fresh_input,omitempty"`
	CachedInput     *int64 `json:"cached_input,omitempty"`
	Input           *int64 `json:"input,omitempty"`
	Output          *int64 `json:"output,omitempty"`
	Cached          *int64 `json:"cached,omitempty"`
	CacheWrite      *int64 `json:"cache_write,omitempty"`
	CacheWriteShort *int64 `json:"cache_write_short,omitempty"`
	CacheWriteLong  *int64 `json:"cache_write_long,omitempty"`
	Reasoning       *int64 `json:"reasoning,omitempty"`
	Tool            *int64 `json:"tool,omitempty"`
	Total           *int64 `json:"total,omitempty"`
}

type TraceCall struct {
	ParentEvent          string                   `json:"parent_event,omitempty"`
	Children             []string                 `json:"children,omitempty"`
	Checks               []string                 `json:"checks,omitempty"`
	Background           bool                     `json:"background,omitempty"`
	EndedAt              *time.Time               `json:"ended_at,omitempty"`
	Command              string                   `json:"command,omitempty"`
	SavedInputs          []string                 `json:"saved_inputs,omitempty"`
	OutputTruncated      bool                     `json:"output_truncated"`
	OriginalOutputTokens *int64                   `json:"original_output_tokens,omitempty"`
	OriginalOutputLines  *int64                   `json:"original_output_lines,omitempty"`
	ID                   string                   `json:"id,omitempty"`
	Name                 string                   `json:"name"`
	Input                string                   `json:"input"`
	Output               *string                  `json:"output,omitempty"`
	SourceStatus         string                   `json:"source_status,omitempty"`
	Status               string                   `json:"status,omitempty"`
	ExitCode             *int64                   `json:"exit_code"`
	Error                *bool                    `json:"error"`
	ResultAt             *time.Time               `json:"result_at,omitempty"`
	DurationMS           *int64                   `json:"duration_ms,omitempty"`
	PermissionDecision   *TracePermissionDecision `json:"permission_decision,omitempty"`
	Sandboxed            *bool                    `json:"sandboxed,omitempty"`
	PermissionMode       string                   `json:"permission_mode,omitempty"`
	MoreFiles            *int64                   `json:"more_files,omitempty"`
}

type TraceWrite struct {
	Scope        string   `json:"scope"`
	Cause        string   `json:"cause"`
	SeenInGit    []string `json:"seen_in_git,omitempty"`
	Path         string   `json:"path,omitempty"`
	FromPath     string   `json:"from_path,omitempty"`
	CallID       string   `json:"call_id,omitempty"`
	CallEvent    string   `json:"call_event,omitempty"`
	Tool         string   `json:"tool"`
	Certainty    string   `json:"certainty"`
	Operation    string   `json:"operation,omitempty"`
	Content      string   `json:"content,omitempty"`
	Diff         string   `json:"diff,omitempty"`
	LinesAdded   *int64   `json:"lines_added"`
	LinesRemoved *int64   `json:"lines_removed"`
	original     string
}

type traceEntry struct {
	TraceEvent
	parent           *traceEntry
	children         []*traceEntry
	checks           []*traceEntry
	gitEvidence      []*traceEntry
	processID        string
	runtimeCallID    string
	savedInputIDs    []string
	savedInputs      []string
	queueOperation   string
	itemStarted      *time.Time
	itemCompleted    *time.Time
	order            int
	anchor           time.Time
	cwd              string
	sourceCall       *traceEntry
	usageKey         string
	responseKey      string
	responseID       string
	nativeID         string
	requestRef       string
	capacityRecorded bool
	modelRecorded    bool
	bashEdits        *claudeBashEditDiff
	response         *traceEntry
	responseStart    *traceEntry
	responseEnd      *traceEntry
	resultOrder      int
	resultBytes      int
	billing          traceBilling
	requestStart     *time.Time
}

type traceCompletion struct {
	result     traceResult
	writes     []TraceWrite
	lineCounts func(*TraceWrite)
}

type traceResult struct {
	event        traceEntry
	call         *traceEntry
	id           string
	output       string
	images       []TraceImage
	exitCode     *int64
	failed       *bool
	unknownStart bool
}

type traceBuilder struct {
	Trace
	entries          []*traceEntry
	results          []traceResult
	writes           map[*traceEntry][]TraceWrite
	usage            map[string]*traceEntry
	model            string
	cwd              string
	rootThread       string
	agentByRecord    map[string]string
	completions      map[string]traceCompletion
	start, end, last time.Time
	hasSessionStart  bool
	responses        map[string]map[string]*traceEntry
	settings         map[string]TraceSettings
	requests         []*traceRequest
	requestsByID     map[string]*traceRequest
	capacities       map[string]*int64
	quota            map[string]json.RawMessage
	records          map[int]traceRecord
	recordNames      map[string]bool
	codexItemTimes   map[string]traceItemTime
	imageResults     map[string]string
	imageNotes       map[string][]traceImageNote
}

func traceNumber(n int64) *int64 { return &n }
func traceBool(b bool) *bool     { return &b }

func traceTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

func (b *traceBuilder) observe(t *time.Time) {
	if t == nil {
		return
	}
	if b.start.IsZero() || t.Before(b.start) {
		b.start = *t
	}
	if t.After(b.end) {
		b.end = *t
	}
}

func (b *traceBuilder) emit(event traceEntry) *traceEntry {
	b.observe(event.Timestamp)
	b.entries = append(b.entries, &event)
	return &event
}

func (b *traceBuilder) tokenEvent(event traceEntry, key string, tokens TraceTokens) *traceEntry {
	if tokens == (TraceTokens{}) {
		return nil
	}
	event.Kind, event.Tokens = "usage", &tokens
	event.Settings, event.StopReason = nil, ""
	event.ThinkingDurationMS, event.ToolInputStreamMS = nil, nil
	event.Source.Part = "usage"
	if key != "" {
		if earlier := b.usage[key]; earlier != nil {
			earlier.Tokens = &tokens
			earlier.billing = event.billing.withFallback(earlier.billing)
			b.foldRecord(event.Source.Line)
			if event.capacityRecorded || earlier.ModelContextWindow == nil {
				earlier.ModelContextWindow = event.ModelContextWindow
				earlier.capacityRecorded = event.capacityRecorded
			}
			return earlier
		}
		b.usage[key] = b.emit(event)
		return b.usage[key]
	}
	return b.emit(event)
}

func (t *TraceTokens) add(other TraceTokens) {
	for _, pair := range []struct {
		total **int64
		next  *int64
	}{
		{&t.Input, other.Input}, {&t.Output, other.Output}, {&t.Cached, other.Cached},
		{&t.CacheWrite, other.CacheWrite}, {&t.CacheWriteShort, other.CacheWriteShort}, {&t.CacheWriteLong, other.CacheWriteLong}, {&t.Reasoning, other.Reasoning}, {&t.Tool, other.Tool}, {&t.Total, other.Total},
	} {
		if pair.next == nil {
			continue
		}
		n := *pair.next
		if *pair.total != nil {
			n += **pair.total
		}
		*pair.total = &n
	}
}

// ParseTrace detects the source by record shape and normalizes one transcript.
func ParseTrace(r io.Reader, noRedact bool) (Trace, error) {
	return ParseTraceWithPrices(r, noRedact, "")
}

// ParseTraceWithPrices uses the given price list file, or the embedded list when empty.
func ParseTraceWithPrices(r io.Reader, noRedact bool, pricePath string) (Trace, error) {
	prices, err := loadTracePrices(pricePath)
	if err != nil {
		return Trace{}, err
	}
	b := traceBuilder{
		Trace: Trace{Schema: 1, Header: TraceHeader{
			Redacted: !noRedact, Models: []string{}, ToolCalls: make(map[string]int), Records: make(map[string]TraceRecordCount),
			RunSettings: TraceSettings{},
		}, Events: []TraceEvent{}},
		records: make(map[int]traceRecord), codexItemTimes: make(map[string]traceItemTime), recordNames: make(map[string]bool),
		settings: make(map[string]TraceSettings), requestsByID: make(map[string]*traceRequest),
		capacities: make(map[string]*int64), quota: make(map[string]json.RawMessage),
		writes: make(map[*traceEntry][]TraceWrite), usage: make(map[string]*traceEntry),
		agentByRecord: make(map[string]string), responses: make(map[string]map[string]*traceEntry), completions: make(map[string]traceCompletion),
		imageResults: make(map[string]string), imageNotes: make(map[string][]traceImageNote),
	}
	header, rest := probeGemini(r)
	if header.firstLine != 0 {
		session, err := readGeminiSession(header, rest)
		if err != nil {
			return Trace{}, err
		}
		if file, ok := r.(*os.File); ok {
			b.Header.Cwd = geminiProjectDir(file.Name())
		}
		b.gemini(session, header.geminiMetadata)
		return b.finish(prices), nil
	}
	reader := bufio.NewReader(rest)
	var pending []traceLine
	for order := 1; ; order++ {
		raw, err := reader.ReadBytes('\n')
		hasLine := len(raw) != 0
		if raw = bytes.TrimSpace(raw); len(raw) != 0 {
			var line traceLine
			line.unreadable = json.Unmarshal(raw, &line) != nil
			if line.Type == "" {
				b.Header.MalformedLines++
			} else {
				line.fingerprint = traceFingerprint(raw)
				if line.Type == "cost-state" {
					line.raw = append([]byte(nil), raw...)
				}
				if b.Header.Tool != "" {
					b.parseLine(line, order)
				} else {
					line.order = order
					pending = append(pending, line)
					b.Header.Tool = line.source()
					if b.Header.Tool != "" {
						for _, saved := range pending {
							b.parseLine(saved, saved.order)
						}
						pending = nil
					}
				}
			}
		}
		if len(raw) == 0 && hasLine {
			b.Header.BlankLines++
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return Trace{}, err
		}
	}
	if b.Header.Tool == "" {
		return Trace{}, fmt.Errorf("unrecognized transcript format (expected Claude Code, Codex or Gemini CLI)")
	}
	return b.finish(prices), nil
}

type traceLine struct {
	traceBilling
	unreadable         bool
	raw                []byte
	order              int
	fingerprint        string
	Type               string          `json:"type"`
	Timestamp          string          `json:"timestamp"`
	Payload            json.RawMessage `json:"payload"`
	Message            json.RawMessage `json:"message"`
	Cwd                string          `json:"cwd"`
	SessionID          string          `json:"sessionId"`
	UUID               string          `json:"uuid"`
	ParentUUID         string          `json:"parentUuid"`
	Subtype            string          `json:"subtype"`
	Sidechain          bool            `json:"isSidechain"`
	Meta               bool            `json:"isMeta"`
	CompactSummary     bool            `json:"isCompactSummary"`
	UserType           string          `json:"userType"`
	AgentID            string          `json:"agentId"`
	ThreadID           string          `json:"thread_id"`
	Content            json.RawMessage `json:"content"`
	ToolUseResult      json.RawMessage `json:"toolUseResult"`
	Summary            string          `json:"summary"`
	ThinkingDurationMS *int64          `json:"thinkingDurationMs"`
	ToolInputStreamMS  *int64          `json:"toolInputStreamMs"`
	ID                 string          `json:"id"`
	GitBranch          string          `json:"gitBranch"`
	Version            string          `json:"version"`
	Effort             string          `json:"effort"`
	PerTurnEffort      string          `json:"perTurnEffort"`
	RequestedModel     string          `json:"requestedModel"`
	PermissionMode     string          `json:"permissionMode"`
	Sandboxed          *bool           `json:"sandboxed"`
	PermissionDecision *struct {
		Decision   string `json:"decision"`
		Source     string `json:"source"`
		ReasonType string `json:"reasonType"`
	} `json:"permissionDecision"`
	SourceToolUseID string                `json:"sourceToolUseID"`
	RequestRef      string                `json:"requestRef"`
	Params          claudeRequestSettings `json:"params"`
	Thread          struct {
		Type string `json:"type"`
	} `json:"thread"`
	Attachment json.RawMessage `json:"attachment"`
	Rendered   []struct {
		Content string `json:"content"`
	} `json:"rendered"`
	Operation string `json:"operation"`
	RequestID string `json:"requestId"`
}

func (l traceLine) source() string {
	switch l.Type {
	case "session_meta", "turn_context", "response_item", "event_msg", "token_usage_record", "compacted":
		if len(l.Payload) > 0 {
			return "codex"
		}
	case "user", "assistant":
		var msg struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(l.Message, &msg) == nil && msg.Role == l.Type {
			return "claude"
		}
	}
	if l.SessionID != "" || l.Sidechain {
		return "claude"
	}
	return ""
}

func (b *traceBuilder) parseLine(line traceLine, order int) {
	b.records[order] = traceRecord{kind: line.Type}
	b.recordNames[line.Type] = true
	if line.Subtype != "" {
		b.recordNames[line.Subtype] = true
	}
	t := traceTime(line.Timestamp)
	b.observe(t)
	if t != nil {
		b.last = *t
	}
	event := traceEntry{
		TraceEvent: TraceEvent{Timestamp: t, RecordType: line.Type, Agent: "main",
			Source: TraceSource{Line: order, Part: "record", RecordID: redact(line.UUID), Fingerprint: line.fingerprint}},
		order: order, anchor: b.last,
	}
	if line.unreadable {
		event.Kind, event.Text = "other", "Recorded fields were in an unsupported format."
		b.emit(event)
	} else if b.Header.Tool == "claude" {
		b.claude(line, event)
	} else {
		b.codex(line, event)
	}
}

func (b *traceBuilder) foldRecord(line int) {
	record := b.records[line]
	record.folded = true
	b.records[line] = record
}

func (b *traceBuilder) finish(prices tracePriceList) Trace {
	b.pairTools()
	if b.Header.Tool == "codex" {
		b.linkCodexTools()
	}
	if b.Header.Tool == "claude" {
		b.foldClaudeBookkeeping()
	}
	b.attachGitEvidence()
	if b.Header.Tool == "claude" {
		b.attachClaudeResponses()
	}
	if !b.hasSessionStart {
		var start *time.Time
		if !b.start.IsZero() {
			start = &b.start
		}
		b.emit(traceEntry{TraceEvent: TraceEvent{
			Kind: "session_start", Timestamp: start, RecordType: "inferred", Agent: "main",
			Source: TraceSource{Part: "inferred_start"},
		}, anchor: b.start})
	}
	entries := b.entries[:0]
	for _, event := range b.entries {
		response := b.responses[event.Agent][event.usageKey]
		if event.Kind != "usage" || event.RecordType != "event_msg.token_count" || response == nil {
			entries = append(entries, event)
		} else {
			b.foldRecord(event.Source.Line)
			if event.capacityRecorded || response.ModelContextWindow == nil {
				response.ModelContextWindow = event.ModelContextWindow
			}
		}
	}
	b.entries = entries
	b.attachUsage()
	b.measureTraceTime()
	sort.SliceStable(b.entries, func(i, j int) bool {
		a, c := b.entries[i], b.entries[j]
		if !a.anchor.Equal(c.anchor) {
			return a.anchor.Before(c.anchor)
		}
		// A Claude usage record may be moved to the response timestamp.
		if a.ReportedAt != nil || c.ReportedAt != nil {
			if (a.ReportedAt != nil) != (c.ReportedAt != nil) {
				return c.ReportedAt != nil
			}
		}
		return a.order < c.order
	})
	if !b.start.IsZero() {
		b.Header.Start = &b.start
		b.Header.DurationMS = traceNumber(b.end.Sub(b.start).Milliseconds())
	}
	files, possible, scratch, models := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, e := range b.entries {
		e.ID = fmt.Sprintf("e%d", i+1)
	}
	groupTraceContext(b.entries)
	groupTraceGitWrites(b.entries)
	for _, e := range b.entries {
		if e.Timestamp != nil {
			e.OffsetMS = traceNumber(e.Timestamp.Sub(b.start).Milliseconds())
		}
		if e.response != nil {
			e.ResponseEvent = e.response.ID
		}
		if e.sourceCall != nil {
			if e.Write != nil {
				e.Write.CallEvent = e.sourceCall.ID
			}
			if e.Commit != nil {
				e.Commit.CallEvent = e.sourceCall.ID
			}
			if e.response == nil && e.sourceCall.response != nil {
				e.ResponseEvent = e.sourceCall.response.ID
			}
		}
		if c := e.Call; c != nil {
			if e.parent != nil {
				c.ParentEvent = e.parent.ID
			}
			for _, child := range e.children {
				c.Children = append(c.Children, child.ID)
			}
			for _, command := range e.checks {
				c.Checks = append(c.Checks, command.ID)
			}
		}
		if e.Write != nil {
			for _, evidence := range e.gitEvidence {
				e.Write.SeenInGit = append(e.Write.SeenInGit, evidence.ID)
			}
		}
		if e.Kind == "session_start" {
			e.Settings = b.Header.RunSettings
		}
		e.StopLabel = traceStopLabel(e.StopReason)
		if e.Kind == "turn_end" {
			e.StopLabel = traceTurnLabel(e.TraceEvent)
		}
		b.redactEvent(&e.TraceEvent)
		if e.Model != "" && !models[e.Model] {
			b.Header.Models = append(b.Header.Models, e.Model)
			models[e.Model] = true
		}
		switch e.Kind {
		case "input":
			if !e.Injected && e.Agent == "main" {
				b.Header.Turns++
				b.Header.Prompts++
			}
		case "tool":
			if e.processID == "" && e.RecordType != "event_msg.item_completed" {
				b.Header.ToolCalls[e.Call.Name]++
			}
			if e.Call.Command != "" {
				b.Header.CommandsRun++
				if e.Call.Status == "failed" {
					b.Header.CommandsFailed++
				}
			}
		case "write":
			switch e.Write.Scope {
			case "scratch":
				scratch[traceAbsolutePath(e.cwd, e.Write.Path)] = true
			case "project":
				key := traceRelativePath(b.Header.Cwd, traceAbsolutePath(e.cwd, e.Write.Path))
				if e.Write.Certainty == "possible" && len(e.Write.SeenInGit) == 0 {
					possible[key] = true
				} else {
					files[key] = true
				}
			}
		case "commit":
			b.Header.Commits++
		case "usage":
			b.Header.Tokens.add(*e.Tokens)
		}
		cwd := b.Header.Cwd
		e.brief = traceCallBrief(e.TraceEvent, e.Summary, func(file string) string { return traceRelativePath(cwd, file) })
		e.Summary = traceSummary(e.TraceEvent)
		if b.recordNames[e.Summary] || e.Summary == e.RecordType {
			e.Summary = traceKindSummary(e.Kind) + " · " + e.Summary
		}
		if record, ok := b.records[e.Source.Line]; ok && e.Kind != "write" {
			record.shown = true
			b.records[e.Source.Line] = record
		}
		b.Events = append(b.Events, e.TraceEvent)
	}
	countRecord := func(counts map[string]TraceRecordCount, kind string, record traceRecord) {
		label := kind
		if b.Header.Redacted {
			label = redact(label)
		}
		count := counts[label]
		switch {
		case record.shown:
			count.Shown++
		case record.folded:
			count.Folded++
		default:
			count.NotShown++
			count.Reason = traceRecordReason(kind)
		}
		counts[label] = count
	}
	for _, record := range b.records {
		countRecord(b.Header.Records, record.kind, record)
		if record.subtype != "" {
			if b.Header.RecordSubtypes == nil {
				b.Header.RecordSubtypes = map[string]map[string]TraceRecordCount{}
			}
			if b.Header.RecordSubtypes[record.kind] == nil {
				b.Header.RecordSubtypes[record.kind] = map[string]TraceRecordCount{}
			}
			countRecord(b.Header.RecordSubtypes[record.kind], record.subtype, record)
		}
	}

	for file := range files {
		delete(possible, file)
	}
	b.Header.FilesWritten, b.Header.PossibleFiles, b.Header.ScratchFiles = len(files), len(possible), len(scratch)
	b.Header.Tokens = b.Header.Tokens.comparable(b.Header.Tool)
	b.sessionID = b.Header.SessionID
	if b.Header.Redacted {
		b.Header.Cwd, b.Header.SessionID = redact(b.Header.Cwd), redact(b.Header.SessionID)
	}
	b.priceResponses(prices)
	b.findCacheRebuilds(prices)
	return b.Trace
}

func (b *traceBuilder) pairTools() {
	type callKey struct{ agent, id string }
	calls := make(map[callKey]*traceEntry)
	unique := make(map[string]*traceEntry)
	for _, event := range b.entries {
		if event.Call == nil || event.Call.ID == "" {
			continue
		}
		id := event.Call.ID
		calls[callKey{event.Agent, id}] = event
		if _, exists := unique[id]; exists {
			unique[id] = nil
		} else {
			unique[id] = event
		}
	}
	resultEvents := make(map[*traceEntry]traceEntry)
	pair := func(event *traceEntry, result traceResult) {
		call := event.Call
		call.Output, call.Error, call.ResultAt = &result.output, result.failed, result.event.Timestamp
		if len(result.images) != 0 {
			event.Images = append(event.Images, result.images...)
		}
		b.attachImageNotes(event, call.ID)
		if result.exitCode != nil {
			call.ExitCode = result.exitCode
		}
		event.resultOrder, event.resultBytes = result.event.order, len(result.output)
		call.PermissionDecision = result.event.PermissionDecision
		if settings := result.event.Settings; settings != nil {
			if sandboxed, ok := settings["sandboxed"].(bool); ok {
				call.Sandboxed = traceBool(sandboxed)
			}
			call.PermissionMode, _ = settings["permission_mode"].(string)
		}
		if !result.unknownStart && event.Timestamp != nil && call.ResultAt != nil && !call.ResultAt.Before(*event.Timestamp) {
			call.DurationMS = traceNumber(call.ResultAt.Sub(*event.Timestamp).Milliseconds())
		}
		resultEvents[event] = result.event
		if result.event.Source.Line != event.Source.Line {
			b.foldRecord(result.event.Source.Line)
		}
	}
	for _, result := range b.results {
		event := result.call
		if event == nil {
			event = calls[callKey{result.event.Agent, result.id}]
		}
		if event == nil {
			event = unique[result.id]
		}
		if event == nil || event.Call.Output != nil {
			result.event.Kind, result.event.Text = "tool_result", result.output
			result.event.Images = result.images
			result.event.resultBytes = len(result.output)
			if result.id != "" {
				result.event.Text = "Call " + result.id + "\n" + result.output
			}
			b.emit(result.event)
			continue
		}
		pair(event, result)
	}
	for _, event := range b.entries {
		call := event.Call
		if call == nil {
			continue
		}
		writes := b.writes[event]
		completion, complete := b.completions[call.ID]
		if complete && completion.result.event.RecordType != "" {
			b.foldRecord(completion.result.event.Source.Line)
			if call.Output == nil {
				pair(event, completion.result)
			}
			if completion.result.exitCode != nil {
				call.ExitCode = completion.result.exitCode
			}
			if completion.result.failed != nil {
				call.Error = completion.result.failed
			}
			if len(completion.writes) != 0 {
				writes = completion.writes
			}
		}
		when := event
		var bashEdits *claudeBashEditDiff
		if result, ok := resultEvents[event]; ok {
			if result.Timestamp != nil {
				when = &result
			}
			if call.Name == "Bash" {
				bashEdits = result.bashEdits
			}
		}
		if bashEdits != nil {
			writes = bashEdits.writes()
			call.MoreFiles = bashEdits.MoreFiles
		}
		if complete && completion.result.event.Timestamp != nil {
			when = &completion.result.event
		}
		if event.cwd == "" {
			event.cwd = b.Header.Cwd
		}
		normalizeTraceCall(call, b.Header.Tool)
		if b.Header.Tool == "claude" && call.Name == "Bash" && claudeBackground(call.Input) {
			call.Background = true
		}
		if call.Command != "" && bashEdits == nil {
			writes = addTraceScriptWrites(call.Command, writes)
		}
		writePositions := make(map[string]int)
		for _, write := range writes {
			if bashEdits == nil && write.Certainty == "recorded" && call.Error != nil && *call.Error {
				continue
			}
			if completion.lineCounts != nil {
				completion.lineCounts(&write)
			}
			write.CallID, write.Tool = call.ID, call.Name
			source := event.Source
			path := strings.TrimPrefix(traceRelativePath(event.cwd, write.Path), "./")
			position := writePositions[path]
			writePositions[path]++
			source.Part += fmt.Sprintf("/write:%s:%d", traceFingerprint([]byte(path)), position)
			b.classifyTraceWrite(event, &write)
			b.emit(traceEntry{TraceEvent: TraceEvent{
				Kind: "write", Source: source, Timestamp: when.Timestamp, Agent: event.Agent,
				RecordType: event.RecordType, Write: &write,
			}, order: when.order, anchor: when.anchor, sourceCall: event, cwd: event.cwd})
		}
	}
}

// LatestTracePath selects the newest modified session in the selected source
// directories. Nested Claude and Gemini subagent transcripts are skipped.
func LatestTracePath(tool string) (string, error) {
	if tool != "" && tool != "claude" && tool != "codex" && tool != "gemini" {
		return "", fmt.Errorf("unknown trace tool %q (expected claude, codex or gemini)", tool)
	}
	var newest string
	var modified time.Time
	consider := func(path string, info os.FileInfo) {
		if info.Size() != 0 && (newest == "" || info.ModTime().After(modified)) {
			newest, modified = path, info.ModTime()
		}
	}
	for _, source := range []string{"claude", "codex", "gemini"} {
		if tool != "" && source != tool {
			continue
		}
		root, err := toolRoot(source)
		if err != nil {
			return "", err
		}
		if source == "gemini" {
			if err := walkGeminiTraceSessions(root, consider); err != nil {
				return "", err
			}
			continue
		}
		err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
			if path == root && os.IsNotExist(walkErr) {
				return nil
			}
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			depth := strings.Count(rel, string(filepath.Separator))
			if d.IsDir() {
				if source == "claude" && depth >= 1 {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") || (source == "claude" && depth != 1) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			consider(path, info)
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no local trace sessions found")
	}
	return newest, nil
}
