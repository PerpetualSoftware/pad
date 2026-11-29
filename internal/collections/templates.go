package collections

import (
	"encoding/json"
	"fmt"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Template categories. Templates are grouped in the picker by category so
// users can find the right starting point regardless of whether they are
// building software, running a hiring loop, doing research, etc.
const (
	CategorySoftware   = "software"
	CategoryPeople     = "people"
	CategoryResearch   = "research"
	CategoryContent    = "content"
	CategoryOperations = "operations"
	CategoryPersonal   = "personal"
	CategoryCustom     = "custom"
)

// CategoryOrder is the canonical display order of categories. Pickers and
// grouped listings should iterate this slice so the order is stable and
// consistent across the CLI and web UI.
var CategoryOrder = []string{
	CategorySoftware,
	CategoryPeople,
	CategoryResearch,
	CategoryContent,
	CategoryOperations,
	CategoryPersonal,
	CategoryCustom,
}

// categoryLabels maps category slugs to their human-readable display labels.
var categoryLabels = map[string]string{
	CategorySoftware:   "Software",
	CategoryPeople:     "People",
	CategoryResearch:   "Research",
	CategoryContent:    "Content",
	CategoryOperations: "Operations",
	CategoryPersonal:   "Personal",
	CategoryCustom:     "Custom",
}

// CategoryLabel returns the human-readable label for a category slug.
// Unknown categories are returned unchanged so the picker can still render
// a reasonable string if a template uses a custom category.
func CategoryLabel(category string) string {
	if label, ok := categoryLabels[category]; ok {
		return label
	}
	return category
}

// CategoryGroup is an ordered pair of (category, templates-in-that-category).
type CategoryGroup struct {
	Category  string
	Templates []WorkspaceTemplate
}

// GroupTemplatesByCategory returns the visible workspace templates grouped by
// category in the canonical CategoryOrder. Categories with no visible
// templates are omitted. Templates with a category not in CategoryOrder are
// placed in a trailing "other" group sorted at the end.
func GroupTemplatesByCategory() []CategoryGroup {
	tmpls := ListTemplates()

	byCat := make(map[string][]WorkspaceTemplate, len(CategoryOrder))
	for _, t := range tmpls {
		byCat[t.Category] = append(byCat[t.Category], t)
	}

	var groups []CategoryGroup
	// Canonical order first
	for _, cat := range CategoryOrder {
		if items, ok := byCat[cat]; ok && len(items) > 0 {
			groups = append(groups, CategoryGroup{Category: cat, Templates: items})
			delete(byCat, cat)
		}
	}
	// Any leftover categories (unknown/custom) appended in insertion order.
	// Deterministic enough: templates are defined in a fixed order.
	for _, t := range tmpls {
		if items, ok := byCat[t.Category]; ok && len(items) > 0 {
			groups = append(groups, CategoryGroup{Category: t.Category, Templates: items})
			delete(byCat, t.Category)
		}
	}
	return groups
}

// WorkspaceTemplate is a named set of collection definitions used to
// initialize a new workspace.
type WorkspaceTemplate struct {
	Name        string
	Category    string // e.g. CategorySoftware, CategoryPeople — used to group templates in the picker
	Description string
	Icon        string // Display icon for pickers (CLI + web)
	Hidden      bool   // If true, template is excluded from the picker but still buildable by explicit name
	Collections []DefaultCollection
	Conventions []SeedConvention // Domain-specific conventions seeded with the workspace
	Playbooks   []SeedPlaybook   // Domain-specific playbooks seeded with the workspace
	SeedItems   []SeedItem       // Optional sample items to create after collections
	// OnboardingPrimaryRef was retired in PLAN-1496 / TASK-1502 when
	// the IDEA-1 / BACK-1 / FEAT-1 first-person seed-item flow gave
	// way to the /pad onboard playbook. The dashboard's onboarding
	// banner auto-discovers seeds via item_number=1 +
	// source="template" + created_by="system", so removing the seed
	// generators naturally quiets it without needing the field.
}

// SeedItem defines a sample item to seed into a workspace.
type SeedItem struct {
	// Key names the seed for {{ref:<key>}} placeholders in later seeds'
	// bodies (TASK-4918). Optional, and omitted from JSON when empty so an
	// unkeyed seed encodes as it always did.
	Key            string `json:",omitempty"`
	CollectionSlug string // Which collection to add this to
	Title          string
	Content        string
	Fields         string // JSON string of field values
}

// SeedConvention defines a convention seeded into a workspace when a template
// is applied. It targets the workspace's "conventions" collection.
type SeedConvention struct {
	// Key is the built-in's stable identity (TASK-3462), recorded as the
	// seeded item's origin. A seed built from a library entry carries that
	// entry's key.
	Key     string
	Title   string
	Content string
	Fields  string // JSON string of field values (trigger, scope, priority, status, role)
}

// SeedPlaybook defines a playbook seeded into a workspace when a template is
// applied. It targets the workspace's "playbooks" collection.
type SeedPlaybook struct {
	// Key is the built-in's stable identity (TASK-3462); see SeedConvention.Key.
	Key     string
	Title   string
	Content string
	Fields  string // JSON string of field values (trigger, scope, status)
}

// tasksCollection returns the standard Tasks collection shared across
// templates. Extracted from Defaults() (IDEA-2527) so templates
// that want Tasks without Plans (e.g. the `spec` template, where
// implementation-plan material lives in the spec body instead of a separate
// collection) can compose it directly, mirroring the docsCollection pattern
// below. Defaults() calls this too — the seeded schema is unchanged, only
// where it lives moved.
func tasksCollection(sortOrder int) DefaultCollection {
	return DefaultCollection{
		Name:        "Tasks",
		Slug:        "tasks",
		Icon:        "✓",
		Description: "Track work items, bugs, and to-dos",
		SortOrder:   sortOrder,
		Schema: models.CollectionSchema{
			Fields: []models.FieldDef{
				{
					Key:              "status",
					Label:            "Status",
					Type:             "select",
					Options:          []string{"open", "in-progress", "done", "cancelled"},
					TerminalOptions:  []string{"done", "cancelled"},
					AbandonedOptions: []string{"cancelled"},
					Default:          "open",
					Required:         true,
				},
				{
					Key:     "priority",
					Label:   "Priority",
					Type:    "select",
					Options: []string{"low", "medium", "high", "critical"},
					Default: "medium",
				},
				{
					Key:   "due_date",
					Label: "Due Date",
					Type:  "date",
				},
				{
					Key:     "effort",
					Label:   "Effort",
					Type:    "select",
					Options: []string{"xs", "s", "m", "l", "xl"},
				},
			},
		},
		Settings: models.CollectionSettings{
			Layout:       "fields-primary",
			DefaultView:  "board",
			BoardGroupBy: "status",
			ListSortBy:   "priority",
			QuickActions: []models.QuickAction{
				{Label: "Implement this", Prompt: "/pad implement {ref} \"{title}\" (status: {status}, priority: {priority})", Scope: "item", Icon: "🔨"},
				{Label: "Write tests", Prompt: "/pad write tests for {ref} \"{title}\"", Scope: "item", Icon: "🧪"},
				{Label: "Explain this task", Prompt: "/pad explain {ref} \"{title}\" — what does it involve and why is it needed?", Scope: "item", Icon: "💬"},
				{Label: "Triage open tasks", Prompt: "/pad triage all open tasks and suggest priorities", Scope: "collection", Icon: "📋"},
				{Label: "Status report", Prompt: "/pad summarize progress on all tasks", Scope: "collection", Icon: "📊"},
			},
		},
	}
}

// ideasCollection returns the standard Ideas collection shared across
// templates. Extracted alongside tasksCollection (IDEA-2527) for
// the same reason: templates without a Plans collection still want Ideas.
func ideasCollection(sortOrder int) DefaultCollection {
	return DefaultCollection{
		Name:        "Ideas",
		Slug:        "ideas",
		Icon:        "💡",
		Description: "Capture ideas, feature requests, and inspiration",
		SortOrder:   sortOrder,
		Schema: models.CollectionSchema{
			Fields: []models.FieldDef{
				{
					Key:              "status",
					Label:            "Status",
					Type:             "select",
					Options:          []string{"new", "exploring", "planned", "implemented", "rejected"},
					TerminalOptions:  []string{"implemented", "rejected"},
					AbandonedOptions: []string{"rejected"},
					Default:          "new",
					Required:         true,
				},
				{
					Key:     "impact",
					Label:   "Impact",
					Type:    "select",
					Options: []string{"low", "medium", "high"},
				},
				{
					Key:   "category",
					Label: "Category",
					Type:  "text",
				},
			},
		},
		Settings: models.CollectionSettings{
			Layout:      "balanced",
			DefaultView: "board",
			ListSortBy:  "created_at",
			ListGroupBy: "status",
			QuickActions: []models.QuickAction{
				{Label: "Explore this idea", Prompt: "/pad explore {ref} \"{title}\" — research feasibility, trade-offs, and implementation approaches", Scope: "item", Icon: "🔍"},
				{Label: "Break into tasks", Prompt: "/pad break down {ref} \"{title}\" into actionable tasks", Scope: "item", Icon: "📝"},
				{Label: "Research this", Prompt: "/pad research {ref} \"{title}\" and summarize findings", Scope: "item", Icon: "📚"},
				{Label: "Review all new ideas", Prompt: "/pad triage all new ideas and suggest which to pursue", Scope: "collection", Icon: "💡"},
			},
		},
	}
}

// docsCollection returns the standard Docs collection shared across templates.
func docsCollection(sortOrder int) DefaultCollection {
	return DefaultCollection{
		Name:        "Docs",
		Slug:        "docs",
		Icon:        "\U0001F4C4",
		Description: "Documentation, notes, and reference material",
		SortOrder:   sortOrder,
		Schema: models.CollectionSchema{
			Fields: []models.FieldDef{
				{
					Key:             "status",
					Label:           "Status",
					Type:            "select",
					Options:         []string{"draft", "published", "archived"},
					TerminalOptions: []string{"archived"},
					Default:         "draft",
					Required:        true,
				},
				{
					Key:   "category",
					Label: "Category",
					Type:  "text",
				},
			},
		},
		Settings: models.CollectionSettings{
			Layout:      "content-primary",
			DefaultView: "board",
			ListSortBy:  "updated_at",
			ListGroupBy: "category",
			// Reference material, not work (PLAN-3535): a new Docs
			// collection does not count toward progress or Insights.
			TracksWork: reference(),
		},
	}
}

// reference is the TracksWork value of a reference collection, a fresh
// pointer each call so no two definitions share one.
func reference() *bool {
	v := false
	return &v
}

// seedConventionFromLibrary converts a LibraryConvention into a SeedConvention.
//
// Its fields are LibraryConventionFields, the blob library ACTIVATION stores
// too (TASK-3462). Seeding used to write only status, trigger, scope and
// priority, so the same entry stored two different shapes depending on which
// door brought it in, and the seeded copy lacked the typed `convention`
// metadata (category, surfaces, commands) the activated one carried.
func seedConventionFromLibrary(c LibraryConvention) SeedConvention {
	return SeedConvention{
		Key:     c.Key,
		Title:   c.Title,
		Content: c.Content,
		Fields:  LibraryConventionFields(c),
	}
}

// LibraryConventionMetadata is the typed convention metadata a library
// convention carries.
func LibraryConventionMetadata(c LibraryConvention) *models.ItemConventionMetadata {
	return &models.ItemConventionMetadata{
		Category:    c.Category,
		Trigger:     c.Trigger,
		Surfaces:    c.Surfaces,
		Enforcement: c.Enforcement,
		Commands:    c.Commands,
	}
}

// LibraryConventionFields is the stored fields blob for an active item made
// from a library convention, the `convention` metadata key included. Every
// door that brings one in (template seed, library activation) stores this.
func LibraryConventionFields(c LibraryConvention) string {
	fields, err := models.BuildConventionItemFields("active", LibraryConventionMetadata(c))
	if err != nil {
		// Built from a compiled-in entry; TestBuiltinRegistry builds every one.
		panic(fmt.Sprintf("library convention %q: %v", c.Key, err))
	}
	return fields
}

// seedPlaybookFromLibrary converts a LibraryPlaybook into a SeedPlaybook.
//
// InvocationSlug and Arguments are forwarded into the seeded item's
// Fields JSON only when set, matching the seeded ship playbook. Entries that
// leave them empty produce the legacy trigger-only field set, so
// activation behavior is backward-compatible.
func seedPlaybookFromLibrary(p LibraryPlaybook) SeedPlaybook {
	return SeedPlaybook{
		Key:     p.Key,
		Title:   p.Title,
		Content: p.Content,
		Fields:  LibraryPlaybookFields(p),
	}
}

// LibraryPlaybookFields is the stored fields blob for an active item made
// from a library playbook. Every door that brings one in (template seed,
// library activation) stores this (TASK-3462).
func LibraryPlaybookFields(p LibraryPlaybook) string {
	scope := p.Scope
	if scope == "" {
		scope = "all"
	}
	fields := map[string]any{
		"status":  "active",
		"trigger": p.Trigger,
		"scope":   scope,
	}
	if p.InvocationSlug != "" {
		fields["invocation_slug"] = p.InvocationSlug
	}
	if len(p.Arguments) > 0 {
		fields["arguments"] = p.Arguments
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		// Built from a compiled-in entry; TestBuiltinRegistry builds every one.
		panic(fmt.Sprintf("library playbook %q: %v", p.Key, err))
	}
	return string(encoded)
}

// SoftwareStarterConventions returns the curated convention seed pack for
// software workspaces, with a fresh slice for the caller.
func SoftwareStarterConventions() []SeedConvention {
	return append([]SeedConvention(nil), GetTemplate("scrum").Conventions...)
}

// SoftwareStarterPlaybooks returns the curated playbook seed pack for software
// workspaces, with a fresh slice for the caller.
func SoftwareStarterPlaybooks() []SeedPlaybook {
	return append([]SeedPlaybook(nil), GetTemplate("scrum").Playbooks...)
}

// Software-domain defaults for the Conventions and Playbooks collections.
// Non-software templates pass their own trigger + scope lists so the select
// field accepts the vocabulary that makes sense for the domain (e.g. a
// hiring template would use on-candidate-advance instead of on-commit).
var (
	SoftwareConventionTriggers = []string{"always", "on-task-start", "on-task-complete", "on-implement", "on-commit", "on-pr-create", "on-plan-start", "on-plan-complete", "on-plan"}
	SoftwareConventionScopes   = []string{"all", "backend", "frontend", "mobile", "docs", "devops"}
	SoftwarePlaybookTriggers   = []string{"on-implement", "on-triage", "on-release", "on-plan", "on-review", "on-deploy", "manual"}
	SoftwarePlaybookScopes     = []string{"all", "backend", "frontend", "mobile", "devops"}
)

// SDD (spec-driven development) trigger vocabularies for the `spec`
// template (IDEA-2527). These extend the software vocab above with the
// three moments a spec's lifecycle introduces — drafting, approval, and
// post-approval edits — rather than replacing it, since a spec workspace
// is still a software workspace underneath: on-implement/on-pr-create/etc.
// all still apply, they're just joined by on-spec-draft/on-spec-approve/
// on-spec-change.
var (
	SpecConventionTriggers = append(copyStrings(SoftwareConventionTriggers), "on-spec-draft", "on-spec-approve", "on-spec-change")
	SpecConventionScopes   = SoftwareConventionScopes
	SpecPlaybookTriggers   = append(copyStrings(SoftwarePlaybookTriggers), "on-spec-draft", "on-spec-approve", "on-spec-change")
	SpecPlaybookScopes     = SoftwarePlaybookScopes
)

var (
	HiringConventionTriggers = []string{"always", "on-candidate-advance", "on-loop-scheduled", "on-feedback-submitted", "on-offer-extended", "on-close-requisition"}
	HiringConventionScopes   = []string{"all", "sourcing", "screening", "interviewing", "offers"}
	HiringPlaybookTriggers   = []string{"on-candidate-advance", "on-interview-scheduled", "on-feedback-submitted", "on-close-requisition", "manual"}
	HiringPlaybookScopes     = []string{"all", "sourcing", "screening", "interviewing", "offers"}
)

var (
	InterviewingConventionTriggers = []string{"always", "on-application-submitted", "on-interview-scheduled", "on-interview-completed", "on-stage-change", "on-offer-received", "on-rejection", "weekly-review"}
	InterviewingConventionScopes   = []string{"all", "research", "applications", "interviews", "followups"}
	InterviewingPlaybookTriggers   = []string{"on-application-submitted", "on-interview-scheduled", "on-interview-completed", "on-stage-change", "weekly-review", "manual"}
	InterviewingPlaybookScopes     = []string{"all", "research", "applications", "interviews", "followups"}
)

var (
	BlankConventionTriggers = []string{"always"}
	BlankConventionScopes   = []string{"all"}
	BlankPlaybookTriggers   = []string{"manual"}
	BlankPlaybookScopes     = []string{"all"}
)

// PlaybookInvocationSlugPattern is the canonical regex for playbook
// invocation_slug values: lowercase letters, digits, and hyphens; no
// leading/trailing hyphen; minimum two characters so single-letter slugs
// don't shadow plausible NL tokens. Shared between the schema seeding and
// any external validators that need to mirror server-side rules.
const PlaybookInvocationSlugPattern = `^[a-z0-9][a-z0-9-]*[a-z0-9]$`

// copyStrings returns a defensive copy of a string slice so the helper's
// returned schema cannot mutate the caller's option list.
func copyStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// conventionsCollection returns a Conventions collection scoped to the
// caller's domain. The trigger and scope select options are supplied by the
// caller — templates ship the vocabulary that matches their domain.
func conventionsCollection(sortOrder int, triggerOptions, scopeOptions []string) DefaultCollection {
	return DefaultCollection{
		Name:        "Conventions",
		Slug:        "conventions",
		Icon:        "\U0001F4CF",
		Description: "Project rules and conventions that guide agent behavior",
		SortOrder:   sortOrder,
		// SPEC-5 §Collection traits. TWO bootstrap includes: the always-on
		// rules ship as full bodies because the agent must follow them, and
		// every active convention also ships as a body-less index entry so
		// triggered rules are discoverable without their bodies flooding the
		// boot payload. status=active is load-bearing in both — without it,
		// draft conventions reach agents as if they were policy.
		//
		// Defined once in CanonicalTraitsForSlug so the template, the
		// import-time compatibility inference, and the migration backfill
		// cannot drift apart.
		Traits: CanonicalTraitsForSlug("conventions"),
		Schema: models.CollectionSchema{
			Fields: []models.FieldDef{
				{
					Key:              "status",
					Label:            "Status",
					Type:             "select",
					Options:          []string{"active", "draft", "disabled"},
					TerminalOptions:  []string{"disabled"},
					AbandonedOptions: []string{"disabled"},
					Default:          "active",
					Required:         true,
				},
				{
					Key:     "trigger",
					Label:   "When",
					Type:    "select",
					Options: copyStrings(triggerOptions),
				},
				{
					Key:     "scope",
					Label:   "Scope",
					Type:    "select",
					Options: copyStrings(scopeOptions),
				},
				{
					Key:     "priority",
					Label:   "Priority",
					Type:    "select",
					Options: []string{"must", "should", "nice-to-have"},
				},
				{
					Key:   "role",
					Label: "Role",
					Type:  "text",
				},
				// TASK-3119: whether the decision provider checks items
				// against this convention ("Possibly breaks CONVE-N"). On
				// unless set off (an explicit opt-out): ABSENT reads as on,
				// so there is deliberately no default. A default would be
				// written into every new convention, change every exported
				// artifact, and make every activated built-in read as diverged
				// from its seed (TASK-3462).
				{
					Key:     "decision_check",
					Label:   "Convention check",
					Type:    "select",
					Options: []string{"on", "off"},
				},
			},
		},
		Settings: models.CollectionSettings{
			Layout:      "balanced",
			DefaultView: "board",
			ListSortBy:  "trigger",
			ListGroupBy: "trigger",
		},
		IsSystem: true,
	}
}

// PlaybookStartField is shared by new collections and the one-time legacy migration.
func PlaybookStartField() models.FieldDef {
	return models.FieldDef{Key: "start", Label: "Session start", Type: "select", Options: []string{"run", "offer"}}
}

// IsStartSlotField reports whether a declared field is the session start
// select: key start, type select, offering both run and offer. A workspace
// may define a start field of its own; that one is ordinary data.
func IsStartSlotField(f models.FieldDef) bool {
	if f.Key != "start" || f.Type != "select" {
		return false
	}
	var run, offer bool
	for _, o := range f.Options {
		run = run || o == "run"
		offer = offer || o == "offer"
	}
	return run && offer
}

// SchemaHasStartSlot reports whether a collection schema declares the
// session start select. An unreadable schema has none.
func SchemaHasStartSlot(schemaJSON string) bool {
	var schema models.CollectionSchema
	if err := models.UnmarshalItemFieldSchema([]byte(schemaJSON), &schema); err != nil {
		return false
	}
	for _, f := range schema.Fields {
		if f.Key == "start" {
			return IsStartSlotField(f)
		}
	}
	return false
}

// StartWhenOnboarding is the start_when value a start holds under only while
// the workspace needs onboarding (it has no item of its own yet).
const StartWhenOnboarding = "needs_onboarding"

// StartWhenField is the condition a start designation holds under
// (TASK-4926). Empty or absent means always.
func StartWhenField() models.FieldDef {
	return models.FieldDef{Key: "start_when", Label: "Start only while", Type: "select", Options: []string{StartWhenOnboarding}}
}

// IsStartWhenField reports whether a declared field is the start condition
// select: key start_when, type select, offering needs_onboarding. A workspace
// field of the same name with other options is ordinary data.
func IsStartWhenField(f models.FieldDef) bool {
	if f.Key != "start_when" || f.Type != "select" {
		return false
	}
	for _, o := range f.Options {
		if o == StartWhenOnboarding {
			return true
		}
	}
	return false
}

// SchemaHasStartWhen reports whether a collection schema declares the start
// condition select. An unreadable schema has none.
func SchemaHasStartWhen(schemaJSON string) bool {
	var schema models.CollectionSchema
	if err := models.UnmarshalItemFieldSchema([]byte(schemaJSON), &schema); err != nil {
		return false
	}
	for _, f := range schema.Fields {
		if f.Key == "start_when" {
			return IsStartWhenField(f)
		}
	}
	return false
}

// IsStartSlotCollection reports whether a playbook collection declares the
// session start select.
func IsStartSlotCollection(coll *models.Collection) bool {
	if coll == nil {
		return false
	}
	traits, err := models.ParseCollectionTraits(coll.Traits)
	if err != nil || traits.ArtifactKind == nil || traits.ArtifactKind.Kind != "playbook" {
		return false
	}
	return SchemaHasStartSlot(coll.Schema)
}

// playbooksCollection returns a Playbooks collection scoped to the caller's
// domain. Like conventionsCollection, the trigger and scope select options
// are supplied by the caller.
func playbooksCollection(sortOrder int, triggerOptions, scopeOptions []string) DefaultCollection {
	return DefaultCollection{
		Name:        "Playbooks",
		Slug:        "playbooks",
		Icon:        "\U0001F4D8",
		Description: "Multi-step workflows that agents follow for specific actions",
		SortOrder:   sortOrder,
		// SPEC-5 §Collection traits. ONE metadata include with NO filter:
		// draft and deprecated playbooks are listed deliberately, so an agent
		// can see that a half-written playbook exists. The run gate refuses
		// non-active ones separately (BUG-2020) — listing is not permission.
		// invocation_field marks this collection as routing by invocation
		// slug; v1 constrains the value to the literal field name that the
		// partial unique indexes guard. Single definition, see above.
		Traits: CanonicalTraitsForSlug("playbooks"),
		Schema: models.CollectionSchema{
			Fields: []models.FieldDef{
				{
					Key:              "status",
					Label:            "Status",
					Type:             "select",
					Options:          []string{"active", "draft", "deprecated"},
					TerminalOptions:  []string{"deprecated"},
					AbandonedOptions: []string{"deprecated"},
					Default:          "draft",
					Required:         true,
				},
				{
					Key:     "trigger",
					Label:   "When",
					Type:    "select",
					Options: copyStrings(triggerOptions),
				},
				{
					Key:     "scope",
					Label:   "Scope",
					Type:    "select",
					Options: copyStrings(scopeOptions),
				},
				{
					// invocation_slug enables /pad <slug> direct invocation.
					// Nullable — playbooks meant only for trigger-based auto-load
					// (e.g. a release checklist with trigger=on-release) don't
					// need a slug. Kebab-case is enforced so /pad's first-token
					// routing rule is unambiguous (a slug can't collide with
					// natural-language verbs like "let's" or "show").
					Key:         "invocation_slug",
					Label:       "Invocation slug",
					Type:        "text",
					Pattern:     PlaybookInvocationSlugPattern,
					UniqueScope: "workspace_collection",
				},
				{
					// arguments declares the playbook's argument contract as a
					// JSON array of {name, type, required, default, description}
					// entries. Mirrors the playbook body's ## Arguments section;
					// this field is the queryable form. Types: ref, string, flag,
					// enum, number.
					Key:   "arguments",
					Label: "Arguments",
					Type:  "json",
				},
				PlaybookStartField(),
				StartWhenField(),
			},
		},
		Settings: models.CollectionSettings{
			Layout:      "content-primary",
			DefaultView: "board",
			ListSortBy:  "updated_at",
			ListGroupBy: "trigger",
		},
		IsSystem: true,
	}
}

// templates holds all registered workspace templates.
var templates = mustLoadTemplates()

// GetTemplate returns the workspace template with the given name, or nil if
// no template with that name exists.
func GetTemplate(name string) *WorkspaceTemplate {
	for i := range templates {
		if templates[i].Name == name {
			return &templates[i]
		}
	}
	return nil
}

// ListTemplates returns all workspace templates that should be shown in
// pickers. Templates flagged Hidden are excluded.
func ListTemplates() []WorkspaceTemplate {
	result := make([]WorkspaceTemplate, 0, len(templates))
	for _, t := range templates {
		if t.Hidden {
			continue
		}
		result = append(result, t)
	}
	return result
}

// ListAllTemplates returns every registered template, including ones flagged
// Hidden. Intended for internal tooling (e.g. tests, demo seeding) that needs
// to see the full set.
func ListAllTemplates() []WorkspaceTemplate {
	result := make([]WorkspaceTemplate, len(templates))
	copy(result, templates)
	return result
}
