package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// routeSpec is the declarative description of a CLI→HTTP mapping.
//
// The framework supports the simple, common shape: substitute path
// placeholders from input, optionally add query-string params, and
// optionally pass selected input keys through as a flat JSON body.
// Commands that don't fit the shape (item.create's fields-rolling,
// item.move's nested overrides, item.list's path-varies-on-arg) live
// as standalone RouteMapper functions instead.
//
// All input keys are MCP property names (snake_case per TASK-964).
// Collection slugs are sent verbatim: this dispatcher runs in-process
// against the same binary, whose item handlers resolve shorthand
// server-side (exact-match-first, BUG-2578), so the raw slug both keeps
// shorthand working and avoids the client-side alias shadowing a real
// collection (BUG-2630).
type routeSpec struct {
	// method is the HTTP method (GET / POST / PATCH / DELETE).
	method string

	// pathTemplate is a path with {key} placeholders. Each placeholder
	// is required — missing values produce a clear dispatch-time error.
	// The "/api/v1/" prefix is included literally.
	pathTemplate string

	// queryParams maps URL-query parameter names to input keys. For
	// 1:1 names (input["status"] → ?status=...) just put {"status":"status"}.
	// Renames work too: {"q":"query"} produces ?q=<input.query>.
	// Empty/missing values are skipped — same behaviour the CLI gets
	// from "only set --flag if it has a value."
	queryParams map[string]string

	// numericQuery lists the INPUT keys among queryParams' values that are
	// integers (the catalog declares them "number"). buildQuery reads them
	// through numericInput, so a bool, an object or a string that is not a
	// plain decimal integer is refused naming the key; the server would
	// otherwise Atoi it, fail and silently use its default (BUG-4065, decision 5a06782e).
	// TestBUG4065_NoRouteForwardsANonNumberForANumberParam
	// walks every route against the catalog so a new numeric key cannot be
	// left off.
	numericQuery []string

	// bodyKeys lists input keys that pass through into a flat JSON
	// body. Empty-string values are omitted (matches the CLI's
	// "only-when-set" semantic). For nested or transformed bodies use
	// a standalone RouteMapper instead.
	bodyKeys []string
}

// toRouteMapper compiles spec into a RouteMapper closure.
func (s routeSpec) toRouteMapper() RouteMapper {
	method := s.method
	template := s.pathTemplate
	queryParams := s.queryParams
	numericQuery := s.numericQuery
	bodyKeys := s.bodyKeys
	return func(input map[string]any) (string, string, []byte, error) {
		path, err := expandPath(template, input)
		if err != nil {
			return "", "", nil, err
		}
		q, err := buildQuery(input, queryParams, numericQuery...)
		if err != nil {
			return "", "", nil, err
		}
		if q != "" {
			path += "?" + q
		}
		var body []byte
		if len(bodyKeys) > 0 {
			body, err = flatJSONBody(input, bodyKeys)
			if err != nil {
				return "", "", nil, err
			}
		}
		return method, path, body, nil
	}
}

// expandPath substitutes {key} placeholders in template using input.
// Each placeholder must appear as a non-empty string in input;
// otherwise expandPath returns a clear error (so the dispatcher's
// reply names the missing input rather than the agent receiving a
// confusing 404 from the handler tree).
//
// Placeholders are substituted verbatim (path-escaped). It does NOT
// normalize a collection slug: this dispatcher runs in-process against
// the same binary, whose item handlers resolve shorthand server-side
// with exact-match-first (BUG-2578), so sending the raw slug both keeps
// shorthand working AND stops an alias from shadowing a real collection
// of the same singular name (BUG-2630). No current routeSpec even uses a
// {collection}/{target_collection} path placeholder — the standalone
// item mappers build those paths directly — so this is also dead-code
// removal in the area BUG-2630 fixed.
func expandPath(template string, input map[string]any) (string, error) {
	var out strings.Builder
	out.Grow(len(template))
	for i := 0; i < len(template); {
		if template[i] != '{' {
			out.WriteByte(template[i])
			i++
			continue
		}
		end := strings.IndexByte(template[i:], '}')
		if end < 0 {
			return "", fmt.Errorf("unclosed placeholder in path template %q", template)
		}
		name := template[i+1 : i+end]
		raw, ok := input[name]
		if !ok || raw == nil {
			return "", fmt.Errorf("missing required input %q for path placeholder", name)
		}
		s, ok := raw.(string)
		if !ok {
			return "", fmt.Errorf("input %q must be a string for path placeholder, got %T", name, raw)
		}
		if s == "" {
			return "", fmt.Errorf("input %q must be non-empty for path placeholder", name)
		}
		out.WriteString(url.PathEscape(s))
		i += end + 1
	}
	return out.String(), nil
}

// buildQuery returns the URL-encoded query string for the mapping
// (without the leading '?'). Empty mapping → empty string.
//
// Numbers from JSON arrive as float64; ints with no fractional part
// emit without the .0. Booleans only emit when true (matching the
// CLI's "presence-only" treatment).
//
// BUG-4061: a number that is not a whole int64 is refused, naming the key.
// Every numeric query parameter this builds is an integer (limit, offset,
// days, budget), and the server's parsers read "1.5" as absent and use their
// default (parseDaysParam, the limit parsers), so forwarding it silently
// replaced the caller's number exactly as numericInput's truncation did.
//
// BUG-4065 (decision 5a06782e): the input keys named in numeric are
// integers. Each is read through numericInput whatever its type, so "7" and 7
// both forward 7, and a bool, an object, an array, "7.5" or "abc" is refused
// naming the key. The server's parsers Atoi these and keep their default on
// error, so forwarding them verbatim was this bug's silent default. Every
// other key keeps the switch below: a string verbatim, a bool when true.
func buildQuery(input map[string]any, mapping map[string]string, numeric ...string) (string, error) {
	if len(mapping) == 0 {
		return "", nil
	}
	q := url.Values{}
	for dst, src := range mapping {
		v, ok := input[src]
		if !ok || v == nil {
			continue
		}
		if slices.Contains(numeric, src) {
			n, _, err := numericInput(v)
			if err != nil {
				return "", fmt.Errorf("%s %w", src, err)
			}
			q.Set(dst, strconv.FormatInt(n, 10))
			continue
		}
		switch x := v.(type) {
		case string:
			if x != "" {
				q.Set(dst, x)
			}
		case bool:
			if x {
				q.Set(dst, "true")
			}
		case float64, json.Number,
			int, int8, int16, int32, int64,
			uint, uint8, uint16, uint32, uint64:
			// BUG-4065: the native integers share numericInput's checks, so a
			// uint64 above MaxInt64 is refused, not forwarded for the server
			// to default. float32 stays on formatNumber below (unreachable).
			n, _, err := numericInput(x)
			if err != nil {
				return "", fmt.Errorf("%s %w", src, err)
			}
			q.Set(dst, strconv.FormatInt(n, 10))
		default:
			// BUG-4056: float32 shares formatNumber (the integer types moved
			// to the case above in BUG-4065).
			if number, ok := formatNumber(v); ok {
				q.Set(dst, number)
			} else {
				q.Set(dst, fmt.Sprint(v))
			}
		}
	}
	if len(q) == 0 {
		return "", nil
	}
	return q.Encode(), nil
}

// flatJSONBody serializes selected input keys into a JSON object.
// Empty-string values are skipped; nil values are skipped.
//
// For more complex shapes (nested objects, key renames, custom field
// rolling) a standalone RouteMapper is the better fit — see
// mapItemCreate / mapItemMove for examples.
func flatJSONBody(input map[string]any, keys []string) ([]byte, error) {
	body := map[string]any{}
	for _, k := range keys {
		v, ok := input[k]
		if !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		body[k] = v
	}
	return json.Marshal(body)
}

// initRouteTable replaces the seed routeTable from TASK-965 with the
// expanded TASK-966 set: framework-driven routeSpecs for the simple
// commands plus standalone RouteMappers for the few that have
// non-trivial shape.
//
// Every entry here corresponds to a leaf command in the cmdhelp
// document that survives DefaultExcludes filtering. Commands not in
// the table reach Dispatch only when an MCP client invokes them
// directly (the registry advertises the full surface) — those
// produce a clear "not yet implemented over HTTP transport" error.
func init() {
	routeTable = map[string]RouteMapper{
		"chat list":  routeSpec{method: http.MethodGet, pathTemplate: "/api/v1/me/conversations"}.toRouteMapper(),
		"chat inbox": routeSpec{method: http.MethodGet, pathTemplate: "/api/v1/me/chat/unread", queryParams: map[string]string{"agent": "agent"}}.toRouteMapper(),
		// The cross-workspace needs-you inbox (TASK-4643); not-mine and restore are special routes.
		"needs list": routeSpec{method: http.MethodGet, pathTemplate: "/api/v1/me/needs", queryParams: map[string]string{"view": "view", "workspace": "workspace", "cursor": "cursor", "limit": "limit"}, numericQuery: []string{"limit"}}.toRouteMapper(),
		// --- Item CRUD-ish ---
		"item create": mapItemCreate,
		"item show": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}",
		}.toRouteMapper(),
		// PLAN-3598: the item's brief. The CLI's --format json prints the
		// same body verbatim.
		"item context": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/context",
			queryParams:  map[string]string{"intent": "intent", "role": "role", "budget": "budget"},
			numericQuery: []string{"budget"},
		}.toRouteMapper(),
		"item delete": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}",
		}.toRouteMapper(),
		"item restore": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/restore",
		}.toRouteMapper(),
		// "item list" is deliberately ABSENT: it dispatches via the
		// hand-written dispatchItemList (BUG-2305) so the response can
		// be projected to summaries — a RouteMapper cannot transform
		// responses. mapItemList below is still its URL builder.
		"item move":   mapItemMove,
		"item search": mapItemSearch,

		// --- Artifact export / import (PLAN artifact, Phase 5) ---
		// `item export` is a plain path-param GET — same shape as `item
		// show` — that returns the portable artifact bytes (YAML
		// frontmatter + Markdown body). The catalog action forces
		// `output=-` for the stdio/exec path so the CLI streams to
		// stdout; over HTTP that flag is meaningless (the endpoint just
		// returns the artifact in the response body), so the mapper
		// ignores `output` entirely and relies on the route below.
		//
		// `item import` POSTs the raw artifact text to the workspace's
		// import-artifact endpoint with Content-Type text/markdown — the
		// same raw-body shape parseArtifactRequest reads. Because the
		// RouteMapper contract only carries a JSON-ish []byte body (and
		// buildHTTPRequest stamps application/json on every body), import
		// can't ride the routeTable: it needs a non-JSON content type and
		// a verbatim (un-marshalled) body. So it's a special-case method
		// on the dispatcher (dispatchItemImport) handled in the switch in
		// dispatch_http.go, mirroring item.note / project.standup.
		"item export": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/export",
		}.toRouteMapper(),

		// --- Comments ---
		"item comment": mapItemComment,
		"item comments": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/comments",
		}.toRouteMapper(),
		// TASK-2695: the item-scoped route, so the comment-is-on-ref check
		// is the server's on this transport as on the CLI's. Delete is a
		// special route (dispatchItemCommentDelete) for its 204.
		"item comment-edit": mapItemCommentEdit,

		// `item backlinks` (BUG-2304) — the reverse [[...]] index
		// (PLAN-1593). The CLI's --format json emits the endpoint's
		// response array verbatim (cmd/pad/cmd_item.go backlinksCmd), so
		// a plain GET reproduces the stdio shape; the handler resolves
		// refs and slugs alike (ResolveItemIncludeDeleted) and applies
		// the same default/clamp to limit that the CLI relies on.
		"item backlinks": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/backlinks",
			queryParams:  map[string]string{"limit": "limit", "offset": "offset"},
			numericQuery: []string{"limit", "offset"},
		}.toRouteMapper(),

		// --- Read-only workspace surfaces ---
		"project dashboard": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/dashboard",
		}.toRouteMapper(),

		// `project report` (BUG-2304) — windowed throughput report
		// (PLAN-1628). The CLI's --format json prints the endpoint's
		// JSON verbatim (cmd/pad/cmd_project.go reportCmd), so a plain
		// GET with the two filter params reproduces the stdio shape.
		"project report": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/report",
			queryParams:  map[string]string{"window": "window", "collections": "collections"},
		}.toRouteMapper(),

		// `project catch-up` (TASK-4035) — the caller's own digest. A plain
		// GET with no params: the endpoint never writes, and the cursor
		// moves only through PUT /me/seen, which no route here maps
		// (decision 380aa793).
		"project catch-up": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/catch-up",
		}.toRouteMapper(),

		// `project activity` (TASK-2018) — non-streaming, bounded
		// snapshot of the enriched workspace activity feed. The endpoint
		// applies the limit + actor + since filters server-side, so all
		// three forward as query params and behave identically on the CLI,
		// local stdio MCP, and this cloud HTTP path.
		"project activity": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/activity",
			queryParams:  map[string]string{"limit": "limit", "actor": "actor", "since": "since"},
			numericQuery: []string{"limit"},
		}.toRouteMapper(),

		// `pad bootstrap` shells out to `pad_meta.action=bootstrap` and
		// to the pad://workspace/{ws}/bootstrap resource on local stdio.
		// For pad-cloud's HTTP MCP path this maps to the canonical
		// bootstrap endpoint (PLAN-1377 / TASK-1380). Without this entry
		// the cloud MCP path returns "not yet implemented over HTTP
		// transport" for the advertised action.
		"bootstrap": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/agent/bootstrap",
			queryParams:  map[string]string{"role": "role"},
		}.toRouteMapper(),

		// Playbook surface (PLAN-1377 / TASK-1381). list / show / run
		// — same shape as the CLI on local stdio dispatches via
		// ExecDispatcher, and the routeTable entries here let cloud
		// MCP dispatch the same actions in-process. `run` carries the
		// args/raw_args payload in the JSON body so the strict parser
		// fires server-side.
		"playbook list": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/playbooks",
		}.toRouteMapper(),
		"playbook show": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/playbooks/{ref}",
		}.toRouteMapper(),
		"playbook run": mapPlaybookRun,
		// match (TASK-3120) — a plain POST with a flat {text} body; no
		// custom shaping needed, unlike run's args/raw_args juggling.
		"playbook match": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{workspace}/playbooks/match",
			bodyKeys:     []string{"text"},
		}.toRouteMapper(),

		// Library single-entry lookup (PLAN-1560 / TASK-1561 endpoint,
		// TASK-1563 MCP wiring). Workspace-free — the library is global.
		// list/activate stay as explicit cases in dispatch_http.go (they
		// compose multiple endpoints / mutate); get is a clean GET so a
		// routeSpec covers it.
		"library get": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/library/entry",
			queryParams:  map[string]string{"title": "title"},
		}.toRouteMapper(),

		"collection list": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/collections",
		}.toRouteMapper(),
		"collection update": mapCollectionUpdate,
		"collection delete": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: "/api/v1/workspaces/{workspace}/collections/{slug}",
		}.toRouteMapper(),
		// TASK-2189: archive is now reversible, by an agent too.
		"collection archived": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/archived-collections",
		}.toRouteMapper(),
		"collection restore": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{workspace}/archived-collections/{slug}/restore",
		}.toRouteMapper(),
		"role list": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/agent-roles",
		}.toRouteMapper(),
		"workspace members": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/members",
		}.toRouteMapper(),

		// --- Stars (TASK-968 follow-up) ---
		// `item star`/`unstar` use the item's slug-or-ref directly in
		// the URL — handleStarItem calls store.ResolveItem which
		// accepts UUIDs, slugs, AND issue refs (TASK-5), so no prefetch
		// is needed. Same shape as `item show`/`item delete`.
		"item star": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/star",
		}.toRouteMapper(),
		"item unstar": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/star",
		}.toRouteMapper(),
		// `--all` becomes `?include_terminal=true` on the listing
		// endpoint to surface starred items even when they're in a
		// terminal status. Without --all, the handler hides them.
		"item starred": mapItemStarred,

		// --- Reminders (IDEA-2641) ---
		// `item remind` takes the item's slug-or-ref in the URL, same as
		// star/show/delete — handleCreateItemReminder resolves through
		// store.ResolveItem, which accepts UUIDs, slugs and issue refs.
		// `item ack` addresses the REMINDER instead: an item can carry
		// several, so the id is the only thing that names one.
		// TASK-4105: with a schedule parameter it creates a schedule instead
		// (dispatch_http_schedule.go); without one it is the route it always was.
		"item remind": mapItemRemind,
		"item remind show": routeSpec{
			method:       http.MethodGet,
			pathTemplate: itemSchedulePathTemplate,
		}.toRouteMapper(),
		"item remind edit":           mapItemScheduleEdit,
		"item remind forecast set":   routeSpec{method: http.MethodPut, pathTemplate: itemSchedulePathTemplate + "/forecast", bodyKeys: []string{"value", "source"}}.toRouteMapper(),
		"item remind forecast clear": routeSpec{method: http.MethodDelete, pathTemplate: itemSchedulePathTemplate + "/forecast"}.toRouteMapper(),
		"item remind child select":   mapMilestoneChild("child"),
		"item remind child waive":    mapMilestoneChild("waiver"),
		"item remind child remove":   routeSpec{method: http.MethodDelete, pathTemplate: itemMilestoneChildPath}.toRouteMapper(),
		"item remind rm": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: itemSchedulePathTemplate,
		}.toRouteMapper(),
		"item remind dismiss": routeSpec{
			method:       http.MethodPost,
			pathTemplate: itemSchedulePathTemplate + "/dismiss-ended",
		}.toRouteMapper(),
		"item remind ack":         mapScheduleResolve("ack"),
		"item remind reopen":      mapScheduleReopen,
		"item remind done":        mapScheduleResolve("done"),
		"item remind skip":        mapScheduleResolve("skip"),
		"item remind snooze":      mapScheduleResolve("snooze"),
		"item remind move":        mapScheduleMove,
		"item remind renegotiate": mapScheduleRenegotiate,
		"item remind link add":    mapScheduleLink(false),
		"item remind link edit":   mapScheduleLink(true),
		"item remind link list":   routeSpec{method: http.MethodGet, pathTemplate: itemSchedulePathTemplate + "/links"}.toRouteMapper(),
		"item remind link rm":     routeSpec{method: http.MethodDelete, pathTemplate: "/api/v1/workspaces/{workspace}/commitment-links/{link_id}"}.toRouteMapper(),
		"item remind gate add":    routeSpec{method: http.MethodPost, pathTemplate: itemSchedulePathTemplate + "/gates", bodyKeys: []string{"blocker"}}.toRouteMapper(),
		"item remind gate list":   routeSpec{method: http.MethodGet, pathTemplate: itemSchedulePathTemplate + "/gates"}.toRouteMapper(),
		"item remind gate rm":     routeSpec{method: http.MethodDelete, pathTemplate: "/api/v1/workspaces/{workspace}/commitment-gates/{gate_id}"}.toRouteMapper(),
		"item remind agenda":      mapAgenda,
		"item ack": func(input map[string]any) (string, string, []byte, error) {
			path := "/api/v1/workspaces/{workspace}/reminders/{reminder_id}/ack"
			if ref, _ := input["ref"].(string); ref != "" {
				path = "/api/v1/workspaces/{workspace}/items/{ref}/reminders/ack"
			}
			return (routeSpec{method: http.MethodPost, pathTemplate: path}).toRouteMapper()(input)
		},
		// TASK-3611: list an item's reminders, and disarm one by id.
		"item reminders": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/reminders",
		}.toRouteMapper(),
		"item unremind": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: "/api/v1/workspaces/{workspace}/reminders/{reminder_id}",
		}.toRouteMapper(),

		// --- Execution lease (#1221) ---
		// `item claim` needs a custom mapper: the catalog's `ttl` is a Go
		// duration (the CLI flag's vocabulary) while the handler's body
		// takes ttl_seconds. `item release` fits the declarative shape.
		"item claim": mapItemClaim,
		// PLAN-3578: content-anchored patch writes.
		// BUG-4065: validates expected_seq and each edit's line_hint
		// before forwarding; see mapItemPatch.
		"item patch": mapItemPatch,
		"item release": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/release",
			bodyKeys:     []string{"holder"},
		}.toRouteMapper(),

		// --- Roles (admin) ---
		"role create": mapRoleCreate,
		"role update": mapRoleUpdate,
		"role delete": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: "/api/v1/workspaces/{workspace}/agent-roles/{slug}",
		}.toRouteMapper(),
		"role park":   mapRolePark,
		"role unpark": mapRoleUnpark,

		// --- Webhooks (admin) ---
		"webhook list": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/webhooks",
		}.toRouteMapper(),
		"webhook create": mapWebhookCreate,
		"webhook delete": routeSpec{
			method:       http.MethodDelete,
			pathTemplate: "/api/v1/workspaces/{workspace}/webhooks/{id}",
		}.toRouteMapper(),
		"webhook test": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{workspace}/webhooks/{id}/test",
		}.toRouteMapper(),

		// --- Auth ---
		// `auth whoami` is global (not workspace-scoped) — the
		// /api/v1/auth/me endpoint returns the requesting user's
		// profile. Useful as an early sanity check for an MCP client
		// that's just authenticated.
		"auth whoami": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/auth/me",
		}.toRouteMapper(),
		// `auth claim-link` (pad_meta claim-link, TASK-4944) rotates the
		// caller's own claim link; global, no body. Anyone but an
		// unclaimed account gets 404, mapped to account_not_unclaimed.
		"auth claim-link": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/agent-signup/claim-link",
		}.toRouteMapper(),

		// --- Workspace surfaces ---
		// `workspace list` lists workspaces visible to the requesting
		// user (admins see all; everyone else sees their memberships).
		"workspace list": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces",
		}.toRouteMapper(),
		"workspace storage": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/{workspace}/storage/usage",
		}.toRouteMapper(),
		// `workspace audit-log` hits the GLOBAL /api/v1/audit-log
		// endpoint (admin-only) — the CLI command's "workspace" prefix
		// is naming convention, not URL scoping. The handler accepts a
		// `?workspace=<id>` query param to scope when desired; the CLI
		// doesn't pass it by default, so we don't either (the
		// dispatcher's `workspace` input remains injected for
		// session-default purposes but isn't auto-forwarded — agents
		// can pass an explicit `workspace` param to scope if they want).
		"workspace audit-log": mapWorkspaceAuditLog,
		"workspace invite":    mapWorkspaceInvite,
		// PLAN-1519 / TASK-1521 / IDEA-1517 §1 + §4: workspace lifecycle
		// over MCP. `create` POSTs to /api/v1/workspaces; the handler's
		// auto-add side effect uses the request context's OAuth identity
		// (WithMCPTokenIdentity) to insert into oauth_connection_workspaces
		// when may_create_workspaces=true. That same identity now also
		// DECIDES the call: with may_create_workspaces=false the handler
		// 403s before creating anything (IDEA-2756). `claim` POSTs to
		// /api/v1/oauth/claim with the same payload shape.
		"workspace create": mapWorkspaceCreate,
		"workspace claim":  mapWorkspaceClaim,
		"workspace rename": mapWorkspaceRename,
		// TASK-1973: workspace soft-delete recovery over MCP. `deleted`
		// GETs the caller's soft-deleted workspaces still inside the
		// restore window (no path params — the endpoint scopes to the
		// requesting user). `restore` POSTs to the target workspace's
		// {slug} (the deleted workspace, passed as the `slug` input —
		// NOT the session `workspace` param) with an empty body. Mirrors
		// the CLI client's /workspaces/deleted + /workspaces/{slug}/restore.
		"workspace deleted": routeSpec{
			method:       http.MethodGet,
			pathTemplate: "/api/v1/workspaces/deleted",
		}.toRouteMapper(),
		"workspace restore": routeSpec{
			method:       http.MethodPost,
			pathTemplate: "/api/v1/workspaces/{slug}/restore",
		}.toRouteMapper(),

		// --- TASK-968 follow-up: project intelligence + admin extras ---
		// `project next` returns the full dashboard JSON — same shape the
		// CLI's `--format json` output emits (cmd/pad/main.go nextCmd
		// returns dashJSON verbatim). `ready` and `stale` get custom
		// dispatchers because their CLI JSON output is `{count, results}`
		// post-filter, not the raw dashboard.
		// `project next` is dispatched as a method on
		// HTTPHandlerDispatcher (see dispatch_http.go's switch) so it
		// can fetch the dashboard then slice to suggested_next only —
		// matching the CLI behaviour after BUG-987 bug 6's fix.
		// Routing this entry to the bare /dashboard endpoint would
		// re-introduce the full-dashboard regression on the HTTP
		// transport.

		// --- Admin: collections ---
		"collection create": mapCollectionCreate,

		// --- Admin: library ---
		// `library list` is global (no workspace) — composes the
		// /convention-library and /playbook-library endpoints based on
		// --type. Custom dispatcher because the response is composed
		// from multiple endpoints when --type is unset.
	}
}

// mapCollectionCreate dispatches `pad collection create <name>
// [--fields key:type[:opts]; ...] [--icon ...] [--description ...]
// [--layout ...] [--default-view ...] [--board-group-by ...]`.
//
// POST /api/v1/workspaces/{ws}/collections with body matching
// models.CollectionCreate. Mirrors the CLI's DSL parsing in
// cmd/pad/main.go's collectionsCreateCmd:
//
//   - Split --fields on `;`, then each on `:` (max 3 parts):
//     `key:type[:opts]` where opts are comma-separated.
//   - Auto-fill Label as title-cased(key with `_` → ` `).
//   - First select-typed `status` field is marked required + default
//     (matches CLI; the handler also enforces this on its side).
//   - Layout defaults to "fields-primary"; default_view to "board";
//     board_group_by to "status" (matches CLI's flag defaults).
//
// Schema and Settings are JSON-encoded into strings before the POST
// because CollectionCreate.Schema and .Settings are `string`-typed
// columns the handler decodes downstream.
func mapCollectionCreate(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	name, _ := input["name"].(string)
	if name == "" {
		return "", "", nil, fmt.Errorf("name is required")
	}

	dsl, _ := input["fields"].(string)
	rawSchema, hasSchema := input["schema"]
	// Normalize "schema present but empty" — null and empty string — to
	// absent. Without this, MCP clients sending `schema: null` (or `""`)
	// while also setting `fields` would hit the mutually-exclusive guard,
	// even though the CLI side treats an empty --schema value as a
	// fall-through to --fields. Keeps the two transports symmetric.
	if hasSchema {
		switch v := rawSchema.(type) {
		case nil:
			hasSchema = false
		case string:
			if strings.TrimSpace(v) == "" {
				hasSchema = false
			}
		}
	}
	if hasSchema && dsl != "" {
		return "", "", nil, fmt.Errorf("fields and schema are mutually exclusive")
	}

	var schemaJSON []byte
	if hasSchema {
		// Schema may arrive as a map (typed object param), as a string
		// (agent passed a stringified JSON), or — defensively — as nil
		// when omitted but the key was still set.
		encoded, err := encodeSchemaForBody(rawSchema)
		if err != nil {
			return "", "", nil, err
		}
		schemaJSON = encoded
	} else {
		schema, err := parseCollectionFieldsDSL(dsl)
		if err != nil {
			return "", "", nil, fmt.Errorf("parse --fields: %w", err)
		}
		b, err := json.Marshal(schema)
		if err != nil {
			return "", "", nil, fmt.Errorf("encode schema: %w", err)
		}
		schemaJSON = b
	}

	layout, _ := input["layout"].(string)
	if layout == "" {
		layout = "fields-primary"
	}
	defaultView, _ := input["default_view"].(string)
	if defaultView == "" {
		defaultView = "board"
	}
	boardGroupBy, _ := input["board_group_by"].(string)
	if boardGroupBy == "" {
		boardGroupBy = "status"
	}
	settings := map[string]any{
		"layout":         layout,
		"default_view":   defaultView,
		"board_group_by": boardGroupBy,
	}
	if v, _ := input["new_items"].(string); v != "" {
		settings["new_items"] = v
	}
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode settings: %w", err)
	}

	payload := map[string]any{
		"name":     name,
		"schema":   string(schemaJSON),
		"settings": string(settingsJSON),
	}
	if v, _ := input["icon"].(string); v != "" {
		payload["icon"] = v
	}
	if v, _ := input["description"].(string); v != "" {
		payload["description"] = v
	}
	if v, ok := input["tracks_work"].(bool); ok { // PLAN-3535
		payload["tracks_work"] = v
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/collections"
	return http.MethodPost, urlPath, body, nil
}

// parseCollectionFieldsDSL parses the CLI's --fields DSL into a
// {fields: [...]} map ready for json.Marshal. Empty input returns an
// empty Fields slice (the handler accepts that — collections without
// custom fields are valid).
//
// Matches cmd/pad/main.go's collectionsCreateCmd parsing exactly:
//
//   - Splits on `;`. Whitespace and empty entries between are skipped.
//   - Each entry splits on `:` (max 3 parts).
//   - Fewer than 2 parts → error (caller wraps as "parse --fields").
//   - Third part splits on `,` for select options.
//   - status select gets required:true + default := first option.
//
// Lives here so the MCP collection.create surface stays in lockstep
// with the CLI without an internal/cli or cmd/pad import.
func parseCollectionFieldsDSL(dsl string) (map[string]any, error) {
	type fieldDef struct {
		Key      string   `json:"key"`
		Label    string   `json:"label"`
		Type     string   `json:"type"`
		Options  []string `json:"options,omitempty"`
		Required bool     `json:"required,omitempty"`
		Default  string   `json:"default,omitempty"`
	}
	out := map[string]any{"fields": []fieldDef{}}
	if dsl == "" {
		return out, nil
	}

	fields := []fieldDef{}
	for _, raw := range strings.Split(dsl, ";") {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		parts := strings.SplitN(f, ":", 3)
		if len(parts) < 2 {
			return nil, fmt.Errorf("invalid field definition %q (expected key:type[:options])", f)
		}
		fd := fieldDef{
			Key:   parts[0],
			Label: titleCaseLabel(parts[0]),
			Type:  parts[1],
		}
		if len(parts) == 3 && parts[2] != "" {
			fd.Options = strings.Split(parts[2], ",")
		}
		if fd.Type == "select" && fd.Key == "status" {
			fd.Required = true
			if len(fd.Options) > 0 {
				fd.Default = fd.Options[0]
			}
		}
		fields = append(fields, fd)
	}
	out["fields"] = fields
	return out, nil
}

// encodeSchemaForBody converts a `schema` MCP input value into a
// JSON-encoded CollectionSchema string suitable for the create-collection
// HTTP body's `schema` field. Accepts either a structured object (the
// typical typed-param shape an MCP client sends) or a string containing
// inline JSON (fallback for clients that can't construct typed objects).
//
// Backfills missing `label` values on each field using the same
// Title-Case-of-key heuristic as the CLI (`cmd/pad/main.go`'s
// collectionSchemaJSONFromFlags) so a schema constructed in either
// surface renders identically in the web UI.
func encodeSchemaForBody(raw any) ([]byte, error) {
	if raw == nil {
		return json.Marshal(models.CollectionSchema{})
	}
	var blob []byte
	switch t := raw.(type) {
	case string:
		blob = []byte(t)
	default:
		b, err := json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("encode schema: %w", err)
		}
		blob = b
	}

	var schema models.CollectionSchema
	if err := json.Unmarshal(blob, &schema); err != nil {
		return nil, fmt.Errorf("invalid schema JSON: %w", err)
	}
	for i := range schema.Fields {
		if schema.Fields[i].Label == "" && schema.Fields[i].Key != "" {
			schema.Fields[i].Label = titleCaseLabel(schema.Fields[i].Key)
		}
	}
	return json.Marshal(schema)
}

// titleCaseLabel converts a snake_case key into a Title Case label
// the same way the CLI does ("due_date" → "Due Date"). Avoids
// pulling in golang.org/x/text/cases for a one-line transformation.
func titleCaseLabel(key string) string {
	parts := strings.Split(strings.ReplaceAll(key, "_", " "), " ")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// mapItemStarred dispatches `pad item starred [--all]`.
//
// GET /api/v1/workspaces/{ws}/starred?include_terminal=true when
// --all is set. Without --all the default behaviour hides terminal-
// status items (done/completed/etc.) — matches handleListStarredItems'
// query-param treatment.
func mapItemStarred(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	q := url.Values{}
	if all, _ := input["all"].(bool); all {
		q.Set("include_terminal", "true")
	}
	// actionItemStarred always sets it, one past the MCP cap (BUG-3790).
	n, ok, err := intParam(input, "limit")
	if err != nil {
		return "", "", nil, err
	}
	if ok && int(n) > 0 {
		q.Set("limit", strconv.Itoa(int(n)))
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/starred"
	if len(q) > 0 {
		urlPath += "?" + q.Encode()
	}
	return http.MethodGet, urlPath, nil, nil
}

// itemPatchRoute is the declarative half of `item patch` (PLAN-3578).
var itemPatchRoute = routeSpec{
	method:       http.MethodPost,
	pathTemplate: "/api/v1/workspaces/{workspace}/items/{ref}/patch",
	bodyKeys:     []string{"edits", "expected_seq", "undo", "op_key"},
}.toRouteMapper()

// mapItemPatch is itemPatchRoute with its two numeric inputs validated here
// (BUG-4065, folded from BUG-4061, decision 63360424). They used to be
// forwarded raw, so a fraction or a non-number answered the server decode's
// 400 bad_request rather than validation_failed naming the field. A string
// expected_seq gets numericInput's rule here, as on update, so "123" is a
// guarded write. Each edit's line_hint is checked the same way; an edit that
// is not an object is left for the server to refuse, since its shape is the
// server's to define. The caller's input map is not modified.
func mapItemPatch(input map[string]any) (string, string, []byte, error) {
	in := make(map[string]any, len(input))
	for k, v := range input {
		in[k] = v
	}
	seq, ok, err := itemExpectedSeqParam(input)
	if err != nil {
		return "", "", nil, err
	}
	if ok {
		in["expected_seq"] = seq
	}
	if edits, isList := input["edits"].([]any); isList {
		out, err := editsWithLineHints(edits)
		if err != nil {
			return "", "", nil, err
		}
		in["edits"] = out
	}
	return itemPatchRoute(in)
}

// editsWithLineHints returns a copy of a patch's edits with each object edit's
// line_hint read through intParam (numericInput's rule) and replaced by its
// int64. A refusal names the edit, e.g. `line_hint must be a whole number, got
// the string "010" (in edits[0])`. An edit that is not an object is left as it
// is, for the server or the CLI to refuse, since its shape is theirs to
// define; a null line_hint is absent and left as it is. Neither edits nor any
// edit in it is modified: a changed edit is a copy.
//
// Both transports call it (BUG-4082): remote's mapItemPatch, where the loop
// was inline (BUG-4065), and stdio's patch action, which used to forward edits
// to the CLI unread, so a string hint was refused there where remote coerced
// it, and a JSON number of 2^53 or more, already rounded by the decoder,
// reached bodypatch as a line number.
func editsWithLineHints(edits []any) ([]any, error) {
	out := make([]any, len(edits))
	for i, e := range edits {
		out[i] = e
		edit, isObj := e.(map[string]any)
		if !isObj {
			continue
		}
		hint, present, err := intParam(edit, "line_hint")
		if err != nil {
			return nil, fmt.Errorf("%w (in edits[%d])", err, i)
		}
		if present {
			copied := make(map[string]any, len(edit))
			for k, v := range edit {
				copied[k] = v
			}
			copied["line_hint"] = hint
			out[i] = copied
		}
	}
	return out, nil
}

// mapItemClaim dispatches `pad item claim <ref> [--holder] [--ttl]`.
//
// POST /api/v1/workspaces/{ws}/items/{ref}/claim with an optional body
// matching handlers_item_lease.go's itemLeaseInput. The catalog's `ttl`
// param is a Go duration string on BOTH transports — that is the CLI
// flag's own vocabulary, and stdio's BuildCLIArgs passes it straight to
// `--ttl` — so this mapper owns the duration→ttl_seconds conversion the
// CLI does client-side. A malformed or non-positive ttl is refused HERE,
// naming the input, rather than sent as ttl_seconds:0 for the server to
// default silently — a typo must not become a 15-minute lease.
// With neither option set, no body is sent (the handler treats an
// absent body as all-defaults).
func mapItemClaim(input map[string]any) (string, string, []byte, error) {
	path, err := expandPath("/api/v1/workspaces/{workspace}/items/{ref}/claim", input)
	if err != nil {
		return "", "", nil, err
	}
	bodyFields := map[string]any{}
	if holder, _ := input["holder"].(string); holder != "" {
		bodyFields["holder"] = holder
	}
	if raw, ok := input["ttl"]; ok && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return "", "", nil, fmt.Errorf("ttl must be a duration string (e.g. 15m, 1h), got %T", raw)
		}
		if s != "" {
			d, err := time.ParseDuration(s)
			if err != nil {
				return "", "", nil, fmt.Errorf("invalid ttl %q: %v (use Go durations, e.g. 15m, 1h)", s, err)
			}
			if d <= 0 {
				return "", "", nil, fmt.Errorf("ttl must be positive, got %s", d)
			}
			// Whole seconds cross the wire. A positive sub-second ttl
			// would truncate to 0, which the server reads as "absent"
			// and defaults to 15m — refuse it here instead.
			if d < time.Second {
				return "", "", nil, fmt.Errorf("ttl must be at least 1s, got %s", d)
			}
			bodyFields["ttl_seconds"] = int(d.Seconds())
		}
	}
	if raw, ok := input["ignore_park"]; ok && raw != nil {
		b, ok := raw.(bool)
		if !ok {
			return "", "", nil, fmt.Errorf("ignore_park must be a boolean, got %T", raw)
		}
		if b {
			path += "?ignore_park=true"
		}
	}
	if len(bodyFields) == 0 {
		return http.MethodPost, path, nil, nil
	}
	body, err := json.Marshal(bodyFields)
	if err != nil {
		return "", "", nil, err
	}
	return http.MethodPost, path, body, nil
}

// mapCollectionUpdate dispatches `pad collection update <slug>
// [--name ...] [--icon ...] [--description ...] [--prefix ...]
// [--schema ...] [--fields ...] [--sort-order ...]`.
//
// PATCH /api/v1/workspaces/{ws}/collections/{slug} with a body matching
// models.CollectionUpdate. Only the keys actually present on `input`
// are included — every CollectionUpdate field is a pointer, so omitted
// fields preserve the existing value server-side.
//
// `schema` is the awkward one: the catalog declares it as a JSON object
// for MCP ergonomics (agents send `{"fields":[...]}` as a nested
// object), but CollectionUpdate.Schema is *string. The
// CollectionUpdate UnmarshalJSON does NOT do the object→string
// coercion for schema (only for settings — see collection.go:140).
// So we re-marshal an object input here to its JSON-string form
// before sending. This is symmetric to what the CLI does via
// collectionSchemaJSONFromFlags.
func mapCollectionUpdate(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	slug, _ := input["slug"].(string)
	if slug == "" {
		return "", "", nil, fmt.Errorf("slug is required")
	}

	payload := map[string]any{}
	// String fields use KEY PRESENCE (not "v != \"\"") because every
	// CollectionUpdate field is a pointer server-side, and the store
	// honors *string("") as "clear this column" (collections.go:271+).
	// The CLI's --icon "" / --description "" flag help advertises this
	// behavior; the MCP HTTP path must preserve it; filtering out empty strings
	// regressed this.
	for _, key := range []string{"name", "icon", "description", "prefix"} {
		v, ok := input[key]
		if !ok || v == nil {
			continue
		}
		// Coerce string-typed input only — non-string values in these
		// keys are programmer error and we'd rather the server reject
		// the body than silently mishandle it.
		if s, ok := v.(string); ok {
			payload[key] = s
		}
	}
	// BUG-4065: validated here, so a fraction, a string that is not a
	// plain integer or any other type answers validation_failed naming
	// sort_order, not the server decode's 400 bad_request. CollectionUpdate.
	// SortOrder is *int; the whole int64 is forwarded.
	if so, ok, err := intParam(input, "sort_order"); err != nil {
		return "", "", nil, err
	} else if ok {
		payload["sort_order"] = so
	}
	// schema vs fields: the catalog advertises both forms as mutually
	// exclusive (matching `pad collection create`/`update`). The CLI
	// resolves them via collectionSchemaJSONFromFlags; we mirror that
	// resolution here so HTTP MCP callers get parity.
	//
	// Normalize empty inputs as absent BEFORE checking exclusivity so
	// optional empty params (`schema:null`, `schema:""`) don't block a
	// legitimate `fields=...` update. Mirrors the relaxed handling on
	// collection create.
	rawSchema, hasSchema := input["schema"]
	if rawSchema == nil {
		hasSchema = false
	} else if s, ok := rawSchema.(string); ok && s == "" {
		hasSchema = false
	}
	rawFields, _ := input["fields"].(string)
	if hasSchema && rawFields != "" {
		return "", "", nil, fmt.Errorf("fields and schema are mutually exclusive")
	}
	switch {
	case hasSchema:
		// Reuse the encoder collection-create uses (dispatch_http_routes.go:418).
		// Backfills missing field labels via the Title-Case-of-key heuristic and
		// validates the schema shape before sending — catches malformed objects
		// at the boundary instead of letting the server return a 400.
		encoded, err := encodeSchemaForBody(rawSchema)
		if err != nil {
			return "", "", nil, err
		}
		payload["schema"] = string(encoded)
	case rawFields != "":
		schemaJSON, err := collections.FieldsDSLToSchemaJSON(rawFields)
		if err != nil {
			return "", "", nil, fmt.Errorf("parse fields DSL: %w", err)
		}
		payload["schema"] = schemaJSON
	}
	// PLAN-3535: the typed member, merged into the stored settings
	// server-side, so the rest of settings is untouched.
	if v, ok := input["tracks_work"].(bool); ok {
		payload["tracks_work"] = v
	}
	if v, _ := input["new_items"].(string); v != "" {
		payload["settings"] = map[string]any{"new_items": v}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/collections/" + url.PathEscape(slug)
	return http.MethodPatch, urlPath, body, nil
}

// mapRoleUpdate dispatches `pad role update <slug>
// [--name ...] [--slug ...] [--description ...] [--icon ...]
// [--tools ...] [--sort-order ...]`.
//
// PATCH /api/v1/workspaces/{ws}/agent-roles/{slug} with a body
// matching models.AgentRoleUpdate. The path's {slug} identifies the
// role to mutate (server resolves slug-or-UUID via
// store.ResolveAgentRoleID); the body's `slug` field, populated from
// MCP input `new_slug`, supplies the rename target so the two
// semantics stay disambiguated on the MCP surface.
//
// String fields use KEY PRESENCE (not "v != \"\"") because every
// AgentRoleUpdate field is a pointer, and the store treats *string("")
// as "clear this column" the same way collections do. The CLI's flag
// help advertises empty-string clears for description and icon — the
// MCP surface preserves that behavior.
func mapRoleUpdate(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	slug, _ := input["slug"].(string)
	if slug == "" {
		return "", "", nil, fmt.Errorf("slug is required")
	}

	payload := map[string]any{}
	// Standard string fields — key presence, not value-non-empty,
	// so empty strings can clear.
	for _, key := range []string{"name", "description", "icon", "tools"} {
		v, ok := input[key]
		if !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			payload[key] = s
		}
	}
	// new_slug → body["slug"]: the rename target lives under a
	// distinct MCP input key so it doesn't collide with the
	// lookup slug in the path.
	if v, ok := input["new_slug"]; ok && v != nil {
		if s, ok := v.(string); ok && s != "" {
			payload["slug"] = s
		}
	}
	// BUG-4065: validated here, as in mapCollectionUpdate.
	if so, ok, err := intParam(input, "sort_order"); err != nil {
		return "", "", nil, err
	} else if ok {
		payload["sort_order"] = so
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/agent-roles/" + url.PathEscape(slug)
	return http.MethodPatch, urlPath, body, nil
}

// mapRoleCreate dispatches `pad role create <name> [--description ...]
// [--icon ...] [--tools ...]`.
//
// POST /api/v1/workspaces/{ws}/agent-roles with body matching
// models.AgentRoleCreate. The handler requires `name` and validates
// against the workspace template; everything else is optional.
//
// `--tools` is a comma-separated string in the CLI (cmdhelp string
// flag, not a repeatable). Pass through verbatim — the handler
// stores it as the `tools` JSON field on the role.
func mapRoleCreate(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	name, _ := input["name"].(string)
	if name == "" {
		return "", "", nil, fmt.Errorf("name is required")
	}
	payload := map[string]any{"name": name}
	for _, key := range []string{"description", "icon", "tools"} {
		if v, _ := input[key].(string); v != "" {
			payload[key] = v
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/agent-roles"
	return http.MethodPost, urlPath, body, nil
}

// mapRolePark dispatches `pad role park <slug> [--before REF | --after REF]
// [--expected-park-seq N]` to PUT /api/v1/workspaces/{ws}/agent-roles/{slug}/park.
func mapRolePark(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	slug, _ := input["slug"].(string)
	if slug == "" {
		return "", "", nil, fmt.Errorf("slug is required")
	}
	// A present anchor must be a non-empty string: an empty or mistyped one is
	// refused rather than falling through to a park at the top.
	anchor := func(key string) (string, error) {
		raw, ok := input[key]
		if !ok || raw == nil {
			return "", nil
		}
		v, isStr := raw.(string)
		if !isStr || strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("%s must be a non-empty item ref", key)
		}
		return v, nil
	}
	before, err := anchor("before")
	if err != nil {
		return "", "", nil, err
	}
	after, err := anchor("after")
	if err != nil {
		return "", "", nil, err
	}
	if before != "" && after != "" {
		return "", "", nil, fmt.Errorf("before and after are mutually exclusive")
	}

	payload := map[string]any{}
	switch {
	case before != "":
		payload["before"] = before
	case after != "":
		payload["after"] = after
	default:
		payload["at"] = "top"
	}
	if seq, ok, err := intParam(input, "expected_park_seq"); err != nil {
		return "", "", nil, err
	} else if ok {
		payload["expected_park_seq"] = seq
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/agent-roles/" + url.PathEscape(slug) + "/park"
	return http.MethodPut, urlPath, body, nil
}

// mapRoleUnpark dispatches `pad role unpark <slug> [--expected-park-seq N]`
// to DELETE /api/v1/workspaces/{ws}/agent-roles/{slug}/park.
func mapRoleUnpark(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	slug, _ := input["slug"].(string)
	if slug == "" {
		return "", "", nil, fmt.Errorf("slug is required")
	}
	var body []byte
	if seq, ok, err := intParam(input, "expected_park_seq"); err != nil {
		return "", "", nil, err
	} else if ok {
		var mErr error
		body, mErr = json.Marshal(map[string]any{"expected_park_seq": seq})
		if mErr != nil {
			return "", "", nil, fmt.Errorf("encode body: %w", mErr)
		}
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/agent-roles/" + url.PathEscape(slug) + "/park"
	return http.MethodDelete, urlPath, body, nil
}

// mapWebhookCreate dispatches `pad webhook create <url> [--events ...]
// [--secret ...]`.
//
// POST /api/v1/workspaces/{ws}/webhooks with body matching
// models.WebhookCreate. The store persists `events` verbatim into a
// column read back by webhooks.matchesEvent, which requires the value
// be a JSON-array string (e.g. `["item.created","item.updated"]`) —
// any other shape unmarshals to nil and matches no events at all.
//
// The CLI's `--events
// "item.created,item.updated"` example produces a literal comma-
// separated string in the column, which matchesEvent then can't
// parse. The CLI is independently bugged — fixing it is its own
// task — but the MCP path should produce a working webhook the
// first time. So we normalize:
//
//   - Empty / missing → omit, let the store default to `["*"]`.
//   - Already a JSON array (starts with `[`, ends with `]`) →
//     pass through.
//   - Anything else → split on commas, trim, JSON-encode as
//     []string. A bare wildcard `*` becomes `["*"]`.
//
// Same shape semantics for the schema-permissive case where the
// agent passes an []any/[]string directly via the MCP property.
func mapWebhookCreate(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	urlVal, _ := input["url"].(string)
	if urlVal == "" {
		return "", "", nil, fmt.Errorf("url is required")
	}
	payload := map[string]any{"url": urlVal}
	if events, ok := normalizeWebhookEvents(input["events"]); ok {
		payload["events"] = events
	}
	if v, _ := input["secret"].(string); v != "" {
		payload["secret"] = v
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/webhooks"
	return http.MethodPost, urlPath, body, nil
}

// normalizeWebhookEvents canonicalizes a webhook's event filter to
// the JSON-array string the store + dispatcher expect.
//
// Returns (value, true) when a non-empty filter should be sent;
// (_, false) when the input is missing/empty so the caller should
// omit the field and let the store apply its `["*"]` default.
func normalizeWebhookEvents(raw any) (string, bool) {
	// Already-typed list — encode directly.
	encodeList := func(items []string) (string, bool) {
		clean := make([]string, 0, len(items))
		for _, e := range items {
			e = strings.TrimSpace(e)
			if e != "" {
				clean = append(clean, e)
			}
		}
		if len(clean) == 0 {
			return "", false
		}
		out, err := json.Marshal(clean)
		if err != nil {
			return "", false
		}
		return string(out), true
	}

	switch v := raw.(type) {
	case nil:
		return "", false
	case []string:
		return encodeList(v)
	case []any:
		items := make([]string, 0, len(v))
		for _, e := range v {
			s, ok := e.(string)
			if !ok {
				return "", false
			}
			items = append(items, s)
		}
		return encodeList(items)
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return "", false
		}
		// Already JSON? Pass through.
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			var probe []string
			if err := json.Unmarshal([]byte(s), &probe); err == nil {
				return s, true
			}
			// Looked like JSON but wasn't a string array — fall
			// through to comma-split treatment so a malformed
			// `[oops]` becomes `["oops"]` rather than going on
			// the wire and silently breaking matchesEvent.
		}
		parts := strings.Split(s, ",")
		return encodeList(parts)
	default:
		return "", false
	}
}

// mapWorkspaceAuditLog dispatches `pad workspace audit-log [--days N]
// [--actor X] [--action X] [--limit N]`.
//
// GET /api/v1/audit-log (NOT workspace-scoped — the URL is global,
// admin-only). All filters become query params. Mirrors
// internal/cli/client.go's GetAuditLog wire shape so behaviour matches
// the CLI exactly: omit empty filters, pass numerics as decimal strings.
//
// Crucially, the `workspace` input is NOT forwarded as
// `?workspace=<id>`. The CLI's auditLogCmd never passes WorkspaceID
// to GetAuditLog, so `pad workspace audit-log` returns the GLOBAL
// audit log filtered by other params. The MCP dispatcher's
// session-default mechanism (mergeDispatchInput) auto-injects
// `workspace` into every input — if we forwarded it here, an admin
// listing audit entries through MCP would silently miss every entry
// outside the session workspace. Forwarding it would diverge from the CLI;
// matching the CLI's "no workspace filter" behaviour keeps parity. Workspace-scoping admin audit logs needs its own
// CLI flag (and would surface as a separate input via cmdhelp) —
// not folding-in the implicit session value.
func mapWorkspaceAuditLog(input map[string]any) (string, string, []byte, error) {
	q := url.Values{}
	if s, _ := input["action"].(string); s != "" {
		q.Set("action", s)
	}
	if s, _ := input["actor"].(string); s != "" {
		q.Set("actor", s)
	}
	days, ok, err := intParam(input, "days")
	if err != nil {
		return "", "", nil, err
	}
	if ok && days > 0 {
		q.Set("days", strconv.FormatInt(days, 10))
	}
	limit, ok, err := intParam(input, "limit")
	if err != nil {
		return "", "", nil, err
	}
	if ok && limit > 0 {
		q.Set("limit", strconv.FormatInt(limit, 10))
	}
	urlPath := "/api/v1/audit-log"
	if encoded := q.Encode(); encoded != "" {
		urlPath += "?" + encoded
	}
	return http.MethodGet, urlPath, nil, nil
}

// mapWorkspaceCreate dispatches `pad workspace create <name>
// [--slug X] [--template X]`.
//
// POST /api/v1/workspaces with body {name, slug?, template?} —
// matches models.WorkspaceCreate. Auto-add-to-allow-list is a
// server-side side effect; the dispatcher just forwards the create
// call. PLAN-1519 / TASK-1521 / IDEA-1517 §1.
//
// `workspace` is intentionally NOT passed in the body: the resource
// is being CREATED, not addressed by an existing slug. If the caller
// supplied `slug`, that becomes the workspace's slug; otherwise the
// server derives one from `name`. The session-default workspace
// injection that mergeDispatchInput performs is therefore irrelevant
// here — we just ignore an incidental `workspace` key.
func mapWorkspaceCreate(input map[string]any) (string, string, []byte, error) {
	name, _ := input["name"].(string)
	if name == "" {
		return "", "", nil, fmt.Errorf("name is required")
	}
	payload := map[string]any{"name": name}
	if v, _ := input["slug"].(string); v != "" {
		payload["slug"] = v
	}
	if v, _ := input["template"].(string); v != "" {
		payload["template"] = v
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	return http.MethodPost, "/api/v1/workspaces", body, nil
}

func mapWorkspaceRename(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	slug, _ := input["new_slug"].(string)
	if slug == "" {
		return "", "", nil, fmt.Errorf("new_slug is required")
	}
	payload := map[string]string{"expected_slug": workspace, "slug": slug}
	if name, ok := input["name"].(string); ok {
		payload["name"] = name
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	return http.MethodPatch, "/api/v1/workspaces/" + url.PathEscape(workspace) + "/slug", body, nil
}

// mapWorkspaceClaim dispatches `pad workspace claim <code>
// --workspace <slug>`.
//
// POST /api/v1/oauth/claim with body {workspace, code} —
// see internal/server/handlers_oauth_claim.go for the response shape
// and error envelope. PLAN-1519 / TASK-1521 / IDEA-1517 §4.
//
// Both inputs are required at the MCP boundary. The server-side
// handler enforces the constant-time HMAC check + sliding 5–10 min
// lifetime; this mapper is a pure pass-through.
func mapWorkspaceClaim(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	code, _ := input["code"].(string)
	if code == "" {
		return "", "", nil, fmt.Errorf("code is required")
	}
	payload := map[string]any{"workspace": workspace, "code": code}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	return http.MethodPost, "/api/v1/oauth/claim", body, nil
}

// mapWorkspaceInvite dispatches `pad workspace invite <email>
// [--role X]`.
//
// POST /api/v1/workspaces/{ws}/members/invite with body
// {email, role?}. Default role on the handler side is "editor" so
// we don't forward an empty value.
func mapWorkspaceInvite(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	email, _ := input["email"].(string)
	if email == "" {
		return "", "", nil, fmt.Errorf("email is required")
	}
	payload := map[string]any{"email": email}
	if role, _ := input["role"].(string); role != "" {
		payload["role"] = role
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/members/invite"
	return http.MethodPost, urlPath, body, nil
}

// (BUG-2001) The dispatcher used to mirror the CLI's hardcoded
// active-status allowlist here. That wrongly hid open items in
// collections with custom status vocabularies. It now sends
// `non_terminal=true`, which the server resolves per-collection from
// each schema's terminal_options — identical to the CLI default. See
// mapItemList below.

// mapItemList dispatches `pad item list [collection] [filters...]`.
//
// The path varies on whether `collection` was supplied:
//
//   - With collection:   GET /api/v1/workspaces/{ws}/collections/{coll}/items
//   - Without:           GET /api/v1/workspaces/{ws}/items
//
// Filter parity with the CLI:
//
//   - `--status X` → `?status=X` directly.
//   - Neither `--status` nor `--all` → `?non_terminal=true`, which the
//     server resolves per-collection from each schema's terminal_options
//     so custom status vocabularies show their open items (BUG-2001).
//   - `--all` → `?include_archived=true`, and the non-terminal
//     filter is dropped so all statuses pass.
//   - `--parent <ref>` → `?parent=<ref>`. The handler's
//     resolveParentFilter resolves the ref via the field-filter path.
//     (Going via `parent_id` would skip ref-resolution and fail for
//     human-friendly inputs like "PLAN-3".)
//   - `--role <slug>` → `?agent_role_id=<slug>`. The store accepts
//     both ID and slug here.
//   - `--assign <name>` → rejected. The CLI resolves name→ID
//     server-side via a workspace-members lookup; replicating that
//     prefetch in the dispatcher belongs in the same follow-up that
//     handles `assign` on item.create / update. Pass
//     `--field assigned_user_id=<uuid>` for explicit-ID filtering.
//   - `--field key=value` (repeatable) → flat query params, picked
//     up by parseItemListParams' unknown-key → field-filter path.
func mapItemList(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	// Early MCP-HTTP-side feedback for the parent/unparented conflict; canonical
	// enforcement lives in validateUnparentedListRequest
	// (internal/server/handlers_items.go). Keep the two in sync.
	if unparented, _ := input["unparented"].(bool); unparented {
		if parent, _ := input["parent"].(string); strings.TrimSpace(parent) != "" {
			return "", "", nil, fmt.Errorf("parent and unparented are mutually exclusive")
		}
	}

	// `--assign` is preprocessed at the dispatcher level (TASK-967) —
	// by the time we get here the name has been resolved to
	// `assigned_user_id`. Old test fixtures that pass an explicit
	// `assign` key directly to the mapper (bypassing Dispatch) just
	// see the value silently dropped, matching the existing
	// "unknown input keys are ignored" behaviour.
	pathBase := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/items"
	if coll, _ := input["collection"].(string); coll != "" {
		// Raw slug: the in-process list handler resolves shorthand
		// server-side (BUG-2578) so an exact collection name is never
		// shadowed by its alias (BUG-2630).
		pathBase = "/api/v1/workspaces/" + url.PathEscape(workspace) +
			"/collections/" + url.PathEscape(coll) + "/items"
	}

	values := url.Values{}
	add := func(name, value string) {
		if value != "" {
			values.Set(name, value)
		}
	}

	// Pass-through string filters.
	if s, _ := input["status"].(string); s != "" {
		add("status", s)
	} else if b, _ := input["all"].(bool); !b {
		// CLI parity: hide terminal items by default. The server resolves
		// "terminal" per-collection from each schema's terminal_options, so
		// custom status vocabularies work (BUG-2001). --all overrides.
		add("non_terminal", "true")
	}
	if s, _ := input["priority"].(string); s != "" {
		add("priority", s)
	}
	if s, _ := input["sort"].(string); s != "" {
		add("sort", s)
	}
	if s, _ := input["search"].(string); s != "" {
		add("search", s)
	}
	if s, _ := input["tag"].(string); s != "" {
		add("tag", s)
	}
	// Parent filter goes via the unknown-key field-filter path so
	// resolveParentFilter handles ref→UUID resolution server-side.
	if s, _ := input["parent"].(string); s != "" {
		add("parent", s)
	}
	if b, _ := input["unparented"].(bool); b {
		add("unparented", "true")
	}
	if s, _ := input["role"].(string); s != "" {
		add("agent_role_id", s)
	}
	// assigned_user_id arrives here only via Dispatch's preprocess
	// (which resolves --assign name → UUID via workspace.members).
	// Agents that pass `--field assigned_user_id=<uuid>` get the
	// same treatment via the field-filter path further down.
	if s, _ := input["assigned_user_id"].(string); s != "" {
		add("assigned_user_id", s)
	}

	// Numeric filters.
	limit, ok, err := intParam(input, "limit")
	if err != nil {
		return "", "", nil, err
	}
	if ok && limit > 0 {
		values.Set("limit", strconv.FormatInt(limit, 10))
	}
	offset, ok, err := intParam(input, "offset")
	if err != nil {
		return "", "", nil, err
	}
	if ok && offset > 0 {
		values.Set("offset", strconv.FormatInt(offset, 10))
	}

	if b, _ := input["all"].(bool); b {
		values.Set("include_archived", "true")
	}

	// Repeatable --field key=value pairs become arbitrary query params
	// (parseItemListParams treats unknown keys as field filters).
	if rawFields, ok := input["field"]; ok {
		extra, err := parseFieldKVP(rawFields)
		if err != nil {
			return "", "", nil, fmt.Errorf("parse --field: %w", err)
		}
		for k, v := range extra {
			values.Set(k, fmt.Sprint(v))
		}
	}

	if encoded := values.Encode(); encoded != "" {
		pathBase += "?" + encoded
	}
	return http.MethodGet, pathBase, nil, nil
}

// dispatchItemList is the hand-written dispatcher for `item list`
// (BUG-2305). It exists because the two transports diverged on result
// SHAPE: the exec path projects items through cli.ToItemSummaries
// (cmd/pad/cmd_item.go — the CLI's default, lifted by --full), while a
// routeTable entry can only build the request — RouteMapper has no
// response-transform hook, and the server's list endpoint has no
// projection parameter (parseItemListParams enumerates its accepted
// set). So a bare pad_item.list over HTTP returned up to 50 FULL
// content bodies — the exact token blowup TASK-2000's limit was
// written to prevent. Same keep-remote-identical-to-stdio rationale
// (and the same cli.ToItemSummaries projection) as
// HTTPResourceFetcher.fetchItemList in resources_http.go.
//
// mapItemList stays the single source for URL/filter construction;
// this method only adds the response-side projection. `full: true`
// opts back into complete bodies — the same escape the stdio path has
// (BuildCLIArgs forwards it as the CLI's --full flag), so the two
// transports agree in BOTH modes.
func (d *HTTPHandlerDispatcher) dispatchItemList(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "item list"
	method, urlPath, _, err := mapItemList(input)
	if errors.Is(err, errWorkspaceRequired) {
		return noWorkspaceResult(ctx, d.Lister), nil
	}
	if err != nil {
		return validationFailedResult(cmdKey, err.Error(),
			"Check the input shape against the tool's schema."), nil
	}
	if !nextStepsSuppressed(ctx) {
		ctx = withNextStepsWanted(ctx)
	}
	if full, _ := input["full"].(bool); full {
		// Complete bodies requested — plain forward, same as the old
		// routeTable path (and the same shape stdio's --full emits).
		return d.executeRequest(ctx, cmdKey, user, method, urlPath, nil)
	}

	req, err := d.buildAuthedRequest(ctx, method, urlPath, nil, user)
	if err != nil {
		// Same envelope mapping as executeRequest — a scope rejection
		// must be permission_denied here too, not server_error.
		return buildRequestErrorResult(cmdKey, err), nil
	}
	resp, exceeded := d.serveCapped(req)
	if exceeded {
		return responseTooLargeResult(cmdKey, d.responseMaxBytes()), nil
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return dispatcherErrorResult(cmdKey, "read response", err), nil
	}
	if resp.StatusCode >= 400 {
		// Same envelope path as packageHTTPResponse; req.Context() so
		// the workspace lister sees the auth state buildAuthedRequest
		// attached.
		return classifyHTTPStatus(req.Context(), cmdKey, resp.StatusCode, bodyBytes, d.Lister), nil
	}
	var items []models.Item
	if err := json.Unmarshal(bodyBytes, &items); err != nil {
		return dispatcherErrorResult(cmdKey, "decode items", err), nil
	}
	enc, err := json.Marshal(cli.ToItemSummaries(items))
	if err != nil {
		return dispatcherErrorResult(cmdKey, "encode summaries", err), nil
	}
	// packageJSONResult wraps the top-level array as {items: [...]}
	// (BUG-985), matching every other proxied GET.
	res := packageJSONResult(string(enc))
	if nextStepsWanted(ctx) {
		res = attachNextSteps(res, renderNextStepsFromHeader(resp.Header.Get(padNextStepsHeader)))
	}
	return res, nil
}

// dispatchItemShow keeps the default HTTP result byte-for-byte compatible and
// applies the same compact projection as `pad item show --agent` only when the
// caller opts in. A pure RouteMapper cannot transform response bodies.
func (d *HTTPHandlerDispatcher) dispatchItemShow(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "item show"
	mapper := routeTable[cmdKey]
	method, urlPath, body, err := mapper(input)
	if err != nil {
		return validationFailedResult(cmdKey, err.Error(),
			"Pass workspace=<slug> and ref=<issue id or slug>."), nil
	}
	if !nextStepsSuppressed(ctx) {
		ctx = withNextStepsWanted(ctx)
	}
	if agent, _ := input["agent"].(bool); !agent {
		return d.executeRequest(ctx, cmdKey, user, method, urlPath, body)
	}

	req, err := d.buildAuthedRequest(ctx, method, urlPath, body, user)
	if err != nil {
		return buildRequestErrorResult(cmdKey, err), nil
	}
	resp, exceeded := d.serveCapped(req)
	if exceeded {
		return responseTooLargeResult(cmdKey, d.responseMaxBytes()), nil
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return dispatcherErrorResult(cmdKey, "read response", err), nil
	}
	if resp.StatusCode >= 400 {
		return classifyHTTPStatus(req.Context(), cmdKey, resp.StatusCode, bodyBytes, d.Lister), nil
	}
	var item models.Item
	if err := json.Unmarshal(bodyBytes, &item); err != nil {
		return dispatcherErrorResult(cmdKey, "decode item", err), nil
	}
	enc, err := json.Marshal(cli.ToItemAgentView(item))
	if err != nil {
		return dispatcherErrorResult(cmdKey, "encode agent item view", err), nil
	}
	res := packageJSONResult(string(enc))
	if nextStepsWanted(ctx) {
		res = attachNextSteps(res, renderNextStepsFromHeader(resp.Header.Get(padNextStepsHeader)))
	}
	return res, nil
}

// itemVersionSummary mirrors the token-light projection the CLI's
// `pad item history --format json` emits by default (cmd/pad/
// cmd_item.go itemVersionSummary): version metadata WITHOUT the
// resolved content body. The two copies are pinned against each other
// by TestDispatchItemHistory_SummaryShape — change both together.
type itemVersionSummary struct {
	ID            string `json:"id"`
	CreatedAt     string `json:"created_at"`
	CreatedBy     string `json:"created_by"`
	Source        string `json:"source"`
	ChangeSummary string `json:"change_summary,omitempty"`
	// ActorName is the display name of the user who made the change
	// (TASK-3321: history could say only "user" or "agent"). Empty for rows
	// with no user, such as recovery writes and versions from before
	// migration 103.
	ActorName string `json:"actor_name,omitempty"`
	// ViaApp / ViaAppName: the installed app whose write made the row,
	// absent otherwise (SPEC-6 U9c, TASK-3413).
	ViaApp     string `json:"via_app,omitempty"`
	ViaAppName string `json:"via_app_name,omitempty"`
}

// dispatchItemHistory is the hand-written dispatcher for `item history`
// (BUG-2304). Same shape-parity rationale as dispatchItemList directly
// above: the versions endpoint returns full models.Version rows —
// including each version's resolved CONTENT body — while the exec path
// projects them to itemVersionSummary unless --full. A routeTable entry
// can't transform responses, so without this method the advertised
// action either errored ("not yet implemented over HTTP transport") or
// would have leaked every version's full body. `full: true` opts back
// into complete rows, matching the CLI's --full on stdio.
func (d *HTTPHandlerDispatcher) dispatchItemHistory(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "item history"
	workspace, _ := input["workspace"].(string)
	ref, _ := input["ref"].(string)
	if workspace == "" {
		return noWorkspaceResult(ctx, d.Lister), nil
	}
	if ref == "" {
		return validationFailedResult(cmdKey, "ref is required",
			"Pass ref=<issue id or slug> for the item whose history you want."), nil
	}
	full, _ := input["full"].(bool)

	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/items/" + url.PathEscape(ref) + "/versions"
	q := url.Values{}
	limit, ok, err := intParam(input, "limit")
	if err != nil {
		return validationFailedResult(cmdKey, err.Error(), "Pass limit as a whole number."), nil
	}
	if ok && limit > 0 {
		q.Set("limit", strconv.FormatInt(limit, 10))
	}
	// Ask the server to skip reverse-patch resolution whenever the bodies are
	// about to be thrown away below. Without this the projection to
	// itemVersionSummary was discarding content the server had just walked the
	// item's entire patch chain to build (BUG-2608).
	if !full {
		q.Set("summary", "true")
	}
	if len(q) > 0 {
		urlPath += "?" + q.Encode()
	}
	req, err := d.buildAuthedRequest(ctx, http.MethodGet, urlPath, nil, user)
	if err != nil {
		return buildRequestErrorResult(cmdKey, err), nil
	}
	resp, exceeded := d.serveCapped(req)
	if exceeded {
		return responseTooLargeResult(cmdKey, d.responseMaxBytes()), nil
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return dispatcherErrorResult(cmdKey, "read response", err), nil
	}
	if resp.StatusCode >= 400 {
		// Kind-aware classification (ResourceItem + the ref we looked
		// up) so a missing item gets the item_not_found envelope with
		// the actionable per-ref hint — same as dispatchProjectNext's
		// item reads, richer than the legacy ResourceUnknown path.
		// Shared by BOTH modes: full=true must not degrade the 404
		// envelope.
		return classifyHTTPStatusKind(req.Context(), cmdKey, urlPath,
			resp.StatusCode, bodyBytes, d.Lister, ResourceItem, ref), nil
	}
	if full {
		// Complete rows requested — forward the endpoint's JSON
		// verbatim, the same shape stdio's --full emits.
		return packageJSONResult(string(bodyBytes)), nil
	}
	var versions []models.Version
	if err := json.Unmarshal(bodyBytes, &versions); err != nil {
		return dispatcherErrorResult(cmdKey, "decode versions", err), nil
	}
	summaries := make([]itemVersionSummary, 0, len(versions))
	for _, v := range versions {
		summaries = append(summaries, itemVersionSummary{
			ID:            v.ID,
			CreatedAt:     v.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			CreatedBy:     v.CreatedBy,
			Source:        v.Source,
			ChangeSummary: v.ChangeSummary,
			ActorName:     v.ActorName,
			ViaApp:        v.ViaApp,
			ViaAppName:    v.ViaAppName,
		})
	}
	enc, err := json.Marshal(summaries)
	if err != nil {
		return dispatcherErrorResult(cmdKey, "encode summaries", err), nil
	}
	return packageJSONResult(string(enc)), nil
}

// numericInput pulls an int64 out of a JSON-typed input value. JSON
// decoders deliver numbers as float64 (or json.Number when
// UseNumber()); we accept both. Returns (0, false, nil) for nil only, so
// callers can short-circuit on an absent parameter.
//
// BUG-4061: a number that is not a whole int64 is REFUSED, never changed.
// int64(1.5) is 1 and int64(-2.7) is -2, and a float64 outside int64 converts
// to an implementation-defined value, so the caller's number used to be
// silently replaced by a different one. A json.Number that does not parse as
// an int64 used to read as absent, so the parameter was silently dropped.
// Both are now an error, and callers name the parameter (intParam).
//
// BUG-4065: only nil is absent. A value of any other type used to read as
// absent too, so a string, a bool or an object was silently replaced by the
// default, and a string expected_seq made the write unguarded. Now:
//   - every Go integer type is admitted, widened exactly; an unsigned value
//     above MaxInt64 is refused as out of range;
//   - a float32 widens exactly to float64 and gets wholeInt64's rules;
//   - a string is admitted only as a plain decimal integer (decimalIntString),
//     a form stdio's CLI flags read as the same number (decision af4bff40;
//     leading zeros are refused, decision 5a06782e). Strings and float64 are
//     bounded at |x| < 2^53; the native Go integers keep their int64 range;
//   - anything else is refused, naming its JSON type.
func numericInput(v any) (int64, bool, error) {
	var n int64
	var err error
	switch x := v.(type) {
	case nil:
		return 0, false, nil
	case float64:
		n, err = wholeInt64(x)
	case float32:
		n, err = wholeInt64(float64(x))
	case int:
		n = int64(x)
	case int8:
		n = int64(x)
	case int16:
		n = int64(x)
	case int32:
		n = int64(x)
	case int64:
		n = x
	case uint:
		n, err = uint64Int64(uint64(x))
	case uint8:
		n = int64(x)
	case uint16:
		n = int64(x)
	case uint32:
		n = int64(x)
	case uint64:
		n, err = uint64Int64(x)
	case uintptr:
		n, err = uint64Int64(uint64(x))
	case json.Number:
		n, err = jsonNumberInt64(x)
	case string:
		n, err = decimalIntString(x)
	default:
		return 0, false, fmt.Errorf("must be a number, got %s", jsonTypeName(v))
	}
	if err != nil {
		return 0, false, err
	}
	return n, true, nil
}

// uint64Int64 converts an unsigned value that fits int64 and refuses a larger
// one, rather than wrapping it negative (BUG-4065, from BUG-4061's note).
func uint64Int64(x uint64) (int64, error) {
	if x > math.MaxInt64 {
		return 0, fmt.Errorf("is out of range, got %d", x)
	}
	return int64(x), nil
}

// decimalIntString admits a string only when it is a plain decimal integer,
// ^-?(0|[1-9][0-9]*)$: an optional '-', then "0" or digits with no leading
// zero, nothing else (no whitespace, no '+', no '.', no exponent, not empty).
// It is parsed exactly by ParseInt and then gets the float64 path's bound,
// |x| < 2^53, so a string accepts no value a JSON number would not
// (decision af4bff40). A leading zero ("010", "00", "-010") is refused, not
// read as decimal: stdio's CLI flags parse base 0, so "010" is 8 there, and
// accepting it here as 10 would make one string two numbers (BUG-4065, decision 5a06782e). "-0" is 0.
func decimalIntString(s string) (int64, error) {
	digits := strings.TrimPrefix(s, "-")
	if digits == "" || strings.TrimLeft(digits, "0123456789") != "" ||
		(len(digits) > 1 && digits[0] == '0') {
		return 0, fmt.Errorf("must be a whole number, got the string %q", s)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("is out of range, got the string %q", s)
	}
	if n >= 1<<53 || n <= -(1<<53) {
		return 0, fmt.Errorf("is beyond the exact integer range of a JSON number, got the string %q", s)
	}
	return n, nil
}

// jsonTypeName names v's type in the caller's vocabulary (JSON), for a refusal.
func jsonTypeName(v any) string {
	switch v.(type) {
	case bool:
		return "a boolean"
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	}
	return fmt.Sprintf("a value of type %T", v)
}

// jsonNumberInt64 is wholeInt64 for a json.Number. Int64() alone refuses a
// whole number written with an exponent ("1e6"), so a literal it cannot parse
// is read EXACTLY as a decimal: a float64 would round 9007199254740993e0 to
// ...992 and 1.0000000000000001 to 1, changing the caller's number again
// (BUG-4061). The length and exponent bounds keep a literal like 1e999999999
// from costing a huge allocation; no int64 needs either to be larger.
func jsonNumberInt64(x json.Number) (int64, error) {
	s := x.String()
	if n, err := x.Int64(); err == nil {
		return n, nil
	}
	// An allow-list, not a deny-list (BUG-4061): big.Rat parses base
	// prefixes ("0b101" is 5, "0o17" is 15, "0x10" is 16), fractions ("1/2")
	// and underscores, none of which is a JSON number.
	if len(s) > 64 || !isDecimalLiteral(s) {
		return 0, fmt.Errorf("must be a whole number in range, got %s", s)
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		if e, err := strconv.Atoi(s[i+1:]); err != nil || e > 64 || e < -64 {
			return 0, fmt.Errorf("must be a whole number in range, got %s", s)
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || !r.IsInt() {
		return 0, fmt.Errorf("must be a whole number, got %s", s)
	}
	if !r.Num().IsInt64() {
		return 0, fmt.Errorf("is out of range, got %s", s)
	}
	return r.Num().Int64(), nil
}

// wholeInt64 converts a float64 that is exactly an int64, and refuses any
// other: a fraction, or a value outside int64. 2^63 itself is out of range
// (MaxInt64 is 2^63-1, and float64(MaxInt64) rounds up to 2^63). NaN fails
// the Trunc comparison; ±Inf fails the range check.
//
// BUG-4061: a float64 of magnitude
// 2^53 or more is refused too. The JSON decoder has already rounded such an
// integer, and 2^53 itself is the rounded image of 2^53+1, so the value cannot
// prove it is the number the caller sent. The largest accepted float64 is
// 2^53-1 (the safe-integer bound). A json.Number is parsed exactly instead
// (jsonNumberInt64) and keeps the int64 range.
func wholeInt64(x float64) (int64, error) {
	if x != math.Trunc(x) {
		return 0, fmt.Errorf("must be a whole number, got %v", x)
	}
	if x >= 1<<63 || x < -(1<<63) {
		return 0, fmt.Errorf("is out of range, got %v", x)
	}
	if x >= 1<<53 || x <= -(1<<53) {
		return 0, fmt.Errorf("is beyond the exact integer range of a JSON number, got %v", x)
	}
	return int64(x), nil
}

// isDecimalLiteral reports whether s is a plain decimal number: an optional
// sign, digits with at most one '.', and at most one exponent ('e' or 'E',
// an optional sign, then digits). At least one digit before the exponent.
func isDecimalLiteral(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits, dot := 0, false
	for ; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c == '.' && !dot:
			dot = true
		default:
			goto exponent
		}
	}
exponent:
	if digits == 0 {
		return false
	}
	if i == len(s) {
		return true
	}
	if s[i] != 'e' && s[i] != 'E' {
		return false
	}
	i++
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	if i == len(s) {
		return false
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// intParam is numericInput on input[key], with the parameter named in the
// error (BUG-4061).
func intParam(input map[string]any, key string) (int64, bool, error) {
	n, ok, err := numericInput(input[key])
	if err != nil {
		return 0, false, fmt.Errorf("%s %w", key, err)
	}
	return n, ok, nil
}

// mapItemMove dispatches `pad item move <ref> <target-collection>`.
//
// POST /api/v1/workspaces/{ws}/items/{ref}/move with body shape
// {target_collection: "...", field_overrides: {key: val, ...}, source: "cli"}
// — same shape the CLI builds in cmd/pad/main.go's moveItemCmd.
func mapItemMove(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	ref, _ := input["ref"].(string)
	target, _ := input["target_collection"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	if ref == "" {
		return "", "", nil, fmt.Errorf("ref is required")
	}
	if target == "" {
		return "", "", nil, fmt.Errorf("target_collection is required")
	}

	payload := map[string]any{
		// Raw slug: the in-process move handler resolves shorthand
		// server-side (BUG-2578) so an exact collection name is never
		// shadowed by its alias (BUG-2630).
		"target_collection": target,
		"actor":             "user",
		"source":            "cli",
	}
	if rawFields, ok := input["field"]; ok {
		extra, err := parseFieldKVP(rawFields)
		if err != nil {
			return "", "", nil, fmt.Errorf("parse --field: %w", err)
		}
		if len(extra) > 0 {
			payload["field_overrides"] = extra
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := fmt.Sprintf("/api/v1/workspaces/%s/items/%s/move",
		url.PathEscape(workspace), url.PathEscape(ref))
	// IDEA-1494: forward the open-children guard override into
	// the URL query, matching the server-side contract (handler reads
	// ?force=true). Same wire shape `pad item move --force` uses.
	if b, ok := input["force"].(bool); ok && b {
		urlPath += "?force=true"
	}
	return http.MethodPost, urlPath, body, nil
}

// mapItemSearch dispatches `pad item search <query>`.
//
// GET /api/v1/search?q=...&workspace=...&[filters]. Workspace lives
// in the query string here (not the path) — the search handler is
// cross-workspace by design.
//
// `collection` goes on the wire exactly as the caller sent it. This
// dispatcher runs in-process against the same build's /search, which
// resolves the filter itself, exact match first (BUG-2659); normalising
// here let `tasks` shadow a collection actually named `task`.
func mapItemSearch(input map[string]any) (string, string, []byte, error) {
	query, _ := input["query"].(string)
	if query == "" {
		return "", "", nil, fmt.Errorf("query is required")
	}
	q, err := buildQuery(input, map[string]string{
		"q":          "query",
		"workspace":  "workspace",
		"collection": "collection",
		"status":     "status",
		"priority":   "priority",
		"sort":       "sort",
		"limit":      "limit",
		"offset":     "offset",
	}, "limit", "offset")
	if err != nil {
		return "", "", nil, err
	}
	urlPath := "/api/v1/search"
	if q != "" {
		urlPath += "?" + q
	}
	return http.MethodGet, urlPath, nil, nil
}

// cloneStringMap returns a shallow copy of m. Used by mappers that
// need to normalize a single value before handing the map to a
// downstream helper, without mutating the caller's reference.
func cloneStringMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// itemCommentTarget reads the workspace, ref and comment_id every
// item-scoped comment write needs and builds its path (TASK-2695).
func itemCommentTarget(input map[string]any) (string, error) {
	workspace, _ := input["workspace"].(string)
	ref, _ := input["ref"].(string)
	commentID, _ := input["comment_id"].(string)
	if workspace == "" {
		return "", errWorkspaceRequired
	}
	if ref == "" {
		return "", fmt.Errorf("ref is required")
	}
	if commentID == "" {
		return "", fmt.Errorf("comment_id is required")
	}
	return fmt.Sprintf("/api/v1/workspaces/%s/items/%s/comments/%s",
		url.PathEscape(workspace), url.PathEscape(ref), url.PathEscape(commentID)), nil
}

// mapItemCommentEdit dispatches `pad item comment-edit <ref> <comment-id>
// <message>` as PATCH {body: <message>}, the rename mapItemComment also makes.
func mapItemCommentEdit(input map[string]any) (string, string, []byte, error) {
	urlPath, err := itemCommentTarget(input)
	if err != nil {
		return "", "", nil, err
	}
	message, _ := input["message"].(string)
	if message == "" {
		return "", "", nil, fmt.Errorf("message is required")
	}
	body, err := json.Marshal(map[string]any{"body": message})
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	return http.MethodPatch, urlPath, body, nil
}

// dispatchItemCommentDelete handles `pad item comment-delete <ref>
// <comment-id>`. The handler answers 204 with no body, which would reach the
// agent as an empty result, so a success is packaged as the CLI's
// `--format json` object instead (the dispatchDeleteItemLink precedent).
func (d *HTTPHandlerDispatcher) dispatchItemCommentDelete(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "item comment-delete"
	urlPath, err := itemCommentTarget(input)
	if errors.Is(err, errWorkspaceRequired) {
		return noWorkspaceResult(ctx, d.Lister), nil
	}
	if err != nil {
		return validationFailedResult(cmdKey, err.Error(), "Pass ref and comment_id (ids come from list-comments)."), nil
	}
	res, err := d.executeRequest(ctx, cmdKey, user, http.MethodDelete, urlPath, nil)
	if err != nil || res.IsError {
		return res, err
	}
	ref, _ := input["ref"].(string)
	commentID, _ := input["comment_id"].(string)
	return packageStructuredResponse(cmdKey, map[string]any{"deleted": true, "ref": ref, "comment_id": commentID})
}

// mapItemComment dispatches `pad item comment <ref> <message>`.
//
// POST /api/v1/workspaces/{ws}/items/{ref}/comments with body shape
// {body: <message>, parent_id: <reply_to>, source: "cli"} — the
// handler expects `body` (matching models.CommentCreate), not
// `message`. Custom mapper because of the rename.
func mapItemComment(input map[string]any) (string, string, []byte, error) {
	workspace, _ := input["workspace"].(string)
	ref, _ := input["ref"].(string)
	message, _ := input["message"].(string)
	if workspace == "" {
		return "", "", nil, errWorkspaceRequired
	}
	if ref == "" {
		return "", "", nil, fmt.Errorf("ref is required")
	}
	if strings.TrimSpace(message) == "" {
		return "", "", nil, fmt.Errorf("message is required (an empty or whitespace-only comment is refused)")
	}
	payload := map[string]any{
		"body":   message,
		"source": "cli",
	}
	// MCP property name for `--reply-to` is `reply_to` after TASK-964.
	if v, ok := input["reply_to"]; ok {
		if s, ok := v.(string); ok && s != "" {
			payload["parent_id"] = s
		}
	}
	// TASK-3585: op_key is the comment's idempotency key.
	if v, ok := input["op_key"].(string); ok && v != "" {
		payload["op_key"] = v
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, fmt.Errorf("encode body: %w", err)
	}
	urlPath := fmt.Sprintf("/api/v1/workspaces/%s/items/%s/comments",
		url.PathEscape(workspace), url.PathEscape(ref))
	return http.MethodPost, urlPath, body, nil
}

// mapAgenda is the agenda route. all_workspaces reads /api/v1/me/agenda with
// include= and counts=omit; otherwise recipient all is the workspace scope
// (dropped so the server reads no recipient), and me / user ID / audience pass
// through on /api/v1/workspaces/{workspace}/agenda.
func mapAgenda(input map[string]any) (string, string, []byte, error) {
	if aw, _ := input["all_workspaces"].(bool); aw {
		q := url.Values{}
		if v, _ := input["from"].(string); v != "" {
			q.Set("from", v)
		}
		if v, _ := input["to"].(string); v != "" {
			q.Set("to", v)
		}
		if v, _ := input["tz"].(string); v != "" {
			q.Set("tz", v)
		}
		if v, _ := input["audience"].(string); v != "" {
			q.Set("audience", v)
		}
		q.Set("include", "")
		q.Set("counts", "omit")
		return http.MethodGet, "/api/v1/me/agenda?" + q.Encode(), nil, nil
	}
	if r, _ := input["recipient"].(string); r == "all" {
		input = copyInputMap(input)
		delete(input, "recipient")
	}
	return routeSpec{
		method:       http.MethodGet,
		pathTemplate: "/api/v1/workspaces/{workspace}/agenda",
		queryParams:  map[string]string{"from": "from", "to": "to", "tz": "tz", "stale": "stale", "recipient": "recipient", "audience": "audience"},
	}.toRouteMapper()(input)
}
