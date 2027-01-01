package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/PerpetualSoftware/pad/internal/bodypatch"
	"github.com/google/uuid"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/attachments"
	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/items"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// columnFieldKeys is the set of `--field key=value` keys that name a
// COLUMN on the item record rather than an entry in its fields JSON.
//
// Mirrors internal/mcp/dispatch_http.go's list of the same name, and must
// stay in lockstep with it: that list is what the remote /mcp transport
// lifts, this one is what the CLI (and therefore local stdio MCP, which
// shells out to it) lifts. They diverged before BUG-2583 and the CLI half
// was the broken one.
//
// INVARIANT, inherited from the MCP list: every key here must have defined
// clear-to-NULL semantics for the empty string at the store, because an
// empty value is forwarded verbatim rather than skipped. Both current
// members do (BUG-2566). A key whose column would instead be CORRUPTED by
// an empty write — `tags` is the canonical example, JSONB on Postgres —
// does not belong in this list at all.
var columnFieldKeys = []string{
	"agent_role_id",
	"assigned_user_id",
}

// liftedColumns carries the column writes liftColumnFields pulled out of a
// --field map. A nil pointer means the caller didn't ask for that column;
// a pointer to "" means they asked to CLEAR it.
type liftedColumns struct {
	AssignedUserID *string
	AgentRoleID    *string
}

// liftColumnFields removes columnFieldKeys entries from `fields` and returns
// them as column writes. Mutates `fields`.
//
// Without this, `--field assigned_user_id=<uuid>` wrote the pair into the
// item's fields JSON while the column stayed stale — a key shadowing a real
// column's name, and a "Updated TASK-9" success message for a write that did
// nothing the user asked for (BUG-2583). The empty-string case was the same
// defect wearing a worse hat: it was the only route an agent had to unassign.
//
// SCHEMA-AWARE, and deliberately stricter than the MCP side it otherwise
// mirrors. A collection may legally DECLARE a field called
// `assigned_user_id` — nothing reserves the name — and for such a collection
// `--field assigned_user_id=foo` means the declared field, not the column.
// Lifting it there would silently redirect the write AND drop the value the
// user actually set, so a declared key is never lifted.
//
// internal/mcp/dispatch_http.go::liftFieldsToColumns has the same collision
// and cannot make the same check: it builds its fields map without fetching
// the collection schema. The CLI already has the schema in hand at both call
// sites, so it uses it. That is a divergence in the SAFE direction; closing it
// on the MCP side needs a schema fetch it doesn't currently do (IDEA-2587).
//
// A schema-fetch failure degrades toward lifting (an empty schema declares
// nothing), matching how the rest of --field handling degrades — values stay
// strings and the server decides.
func liftColumnFields(fields map[string]interface{}, schema models.CollectionSchema) liftedColumns {
	declared := make(map[string]bool, len(schema.Fields))
	for i := range schema.Fields {
		declared[schema.Fields[i].Key] = true
	}

	var out liftedColumns
	for _, key := range columnFieldKeys {
		v, ok := fields[key]
		if !ok {
			continue
		}
		if declared[key] {
			// The collection means this as a real field. Leave it alone.
			continue
		}
		s, isString := v.(string)
		if !isString {
			// Belt and braces: parseFieldFlag only returns a non-string for a
			// DECLARED field, which `declared` already caught. If that ever
			// stops being true, a non-string still can't address a column — so
			// leave it in the blob rather than dropping it.
			continue
		}
		delete(fields, key)
		switch key {
		case "assigned_user_id":
			out.AssignedUserID = &s
		case "agent_role_id":
			out.AgentRoleID = &s
		}
	}
	return out
}

// apply writes the lifted columns onto the pointers a create/update input
// exposes. Called BEFORE --assign / --role resolution so those dedicated
// flags win on conflict, matching liftFieldsToColumns' "caller-supplied
// top-level values win" rule on the MCP side.
func (l liftedColumns) apply(assignedUserID, agentRoleID **string) {
	if l.AssignedUserID != nil {
		*assignedUserID = l.AssignedUserID
	}
	if l.AgentRoleID != nil {
		*agentRoleID = l.AgentRoleID
	}
}

// hasArbitraryFields reports whether the command carries --field or
// --fields-json input, the only field input that is read against the
// collection schema (value types, and column names a schema declares itself).
func hasArbitraryFields(fieldFlags []string, fieldsJSON string) bool {
	return len(fieldFlags) > 0 || strings.TrimSpace(fieldsJSON) != ""
}

// parseFieldFlag parses a --field key=value flag value according to the
// field's declared schema type. JSON-typed and multi_select fields receive
// parsed JSON values, number-typed fields receive numbers, and checkbox
// fields receive booleans. Unknown fields (not in the schema) and string-
// typed fields (text, url, select, date, relation) fall back to the raw
// string. On parse failure, falls back to the raw string so the server
// validator returns a useful error rather than the CLI silently dropping
// data. See BUG-1125.
func parseFieldFlag(schema models.CollectionSchema, key, raw string) any {
	for i := range schema.Fields {
		def := schema.Fields[i]
		if def.Key != key {
			continue
		}
		switch def.Type {
		// `multi_relation` parses as JSON for the reason `items.coerceValue`
		// states: a `--field k=v` token is text, and a JSON array is the only
		// way to write an ordered list in one. The two sites are kept in step
		// by hand because this one runs before the request exists; a change to
		// either owes the other.
		case "json", "multi_select", "multi_relation":
			var v any
			if err := models.DecodeJSONKeepingNumbers([]byte(raw), &v); err == nil {
				return v
			}
		case "number":
			// A JSON number literal is sent AS that literal (BUG-3202), so
			// `--field n=9007199254740993` keeps its digits; a float64 would
			// send 9007199254740992. Same rule as items.coerceValue.
			if models.IsJSONNumberLiteral(raw) {
				if f, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
					return json.Number(raw)
				}
			}
			if f, err := strconv.ParseFloat(raw, 64); err == nil {
				// Reject NaN / ±Inf — encoding/json can't marshal them, and
				// the downstream json.Marshal(fields) error is ignored, so
				// returning a non-finite float would silently drop the entire
				// fields payload. Falling back to the raw string lets the
				// server validator return a useful "must be a number" error.
				if !math.IsNaN(f) && !math.IsInf(f, 0) {
					return f
				}
			}
		case "checkbox":
			if b, err := strconv.ParseBool(raw); err == nil {
				return b
			}
		}
		// All other types (text, url, select, date, scalar relation) — string
		// is correct. NOT multi_relation, which is handled above: this line
		// used to name "relation" flatly and was false the moment a second
		// relation type existed.
		return raw
	}
	// Unknown field — let the server decide.
	return raw
}

// --- create ---

func createCmd() *cobra.Command {
	var (
		createOpKey string
		content     string
		useStdin    bool
		priority    string
		status      string
		assignee    string
		roleFlag    string
		category    string
		parentSlug  string
		tags        string
		fieldFlags  []string
		fieldsJSON  string
	)

	cmd := &cobra.Command{
		Use:     "create <collection> <title>",
		Aliases: []string{"save"},
		Short:   "Create a new item in a collection",
		Long: `Create a new item in the specified collection.

Run with --help-collections to see available collections and their status values.`,
		Example: `  pad item create task "Fix OAuth redirect" --priority high
  pad item create idea "Real-time collaboration" --category infrastructure
  pad item create plan "API Redesign" --status active
  pad item create doc "Payment Architecture" --category architecture --stdin`,
		ValidArgsFunction: completeCollectionNames,
		Args:              cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			// --stdin is read and checked FIRST, before the client is built or
			// a request is sent (BUG-3100): a blank body is refused, never
			// turned into a content-less item. See readStdinBody.
			var stdinBody string
			if useStdin {
				b, err := readStdinBody("create")
				if err != nil {
					return err
				}
				stdinBody = b
			}

			client, cfg := getClient()
			ws := getWorkspace()

			// Send the RAW slug the user typed; the server's exact-match-first
			// resolver (BUG-2578) handles shorthand without letting an alias
			// shadow a real collection of the same singular name (BUG-2630).
			// The alias fallback below preserves shorthand against servers that
			// predate the resolver. The schema fetch and the create both go
			// through the SAME fallback so typed --field values parse against —
			// and the item lands in — one collection, never a mismatched pair.
			rawSlug := args[0]
			title := args[1]

			// Build fields JSON from flags
			fields := make(map[string]interface{})
			if status != "" {
				fields["status"] = status
			}
			if priority != "" {
				fields["priority"] = priority
			}
			parentRef := parentSlug
			if parentRef != "" {
				parentItem, err := client.GetItem(ws, parentRef)
				if err != nil {
					return fmt.Errorf("parent %q not found: %w", parentRef, err)
				}
				fields["parent"] = parentItem.ID
			}
			if category != "" {
				fields["category"] = category
			}

			// Apply arbitrary --field key=value flags. Fetch the collection
			// schema so JSON / number / checkbox / multi_select fields parse
			// to their declared types (BUG-1125). Schema-fetch failure
			// degrades gracefully: all values stay as strings, matching
			// pre-fix behavior.
			var collSchema models.CollectionSchema
			// The schema lookup hits exact-match-only GetCollection, which does
			// NOT resolve slugs server-side, so its not-found is never
			// authoritative about an alias — always retry (nil gate) so a typed
			// --field parses against the aliased collection's schema. Best-effort:
			// a miss degrades to string fields either way.
			// Only arbitrary field input reads the schema; without any, the
			// request is skipped.
			if hasArbitraryFields(fieldFlags, fieldsJSON) {
				if coll, err := cli.WithCollectionAliasFallback(rawSlug, nil, func(slug string) (*models.Collection, error) {
					return client.GetCollection(ws, slug)
				}); err == nil {
					_ = models.UnmarshalItemFieldSchema([]byte(coll.Schema), &collSchema)
				}
			}
			for _, kv := range fieldFlags {
				key, val, ferr := items.SplitFieldEntry(kv)
				if errors.Is(ferr, items.ErrFieldEntryMalformed) {
					continue // historical disposition here: skip silently
				}
				if ferr != nil {
					return ferr
				}
				fields[key] = parseFieldFlag(collSchema, key, val)
			}
			if err := applyFieldsJSON(fields, fieldsJSON); err != nil {
				return err
			}

			// Pull column-named keys out of the blob before it's marshalled
			// (BUG-2583). Applied to `input` below, after construction and
			// BEFORE --assign / --role, so those dedicated flags win.
			lifted := liftColumnFields(fields, collSchema)

			fieldsJSON, _ := json.Marshal(fields)

			// Content from stdin, already read and checked at the top.
			body := content
			if useStdin {
				body = stdinBody
			}

			input := models.ItemCreate{
				Title:   title,
				Content: body,
				Fields:  string(fieldsJSON),
				Tags:    tags,
			}
			lifted.apply(&input.AssignedUserID, &input.AgentRoleID)

			// Resolve --assign (user name/email → user ID)
			if assignee != "" {
				members, merr := client.ListWorkspaceMembers(ws)
				if merr != nil {
					return fmt.Errorf("resolve assignee: %w", merr)
				}
				var found bool
				for _, m := range members {
					if strings.EqualFold(m.UserName, assignee) || strings.EqualFold(m.UserEmail, assignee) {
						input.AssignedUserID = &m.UserID
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("user %q not found in workspace members", assignee)
				}
			}

			// Resolve --role (role slug → role ID)
			if roleFlag != "" {
				role, rerr := client.GetAgentRole(ws, roleFlag)
				if rerr != nil {
					return fmt.Errorf("resolve role: %w", rerr)
				}
				if role == nil || role.ID == "" {
					// Check if any roles exist
					roles, _ := client.ListAgentRoles(ws)
					if len(roles) == 0 {
						fmt.Fprintf(os.Stderr, "No roles found. Create one with: pad role create 'Implementer' --description 'Writes code, builds features'\n")
					}
					return fmt.Errorf("role %q not found", roleFlag)
				}
				input.AgentRoleID = &role.ID
			}

			// TASK-3585: one idempotency key per invocation, so a retry of a
			// create whose answer was lost returns the item instead of a twin.
			if createOpKey == "" {
				createOpKey = uuid.NewString()
			}
			input.OpKey = createOpKey
			item, err := cli.WithCollectionAliasFallback(rawSlug, client.CollectionNotFoundIsAuthoritative, func(slug string) (*models.Item, error) {
				return client.CreateItem(ws, slug, input)
			})
			if err != nil {
				// TASK-788: emit structured marker so MCP stdio classifier
				// can surface ErrPlanLimitExceeded instead of ErrServerError.
				if apiErr := cli.AsAPIError(err); apiErr != nil {
					if apiErr.AsPlanLimit() != nil {
						cli.WritePlanLimitError(os.Stderr, apiErr)
						return cli.KeepOpKey(err, fmt.Errorf("item creation blocked: plan limit reached"))
					}
				}
				return err
			}

			// This session wrote that exact body, so it knows it, and a later
			// body write can be guarded by it as after a show. Only when the
			// answer holds the body as sent: a retry with the same --op-key
			// can return the item as someone else has since edited it, and
			// then nothing is recorded. Best effort, like show.
			if worker := client.WorkerID(); worker != "" && item.Seq >= 1 && item.Content == input.Content {
				_ = cli.RecordRead(worker, cfg.BaseURL(), item.ID, item.Seq, item.Content)
			}

			// Before the JSON early-return, and outside the ref branch below:
			// the warning goes to STDERR, so it reaches a caller piping stdout
			// into a parser — which is exactly the caller most likely to have
			// sent a mistyped key and least likely to notice.
			warnUndeclaredFields(item)
			warnOptionsAdded(item)
			warnContentPendingFlush(item)
			warnUnroutedAsk(item)

			if formatFlag == "json" {
				return cli.PrintJSON(cli.NativeItem(item))
			}

			icon := item.CollectionIcon
			if icon == "" {
				icon = "📦"
			}
			ref := cli.ItemRef(*item)
			if ref != "" {
				fmt.Printf("Created %s %s %s: %q\n", icon, item.CollectionName, ref, item.Title)
			} else {
				fmt.Printf("Created %s %s: %q (%s)\n", icon, item.CollectionName, item.Title, item.Slug)
			}
			if summary := cli.FormatFieldSummary(item.Fields); summary != "" {
				fmt.Printf("  %s\n", summary)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&content, "content", "", "item body content")
	cmd.Flags().BoolVar(&useStdin, "stdin", false, "read content from stdin")
	cmd.Flags().StringVar(&priority, "priority", "", "priority field value")
	cmd.Flags().StringVar(&status, "status", "", "status field value")
	cmd.Flags().StringVar(&assignee, "assign", "", "assign to user (name or email)")
	cmd.Flags().StringVar(&roleFlag, "role", "", "assign agent role (slug)")
	cmd.Flags().StringVar(&parentSlug, "parent", "", "parent item (ref, slug, or ID)")
	cmd.Flags().StringVar(&category, "category", "", "category field value")
	cmd.Flags().StringVar(&tags, "tags", "", "JSON array of tags")
	cmd.Flags().StringArrayVarP(&fieldFlags, "field", "f", nil, "set arbitrary field (repeatable): --field key=value; refused for implementation_notes, decision_log, github_pr and convention (create the item, then use `pad item note` / `pad item decide` / `pad github link`; conventions come from `pad library activate`)")
	cmd.Flags().StringVar(&fieldsJSON, "fields-json", "", fieldsJSONFlagUsage)

	// Shell completion for collection arg
	cmd.RegisterFlagCompletionFunc("status", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"open", "in_progress", "done", "draft", "active", "completed", "raw", "exploring", "decided"}, cobra.ShellCompDirectiveNoFileComp
	})
	cmd.RegisterFlagCompletionFunc("priority", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"low", "medium", "high", "critical"}, cobra.ShellCompDirectiveNoFileComp
	})

	// Override help to append available collections with status values
	defaultHelp := cmd.HelpFunc()
	cmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		defaultHelp(c, args)
		printAvailableCollections()
	})

	cmd.Flags().StringVar(&createOpKey, "op-key", "", "idempotency key: retrying the SAME create with the same key returns the item it created instead of a second one (default: a new key per invocation)")
	return cmd
}

// --- list ---

// Default + hard-max caps on `pad item list` result size (TASK-2000).
// The default is a safety net so a bare table/markdown `pad item list` /
// `--all` can't dump the whole workspace into an agent's context; the max
// clamps an explicit oversized `--limit`. Both bound the table payload, never
// the item body (that's handled by the summary projection). `--format json`
// WITHOUT `--limit` is not capped: a consumer parsing the array cannot see a
// stderr notice, so it pages to completion instead (BUG-4024). An explicit
// `--limit` (including 0, which means the default) keeps the cap.
const (
	defaultItemListLimit = 200
	maxItemListLimit     = 1000
)

// printItemListTruncation tells a human, on stderr, that the list stopped
// short and how to see the rest. The server says so exactly (BUG-3704); an
// older server does not, and then len==limit is the hedged guess it always was.
// The JSON auto-page path (BUG-4024) never calls it: nothing was cut short.
func printItemListTruncation(page cli.ItemListPage, n, limit int) {
	switch {
	case page.Known && page.HasMore:
		cli.Dim.Fprintf(os.Stderr, "\n(showing %d items; more exist: pass --offset %d for the next page, or --limit up to %d)\n", n, page.NextOffset, maxItemListLimit)
	case !page.Known && n == limit:
		cli.Dim.Fprintf(os.Stderr, "\n(showing %d items — capped by limit; pass --limit N to see more)\n", limit)
	}
}

func listCmd() *cobra.Command {
	return listCmdWithClient(func() *cli.Client {
		client, _ := getClient()
		return client
	})
}

func listCmdWithClient(clientFor func() *cli.Client) *cobra.Command {
	var (
		offsetNum      int
		statusFilter   string
		priorityFilter string
		assigneeFilter string
		roleFilter     string
		tagFilter      string
		parentFilter   string
		unparented     bool
		sortBy         string
		groupBy        string
		limitNum       int
		showAll        bool
		fullOutput     bool
		fieldFlags     []string
	)

	cmd := &cobra.Command{
		Use:   "list [collection]",
		Short: "List items, optionally filtered by collection",
		Long: `List items in the workspace. If a collection is specified, only items
in that collection are shown. Items with status "done" are hidden by default.`,
		Example: `  pad item list                          # all items, all collections
  pad item list tasks                    # tasks (open + in_progress by default)
  pad item list tasks --status done      # only done tasks
  pad item list tasks --group-by status  # one table per status
  pad item list ideas --status exploring # ideas being explored
  pad item list --all                    # include done/completed items`,
		Aliases:           []string{"ls"},
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeCollectionNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			groupBy = strings.TrimSpace(groupBy)
			if groupBy != "" && formatFlag == "json" {
				return errors.New("--group-by applies to table and markdown output; --format json returns a flat list")
			}
			client := clientFor()
			ws := getWorkspace()

			params := url.Values{}

			// Add field filters
			if statusFilter != "" {
				params.Set("status", statusFilter)
			} else if !showAll {
				// Default: exclude terminal statuses (done, fixed, rejected, etc.).
				// The server resolves "terminal" per-collection from each schema's
				// terminal_options, so collections with custom status vocabularies
				// (e.g. todo/drafting/scheduled) show their open items instead of
				// being hidden behind a hardcoded global allowlist (BUG-2001).
				params.Set("non_terminal", "true")
			}
			if priorityFilter != "" {
				params.Set("priority", priorityFilter)
			}
			if assigneeFilter != "" {
				// Resolve user name to ID for the API filter
				members, merr := client.ListWorkspaceMembers(ws)
				if merr != nil {
					return fmt.Errorf("failed to resolve --assign filter: %w", merr)
				}
				var resolved bool
				for _, m := range members {
					if strings.EqualFold(m.UserName, assigneeFilter) || strings.EqualFold(m.UserEmail, assigneeFilter) {
						params.Set("assigned_user_id", m.UserID)
						resolved = true
						break
					}
				}
				if !resolved {
					return fmt.Errorf("no workspace member matches --assign %q", assigneeFilter)
				}
			}
			if roleFilter != "" {
				params.Set("agent_role_id", roleFilter)
			}
			if tagFilter != "" {
				params.Set("tag", tagFilter)
			}
			if parentFilter != "" {
				params.Set("parent", parentFilter)
			}
			if unparented {
				params.Set("unparented", "true")
			}
			if sortBy != "" {
				params.Set("sort", sortBy)
			}
			// --format json with no --limit pages to completion (BUG-4024):
			// the array is the whole answer, since a caller parsing it never
			// sees the stderr notice. Detection is whether the flag was
			// passed, not its value, so an explicit --limit (even 0) keeps
			// the capped behaviour below.
			autoPage := formatFlag == "json" && !cmd.Flags().Changed("limit")

			// Apply a default limit + hard-max clamp (TASK-2000). Unbounded
			// lists (esp. --all, which spans every collection) can dump
			// megabytes into an agent's context; cap them. An explicit
			// oversized --limit is clamped down rather than rejected.
			// --limit 0 is "the default": it is clamped to
			// defaultItemListLimit, not "no limit" (BUG-4024).
			effectiveLimit := limitNum
			if effectiveLimit <= 0 {
				effectiveLimit = defaultItemListLimit
			}
			if effectiveLimit > maxItemListLimit {
				effectiveLimit = maxItemListLimit
			}
			if !autoPage {
				params.Set("limit", fmt.Sprintf("%d", effectiveLimit))
				if offsetNum > 0 {
					params.Set("offset", fmt.Sprintf("%d", offsetNum))
				}
			}

			// Apply arbitrary --field key=value filters as query params.
			//
			// The key rule is the same one the WRITE doors use, deliberately
			// (BUG-2870): one key string means one field at
			// every door. A padded key here would filter on a field nobody
			// declared and come back empty, which is indistinguishable from
			// "no rows match" — so it is refused with the same message the
			// write doors give instead of answering a question nobody asked.
			for _, kv := range fieldFlags {
				key, val, ferr := items.SplitFieldEntry(kv)
				if errors.Is(ferr, items.ErrFieldEntryMalformed) {
					continue // historical disposition here: skip silently
				}
				if ferr != nil {
					return ferr
				}
				params.Set(key, val)
			}

			var items []models.Item
			var page cli.ItemListPage
			var err error

			if !autoPage {
				client.SetWantNextSteps(true)
				defer client.SetWantNextSteps(false)
			}

			// Only --format json --full prints bodies; every other output
			// needs a preview at most.
			if formatFlag != "json" || !fullOutput {
				client.SetWantContentPreview(true)
				defer client.SetWantContentPreview(false)
			}

			if len(args) > 0 {
				// Raw slug first so an exact collection name is never shadowed
				// by its singular alias (BUG-2630); the fallback preserves
				// shorthand against pre-resolver servers (BUG-2578).
				items, err = cli.WithCollectionAliasFallback(args[0], client.CollectionNotFoundIsAuthoritative, func(slug string) ([]models.Item, error) {
					var got []models.Item
					var pg cli.ItemListPage
					var lerr error
					if autoPage {
						got, pg, lerr = client.ListAllCollectionItemsReport(ws, slug, params, offsetNum)
					} else {
						got, pg, lerr = client.ListCollectionItemsReport(ws, slug, params)
					}
					page = pg
					return got, lerr
				})
			} else if autoPage {
				items, page, err = client.ListAllItemsReport(ws, params, offsetNum)
			} else {
				items, page, err = client.ListItemsReport(ws, params)
			}
			if err != nil {
				return err
			}
			// Stderr, like the write warnings, so --format json stays
			// parseable (BUG-3480).
			if len(page.UndeclaredKeys) > 0 {
				fmt.Fprintf(os.Stderr, "warning: filtered on %s, which no schema declares (matched against the value items store)\n", strings.Join(page.UndeclaredKeys, ", "))
			}
			// The truncation notice goes to stderr after the output, in every
			// format (BUG-3704). Register printNextSteps BEFORE it so LIFO defer
			// order prints next steps after the truncation notice.
			// The auto-page path read to the end, so there is nothing to say.
			if !autoPage {
				defer printNextSteps(page.Next)
				defer printItemListTruncation(page, len(items), effectiveLimit)
			}

			if formatFlag == "json" {
				// Default to the token-light summary shape (drops the rich
				// `content` body + UUID plumbing). --full restores the full
				// models.Item shape (with native fields/tags) for callers that
				// need everything.
				if fullOutput {
					return cli.PrintJSON(cli.NativeItems(items))
				}
				return cli.PrintJSON(cli.ToItemSummaries(items))
			}

			// Default to collection grouping only for cross-collection lists;
			// an explicit collection grouping also applies to scoped lists.
			grouped := groupBy == "collection" || (len(args) == 0 && groupBy == "")

			switch {
			case formatFlag == "markdown":
				if grouped {
					renderItemsGroupedByCollectionMarkdown(os.Stdout, items)
				} else if groupBy != "" {
					renderItemsGroupedByFieldMarkdown(os.Stdout, items, groupBy)
				} else {
					cli.PrintItemMarkdown(items)
				}
			case len(items) == 0:
				fmt.Println("No items found.")
				return nil
			case grouped:
				printItemsGroupedByCollection(items)
			case groupBy != "":
				printItemsGroupedByField(items, groupBy)
			default:
				cli.PrintItemTable(items)
			}

			return nil
		},
	}

	cmd.Flags().StringVar(&statusFilter, "status", "", "filter by status (comma-separated)")
	cmd.Flags().StringVar(&priorityFilter, "priority", "", "filter by priority")
	cmd.Flags().StringVar(&assigneeFilter, "assign", "", "filter by assigned user (name or email)")
	cmd.Flags().StringVar(&roleFilter, "role", "", "filter by agent role (slug)")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "filter by tag (exact match; spans collections)")
	cmd.Flags().StringVar(&parentFilter, "parent", "", "filter by parent item (ref, slug, or ID)")
	cmd.Flags().BoolVar(&unparented, "unparented", false, "filter to items with no parent or implements relationship")
	// Early CLI-side feedback for the parent/unparented conflict. The canonical
	// enforcement is server-side in validateUnparentedListRequest
	// (internal/server/handlers_items.go); keep this in sync with it.
	cmd.MarkFlagsMutuallyExclusive("parent", "unparented")
	cmd.Flags().StringVar(&sortBy, "sort", "", "sort order (e.g. priority:desc,created_at:asc)")
	cmd.Flags().StringVar(&groupBy, "group-by", "", "group results by field (status, priority, role, collection, or any field key); table and markdown output only")
	cmd.Flags().IntVar(&limitNum, "limit", 0, fmt.Sprintf("max number of items to return (default %d, max %d; with --format json and no --limit, every matching item is returned)", defaultItemListLimit, maxItemListLimit))
	cmd.Flags().IntVar(&offsetNum, "offset", 0, "skip the first N items (for pagination)")
	cmd.Flags().BoolVar(&showAll, "all", false, "include done/completed/archived items")
	cmd.Flags().BoolVar(&fullOutput, "full", false, "JSON output only: include full content + all fields (default: token-light summary shape)")
	cmd.Flags().StringArrayVarP(&fieldFlags, "field", "f", nil, "filter by field value (repeatable): --field key=value")

	return cmd
}

type itemFieldGroup struct {
	label string
	items []models.Item
}

// groupItemsByField preserves server order within and between groups, except
// that missing values always come last.
func groupItemsByField(items []models.Item, field string) []itemFieldGroup {
	var groups []itemFieldGroup
	indices := make(map[string]int)
	var missing []models.Item
	for _, item := range items {
		var value string
		if field == "role" {
			value = item.AgentRoleSlug
		} else {
			value = fieldGroupValue(item.Fields, field)
		}
		if value == "" {
			missing = append(missing, item)
			continue
		}
		index, exists := indices[value]
		if !exists {
			index = len(groups)
			indices[value] = index
			groups = append(groups, itemFieldGroup{label: value})
		}
		groups[index].items = append(groups[index].items, item)
	}
	if len(missing) > 0 {
		groups = append(groups, itemFieldGroup{label: "(none)", items: missing})
	}
	return groups
}

// fieldGroupValue is the grouping label for one field value. Unlike the
// display helper extractFieldFromJSON it keeps values distinct: a number
// keeps its fraction, a JSON null counts as missing, and a list or object
// labels as its compact JSON.
func fieldGroupValue(fieldsJSON, key string) string {
	if fieldsJSON == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(fieldsJSON), &fields); err != nil {
		return ""
	}
	switch v := fields[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func printItemsGroupedByField(items []models.Item, field string) {
	if len(items) == 0 {
		fmt.Println("No items found.")
		return
	}
	bold := color.New(color.Bold)
	dim := color.New(color.Faint)
	for _, group := range groupItemsByField(items, field) {
		// This uses the table's ANSI stripping and also collapses newlines.
		label := cli.SanitizeMarkdownText(group.label)
		fmt.Printf("\n%s %s\n", bold.Sprint(label), dim.Sprintf("(%d)", len(group.items)))
		cli.PrintItemTable(group.items)
	}
}

func renderItemsGroupedByFieldMarkdown(w io.Writer, items []models.Item, field string) {
	if len(items) == 0 {
		fmt.Fprintln(w, "No items found.")
		return
	}
	for i, group := range groupItemsByField(items, field) {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "## %s (%d)\n\n", cli.SanitizeMarkdownText(group.label), len(group.items))
		cli.RenderItemMarkdown(w, group.items)
	}
}

// renderItemsGroupedByCollectionMarkdown is the markdown counterpart of
// printItemsGroupedByCollection (#898): one `## Icon Name (N)` heading per
// collection, each followed by its own markdown table. Grouping is kept rather
// than flattened so the markdown form carries the same information as the
// table. Heading style matches `project changelog --format markdown`.
func renderItemsGroupedByCollectionMarkdown(w io.Writer, items []models.Item) {
	if len(items) == 0 {
		fmt.Fprintln(w, "No items found.")
		return
	}

	groups := make(map[string][]models.Item)
	order := []string{}
	for _, item := range items {
		key := item.CollectionSlug
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], item)
	}

	for i, key := range order {
		groupItems := groups[key]
		// Sanitized, not raw: a newline or SGR sequence in a collection name or
		// icon would otherwise inject document structure into the heading, which
		// is the same hole the per-cell escaping closes inside the table.
		// Sanitize the parts BEFORE joining, since sanitizing trims and would
		// otherwise eat the separating space.
		label := cli.SanitizeMarkdownText(key)
		if groupItems[0].CollectionName != "" {
			label = cli.SanitizeMarkdownText(groupItems[0].CollectionName)
		}
		if icon := cli.SanitizeMarkdownText(groupItems[0].CollectionIcon); icon != "" {
			label = icon + " " + label
		}
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "## %s (%d)\n\n", label, len(groupItems))
		cli.RenderItemMarkdown(w, groupItems)
	}
}

func printItemsGroupedByCollection(items []models.Item) {
	groups := make(map[string][]models.Item)
	order := []string{}

	for _, item := range items {
		key := item.CollectionSlug
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], item)
	}

	bold := color.New(color.Bold)
	dim := color.New(color.Faint)

	for _, key := range order {
		groupItems := groups[key]
		icon := ""
		name := key
		if len(groupItems) > 0 {
			if groupItems[0].CollectionIcon != "" {
				icon = groupItems[0].CollectionIcon + " "
			}
			if groupItems[0].CollectionName != "" {
				name = groupItems[0].CollectionName
			}
		}
		fmt.Printf("\n%s%s %s\n", icon, bold.Sprint(name), dim.Sprintf("(%d)", len(groupItems)))
		fmt.Println(dim.Sprint(strings.Repeat("─", 40)))

		for _, item := range groupItems {
			ref := cli.ItemRef(item)
			refStr := ""
			if ref != "" {
				refStr = cli.BoldCyan.Sprintf("%-9s", ref)
			} else {
				refStr = "         "
			}

			statusStr := extractFieldFromJSON(item.Fields, "status")
			coloredStatus := ""
			if statusStr != "" {
				coloredStatus = " [" + cli.StatusColor(statusStr).Sprint(statusStr) + "]"
			}

			priorityStr := extractFieldFromJSON(item.Fields, "priority")
			coloredPriority := ""
			if priorityStr != "" {
				coloredPriority = "  " + cli.PriorityColor(priorityStr).Sprint(priorityStr)
			}

			fmt.Printf("  %s %s%s%s\n", refStr, item.Title, coloredStatus, coloredPriority)
		}
	}
	fmt.Println()
}

// --- show ---

// showsWholeBody reports whether the reader of an item show sees all of
// content. The range is --lines or, without it, PAD_MCP_BODY_LINES: the stdio
// MCP dispatcher asks for the full JSON and returns only those lines. A range
// that does not parse counts as partial.
func showsWholeBody(content, linesFlag string) bool {
	lines := linesFlag
	if lines == "" {
		lines = os.Getenv("PAD_MCP_BODY_LINES")
	}
	if lines == "" {
		return true
	}
	start, end, err := bodypatch.ParseLineRange(lines)
	return err == nil && bodypatch.CoversBody(content, start, end)
}

func showCmd() *cobra.Command {
	var agentOutput bool
	var linesFlag string
	cmd := &cobra.Command{
		Use:     "show <ref>",
		Aliases: []string{"read"},
		Short:   "Show item detail (fields + content)",
		Example: `  pad item show TASK-5`,
		Long: `Show item detail (fields + content).

When the server marks the stored body as BEHIND the item's live collaborative
document (an editor holds unflushed edits), the default table output says so on
its FIRST line, on stdout. --format markdown does NOT: that output is the body
verbatim, for redirecting into a file and writing back with "item update
--stdin", so a notice there would become part of the body. It prints the notice
on stderr instead. --format json carries it as the content_state field.

A --lines read of part of the body does not count as having read the body. A
later whole-body "item update" still needs a full read, or --expected-seq.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, cfg := getClient()
			ws := getWorkspace()

			// PLAN-3578: numbered lines, for targeting a patch. Parsed before the
			// read so a bad range costs no request.
			var lineStart, lineEnd int
			if linesFlag != "" {
				if agentOutput {
					return fmt.Errorf("--lines conflicts with --agent; use one")
				}
				var perr error
				if lineStart, lineEnd, perr = bodypatch.ParseLineRange(linesFlag); perr != nil {
					return perr
				}
			}
			if linesFlag == "" {
				client.SetWantNextSteps(true)
				defer client.SetWantNextSteps(false)
			}
			item, nextSteps, err := client.GetItemReport(ws, args[0])
			if err != nil {
				return err
			}
			if linesFlag == "" {
				defer printNextSteps(nextSteps)
			}
			// Call only once the body is on stdout: a read recorded for output
			// nobody saw would guard a later update with the wrong version.
			recordRead := func() {
				if worker := client.WorkerID(); worker != "" && showsWholeBody(item.Content, linesFlag) {
					_ = cli.RecordRead(worker, cfg.BaseURL(), item.ID, item.Seq, item.Content)
				}
			}
			if agentOutput {
				if err := cli.PrintJSONCompact(cli.ToItemAgentView(*item)); err != nil {
					return err
				}
				recordRead()
				return nil
			}
			if linesFlag != "" {
				lines, from, to, total := bodypatch.SliceBodyLines(item.Content, lineStart, lineEnd)
				out := bodypatch.BodyLines{Ref: cli.ItemRef(*item), Seq: item.Seq, ContentState: item.ContentState,
					Start: from, End: to, TotalLines: total, Lines: lines}
				if formatFlag == "json" {
					if err := cli.PrintJSON(out); err != nil {
						return err
					}
					recordRead()
					return nil
				}
				if _, err := fmt.Printf("%s · seq %d · lines %d-%d of %d\n", out.Ref, out.Seq, from, to, total); err != nil {
					return err
				}
				if item.ContentState != "" {
					if _, err := fmt.Printf("content_state: %s (the stored body is behind the live document)\n", item.ContentState); err != nil {
						return err
					}
				}
				for _, l := range lines {
					if _, err := fmt.Printf("%5d  %s\n", l.N, l.Text); err != nil {
						return err
					}
				}
				recordRead()
				return nil
			}

			// PLAN-1593 / TASK-1596: fetch the top 5 backlinks
			// alongside the item so the show command always carries
			// the "Mentioned in" context. Failures are non-fatal —
			// the item view should still render even if the
			// backlinks endpoint is unavailable (e.g. a pre-Phase-1
			// server, or transient I/O). slog at debug would be
			// ideal but show is a terminal command; we just swallow
			// silently to avoid noise in agent transcripts.
			backlinksTop, _ := client.GetBacklinks(ws, item.ID, 5, 0)

			if formatFlag == "json" {
				// Wrap with the inline `backlinks_top` field and shadow
				// models.Item's JSON-string Fields/Tags with native JSON
				// (BUG-4812). Every other key on `item` stays byte-for-byte
				// as before, including full fields without stripping
				// implementation_notes or decision_log.
				type wrappedItem struct {
					*models.Item
					Fields       json.RawMessage   `json:"fields"`
					Tags         json.RawMessage   `json:"tags"`
					BacklinksTop []models.Backlink `json:"backlinks_top,omitempty"`
				}
				if err := cli.PrintJSON(wrappedItem{
					Item:         item,
					Fields:       cli.NativeJSONOr(item.Fields, "{}"),
					Tags:         cli.NativeJSONOr(item.Tags, "[]"),
					BacklinksTop: backlinksTop,
				}); err != nil {
					return err
				}
				recordRead()
				return nil
			}

			if formatFlag == "markdown" {
				// The body is written VERBATIM — no trailing newline of our
				// own (IDEA-2937). `--format markdown` is the machine-facing
				// surface: agents and tools read a body here and write the
				// same bytes back with `item update --stdin`, and the write
				// path stores them exactly as sent. A `Println` here made
				// that round trip append one newline per cycle, without
				// bound. (The `$(...)` capture that LOSES a byte is a
				// different thing and is not fixed by this: command
				// substitution strips every trailing newline from whatever
				// it captures, `cat` included, before and after this change.)
				// The human-facing surface is the default table format
				// below, which still ends the body with a newline.
				warnContentStale(item)
				// The body only, so an empty body prints nothing. Say so on
				// stderr (stdout stays verbatim for the round trip): an agent
				// that reached for this format to READ the item would otherwise
				// see 0 bytes for a title-only item (TASK-3451).
				// Not when the stored body is stale: the live document may hold
				// text, and the warning above already says so.
				if item.Content == "" && !models.IsContentStateStale(item.ContentState) {
					fmt.Fprintf(os.Stderr, "%s has no body; --format markdown prints the body only. Use `pad item show %s --agent` for its title, status and fields.\n", item.Ref, item.Ref)
				}
				if _, err := fmt.Print(item.Content); err != nil {
					return err
				}
				recordRead()
				return nil
			}

			// Table format: show metadata + fields + content. A stale body is
			// announced FIRST and on STDOUT here (TASK-3132): the table is the
			// human surface, and an agent piping it through `tail`/`head` or
			// discarding stderr never saw the old stderr-only notice. Markdown
			// keeps stderr (above) because its stdout is the body itself.
			printStaleBodyLine(item)
			cli.PrintItemMeta(item)

			// Print fields (skip internal keys like github_pr which are shown separately)
			if item.Fields != "" && item.Fields != "{}" {
				var fields map[string]interface{}
				// Numbers keep their digits (BUG-3448).
				if err := models.DecodeJSONKeepingNumbers([]byte(item.Fields), &fields); err == nil {
					for k, v := range fields {
						if models.IsReservedItemField(k) {
							continue // shown in dedicated section below
						}
						if item.Convention != nil && (k == "category" || k == "trigger" || k == "scope" || k == "priority" || k == "enforcement" || k == "surfaces" || k == "commands") {
							continue // shown in dedicated section below
						}
						// U6: a relation's stored value is an item id, which
						// tells a reader nothing. The response already carries
						// the hydrated target, so this is a render, not a
						// lookup — and it falls back to the raw value when the
						// field is not a relation or was not hydrated.
						if target, ok := item.RelationTargets[k]; ok {
							if rendered := cli.RenderRelationTargets(target); rendered != "" {
								fmt.Printf("%-12s %s\n", k+":", rendered)
								continue
							}
						}
						fmt.Printf("%-12s %s\n", k+":", cli.FormatFieldValue(v))
					}
					fmt.Println("---")
				}
			}

			// The stale-body notice for this format is the first line above,
			// printed before the empty-body check for the reason it used to sit
			// here: an item whose STORED body is empty while its document holds
			// the real text is exactly that case.
			if item.Content != "" {
				if _, err := fmt.Println(item.Content); err != nil {
					return err
				}
			}
			recordRead()

			// Show linked code context if present
			if pr := extractPRFromItem(item); pr != nil {
				fmt.Println("\n--- GitHub PR ---")
				prNum := ""
				if pr.Number > 0 {
					prNum = fmt.Sprintf("#%d", pr.Number)
				}
				stateColor := prStateColor(pr.State)
				fmt.Printf("PR %-6s  %s  %s\n", prNum, stateColor.Sprint(pr.State), color.New(color.Faint).Sprint(pr.URL))
				fmt.Printf("  %q\n", pr.Title)
				if item.CodeContext != nil {
					if item.CodeContext.Branch != "" {
						fmt.Printf("Branch: %s\n", color.New(color.Faint).Sprint(item.CodeContext.Branch))
					}
					if item.CodeContext.Repo != "" {
						fmt.Printf("Repo:   %s\n", color.New(color.Faint).Sprint(item.CodeContext.Repo))
					}
				}
			}

			if len(item.ImplementationNotes) > 0 {
				fmt.Println("\n--- Implementation Notes ---")
				for _, note := range item.ImplementationNotes {
					printStructuredTimelineEntry(note.CreatedAt, note.CreatedBy, note.Summary, note.Details)
				}
			}

			if len(item.DecisionLog) > 0 {
				fmt.Println("\n--- Decision Log ---")
				for _, decision := range item.DecisionLog {
					printStructuredTimelineEntry(decision.CreatedAt, decision.CreatedBy, decision.Decision, decision.Rationale)
				}
			}

			if item.Convention != nil {
				fmt.Printf("\n--- %s Metadata ---\n", metadataKindLabel(item.CollectionSlug, item.CollectionName))
				if item.Convention.Category != "" {
					fmt.Printf("Category:    %s\n", item.Convention.Category)
				}
				if item.Convention.Trigger != "" {
					fmt.Printf("Trigger:     %s\n", item.Convention.Trigger)
				}
				if len(item.Convention.Surfaces) > 0 {
					fmt.Printf("Surfaces:    %s\n", strings.Join(item.Convention.Surfaces, ", "))
				}
				if item.Convention.Enforcement != "" {
					fmt.Printf("Enforcement: %s\n", item.Convention.Enforcement)
				}
				if len(item.Convention.Commands) > 0 {
					fmt.Println("Commands:")
					for _, command := range item.Convention.Commands {
						fmt.Printf("  - %s\n", command)
					}
				}
			}

			// Show dependencies and lineage relationships
			links, err := client.GetItemLinks(ws, item.ID)
			if err == nil && len(links) > 0 {
				var blocks []string
				var blockedBy []string
				for _, link := range links {
					if link.LinkType != models.ItemLinkTypeBlocks {
						continue
					}
					if link.SourceID == item.ID {
						blocks = append(blocks, linkEndpointDisplay(link, false))
					} else if link.TargetID == item.ID {
						blockedBy = append(blockedBy, linkEndpointDisplay(link, true))
					}
				}
				if len(blocks) > 0 || len(blockedBy) > 0 {
					fmt.Println("\n--- Dependencies ---")
					if len(blocks) > 0 {
						fmt.Printf("%s %s\n", color.New(color.FgYellow, color.Bold).Sprint("Blocks:"), strings.Join(blocks, ", "))
					}
					if len(blockedBy) > 0 {
						fmt.Printf("%s %s\n", color.New(color.FgRed, color.Bold).Sprint("Blocked by:"), strings.Join(blockedBy, ", "))
					}
				}

				lineageSections := buildLineageSections(item, links)
				if len(lineageSections) > 0 {
					fmt.Println("\n--- Lineage ---")
					for _, section := range lineageSections {
						fmt.Printf("%s %s\n", color.New(color.FgCyan, color.Bold).Sprint(section.Title+":"), strings.Join(section.Entries, ", "))
					}
				}
			}

			if item.DerivedClosure != nil {
				fmt.Println("\n--- Derived Closure ---")
				fmt.Println(item.DerivedClosure.Summary)
			}

			// Show recent comments
			comments, err := client.ListComments(ws, item.ID)
			if err == nil && len(comments) > 0 {
				fmt.Println("\n--- Comments ---")
				// Show last 5 comments
				start := 0
				if len(comments) > 5 {
					start = len(comments) - 5
					fmt.Printf("(%d earlier comments not shown)\n\n", start)
				}
				cli.PrintCommentTable(comments[start:])
			}

			// PLAN-1593 / TASK-1596: inline top-5 backlinks. Use the
			// list we already fetched above so we don't double-query.
			// Hidden when no backlinks — most items don't have any
			// and we don't want to clutter the show output with
			// empty sections.
			if len(backlinksTop) > 0 {
				fmt.Println("\n--- Mentioned in ---")
				for _, bl := range backlinksTop {
					header := bl.SourceRef + " " + bl.SourceTitle
					if bl.SourceCollectionIcon != "" {
						header = bl.SourceCollectionIcon + " " + header
					}
					if bl.SourceWorkspaceSlug != "" {
						// Cross-workspace badge — make the foreign
						// workspace visible so the user knows the
						// source lives elsewhere.
						header += "  " + color.New(color.Faint).Sprint("→ "+bl.SourceWorkspaceSlug)
					}
					fmt.Printf("%s\n", cli.Bold.Sprint(header))
					if bl.Snippet != "" {
						cli.Dim.Printf("  %s\n", bl.Snippet)
					}
				}
				// Hint at the full list when we hit the cap and there
				// might be more. The handler returns up to 5 here;
				// if exactly 5 came back, the user likely has more
				// and we point them at the dedicated command.
				if len(backlinksTop) == 5 {
					cli.Dim.Printf("\n(run `pad item backlinks %s` for the full list)\n", args[0])
				}
			}

			return nil
		},
	}
	cmd.Flags().BoolVar(&agentOutput, "agent", false, "return compact agent-oriented JSON")
	cmd.Flags().StringVar(&linesFlag, "lines", "", "show only these body lines, numbered (A-B, A- or A; 1-based), with the seq: for targeting pad item patch. Line numbers are for reading; a patch anchors on text")
	return cmd
}

// --- open ---

func itemOpenCmd() *cobra.Command {
	return itemOpenCmdWithOpener(openBrowser)
}

func itemOpenCmdWithOpener(opener func(string) error) *cobra.Command {
	return &cobra.Command{
		Use:     "open <ref>",
		Short:   "Open an item in the Pad web UI",
		Example: `  pad item open TASK-5`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, cfg := getClient()
			ws := getWorkspace()

			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return err
			}

			workspace, err := client.GetWorkspace(ws)
			if err != nil {
				return err
			}

			itemPath, err := itemWebPath(*workspace, *item)
			if err != nil {
				return err
			}

			baseURL := cfg.BrowserURL()
			itemURL := baseURL + itemPath
			cmd.Printf("Opening %s\n", itemURL)
			return opener(itemURL)
		},
	}
}

// nameItemInError puts the item's ref where a server error echoes its ID, for a
// request that addressed an already resolved item by ID.
func nameItemInError(err error, item *models.Item) error {
	apiErr := cli.AsAPIError(err)
	if apiErr == nil || item.ID == "" {
		return err
	}
	name := cli.ItemRef(*item)
	if name == "" {
		name = item.Slug
	}
	apiErr.Message = strings.ReplaceAll(apiErr.Message, item.ID, name)
	return err
}

func itemWebPath(workspace models.Workspace, item models.Item) (string, error) {
	if workspace.OwnerUsername == "" {
		return "", fmt.Errorf("workspace %q has no owner username", workspace.Slug)
	}

	itemID := cli.ItemRef(item)
	if itemID == "" {
		itemID = item.Slug
	}

	return fmt.Sprintf("/%s/%s/%s/%s",
		url.PathEscape(workspace.OwnerUsername),
		url.PathEscape(workspace.Slug),
		url.PathEscape(item.CollectionSlug),
		url.PathEscape(itemID),
	), nil
}

// --- update ---

func updateCmd() *cobra.Command {
	var (
		title                 string
		content               string
		useStdin              bool
		status                string
		priority              string
		assignee              string
		roleFlag              string
		parentFlag            string
		category              string
		tags                  string
		fieldFlags            []string
		fieldsJSON            string
		comment               string
		force                 bool
		sortOrder             int
		expectedUpdatedAt     string
		expectedSeq           int64
		overwritePendingEdits bool
		replaceBody           bool
		clearAssignedUser     bool
		clearAgentRole        bool
		clearParent           bool
		clearContent          bool
	)

	cmd := &cobra.Command{
		Use:   "update <ref> [--field value...]",
		Short: "Update an item's fields or content",
		Long: `Update an existing item. Only the specified fields are changed.

Items can be referenced by issue ID (e.g. TASK-5) or slug.

When --content is written while someone has the item open in an editor, the
markdown goes to that live document first and the stored copy is updated only by
a later collab-snapshot flush — usually from the tab that applied it, though any
such write updates the row. The response echoes what you sent and carries
warnings.content_outcome=applied_pending_flush; a warning line is printed to
stderr, and the last line of stdout says the body went to the open editor. A "pad item show" before such a flush lands reads the stored copy and shows
the PREVIOUS content — that is the lag, not a failed write. Nothing here
guarantees the flush happens (see BUG-3000), so the window has no stated
duration.

--stdin REPLACES the body with what it reads, and a blank read (empty or
whitespace-only) is refused before anything is sent, because it is what a lost
heredoc looks like. To empty a body on purpose, use --clear-content.

In a registered session, a body write without a version token uses the seq
from your last pad item show of that item. If the body changed since then,
the write is refused with a conflict. Field-only changes advance the seq
automatically. Without a recorded read the write is unguarded: an agent
session's is refused and nothing is written, a person's goes through with a
warning.
Creating an item counts as reading it when the server stored the body as sent.
Use --expected-seq to choose the version or --replace to overwrite on purpose.

Pad remembers only the newest read of each item. If you edit an older copy
after a newer read, the newer read guards your write. Pass --expected-seq
with the seq of the copy you actually edited to protect against that gap.`,
		Example: `  pad item update TASK-5 --status done
  pad item update TASK-5 --status done --comment "Fixed the login bug"
  pad item update PLAN-2 --status active --priority high
  pad item update DOC-3 --stdin --expected-seq 41 < updated-doc.md
  pad item update DOC-3 --stdin --replace < replacement.md
  pad item update DOC-3 --clear-content`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// AN EMPTY --parent IS REFUSED, not ignored (BUG-2941) — and it is
			// refused HERE, before the client is built or a single request is
			// sent. The first draft put this beside the
			// parent handling further down, which is after the GetItem below,
			// so a refused call still made a request; a test that only watched
			// for WRITES would have passed a version that refuses after
			// fetching, and did.
			//
			// `--parent ""` is naturally READ as "detach this item" — that is
			// the caller's intent, never what the code did — and for a long
			// time it exited 0 and printed the updated item while doing nothing:
			// `hasFieldChanges` tests `parentRef != ""`, so an empty value
			// contributed no patch and the key the server's clear-path needs
			// (`parent` present, empty) never went on the wire. BUG-2078
			// shipped `--clear-parent` as the working route and left this one
			// looking like it worked; getpad.dev's CLI reference still taught
			// the empty form as the way to detach, which is where the
			// expectation came from.
			//
			// Refusing rather than quietly aliasing it to --clear-parent: two
			// spellings for one operation is what produced the confusion, and
			// naming the flag that does the job is the actionable answer.
			//
			// UPDATE only, deliberately. On `item create` an empty --parent
			// expresses nothing to ignore — there is no parent to detach —
			// and `--parent "$MAYBE_EMPTY"` is a normal shell idiom there.
			// Same asymmetry as v0.18/v0.19's update-only clear flags.
			if cmd.Flags().Changed("parent") && parentFlag == "" {
				return fmt.Errorf(`--parent "" does not detach an item and never did — it is silently ignored; use --clear-parent to remove the parent link`)
			}

			// BODY WRITES are decided here too, before any request (BUG-3100).
			// A blank --stdin used to REPLACE the body with nothing: a lost
			// heredoc silently wiped the item (IDEA-3131 is one). It is now
			// refused, and clearing a body has its own explicit door,
			// --clear-content, so nothing that was possible is removed.
			// `--content ""` stays a no-op, as before: making it a clear would
			// turn an unset shell variable into a wipe.
			if clearContent && (useStdin || cmd.Flags().Changed("content")) {
				return fmt.Errorf("--clear-content conflicts with --content and --stdin; drop one")
			}
			// PLAN-3555: --replace says "no version token, on purpose". With a
			// token it contradicts itself, and without a body it has nothing to
			// replace; both are refused before anything is sent.
			if replaceBody {
				if cmd.Flags().Changed("expected-seq") || expectedUpdatedAt != "" {
					return fmt.Errorf("--replace conflicts with --expected-seq and --expected-updated-at: a token guards the write, --replace says it is deliberately unguarded; drop one")
				}
				if !useStdin && !clearContent && content == "" {
					return fmt.Errorf("--replace applies to a body write: pass it with --content, --stdin or --clear-content")
				}
			}
			var stdinBody string
			if useStdin {
				b, err := readStdinBody("update")
				if err != nil {
					return err
				}
				stdinBody = b
			}

			client, cfg := getClient()
			ws := getWorkspace()
			slug := args[0]

			// The current item is read only when this command uses it: a body
			// write needs its body (the version guard and the outcome line),
			// and arbitrary fields and --clear-parent need its collection's
			// schema. Anything else is one PATCH, which the server resolves
			// and authorizes itself. item is nil when it was not read.
			needsSchema := hasArbitraryFields(fieldFlags, fieldsJSON) || clearParent
			writesBody := useStdin || clearContent || content != ""
			var item *models.Item
			if needsSchema || writesBody {
				var err error
				if item, err = client.GetItem(ws, slug); err != nil {
					return err
				}
			}

			input := models.ItemUpdate{}

			if title != "" {
				input.Title = &title
			}

			// --sort-order sets the top-level items.sort_order column.
			// Don't accept negative values — sort_order is an ascending
			// rank, and the drag handler in ChildItems.svelte assumes
			// non-negative indices.
			if cmd.Flags().Changed("sort-order") {
				if sortOrder < 0 {
					return fmt.Errorf("--sort-order must be >= 0")
				}
				input.SortOrder = &sortOrder
			}

			// Handle content. --stdin was read and checked at the top.
			if useStdin {
				input.Content = &stdinBody
			} else if clearContent {
				empty := ""
				input.Content = &empty
			} else if content != "" {
				input.Content = &content
			}

			if tags != "" {
				input.Tags = &tags
			}
			if comment != "" {
				input.Comment = &comment
			}
			if force {
				input.Force = true
			}
			if expectedUpdatedAt != "" {
				input.ExpectedUpdatedAt = expectedUpdatedAt
			}
			// BUG-3037: the strong token. `updated_at` is second-resolution, so
			// two writes inside one second both match it and neither conflicts —
			// `--expected-updated-at` cannot refuse the race it exists to refuse.
			// `seq` is bumped on every mutation of the row, so it can.
			//
			// PRESENCE, not value. `0` is the flag's zero value
			// AND a value a user can type, so `if expectedSeq != 0` silently
			// DROPPED `--expected-seq 0` and sent an unguarded write — the one
			// outcome a caller asking for a guard must never get. `Changed` is
			// the only thing that distinguishes them, and forwarding the 0 lets
			// the server answer with its 400 instead of this door inventing a
			// different verdict.
			if cmd.Flags().Changed("expected-seq") {
				input.ExpectedSeq = &expectedSeq
			}
			// BUG-3133: a token-guarded content write is refused while a
			// browser tab holds unflushed edits; this says replace them.
			if overwritePendingEdits {
				input.OverwritePendingEdits = true
			}
			input.Replace = replaceBody

			// Build a FIELD-LEVEL patch carrying ONLY the keys this command
			// changes (TASK-2022 / IDEA-1480). The server shallow-merges it
			// onto the item's current fields inside the write transaction, so
			// two concurrent `pad item update` calls touching different fields
			// no longer clobber each other — the old read-modify-write here
			// (fetch item, merge locally, send the whole blob) lost the later
			// writer's change on the last write.
			parentRef := parentFlag

			hasFieldChanges := status != "" || priority != "" || assignee != "" || parentRef != "" || category != "" || len(fieldFlags) > 0 || fieldsJSON != "" || clearParent
			if hasFieldChanges {
				patch := make(map[string]interface{})

				if status != "" {
					patch["status"] = status
				}
				if priority != "" {
					patch["priority"] = priority
				}
				if parentRef != "" {
					parentItem, err := client.GetItem(ws, parentRef)
					if err != nil {
						return fmt.Errorf("parent %q not found: %w", parentRef, err)
					}
					patch["parent"] = parentItem.ID
				}
				if category != "" {
					patch["category"] = category
				}

				// Apply arbitrary --field key=value flags. Fetch the
				// collection schema (using the item's own collection slug)
				// so JSON / number / checkbox / multi_select fields parse
				// to their declared types (BUG-1125). Schema-fetch failure
				// degrades gracefully: all values stay as strings.
				var collSchema models.CollectionSchema
				if needsSchema && item.CollectionSlug != "" {
					if coll, err := client.GetCollection(ws, item.CollectionSlug); err == nil {
						_ = models.UnmarshalItemFieldSchema([]byte(coll.Schema), &collSchema)
					}
				}
				for _, kv := range fieldFlags {
					key, val, ferr := items.SplitFieldEntry(kv)
					if errors.Is(ferr, items.ErrFieldEntryMalformed) {
						continue // historical disposition here: skip silently
					}
					if ferr != nil {
						return ferr
					}
					patch[key] = parseFieldFlag(collSchema, key, val)
				}
				if err := applyFieldsJSON(patch, fieldsJSON); err != nil {
					return err
				}

				// Pull column-named keys out of the patch (BUG-2583) and apply
				// them as column writes. Applied BEFORE --assign / --role below,
				// so those dedicated flags win on conflict.
				liftColumnFields(patch, collSchema).apply(&input.AssignedUserID, &input.AgentRoleID)

				// --clear-parent, checked HERE — after the named --parent
				// resolution, the --field overlay, AND liftColumnFields —
				// not up front. extractParentLink
				// (internal/server/handlers_items.go) resolves the parent
				// link from EITHER a "parent" or a "plan" key in fields_patch,
				// so a competing value can arrive by three different routes:
				// --parent itself, --field parent=<ref>, or the "plan" alias
				// via --field plan=<ref>. An early check right after --parent
				// only caught the first; `--clear-parent --field parent=X`
				// (or `--field plan=X`) reached the wire unrejected and the
				// `if clearParent { patch["parent"] = "" }` that used to sit
				// beside it ran BEFORE the --field loop, so the loop's
				// `patch[kv[:idx]] = ...` silently overwrote the clear with
				// the set. Checking both keys after every patch-building step
				// closes both bypasses at once.
				if clearParent {
					// Refuse when the TARGET COLLECTION'S SCHEMA declares its
					// own "parent" or "plan" field.
					// extractParentLink (internal/server/handlers_items.go
					// ~L606-610, pre-existing documented policy: "Skip this
					// if the schema actually defines a field with that key")
					// skips hierarchy handling ENTIRELY for a schema-shadowed
					// key and instead lets it fall through as an ordinary
					// field write — so on a shadowed collection,
					// `patch["parent"] = ""` below would report success while
					// silently blanking the user's data field AND leaving
					// the real hierarchy link untouched. Reproduced
					// empirically before this guard existed: success
					// reported, hierarchy link unchanged, fields blob
					// "parent" -> "".
					//
					// The wire shape {"parent":""} cannot distinguish
					// clear-hierarchy intent from a legitimate
					// blank-my-schema-field write once it reaches the
					// server — the ambiguity is created HERE, at the surface
					// that accepted --clear-parent, so this surface must
					// refuse rather than push the decision server-side.
					// needsSchema covers --clear-parent, so collSchema is
					// loaded here even without --field.
					for _, f := range collSchema.Fields {
						if f.Key == "parent" || f.Key == "plan" {
							return fmt.Errorf("--clear-parent: this collection defines its own %q field, so the hierarchy-clear flag can't be expressed for it", f.Key)
						}
					}
					for _, key := range []string{"parent", "plan"} {
						if v, ok := patch[key].(string); ok && v != "" {
							return fmt.Errorf("--clear-parent conflicts with setting a parent in the same update (via %q); drop one", key)
						}
					}
					// Present-but-empty is the server's clear signal: parentProvided
					// becomes true whenever the "parent" key exists in fields_patch,
					// and an empty value clears the link rather than setting it. An
					// absent key (the old `--parent ""` no-op) never reaches
					// parentProvided at all.
					patch["parent"] = ""
				}

				// An empty patch never reaches the wire: ItemUpdate.FieldsPatch
				// carries `omitempty`, so `--field assigned_user_id=` on its own
				// sends the column write and no fields_patch at all. Assigning
				// unconditionally is therefore correct AND simpler than guarding
				// on len — a guard here would read as load-bearing while doing
				// nothing (verified by mutation: removing it changed no test).
				input.FieldsPatch = patch
			}

			// Resolve --assign (user name/email → user ID)
			if assignee != "" {
				members, merr := client.ListWorkspaceMembers(ws)
				if merr != nil {
					return fmt.Errorf("resolve assignee: %w", merr)
				}
				var found bool
				for _, m := range members {
					if strings.EqualFold(m.UserName, assignee) || strings.EqualFold(m.UserEmail, assignee) {
						input.AssignedUserID = &m.UserID
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("user %q not found in workspace members", assignee)
				}
			}

			// Resolve --role (role slug → role ID)
			if roleFlag != "" {
				role, rerr := client.GetAgentRole(ws, roleFlag)
				if rerr != nil {
					return fmt.Errorf("resolve role: %w", rerr)
				}
				if role == nil || role.ID == "" {
					roles, _ := client.ListAgentRoles(ws)
					if len(roles) == 0 {
						fmt.Fprintf(os.Stderr, "No roles found. Create one with: pad role create 'Implementer' --description 'Writes code, builds features'\n")
					}
					return fmt.Errorf("role %q not found", roleFlag)
				}
				input.AgentRoleID = &role.ID
			}

			// --clear-assigned-user / --clear-agent-role (IDEA-2584).
			//
			// These reach `ClearAssignedUser` / `ClearAgentRole`, which the
			// store has honoured since BUG-2566 on the same branch as the
			// empty-string form. Nothing new server-side; this is the
			// DISCOVERABLE name for a clear, and the only one that survives
			// the MCP catalog (a bareword bool becomes a bareword flag
			// through BuildCLIArgs, so stdio agents get it too — a bare
			// `assigned_user_id: ""` param cannot reach stdio at all).
			//
			// A SIMULTANEOUS SET-AND-CLEAR IS REJECTED, not silently
			// resolved. The store's branch order is
			// `if AssignedUserID != "" { set } else if ClearAssignedUser {
			// clear }` — so sending both makes the clear a silent no-op and
			// the assignment win. An earlier draft of this code claimed the
			// opposite in a comment and "tested" it by asserting the flag
			// was SET rather than that the item ended up unassigned; the
			// test passed and the behaviour was backwards.
			//
			// Checked HERE, after --assign / --role resolution and after the
			// --field lift, so it catches every route to a competing value:
			// `--assign wren`, `--field assigned_user_id=<uuid>`, or a
			// direct ID. A cobra MarkFlagsMutuallyExclusive would only
			// catch the first.
			if clearAssignedUser {
				if input.AssignedUserID != nil && *input.AssignedUserID != "" {
					return fmt.Errorf("--clear-assigned-user conflicts with assigning a user in the same update; drop one")
				}
				input.ClearAssignedUser = true
			}
			if clearAgentRole {
				if input.AgentRoleID != nil && *input.AgentRoleID != "" {
					return fmt.Errorf("--clear-agent-role conflicts with setting a role in the same update; drop one")
				}
				input.ClearAgentRole = true
			}

			var autoSeq *int64
			var readSeq int64
			var warningSuffix string
			if input.Content != nil && input.ExpectedSeq == nil && !cmd.Flags().Changed("expected-updated-at") && !input.Replace {
				autoSeq, readSeq, warningSuffix = bodyWriteGuard(client.WorkerID(), cfg.BaseURL(), item)
				input.ExpectedSeq = autoSeq
			}
			readRef := slug
			if item != nil {
				readRef = cmp.Or(item.Ref, cli.ItemRef(*item), slug)
			}
			updated, err := client.UpdateItem(ws, slug, input)
			if err != nil {
				// IDEA-1494: render the open-children list when the
				// server rejected the transition because the item has
				// non-terminal children. The detailed list comes from
				// the same structured payload MCP clients consume so
				// the human and machine views agree.
				if apiErr := cli.AsAPIError(err); apiErr != nil {
					if apiErr.Code == "schedule_active" {
						cli.WriteScheduleActiveError(os.Stderr, apiErr)
						return fmt.Errorf("update rejected: recurring schedule active")
					}
					if oc := apiErr.AsOpenChildren(); oc != nil {
						cli.WriteOpenChildrenError(os.Stderr, apiErr, oc)
						// Return a bare error so cobra exits non-zero
						// without re-printing the (now-rendered) details.
						return fmt.Errorf("update rejected: open children present")
					}
					// TASK-2022: render the optimistic-concurrency conflict
					// from the same structured payload MCP clients consume.
					if uc := apiErr.AsUpdateConflict(); uc != nil {
						cli.WriteUpdateConflictError(os.Stderr, apiErr, uc)
						if autoSeq != nil {
							fmt.Fprintln(os.Stderr, autoGuardConflictLine(readRef, readSeq, *autoSeq))
						}
						return fmt.Errorf("update rejected: item was modified by another writer")
					}
					// TASK-5221: an agent session's body write that carried no
					// version. When the session could not supply one, say why.
					if d := apiErr.AsContentWriteUnguarded(); d != nil {
						cli.WriteContentWriteUnguardedError(os.Stderr, apiErr, d)
						fmt.Fprintln(os.Stderr, unguardedRefusalLine(readRef, warningSuffix))
						return fmt.Errorf("update rejected: the body write named no version")
					}
					// BUG-3133: rendered from the same structured payload, so
					// the MCP stdio transport lifts the code instead of
					// reading this as a server_error.
					if apiErr.AsContentPendingFlush() {
						cli.WriteContentPendingFlushError(os.Stderr, apiErr)
						if apiErr.ContentSetAsideRows() > 0 {
							return fmt.Errorf("update rejected: the item holds edits an editor upgrade set aside")
						}
						return fmt.Errorf("update rejected: the item has unflushed collaborative edits")
					}
				}
				return err
			}

			// Stderr, before the JSON early-return — see the note on the
			// create path.
			warnUndeclaredFields(updated)
			warnContentPendingFlush(updated)
			if autoSeq != nil {
				fmt.Fprintf(os.Stderr, "note: guarded by the body of %s this session last read or created (seq %d); pass --expected-seq to choose the version yourself, or --replace to overwrite.\n", readRef, *autoSeq)
			} else {
				warnUnguardedContentWrite(&input, warningSuffix)
			}
			warnUnroutedAsk(updated)
			warnReminderPaused(updated)
			warnCommentUnconfirmed(updated)

			if formatFlag == "json" {
				return cli.PrintJSON(cli.NativeItem(updated))
			}

			ref := cli.ItemRef(*updated)
			if ref != "" {
				fmt.Printf("Updated %s %q\n", ref, updated.Title)
			} else {
				fmt.Printf("Updated %q (%s)\n", updated.Title, updated.Slug)
			}
			if summary := cli.FormatFieldSummary(updated.Fields); summary != "" {
				fmt.Printf("  %s\n", summary)
			}
			// The body outcome is the LAST stdout line (TASK-3132), so it
			// survives `| tail -1` and a discarded stderr: "Updated REF" alone
			// was identical for a one-character edit, a full replace and a
			// write that went to an open editor. Last, not appended to the
			// "Updated" line: the field summary above follows that line
			// whenever the item has fields, which is nearly always, so an
			// outcome there is exactly what `tail -1` drops (#1416, pinned with a
			// fields-bearing item).
			if input.Content != nil {
				fmt.Printf("  %s\n", bodyOutcome(len(item.Content), len(*input.Content), clearContent,
					updated.Warnings != nil && updated.Warnings.ContentOutcome == models.ContentOutcomeAppliedPendingFlush))
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&title, "title", "", "update title")
	cmd.Flags().StringVar(&content, "content", "", "REPLACE the whole body with this text (an empty value is ignored; use --clear-content)")
	cmd.Flags().BoolVar(&useStdin, "stdin", false, "REPLACE the whole body with what is read from stdin (a blank read is refused)")
	cmd.Flags().StringVar(&status, "status", "", "update status field")
	cmd.Flags().StringVar(&priority, "priority", "", "update priority field")
	cmd.Flags().StringVar(&assignee, "assign", "", "assign to user (name or email)")
	cmd.Flags().StringVar(&roleFlag, "role", "", "assign agent role (slug)")
	cmd.Flags().StringVar(&parentFlag, "parent", "", "update parent item (ref, slug, or ID); an empty --parent \"\" is REFUSED, it does not clear — use --clear-parent")
	cmd.Flags().StringVar(&category, "category", "", "update category field")
	cmd.Flags().StringVar(&tags, "tags", "", "update tags (JSON array)")
	cmd.Flags().StringArrayVarP(&fieldFlags, "field", "f", nil, "set a field (repeatable): --field key=value; refused for implementation_notes (use `pad item note`), decision_log (`pad item decide`), github_pr (`pad github link`) and convention (`pad library activate`)")
	cmd.Flags().StringVar(&fieldsJSON, "fields-json", "", fieldsJSONFlagUsage)
	cmd.Flags().IntVar(&sortOrder, "sort-order", 0, "set the item's sort_order key (lower appears first; a sort key, not a position: drag-reorder writes values far apart, TASK-3525)")
	cmd.Flags().StringVar(&comment, "comment", "", "attach a comment explaining this update (e.g. why status changed)")
	cmd.Flags().BoolVar(&force, "force", false, "override the open-children and active recurring schedule guards")
	cmd.Flags().StringVar(&expectedUpdatedAt, "expected-updated-at", "", "optimistic concurrency: RFC3339 updated_at you last read; the update is rejected with a conflict (exit non-zero) if the item changed since")
	cmd.Flags().BoolVar(&overwritePendingEdits, "overwrite-pending-edits", false, "with a version token and new content: replace unflushed edits a browser tab holds for this item instead of being refused with content_pending_flush (BUG-3133)")
	cmd.Flags().BoolVar(&replaceBody, "replace", false, "with --content, --stdin or --clear-content: overwrite the body on purpose, whatever changed since you read it (no version token). A body write with neither this nor --expected-seq, that pad could not guard by this session's own read or create, is refused for an agent session and warned about for a person (PLAN-3555)")
	cmd.Flags().Int64Var(&expectedSeq, "expected-seq", 0, "optimistic concurrency (preferred): the `seq` you last read; rejected with a conflict if the item changed since. Unlike --expected-updated-at this distinguishes two writes inside the same second (BUG-3037)")
	// UPDATE ONLY, and deliberately asymmetric with `item create` — do NOT
	// "complete" the pair by adding these there (IDEA-2584). Clearing
	// at create is a request to not-set something that was never set: the
	// only honest behaviour is a no-op, which teaches agents a wrong
	// affordance and pads every create call's schema for nothing. An item is
	// created unassigned unless --assign is given. If a future need appears
	// (create-from-template stripping an inherited assignee, say), that is a
	// new decision with its own grounds, not the completion of this one.
	cmd.Flags().BoolVar(&clearAssignedUser, "clear-assigned-user", false, "unassign the item (clear assigned_user_id)")
	cmd.Flags().BoolVar(&clearAgentRole, "clear-agent-role", false, "clear the item's agent role (agent_role_id)")
	cmd.Flags().BoolVar(&clearParent, "clear-parent", false, "detach the item from its parent (clear the parent link); conflicts with --parent")
	cmd.Flags().BoolVar(&clearContent, "clear-content", false, "clear the item's body; conflicts with --content and --stdin (a blank --stdin is refused, BUG-3100)")

	return cmd
}

// --- history ---

// itemVersionSummary is the token-light projection `pad item history` emits
// for `--format json` by default: version metadata WITHOUT the resolved
// content body (which can be large and is rarely what a history listing
// wants). Pass --full to include content. Mirrors the summary-vs-full split
// TASK-2000 introduced for item lists.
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

// toItemVersionSummaries is the summary projection, which stdio MCP's
// pad_item.history returns as it stands.
func toItemVersionSummaries(versions []models.Version) []itemVersionSummary {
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
	return summaries
}

// defaultItemHistoryLimit bounds `pad item history` when the caller does not
// ask for a window. The endpoint itself is deliberately unbounded when no
// limit is sent (see maxItemVersionsQueryLimit) — the default belongs here,
// where a terminal and a token budget are the actual constraint, mirroring how
// TASK-2000 put the item-list default on the clients rather than the server.
// A collab-heavy item accumulates a version every few seconds while someone
// types, so "all of them" is rarely the question being asked.
const defaultItemHistoryLimit = 50

func historyCmd() *cobra.Command {
	var full bool
	var limit int

	cmd := &cobra.Command{
		Use:     "history <ref>",
		Aliases: []string{"versions"},
		Short:   "Show an item's version history (read-only)",
		Long: `Show the recorded version history for an item, newest first.

Each row is a snapshot captured when the item's content changed (edits from
the web editor, CLI, MCP, collab flushes, and version restores). This is a
READ-ONLY view — use the web UI to restore a specific version.

Shows the newest 50 by default; pass --limit 0 for the whole history. With
--format json and no --limit, returns the whole history as a plain JSON array
(pass an explicit --limit to bound it). A collab-edited item records a version
every few seconds while someone types, so histories get long.

A single request is capped server-side, so a very large --limit returns the
cap rather than everything, and the "showing the newest N" notice cannot detect
that case. Use --limit 0 when you genuinely want the complete history.

Items can be referenced by issue ID (e.g. TASK-5) or slug.`,
		Example: `  pad item history TASK-5
  pad item versions TASK-5 --format json
  pad item history TASK-5 --limit 10             # newest 10 only
  pad item history TASK-5 --limit 0              # all versions
  pad item history TASK-5 --full --format json   # include resolved content`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			slug := args[0]

			// --format json with no --limit returns the whole history (BUG-4026):
			// detection is whether the flag was passed, not its value, so an
			// explicit --limit keeps bounded behaviour.
			effectiveLimit := limit
			if formatFlag == "json" && !cmd.Flags().Changed("limit") {
				effectiveLimit = 0
			}
			if effectiveLimit < 0 {
				return fmt.Errorf("--limit must be zero or positive")
			}
			// Ask for ONE MORE than we intend to show. That extra row is the
			// only honest way to tell "there are more" from "that is all
			// of them" — comparing the response length against the requested
			// limit calls an exactly-N history truncated, and stays silent
			// when it really was cut short.
			//
			// Guarded against overflow: limit+1 at MaxInt wraps negative, the
			// client then omits the parameter, and the "bounded" request comes
			// back unbounded — the opposite of what was asked for.
			ask := effectiveLimit
			if ask > 0 && ask < math.MaxInt {
				ask = effectiveLimit + 1
			}

			// Resolve content only when it will actually be SHOWN. --full
			// alone is not enough: the table path prints no bodies at any
			// setting, so pairing --full with table output would make the
			// server walk the whole patch chain for output that discards it.
			wantsContent := full && formatFlag == "json"
			versions, err := client.ListItemVersionsPage(ws, slug, ask, !wantsContent)
			if err != nil {
				return err
			}
			truncated := effectiveLimit > 0 && len(versions) > effectiveLimit
			if truncated {
				versions = versions[:effectiveLimit]
			}

			if formatFlag == "json" {
				var printErr error
				if full {
					printErr = cli.PrintJSON(versions)
				} else {
					printErr = cli.PrintJSON(toItemVersionSummaries(versions))
				}
				if printErr != nil {
					return printErr
				}
				if truncated {
					fmt.Fprintf(os.Stderr, "Showing the newest %d versions; pass --limit 0 for all, or --limit M for more.\n", effectiveLimit)
				}
				return nil
			}

			if len(versions) == 0 {
				fmt.Println("No version history for this item yet.")
				return nil
			}

			fmt.Printf("%-20s  %-14s  %-16s  %s\n", "WHEN", "BY", "SOURCE", "SUMMARY")
			for _, v := range versions {
				summary := v.ChangeSummary
				if summary == "" {
					summary = "-"
				}
				fmt.Printf("%-20s  %-14s  %-16s  %s\n",
					cli.FormatInstant(v.CreatedAt, "2006-01-02 15:04:05"),
					truncateForTable(v.CreatedBy, 14),
					truncateForTable(v.Source, 16),
					summary,
				)
			}
			fmt.Printf("\n%d version(s).\n", len(versions))
			// Say so when the window was capped. A silent cap reads as "this
			// is the whole history", which is the wrong thing to believe
			// about an audit trail.
			//
			// One case this cannot detect: a --limit AT OR ABOVE the server's
			// own ceiling is clamped there, and the probe row is clamped away
			// with it, so the result looks complete. The CLI does not
			// hardcode the server's ceiling to paper over that — asking for
			// hundreds of versions is already opting out of a bound, and a
			// duplicated constant would go stale silently.
			if truncated {
				fmt.Printf("Showing the newest %d — pass --limit 0 for all, or --limit N for more.\n", effectiveLimit)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&full, "full", false, "include each version's resolved content body (JSON output only)")
	cmd.Flags().IntVar(&limit, "limit", defaultItemHistoryLimit,
		"show only the newest N versions (0 = all; very large values are capped server-side)")
	return cmd
}

// --- delete ---

func deleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "delete <ref>",
		Short:   "Archive (soft-delete) an item",
		Example: `  pad item delete TASK-5`,
		Aliases: []string{"rm"},
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Get item first so we can show its ref in output
			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return err
			}

			if err := client.DeleteItem(ws, args[0]); err != nil {
				return err
			}

			ref := cli.ItemRef(*item)

			// JSON branch (BUG-989): emit a structured envelope so
			// MCP agents can confirm the archive landed without
			// scraping text.
			//
			// `archived: true` instead of `status: "archived"` —
			// the store's delete path sets `deleted_at` (a soft-
			// delete marker) but does NOT mutate the item's status
			// field. Surfacing `status: "archived"` would mislead
			// agents into thinking the item's persisted status had
			// changed, which would break flows that restore an item
			// (the original status is still there). The `archived`
			// boolean is unambiguous about what actually happened.
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"ref":      ref,
					"title":    item.Title,
					"archived": true,
				})
			}

			if ref != "" {
				fmt.Printf("Archived %s %q\n", ref, item.Title)
			} else {
				fmt.Printf("Archived %q\n", args[0])
			}
			return nil
		},
	}
}

// --- restore ---

func restoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "restore <ref>",
		Short:   "Restore (un-archive) a soft-deleted item",
		Example: `  pad item restore TASK-5`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// The restore endpoint resolves the (archived) ref server-side
			// with include-deleted semantics and returns the restored item.
			item, err := client.RestoreItem(ws, args[0])
			if err != nil {
				return err
			}

			ref := cli.ItemRef(*item)

			// JSON branch: mirror delete's structured envelope so MCP agents
			// can confirm the restore landed without scraping text.
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"ref":      ref,
					"title":    item.Title,
					"restored": true,
				})
			}

			if ref != "" {
				fmt.Printf("Restored %s %q\n", ref, item.Title)
			} else {
				fmt.Printf("Restored %q\n", args[0])
			}
			return nil
		},
	}
}

// --- move ---

func moveCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "move <ref> <target-collection>",
		Short: "Move an item to a different collection",
		Long: `Move an item to a different collection with automatic field migration.

Fields with matching names and compatible types transfer automatically.
Incompatible fields are dropped. Use --field to set values for target-specific fields.

Items can be referenced by issue ID (e.g. TASK-5) or slug.`,
		Example: `  pad item move BUG-3 tasks                         # Move to tasks collection
  pad item move IDEA-7 tasks --field priority=high   # Move idea to tasks with priority`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			input := map[string]any{
				"actor":  "user",
				"source": "cli",
			}

			// Parse field overrides
			fieldFlags, _ := cmd.Flags().GetStringArray("field")
			if len(fieldFlags) > 0 {
				overrides := map[string]any{}
				// KEY normalisation only. Values stay strings here on
				// purpose: the server types a declared field on this path
				// too (ValidateFieldsDetailed over the merged map), so a
				// clean `--field n=3` already stores the NUMBER 3 — measured
				// on BUG-2870's trail before this change. Adding
				// parseFieldFlag here would buy nothing for a declared key
				// and could not help an undeclared one, which is what the
				// padded key used to create.
				for _, f := range fieldFlags {
					key, val, ferr := items.SplitFieldEntry(f)
					if errors.Is(ferr, items.ErrFieldEntryMalformed) {
						continue // historical disposition here: skip silently
					}
					if ferr != nil {
						return ferr
					}
					overrides[key] = val
				}
				input["field_overrides"] = overrides
			}

			// Raw target slug first so an exact collection name is never
			// shadowed by its alias (BUG-2630); the fallback preserves shorthand
			// against pre-resolver servers (BUG-2578). Retrying on
			// collection-not-found is safe: that error means the move never
			// mutated anything, so no double-write can result.
			moved, err := cli.WithCollectionAliasFallback(args[1], client.CollectionNotFoundIsAuthoritative, func(slug string) (*models.Item, error) {
				input["target_collection"] = slug
				return client.MoveItemWithForce(ws, args[0], input, force)
			})
			if err != nil {
				// IDEA-1494: render the open-children rejection
				// the same way the regular update path does, so
				// `pad item move ... --field status=completed` against
				// a plan with open children fails informatively.
				if apiErr := cli.AsAPIError(err); apiErr != nil {
					if oc := apiErr.AsOpenChildren(); oc != nil {
						cli.WriteOpenChildrenError(os.Stderr, apiErr, oc)
						return fmt.Errorf("move rejected: open children present")
					}
					// BUG-2367 item 4: the server names the field and the
					// values it takes; this names the command that sets one.
					if apiErr.Code == "state_change_requires_value" {
						if hint := itemMoveStateChangeHint(args[0], args[1], apiErr.Details); hint != "" {
							fmt.Fprintln(os.Stderr, hint)
						}
					}
					// BUG-3200: the refusal names the field but not the values
					// it takes or the flag that sets it. The copy preflight, a
					// read, answers both for a same-workspace destination, which
					// is what `item copy` already renders.
					if apiErr.Code == "missing_required_fields" {
						itemMoveNeedsValueHint(os.Stderr, ws, input, func(req cli.ItemCopyRequest) (*cli.ItemCopyPreflight, error) {
							pre, _, perr := client.CopyItemPreflight(ws, args[0], req)
							return pre, perr
						})
					}
				}
				return err
			}

			// TASK-5078: under --format json the result is the moved item, the
			// same object the remote MCP transport returns. The "dropped:"
			// lines below are not printed: the same information is in
			// warnings.not_unique[].message. Printed once, after the final
			// success, so an alias-fallback retry never prints twice.
			if formatFlag == "json" {
				return cli.PrintJSON(cli.NativeItem(moved))
			}

			fmt.Printf("Moved %q to %s\n", moved.Title, args[1])
			// On STDOUT, unlike the other write warnings: it is part of what
			// the move did, and stdout is what an MCP agent driving this
			// command reads back (BUG-2367).
			if moved.Warnings != nil {
				for _, d := range moved.Warnings.NotUnique {
					fmt.Printf("  dropped: %s\n", itemCopyLine(d.Message))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringArray("field", nil, "set field values in target collection (key=value)")
	cmd.Flags().BoolVar(&force, "force", false, "override the open-children guard when the move would write a terminal done-field value")
	return cmd
}

// --- cross-workspace copy (PLAN-2357 / TASK-2366) ---

// itemCopyOptions is everything `pad item copy` reads off its flags.
// Extracted from the cobra command so runItemCopy is testable without a
// live server, a config file or a workspace on disk.
type itemCopyOptions struct {
	Ref              string
	TargetWorkspace  string
	TargetCollection string
	DryRun           bool
	ArchiveSource    bool
	Fields           []string
	// OpKey is the copy's idempotency key (TASK-3585); empty means a fresh
	// one per invocation.
	OpKey string
	// Format is the effective --format value ("table" or "json").
	Format string
}

// itemCopyDeps is the seam the command's logic is tested through. Copy is
// the MUTATING call; the refuse-to-guess test asserts it is never invoked.
type itemCopyDeps struct {
	// Schema returns the destination collection's schema so --field values
	// parse to their declared types. A lookup failure must degrade to an
	// empty schema (every value stays a string) rather than fail the
	// command — the server is the authority on the destination anyway.
	Schema func(wsSlug, collSlug string) models.CollectionSchema
	// Preflight runs the dry-run endpoint. Non-mutating.
	Preflight func(cli.ItemCopyRequest) (*cli.ItemCopyPreflight, json.RawMessage, error)
	// Copy runs the mutating endpoint. Never called on a dry run, and
	// never called when the preflight reports unresolved needs_value.
	Copy func(cli.ItemCopyRequest) (*cli.ItemCopyResult, json.RawMessage, error)
	// ServerHonorsKeys reports whether the server advertises idempotency_keys
	// (TASK-4131). It decides the unknown-outcome advice: only a keyed server
	// makes a same-key re-run safe. Nil, or a capability lookup that fails,
	// reads as false — the advice that cannot cause a duplicate.
	ServerHonorsKeys func() bool
}

// newItemCopyDeps binds itemCopyDeps to a real client. Its own function so a
// test can check the binding, not just runItemCopy (CONVE-19, TASK-4131).
func newItemCopyDeps(client *cli.Client, ws, ref string) itemCopyDeps {
	return itemCopyDeps{
		Schema: func(wsSlug, collSlug string) models.CollectionSchema {
			var schema models.CollectionSchema
			if coll, err := client.GetCollection(wsSlug, collSlug); err == nil {
				_ = models.UnmarshalItemFieldSchema([]byte(coll.Schema), &schema)
			}
			return schema
		},
		Preflight: func(req cli.ItemCopyRequest) (*cli.ItemCopyPreflight, json.RawMessage, error) {
			return client.CopyItemPreflight(ws, ref, req)
		},
		Copy: func(req cli.ItemCopyRequest) (*cli.ItemCopyResult, json.RawMessage, error) {
			return client.CopyItem(ws, ref, req)
		},
		ServerHonorsKeys: client.ServerHonorsKeys,
	}
}

func itemCopyCmd() *cobra.Command {
	opts := itemCopyOptions{}
	cmd := &cobra.Command{
		Use:   "copy <ref> --to-workspace <slug> --collection <slug>",
		Short: "Copy an item into another workspace",
		Long: `Copy an item into a different workspace, choosing the destination collection.

Fields are migrated into the destination collection's schema: matching keys with
compatible types carry across, incompatible ones are dropped, and destination
fields that end up required-but-empty must be supplied with --field.

With --archive-source the source is archived after a successful copy — that is
the MOVE path. The archived source records where it went.

What never carries: child items, the parent link, dependency links (blocks /
blocked-by / related), the assignee when they are not a member of the
destination workspace, and the agent role (role slugs are workspace-local).
--dry-run reports all of it before anything happens.

The content is copied as written, with two exceptions worth knowing:

  - pad-attachment: references that resolve to a LIVE attachment in the source
    workspace are repointed at the copied attachments (originals and their
    thumbnail variants). Any other reference — an id from another workspace, a
    soft-deleted one, or one that never existed — is left in the text
    unchanged and reported as unresolvable; it does not become a copy.
  - [[wiki-links]] are NOT rewritten. The copy is re-resolved in the
    DESTINATION workspace, so a link can end up pointing at a different item
    there, or at nothing at all. An explicit [[workspace::REF]] link stays a
    genuine cross-workspace reference to the original.

--dry-run calls a read-only preview endpoint and changes nothing. Without it,
the preview still runs first: if any destination field needs a value you have
not supplied, the copy is refused before any mutating request is sent.

Every copy carries an idempotency key: --op-key, or a fresh one per
invocation. If the outcome is unknown (the connection dropped, say), the copy
is retried ONCE with that key, and only when the server honors idempotency
keys; such a server answers a same-key retry with the first copy instead of
making another. Nothing else retries it. If the outcome is still unknown,
check the destination workspace first. On a server that honors keys the
command prints the key, and a re-run with the same
--op-key within 24 hours of the first attempt cannot make a second copy;
after that the key is forgotten and a re-run can make a second copy. On a
server that does not honor keys, a re-run would create a duplicate item.

Items can be referenced by issue ID (e.g. TASK-5) or slug.`,
		Example: `  pad item copy IDEA-12 --to-workspace pad-web --collection tasks --dry-run
  pad item copy IDEA-12 --to-workspace pad-web --collection tasks
  pad item copy TASK-5 --to-workspace pad-web --collection tasks --archive-source
  pad item copy TASK-5 --to-workspace pad-web --collection tasks --field priority=high`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			opts.Ref = args[0]
			opts.Format = formatFlag

			return runItemCopy(opts, newItemCopyDeps(client, ws, opts.Ref), os.Stdout, os.Stderr)
		},
	}
	cmd.Flags().StringVar(&opts.TargetWorkspace, "to-workspace", "", "destination workspace slug (required)")
	cmd.Flags().StringVar(&opts.TargetCollection, "collection", "", "destination collection slug (required)")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "report what the copy would do, without doing any of it")
	cmd.Flags().BoolVar(&opts.ArchiveSource, "archive-source", false, "archive the source after a successful copy (the move path)")
	cmd.Flags().StringArrayVarP(&opts.Fields, "field", "f", nil, "set a destination field value (repeatable): --field key=value")
	cmd.Flags().StringVar(&opts.OpKey, "op-key", "", "idempotency key: retrying the SAME copy with the same key returns the first copy instead of making another (default: a new key per invocation)")
	_ = cmd.MarkFlagRequired("to-workspace")
	_ = cmd.MarkFlagRequired("collection")
	return cmd
}

// runItemCopy is the whole command, minus flag binding.
//
// Order of operations is load-bearing:
//
//  1. Build the request (the SAME body both endpoints take).
//  2. Always run the preflight — it is read-only.
//  3. On --dry-run, render it and stop.
//  4. If the preflight reports unresolved needs_value, REFUSE. No mutating
//     request is sent; the user is shown exactly which fields to supply.
//     This mirrors the web dialog's disabled confirm button — nobody
//     should round-trip into an error they could have been shown.
//  5. Otherwise perform the copy, exactly once (DR-13).
func runItemCopy(opts itemCopyOptions, deps itemCopyDeps, stdout, stderr io.Writer) error {
	if strings.TrimSpace(opts.TargetWorkspace) == "" {
		return fmt.Errorf("--to-workspace is required")
	}
	if strings.TrimSpace(opts.TargetCollection) == "" {
		return fmt.Errorf("--collection is required")
	}

	targetWorkspace := strings.TrimSpace(opts.TargetWorkspace)
	targetCollection := normalizeCollectionSlug(strings.TrimSpace(opts.TargetCollection))

	req := cli.ItemCopyRequest{
		TargetWorkspace:  targetWorkspace,
		TargetCollection: targetCollection,
		ArchiveSource:    opts.ArchiveSource,
	}

	if len(opts.Fields) > 0 {
		// Type the values against the DESTINATION collection's schema —
		// the overrides are destination-schema keys, so the source's
		// schema would be the wrong authority.
		var schema models.CollectionSchema
		if deps.Schema != nil {
			schema = deps.Schema(targetWorkspace, targetCollection)
		}
		overrides := map[string]any{}
		for _, kv := range opts.Fields {
			key, val, ferr := items.SplitFieldEntry(kv)
			if errors.Is(ferr, items.ErrFieldEntryMalformed) {
				// Unlike `pad item create`, a malformed --field here is a
				// hard error rather than a silent skip: this command's
				// whole refusal contract is "you were told what to
				// supply", and silently dropping the thing the user
				// supplied would make the refusal a lie. That disposition
				// is why SplitFieldEntry classifies rather than decides.
				return fmt.Errorf("invalid --field %q: expected key=value", kv)
			}
			if ferr != nil {
				return ferr
			}
			overrides[key] = parseFieldFlag(schema, key, val)
		}
		req.FieldOverrides = overrides
	}

	pre, rawPre, err := deps.Preflight(req)
	if err != nil {
		return err
	}

	if opts.DryRun {
		// A write failure on the dry run IS the failure — nothing
		// happened, and reporting nothing while exiting 0 would let a
		// script believe it saw an empty preview.
		if opts.Format == "json" {
			return cli.PrintRawJSON(stdout, rawPre)
		}
		return renderItemCopyPreflight(stdout, pre)
	}

	if len(pre.Fields.NeedsValue) > 0 {
		// The preflight was sent WITH the overrides, so a non-empty
		// needs_value here means the user supplied nothing that resolves
		// these keys. Refuse — no mutating request.
		if opts.Format == "json" {
			// Still the endpoint's own contract: needs_value names the
			// unresolved fields, so a script gets a machine-readable
			// refusal rather than a bare exit code.
			_ = cli.PrintRawJSON(stdout, rawPre)
		} else {
			// The returned write error is deliberately dropped: the
			// command is already about to exit non-zero, and a stderr
			// that cannot be written to has nowhere to report that.
			_ = renderItemCopyNeedsValue(stderr, pre, req.FieldOverrides)
		}
		// The hint is CONDITIONAL for the same reason the render's Add: line
		// is (IDEA-2899): when NO unresolved field can be supplied — an
		// unavailable relation target, or a key `--field` cannot address —
		// telling someone to use `--field` is advice that cannot be followed,
		// and the error is the one line a script or a hurried reader sees.
		hint := " (use --field key=value)"
		if tally := itemCopyTally(pre.Fields.NeedsValue); tally.AllUnfillable() {
			hint = fmt.Sprintf(" (no --field can supply %s: %s)",
				map[bool]string{true: "it", false: "them"}[tally.Total == 1],
				tally.Why())
		}
		return fmt.Errorf("copy refused: %s in %s/%s %s a value%s",
			pluralize(len(pre.Fields.NeedsValue), "field", "fields"),
			targetWorkspace, targetCollection,
			map[bool]string{true: "needs", false: "need"}[len(pre.Fields.NeedsValue) == 1],
			hint)
	}
	if !pre.Valid {
		// needs_value is empty but the server still says the mapping is
		// incomplete. That is a contract violation rather than a user
		// error, and guessing past it is the one thing this command must
		// not do — so refuse without naming fields we do not have.
		return fmt.Errorf("copy refused: the destination reported the field mapping as incomplete without naming a field; re-run with --dry-run --format json and report this")
	}

	// TASK-3585: the key rides on the mutating call only, one per invocation,
	// so the client's single retry after an unknown outcome replays the
	// first copy instead of making a second.
	req.OpKey = opts.OpKey
	if req.OpKey == "" {
		req.OpKey = uuid.NewString()
	}
	res, rawRes, err := deps.Copy(req)
	if err != nil {
		if cli.CopyCommitted(err) {
			// The server confirmed the copy and only the RESULT was lost
			// (an unreadable or undecodable 2xx body). Same rule as the
			// write-failure path below: this is a reporting failure, and
			// a non-zero exit here would tell a script the copy did not
			// happen — the DR-13 duplicate, one indirection removed.
			fmt.Fprintf(stderr, "The copy SUCCEEDED, but its result could not be read: %v\n", err)
			fmt.Fprintf(stderr, "Do not re-run — the item is in %q. Find it with:\n", targetWorkspace)
			fmt.Fprintf(stderr, "  pad item list %s --workspace %s\n", targetCollection, targetWorkspace)
			if opts.Format == "json" && len(rawRes) > 0 {
				// Whatever bytes did arrive are still the server's, and
				// a script may be able to use them.
				_ = cli.PrintRawJSON(stdout, cli.RewriteRawItemJSON(rawRes, "item"))
			}
			// This branch is a SUCCESS — it returns nil — so it owes the
			// same advisory as the reported one. The
			// requested archive_source stands in for the result's own
			// `archived`: a committed 2xx means the whole operation
			// landed, and it is only the report that was lost.
			writeItemCopyPartialRelationshipsAfter(stderr, pre.Warnings.RelationshipsPartial, opts.ArchiveSource)
			return nil
		}
		if cli.CopyOutcomeUnknown(err) {
			// DR-13: never suggest a KEYLESS re-run (TASK-4131). Only a server
			// that honours idempotency keys applies a same-key request at most
			// once, so only there is a re-run with the key advised. The advice
			// promises no replay: a re-run goes through the preflight first,
			// which refuses (e.g. 409 archived for a landed move) rather than
			// replaying. The probe here is a fresh one and may differ from the
			// retry gate's; both answers are safe.
			fmt.Fprintf(stderr, "The copy failed with an UNKNOWN outcome: %v\n\n", err)
			fmt.Fprintf(stderr, "The item may or may not have been created in workspace %q.\n", targetWorkspace)
			if opts.ArchiveSource {
				fmt.Fprintf(stderr, "The source may or may not have been archived.\n")
			}
			// A plain error either way: the key line below is the copy's own,
			// complete advice, so main's generic BUG-3999 hint must not repeat
			// it.
			unknown := fmt.Errorf("copy outcome unknown: check workspace %q before re-running", targetWorkspace)
			if deps.ServerHonorsKeys != nil && deps.ServerHonorsKeys() {
				fmt.Fprintf(stderr, "Check the destination first:\n")
				fmt.Fprintf(stderr, "  pad item list %s --workspace %s\n\n", targetCollection, targetWorkspace)
				fmt.Fprintf(stderr, "If the copy is not there, re-run the same command with --op-key %s\n", req.OpKey)
				fmt.Fprintf(stderr, "within 24 hours of the first attempt. This server applies a request with\n")
				fmt.Fprintf(stderr, "the same key at most once in that window, so a re-run after a copy that\n")
				fmt.Fprintf(stderr, "did land cannot make a second one. After the window,\n")
				fmt.Fprintf(stderr, "the key is forgotten and a re-run can make a second copy.\n")
				fmt.Fprintf(stderr, "If the first attempt is still in progress, the re-run is refused;\n")
				fmt.Fprintf(stderr, "wait and run it again with the same key.\n")
				return unknown
			}
			fmt.Fprintf(stderr, "This server does not honor idempotency keys, so a re-run would create\n")
			fmt.Fprintf(stderr, "a DUPLICATE item.\n\n")
			fmt.Fprintf(stderr, "Check the destination first:\n")
			fmt.Fprintf(stderr, "  pad item list %s --workspace %s\n", targetCollection, targetWorkspace)
			return unknown
		}
		return err
	}

	// THE COPY HAS COMMITTED. From here on a failure to WRITE THE REPORT
	// must not become a non-zero exit.
	//
	// This is the DR-13 hazard in its subtlest form: a script that sees a
	// non-zero exit from `pad item copy` will reasonably conclude the copy
	// did not happen, and the obvious recovery is to run it again — which
	// duplicates the item. A full disk or a closed pipe on stdout says
	// nothing whatsoever about the destination workspace. So the write
	// error is reported on stderr and the exit code stays 0, which is the
	// honest answer to "did the copy succeed?".
	var writeErr error
	if opts.Format == "json" {
		writeErr = cli.PrintRawJSON(stdout, cli.RewriteRawItemJSON(rawRes, "item"))
	} else {
		writeErr = renderItemCopyResult(stdout, res)
	}
	if writeErr != nil {
		fmt.Fprintf(stderr, "The copy SUCCEEDED, but its report could not be written: %v\n", writeErr)
		fmt.Fprintf(stderr, "Do not re-run — the item is in %q. Find it with:\n", targetWorkspace)
		fmt.Fprintf(stderr, "  pad item list %s --workspace %s\n", targetCollection, targetWorkspace)
	}

	// --dry-run is OPTIONAL, and the destructive path is the one that
	// matters. The preflight told us the relationship picture was
	// incomplete; the RESULT block cannot say so (ItemCopyResultWarnings is
	// deliberately narrower and carries no relationship counters), so a
	// restricted user who went straight to the mutation would otherwise be
	// the only person this whole task does not reach — on the one run where
	// it is too late to reconsider.
	//
	// STDERR on purpose, and after the report: `--format json` stdout is
	// the server's response byte for byte, and a machine-readable contract
	// is not the place to splice in advice.
	writeItemCopyPartialRelationshipsAfter(stderr, pre.Warnings.RelationshipsPartial, res.Source.Archived)

	// PARTIAL OUTCOME. archive_source is what was ASKED for; source.archived
	// is what HAPPENED, and the server's contract is that they agree on
	// every successful response. When they do not, the requested operation
	// did not fully complete, and exit 0 would tell automation that a MOVE
	// finished while the source is still sitting there.
	//
	// This is the opposite call from the write-failure branch above, and the
	// difference is the whole distinction: there, the operation succeeded
	// and only the report was lost, so a non-zero exit would have been a
	// lie. Here the operation is genuinely incomplete.
	//
	// Exiting non-zero is safe with respect to DR-13 for the same reason the
	// unknown-outcome branch is: the message says what exists and what to do
	// instead of re-running, and the copy half must never be repeated.
	if res.ArchiveSource != res.Source.Archived {
		srcRef := itemCopyRef(res.Source.Ref, res.Source.Slug)
		destRef := itemCopyRef(res.Destination.Ref, res.Destination.Slug)
		fmt.Fprintf(stderr, "\nPARTIAL: the copy landed but the source's archive state is not what was asked for.\n")
		fmt.Fprintf(stderr, "  the copy EXISTS as %s in %q — do not re-run, that would duplicate it\n", destRef, res.Destination.WorkspaceSlug)
		if res.ArchiveSource {
			fmt.Fprintf(stderr, "  --archive-source was given, but %s in %q is NOT archived\n", srcRef, res.Source.WorkspaceSlug)
			fmt.Fprintf(stderr, "  archive it separately:\n    pad item delete %s --workspace %s\n", srcRef, res.Source.WorkspaceSlug)
		} else {
			fmt.Fprintf(stderr, "  --archive-source was NOT given, but %s in %q was archived anyway\n", srcRef, res.Source.WorkspaceSlug)
			fmt.Fprintf(stderr, "  restore it:\n    pad item restore %s --workspace %s\n", srcRef, res.Source.WorkspaceSlug)
		}
		return fmt.Errorf("copy completed but the source archive state is wrong: asked archive_source=%v, source.archived=%v", res.ArchiveSource, res.Source.Archived)
	}
	return nil
}

// itemCopyWriter records the first write error and stops writing after it,
// so a renderer can stay a straight line of Fprintf calls and still report
// whether its output actually landed.
type itemCopyWriter struct {
	w   io.Writer
	err error
}

func (e *itemCopyWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}

// pluralize renders "1 field" / "2 fields".
func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// itemCopyDroppedReasons / itemCopyNeedsValueReasons translate the wire
// vocabulary into a sentence. An UNKNOWN code falls through to the code
// itself rather than to a generic phrase — a reason the CLI does not know
// about must still reach the user verbatim.
var itemCopyDroppedReasons = map[string]string{
	"no_target_field":         "the destination collection has no such field",
	"incompatible_type":       "the value cannot be converted to the destination's field",
	"undeclared_source_field": "the source item's own collection schema no longer declares this key",
	"assignee_not_a_member":   "the assignee is not a member of the destination workspace",
	"agent_role_not_portable": "agent roles are workspace-local and never carry",
	"target_computed":         "the destination computes this field itself",
	"not_unique":              "another item in the destination already has this value",
}

var itemCopyNeedsValueReasons = map[string]string{
	"missing_required": "required, with no value to carry and no default",
	"invalid_value":    "the carried value is not valid in the destination",
	"state_change":     "the copy would change the item between open, done and abandoned; choose the destination value",
}

func itemCopyReason(table map[string]string, code string) string {
	if s, ok := table[code]; ok {
		return s
	}
	if code == "" {
		return "(no reason given)"
	}
	return code
}

// renderItemCopyPreflight writes the human-readable dry run.
//
// EVERY bucket header and EVERY warning line is printed unconditionally,
// including the empty and zero cases. Omitting a zero would make "no
// attachments" indistinguishable from "this CLI does not report
// attachments", and the entire point of DR-17 is that none of this is
// silent.
func renderItemCopyPreflight(out io.Writer, p *cli.ItemCopyPreflight) error {
	w := &itemCopyWriter{w: out}
	fmt.Fprintf(w, "Copy preview — dry run. Nothing was changed.\n\n")
	writeItemCopyHeader(w, p)

	fmt.Fprintf(w, "\nFields\n")

	fmt.Fprintf(w, "  carried (%d)\n", len(p.Fields.Carried))
	if len(p.Fields.Carried) == 0 {
		fmt.Fprintf(w, "    (none)\n")
	}
	for _, f := range p.Fields.Carried {
		fmt.Fprintf(w, "    %-20s %s = %s  [from %s]\n",
			itemCopyLine(f.Key), itemCopyTypeLabel(f.Type, f.Label), itemCopyValue(f.Value), itemCopyLine(f.From))
	}

	fmt.Fprintf(w, "  dropped (%d)\n", len(p.Fields.Dropped))
	if len(p.Fields.Dropped) == 0 {
		fmt.Fprintf(w, "    (none)\n")
	}
	for _, f := range p.Fields.Dropped {
		reason := itemCopyReason(itemCopyDroppedReasons, f.Reason)
		if f.Detail != "" {
			reason = itemCopyLine(f.Detail)
		}
		fmt.Fprintf(w, "    %-20s %s (%s) — %s\n",
			itemCopyLine(f.Key), itemCopyTypeLabel("", f.Label), itemCopyLine(f.Kind), reason)
	}

	fmt.Fprintf(w, "  needs_value (%d)\n", len(p.Fields.NeedsValue))
	if len(p.Fields.NeedsValue) == 0 {
		fmt.Fprintf(w, "    (none)\n")
	}
	for _, f := range p.Fields.NeedsValue {
		required := "optional"
		if f.Required {
			required = "required"
		}
		fmt.Fprintf(w, "    %-20s %s %s — %s\n",
			itemCopyLine(f.Key), itemCopyTypeLabel(f.Type, f.Label), required,
			itemCopyReason(itemCopyNeedsValueReasons, f.Reason))
		if len(f.Options) > 0 {
			fmt.Fprintf(w, "    %-20s   options: %s\n", "", itemCopyList(f.Options))
		}
		if f.Message != "" {
			fmt.Fprintf(w, "    %-20s   %s\n", "", itemCopyLine(f.Message))
		}
	}

	fmt.Fprintf(w, "\nWarnings\n")
	warn := p.Warnings
	// The five relationship counters are the ones the server ACL-filters,
	// so they are the five that carry the qualifier when it does. Without
	// it a restricted caller reads "0 / no / no / none / none" and cannot
	// tell it apart from a genuinely unrelated item (TASK-2369).
	rel := ""
	if warn.RelationshipsPartial {
		rel = "  (visible to you only)"
	}
	// …with ONE exception. `children orphaned by the move` is complete on a
	// plain copy whatever is hidden: a copy archives nothing, so no child —
	// visible or not — can be orphaned by it, and `no` is the whole truth.
	// Qualifying it there would invent a risk the operation does not carry.
	orphanRel := ""
	if warn.RelationshipsPartial && p.ArchiveSource {
		orphanRel = rel
	}
	fmt.Fprintf(w, "  %-32s %d%s\n", "child items (not copied)", warn.ChildCount, rel)
	fmt.Fprintf(w, "  %-32s %s%s\n", "children orphaned by the move", yesNo(warn.ChildrenOrphaned), orphanRel)
	fmt.Fprintf(w, "  %-32s %s%s\n", "parent dropped", yesNo(warn.DroppedParent), rel)
	fmt.Fprintf(w, "  %-32s %s%s\n", "outgoing links dropped", itemCopyLinkSummary(warn.OutgoingLinks), rel)
	fmt.Fprintf(w, "  %-32s %s%s\n", "incoming links dropped", itemCopyLinkSummary(warn.IncomingLinks), rel)
	fmt.Fprintf(w, "  %-32s %s\n", "assignee dropped", yesNo(warn.DroppedAssignee))
	fmt.Fprintf(w, "  %-32s %s\n", "agent role dropped", yesNo(warn.DroppedAgentRole))
	fmt.Fprintf(w, "  %-32s %s\n", "attachments cloned", itemCopyAttachmentSummary(warn.AttachmentCount, warn.AttachmentBytes))
	fmt.Fprintf(w, "  %-32s %d\n", "unresolvable attachment refs", warn.UnresolvableRefCount)
	printItemCopySchedule(w, warn.Schedule)

	// Printed ONLY when the server says something was withheld. An
	// unrestricted caller — the overwhelming majority — sees the block
	// exactly as it read before, because a caveat on every preview is a
	// caveat nobody reads.
	if warn.RelationshipsPartial {
		fmt.Fprintf(w, "\n  The relationship counts above are INCOMPLETE. Some of this item's\n")
		fmt.Fprintf(w, "  children, parent or dependency links are on items you do not have access to,\n")
		fmt.Fprintf(w, "  so they are not counted — read each qualified line as a floor, not a total.\n")
		if p.ArchiveSource {
			// CONDITIONAL, deliberately. The marker is type-agnostic: it
			// can be set by a hidden parent or a hidden dependency edge
			// with no hidden child anywhere. Asserting "those hidden
			// children" would put a fact in the user's head the server
			// never stated — the same class of mistake as the flat "no"
			// this whole block exists to replace.
			fmt.Fprintf(w, "  Any of them that are children will be orphaned by this move, unlisted.\n")
		}
		fmt.Fprintf(w, "  Ask someone with full access to the workspace to review before you continue.\n")
	}

	fmt.Fprintln(w)
	if len(p.Fields.NeedsValue) > 0 {
		// IDEA-2899. "Supply with --field key=value" is advice, and advice that
		// cannot be followed is worse than none. Two rows cannot be supplied:
		// a relation whose target collection is unavailable, and one whose key
		// is empty. Both send someone to run a command that is refused for
		// exactly the reason they are already stuck.
		tally := itemCopyTally(p.Fields.NeedsValue)
		fields := pluralize(tally.Total, "field", "fields")
		needs := map[bool]string{true: "needs", false: "need"}[tally.Total == 1]
		switch {
		case tally.AllUnfillable():
			fmt.Fprintf(w, "%s still %s a value, and no --field can supply %s: %s.\n",
				fields, needs,
				map[bool]string{true: "it", false: "them"}[tally.Total == 1],
				tally.Why())
		case tally.Unfillable > 0:
			fmt.Fprintf(w, "%s still %s a value. Supply the rest with --field key=value, then re-run without --dry-run — but %d of them cannot be supplied at all (%s).\n",
				fields, needs, tally.Unfillable, tally.Why())
		default:
			fmt.Fprintf(w, "%s still %s a value. Supply with --field key=value, then re-run without --dry-run.\n",
				fields, needs)
		}
		return w.err
	}
	// `valid` is the server's own gate, and it means only that
	// needs_value is empty — never restate it as "this will succeed".
	fmt.Fprintf(w, "The field mapping is complete. Re-run without --dry-run to perform the %s.\n",
		itemCopyModeNoun(p.ArchiveSource))
	return w.err
}

// renderItemCopyNeedsValue is the refusal. It names every unresolved field and
// shows the flags to add FOR THE ONES A FLAG CAN ADDRESS.
//
// Not every one can (IDEA-2899). A field the destination reported with an empty
// key cannot be named by `--field` at all, and a relation whose target
// collection is unavailable to this caller has no value that would resolve it.
// Those rows are named and explained, and deliberately left out of the `Add:`
// line — printing a command that is refused for exactly the reason someone is
// already stuck is worse than printing nothing.
//
// No MUTATING request was sent. The read-only preflight has of course
// already run — that is where this information came from — so do not read
// this as "the command touched nothing".
//
// Returns the first write error for symmetry with the other two renderers.
// The caller has nowhere better to send it (this IS the stderr path) and
// already exits non-zero, but a renderer that silently swallows write
// failures is the kind of thing that gets copied into one that matters.
// overrides is what the user actually supplied, so the refusal can tell the
// two cases apart. They read completely differently and demand different
// next actions: a field nobody supplied needs a --field
// added, whereas a field the user DID supply and the destination rejected
// needs a DIFFERENT value — and telling that user "no --field supplied one"
// would send them looking for a bug in their own command line.
func renderItemCopyNeedsValue(out io.Writer, p *cli.ItemCopyPreflight, overrides map[string]any) error {
	w := &itemCopyWriter{w: out}

	supplied := func(key string) (any, bool) {
		if overrides == nil || strings.TrimSpace(key) == "" {
			return nil, false
		}
		v, ok := overrides[key]
		return v, ok
	}
	rejected := 0
	for _, f := range p.Fields.NeedsValue {
		if _, ok := supplied(f.Key); ok {
			rejected++
		}
	}

	verb := map[bool]string{true: "needs", false: "need"}[len(p.Fields.NeedsValue) == 1]
	switch {
	case rejected == 0:
		fmt.Fprintf(w, "Refusing to %s: %s in %s/%s %s a value, and no --field supplied one.\n",
			itemCopyModeNoun(p.ArchiveSource),
			pluralize(len(p.Fields.NeedsValue), "field", "fields"),
			p.Destination.WorkspaceSlug, p.Destination.CollectionSlug, verb)
	case rejected == len(p.Fields.NeedsValue):
		fmt.Fprintf(w, "Refusing to %s: the --field %s you supplied %s rejected by %s/%s.\n",
			itemCopyModeNoun(p.ArchiveSource),
			map[bool]string{true: "value", false: "values"}[rejected == 1],
			map[bool]string{true: "was", false: "were"}[rejected == 1],
			p.Destination.WorkspaceSlug, p.Destination.CollectionSlug)
	default:
		fmt.Fprintf(w, "Refusing to %s: %s in %s/%s still %s a value (%d supplied with --field and rejected).\n",
			itemCopyModeNoun(p.ArchiveSource),
			pluralize(len(p.Fields.NeedsValue), "field", "fields"),
			p.Destination.WorkspaceSlug, p.Destination.CollectionSlug, verb, rejected)
	}
	fmt.Fprintf(w, "No copy was attempted.\n\n")
	for _, f := range p.Fields.NeedsValue {
		required := "optional"
		if f.Required {
			required = "required"
		}
		fmt.Fprintf(w, "  %-20s %s %s — %s\n",
			itemCopyLine(f.Key), itemCopyTypeLabel(f.Type, f.Label), required,
			itemCopyReason(itemCopyNeedsValueReasons, f.Reason))
		if v, ok := supplied(f.Key); ok {
			fmt.Fprintf(w, "  %-20s   you supplied %s — the destination rejected it\n", "", itemCopyValue(v))
		}
		if len(f.Options) > 0 {
			fmt.Fprintf(w, "  %-20s   options: %s\n", "", itemCopyList(f.Options))
		}
		// The relation analogue of `options` (TASK-2869). A row reading
		// `owner_ref (relation) required — no value` tells a CLI user nothing
		// about what a valid value would be; the target collection is what
		// makes `--field owner_ref=<ref>` answerable. Same reason the dialog
		// needs it, on the surface that has no picker at all.
		if f.Collection != "" {
			// IDEA-2899. Naming the target is only useful if the target is
			// there: it can have been deleted, or be one this caller cannot
			// read. Saying "target collection: people" and then refusing every
			// ref the user finds is the CLI version of the dialog's empty
			// picker — it sends someone looking for a value that does not
			// exist for them.
			if f.CollectionUnavailable {
				fmt.Fprintf(w, "  %-20s   target collection: %s — NOT AVAILABLE to you (deleted, or you cannot access it)\n",
					"", itemCopyLine(f.Collection))
			} else {
				fmt.Fprintf(w, "  %-20s   target collection: %s\n", "", itemCopyLine(f.Collection))
			}
		}
		if f.Message != "" {
			fmt.Fprintf(w, "  %-20s   %s\n", "", itemCopyLine(f.Message))
		}
	}
	// An entry with an EMPTY key cannot be supplied: `--field =value` is
	// rejected by this command's own parser, and the server has nothing to
	// match it against either. Printing `--field =<value>` would hand the
	// user a command that cannot work, so say what is actually wrong
	// instead. Empty keys are not currently rejected by
	// collection-schema validation, so this is reachable.
	unnamed := 0
	unfillable := itemCopyTally(p.Fields.NeedsValue).UnavailableTarget
	var toAdd, toFix []string
	for _, f := range p.Fields.NeedsValue {
		if strings.TrimSpace(f.Key) == "" {
			unnamed++
			continue
		}
		// A relation whose TARGET is unavailable cannot be supplied either
		// (IDEA-2899), and for the same reason the empty-key case above is
		// excluded: `--field owner_ref=<value>` is a command with no value that
		// can satisfy it, since the referent validation this command runs
		// against would refuse anything the user could name. Printing it is
		// handing someone a command that cannot work — the exact failure the
		// empty-key branch was written to avoid.
		if f.CollectionUnavailable {
			continue
		}
		if _, ok := supplied(f.Key); ok {
			toFix = append(toFix, itemCopyLine(f.Key))
			continue
		}
		toAdd = append(toAdd, itemCopyLine(f.Key))
	}
	if len(toAdd) > 0 {
		fmt.Fprintf(w, "\nAdd:")
		for _, k := range toAdd {
			fmt.Fprintf(w, " --field %s=<value>", k)
		}
		fmt.Fprintln(w)
	}
	if len(toFix) > 0 {
		// A different instruction on purpose — repeating "Add: --field
		// size=<value>" at a user who already passed --field size=xl is
		// how a CLI teaches someone that it is not listening.
		fmt.Fprintf(w, "\nCorrect:")
		for _, k := range toFix {
			fmt.Fprintf(w, " --field %s=<a valid value>", k)
		}
		fmt.Fprintln(w)
	}
	if unfillable > 0 {
		fmt.Fprintf(w, "\n%s a relation whose target collection is not available to you, so no --field value can satisfy %s.\n",
			map[bool]string{true: "One field is", false: pluralize(unfillable, "field is", "fields are")}[unfillable == 1],
			map[bool]string{true: "it", false: "them"}[unfillable == 1])
		fmt.Fprintf(w, "That is a permissions or schema problem in %s/%s, not something\nthis command can resolve.\n",
			p.Destination.WorkspaceSlug, p.Destination.CollectionSlug)
	}
	if unnamed > 0 {
		fmt.Fprintf(w, "\n%s came back with an empty key and cannot be supplied with --field.\n",
			pluralize(unnamed, "field", "fields"))
		fmt.Fprintf(w, "That is a problem with the destination collection's schema, not something\nthis command can resolve — fix the schema in %s/%s.\n",
			p.Destination.WorkspaceSlug, p.Destination.CollectionSlug)
	}
	return w.err
}

// itemCopyFieldTally is what every "how do I supply this" sentence in the copy
// path is computed from (IDEA-2899).
//
// ONE pass, ONE shape, because the alternative was measured. This started as a
// single count, grew a second for the other reason a row cannot be supplied,
// then a phrase function, and each addition falsified the previous
// wording somewhere else: nearly every defect
// lived in this layer while the server half stayed clean. That distribution is
// the lesson — not the individual bugs, which were each small and each real.
//
// So the branching is gone. Callers ask for the tally and read the fields they
// need; there is no second definition of "unfillable" to drift from the first,
// and no sentence describing a subset of what a predicate counts.
type itemCopyFieldTally struct {
	// Total is every needs_value row.
	Total int
	// UnavailableTarget is rows naming a relation target this caller cannot
	// use — deleted, or unreadable (IDEA-2899).
	UnavailableTarget int
	// EmptyKey is rows the destination reported with no key. `--field =value`
	// is rejected by this command's own parser, so these are unfillable;
	// only the detailed render knew it.
	EmptyKey int
	// Unfillable is rows carrying EITHER fault. NOT the sum: one row can carry
	// BOTH — a relation with an empty key whose target is also unavailable —
	// and counting it twice would make `Unfillable == Total` false for a set
	// that is entirely unfillable, which is the comparison every caller makes.
	Unfillable int
}

func itemCopyTally(rows []cli.ItemCopyPreflightNeedsValue) itemCopyFieldTally {
	t := itemCopyFieldTally{Total: len(rows)}
	for _, f := range rows {
		bad := false
		if f.CollectionUnavailable {
			t.UnavailableTarget++
			bad = true
		}
		if strings.TrimSpace(f.Key) == "" {
			t.EmptyKey++
			bad = true
		}
		if bad {
			t.Unfillable++
		}
	}
	return t
}

// AllUnfillable is the condition the error and the summary both test: no
// `--field` resolves ANY of them, so advising one is advice that cannot be
// followed. False for an empty set, which has nothing to advise about.
func (t itemCopyFieldTally) AllUnfillable() bool {
	return t.Total > 0 && t.Unfillable == t.Total
}

// Why names the reasons actually present, for the two sites that state it in
// one sentence. Neutral on number: one caller says "it" and the other may be
// plural, so the phrase has to read correctly after either.
//
// Empty when nothing is unfillable.
func (t itemCopyFieldTally) Why() string {
	switch {
	case t.UnavailableTarget > 0 && t.EmptyKey > 0:
		return "some name a relation target that is not available to you, and some came back with an empty key"
	case t.UnavailableTarget > 0:
		return "the relation target is not available to you"
	case t.EmptyKey > 0:
		return "an empty key came back from the destination, which --field cannot address"
	}
	return ""
}

// renderItemCopyResult writes the outcome of a completed copy.
func renderItemCopyResult(out io.Writer, r *cli.ItemCopyResult) error {
	w := &itemCopyWriter{w: out}
	verb := "Copied"
	if r.Source.Archived {
		verb = "Moved"
	}
	fmt.Fprintf(w, "%s %s → %s %s\n\n",
		verb,
		itemCopyRef(r.Source.Ref, r.Source.Slug),
		r.Destination.WorkspaceSlug,
		itemCopyRef(r.Destination.Ref, r.Destination.Slug))

	fmt.Fprintf(w, "  %-13s %s/%s  %s  %q\n", "Source",
		r.Source.WorkspaceSlug, r.Source.CollectionSlug,
		itemCopyRef(r.Source.Ref, r.Source.Slug), r.Source.Title)
	// Archived is what HAPPENED; archive_source is what was ASKED for.
	// Report the fact, and flag a disagreement rather than hiding it.
	fmt.Fprintf(w, "  %-13s %s\n", "  archived", yesNo(r.Source.Archived))
	if r.ArchiveSource != r.Source.Archived {
		fmt.Fprintf(w, "  %-13s --archive-source was %s but the source is %sarchived\n", "  WARNING",
			yesNo(r.ArchiveSource), map[bool]string{true: "", false: "not "}[r.Source.Archived])
	}
	fmt.Fprintf(w, "  %-13s %s/%s  %s  %s\n", "Destination",
		r.Destination.WorkspaceSlug, r.Destination.CollectionSlug,
		itemCopyRef(r.Destination.Ref, r.Destination.Slug), r.Destination.Slug)

	fmt.Fprintf(w, "\nWarnings\n")
	warn := r.Warnings
	dropped := "(none)"
	if len(warn.DroppedFields) > 0 {
		dropped = itemCopyList(warn.DroppedFields)
	}
	fmt.Fprintf(w, "  %-32s %s\n", "fields dropped", dropped)
	// Why, for a value dropped as not unique (BUG-2367): for invocation_slug
	// the copy no longer answers to that slug, which a bare key hides.
	for _, d := range warn.NotUnique {
		fmt.Fprintf(w, "  %-32s %s\n", "  not unique", itemCopyLine(d.Message))
	}
	fmt.Fprintf(w, "  %-32s %s\n", "assignee dropped", yesNo(warn.DroppedAssignee))
	fmt.Fprintf(w, "  %-32s %s\n", "agent role dropped", yesNo(warn.DroppedAgentRole))
	fmt.Fprintf(w, "  %-32s %s\n", "attachments cloned", itemCopyAttachmentSummary(warn.AttachmentCount, warn.AttachmentBytes))
	fmt.Fprintf(w, "  %-32s %d\n", "unresolvable attachment refs", warn.UnresolvableRefCount)
	printItemCopySchedule(w, warn.Schedule)
	// BUG-3032: the body that was copied was behind the source item's live
	// collaborative document. A WARNING rather than a refusal, because the
	// source survives a copy — the real text is still in workspace A's
	// op-log, so the remedy is to copy again once a tab has flushed it.
	// Printed as its own row rather than folded into the summary line so it
	// cannot be mistaken for an attachment problem.
	fmt.Fprintf(w, "  %-32s %s\n", "source body behind live document", yesNo(warn.SourceContentState != ""))
	return w.err
}

// writeItemCopyPartialRelationshipsAfter is the post-commit counterpart to
// the dry run's INCOMPLETE block: the same fact, in the past tense, for the
// user who skipped --dry-run.
//
// It takes `archived` — what actually HAPPENED — rather than what was
// asked for, because by this point the two can disagree and the orphaning
// sentence is only true of the archive.
//
// Called from BOTH successful exits — the reported one and the
// committed-but-unreported one. Deliberately NOT from the
// outcome-unknown or deterministic-failure paths: neither committed
// anything the user needs to reconsider, and the unknown-outcome message
// has one job (do not re-run) that extra advice would dilute.
//
// A no-op when nothing was withheld, which is the overwhelming majority of
// runs.
func writeItemCopyPartialRelationshipsAfter(w io.Writer, partial, archived bool) {
	if !partial {
		return
	}
	fmt.Fprintf(w, "\nNote: some of this item's relationships are on items you do not have access to,\n")
	fmt.Fprintf(w, "so they were never counted or listed. None of them carried to the copy — a copy\n")
	fmt.Fprintf(w, "gets no parent and no dependency links.\n")
	if archived {
		fmt.Fprintf(w, "Any of them that are children are now orphaned in the source workspace.\n")
	}
	fmt.Fprintf(w, "Ask someone with full access to the workspace to review.\n")
}

func writeItemCopyHeader(w io.Writer, p *cli.ItemCopyPreflight) {
	fmt.Fprintf(w, "  %-13s %s/%s  %s  %q\n", "Source",
		p.Source.WorkspaceSlug, p.Source.CollectionSlug,
		itemCopyRef(p.Source.Ref, p.Source.Slug), p.Source.Title)
	fmt.Fprintf(w, "  %-13s %s/%s  (%s / %s)\n", "Destination",
		p.Destination.WorkspaceSlug, p.Destination.CollectionSlug,
		p.Destination.WorkspaceName, p.Destination.CollectionName)
	mode := "copy — the source is left untouched"
	if p.ArchiveSource {
		mode = "move — copy, then archive the source"
	}
	fmt.Fprintf(w, "  %-13s %s\n", "Mode", mode)
}

func itemCopyModeNoun(archiveSource bool) string {
	if archiveSource {
		return "move"
	}
	return "copy"
}

// itemCopyRef prefers the issue ID and falls back to the slug, which is
// always present. `ref` is omitempty on the wire.
func itemCopyRef(ref, slug string) string {
	if ref != "" {
		return ref
	}
	return slug
}

// itemCopyTypeLabel renders the "(Label, type)" annotation, tolerating
// either or both being absent (both are omitempty on the wire).
func itemCopyTypeLabel(fieldType, label string) string {
	label = itemCopyLine(label)
	fieldType = itemCopyLine(fieldType)
	switch {
	case label != "" && fieldType != "":
		return fmt.Sprintf("(%s, %s)", label, fieldType)
	case label != "":
		return fmt.Sprintf("(%s)", label)
	case fieldType != "":
		return fmt.Sprintf("(%s)", fieldType)
	default:
		return "()"
	}
}

// itemCopyLine makes a server-supplied string safe to drop into a table
// row. Schema keys, labels, option values, link types and validator
// messages are all user-authored and travel through the server verbatim, so
// a newline in one of them could forge a row and a control character could
// scramble the terminal. Anything carrying a control character is rendered
// in Go quoted form; everything else — overwhelmingly the common case — is
// passed through byte-for-byte, because quoting every string would make the
// ordinary output harder to read for no benefit.
func itemCopyLine(s string) string {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return strconv.Quote(s)
		}
	}
	return s
}

// itemCopyList renders a list of server-supplied strings.
//
// Every element is quoted, unconditionally — unlike itemCopyLine, which
// quotes only when it must. The separator is the whole problem here: a
// select option or schema key may legitimately contain ", ", and joined
// bare it would read as two entries. `"ready, waiting"` has to be
// distinguishable from `ready`, `waiting`, because in a needs_value block
// the user is about to retype one of them into --field.
func itemCopyList(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = strconv.Quote(s)
	}
	return strings.Join(parts, ", ")
}

// metadataKindLabel names the trigger/surfaces metadata block for the item's
// own kind (BUG-3448): a playbook's block said "Convention Metadata". The two
// system kinds that carry this metadata have exact labels; any other
// collection is named as it is, because guessing at plurals mangles real
// names ("Analysis", "Status").
func metadataKindLabel(collectionSlug, collectionName string) string {
	switch collectionSlug {
	case "conventions":
		return "Convention"
	case "playbooks":
		return "Playbook"
	}
	if name := strings.TrimSpace(collectionName); name != "" {
		return name
	}
	return "Item"
}

// itemCopyValue renders a carried field value without lying about it: a
// JSON null renders as an explicit marker, strings are quoted so an empty
// string is visible, and structured values keep their JSON form.
func itemCopyValue(v any) string {
	if v == nil {
		return "(null)"
	}
	if s, ok := v.(string); ok {
		return fmt.Sprintf("%q", s)
	}
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return fmt.Sprintf("%v", v)
}

// itemCopyLinkSummary renders a link-type→count map as "2 (blocks 1,
// related 1)". An empty or absent map renders "0", never a blank — a
// missing count and a zero count must not look the same.
func itemCopyLinkSummary(m map[string]int) string {
	total := 0
	keys := make([]string, 0, len(m))
	for k, v := range m {
		total += v
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return "0"
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", itemCopyLine(k), m[k]))
	}
	return fmt.Sprintf("%d (%s)", total, strings.Join(parts, ", "))
}

// itemCopyAttachmentSummary renders count + bytes. The exact byte count is
// always shown alongside the human-readable form so the rounding in
// "1.2 MiB" can never be mistaken for the real number.
func itemCopyAttachmentSummary(count int, bytes int64) string {
	if count == 0 && bytes == 0 {
		return "0"
	}
	return fmt.Sprintf("%d (%s, %d bytes)", count, humanBytes(bytes), bytes)
}

// --- artifact export / import ---

func itemExportCmd() *cobra.Command {
	var outPath string
	cmd := &cobra.Command{
		Use:   "export <ref>",
		Short: "Export a playbook or convention as a portable artifact",
		Long: `Export a single playbook or convention item to a portable artifact
(Markdown body + YAML frontmatter) that can be imported into another workspace.

Only playbooks and conventions can be exported. They are Pad's two "library"
item types — the ones designed to move between workspaces. Every other item
type is workspace-local and has no portable-artifact form, so the server
rejects it. To pull data out of a task, idea, doc, or any other item, use
"pad item show <ref> --format json" instead.

Items can be referenced by issue ID (e.g. PLAYB-3) or slug.`,
		Example: `  pad item export PLAYB-3                  # Write PLAYB-3 to <slug>.pad.md
  pad item export ship -o ship.pad.md      # Write to a specific path
  pad item export CONVE-7 -o -             # Write the artifact to stdout`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			res, err := client.ExportItemArtifact(ws, args[0])
			if err != nil {
				return err
			}

			// `-o -` streams the artifact to stdout with no confirmation line.
			if outPath == "-" {
				_, err := os.Stdout.Write(res.Body)
				return err
			}

			// Default filename: the server-suggested Content-Disposition
			// filename (<slug>.pad.md), falling back to the ref when the
			// header is missing. See defaultExportPath for the device rule.
			if outPath == "" {
				outPath = defaultExportPath(res.Filename, args[0])
			}

			if err := writeFileAtomic(outPath, res.Body, 0o600); err != nil {
				return fmt.Errorf("write artifact: %w", err)
			}
			fmt.Printf("Exported %s to %s\n", args[0], outPath)
			return nil
		},
	}
	cmd.Flags().StringVarP(&outPath, "output", "o", "", "output file path (default <slug>.pad.md; use - for stdout)")
	return cmd
}

// defaultExportPath is the file `pad item export` writes when no -o is given:
// the server-suggested name, else "<ref>.pad.md".
//
// BUG-3185: when that name's stem is a Windows device ("nul.pad.md",
// "con.pad.md"), it is prefixed "_" here as well as on the server. The CLI is
// the process that writes the file, and a server older than the fix still
// suggests the device name; the ref fallback never passed through the server
// at all.
func defaultExportPath(serverName, ref string) string {
	name := serverName
	if name == "" {
		name = ref + ".pad.md"
	}
	if attachments.WindowsDeviceName(name) {
		return "_" + name
	}
	return name
}

// writeFileAtomic writes data to a sibling temp file, fsyncs it, then
// atomically renames it onto path. Unlike os.WriteFile it never
// truncates an existing destination before the bytes are known-good, so
// a failed/partial write can't leave a corrupt artifact behind. Mirrors
// the temp-then-rename strategy used by downloadAttachmentToPath; like
// that path it deliberately overwrites an existing destination on
// success (os.Rename replaces atomically on every supported platform).
func writeFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		tmp.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return fmt.Errorf("chmod temp: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s -> %s: %w", tmpPath, path, err)
	}
	committed = true
	return nil
}

func itemImportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <file>",
		Short: "Import a playbook or convention artifact into the workspace",
		Long: `Import a portable artifact (Markdown body + YAML frontmatter) as a new
playbook or convention in the current workspace.

Only playbooks and conventions have a portable-artifact form, so an import
only ever creates one of those two "library" item types. No other item type
can be created this way.

The item is always imported as a draft — review and activate it afterward.
The server may emit warnings (e.g. a foreign select value cleared, or an
invocation_slug de-collided); each is printed on its own line.

Use - to read the artifact from stdin.`,
		Example: `  pad item import ship.pad.md     # Import from a file
  cat ship.pad.md | pad item import -   # Import from stdin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			var (
				body []byte
				err  error
			)
			if args[0] == "-" {
				body, err = io.ReadAll(os.Stdin)
			} else {
				body, err = os.ReadFile(args[0])
			}
			if err != nil {
				return fmt.Errorf("read artifact: %w", err)
			}

			res, err := client.ImportArtifact(ws, body)
			if err != nil {
				return err
			}

			// TASK-5078: the server's {ref, slug, warnings}; warnings is [] when
			// there are none, never null.
			if formatFlag == "json" {
				warnings := res.Warnings
				if warnings == nil {
					warnings = []string{}
				}
				return cli.PrintJSON(map[string]any{"ref": res.Ref, "slug": res.Slug, "warnings": warnings})
			}

			fmt.Printf("Imported %s (%s) as a draft\n", res.Ref, res.Slug)
			for _, warning := range res.Warnings {
				fmt.Printf("⚠ %s\n", warning)
			}
			return nil
		},
	}
	return cmd
}

// --- comments ---

func commentCmd() *cobra.Command {
	var replyTo, commentOpKey string
	var useStdin bool

	cmd := &cobra.Command{
		Use:   "comment <ref> [message]",
		Short: "Add a comment to an item",
		Example: `  pad item comment TASK-5 "Reproduced on main; the fix is in progress"
  pad item comment TASK-5 --stdin < note.md`,
		Long: `Add a comment to an item.

The message is the second argument, or the whole of stdin with --stdin (use it
for multi-line text, backticks and quotes). A message given both ways is
refused, and so is an empty or whitespace-only one: nothing is posted.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if useStdin {
				if len(args) > 1 {
					return fmt.Errorf("--stdin reads the comment from stdin, so a message argument is refused (got %d arguments, want just the ref); nothing was posted", len(args))
				}
				return cobra.ExactArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var body string
			if useStdin {
				b, err := readStdinBody("comment")
				if err != nil {
					return err
				}
				body = b
			} else {
				body = args[1]
				if strings.TrimSpace(body) == "" {
					return fmt.Errorf("the comment message is empty or whitespace-only, so the comment was refused and nothing was posted; pass a message, or use --stdin")
				}
			}

			client, _ := getClient()
			ws := getWorkspace()

			// TASK-3585: one idempotency key per invocation, so a retry of a
			// comment whose answer was lost returns it instead of a twin.
			if commentOpKey == "" {
				commentOpKey = uuid.NewString()
			}
			input := models.CommentCreate{
				Body:     body,
				ParentID: replyTo,
				OpKey:    commentOpKey,
			}

			comment, err := client.CreateComment(ws, args[0], input)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(comment)
			}

			ref := comment.ItemRef
			if ref == "" { // Older servers omit item_ref (BUG-4119).
				ref = args[0]
			}
			fmt.Printf("Comment added to %s\n", ref)
			return nil
		},
	}

	cmd.Flags().BoolVar(&useStdin, "stdin", false, "read the comment from stdin instead of the message argument (a blank read is refused)")
	cmd.Flags().StringVar(&replyTo, "reply-to", "", "reply to a specific comment ID")
	cmd.Flags().StringVar(&commentOpKey, "op-key", "", "idempotency key: retrying the SAME comment with the same key returns the comment it made instead of a second one (default: a new key per invocation)")
	return cmd
}

func commentsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "comments <ref>",
		Short:   "List comments on an item",
		Example: `  pad item comments TASK-5`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			comments, err := client.ListComments(ws, args[0])
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(comments)
			}

			if formatFlag == "markdown" {
				renderCommentsMarkdown(os.Stdout, comments)
				return nil
			}

			cli.PrintCommentTable(comments)
			return nil
		},
	}
}

// errItemScopedCommentWritesUnsupported is returned before sending when the
// server does not advertise item_scoped_comment_writes (TASK-2695). An older
// build has no such route, and its bare 404 would read as "comment not found".
var errItemScopedCommentWritesUnsupported = errors.New("this server does not support editing or deleting comments from the CLI " +
	"(it does not advertise item_scoped_comment_writes); upgrade the server, or use the web UI")

func commentEditCmd() *cobra.Command {
	var useStdin bool

	cmd := &cobra.Command{
		Use:     "comment-edit <ref> <comment-id> [message]",
		Short:   "Replace the body of a comment on an item",
		Example: `  pad item comment-edit TASK-5 <comment-id> "The fix landed in #1234"`,
		Long: `Replace the body of a comment on an item.

Only the comment's author may edit it; an admin may too, but only from a
browser session. Get comment IDs from "pad item comments <ref>". An edited
comment is shown with "edited" in that listing.

  pad item comment-edit TASK-5 3f2a... "corrected threshold is 0.7"
  pad item comment-edit TASK-5 3f2a... --stdin < note.md`,
		Args: func(cmd *cobra.Command, args []string) error {
			if useStdin {
				return cobra.ExactArgs(2)(cmd, args)
			}
			return cobra.ExactArgs(3)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var body string
			if useStdin {
				b, err := readStdinBody("comment edit")
				if err != nil {
					return err
				}
				body = b
			} else {
				body = args[2]
			}

			client, _ := getClient()
			ws := getWorkspace()
			if !client.ServerSupportsItemScopedCommentWrites() {
				return errItemScopedCommentWritesUnsupported
			}

			comment, err := client.UpdateComment(ws, args[0], args[1], body)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(comment)
			}

			fmt.Printf("Comment %s on %s updated\n", args[1], args[0])
			return nil
		},
	}

	cmd.Flags().BoolVar(&useStdin, "stdin", false, "read the new body from stdin instead of the message argument (a blank read is refused)")
	return cmd
}

func commentDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "comment-delete <ref> <comment-id>",
		Short:   "Delete a comment from an item",
		Example: `  pad item comment-delete TASK-5 <comment-id>`,
		Long: `Delete a comment from an item.

Anyone who may edit the item may delete its comments. A comment that still
has replies is refused and nothing is deleted; delete the replies first.
Get comment IDs from "pad item comments <ref>".`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()
			if !client.ServerSupportsItemScopedCommentWrites() {
				return errItemScopedCommentWritesUnsupported
			}

			if err := client.DeleteComment(ws, args[0], args[1]); err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{"deleted": true, "ref": args[0], "comment_id": args[1]})
			}

			fmt.Printf("Comment %s deleted from %s\n", args[1], args[0])
			return nil
		},
	}
}

// renderCommentsMarkdown is the markdown counterpart of cli.PrintCommentTable.
// Comments are not tabular — the terminal form prints an attribution line then
// the body — so the markdown form keeps that shape rather than forcing a table.
//
// The body is written VERBATIM, not escaped: a comment body is authored as
// markdown, so escaping it would turn its lists and code fences into literal
// text. Only the attribution line, which we construct, is sanitized.
func renderCommentsMarkdown(w io.Writer, comments []models.Comment) {
	if len(comments) == 0 {
		fmt.Fprintln(w, "No comments.")
		return
	}

	for i, c := range comments {
		badge := c.CreatedBy
		if c.Author != "" && c.Author != c.CreatedBy {
			badge = c.Author + " (" + c.CreatedBy + ")"
		}
		edited := ""
		if c.IsEdited() {
			edited = " · edited"
		}
		fmt.Fprintf(w, "**%s** · %s via %s%s · id `%s`\n\n",
			cli.SanitizeMarkdownText(badge),
			cli.SanitizeMarkdownText(cli.RelativeTime(c.CreatedAt)),
			cli.SanitizeMarkdownText(c.Source),
			edited,
			strings.ReplaceAll(c.ID, "`", ""))
		fmt.Fprintln(w, cli.CommentBodyForDisplay(c))
		if i < len(comments)-1 {
			fmt.Fprintln(w)
		}
	}
}

// --- dependencies ---

func blocksCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "block <source-ref> <target-ref>",
		Short:   "Mark that one item blocks another",
		Example: `  pad item block TASK-5 TASK-8`,
		Long: `Create a blocking dependency between two items.

The source item blocks the target item. For example:
  pad item block TASK-5 TASK-8    # TASK-5 blocks TASK-8`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Resolve source item
			source, err := client.GetItem(ws, args[0])
			if err != nil {
				return fmt.Errorf("resolve source %q: %w", args[0], err)
			}

			// Resolve target item
			target, err := client.GetItem(ws, args[1])
			if err != nil {
				return fmt.Errorf("resolve target %q: %w", args[1], err)
			}

			// Create link: source blocks target
			input := models.ItemLinkCreate{
				TargetID: target.ID,
				LinkType: "blocks",
			}
			link, err := client.CreateItemLink(ws, source.ID, input)
			if err != nil {
				return nameItemInError(err, source)
			}

			if formatFlag == "json" {
				return cli.PrintJSON(link)
			}

			sourceRef := cli.ItemRef(*source)
			targetRef := cli.ItemRef(*target)
			srcLabel := source.Title
			tgtLabel := target.Title
			if sourceRef != "" {
				srcLabel = sourceRef + " " + source.Title
			}
			if targetRef != "" {
				tgtLabel = targetRef + " " + target.Title
			}
			fmt.Printf("%s now blocks %s\n", cli.Bold.Sprint(srcLabel), cli.Bold.Sprint(tgtLabel))
			return nil
		},
	}
}

func blockedByCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "blocked-by <source-ref> <blocker-ref>",
		Short:   "Mark that an item is blocked by another",
		Example: `  pad item blocked-by TASK-8 TASK-5`,
		Long: `Create a blocking dependency (reverse direction).

The source item is blocked by the blocker item. For example:
  pad item blocked-by TASK-5 TASK-3    # TASK-5 is blocked by TASK-3`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Resolve source (the blocked item)
			source, err := client.GetItem(ws, args[0])
			if err != nil {
				return fmt.Errorf("resolve item %q: %w", args[0], err)
			}

			// Resolve blocker
			blocker, err := client.GetItem(ws, args[1])
			if err != nil {
				return fmt.Errorf("resolve blocker %q: %w", args[1], err)
			}

			// Create link: blocker blocks source (blocker is the source of the "blocks" link)
			input := models.ItemLinkCreate{
				TargetID: source.ID,
				LinkType: "blocks",
			}
			link, err := client.CreateItemLink(ws, blocker.ID, input)
			if err != nil {
				return nameItemInError(err, blocker)
			}

			if formatFlag == "json" {
				return cli.PrintJSON(link)
			}

			sourceRef := cli.ItemRef(*source)
			blockerRef := cli.ItemRef(*blocker)
			srcLabel := source.Title
			blkLabel := blocker.Title
			if sourceRef != "" {
				srcLabel = sourceRef + " " + source.Title
			}
			if blockerRef != "" {
				blkLabel = blockerRef + " " + blocker.Title
			}
			fmt.Printf("%s is now blocked by %s\n", cli.Bold.Sprint(srcLabel), cli.Bold.Sprint(blkLabel))
			return nil
		},
	}
}

// backlinksCmd serves `pad item backlinks <ref>` — the CLI surface for
// PLAN-1593's reverse `[[...]]` index. Lists items that contain a
// `[[<ref>]]` reference to the queried item, with snippet context and
// relative timestamps.
//
// Phase 1: ref-form only (`[[TASK-5]]` / `[[TASK-5|Display]]`). Phase 2
// will extend the index to title and cross-workspace forms; this
// command's output shape stays stable.
func backlinksCmd() *cobra.Command {
	var (
		limitFlag  int
		offsetFlag int
	)
	cmd := &cobra.Command{
		Use:   "backlinks <ref>",
		Short: "List items that link to this item via [[ref]]",
		Long: `Show items whose body contains a [[<ref>]] reference to the target.

Backlinks are the reverse of [[]] wiki-links: if BUG-5's body contains
[[TASK-1]], then "pad item backlinks TASK-1" lists BUG-5 as a source.

Code blocks (fenced and inline) are excluded — example refs in docs
don't count as real links. Self-links (an item referencing its own
ref in its own body) are hidden.

Shows up to 50 backlinks by default (max 300 per page). With --format json
and no --limit, pages to completion from --offset and returns the whole list
as a plain JSON array; pass an explicit --limit to keep a single bounded page.`,
		Example: `  pad item backlinks TASK-5
  pad item backlinks PLAN-42 --limit 10
  pad item backlinks IDEA-3 --format json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Resolve the target so the user sees the friendly
			// title in the header even when their input was a
			// ref. Also surfaces "no such item" cleanly before
			// the backlinks call.
			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return err
			}

			// --format json with no --limit pages to completion (BUG-4026),
			// matching pad item list (BUG-4024): detection is whether the flag
			// was passed, not its value.
			autoPage := formatFlag == "json" && !cmd.Flags().Changed("limit")

			var backlinks []models.Backlink
			var page cli.ItemListPage
			if autoPage {
				backlinks, err = client.ListAllBacklinks(ws, item.ID, offsetFlag)
			} else {
				backlinks, page, err = client.GetBacklinksPage(ws, item.ID, limitFlag, offsetFlag)
			}
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				if err := cli.PrintJSON(backlinks); err != nil {
					return err
				}
				if !autoPage && page.HasMore {
					fmt.Fprintf(os.Stderr, "Showing %d backlinks; pass --offset %d for more, or --format json with no --limit for all.\n", len(backlinks), page.NextOffset)
				}
				return nil
			}

			ref := cli.ItemRef(*item)
			label := item.Title
			if ref != "" {
				label = ref + " " + item.Title
			}
			if len(backlinks) == 0 {
				fmt.Printf("No backlinks to %s yet.\n", cli.Bold.Sprint(label))
				return nil
			}
			fmt.Printf("Backlinks to %s\n\n", cli.Bold.Sprint(label))
			var staleBacklinks []string
			for _, bl := range backlinks {
				header := bl.SourceRef + " " + bl.SourceTitle
				if bl.SourceCollectionIcon != "" {
					header = bl.SourceCollectionIcon + " " + header
				}
				fmt.Printf("%s\n", cli.Bold.Sprint(header))
				if bl.Snippet != "" {
					cli.Dim.Printf("  %s\n", bl.Snippet)
					// BUG-3033 — the marker describes the SOURCE item of each
					// link, so the refs named are source refs, not the target
					// the caller asked about.
					if models.IsContentStateStale(bl.ContentState) {
						staleBacklinks = append(staleBacklinks, bl.SourceRef)
					}
				}
				if bl.DisplayText != nil {
					// nil = no `|` in body; non-nil = `[[X|...]]`,
					// including the empty-display `[[X|]]` form.
					// Show both so the human-readable output
					// reflects what the editor stored.
					cli.Dim.Printf("  (displayed as: %s)\n", *bl.DisplayText)
				}
				fmt.Println()
			}
			warnStaleDerivedText("snippet", staleBacklinks, "`pad item show <ref>`")
			if page.HasMore {
				fmt.Fprintf(os.Stderr, "Showing %d backlinks; pass --offset %d for more, or --format json with no --limit for all.\n", len(backlinks), page.NextOffset)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limitFlag, "limit", 0, "max backlinks to return (default 50, max 300)")
	cmd.Flags().IntVar(&offsetFlag, "offset", 0, "skip the first N backlinks (for pagination)")
	return cmd
}

func depsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "deps <ref>",
		Short: "Show all dependencies for an item",
		Long: `Display blocking relationships for an item.

Shows two sections:
  Blocks:      items that this item is blocking
  Blocked by:  items that are blocking this item`,
		Example: `  pad item deps TASK-5`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Resolve item
			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return err
			}

			// Fetch all links for this item
			links, err := client.GetItemLinks(ws, item.ID)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(links)
			}

			// Separate into "blocks" and "blocked by"
			var blocks []models.ItemLink    // this item blocks others (source=this item)
			var blockedBy []models.ItemLink // this item is blocked by others (target=this item)

			for _, link := range links {
				if link.LinkType != "blocks" {
					continue
				}
				if link.SourceID == item.ID {
					blocks = append(blocks, link)
				} else if link.TargetID == item.ID {
					blockedBy = append(blockedBy, link)
				}
			}

			ref := cli.ItemRef(*item)
			label := item.Title
			if ref != "" {
				label = ref + " " + item.Title
			}

			if formatFlag == "markdown" {
				renderDepsMarkdown(os.Stdout, label, blocks, blockedBy)
				return nil
			}

			fmt.Printf("Dependencies for %s\n\n", cli.Bold.Sprint(label))

			blocksHeader := color.New(color.FgYellow, color.Bold)
			blockedByHeader := color.New(color.FgRed, color.Bold)

			if len(blocks) > 0 {
				blocksHeader.Println("Blocks:")
				for _, link := range blocks {
					fmt.Printf("  %s %s\n", color.YellowString("->"), link.TargetTitle)
				}
			} else {
				blocksHeader.Print("Blocks: ")
				cli.Dim.Println("none")
			}

			fmt.Println()

			if len(blockedBy) > 0 {
				blockedByHeader.Println("Blocked by:")
				for _, link := range blockedBy {
					fmt.Printf("  %s %s\n", color.RedString("<-"), link.SourceTitle)
				}
			} else {
				blockedByHeader.Print("Blocked by: ")
				cli.Dim.Println("none")
			}

			return nil
		},
	}
}

// renderDepsMarkdown is the markdown counterpart of `pad item deps`. The
// terminal form is two coloured sections rather than a table, so markdown keeps
// the sections and uses lists — colour is what carried the direction (yellow ->
// out, red <- in), and headings carry it instead.
func renderDepsMarkdown(w io.Writer, label string, blocks, blockedBy []models.ItemLink) {
	fmt.Fprintf(w, "# Dependencies for %s\n\n", cli.SanitizeMarkdownText(label))

	section := func(heading string, titles []string) {
		fmt.Fprintf(w, "## %s\n\n", heading)
		if len(titles) == 0 {
			fmt.Fprint(w, "_none_\n\n")
			return
		}
		for _, t := range titles {
			fmt.Fprintf(w, "- %s\n", cli.SanitizeMarkdownText(t))
		}
		fmt.Fprintln(w)
	}

	outgoing := make([]string, 0, len(blocks))
	for _, l := range blocks {
		outgoing = append(outgoing, l.TargetTitle)
	}
	incoming := make([]string, 0, len(blockedBy))
	for _, l := range blockedBy {
		incoming = append(incoming, l.SourceTitle)
	}

	section("Blocks", outgoing)
	section("Blocked by", incoming)
}

func unblockCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "unblock <source-ref> <target-ref>",
		Short:   "Remove a blocking dependency between items",
		Long:    `Remove a "blocks" relationship where source blocks target.`,
		Example: `  pad item unblock TASK-5 TASK-8    # TASK-5 no longer blocks TASK-8`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Resolve both items
			source, err := client.GetItem(ws, args[0])
			if err != nil {
				return fmt.Errorf("resolve source %q: %w", args[0], err)
			}
			target, err := client.GetItem(ws, args[1])
			if err != nil {
				return fmt.Errorf("resolve target %q: %w", args[1], err)
			}

			// Find the "blocks" link between source and target
			links, err := client.GetItemLinks(ws, source.ID)
			if err != nil {
				return err
			}

			var linkID string
			for _, link := range links {
				if link.LinkType == "blocks" && link.SourceID == source.ID && link.TargetID == target.ID {
					linkID = link.ID
					break
				}
			}

			if linkID == "" {
				sourceRef := cli.ItemRef(*source)
				targetRef := cli.ItemRef(*target)
				srcLabel := source.Title
				tgtLabel := target.Title
				if sourceRef != "" {
					srcLabel = sourceRef
				}
				if targetRef != "" {
					tgtLabel = targetRef
				}
				return fmt.Errorf("no blocking relationship found: %s does not block %s", srcLabel, tgtLabel)
			}

			if err := client.DeleteItemLink(ws, linkID); err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(map[string]string{"status": "removed"})
			}

			sourceRef := cli.ItemRef(*source)
			targetRef := cli.ItemRef(*target)
			srcLabel := source.Title
			tgtLabel := target.Title
			if sourceRef != "" {
				srcLabel = sourceRef + " " + source.Title
			}
			if targetRef != "" {
				tgtLabel = targetRef + " " + target.Title
			}
			fmt.Printf("%s no longer blocks %s\n", cli.Bold.Sprint(srcLabel), cli.Bold.Sprint(tgtLabel))
			return nil
		},
	}
}

// --- search ---

func searchCmd() *cobra.Command {
	var collection string
	var status string
	var priority string
	var sort string
	var limit int
	var offset int
	var allWorkspaces bool

	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Full-text search across items",
		Example: `  pad item search "oauth redirect" --collection tasks
  pad item search "oauth redirect" --all-workspaces`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()

			params := url.Values{}
			params.Set("q", strings.Join(args, " "))
			if !allWorkspaces {
				ws := getWorkspace()
				params.Set("workspace", ws)
			}
			if collection != "" {
				// A server that resolves the filter itself gets the name as
				// typed, so an exact collection beats its alias (BUG-2659).
				// An older one matches a literal slug, and still needs the
				// shorthand expanded here.
				if client.ServerResolvesSearchCollection() {
					params.Set("collection", collection)
				} else {
					params.Set("collection", normalizeCollectionSlug(collection))
				}
			}
			if status != "" {
				params.Set("status", status)
			}
			if priority != "" {
				params.Set("priority", priority)
			}
			if sort != "" {
				params.Set("sort", sort)
			}
			if limit > 0 {
				params.Set("limit", fmt.Sprintf("%d", limit))
			}
			if offset > 0 {
				params.Set("offset", fmt.Sprintf("%d", offset))
			}

			result, err := client.SearchItems(params)
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintRawJSON(os.Stdout, cli.RewriteRawItemJSON(result, "results", "*", "item"))
			}

			// Parse and display results
			var searchResp struct {
				Results []struct {
					Item      models.Item `json:"item"`
					Snippet   string      `json:"snippet"`
					MatchedIn string      `json:"matched_in"`
					Workspace *struct {
						Slug          string `json:"slug"`
						Name          string `json:"name"`
						OwnerUsername string `json:"owner_username"`
					} `json:"workspace"`
				} `json:"results"`
				Total  int `json:"total"`
				Limit  int `json:"limit"`
				Offset int `json:"offset"`
				Facets *struct {
					Collections map[string]int `json:"collections"`
					Statuses    map[string]int `json:"statuses"`
					Workspaces  map[string]int `json:"workspaces"`
				} `json:"facets"`
			}

			if err := json.Unmarshal(result, &searchResp); err != nil {
				// Fallback: just print raw JSON
				fmt.Println(string(result))
				return nil
			}

			if searchResp.Total == 0 {
				fmt.Println("No results found.")
				return nil
			}

			var staleSnippets []string
			for _, r := range searchResp.Results {
				icon := r.Item.CollectionIcon
				if icon == "" {
					icon = "📦"
				}
				if allWorkspaces && r.Workspace != nil && r.Workspace.Slug != "" {
					fmt.Printf("%s %s (%s · %s)\n", icon, r.Item.Title, r.Item.CollectionName, r.Workspace.Slug)
				} else {
					fmt.Printf("%s %s (%s)\n", icon, r.Item.Title, r.Item.CollectionName)
				}
				if r.Snippet != "" {
					marker := ""
					switch r.MatchedIn {
					case "comment", "note", "decision":
						marker = " (in " + r.MatchedIn + ")"
					}
					fmt.Printf("  %s%s\n", r.Snippet, marker)
					// BUG-3033. The JSON form carries the marker on the embedded
					// item; this renderer decodes that item and prints only the
					// snippet, so without this the signal stops here.
					if models.IsContentStateStale(r.Item.ContentState) {
						// Ref first, ItemRef as the fallback: the server computes
						// `ref` on the item it returns, but this renderer must name
						// something actionable even from a payload that omits it,
						// and a warning naming "" would be worse than none.
						name := r.Item.Ref
						if name == "" {
							name = cli.ItemRef(r.Item)
						}
						if name == "" {
							name = r.Item.Title
						}
						staleSnippets = append(staleSnippets, name)
					}
				}
				fmt.Println()
			}
			warnStaleDerivedText("snippet", staleSnippets, "`pad item show <ref>`")

			showing := len(searchResp.Results)
			if showing == 0 && searchResp.Total > 0 {
				fmt.Printf("No results on this page (%d total, offset %d)\n", searchResp.Total, searchResp.Offset)
			} else if searchResp.Offset > 0 || showing < searchResp.Total {
				fmt.Printf("Showing %d-%d of %d result(s)\n", searchResp.Offset+1, searchResp.Offset+showing, searchResp.Total)
			} else {
				fmt.Printf("%d result(s)\n", searchResp.Total)
			}

			// Show facet summary when not filtering by a specific collection
			if collection == "" && searchResp.Facets != nil && len(searchResp.Facets.Collections) > 1 {
				parts := []string{}
				for slug, count := range searchResp.Facets.Collections {
					parts = append(parts, fmt.Sprintf("%s: %d", slug, count))
				}
				// Simple sort for deterministic output
				for i := 0; i < len(parts); i++ {
					for j := i + 1; j < len(parts); j++ {
						if parts[j] < parts[i] {
							parts[i], parts[j] = parts[j], parts[i]
						}
					}
				}
				fmt.Printf("  %s\n", strings.Join(parts, ", "))
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&collection, "collection", "c", "", "filter by collection (e.g. tasks, ideas)")
	cmd.Flags().StringVar(&status, "status", "", "filter by status (e.g. open, done)")
	cmd.Flags().StringVar(&priority, "priority", "", "filter by priority (e.g. high, medium)")
	cmd.Flags().StringVar(&sort, "sort", "", "sort by: relevance (default), created_at, updated_at, title")
	cmd.Flags().IntVar(&limit, "limit", 0, "max results to return (default 50, max 200)")
	cmd.Flags().IntVar(&offset, "offset", 0, "skip this many results (for pagination)")
	cmd.Flags().BoolVar(&allWorkspaces, "all-workspaces", false, "search across all accessible workspaces")

	return cmd
}

// --- playbook ---

func editCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:     "edit <ref>",
		Short:   "Open an item's content in $EDITOR",
		Example: `  pad item edit DOC-3`,
		Long: `Open an item's rich content in your default editor. After editing
and saving, the content is updated in Pad.

Items can be referenced by issue ID (e.g. TASK-5) or slug.
Set EDITOR or VISUAL env var to choose your editor (default: vi).

The save is guarded: it is refused if the stored item was written since
the editor opened. If it is refused, or the save fails for any other
reason, your edited text is written to a recovery file and its path is
printed. Exiting the editor with a nonzero status (e.g. vim's :cq) aborts
without saving, as git does.

A browser tab's unsaved typing is not a write to the stored item until the
tab writes it back, so the version token alone cannot see it. The command
checks for such typing when the editor opens and again just before saving,
and the server refuses the save if any is pending when it arrives. With an
editor tab open, typing in the instant between the server's check and the
editor applying the new body can still be replaced.

Refuses to open when the stored body is behind the item's live
collaborative document (an editor in a browser tab holds edits not yet
written back), because saving would replace those edits. Open the item
in a browser tab so it flushes, then retry — or pass --force to edit the
stored body anyway. It refuses the same way when the item holds edits an
editor upgrade set aside (see pad item set-aside); opening the item does not
restore those, and --force discards them.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, cfg := getClient()
			ws := getWorkspace()
			slug := args[0]

			item, err := client.GetItem(ws, slug)
			if err != nil {
				return err
			}

			// BUG-3035: refuse, don't just warn. The seed would be a body that
			// predates edits which exist, and the save replaces the WHOLE body.
			// The concurrency token below cannot catch this: those edits live in
			// the op-log, not the row, so the row's seq never moved for them.
			if models.IsContentStateStale(item.ContentState) && !force {
				return staleEditRefusal(item)
			}

			// BEFORE the editor opens, not after: this is the only point at which
			// the warning can still change what the user does (BUG-3033). Reached
			// only under --force now.
			warnStaleEditSeed(item)

			edited, err := cli.OpenInEditor(cfg, item.Content, ".md")
			if err != nil {
				// A nonzero editor exit is the conventional ABORT (vim's :cq,
				// honoured by git the same way), so nothing is sent and no
				// recovery file is written. Say so, rather than leaving the
				// reader to guess whether anything was saved.
				return fmt.Errorf("%w — nothing was saved", err)
			}

			if edited == item.Content {
				fmt.Println("No changes.")
				return nil
			}

			// A tab that starts typing while $EDITOR is open appends to the
			// op-log without touching the row, so the seq token cannot see it
			// either. Re-read and refuse if that happened, so the refusal comes
			// with the recovery file and this command's own wording. The server
			// refuses the same state at the write itself (BUG-3133), which is
			// what covers typing that lands between this read and the PATCH.
			if !force {
				latest, rerr := client.GetItem(ws, slug)
				if rerr != nil {
					return saveEditRecovery(item, edited, rerr)
				}
				if models.IsContentStateStale(latest.ContentState) {
					return saveEditRecovery(item, edited, staleEditRefusal(latest))
				}
			}

			// --force already said "replace edits held only in the live
			// document" when it opened the editor over a stale body; the save
			// leg says the same thing to the server (BUG-3133).
			input := models.ItemUpdate{Content: &edited, OverwritePendingEdits: force}
			// The token is the seq that SEEDED the editor, so any row write
			// since — another CLI, an API caller, a tab's flush — is refused
			// rather than overwritten. seq is never 0 on a live row; a 0 means
			// the server did not report one, and the weaker timestamp is still
			// better than an unguarded replace of the whole body.
			if item.Seq >= 1 {
				seq := item.Seq
				input.ExpectedSeq = &seq
			} else if !item.UpdatedAt.IsZero() {
				input.ExpectedUpdatedAt = item.UpdatedAt.UTC().Format(time.RFC3339)
			}

			updated, err := client.UpdateItem(ws, slug, input)
			if err != nil {
				return saveEditRecovery(item, edited, err)
			}

			warnUndeclaredFields(updated)
			warnContentPendingFlush(updated)
			warnPrunedPendingEdits(updated)

			ref := cli.ItemRef(*updated)
			if ref != "" {
				fmt.Printf("Updated %s %q\n", ref, updated.Title)
			} else {
				fmt.Printf("Updated %q (%s)\n", updated.Title, updated.Slug)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "edit even when the stored body is behind the live collaborative document, and save with overwrite_pending_edits (replaces edits held only there)")
	return cmd
}

// staleEditRefusal is the error `pad item edit` returns instead of opening the
// editor on a body the server reports as behind its live collaborative document
// (BUG-3035).
//
// It names --force as well as the tab, and says why --force is not merely a
// footgun: the flush that would clear this state is not guaranteed to happen
// (BUG-3000), and the state can read pending when nothing is (BUG-3124). Without
// the escape hatch either of those would leave the item permanently uneditable
// from the CLI.
func staleEditRefusal(item *models.Item) error {
	name := cli.ItemRef(*item)
	if name == "" {
		name = item.Slug
	}
	if item.ContentState == models.ContentStateSetAside {
		return fmt.Errorf("refusing to edit %s: it holds edits from an earlier editor version that are not "+
			"in its stored content, and opening the item will not restore them. See them with "+
			"`pad item set-aside %s`; pass --force to edit the stored content anyway, which discards them",
			name, name)
	}
	return fmt.Errorf("refusing to edit %s: its stored content is behind its live collaborative "+
		"document — an editor holds edits that have not been written back yet, and saving would "+
		"replace them with a version derived from a state before them. Open the item in a browser "+
		"tab so those edits are written back, then retry. If no tab holds unsaved work (this state "+
		"can persist after the tab that caused it has closed), pass --force to edit the stored "+
		"content anyway", name)
}

// saveEditRecovery writes the text the user edited to a file and returns an
// error that carries both the original cause and the file's path (BUG-3035).
//
// Without it a refused or failed save lost the edit outright: OpenInEditor
// removes its temp file on return, so the only copy was this process's memory.
// It covers EVERY failed save, not only a conflict — a network error loses the
// same text.
//
// The path is printed to stderr BEFORE the cause is rendered, so a long
// structured conflict block cannot push it off a short terminal, and it is also
// in the returned error so a caller that discards stderr still gets it.
func saveEditRecovery(item *models.Item, edited string, cause error) error {
	name := cli.ItemRef(*item)
	if name == "" {
		name = item.Slug
	}
	f, ferr := os.CreateTemp("", "pad-edit-"+sanitizeRecoveryName(name)+"-*.md")
	if ferr == nil {
		_, ferr = f.WriteString(edited)
		if cerr := f.Close(); ferr == nil {
			ferr = cerr
		}
	}
	if ferr != nil {
		// Nothing else can hold the text now; say so plainly rather than
		// pointing at a path that may be empty.
		if f != nil {
			_ = os.Remove(f.Name())
		}
		renderEditSaveError(cause)
		return fmt.Errorf("save of %s failed and your edit could NOT be written to a recovery file (%v): %w", name, ferr, cause)
	}
	path := f.Name()
	fmt.Fprintf(os.Stderr, "Your edit was NOT saved to %s. It is preserved in %s\n", name, path)
	renderEditSaveError(cause)
	return fmt.Errorf("save of %s failed; your edit is preserved in %s: %w", name, path, cause)
}

// renderEditSaveError prints the structured conflict block for an
// optimistic-concurrency refusal, the same two-track shape `pad item update`
// uses (TASK-2022), so the MCP stdio classifier and a human read one payload.
func renderEditSaveError(err error) {
	if apiErr := cli.AsAPIError(err); apiErr != nil {
		if uc := apiErr.AsUpdateConflict(); uc != nil {
			cli.WriteUpdateConflictError(os.Stderr, apiErr, uc)
		}
	}
}

// sanitizeRecoveryName keeps a recovery file name to characters that are safe
// in a path component on every platform; a slug or ref never needs more.
func sanitizeRecoveryName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "item"
	}
	return b.String()
}

// --- utility ---

func bulkUpdateCmd() *cobra.Command {
	var (
		status   string
		priority string
		force    bool
	)

	cmd := &cobra.Command{
		Use:   "bulk-update [--status X] [--priority X] <ref>...",
		Short: "Update multiple items at once",
		Long: `Update the status or priority of multiple items in a single command.

Items can be referenced by issue ID (e.g. TASK-5) or slug.`,
		Example: `  pad item bulk-update --status done TASK-5 TASK-8 TASK-12
  pad item bulk-update --priority high IDEA-3 IDEA-7
  pad item bulk-update --status in_progress --priority urgent TASK-1 TASK-2`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if status == "" && priority == "" {
				return fmt.Errorf("at least one of --status or --priority is required")
			}

			client, _ := getClient()
			ws := getWorkspace()

			green := color.New(color.FgGreen)
			red := color.New(color.FgRed)

			// Per-item outcome tuples for the JSON branch (BUG-989).
			// `applied` carries only the fields actually set on the
			// successful path so consumers see the same shape they'd
			// pass back through update.
			type updateResult struct {
				Ref     string         `json:"ref"`
				Applied map[string]any `json:"applied"`
			}
			// updateFailure carries the structured server error per row
			// so MCP-driven agents see code + details (IDEA-1494).
			// `Error` stays as the human-readable message for backward
			// compatibility with non-MCP CLI consumers; `Code` and
			// `Details` populate when the server returned a structured
			// envelope (currently: only open_children rejections).
			type updateFailure struct {
				Ref     string          `json:"ref"`
				Error   string          `json:"error"`
				Code    string          `json:"code,omitempty"`
				Details json.RawMessage `json:"details,omitempty"`
			}
			updated := make([]updateResult, 0, len(args))
			failed := make([]updateFailure, 0)

			for _, slug := range args {
				// BUG-3049: patch the keys this command sets, nothing else.
				// It used to decode the item's stored blob, set status and/or
				// priority on the decoded map, and PATCH the whole blob back —
				// one GET and one write per row, so any field written between
				// them was reverted. No GET is needed now: the PATCH response
				// supplies the ref for the result row (TASK-5383).
				var changeParts []string
				applied := map[string]any{}
				patch := map[string]interface{}{}
				if status != "" {
					patch["status"] = status
					changeParts = append(changeParts, status)
					applied["status"] = status
				}
				if priority != "" {
					patch["priority"] = priority
					changeParts = append(changeParts, priority)
					applied["priority"] = priority
				}

				// RefuseUndeclaredFields (BUG-3156): status and priority
				// are this OPERATION's keys, not ones the caller typed, so
				// an item whose collection declares neither is refused
				// into `failed` with validation_error rather than given an
				// orphan field: the contract POST /items/bulk (and so
				// WebMCP) has had since BUG-3154.
				input := models.ItemUpdate{
					FieldsPatch:            patch,
					Force:                  force,
					RefuseUndeclaredFields: true,
				}

				item, err := client.UpdateItem(ws, slug, input)
				if err != nil {
					// IDEA-1494: preserve the structured server
					// error per row so the JSON envelope (and any
					// MCP-driven agent reading it) sees code +
					// details — not just a flattened string. The
					// human text output continues to show the bare
					// message.
					row := updateFailure{Ref: slug, Error: err.Error()}
					if apiErr := cli.AsAPIError(err); apiErr != nil && apiErr.Code != "" {
						row.Code = apiErr.Code
						if len(apiErr.Details) > 0 {
							row.Details = apiErr.Details
						}
					}
					if formatFlag != "json" {
						fmt.Printf("  %s %s — %s\n", red.Sprint("✗"), slug, err)
						// For open_children rejections also render the
						// blocking-child list inline so the human
						// reader doesn't have to switch to --format
						// json to see what blocked.
						if apiErr := cli.AsAPIError(err); apiErr != nil {
							if oc := apiErr.AsOpenChildren(); oc != nil {
								for _, c := range oc.OpenChildren {
									fmt.Printf("      %s — %s (status=%s)\n", c.Ref, c.Title, c.Status)
								}
								if oc.HiddenBlockerCount > 0 {
									fmt.Printf("      (+%d hidden blocker(s) you don't have access to)\n", oc.HiddenBlockerCount)
								}
								if oc.ScheduleActive != nil {
									next := "not currently set"
									if oc.ScheduleActive.NextAt != nil {
										next = *oc.ScheduleActive.NextAt
									}
									fmt.Printf("      also has a recurring schedule (next occurrence: %s); --force stops its occurrences until it is reopened\n", next)
								}
							}
							if apiErr.Code == "schedule_active" {
								fmt.Printf("      recurring schedule active (next occurrence: %s); rerun with --force to close it anyway\n", cli.ScheduleActiveNextAt(apiErr.Details))
							}
						}
					}
					failed = append(failed, row)
					continue
				}

				updated = append(updated, updateResult{
					Ref:     cli.ItemRef(*item),
					Applied: applied,
				})
				if formatFlag != "json" {
					changeDesc := strings.Join(changeParts, ", ")
					fmt.Printf("  %s %s → %s\n", green.Sprint("✓"), slug, changeDesc)
				}
			}

			total := len(updated) + len(failed)

			// JSON branch (BUG-989): structured envelope. Agents that
			// need to know which items succeeded vs failed can branch
			// on the typed payload directly.
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"updated": updated,
					"failed":  failed,
					"total":   total,
				})
			}

			fmt.Printf("\nUpdated %d of %d items\n", len(updated), total)
			return nil
		},
	}

	cmd.Flags().StringVar(&status, "status", "", "set status for all items")
	cmd.Flags().StringVar(&priority, "priority", "", "set priority for all items")
	cmd.Flags().BoolVar(&force, "force", false, "override the open-children and active recurring schedule guards")

	return cmd
}

// ──────────────────────────────────────────────────────────────────────────────
// GitHub integration
// ──────────────────────────────────────────────────────────────────────────────

func starCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "star <ref>",
		Short:   "Star an item for quick access",
		Example: `  pad item star TASK-5`,
		Long:    `Star an item to mark it as personally important. Starred items appear on your dashboard and in the Starred sidebar page.`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// Resolve item first so we can show its ref in output
			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return fmt.Errorf("resolve %q: %w", args[0], err)
			}

			if err := client.StarItem(ws, item.ID); err != nil {
				return nameItemInError(err, item)
			}

			ref := cli.ItemRef(*item)

			// JSON branch (BUG-989): structured envelope so agents
			// can branch on `starred: true` rather than parsing the
			// "⭐ Starred ..." text shape.
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"ref":     ref,
					"title":   item.Title,
					"starred": true,
				})
			}

			if ref != "" {
				fmt.Printf("⭐ Starred %s %q\n", ref, item.Title)
			} else {
				fmt.Printf("⭐ Starred %q\n", item.Title)
			}
			return nil
		},
	}
}

func unstarCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "unstar <ref>",
		Short:   "Remove a star from an item",
		Example: `  pad item unstar TASK-5`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			item, err := client.GetItem(ws, args[0])
			if err != nil {
				return fmt.Errorf("resolve %q: %w", args[0], err)
			}

			if err := client.UnstarItem(ws, item.ID); err != nil {
				return nameItemInError(err, item)
			}

			ref := cli.ItemRef(*item)

			// JSON branch (BUG-989). Symmetric with star: starred=false.
			if formatFlag == "json" {
				return cli.PrintJSON(map[string]any{
					"ref":     ref,
					"title":   item.Title,
					"starred": false,
				})
			}

			if ref != "" {
				fmt.Printf("Unstarred %s %q\n", ref, item.Title)
			} else {
				fmt.Printf("Unstarred %q\n", item.Title)
			}
			return nil
		},
	}
}

func starredCmd() *cobra.Command {
	var all bool
	var limit int

	cmd := &cobra.Command{
		Use:     "starred",
		Short:   "List your starred items",
		Example: `  pad item starred`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, _ := getClient()
			ws := getWorkspace()

			// --limit asks for one page from the start and says on stderr when
			// more exist; without it every page is read (BUG-3790).
			var items []models.Item
			var err error
			if limit > 0 {
				var page cli.ItemListPage
				items, page, err = client.ListStarredItemsPage(ws, all, limit)
				if err == nil && page.HasMore {
					fmt.Fprintf(os.Stderr, "More starred items exist than --limit %d shows.\n", limit)
				}
			} else {
				items, err = client.ListStarredItems(ws, all)
			}
			if err != nil {
				return err
			}

			if formatFlag == "json" {
				return cli.PrintJSON(cli.NativeItems(items))
			}

			// Checked before the markdown branch so both formats give the
			// command-specific message; the shared renderer would say the
			// generic "No items found." here.
			if len(items) == 0 {
				fmt.Println("No starred items.")
				return nil
			}

			if formatFlag == "markdown" {
				cli.PrintItemMarkdown(items)
				return nil
			}

			cli.PrintItemTable(items)
			return nil
		},
	}

	cmd.Flags().BoolVar(&all, "all", false, "include completed/terminal items")
	cmd.Flags().IntVar(&limit, "limit", 0, "at most this many, from the most recently starred (default: all)")

	return cmd
}

// warnUndeclaredFields prints one line to STDERR naming field keys the
// collection's schema does not declare (BUG-2850).
//
// Stderr, never stdout: `pad item create --format json` output is piped into
// scripts, and a warning on stdout would corrupt the JSON they parse. The
// keys are stored either way — this is the trace that makes a typo findable,
// since once written a mistyped key and a deliberate extra field look the
// same.
func warnUndeclaredFields(item *models.Item) {
	if item == nil || item.Warnings == nil || len(item.Warnings.UndeclaredFields) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "warning: %s not declared by this collection's schema — stored as-is: %s\n",
		pluralize(len(item.Warnings.UndeclaredFields), "field", "fields"),
		strings.Join(item.Warnings.UndeclaredFields, ", "))
}

// warnOptionsAdded prints one line to STDERR when the create added library
// trigger or scope words to its collection's options (BUG-3446), so the
// schema change is never silent. Stderr for the same reason as above.
func warnOptionsAdded(item *models.Item) {
	if item == nil || item.Warnings == nil || len(item.Warnings.OptionsAdded) == 0 {
		return
	}
	keys := make([]string, 0, len(item.Warnings.OptionsAdded))
	for k := range item.Warnings.OptionsAdded {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+strings.Join(item.Warnings.OptionsAdded[k], ", "))
	}
	fmt.Fprintf(os.Stderr, "note: added to this collection's options (library vocabulary): %s\n", strings.Join(parts, "; "))
}

// warnUnroutedAsk prints one line to STDERR when the write left the item an
// ask that reaches no person (warnings.unrouted_ask). Stderr for the same
// reason as above.
func warnUnroutedAsk(item *models.Item) {
	if item == nil || item.Warnings == nil || !item.Warnings.UnroutedAsk {
		return
	}
	fmt.Fprintln(os.Stderr, "warning: this item is an ask that reaches no person: @mention someone, or assign a person while it waits")
}

// warnReminderPaused prints one line to STDERR when closing the item paused an
// unfired reminder (warnings.reminder_paused).
func warnReminderPaused(item *models.Item) {
	if item == nil || item.Warnings == nil || item.Warnings.ReminderPaused == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "warning: closing this item paused its reminder for %s; it will not fire unless the item is reopened\n", item.Warnings.ReminderPaused)
}

// warnCommentUnconfirmed prints one line to STDERR when the update was stored
// but its comment write returned an error (warnings.comment_unconfirmed). The
// comment may exist, so the advice is to check before adding it again.
func warnCommentUnconfirmed(item *models.Item) {
	if item == nil || item.Warnings == nil || !item.Warnings.CommentUnconfirmed {
		return
	}
	ref := cli.ItemRef(*item)
	fmt.Fprintf(os.Stderr, "warning: the item was updated, but its comment could not be confirmed: check `pad item comments %s`, and if it is not there add only the comment with `pad item comment %s \"...\"`\n", ref, ref)
}

// warnContentStale prints one line to STDERR when a READ served a body the server
// knows is behind the item's live collaborative document (BUG-3000).
//
// The write-side twin above tells a caller that ITS OWN write has not reached the
// row. This one is the other half, and it fires for a caller who wrote nothing: the
// row can be behind because someone else's tab holds unflushed edits, and a read has
// no way to notice that from the content alone.
//
// Stderr for the same reason as every other warning here — `--format json` and the
// raw-content dump are both piped, and a line on stdout would corrupt them. That
// matters more on this path than on the write path, because `pad item show
// --format markdown` exists precisely to be redirected into a file.
func warnContentStale(item *models.Item) {
	if item == nil {
		return
	}
	switch item.ContentState {
	case models.ContentStatePendingFlush:
		fmt.Fprintln(os.Stderr, "warning: this item's stored content is behind its live collaborative "+
			"document — an editor holds edits that have not been written back yet, so what follows is "+
			"the previous content. It catches up when a tab next flushes the item, and nothing on the "+
			"server forces that to happen.")
	case models.ContentStateSetAside:
		fmt.Fprintln(os.Stderr, setAsideNotice(item))
	}
}

// setAsideNotice is the one wording of the BUG-3244 state for the CLI's
// stale-body notices. It must not say a tab will catch the body up: these
// edits were written under an earlier editor schema and opening the item does
// not replay them. It names the command that reads or discards them.
func setAsideNotice(item *models.Item) string {
	name := cli.ItemRef(*item)
	if name == "" {
		name = item.Slug
	}
	return fmt.Sprintf("warning: %s has edits from an earlier editor version that are not in its stored "+
		"content, and opening the item will NOT restore them; what follows is the content without them. "+
		"See them with `pad item set-aside %s`, or discard them with `pad item set-aside %s --discard`.",
		name, name, name)
}

// warnStaleDerivedText prints ONE line to STDERR naming the items whose
// body-DERIVED text in a listing came from a body the server knows is behind its
// live collaborative document (BUG-3033).
//
// Snippets, previews and summaries are all windows onto the body rather than
// metadata about it, so a stale body makes every one of them stale. They share
// this renderer so the surfaces cannot word the same fact differently — three
// listings drifting into three phrasings is how a reader learns to ignore all
// three.
//
// One line for the whole listing rather than one per row, and it NAMES the
// refs: a per-row marker on a long list is noise, while a bare count sends the
// reader back to diff it by hand. `what` names the kind of text ("snippet",
// "summary") and `howToSee` is the command that shows what is actually stored.
//
// Empty is the common case and prints nothing, so a current listing is
// byte-identical on both streams.
func warnStaleDerivedText(what string, refs []string, howToSee string) {
	if len(refs) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "warning: the %s shown for %s is derived from a body that is behind its "+
		"live collaborative document — an editor holds edits that have not been written back yet, so "+
		"the text may be out of date. Run %s to see what is stored.\n",
		what, strings.Join(refs, ", "), howToSee)
}

// warnStaleEditSeed prints one line to STDERR before `pad item edit` opens the
// editor on a body the server knows is BEHIND the item's live collaborative
// document (BUG-3033).
//
// A third wording rather than reusing warnContentStale, for the reason that one
// exists separately from the playbook wording: the consequence differs, and the
// consequence is the whole content of a warning. A reader of `item show` is told
// the text may be old. An EDITOR is told something worse — this command is a
// read-modify-write, and the body it is seeding the editor with predates edits
// that exist. Saving sends the whole body back, so those edits are replaced by a
// version derived from a state before them, and neither the person editing nor
// the person whose tab holds them sees it happen.
//
// Since BUG-3035 the command REFUSES on this state by default (staleEditRefusal),
// so this line is reached only under --force: it is the forced path's reminder of
// what the user chose to overwrite.
//
// It is printed BEFORE the editor is launched. Printed afterwards it would be
// read, at best, next to a "Updated TASK-5" line — after the damage.
func warnStaleEditSeed(item *models.Item) {
	if item == nil || !models.IsContentStateStale(item.ContentState) {
		return
	}
	if item.ContentState == models.ContentStateSetAside {
		fmt.Fprintln(os.Stderr, "warning: this item holds edits from an earlier editor version that are "+
			"not in its stored content. You are editing the content without them, and --force will "+
			"DISCARD them when you save.")
		return
	}
	fmt.Fprintln(os.Stderr, "warning: this item's stored content is behind its live collaborative "+
		"document — an editor holds edits that have not been written back yet. You are about to edit "+
		"the PREVIOUS content, and saving will send your whole version back, replacing those edits "+
		"with one derived from a state before them. Open the item in a browser tab first if you need "+
		"them.")
}

// warnContentPendingFlush prints one line to STDERR when a content write reached
// the collaborative document but not yet items.content (BUG-2995).
//
// It matters to a CLI caller specifically because the obvious way to confirm a
// write is `pad item update --content ... && pad item show`, and during this
// window `show` reads the ROW and answers with the previous content. Without
// this line the caller sees a successful update followed by a read that appears
// to contradict it.
//
// Stderr for warnUndeclaredFields's reason: --format json output is piped into
// scripts and a warning on stdout would corrupt the JSON they parse.
//
// It deliberately states no duration, and BUG-3000's measurement is why
// that must stay: the flush is NOT guaranteed to land at all. The tab flushes it,
// or, once the item's room has closed, the server's op-log recovery does
// (TASK-2198 U4); that recovery can fail, and an operator can turn it off
// (PAD_MATERIALIZE=off), in which case the row catches up only when a tab next
// opens the item. Any number here would be a claim this command cannot
// support. (This comment previously said the question was "not established";
// it now is.)
func warnContentPendingFlush(item *models.Item) {
	if item == nil || item.Warnings == nil {
		return
	}
	if item.Warnings.ContentOutcome != models.ContentOutcomeAppliedPendingFlush {
		return
	}
	fmt.Fprintln(os.Stderr, "warning: the content was applied to the live collaborative document "+
		"(an editor has this item open), so this request did not write the stored copy — a "+
		"collab-snapshot flush does that, and one may already have run. The response's content is "+
		"what you sent; a read before such a flush lands shows the previous content, and the "+
		"stored form may end up differing slightly from what you sent.")
}

// bodyWriteGuard advances past field-only changes when the full body still
// matches. The server checks for changes between this GET and the PATCH.
// readSeq is the seq the session's show or create recorded; seq is the one
// sent, which is the pre-write GET's when the body still matches that record.
func bodyWriteGuard(worker, baseURL string, item *models.Item) (seq *int64, readSeq int64, warningSuffix string) {
	if worker == "" {
		return nil, 0, " This session is not registered (pad session register), so pad cannot send the version you read."
	}
	entry, found, err := cli.LookupRead(worker, baseURL, item.ID)
	if err != nil {
		if pathErr, ok := errors.AsType[*os.PathError](err); ok {
			err = pathErr.Err
		}
		return nil, 0, fmt.Sprintf(" (read memory unavailable: %v)", err)
	}
	if !found {
		return nil, 0, ""
	}
	if entry.ContentSHA256 == cli.ContentHash(item.Content) {
		return &item.Seq, entry.Seq, ""
	}
	return &entry.Seq, entry.Seq, ""
}

// autoGuardConflictLine follows the conflict output of an automatically
// guarded write. When the seq sent was advanced past field-only changes, it
// names both, so the reader is not told the version it knew was the newer seq.
func autoGuardConflictLine(ref string, readSeq, sentSeq int64) string {
	at := fmt.Sprintf("at seq %d", sentSeq)
	if readSeq != sentSeq {
		at = fmt.Sprintf("at seq %d (sent as seq %d, since only fields had changed after it)", readSeq, sentSeq)
	}
	return fmt.Sprintf("this write was guarded automatically by the version of %s your session last read or created, %s. Re-read with pad item show %s --agent and apply your edit to the current body; resending yours would undo the other change.", ref, at, ref)
}

// warnUnguardedContentWrite tells the caller, on stderr, that its body write
// carried no version token and no --replace (PLAN-3555). It is for a write that
// landed: an agent session's is refused by the server instead. Decided from
// what this command SENT, not from the server's warning, so it also prints
// against a server that predates the warning. It names no seq: the one this
// command fetched just before the write would guard only the milliseconds
// between them, which is the false safety the plan rules out.
func warnUnguardedContentWrite(input *models.ItemUpdate, suffix string) {
	if input.Content == nil || input.ExpectedSeq != nil || input.ExpectedUpdatedAt != "" || input.Replace {
		return
	}
	fmt.Fprintln(os.Stderr, "warning: unguarded content write: this replaced the body without checking that "+
		"it is still the one you read, so anything written since then is gone (version history keeps it). "+
		"Pass --expected-seq <the seq from your pad item show>, or --replace to overwrite deliberately. "+
		"The server refuses an unguarded body write from an agent session."+suffix)
}

// unguardedRefusalLine follows the output of a refused unguarded body write.
// suffix is bodyWriteGuard's reason this session could not send the version it
// read; with one, a show would not help by itself, so the line leads to
// --expected-seq. Without one, a show is what lets pad guard the next write.
func unguardedRefusalLine(ref, suffix string) string {
	if suffix != "" {
		return fmt.Sprintf("%s Pass --expected-seq <the seq from your pad item show %s>.", strings.TrimSpace(suffix), ref)
	}
	return fmt.Sprintf("Read it with pad item show %s --agent, apply your edit to that body and update again: pad then sends the version you read (or pass --expected-seq yourself).", ref)
}

// warnPrunedPendingEdits tells the caller, on stderr, that a direct content
// write deleted unflushed edits a browser tab had left in the op-log (BUG-3133).
// Those edits existed nowhere else, so this is the only notice anyone gets.
func warnPrunedPendingEdits(item *models.Item) {
	if item == nil || item.Warnings == nil || item.Warnings.PrunedPendingEdits == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "warning: this write replaced %d unflushed edit(s) a browser tab had made to this "+
		"item without saving them back; they were deleted and are not in the version history.\n",
		item.Warnings.PrunedPendingEdits)
}

// readStdinBody reads an item body from stdin and REFUSES a blank one — empty
// or whitespace-only — with an error naming the cause (BUG-3100). A lost
// heredoc arrives as nothing or as a lone newline, and accepting it minted
// content-less items on create and wiped bodies on update, both reporting
// success. Nothing has been sent when this refuses. verb is "create" or
// "update", for the message.
func readStdinBody(verb string) (string, error) {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	if strings.TrimSpace(string(data)) == "" {
		hint := "pass a body, or drop --stdin"
		switch verb {
		case "update":
			hint = "pass a body, or use --clear-content to empty the body on purpose"
		case "comment edit":
			hint = "pass a body, or use comment-delete to remove the comment"
		}
		return "", fmt.Errorf("--stdin: the body read from stdin is empty or whitespace-only, so the %s was refused and nothing was sent (a lost heredoc looks like this); %s", verb, hint)
	}
	return string(data), nil
}

// bodyOutcome is the final line `item update` prints when the update wrote
// the body (TASK-3132). before is the STORED body's size when the
// update fetched it; after is what was sent. On the applier path the body went
// to an open editor rather than to the stored copy, so the line says a
// following show MAY return the OLD body. "May", not "will": a concurrent flush
// can already have landed, and no flush is guaranteed at all (BUG-3000).
// Sizes are BYTES, as the server stores them, not characters.
func bodyOutcome(before, after int, cleared, pendingFlush bool) string {
	if pendingFlush {
		return fmt.Sprintf(`body sent to the open editor (%s bytes); the stored copy was %s bytes and a following "pad item show" may return that OLD body until a tab flushes, which is not guaranteed to happen`,
			thousands(after), thousands(before))
	}
	verb := "replaced"
	if cleared {
		verb = "cleared"
	}
	return fmt.Sprintf("body %s, %s → %s bytes", verb, thousands(before), thousands(after))
}

// thousands renders n with comma separators: 16958 → "16,958".
func thousands(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return "-" + thousands(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// printStaleBodyLine is the TABLE-format stale-body notice: STDOUT, first line
// (TASK-3132). The markdown and JSON formats do not use it — see showCmd's help.
func printStaleBodyLine(item *models.Item) {
	if item == nil || !models.IsContentStateStale(item.ContentState) {
		return
	}
	if item.ContentState == models.ContentStateSetAside {
		name := cli.ItemRef(*item)
		if name == "" {
			name = item.Slug
		}
		fmt.Printf("⚠ stale body: edits from an earlier editor version are set aside and are NOT in the content below; opening the item will not restore them (pad item set-aside %s).\n", name)
		return
	}
	fmt.Println(`⚠ stale body: an editor holds edits not yet written back, so the content below is the PREVIOUS body; it catches up if and when a tab next flushes the item, which nothing guarantees.`)
}

// itemMoveNeedsValueHint prints the needs_value rows the copy preflight reports
// for a same-workspace move that was refused as missing_required_fields: each
// field, the values it takes, and the `--field` that supplies it (BUG-3200).
// Best effort: a preflight that fails, or reports nothing to add (an older
// server, a raced schema), prints nothing, and the server's own message stands.
func itemMoveNeedsValueHint(out io.Writer, ws string, input map[string]any, preflight func(cli.ItemCopyRequest) (*cli.ItemCopyPreflight, error)) {
	target, _ := input["target_collection"].(string)
	overrides, _ := input["field_overrides"].(map[string]any)
	if target == "" {
		return
	}
	pre, err := preflight(cli.ItemCopyRequest{
		TargetWorkspace:  ws,
		TargetCollection: target,
		FieldOverrides:   overrides,
		ArchiveSource:    true,
	})
	if err != nil || pre == nil || len(pre.Fields.NeedsValue) == 0 {
		return
	}
	_ = renderItemCopyNeedsValue(out, pre, overrides)
}

// itemMoveStateChangeHint turns a state_change_requires_value refusal's details
// into the exact command that answers it (BUG-2367 item 4). The server message
// already names the field and its values; this names the flag. Empty when the
// details do not carry a field, e.g. from a server that predates them.
func itemMoveStateChangeHint(ref, collection string, details json.RawMessage) string {
	var d struct {
		Field   string   `json:"field"`
		Options []string `json:"options"`
	}
	if json.Unmarshal(details, &d) != nil || d.Field == "" {
		return ""
	}
	return fmt.Sprintf("hint: pad item move %s %s --field %s=<%s>",
		itemCopyLine(ref), itemCopyLine(collection), itemCopyLine(d.Field), itemCopyLine(strings.Join(d.Options, "|")))
}

// printItemCopySchedule prints the source schedule's fate, and nothing when the
// source had none (TASK-4104 D3), so a schedule-less copy reads as it always did.
func printItemCopySchedule(w *itemCopyWriter, sc *cli.ItemCopySchedule) {
	switch {
	case sc == nil:
		return
	case sc.Carried:
		fmt.Fprintf(w, "  %-32s %s\n", "schedule", "carried (armed fresh)")
	case sc.Skipped != nil:
		fmt.Fprintf(w, "  %-32s %s\n", "schedule", "NOT carried: "+itemCopyLine(sc.Skipped.Reason))
	}
	if sc.HistoryDropped > 0 {
		fmt.Fprintf(w, "  %-32s %d\n", "schedule history dropped", sc.HistoryDropped)
	}
	if sc.ChangesDropped > 0 {
		fmt.Fprintf(w, "  %-32s %d\n", "schedule journal rows dropped", sc.ChangesDropped)
	}
}
