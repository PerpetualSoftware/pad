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

// softwareStarterConventionTitles names the library conventions that ship in
// the software templates' starter pack. This is a deliberately small, safe
// subset — the full library remains available for interactive activation
// during onboarding.
var softwareStarterConventionTitles = []string{
	"Conventional commit format",
	"Never push directly to main",
	"Run tests before completing tasks",
	"Review your own changes before PR",
}

// softwareStarterPlaybookTitles names the library playbooks that ship in the
// software templates' starter pack.
//
// PLAN-1397's invokable-first overhaul (TASK-1403) retired the
// pre-PLAN-1377 trigger-only entries ("Implementation Workflow",
// "Code Review Process", etc.) from the library. The replacements are
// the invokable workflow trio. `startup` separately prepends `ship`
// (templates.go:~440), so we list `plan` and `decompose` here — every
// software workspace gets the three together without duplicating the
// `ship` seed for startup specifically.
var softwareStarterPlaybookTitles = []string{
	"Plan a new initiative",
	"Decompose a plan into tasks",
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
// Fields JSON only when set, mirroring ShipPlaybook()'s shape
// (templates_startup_ship.go::ShipPlaybook). Library entries that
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
// software workspaces. Titles are pulled from ConventionLibrary so the text
// stays in sync with the library automatically.
func SoftwareStarterConventions() []SeedConvention {
	out := make([]SeedConvention, 0, len(softwareStarterConventionTitles))
	for _, title := range softwareStarterConventionTitles {
		if c := GetLibraryConvention(title); c != nil {
			out = append(out, seedConventionFromLibrary(*c))
		}
	}
	return out
}

// SoftwareStarterPlaybooks returns the curated playbook seed pack for software
// workspaces.
func SoftwareStarterPlaybooks() []SeedPlaybook {
	out := make([]SeedPlaybook, 0, len(softwareStarterPlaybookTitles))
	for _, title := range softwareStarterPlaybookTitles {
		if p := GetLibraryPlaybook(title); p != nil {
			out = append(out, seedPlaybookFromLibrary(*p))
		}
	}
	return out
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
var templates = []WorkspaceTemplate{
	{
		Name:        "startup",
		Category:    CategorySoftware,
		Description: "Tasks, Ideas, Plans, Docs, Conventions, Playbooks",
		Icon:        "\U0001F680", // 🚀
		Collections: Defaults(),
		// PLAN-1496 / TASK-1501: the IDEA-1/PLAN-2/TASK-3/DOC-4
		// first-person-future-self seed-item pattern retired in favor
		// of the /pad onboard playbook (TASK-1499 + TASK-1500). The
		// onboard playbook is auto-seeded into every workspace and
		// drives the interview the seed items used to suggest.
		Conventions: SoftwareStarterConventions(),
		// Startup ships the generic ship playbook on top of the shared
		// software starter pack (Implementation Workflow, Code Review
		// Process). It's the headline example of PLAN-1377's invocation
		// model: a real, /pad-invocable procedure rather than a passive
		// checklist. See ShipPlaybook for the de-personalization details.
		Playbooks: append([]SeedPlaybook{ShipPlaybook()}, SoftwareStarterPlaybooks()...),
	},
	{
		Name:        "scrum",
		Category:    CategorySoftware,
		Description: "Backlog, Sprints, Bugs, Docs, Conventions, Playbooks",
		Icon:        "\U0001F3C3", // 🏃
		Collections: []DefaultCollection{
			{
				Name:        "Backlog",
				Slug:        "backlog",
				Prefix:      "BACK", // explicit so DerivePrefix doesn't yield "BACKL"
				Icon:        "\U0001F4CB",
				Description: "Product backlog items for sprint planning",
				SortOrder:   0,
				Schema: models.CollectionSchema{
					Fields: []models.FieldDef{
						{
							Key:             "status",
							Label:           "Status",
							Type:            "select",
							Options:         []string{"new", "ready", "in_sprint", "done"},
							TerminalOptions: []string{"done"},
							Default:         "new",
							Required:        true,
						},
						{
							Key:     "priority",
							Label:   "Priority",
							Type:    "select",
							Options: []string{"low", "medium", "high", "critical"},
							Default: "medium",
						},
						{
							Key:   "points",
							Label: "Points",
							Type:  "number",
						},
						{
							Key:   "sprint",
							Label: "Sprint",
							Type:  "text",
						},
					},
				},
				Settings: models.CollectionSettings{
					Layout:       "fields-primary",
					DefaultView:  "board",
					BoardGroupBy: "status",
					ListSortBy:   "priority",
				},
			},
			{
				Name:        "Sprints",
				Slug:        "sprints",
				Prefix:      "SPRINT", // explicit so DerivePrefix doesn't yield "SPRIN"
				Icon:        "\U0001F3C3",
				Description: "Sprint cycles with goals and timelines",
				SortOrder:   1,
				Schema: models.CollectionSchema{
					Fields: []models.FieldDef{
						{
							Key:             "status",
							Label:           "Status",
							Type:            "select",
							Options:         []string{"planning", "active", "completed"},
							TerminalOptions: []string{"completed"},
							Default:         "planning",
							Required:        true,
						},
						{
							Key:   "start_date",
							Label: "Start Date",
							Type:  "date",
						},
						{
							Key:   "end_date",
							Label: "End Date",
							Type:  "date",
						},
						{
							Key:   "goal",
							Label: "Goal",
							Type:  "text",
						},
					},
				},
				Settings: models.CollectionSettings{
					Layout:       "balanced",
					DefaultView:  "board",
					BoardGroupBy: "status",
					ListSortBy:   "start_date",
				},
			},
			{
				Name:        "Bugs",
				Slug:        "bugs",
				Icon:        "\U0001F41B",
				Description: "Track and triage bugs and defects",
				SortOrder:   2,
				Schema: models.CollectionSchema{
					Fields: []models.FieldDef{
						{
							Key:              "status",
							Label:            "Status",
							Type:             "select",
							Options:          []string{"new", "triaged", "fixing", "resolved", "wontfix"},
							TerminalOptions:  []string{"resolved", "wontfix"},
							AbandonedOptions: []string{"wontfix"},
							Default:          "new",
							Required:         true,
						},
						{
							Key:     "severity",
							Label:   "Severity",
							Type:    "select",
							Options: []string{"low", "medium", "high", "critical"},
							Default: "medium",
						},
						{
							Key:   "component",
							Label: "Component",
							Type:  "text",
						},
					},
				},
				Settings: models.CollectionSettings{
					Layout:       "fields-primary",
					DefaultView:  "board",
					BoardGroupBy: "status",
					ListSortBy:   "severity",
				},
			},
			docsCollection(3),
			conventionsCollection(4, SoftwareConventionTriggers, SoftwareConventionScopes),
			playbooksCollection(5, SoftwarePlaybookTriggers, SoftwarePlaybookScopes),
		},
		// PLAN-1496 / TASK-1501: scrum's BACK-1/SPRINT-2/BUG-3/DOC-4
		// onboarding seeds retired in favor of /pad onboard.
		Conventions: SoftwareStarterConventions(),
		Playbooks:   SoftwareStarterPlaybooks(),
	},
	{
		Name:        "product",
		Category:    CategorySoftware,
		Description: "Features, Feedback, Roadmap Items, Docs, Conventions, Playbooks",
		Icon:        "\U0001F4E6", // 📦
		Collections: []DefaultCollection{
			{
				Name:        "Features",
				Slug:        "features",
				Prefix:      "FEAT", // explicit so DerivePrefix doesn't yield "FEATU"
				Icon:        "\u2728",
				Description: "Track feature development from proposal to launch",
				SortOrder:   0,
				Schema: models.CollectionSchema{
					Fields: []models.FieldDef{
						{
							Key:             "status",
							Label:           "Status",
							Type:            "select",
							Options:         []string{"proposed", "researching", "planned", "building", "shipped"},
							TerminalOptions: []string{"shipped"},
							Default:         "proposed",
							Required:        true,
						},
						{
							Key:     "priority",
							Label:   "Priority",
							Type:    "select",
							Options: []string{"low", "medium", "high", "critical"},
							Default: "medium",
						},
						{
							Key:   "owner",
							Label: "Owner",
							Type:  "text",
						},
					},
				},
				Settings: models.CollectionSettings{
					Layout:       "fields-primary",
					DefaultView:  "board",
					BoardGroupBy: "status",
					ListSortBy:   "priority",
				},
			},
			{
				Name:        "Feedback",
				Slug:        "feedback",
				Prefix:      "FB", // explicit so DerivePrefix doesn't yield "FEEDB". Same prefix as hiring's Feedback collection — fine since templates never coexist in a single workspace.
				Icon:        "\U0001F4AC",
				Description: "Collect and prioritize user feedback",
				SortOrder:   1,
				Schema: models.CollectionSchema{
					Fields: []models.FieldDef{
						{
							Key:             "status",
							Label:           "Status",
							Type:            "select",
							Options:         []string{"new", "reviewed", "planned", "shipped"},
							TerminalOptions: []string{"shipped"},
							Default:         "new",
							Required:        true,
						},
						{
							Key:   "source",
							Label: "Source",
							Type:  "text",
						},
						{
							Key:   "customer",
							Label: "Customer",
							Type:  "text",
						},
						{
							Key:     "impact",
							Label:   "Impact",
							Type:    "select",
							Options: []string{"low", "medium", "high"},
							Default: "medium",
						},
					},
				},
				Settings: models.CollectionSettings{
					Layout:      "balanced",
					DefaultView: "board",
					ListSortBy:  "created_at",
					ListGroupBy: "status",
				},
			},
			{
				Name:        "Roadmap Items",
				Slug:        "roadmap-items",
				Prefix:      "ROAD", // explicit so DerivePrefix doesn't yield the multi-word "RI" initials
				Icon:        "\U0001F5FA\uFE0F",
				Description: "Plan and communicate product direction",
				SortOrder:   2,
				Schema: models.CollectionSchema{
					Fields: []models.FieldDef{
						{
							Key:             "status",
							Label:           "Status",
							Type:            "select",
							Options:         []string{"planned", "in_progress", "completed"},
							TerminalOptions: []string{"completed"},
							Default:         "planned",
							Required:        true,
						},
						{
							Key:   "quarter",
							Label: "Quarter",
							Type:  "text",
						},
						{
							Key:   "team",
							Label: "Team",
							Type:  "text",
						},
					},
				},
				Settings: models.CollectionSettings{
					Layout:       "balanced",
					DefaultView:  "board",
					BoardGroupBy: "status",
					ListSortBy:   "quarter",
				},
			},
			docsCollection(3),
			conventionsCollection(4, SoftwareConventionTriggers, SoftwareConventionScopes),
			playbooksCollection(5, SoftwarePlaybookTriggers, SoftwarePlaybookScopes),
		},
		// PLAN-1496 / TASK-1501: product's FEAT-1/FB-2/ROAD-3/DOC-4
		// onboarding seeds retired in favor of /pad onboard.
		Conventions: SoftwareStarterConventions(),
		Playbooks:   SoftwareStarterPlaybooks(),
	},
	hiringTemplate(),
	interviewingTemplate(),
	specTemplate(),
	{
		// blank — minimal entry-point for the /pad onboard playbook
		// flow (PLAN-1496 / TASK-1498; originally IDEA-1479).
		//
		// Ships only the two SYSTEM collections (Conventions,
		// Playbooks) — infrastructure the rest of the pipeline
		// assumes exists (bootstrap surfaces them, the convention
		// loader queries them, the onboard playbook itself lives in
		// `playbooks`). No user-facing collections, no seeded
		// conventions, no seeded playbooks, no sample items.
		//
		// Trigger / scope vocabularies are deliberately minimal
		// (`always`+`manual`, `all`) so the seed doesn't leak a
		// domain. The /pad onboard playbook calls `pad collection
		// update` (TASK-1510) during its interview to broaden the
		// vocabulary to whatever the workspace's actual domain
		// needs — software gets `on-commit` / `on-implement`,
		// hiring gets `on-candidate-advance`, etc.
		Name:        "blank",
		Category:    CategoryCustom,
		Description: "Empty workspace — run /pad onboard to build it out",
		Icon:        "✨", // ✨
		Collections: []DefaultCollection{
			conventionsCollection(0, BlankConventionTriggers, BlankConventionScopes),
			playbooksCollection(1, BlankPlaybookTriggers, BlankPlaybookScopes),
		},
		// No SeedItems, no Conventions, no Playbooks, no OnboardingPrimaryRef —
		// system rails only. Users build the rest via `pad collection create`.
	},
	{
		Name:        "demo",
		Category:    CategorySoftware,
		Description: "Fully populated workspace — see every feature in 30 seconds",
		Icon:        "\U0001F3AC", // 🎬
		Hidden:      true,         // Excluded from the picker; still buildable via explicit --template demo
		Collections: Defaults(),
		SeedItems:   demoSeedItems(),
	},
	familySharedTemplate(),
	familyPersonalTemplate(),
}

func demoSeedItems() []SeedItem {
	return []SeedItem{
		// Plan
		{
			CollectionSlug: "plans",
			Title:          "MVP Launch",
			Content: `# MVP Launch

Ship the core product with enough polish for early adopters.

## Goals
- Core CRUD working end-to-end (CLI + web UI)
- Clean onboarding experience
- Agent integration via /pad skill
- Public repo with README and install instructions

## Success Criteria
- A new user can install, init, and create their first task in under 2 minutes
- The /pad skill works reliably for common workflows
`,
			Fields: `{"status":"active","start_date":"2026-03-01"}`,
		},

		// Tasks — various statuses to make the board look alive
		{
			CollectionSlug: "tasks",
			Title:          "Set up CI/CD pipeline",
			Content:        "GitHub Actions for test, build, and release automation. GoReleaser for cross-platform binaries.",
			Fields:         `{"status":"done","priority":"high","effort":"m"}`,
		},
		{
			CollectionSlug: "tasks",
			Title:          "Design the landing page",
			Content:        "Hero section, feature highlights, install instructions, and a demo GIF. Keep it clean and developer-focused.",
			Fields:         `{"status":"in-progress","priority":"high","effort":"m"}`,
		},
		{
			CollectionSlug: "tasks",
			Title:          "Add Homebrew formula",
			Content:        "Create a homebrew-tap repo so users can `brew install pad`. GoReleaser can auto-generate the formula.",
			Fields:         `{"status":"done","priority":"medium","effort":"s"}`,
		},
		{
			CollectionSlug: "tasks",
			Title:          "Write API documentation",
			Content: `Document all REST API endpoints with request/response examples.

## Endpoints to cover
- Workspaces CRUD
- Collections CRUD
- Items CRUD (create, list, show, update, delete)
- Search
- Dashboard & next
- SSE events`,
			Fields: `{"status":"open","priority":"medium","effort":"l"}`,
		},
		{
			CollectionSlug: "tasks",
			Title:          "Add dark/light theme toggle",
			Content:        "The web UI is dark-only right now. Add a toggle in the header that respects system preference and saves to localStorage.",
			Fields:         `{"status":"open","priority":"low","effort":"s"}`,
		},
		{
			CollectionSlug: "tasks",
			Title:          "Fix search ranking for short queries",
			Content:        "Single-word searches like \"auth\" return too many low-relevance results. Investigate FTS5 ranking options and boost title matches.",
			Fields:         `{"status":"open","priority":"medium","effort":"m"}`,
		},

		// Ideas
		{
			CollectionSlug: "ideas",
			Title:          "Real-time collaboration",
			Content:        "WebSocket-based presence and conflict resolution for multi-user editing. Would need auth first. Could use CRDTs or OT.",
			Fields:         `{"status":"new","impact":"high","category":"infrastructure"}`,
		},
		{
			CollectionSlug: "ideas",
			Title:          "Keyboard shortcuts cheat sheet",
			Content:        "A `?` hotkey that shows all available keyboard shortcuts in a modal. Common in developer tools (GitHub, Linear, etc.).",
			Fields:         `{"status":"exploring","impact":"medium","category":"ux"}`,
		},

		// Doc with wiki-links
		{
			CollectionSlug: "docs",
			Title:          "Architecture Overview",
			Content: `# Architecture Overview

Pad is a single Go binary with an embedded SvelteKit web UI and SQLite storage.

## Components

- **CLI** — Cobra commands that talk to the API via HTTP
- **REST API** — chi router serving JSON endpoints at /api/v1/
- **Web UI** — SvelteKit 2 + Svelte 5, compiled to static files and embedded via go:embed
- **Store** — SQLite with FTS5 for full-text search, automatic migrations
- **Agent Skill** — /pad skill for Claude Code, Cursor, Copilot, and more — uses the CLI under the hood

## Key Design Decisions

1. **Single binary** — no external dependencies, easy to install and distribute
2. **SQLite** — no database server to manage, data lives in a single file
3. **Embedded web UI** — no separate frontend deployment, the binary serves everything
4. **Local-first** — your data stays on your machine, no accounts needed

## Related

See [[MVP Launch]] for the current plan and [[Write API documentation]] for the API docs effort.
`,
			Fields: `{"status":"published","category":"architecture"}`,
		},

		// Convention
		{
			CollectionSlug: "conventions",
			Title:          "Run tests before completing tasks",
			Content:        "Always run `make test` and verify tests pass before marking a task as done. If tests fail, fix them before completing the task.",
			Fields:         `{"status":"active","trigger":"on-task-complete","scope":"all","priority":"must"}`,
		},
		{
			CollectionSlug: "conventions",
			Title:          "Use conventional commit format",
			Content:        "Commit messages must follow the conventional commits format: type(scope): description. Types: feat, fix, docs, refactor, test, chore.",
			Fields:         `{"status":"active","trigger":"on-commit","scope":"all","priority":"should"}`,
		},

		// Playbook
		{
			CollectionSlug: "playbooks",
			Title:          "Implementation Workflow",
			Content: `1. Read the task description and any linked items
2. Create a feature branch from main
3. Implement the change in small, focused commits
4. Run tests: ` + "`make test`" + `
5. Run the build: ` + "`make build`" + `
6. Self-review the diff before creating a PR
7. Update the task status to done`,
			Fields: `{"status":"active","trigger":"on-implement","scope":"all"}`,
		},
	}
}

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
