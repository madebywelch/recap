package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

type TraceSettings map[string]any

type TracePermissionDecision struct {
	Decision   string `json:"decision,omitempty"`
	Source     string `json:"source,omitempty"`
	ReasonType string `json:"reason_type,omitempty"`
}

type TraceTurn struct {
	StartedAt     *time.Time      `json:"started_at,omitempty"`
	CompletedAt   *time.Time      `json:"completed_at,omitempty"`
	DurationMS    *int64          `json:"duration_ms,omitempty"`
	FirstTokenMS  *int64          `json:"time_to_first_token_ms,omitempty"`
	AbortReason   string          `json:"abort_reason,omitempty"`
	TerminalError json.RawMessage `json:"terminal_error,omitempty"`
}

type claudeRequestSettings struct {
	traceBilling
	MaxTokens    *int64 `json:"max_tokens"`
	OutputConfig struct {
		Effort string `json:"effort"`
	} `json:"output_config"`
	ContextManagement struct {
		Edits []json.RawMessage `json:"edits"`
	} `json:"context_management"`
}

type traceRequest struct {
	event  traceEntry
	change *traceEntry
	used   bool
}

func traceSeconds(n *int64) *time.Time {
	if n == nil {
		return nil
	}
	t := time.Unix(*n, 0).UTC()
	return &t
}

func traceStructured(raw json.RawMessage, redacted bool) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	out := bytes.Buffer{}
	if redacted {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&value) == nil {
			safe, _ := json.Marshal(redactTraceValue(value, ""))
			return safe
		}
	}
	if json.Compact(&out, raw) != nil {
		return nil
	}
	return out.Bytes()
}

func (s TraceSettings) set(key, value string) {
	if value != "" {
		s[key] = value
	}
}

func (s TraceSettings) setRaw(key string, raw json.RawMessage, redacted bool) {
	if v := traceStructured(raw, redacted); v != nil {
		s[key] = v
	}
}

func (b *traceBuilder) observeSettings(e traceEntry, values TraceSettings) *traceEntry {
	if len(values) == 0 {
		return nil
	}
	previous := b.settings[e.Agent]
	if previous == nil {
		previous = TraceSettings{}
		b.settings[e.Agent] = previous
	}
	changed := TraceSettings{}
	for key, value := range values {
		if old, ok := previous[key]; ok {
			if !reflect.DeepEqual(old, value) {
				changed[key] = value
			}
		} else if e.Agent == "main" {
			b.Header.RunSettings[key] = value
		}
		previous[key] = value
	}
	if len(changed) != 0 {
		e.Kind, e.Settings = "settings", changed
		e.Source.Part = "settings"
		return b.emit(e)
	}
	return nil
}

func (b *traceBuilder) claudeSettings(l traceLine, e traceEntry, model string) TraceSettings {
	settings := TraceSettings{}
	settings.set("model", model)
	settings.set("effort", l.Effort)
	settings.set("per_turn_effort", l.PerTurnEffort)
	settings.set("permission_mode", l.PermissionMode)
	settings.set("git_branch", l.GitBranch)
	settings.set("cli_version", l.Version)
	if l.Sandboxed != nil {
		settings["sandboxed"] = *l.Sandboxed
	}
	b.observeSettings(e, settings)
	if l.RequestedModel != "" && model != "" && l.RequestedModel != model {
		settings["requested_model"] = l.RequestedModel
	}
	if len(settings) == 0 {
		return nil
	}
	return settings
}

func (b *traceBuilder) claudeRequest(l traceLine, e traceEntry) {
	settings := TraceSettings{}
	if l.Params.MaxTokens != nil {
		settings["max_tokens"] = *l.Params.MaxTokens
	}
	settings.set("request_effort", l.Params.OutputConfig.Effort)
	l.Params.traceBilling.addSettings(settings)
	e.billing = l.Params.traceBilling
	if l.Params.ContextManagement.Edits != nil {
		settings["context_management_edits"] = len(l.Params.ContextManagement.Edits) > 0
	}
	if len(settings) == 0 {
		return
	}
	e.Settings = settings
	request := &traceRequest{event: e}
	// A non-main request may omit the agent even when a response can reference it.
	if l.Thread.Type == "" || l.Thread.Type == "main" || e.Agent != "main" {
		request.change = b.observeSettings(e, settings)
	}
	b.requests = append(b.requests, request)
	if l.ID != "" {
		b.requestsByID[l.ID] = request
	}
}

func (b *traceBuilder) attachClaudeResponses() {
	type responseFacts struct {
		row      *traceEntry
		settings TraceSettings
		stop     string
		request  *traceRequest
	}
	responses := map[string]*responseFacts{}
	for _, e := range b.entries {
		if e.responseKey == "" || traceResponseRank(e.Kind) == 0 {
			continue
		}
		r := responses[e.responseKey]
		if r == nil {
			r = &responseFacts{settings: TraceSettings{}}
			responses[e.responseKey] = r
		}
		r.row = tracePreferredResponse(r.row, e)
		if e.StopReason != "" {
			r.stop = e.StopReason
			e.StopReason = ""
		}
		if request := b.requestsByID[e.requestRef]; request != nil {
			r.request = request
		}
		for k, v := range e.Settings {
			r.settings[k] = v
		}
	}
	for _, r := range responses {
		if r.request != nil {
			r.request.used = true
			b.foldRecord(r.request.event.Source.Line)
			for k, v := range r.request.event.Settings {
				r.settings[k] = v
			}
		}
		if len(r.settings) != 0 {
			r.row.Settings = r.settings
		}
		r.row.StopReason = r.stop
		if r.request != nil {
			r.row.billing = r.row.billing.withFallback(r.request.event.billing)
		}
	}
	for _, request := range b.requests {
		if request.used {
			continue
		}
		if request.change != nil {
			request.change.Settings = request.event.Settings
			continue
		}
		e := request.event
		e.Kind, e.Summary = "settings", "Model request settings"
		b.emit(e)
	}
}

func traceStopLabel(reason string) string {
	switch reason {
	case "end_turn":
		return "Finished"
	case "tool_use":
		return "Called a tool"
	case "max_tokens":
		return "Hit the output limit"
	case "stop_sequence":
		return "Reached a stop sequence"
	case "refusal":
		return "Refused"
	case "pause_turn":
		return "Paused"
	case "":
		return ""
	}
	return "Stopped: " + traceWords(reason)
}

func traceTurnLabel(e TraceEvent) string {
	if e.Turn == nil {
		if e.RecordType == "event_msg.turn_aborted" {
			return "Turn aborted"
		}
		return ""
	}
	if len(e.Turn.TerminalError) != 0 {
		return "Turn ended with an error"
	}
	switch e.Turn.AbortReason {
	case "interrupted":
		return "Turn interrupted"
	case "replaced":
		return "Turn replaced"
	case "review_ended":
		return "Review ended"
	case "budget_limited":
		return "Turn hit its budget limit"
	case "":
		if e.RecordType == "event_msg.turn_aborted" {
			return "Turn aborted"
		}
		return ""
	}
	return "Turn aborted: " + traceWords(e.Turn.AbortReason)
}

var traceSettingLabels = map[string]string{
	"model": "Model", "effort": "Effort", "per_turn_effort": "Turn effort", "permission_mode": "Permission mode",
	"git_branch": "Branch", "cli_version": "CLI version", "requested_model": "Requested model", "sandboxed": "Sandboxed",
	"max_tokens": "Maximum output tokens", "request_effort": "Request effort", "context_management_edits": "Context management edits",
	"approval_policy": "Approval policy", "sandbox_policy": "Sandbox policy", "permission_profile": "Permission profile",
	"approvals_reviewer": "Approval reviewer",
	"service_tier":       "Service tier", "speed": "Speed", "inference_geo": "Inference region",
	"workspace_directories": "Workspace directories",
}

func traceValue(value any) string {
	if raw, ok := value.(json.RawMessage); ok {
		return traceDisplay(raw, false)
	}
	if on, ok := value.(bool); ok {
		if on {
			return "on"
		}
		return "off"
	}
	return fmt.Sprint(value)
}

func traceSettingsText(settings TraceSettings, header bool) string {
	var keys []string
	separator := "\n"
	if header {
		keys = []string{"model", "effort", "permission_mode", "approval_policy", "git_branch", "cli_version"}
		if _, ok := settings["workspace_directories"]; ok {
			keys = append(keys, "workspace_directories")
		}
		if _, ok := settings["effort"]; !ok {
			keys[1] = "request_effort"
		}
		separator = " · "
	} else {
		for k := range settings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}
	var lines []string
	for _, k := range keys {
		if v, ok := settings[k]; ok {
			value := traceValue(v)
			lines = append(lines, traceSettingLabels[k]+" · "+value)
		}
	}
	return strings.Join(lines, separator)
}

type codexTraceSettings struct {
	traceBilling
	ModelServiceTier  string          `json:"model_service_tier"`
	Model             string          `json:"model"`
	ReasoningEffort   string          `json:"reasoning_effort"`
	ApprovalPolicy    json.RawMessage `json:"approval_policy"`
	ApprovalsReviewer string          `json:"approvals_reviewer"`
	SandboxPolicy     json.RawMessage `json:"sandbox_policy"`
	PermissionProfile json.RawMessage `json:"permission_profile"`
	CollaborationMode struct {
		Settings struct {
			Model           string `json:"model"`
			ReasoningEffort string `json:"reasoning_effort"`
		} `json:"settings"`
	} `json:"collaboration_mode"`
}

func (s codexTraceSettings) normalized(effort string, redacted bool) TraceSettings {
	model := s.Model
	if model == "" {
		model = s.CollaborationMode.Settings.Model
	}
	if effort == "" {
		effort = s.ReasoningEffort
	}
	if effort == "" {
		effort = s.CollaborationMode.Settings.ReasoningEffort
	}
	values := TraceSettings{}
	values.set("model", model)
	s.billing().addSettings(values)
	values.set("effort", effort)
	values.set("approvals_reviewer", s.ApprovalsReviewer)
	values.setRaw("approval_policy", s.ApprovalPolicy, redacted)
	values.setRaw("sandbox_policy", s.SandboxPolicy, redacted)
	values.setRaw("permission_profile", s.PermissionProfile, redacted)
	return values
}

func (b *traceBuilder) codexTurn(e traceEntry, p codexTracePayload) {
	facts := TraceTurn{
		StartedAt: traceSeconds(p.TurnStartedAt), CompletedAt: traceSeconds(p.TurnCompletedAt),
		DurationMS: p.TurnDurationMS, FirstTokenMS: p.FirstTokenMS,
		AbortReason: p.AbortReason, TerminalError: traceStructured(p.TerminalError, b.Header.Redacted),
	}
	if !reflect.DeepEqual(facts, TraceTurn{}) {
		e.Turn = &facts
		b.observe(facts.StartedAt)
		b.observe(facts.CompletedAt)
	}
	e.ModelContextWindow = p.ModelContextWindow
	if e.Kind == "turn_start" {
		b.capacities[e.Agent] = p.ModelContextWindow
	}
	if e.Kind == "turn_end" {
		delete(b.capacities, e.Agent)
	}
	b.emit(e)
}

func (b *traceBuilder) codexQuota(e traceEntry, raw json.RawMessage) {
	snapshot := traceStructured(raw, b.Header.Redacted)
	var quota map[string]json.RawMessage
	if json.Unmarshal(snapshot, &quota) != nil {
		return
	}
	useful := false
	for name, value := range quota {
		if name != "limit_id" && name != "limit_name" && string(value) != "null" {
			useful = true
			break
		}
	}
	if !useful {
		return
	}
	if bytes.Equal(snapshot, b.quota[e.Agent]) {
		b.foldRecord(e.Source.Line)
		return
	}
	b.quota[e.Agent] = snapshot
	e.Quota, e.Kind = snapshot, "quota"
	e.Source.Part = "quota"
	b.emit(e)
}

func tracePermissionText(d *TracePermissionDecision) string {
	if d == nil {
		return ""
	}
	var parts []string
	for _, value := range []string{d.Decision, d.Source, d.ReasonType} {
		if value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, " · ")
}
