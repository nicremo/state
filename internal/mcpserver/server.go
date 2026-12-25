package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	stateauth "github.com/nicremo/state/internal/auth"
	statepush "github.com/nicremo/state/internal/push"
	"github.com/nicremo/state/internal/state"
)

type Config struct {
	Auth    *stateauth.Manager
	State   *state.Service
	Push    *statepush.Service
	Version string
	NotesAI NotesAI
}

type server struct {
	auth    *stateauth.Manager
	state   *state.Service
	push    *statepush.Service
	notesAI NotesAI
	mcp     *mcp.Server
}

type getBriefingInput struct {
	AfterCursor int64 `json:"after_cursor,omitempty" jsonschema:"Return changes after this cursor. Use zero for the first briefing."`
	Limit       int   `json:"limit,omitempty" jsonschema:"Maximum reminders and changes to return. Maximum 50."`
}

type searchRemindersInput struct {
	Query string `json:"query" jsonschema:"Words to find in titles, descriptions, comments, and audit summaries."`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum results to return. Maximum 100."`
}

type getReminderInput struct {
	ReminderID string `json:"reminder_id" jsonschema:"UUIDv7 of the reminder."`
	Full       bool   `json:"full,omitempty" jsonschema:"Return every occurrence and the complete history. By default the answer keeps all comments, the 3 latest past and 5 next occurrences and the 20 latest history entries."`
}

type getChangesInput struct {
	AfterCursor int64 `json:"after_cursor,omitempty" jsonschema:"Return changes after this cursor."`
	Limit       int   `json:"limit,omitempty" jsonschema:"Maximum changes to return. Maximum 100."`
}

type createReminderInput struct {
	Title           string                `json:"title" jsonschema:"Short reminder title."`
	Description     string                `json:"description,omitempty" jsonschema:"Markdown context. Use sections when known: Objective, Why it matters, Project boundary, Procedure and references, Acceptance criteria, Risk and approvals. Never include secrets."`
	Schedule        *state.Schedule       `json:"schedule,omitempty" jsonschema:"Optional local date, local time, IANA time zone, mode, and prewarning."`
	Recurrence      *state.RecurrenceRule `json:"recurrence,omitempty" jsonschema:"Optional daily, weekly, monthly, or yearly recurrence."`
	ClientRequestID string                `json:"client_request_id" jsonschema:"Stable UUIDv7 for idempotent retries."`
	SourceText      string                `json:"source_text" jsonschema:"Relevant original user wording that caused this write."`
	CorrelationID   string                `json:"correlation_id,omitempty" jsonschema:"Optional UUIDv7 shared by related actions."`
}

type updateReminderInput struct {
	ReminderID       string                `json:"reminder_id" jsonschema:"UUIDv7 of the reminder."`
	Title            *string               `json:"title,omitempty" jsonschema:"Replacement title."`
	Description      *string               `json:"description,omitempty" jsonschema:"Replacement Markdown description."`
	Schedule         *state.Schedule       `json:"schedule,omitempty" jsonschema:"Replacement schedule."`
	ClearSchedule    bool                  `json:"clear_schedule,omitempty" jsonschema:"Remove the schedule when true."`
	Recurrence       *state.RecurrenceRule `json:"recurrence,omitempty" jsonschema:"Replacement recurrence."`
	ClearRecurrence  bool                  `json:"clear_recurrence,omitempty" jsonschema:"Remove recurrence when true."`
	ExpectedRevision int64                 `json:"expected_revision" jsonschema:"Current reminder revision. Stale revisions are rejected."`
	ClientRequestID  string                `json:"client_request_id" jsonschema:"Stable UUIDv7 for idempotent retries."`
	SourceText       string                `json:"source_text" jsonschema:"Relevant original user wording that caused this write."`
	CorrelationID    string                `json:"correlation_id,omitempty" jsonschema:"Optional UUIDv7 shared by related actions."`
}

type addCommentInput struct {
	ReminderID      string `json:"reminder_id" jsonschema:"UUIDv7 of the reminder."`
	Body            string `json:"body" jsonschema:"Comment text or Markdown context."`
	ClientRequestID string `json:"client_request_id" jsonschema:"Stable UUIDv7 for idempotent retries."`
	SourceText      string `json:"source_text" jsonschema:"Relevant original user wording that caused this write."`
	CorrelationID   string `json:"correlation_id,omitempty" jsonschema:"Optional UUIDv7 shared by related actions."`
}

type completeOccurrenceInput struct {
	OccurrenceID     string `json:"occurrence_id" jsonschema:"UUIDv7 of the occurrence."`
	ExpectedRevision int64  `json:"expected_revision" jsonschema:"Current occurrence revision."`
	ClientRequestID  string `json:"client_request_id" jsonschema:"Stable UUIDv7 for idempotent retries."`
	SourceText       string `json:"source_text" jsonschema:"Relevant original user wording that caused this write."`
	CorrelationID    string `json:"correlation_id,omitempty" jsonschema:"Optional UUIDv7 shared by related actions."`
}

type snoozeOccurrenceInput struct {
	OccurrenceID     string    `json:"occurrence_id" jsonschema:"UUIDv7 of the occurrence."`
	Until            time.Time `json:"until" jsonschema:"New UTC wake time in RFC 3339 format."`
	ExpectedRevision int64     `json:"expected_revision" jsonschema:"Current occurrence revision."`
	ClientRequestID  string    `json:"client_request_id" jsonschema:"Stable UUIDv7 for idempotent retries."`
	SourceText       string    `json:"source_text" jsonschema:"Relevant original user wording that caused this write."`
	CorrelationID    string    `json:"correlation_id,omitempty" jsonschema:"Optional UUIDv7 shared by related actions."`
}

type getExecutionContextInput struct {
	RunID string `json:"run_id" jsonschema:"UUIDv7 of the agent run."`
}

type claimAgentRunInput struct {
	WaitSeconds int `json:"wait_seconds,omitempty" jsonschema:"Long-poll budget in seconds. The server caps it at 25."`
}

type reportAgentRunEventInput struct {
	RunID            string `json:"run_id" jsonschema:"UUIDv7 of the claimed run."`
	Event            string `json:"event" jsonschema:"started, progress, or heartbeat. Heartbeat only extends the lease."`
	Detail           string `json:"detail,omitempty" jsonschema:"One-line redacted status. Never log content."`
	ExpectedRevision int64  `json:"expected_revision" jsonschema:"Current run revision. Stale revisions are rejected."`
}

type completeAgentRunInput struct {
	RunID             string               `json:"run_id" jsonschema:"UUIDv7 of the claimed run."`
	Outcome           state.AgentRunStatus `json:"outcome" jsonschema:"succeeded or failed."`
	ResultSummary     string               `json:"result_summary,omitempty" jsonschema:"Redacted result summary, at most 2000 characters. Never log content."`
	ResultArtifactRef string               `json:"result_artifact_ref,omitempty" jsonschema:"Opaque local artifact label. Content never leaves the workstation."`
	FailureCode       string               `json:"failure_code,omitempty" jsonschema:"Optional caller failure code. Only adapter_unavailable is accepted; server-owned codes are set by the server."`
	ExitCode          int                  `json:"exit_code" jsonschema:"Adapter process exit code. A disagreement with outcome fails the run as evidence_mismatch."`
	ExpectedRevision  int64                `json:"expected_revision" jsonschema:"Current run revision. Stale revisions are rejected."`
	ClientRequestID   string               `json:"client_request_id" jsonschema:"Stable UUIDv7 for idempotent retries."`
	SourceText        string               `json:"source_text,omitempty" jsonschema:"Relevant original wording that caused this write."`
	CorrelationID     string               `json:"correlation_id,omitempty" jsonschema:"Optional UUIDv7 shared by related actions."`
}

type requestAgentApprovalInput struct {
	RunID            string `json:"run_id" jsonschema:"UUIDv7 of the running run."`
	Capability       string `json:"capability" jsonschema:"Capability outside the policy allow-list that the run needs."`
	Reason           string `json:"reason,omitempty" jsonschema:"Why the run needs the capability."`
	ExpectedRevision int64  `json:"expected_revision" jsonschema:"Current run revision. Stale revisions are rejected."`
}

func NewHandler(config Config) http.Handler {
	instance := &server{auth: config.Auth, state: config.State, push: config.Push, notesAI: config.NotesAI}
	instance.mcp = mcp.NewServer(&mcp.Implementation{
		Name:    "state",
		Version: config.Version,
	}, &mcp.ServerOptions{
		Instructions: "Use State only when the user asks about reminders, tasks or notes. Never call get_briefing automatically at session start. When the user explicitly asks to be reminded, call create_reminder. Include the relevant original user wording in source_text and use a stable client_request_id. Report success only after the tool confirms storage. Use expected_revision for edits. Fetch get_reminder when full comments, occurrences, or history are needed. Notes hold the owner's unstructured knowledge: search_notes and get_note read them when relevant, create_note and update_note only on explicit request. Photos and recordings the owner gives you go through add_note_attachment and process_note; State's own notes AI reads and organizes them.",
	})
	instance.registerTools()
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return instance.mcp
	}, &mcp.StreamableHTTPOptions{
		Stateless: true,
		// Room for one base64 attachment of add_note_attachment.
		MaxRequestBodyBytes:          12 << 20,
		PropagateRequestCancellation: true,
	})
	protected := http.NewCrossOriginProtection().Handler(streamable)
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		if _, err := instance.authenticateHTTP(request); err != nil {
			writer.Header().Set("WWW-Authenticate", `Bearer realm="state-mcp"`)
			writer.Header().Set("Content-Type", "application/json; charset=utf-8")
			writer.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(writer).Encode(map[string]string{"code": "unauthorized"})
			return
		}
		protected.ServeHTTP(writer, request)
	})
}

func (server *server) registerTools() {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolean(false)}
	mutating := &mcp.ToolAnnotations{DestructiveHint: boolean(false), IdempotentHint: true, OpenWorldHint: boolean(false)}

	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "get_briefing",
		Description: "Call only when the user asks for an overview, never automatically at session start. Returns bounded current reminders and changes since a cursor; keep the returned cursor.",
		Annotations: readOnly,
	}, server.getBriefing)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "search_reminders",
		Description: "Search reminder titles, descriptions, comments, and audit context.",
		Annotations: readOnly,
	}, server.searchReminders)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "get_reminder",
		Description: "Get a reminder with all comments, its recent and next occurrences, and recent audit history. Pass full=true for every occurrence and the complete history.",
		Annotations: readOnly,
	}, server.getReminder)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "get_changes",
		Description: "Return ordered audit changes after a sync cursor.",
		Annotations: readOnly,
	}, server.getChanges)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "create_reminder",
		Description: "Store exactly one explicit user obligation as a reminder. Ask first when date, time zone or recurrence is ambiguous. Report success only when the result says stored=true.",
		Annotations: mutating,
	}, server.createReminder)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "update_reminder",
		Description: "Change a reminder with optimistic revision checking. Read it first and pass its revision as expected_revision. Agents cannot archive reminders.",
		Annotations: mutating,
	}, server.updateReminder)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "add_comment",
		Description: "Append new context, decisions, links or blockers to a reminder without rewriting it.",
		Annotations: mutating,
	}, server.addComment)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "complete_occurrence",
		Description: "Mark one occurrence complete with optimistic revision checking.",
		Annotations: mutating,
	}, server.completeOccurrence)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "snooze_occurrence",
		Description: "Snooze one occurrence until an explicit UTC time.",
		Annotations: mutating,
	}, server.snoozeOccurrence)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "get_execution_context",
		Description: "Return a run with its task contract, full reminder detail, pinned policy, and the changes since the run's context cursor. Runner and owner only.",
		Annotations: readOnly,
	}, server.getExecutionContext)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "claim_agent_run",
		Description: "Long-poll claim of the oldest eligible agent run this runner may serve. Runner only.",
		Annotations: mutating,
	}, server.claimAgentRun)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "report_agent_run_event",
		Description: "Report started, progress, or a lease-extending heartbeat for a claimed run. Runner only.",
		Annotations: mutating,
	}, server.reportAgentRunEvent)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "complete_agent_run",
		Description: "Finalize a claimed run with the reported outcome and the adapter exit code. Runner only.",
		Annotations: mutating,
	}, server.completeAgentRun)
	mcp.AddTool(server.mcp, &mcp.Tool{
		Name:        "request_agent_approval",
		Description: "Park a running run in needs_approval until the owner grants one capability outside the policy allow-list. Runner only.",
		Annotations: mutating,
	}, server.requestAgentApproval)
	server.registerNoteTools(readOnly, mutating)
	server.registerNoteAITools(readOnly, mutating)
}

func (server *server) getBriefing(ctx context.Context, request *mcp.CallToolRequest, input getBriefingInput) (*mcp.CallToolResult, any, error) {
	if _, err := server.reminderActor(ctx, request); err != nil {
		return nil, nil, err
	}
	briefing, err := server.state.GetBriefing(ctx, state.BriefingOptions{AfterCursor: input.AfterCursor, Limit: input.Limit})
	if err != nil {
		return nil, nil, err
	}
	return nil, briefing, nil
}

func (server *server) searchReminders(ctx context.Context, request *mcp.CallToolRequest, input searchRemindersInput) (*mcp.CallToolResult, any, error) {
	if _, err := server.reminderActor(ctx, request); err != nil {
		return nil, nil, err
	}
	reminders, err := server.state.SearchReminders(ctx, input.Query, input.Limit)
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"reminders": reminders}, nil
}

func (server *server) getReminder(ctx context.Context, request *mcp.CallToolRequest, input getReminderInput) (*mcp.CallToolResult, any, error) {
	if _, err := server.reminderActor(ctx, request); err != nil {
		return nil, nil, err
	}
	detail, err := server.reminderDetail(ctx, input.ReminderID)
	if err != nil {
		return nil, nil, err
	}
	if !input.Full {
		boundReminderDetail(detail, time.Now())
	}
	return nil, detail, nil
}

// reminderDetail assembles the reminder, comments, occurrences, and history
// block shared by get_reminder and get_execution_context.
func (server *server) reminderDetail(ctx context.Context, reminderID string) (map[string]any, error) {
	reminder, err := server.state.GetReminder(ctx, reminderID)
	if err != nil {
		return nil, err
	}
	comments, err := server.state.ListComments(ctx, reminderID)
	if err != nil {
		return nil, err
	}
	occurrences, err := server.state.ListOccurrences(ctx, reminderID, state.OccurrenceListOptions{Limit: 500})
	if err != nil {
		return nil, err
	}
	history, err := server.state.ListAuditEvents(ctx, reminderID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"reminder":    reminder,
		"comments":    comments,
		"occurrences": occurrences,
		"history":     history,
	}, nil
}

// Bounds of the default get_reminder answer. A daily reminder carries a year
// of occurrences and every audit snapshot, which would fill an agent's
// context; comments are the owner's and agents' notes and stay complete.
const (
	boundedPastOccurrences     = 3
	boundedUpcomingOccurrences = 5
	boundedHistoryEntries      = 20
)

// boundReminderDetail trims occurrences and history in place and records
// what was left out, so the agent knows it can ask for full=true.
func boundReminderDetail(detail map[string]any, now time.Time) {
	occurrences, _ := detail["occurrences"].([]state.Occurrence)
	history, _ := detail["history"].([]state.AuditEvent)
	counts := map[string]int{}
	past := make([]state.Occurrence, 0)
	upcoming := make([]state.Occurrence, 0)
	sorted := append([]state.Occurrence(nil), occurrences...)
	sort.SliceStable(sorted, func(left, right int) bool {
		return sorted[left].LocalDate+sorted[left].LocalTime < sorted[right].LocalDate+sorted[right].LocalTime
	})
	for _, occurrence := range sorted {
		counts[string(occurrence.Status)]++
		if occurrence.ScheduledAt != nil && occurrence.ScheduledAt.After(now) {
			upcoming = append(upcoming, occurrence)
		} else {
			past = append(past, occurrence)
		}
	}
	if len(past) > boundedPastOccurrences {
		past = past[len(past)-boundedPastOccurrences:]
	}
	if len(upcoming) > boundedUpcomingOccurrences {
		upcoming = upcoming[:boundedUpcomingOccurrences]
	}
	kept := append(past, upcoming...)
	detail["occurrences"] = kept
	if len(history) > boundedHistoryEntries {
		detail["history"] = history[len(history)-boundedHistoryEntries:]
	}
	detail["bounded"] = map[string]any{
		"occurrences_total":     len(occurrences),
		"occurrences_by_status": counts,
		"history_total":         len(history),
		"hint":                  "Call get_reminder with full=true for every occurrence and the complete history.",
	}
}

func (server *server) getChanges(ctx context.Context, request *mcp.CallToolRequest, input getChangesInput) (*mcp.CallToolResult, any, error) {
	if _, err := server.reminderActor(ctx, request); err != nil {
		return nil, nil, err
	}
	changes, err := server.state.ListChanges(ctx, input.AfterCursor, input.Limit)
	if err != nil {
		return nil, nil, err
	}
	cursor := input.AfterCursor
	if len(changes) > 0 {
		cursor = changes[len(changes)-1].Cursor
	}
	return nil, map[string]any{"changes": changes, "cursor": cursor}, nil
}

func (server *server) createReminder(ctx context.Context, request *mcp.CallToolRequest, input createReminderInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.reminderActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	reminder, err := server.state.CreateReminder(ctx, actor, state.CreateReminderInput{
		Title:           input.Title,
		Description:     input.Description,
		Schedule:        input.Schedule,
		Recurrence:      input.Recurrence,
		Source:          "mcp",
		SourceExcerpt:   input.SourceText,
		ClientRequestID: input.ClientRequestID,
		CorrelationID:   input.CorrelationID,
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"stored": true, "reminder": reminder}, nil
}

func (server *server) updateReminder(ctx context.Context, request *mcp.CallToolRequest, input updateReminderInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.reminderActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	update := state.UpdateReminderInput{
		Title:            input.Title,
		Description:      input.Description,
		ExpectedRevision: input.ExpectedRevision,
		Source:           "mcp",
		SourceExcerpt:    input.SourceText,
		ClientRequestID:  input.ClientRequestID,
		CorrelationID:    input.CorrelationID,
	}
	if input.ClearSchedule {
		var cleared *state.Schedule
		update.Schedule = &cleared
	} else if input.Schedule != nil {
		schedule := input.Schedule
		update.Schedule = &schedule
	}
	if input.ClearRecurrence {
		var cleared *state.RecurrenceRule
		update.Recurrence = &cleared
	} else if input.Recurrence != nil {
		recurrence := input.Recurrence
		update.Recurrence = &recurrence
	}
	reminder, err := server.state.UpdateReminder(ctx, actor, input.ReminderID, update)
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"stored": true, "reminder": reminder}, nil
}

func (server *server) addComment(ctx context.Context, request *mcp.CallToolRequest, input addCommentInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.reminderActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	comment, err := server.state.AddComment(ctx, actor, input.ReminderID, state.AddCommentInput{
		Body:            input.Body,
		Source:          "mcp",
		SourceExcerpt:   input.SourceText,
		ClientRequestID: input.ClientRequestID,
		CorrelationID:   input.CorrelationID,
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"stored": true, "comment": comment}, nil
}

func (server *server) completeOccurrence(ctx context.Context, request *mcp.CallToolRequest, input completeOccurrenceInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.reminderActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	occurrence, err := server.state.CompleteOccurrence(ctx, actor, input.OccurrenceID, state.CompleteOccurrenceInput{
		ExpectedRevision: input.ExpectedRevision,
		Source:           "mcp",
		SourceExcerpt:    input.SourceText,
		ClientRequestID:  input.ClientRequestID,
		CorrelationID:    input.CorrelationID,
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"stored": true, "occurrence": occurrence}, nil
}

func (server *server) snoozeOccurrence(ctx context.Context, request *mcp.CallToolRequest, input snoozeOccurrenceInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.reminderActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	occurrence, err := server.state.SnoozeOccurrence(ctx, actor, input.OccurrenceID, state.SnoozeOccurrenceInput{
		Until:            input.Until,
		ExpectedRevision: input.ExpectedRevision,
		Source:           "mcp",
		SourceExcerpt:    input.SourceText,
		ClientRequestID:  input.ClientRequestID,
		CorrelationID:    input.CorrelationID,
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"stored": true, "occurrence": occurrence}, nil
}

func (server *server) getExecutionContext(ctx context.Context, request *mcp.CallToolRequest, input getExecutionContextInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.runnerOrOwnerActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	run, err := server.state.GetAgentRun(ctx, input.RunID)
	if err != nil {
		return nil, nil, err
	}
	detail, err := server.reminderDetail(ctx, run.ReminderID)
	if err != nil {
		return nil, nil, err
	}
	policy, err := server.state.GetPolicy(ctx, run.PolicyID)
	if err != nil {
		return nil, nil, err
	}
	changes, err := server.state.ListChanges(ctx, run.ContextCursor, 100)
	if err != nil {
		return nil, nil, err
	}
	cursor := run.ContextCursor
	if len(changes) > 0 {
		cursor = changes[len(changes)-1].Cursor
	}
	detail["run"] = run
	detail["policy"] = policy
	detail["changes"] = state.VisibleChanges(actor, changes)
	detail["cursor"] = cursor
	return nil, detail, nil
}

func (server *server) claimAgentRun(ctx context.Context, request *mcp.CallToolRequest, input claimAgentRunInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.runnerActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	run, err := server.state.ClaimAgentRun(ctx, actor, state.ClaimRunInput{WaitSeconds: input.WaitSeconds})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"run": run}, nil
}

func (server *server) reportAgentRunEvent(ctx context.Context, request *mcp.CallToolRequest, input reportAgentRunEventInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.runnerActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	run, err := server.state.ReportAgentRunEvent(ctx, actor, state.ReportRunEventInput{
		RunID:            input.RunID,
		Event:            input.Event,
		Detail:           input.Detail,
		ExpectedRevision: input.ExpectedRevision,
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"run": run}, nil
}

func (server *server) completeAgentRun(ctx context.Context, request *mcp.CallToolRequest, input completeAgentRunInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.runnerActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	run, err := server.state.CompleteAgentRun(ctx, actor, state.CompleteRunInput{
		RunID:             input.RunID,
		Outcome:           input.Outcome,
		ResultSummary:     input.ResultSummary,
		ResultArtifactRef: input.ResultArtifactRef,
		FailureCode:       input.FailureCode,
		ExitCode:          input.ExitCode,
		ExpectedRevision:  input.ExpectedRevision,
		MutationMetadata: state.MutationMetadata{
			Source:          "mcp",
			SourceExcerpt:   input.SourceText,
			ClientRequestID: input.ClientRequestID,
			CorrelationID:   input.CorrelationID,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"run": run}, nil
}

func (server *server) requestAgentApproval(ctx context.Context, request *mcp.CallToolRequest, input requestAgentApprovalInput) (*mcp.CallToolResult, any, error) {
	actor, err := server.runnerActor(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	run, err := server.state.RequestAgentApproval(ctx, actor, state.RequestApprovalInput{
		RunID:            input.RunID,
		Capability:       input.Capability,
		Reason:           input.Reason,
		ExpectedRevision: input.ExpectedRevision,
	})
	if err != nil {
		return nil, nil, err
	}
	server.notifySync(ctx, actor.ID)
	return nil, map[string]any{"run": run}, nil
}

func (server *server) notifySync(parent context.Context, excludedActorID string) {
	if server.push == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	_ = server.push.NotifySync(ctx, excludedActorID)
}

func (server *server) actor(ctx context.Context, request *mcp.CallToolRequest) (state.Actor, error) {
	if request == nil || request.Extra == nil {
		return state.Actor{}, stateauth.ErrInvalidCredential
	}
	token := bearerToken(request.Extra.Header.Get("Authorization"))
	return server.auth.Authenticate(ctx, token)
}

// reminderActor authenticates the caller of a reminder tool. Runners are
// rejected at the tool edge even though the service repeats the check.
func (server *server) reminderActor(ctx context.Context, request *mcp.CallToolRequest) (state.Actor, error) {
	actor, err := server.actor(ctx, request)
	if err != nil {
		return state.Actor{}, err
	}
	if actor.Kind == state.ActorKindRunner {
		return state.Actor{}, state.ErrForbidden
	}
	return actor, nil
}

// runnerActor gates the runner lifecycle tools (claim, report, complete,
// request approval).
func (server *server) runnerActor(ctx context.Context, request *mcp.CallToolRequest) (state.Actor, error) {
	actor, err := server.actor(ctx, request)
	if err != nil {
		return state.Actor{}, err
	}
	if actor.Kind != state.ActorKindRunner {
		return state.Actor{}, state.ErrForbidden
	}
	return actor, nil
}

// runnerOrOwnerActor gates get_execution_context: the owner may read a run
// for debugging and the iOS UI.
func (server *server) runnerOrOwnerActor(ctx context.Context, request *mcp.CallToolRequest) (state.Actor, error) {
	actor, err := server.actor(ctx, request)
	if err != nil {
		return state.Actor{}, err
	}
	if actor.Kind != state.ActorKindRunner && actor.Kind != state.ActorKindOwner {
		return state.Actor{}, state.ErrForbidden
	}
	return actor, nil
}

func (server *server) authenticateHTTP(request *http.Request) (state.Actor, error) {
	if server.auth == nil || server.state == nil {
		return state.Actor{}, errors.New("MCP server is not configured")
	}
	return server.auth.Authenticate(request.Context(), bearerToken(request.Header.Get("Authorization")))
}

func bearerToken(header string) string {
	if !strings.HasPrefix(header, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
}

func boolean(value bool) *bool {
	return &value
}
