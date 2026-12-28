package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Schedules and the agenda on pad_item (TASK-4105). They ride the `pad item
// remind` command and its subcommands on stdio, and the schedule and agenda
// routes on /mcp (dispatch_http_schedule.go). The action functions here do
// what both transports must agree on before anything is dispatched: which
// values count as "not given", and the checks on resolve and agenda.

// scheduleParamKeys are the pad_item parameters that make `remind` a schedule
// and are the members of schedule-edit.
var scheduleParamKeys = []string{"every", "start", "deadline", "window", "anchor", "audience", "tz", "floating", "day_start"}

// scheduleBoolParams are the boolean members of scheduleParamKeys; false is
// inert, as an unset flag is.
var scheduleBoolParams = map[string]bool{"floating": true, "day_start": true}

// withoutInertScheduleParams returns a copy of input with the schedule
// parameters that carry no value removed: null, a blank string, and a false
// boolean (floating, day_start). A client that pads unused optional parameters with "" must
// not be turned into a schedule, nor into an edit that clears a rule, so both
// transports read these as not provided; stdio would otherwise send --every ""
// to the CLI, where an empty value is a real one. Strings are trimmed, and a
// value of the wrong type is refused (floating and day_start are booleans,
// the rest are strings), in the order of scheduleParamKeys, so both transports answer the
// same input the same way. given reports whether any schedule parameter is
// left.
func withoutInertScheduleParams(input map[string]any) (out map[string]any, given bool, err error) {
	out = make(map[string]any, len(input))
	for k, v := range input {
		out[k] = v
	}
	for _, k := range scheduleParamKeys {
		v, present := out[k]
		if !present {
			continue
		}
		if v == nil {
			delete(out, k)
			continue
		}
		if scheduleBoolParams[k] {
			b, ok := v.(bool)
			if !ok {
				return nil, false, fmt.Errorf("%s must be a boolean, got %T", k, v)
			}
			if !b {
				delete(out, k)
			}
			continue
		}
		s, ok := v.(string)
		if !ok {
			return nil, false, fmt.Errorf("%s must be a string, got %T", k, v)
		}
		if s = strings.TrimSpace(s); s == "" {
			delete(out, k)
		} else {
			out[k] = s
		}
	}
	for _, k := range scheduleParamKeys {
		if _, present := out[k]; present {
			given = true
			break
		}
	}
	return out, given, nil
}

// remindAtGiven reports whether remind_at carries a value of any type: the
// one-shot time cannot ride with schedule parameters.
func remindAtGiven(input map[string]any) bool {
	v, ok := input["remind_at"]
	if !ok || v == nil {
		return false
	}
	s, isStr := v.(string)
	return !isStr || strings.TrimSpace(s) != ""
}

var errRemindAtWithSchedule = fmt.Errorf("remind_at uses instant syntax and cannot be combined with wall-time parameters; give the time as start (e.g. 2026-11-09T09:00)")

// actionItemRemind handles pad_item.action=remind. Both forms create commitments:
// remind_at uses the instant adapter, while schedule parameters use wall time
// (`pad item remind --start ...` on stdio, POST .../commitment on /mcp).
// Inert values are dropped first so both transports choose the same form.
func actionItemRemind(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	out, given, err := withoutInertScheduleParams(input)
	if err != nil {
		return errStructured("pad_item.remind", err), nil
	}
	if given {
		if remindAtGiven(input) {
			return errStructured("pad_item.remind", errRemindAtWithSchedule), nil
		}
		// A blank remind_at is not given: leave it out, so the CLI does not
		// read an empty --remind-at as the one-shot form beside the schedule.
		delete(out, "remind_at")
	}
	return env.Dispatch(ctx, []string{"item", "remind"}, out)
}

// actionItemScheduleEdit handles pad_item.action=schedule-edit: a PATCH, so
// only the parameters given change. An empty value is not a change, which
// means an edit cannot clear a rule or a window by sending "".
func actionItemScheduleEdit(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	out, given, err := withoutInertScheduleParams(input)
	if err != nil {
		return errStructured("pad_item.schedule-edit", err), nil
	}
	if !given {
		return errStructured("pad_item.schedule-edit", errNothingToChange), nil
	}
	return env.Dispatch(ctx, []string{"item", "remind", "edit"}, out)
}

var errNothingToChange = fmt.Errorf("nothing to change: give at least one of %s", strings.Join(scheduleParamKeys, ", "))

// actionItemScheduleDelete handles pad_item.action=schedule-delete. The CLI
// asks before it deletes and a subprocess cannot answer, so stdio passes
// --yes; the route has no prompt.
func actionItemScheduleDelete(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	out := make(map[string]any, len(input)+1)
	for k, v := range input {
		out[k] = v
	}
	out["yes"] = true
	return env.Dispatch(ctx, []string{"item", "remind", "rm"}, out)
}

// scheduleResolveStates are the resolutions of an occurrence.
var scheduleResolveStates = []string{"done", "skip", "snooze", "move", "ack"}

// actionItemScheduleResolve handles pad_item.action=schedule-resolve. The
// state picks the CLI subcommand (`item remind done|skip|snooze|move`) and the
// remote route fixes it in the body. It checks, once for both transports, the
// members the CLI treats as optional or reads for itself: occurrence_at is
// required, so a resolve never silently takes whichever occurrence is current
// when a read earlier may have shown another, and until is an RFC3339 instant
// (the CLI's wall times and durations read the caller's zone, which a remote
// caller does not have).
func actionItemScheduleResolve(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	const name = "pad_item.schedule-resolve"
	state, _ := input["state"].(string)
	if state == "ack" {
		fieldError := func(field, code, message string) (*CallToolResult, error) {
			details, _ := json.Marshal(map[string]string{"field": field, "code": code})
			return NewErrorResult(ErrorPayload{Code: ErrValidationError, Message: message, Details: details}), nil
		}
		for _, k := range []string{"until", "actual_done_at", "comment", "end_schedule", "dismiss_ended"} {
			if _, present := input[k]; present {
				return fieldError(k, "combination", k+" cannot be set with ack")
			}
		}
		raw, ok := input["occurrence_at"].(string)
		if _, present := input["occurrence_at"]; present && !ok {
			return NewErrorResult(ErrorPayload{Code: ErrInvalidBody, Message: "occurrence_at must be a string"}), nil
		}
		if strings.TrimSpace(raw) == "" {
			return fieldError("occurrence_at", "required", "occurrence_at is required")
		}
		if at, err := time.Parse(time.RFC3339, raw); err != nil || at.Nanosecond() != 0 || strings.ContainsAny(raw, ".,") {
			return fieldError("occurrence_at", "format", "occurrence_at must be a whole-second RFC3339 instant")
		}
	}

	valid := false
	for _, s := range scheduleResolveStates {
		valid = valid || s == state
	}
	if !valid {
		return errStructured(name, fmt.Errorf("state is required: one of %s", strings.Join(scheduleResolveStates, " | "))), nil
	}
	occ, _ := input["occurrence_at"].(string)
	if strings.TrimSpace(occ) == "" {
		return errStructured(name, fmt.Errorf("occurrence_at is required: the RFC3339 instant of the outstanding occurrence, as action=schedule reports it (next_occurrence.at)")), nil
	}
	if t, err := time.Parse(time.RFC3339, occ); err != nil {
		return errStructured(name, fmt.Errorf("occurrence_at %q is not an RFC3339 instant, as action=schedule reports it (next_occurrence.at)", occ)), nil
	} else if err := wholeSecond("occurrence_at", occ, t); err != nil {
		return errStructured(name, err), nil
	}
	// The optional members must be strings too: stdio would stringify a number
	// and forward it, the remote mapper would drop it.
	for _, k := range []string{"until", "comment", "actual_done_at"} {
		if v, present := input[k]; present && v != nil {
			if _, ok := v.(string); !ok {
				return errStructured(name, fmt.Errorf("%s must be a string, got %T", k, v)), nil
			}
		}
	}
	until, _ := input["until"].(string)
	needsUntil := state == "snooze" || state == "move"
	switch {
	case needsUntil && strings.TrimSpace(until) == "":
		return errStructured(name, fmt.Errorf("until is required to %s: the RFC3339 instant it re-fires or becomes due, or a bare date (YYYY-MM-DD)", state)), nil
	case needsUntil && isBareDate(until):
		// The server places a bare date at the caller's day start (TASK-4723);
		// it is forwarded unchanged on both transports.
	case needsUntil:
		if t, err := time.Parse(time.RFC3339, until); err != nil {
			return errStructured(name, fmt.Errorf("until %q is not an RFC3339 instant (2026-11-10T09:00:00Z) or a bare date (YYYY-MM-DD), which lands at the start of your day in your account time zone", until)), nil
		} else if err := wholeSecond("until", until, t); err != nil {
			return errStructured(name, err), nil
		}
	case strings.TrimSpace(until) != "":
		return errStructured(name, fmt.Errorf("until applies to snooze and move only, not %s", state)), nil
	}
	// end_schedule consents to ending an open item's schedule on its last
	// occurrence (TASK-4537): a boolean, for done and skip only, as the route
	// refuses it.
	endSchedule := false
	endScheduleSet := false
	if v, present := input["end_schedule"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return NewErrorResult(ErrorPayload{Code: ErrInvalidBody, Message: "end_schedule must be a boolean"}), nil
		}
		if needsUntil {
			details, _ := json.Marshal(map[string]string{"field": "end_schedule", "code": "combination"})
			return NewErrorResult(ErrorPayload{Code: ErrValidationError, Message: "end_schedule is for done and skip", Details: details}), nil
		}
		endSchedule = b
		endScheduleSet = true
	}
	dismissEnded := false
	if v, present := input["dismiss_ended"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return NewErrorResult(ErrorPayload{Code: ErrInvalidBody, Message: "dismiss_ended must be a boolean"}), nil
		}
		if needsUntil {
			details, _ := json.Marshal(map[string]string{"field": "dismiss_ended", "code": "combination"})
			return NewErrorResult(ErrorPayload{Code: ErrValidationError, Message: "dismiss_ended is for done and skip", Details: details}), nil
		}
		if b && endScheduleSet && !endSchedule {
			details, _ := json.Marshal(map[string]string{"field": "dismiss_ended", "code": "combination"})
			return NewErrorResult(ErrorPayload{Code: ErrValidationError, Message: "dismiss_ended cannot be combined with end_schedule: false", Details: details}), nil
		}
		dismissEnded = b
	}
	confirmPastDeadline := false
	if v, present := input["confirm_past_deadline"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return NewErrorResult(ErrorPayload{Code: ErrInvalidBody, Message: "confirm_past_deadline must be a boolean"}), nil
		}
		if b && state != "move" {
			details, _ := json.Marshal(map[string]string{"field": "confirm_past_deadline", "code": "combination"})
			return NewErrorResult(ErrorPayload{Code: ErrValidationError, Message: "confirm_past_deadline is for move", Details: details}), nil
		}
		confirmPastDeadline = b
	}
	// actual_done_at is for done, and a blank one is not given.
	actual := ""
	if a, _ := input["actual_done_at"].(string); strings.TrimSpace(a) != "" {
		actual = strings.TrimSpace(a)
		if state != "done" {
			return errStructured(name, fmt.Errorf("actual_done_at applies to done only, not %s", state)), nil
		}
		if t, err := time.Parse(time.RFC3339, actual); err != nil {
			return errStructured(name, fmt.Errorf("actual_done_at %q is not an RFC3339 instant (2026-11-08T18:30:00Z)", actual)), nil
		} else if err := wholeSecond("actual_done_at", actual, t); err != nil {
			return errStructured(name, err), nil
		}
	}
	// Only resolve's own members may reach dispatch. Tool-wide keys such as
	// role and to must never select the linked move on either transport.
	out := make(map[string]any)
	for _, k := range []string{"workspace", "ref", "comment"} {
		if v, ok := input[k]; ok {
			out[k] = v
		}
	}
	out["occurrence"] = occ
	// A blank actual_done_at is not given: leave it out for the route, and give
	// the CLI its --at only when there is a value.
	if actual != "" {
		out["actual_done_at"], out["at"] = actual, actual
	}
	if needsUntil {
		out["until"] = until
	}
	if confirmPastDeadline {
		out["confirm_past_deadline"], out["past_deadline"] = true, true
	}
	if endSchedule {
		out["end_schedule"] = true
	}
	if dismissEnded {
		out["dismiss_ended"], out["dismiss"] = true, true
	}
	return env.Dispatch(ctx, []string{"item", "remind", state}, out)
}

const defaultMCPAgendaAudience = "agent"

// actionItemAgenda handles pad_item.action=agenda. from and to are required
// RFC3339 instants on both transports (the CLI also takes a date and a day
// count; the route takes neither). With stale=true the window is replaced by the
// caller's occurrences unresolved for more than 14 days: to is refused, from
// (optional) resumes a long list, and the stale flag itself is validated here,
// once, so stdio and /mcp read it the same way. recipient chooses whose work
// the groups list: absent or blank is me (the caller), all is the workspace
// scope and is sent as no recipient on either transport, anything else is a
// user ID. audience defaults to agent on both transports (human matches the web
// UI). all_workspaces reads /api/v1/me/agenda across admitted workspaces and
// refuses an explicit workspace, a non-me recipient, and stale.
func actionItemAgenda(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	stale := false
	if v, present := input["stale"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return errStructured("pad_item.agenda", fmt.Errorf("stale must be a boolean, got %T", v)), nil
		}
		stale = b
	}
	allWorkspaces := false
	if v, present := input["all_workspaces"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return errStructured("pad_item.agenda", fmt.Errorf("all_workspaces must be a boolean, got %T", v)), nil
		}
		allWorkspaces = b
	}
	if allWorkspaces {
		if stale {
			return errStructured("pad_item.agenda", fmt.Errorf("all_workspaces cannot be combined with stale")), nil
		}
		if v, present := input["workspace"]; present && v != nil {
			s, isStr := v.(string)
			if !isStr || strings.TrimSpace(s) != "" {
				return errStructured("pad_item.agenda", fmt.Errorf("all_workspaces cannot be combined with workspace")), nil
			}
		}
		if v, present := input["recipient"]; present && v != nil {
			s, isStr := v.(string)
			if !isStr {
				return errStructured("pad_item.agenda", fmt.Errorf("recipient must be a string, got %T", v)), nil
			}
			if s = strings.TrimSpace(s); s != "" && s != "me" {
				return errStructured("pad_item.agenda", fmt.Errorf("all_workspaces cannot be combined with recipient other than me")), nil
			}
		}
	}
	if stale {
		if v, present := input["to"]; present && v != nil {
			return errStructured("pad_item.agenda", fmt.Errorf("to is not allowed with stale: it lists everything unresolved for more than 14 days; pass from to resume a long list")), nil
		}
		if v, present := input["recipient"]; present && v != nil {
			if s, isString := v.(string); !isString || strings.TrimSpace(s) != "" {
				return errStructured("pad_item.agenda", fmt.Errorf("stale lists your own occurrences; drop recipient")), nil
			}
		}
		if v, present := input["audience"]; present && v != nil {
			if s, isString := v.(string); !isString || strings.TrimSpace(s) != "" {
				return errStructured("pad_item.agenda", fmt.Errorf("stale lists every unresolved occurrence of yours; drop audience")), nil
			}
		}
		in := copyInputMap(input)
		delete(in, "to")
		delete(in, "recipient")
		delete(in, "all_workspaces")
		if v, present := in["from"]; present {
			from, isString := v.(string)
			switch {
			case v == nil || (isString && strings.TrimSpace(from) == ""):
				delete(in, "from") // not given, on both transports
			case !isString:
				return errStructured("pad_item.agenda", fmt.Errorf("from must be a string, got %T", v)), nil
			default:
				if t, err := time.Parse(time.RFC3339, from); err != nil {
					return errStructured("pad_item.agenda", fmt.Errorf("from %q is not an RFC3339 instant (2026-11-09T00:00:00Z)", from)), nil
				} else if err := wholeSecond("from", from, t); err != nil {
					return errStructured("pad_item.agenda", err), nil
				}
			}
		}
		if err := agendaTzIsText(input); err != nil {
			return errStructured("pad_item.agenda", err), nil
		}
		return env.Dispatch(ctx, []string{"item", "remind", "agenda"}, in)
	}
	for _, k := range []string{"from", "to"} {
		v, _ := input[k].(string)
		if strings.TrimSpace(v) == "" {
			return errStructured("pad_item.agenda", fmt.Errorf("%s is required: an RFC3339 instant (2026-11-09T00:00:00Z); the window is at most 92 days", k)), nil
		}
		if t, err := time.Parse(time.RFC3339, v); err != nil {
			return errStructured("pad_item.agenda", fmt.Errorf("%s %q is not an RFC3339 instant (2026-11-09T00:00:00Z)", k, v)), nil
		} else if err := wholeSecond(k, v, t); err != nil {
			return errStructured("pad_item.agenda", err), nil
		}
	}
	if err := agendaTzIsText(input); err != nil {
		return errStructured("pad_item.agenda", err), nil
	}
	recipient := "me"
	if v, present := input["recipient"]; present && v != nil {
		s, ok := v.(string)
		if !ok {
			return errStructured("pad_item.agenda", fmt.Errorf("recipient must be a string, got %T", v)), nil
		}
		if s = strings.TrimSpace(s); s != "" {
			recipient = s
		}
	}
	audience := defaultMCPAgendaAudience
	if v, present := input["audience"]; present && v != nil {
		s, ok := v.(string)
		if !ok {
			return errStructured("pad_item.agenda", fmt.Errorf("audience must be a string, got %T", v)), nil
		}
		if s = strings.TrimSpace(s); s != "" {
			if s != "human" && s != "agent" && s != "all" {
				return errStructured("pad_item.agenda", fmt.Errorf("audience must be human, agent or all")), nil
			}
			audience = s
		}
	}
	// A stale of false is not sent: stdio would pass --stale=false and the route
	// a "false" the server rejects.
	in := copyInputMap(input)
	delete(in, "stale")
	// all stays in the input: the CLI reads a missing --recipient as me, so
	// stdio needs --recipient all, and the route mapper drops it so the
	// request carries no recipient (the workspace scope) on /mcp too.
	in["recipient"] = recipient
	in["audience"] = audience
	if allWorkspaces {
		in["all_workspaces"] = true
		delete(in, "workspace")
		env.Workspace = NewWorkspaceState("")
	} else {
		delete(in, "all_workspaces")
	}
	return env.Dispatch(ctx, []string{"item", "remind", "agenda"}, in)
}

// agendaTzIsText refuses a non-string tz: tz is the only other optional member,
// and a non-string would be dropped by the route's query mapper and sent as text
// by the CLI.
func agendaTzIsText(input map[string]any) error {
	if v, present := input["tz"]; present && v != nil {
		if _, ok := v.(string); !ok {
			return fmt.Errorf("tz must be a string, got %T", v)
		}
	}
	return nil
}

func copyInputMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// isBareDate reports whether raw is a calendar date YYYY-MM-DD, the form the
// server places at the caller's day start.
func isBareDate(raw string) bool {
	_, err := time.Parse("2006-01-02", raw)
	return err == nil
}

// wholeSecond refuses an instant with a fraction of a second. The CLI formats
// instants to the second and the route keeps the fraction, so the same value
// would land on different seconds on the two transports (an until that fires
// early, an agenda bound that includes an occurrence on one and not the other).
func wholeSecond(param, raw string, t time.Time) error {
	if t.Nanosecond() != 0 {
		return fmt.Errorf("%s %q has a fraction of a second: give a whole-second instant (2026-11-09T09:00:00Z)", param, raw)
	}
	return nil
}

// renegotiateStringKeys are the string members of schedule-renegotiate. A blank
// one is not given on either transport.
var renegotiateStringKeys = []string{"reason", "scope", "deadline", "deadline_behavior", "revision"}

// actionItemScheduleRenegotiate handles pad_item.action=schedule-renegotiate:
// a preview unless preview=false, which applies the revision a preview returned.
// What both transports must agree on is decided here: types, the reason, the
// revision an apply needs, and the instant. Which members go with which scope
// is the server's to judge, and its message is returned unchanged. The CLI
// names a few members differently (--deadline-offset-days, --behavior, --apply),
// so the input also carries those flag names for stdio; the remote mapper reads
// the declared names.
func actionItemScheduleRenegotiate(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	const name = "pad_item.schedule-renegotiate"
	out := make(map[string]any, len(input)+2)
	for k, v := range input {
		out[k] = v
	}
	for _, k := range renegotiateStringKeys {
		v, present := out[k]
		delete(out, k)
		if !present || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return errStructured(name, fmt.Errorf("%s must be a string, got %T", k, v)), nil
		}
		if s = strings.TrimSpace(s); s != "" {
			out[k] = s
		}
	}
	if _, ok := out["reason"]; !ok {
		return errStructured(name, fmt.Errorf("reason is required: a deadline is renegotiated with a reason on record")), nil
	}
	// `apply` belongs to schedule-link and schedule-move, but it is also the CLI
	// flag that commits here, so it never passes through as given (BUG-5380).
	apply, applyGiven := false, false
	for _, k := range []string{"preview", "remove_deadline", "apply"} {
		v, present := out[k]
		delete(out, k)
		if !present || v == nil {
			continue
		}
		b, ok := v.(bool)
		if !ok {
			return errStructured(name, fmt.Errorf("%s must be a boolean, got %T", k, v)), nil
		}
		switch {
		case k == "preview" && !b:
			apply = true
		case k == "remove_deadline" && b:
			out["remove_deadline"] = true
		case k == "apply" && b:
			applyGiven = true
		}
	}
	if applyGiven && !apply {
		return errStructured(name, fmt.Errorf("apply is not a parameter of this action: pass preview=false and the revision a preview returned to commit")), nil
	}
	if apply {
		if _, ok := out["revision"]; !ok {
			return errStructured(name, fmt.Errorf("revision is required to apply: preview first (preview omitted or true) and pass the revision it returns")), nil
		}
		out["preview"], out["apply"] = false, true
	}
	if d, ok := out["deadline"].(string); ok {
		if t, err := time.Parse(time.RFC3339, d); err != nil {
			return errStructured(name, fmt.Errorf("deadline %q is not an RFC3339 instant (2099-01-01T09:00:00Z)", d)), nil
		} else if err := wholeSecond("deadline", d, t); err != nil {
			return errStructured(name, err), nil
		}
	}
	for _, k := range []string{"deadline_days", "deadline_secs"} {
		v, present := out[k]
		delete(out, k)
		if !present || v == nil {
			continue
		}
		if _, ok, err := intParam(map[string]any{k: v}, k); err != nil {
			return errStructured(name, err), nil
		} else if ok {
			out[k] = v
			out[strings.Replace(k, "deadline_", "deadline_offset_", 1)] = v
		}
	}
	if b, ok := out["deadline_behavior"]; ok {
		out["behavior"] = b
	}
	return env.Dispatch(ctx, []string{"item", "remind", "renegotiate"}, out)
}

// actionItemScheduleGraph keeps previews and typed graph inputs identical on
// both transports. offset-json carries the API union without dropping zeros,
// false, or unknown members that the strict API must judge itself.
func actionItemScheduleGraph(action string) ActionFn {
	return func(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
		name := "pad_item." + action
		// pad_item shares parameters across actions. Forward only this action's
		// members, before validation or CLI flag aliases can interpret them.
		keys := []string{"workspace"}
		switch action {
		case "schedule-link":
			keys = append(keys, "ref", "child", "parent_role", "child_role", "link_id", "link_offset", "cancel_policy", "reason", "revision", "apply", "preview", "acknowledge_violations")
		case "schedule-unlink":
			keys = append(keys, "link_id")
		case "schedule-move":
			keys = append(keys, "ref", "role", "to", "reason", "revision", "apply", "preview", "acknowledge_violations", "confirm_past_deadline", "scope")
		case "schedule-gate":
			keys = append(keys, "ref", "blocker", "gate_id")
		}
		out := make(map[string]any, len(keys))
		for _, k := range keys {
			if v, ok := input[k]; ok {
				out[k] = v
			}
		}
		fail := func(err error) (*CallToolResult, error) { return errStructured(name, err), nil }
		for _, k := range []string{"ref", "child", "parent_role", "child_role", "link_id", "gate_id", "blocker", "cancel_policy", "reason", "revision", "scope"} {
			v, ok := out[k]
			delete(out, k)
			if !ok || v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok {
				return fail(fmt.Errorf("%s must be a string, got %T", k, v))
			}
			if s = strings.TrimSpace(s); s != "" {
				out[k] = s
			}
		}
		for _, k := range []string{"apply", "preview", "acknowledge_violations", "confirm_past_deadline"} {
			v, ok := out[k]
			delete(out, k)
			if !ok || v == nil {
				continue
			}
			b, ok := v.(bool)
			if !ok {
				return fail(fmt.Errorf("%s must be a boolean, got %T", k, v))
			}
			out[k] = b
		}
		apply, _ := out["apply"].(bool)
		if p, ok := out["preview"].(bool); ok && !p && !apply {
			return fail(fmt.Errorf("preview=false requires apply=true; preview first and repeat its inputs"))
		}
		// False flags are absent on the CLI and the HTTP body alike.
		delete(out, "preview")
		delete(out, "apply")
		if apply {
			out["apply"] = true
		}
		if ack, _ := out["acknowledge_violations"].(bool); ack {
			out["ack_violations"] = true
		} else {
			delete(out, "acknowledge_violations")
		}
		require := func(keys ...string) error {
			for _, k := range keys {
				if _, ok := out[k]; !ok {
					return fmt.Errorf("%s is required for %s", k, action)
				}
			}
			return nil
		}
		path := []string{"item", "remind"}
		switch action {
		case "schedule-link":
			if off, ok := out["link_offset"]; ok && off != nil {
				if _, ok := off.(map[string]any); !ok {
					return fail(fmt.Errorf("link_offset must be an offset object"))
				}
				raw, err := json.Marshal(off)
				if err != nil {
					return fail(err)
				}
				out["offset_json"] = string(raw)
			}
			if _, edit := out["link_id"]; edit {
				if out["offset_json"] == nil && out["cancel_policy"] == nil {
					return fail(fmt.Errorf("link_offset or cancel_policy is required to edit a link"))
				}
				path = append(path, "link", "edit")
			} else {
				if err := require("ref", "child", "parent_role", "child_role", "offset_json"); err != nil {
					return fail(err)
				}
				out["parent_ref"], out["child_ref"] = out["ref"], out["child"]
				path = append(path, "link", "add")
			}
		case "schedule-unlink":
			if err := require("link_id"); err != nil {
				return fail(err)
			}
			path = append(path, "link", "rm")
		case "schedule-move":
			for _, k := range []string{"role", "to"} {
				v, ok := out[k]
				if !ok || v == nil {
					delete(out, k)
					continue
				}
				str, ok := v.(string)
				if !ok {
					return fail(fmt.Errorf("%s must be a string, got %T", k, v))
				}
				if strings.TrimSpace(str) == "" {
					delete(out, k)
				} else {
					out[k] = strings.TrimSpace(str)
				}
			}
			if err := require("ref", "role", "to"); err != nil {
				return fail(err)
			}
			if confirm, _ := out["confirm_past_deadline"].(bool); confirm {
				if !apply {
					return fail(fmt.Errorf("confirm_past_deadline requires apply=true"))
				}
				if out["role"] != "target" {
					return fail(fmt.Errorf("confirm_past_deadline requires role=target"))
				}
				out["past_deadline"] = true
			} else {
				delete(out, "confirm_past_deadline")
			}
			// A bare date is forwarded unchanged: the server places it at the
			// caller's day start for role target or earliest (TASK-4723) and
			// judges the role.
			if to := out["to"].(string); !isBareDate(to) {
				t, err := time.Parse(time.RFC3339, to)
				if err != nil {
					return fail(fmt.Errorf("to must be an RFC3339 instant or, for role target or earliest, a bare date (YYYY-MM-DD), which lands at the start of your day in your account time zone"))
				}
				if err = wholeSecond("to", to, t); err != nil {
					return fail(err)
				}
				out["to"] = t.UTC().Format(time.RFC3339)
			}
			path = append(path, "move")
		case "schedule-gate":
			if _, remove := out["gate_id"]; remove {
				if out["blocker"] != nil {
					return fail(fmt.Errorf("gate_id cannot be combined with blocker"))
				}
				path = append(path, "gate", "rm")
			} else {
				if err := require("ref", "blocker"); err != nil {
					return fail(err)
				}
				out["blocker_ref"] = out["blocker"]
				path = append(path, "gate", "add")
			}
		}
		return env.Dispatch(ctx, path, out)
	}
}

// actionItemScheduleForecast validates the same combinations on both transports.
func actionItemScheduleForecast(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	refuse := func(message string) (*CallToolResult, error) {
		return errStructured("pad_item.schedule-forecast", fmt.Errorf("%s", message)), nil
	}
	ref, ok := input["ref"].(string)
	if !ok || strings.TrimSpace(ref) == "" {
		return refuse("ref is required")
	}
	value, hasValue := input["forecast"]
	if hasValue {
		if _, ok := value.(string); !ok {
			return refuse("forecast must be a string")
		}
	}
	clear, hasClear := input["clear_forecast"]
	if hasClear {
		if _, ok := clear.(bool); !ok {
			return refuse("clear_forecast must be a boolean")
		}
	}
	source, hasSource := input["forecast_source"]
	if hasSource {
		if _, ok := source.(string); !ok {
			return refuse("forecast_source must be a string")
		}
	}
	if hasValue == (clear == true) || (hasClear && clear != true) {
		return refuse("exactly one of forecast or clear_forecast: true is required")
	}
	if clear == true && hasSource {
		return refuse("forecast_source requires forecast")
	}
	out := map[string]any{"ref": ref}
	if ws, ok := input["workspace"]; ok {
		out["workspace"] = ws
	}
	verb := "clear"
	if hasValue {
		verb = "set"
		out["value"] = value
		if hasSource {
			out["source"] = source
		}
	}
	return env.Dispatch(ctx, []string{"item", "remind", "forecast", verb}, out)
}

// actionItemScheduleChild selects, waives or removes a milestone child. The
// combinations are checked here so both transports refuse with the same text
// before anything is dispatched.
func actionItemScheduleChild(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	refuse := func(message string) (*CallToolResult, error) {
		return errStructured("pad_item.schedule-child", fmt.Errorf("%s", message)), nil
	}
	ref, ok := input["ref"].(string)
	if !ok || strings.TrimSpace(ref) == "" {
		return refuse("ref is required: the milestone")
	}
	child, ok := input["child"].(string)
	if !ok || strings.TrimSpace(child) == "" {
		return refuse("child is required: the child item's ref")
	}
	verb, _ := input["child_action"].(string)
	switch verb {
	case "select", "waive", "remove":
	default:
		return refuse("child_action must be one of select, waive or remove")
	}
	rawReason, hasReason := input["reason"]
	hasReason = hasReason && rawReason != nil
	out := map[string]any{"ref": ref, "child_ref": child}
	if ws, ok := input["workspace"]; ok {
		out["workspace"] = ws
	}
	if verb == "waive" {
		reason, ok := rawReason.(string)
		if !ok || strings.TrimSpace(reason) == "" {
			return refuse("reason is required for child_action waive")
		}
		out["reason"] = reason
	} else if hasReason {
		return refuse("reason is only for child_action waive")
	}
	return env.Dispatch(ctx, []string{"item", "remind", "child", verb}, out)
}

// Reopen requires an explicit identity on both transports; no implicit GET.
func actionItemScheduleReopen(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	raw, present := input["resolution_id"]
	id, ok := raw.(string)
	if present && !ok {
		return NewErrorResult(ErrorPayload{Code: ErrInvalidBody, Message: "resolution_id must be a string"}), nil
	}
	if strings.TrimSpace(id) == "" {
		return NewErrorResult(ErrorPayload{Code: ErrValidationError, Message: "resolution_id is required", Details: json.RawMessage(`{"field":"resolution_id","code":"required"}`)}), nil
	}
	out := map[string]any{"resolution": id}
	for _, key := range []string{"workspace", "ref"} {
		if v, ok := input[key]; ok {
			out[key] = v
		}
	}
	return env.Dispatch(ctx, []string{"item", "remind", "reopen"}, out)
}
