// Workspace template manifests: templates/<name>/template.json, listed in
// templates/index.json. Unknown keys are refused everywhere.
//
//	{
//	  "name", "category", "description", "icon", "hidden",
//	  "collections": [ {"use": builder, ...} | inline collection ],
//	  "conventions": [ {"from_library": title, "fields"?: {"start", "start_when"}} | {"key","title","body","fields"} ],
//	  "playbooks":   [ same as conventions ],
//	  "seed_items":  [ {"key"?, "collection", "title", "body"?, "fields"?} ],
//	  "operating_doc": {"key"?, "title", "body", "fields"?}
//	}
//
// "body" is a path to a markdown file in this tree, read with one trailing
// newline dropped. Builders: defaults, tasks, ideas, docs (sort_order),
// conventions and playbooks (sort_order, triggers, scopes).
//
// TASK-4918, all checked at load time:
//   - A seed key (seed_items[].key, operating_doc.key) matches
//     ^[a-z0-9]+(?:[-/][a-z0-9]+)*$. Keys are unique across every seed of the
//     template, and a keyed seed item's collection is declared by it.
//   - fields.start ("run" or "offer") is allowed only on a playbook, on at most
//     one per template, and only when the template's playbook collection
//     declares the start select (IsStartSlotField).
//   - fields.start_when (TASK-4926, only "needs_onboarding") is allowed only on
//     a playbook that also carries start, and only when the template's
//     playbook collection declares the start_when select (IsStartWhenField).
//   - A body may contain {{ref:<key>}}, naming a seed created before it in seed
//     order (seed items, conventions, playbooks); seeding replaces it with
//     that seed's item ref (RenderRefs). Never in fields, and never naming an
//     inlined operating doc. A seed with a placeholder is not a built-in.
//   - operating_doc becomes the first seed item, in the docs collection, when a
//     docs or defaults builder makes one; otherwise it is inlined as step 1 of
//     the start playbook's body. With neither it is an error.

package collections

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/models"
)

//go:embed templates
var templateFiles embed.FS

var templateFS = mustTemplateFS()

func mustTemplateFS() fs.FS {
	f, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		panic(fmt.Sprintf("workspace templates: %v", err))
	}
	return f
}

type templateManifest struct {
	Name        string             `json:"name"`
	Category    string             `json:"category"`
	Description string             `json:"description"`
	Icon        string             `json:"icon"`
	Hidden      bool               `json:"hidden"`
	Collections []json.RawMessage  `json:"collections"`
	Conventions []json.RawMessage  `json:"conventions"`
	Playbooks   []json.RawMessage  `json:"playbooks"`
	SeedItems   []manifestSeedItem `json:"seed_items"`
	// OperatingDoc is placed at load time (TASK-4918): see placeOperatingDoc.
	OperatingDoc *manifestOperatingDoc `json:"operating_doc"`
}

type manifestOperatingDoc struct {
	Key    string          `json:"key"`
	Title  string          `json:"title"`
	Body   string          `json:"body"`
	Fields json.RawMessage `json:"fields"`
}

type manifestInlineCollection struct {
	Name        string                    `json:"name"`
	Slug        string                    `json:"slug"`
	Prefix      string                    `json:"prefix"`
	Icon        string                    `json:"icon"`
	Description string                    `json:"description"`
	SortOrder   int                       `json:"sort_order"`
	Schema      models.CollectionSchema   `json:"schema"`
	Settings    models.CollectionSettings `json:"settings"`
	Traits      models.CollectionTraits   `json:"traits"`
}

type manifestBodySeed struct {
	Key    string          `json:"key"`
	Title  string          `json:"title"`
	Body   string          `json:"body"`
	Fields json.RawMessage `json:"fields"`
}

type manifestSeedItem struct {
	Key        string          `json:"key"`
	Collection string          `json:"collection"`
	Title      string          `json:"title"`
	Body       *string         `json:"body"`
	Fields     json.RawMessage `json:"fields"`
}

func decodeManifestJSON(data []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected JSON after manifest")
	}
	return nil
}

func readTemplateManifest(fsys fs.FS, name string) (templateManifest, error) {
	var m templateManifest
	data, err := fs.ReadFile(fsys, name+"/template.json")
	if err != nil {
		return m, err
	}
	if err := decodeManifestJSON(data, &m); err != nil {
		return m, err
	}
	if m.Name != name {
		return m, fmt.Errorf("manifest name %q does not match directory %q", m.Name, name)
	}
	return m, nil
}

func mustLoadTemplates() []WorkspaceTemplate {
	templates, err := loadTemplates(templateFS)
	if err != nil {
		panic(fmt.Sprintf("workspace templates: %v", err))
	}
	return templates
}

// loadTemplates accepts a filesystem rooted at the template data directory.
func loadTemplates(fsys fs.FS) ([]WorkspaceTemplate, error) {
	data, err := fs.ReadFile(fsys, "index.json")
	if err != nil {
		return nil, err
	}
	var names []string
	if err := decodeManifestJSON(data, &names); err != nil {
		return nil, fmt.Errorf("index.json: %w", err)
	}
	dirs, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(names))
	for _, name := range names {
		if !fs.ValidPath(name) || name == "." || name == "shared" || strings.ContainsAny(name, "/\\") {
			return nil, fmt.Errorf("invalid template name %q", name)
		}
		if listed[name] {
			return nil, fmt.Errorf("duplicate index name %q", name)
		}
		listed[name] = true
		info, err := fs.Stat(fsys, name)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("index lists missing directory %q", name)
		}
	}
	for _, dir := range dirs {
		if dir.IsDir() && dir.Name() != "shared" && !listed[dir.Name()] {
			return nil, fmt.Errorf("unlisted directory %q", dir.Name())
		}
	}
	out := make([]WorkspaceTemplate, 0, len(names))
	for _, name := range names {
		tmpl, err := loadTemplate(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("template %q: %w", name, err)
		}
		out = append(out, tmpl)
	}
	return out, nil
}

func loadTemplate(fsys fs.FS, name string) (WorkspaceTemplate, error) {
	m, err := readTemplateManifest(fsys, name)
	if err != nil {
		return WorkspaceTemplate{}, err
	}
	t := WorkspaceTemplate{Name: m.Name, Category: m.Category, Description: m.Description, Icon: m.Icon, Hidden: m.Hidden}
	if m.Collections != nil {
		t.Collections = make([]DefaultCollection, 0, len(m.Collections))
	}
	// docsSlug is the docs collection an operating doc goes into. Only the
	// docs and defaults builders make one: there is no docs trait, so an
	// inline collection slugged docs is not recognised as one.
	docsSlug := ""
	for i, raw := range m.Collections {
		collections, err := loadManifestCollection(raw)
		if err != nil {
			return t, fmt.Errorf("collections[%d]: %w", i, err)
		}
		var ref struct {
			Use string `json:"use"`
		}
		if json.Unmarshal(raw, &ref) == nil && (ref.Use == "docs" || ref.Use == "defaults") {
			for _, c := range collections {
				if c.Slug == "docs" && docsSlug == "" {
					docsSlug = c.Slug
				}
			}
		}
		t.Collections = append(t.Collections, collections...)
	}
	if m.Conventions != nil {
		t.Conventions = make([]SeedConvention, 0, len(m.Conventions))
	}
	for i, raw := range m.Conventions {
		seed, err := loadManifestSeed(fsys, raw, true)
		if err != nil {
			return t, fmt.Errorf("conventions[%d]: %w", i, err)
		}
		t.Conventions = append(t.Conventions, SeedConvention(seed))
	}
	if m.Playbooks != nil {
		t.Playbooks = make([]SeedPlaybook, 0, len(m.Playbooks))
	}
	for i, raw := range m.Playbooks {
		seed, err := loadManifestSeed(fsys, raw, false)
		if err != nil {
			return t, fmt.Errorf("playbooks[%d]: %w", i, err)
		}
		t.Playbooks = append(t.Playbooks, seed)
	}
	if m.SeedItems != nil {
		t.SeedItems = make([]SeedItem, 0, len(m.SeedItems))
	}
	for i, item := range m.SeedItems {
		if item.Key != "" && !seedKeyPattern.MatchString(item.Key) {
			return t, fmt.Errorf("seed_items[%d]: invalid key %q", i, item.Key)
		}
		var body string
		if item.Body != nil {
			body, err = readManifestBody(fsys, *item.Body)
			if err != nil {
				return t, fmt.Errorf("seed_items[%d]: %w", i, err)
			}
		}
		fields, err := compactManifestFields(item.Fields)
		if err != nil {
			return t, fmt.Errorf("seed_items[%d]: %w", i, err)
		}
		t.SeedItems = append(t.SeedItems, SeedItem{Key: item.Key, CollectionSlug: item.Collection, Title: item.Title, Content: body, Fields: fields})
	}
	startIdx, err := checkTemplateStart(t)
	if err != nil {
		return t, err
	}
	docInDocs, inlinedKey, err := placeOperatingDoc(fsys, &t, m.OperatingDoc, docsSlug, startIdx)
	if err != nil {
		return t, err
	}
	if err := checkTemplateSeeds(t, docInDocs, inlinedKey); err != nil {
		return t, err
	}
	return t, nil
}

// seedStart returns a seed's fields.start, and whether it has one.
func seedStart(fields string) (any, bool, error) { return seedField(fields, "start") }

// seedField returns one of a seed's fields, and whether it has it.
func seedField(fields, key string) (any, bool, error) {
	if fields == "" {
		return nil, false, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(fields), &m); err != nil {
		return nil, false, err
	}
	v, ok := m[key]
	return v, ok, nil
}

// checkTemplateStart checks the start designations a template's seeds carry
// and returns the index of its start playbook, or -1. start is only allowed
// on a playbook, must be run or offer, at most one playbook may carry it, and
// the template's playbook collection must declare the start select.
// start_when is only allowed on a playbook that carries start, must be
// needs_onboarding, and needs the collection to declare the start_when select.
func checkTemplateStart(t WorkspaceTemplate) (int, error) {
	notPlaybook := func(where, fields string) error {
		for _, key := range []string{"start", "start_when"} {
			if _, has, err := seedField(fields, key); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			} else if has {
				return fmt.Errorf("%s: %s is only allowed on a playbook", where, key)
			}
		}
		return nil
	}
	for i, s := range t.SeedItems {
		if err := notPlaybook(fmt.Sprintf("seed_items[%d]", i), s.Fields); err != nil {
			return -1, err
		}
	}
	for i, c := range t.Conventions {
		if err := notPlaybook(fmt.Sprintf("conventions[%d]", i), c.Fields); err != nil {
			return -1, err
		}
	}
	startIdx, whenIdx := -1, -1
	for i, p := range t.Playbooks {
		v, has, err := seedStart(p.Fields)
		if err != nil {
			return -1, fmt.Errorf("playbooks[%d]: %w", i, err)
		}
		when, hasWhen, err := seedField(p.Fields, "start_when")
		if err != nil {
			return -1, fmt.Errorf("playbooks[%d]: %w", i, err)
		}
		if hasWhen {
			if when != StartWhenOnboarding {
				return -1, fmt.Errorf("playbooks[%d]: start_when must be %q, got %v", i, StartWhenOnboarding, when)
			}
			if !has {
				return -1, fmt.Errorf("playbooks[%d]: start_when needs start", i)
			}
			whenIdx = i
		}
		if !has {
			continue
		}
		if v != "run" && v != "offer" {
			return -1, fmt.Errorf("playbooks[%d]: start must be \"run\" or \"offer\", got %v", i, v)
		}
		if startIdx >= 0 {
			return -1, fmt.Errorf("more than one start playbook (playbooks[%d] and playbooks[%d])", startIdx, i)
		}
		startIdx = i
	}
	if startIdx >= 0 && !templateHasStartSlot(t) {
		return -1, fmt.Errorf("playbooks[%d]: a start playbook needs a playbook collection declaring the start select", startIdx)
	}
	if whenIdx >= 0 && !templateHasStartWhen(t) {
		return -1, fmt.Errorf("playbooks[%d]: start_when needs a playbook collection declaring the start_when select", whenIdx)
	}
	return startIdx, nil
}

// templateHasStartSlot reports whether the template's playbook-kind
// collection declares the session start select.
func templateHasStartSlot(t WorkspaceTemplate) bool {
	for _, c := range t.Collections {
		if c.Traits.ArtifactKind == nil || c.Traits.ArtifactKind.Kind != "playbook" {
			continue
		}
		for _, f := range c.Schema.Fields {
			if IsStartSlotField(f) {
				return true
			}
		}
		return false
	}
	return false
}

// templateHasStartWhen reports whether the template's playbook-kind
// collection declares the start condition select.
func templateHasStartWhen(t WorkspaceTemplate) bool {
	for _, c := range t.Collections {
		if c.Traits.ArtifactKind == nil || c.Traits.ArtifactKind.Kind != "playbook" {
			continue
		}
		for _, f := range c.Schema.Fields {
			if IsStartWhenField(f) {
				return true
			}
		}
		return false
	}
	return false
}

// Headings an operating doc is inlined under when the template has no docs
// collection.
const (
	operatingDocStepOne = "## Step 1: How this workspace works\n\n"
	operatingDocStepTwo = "\n\n## Step 2 onward\n\n"
)

// placeOperatingDoc puts the manifest's operating doc where it lives: first
// among the seed items, in the docs collection, when the template has one;
// otherwise as step 1 of the start playbook's body. It reports which, and
// the key of an inlined doc (no item is made for it, so nothing may refer to
// it).
func placeOperatingDoc(fsys fs.FS, t *WorkspaceTemplate, d *manifestOperatingDoc, docsSlug string, startIdx int) (inDocs bool, inlinedKey string, err error) {
	if d == nil {
		return false, "", nil
	}
	if d.Key != "" && !seedKeyPattern.MatchString(d.Key) {
		return false, "", fmt.Errorf("operating_doc: invalid key %q", d.Key)
	}
	body, err := readManifestBody(fsys, d.Body)
	if err != nil {
		return false, "", fmt.Errorf("operating_doc: %w", err)
	}
	fields, err := compactManifestFields(d.Fields)
	if err != nil {
		return false, "", fmt.Errorf("operating_doc: %w", err)
	}
	if _, has, err := seedStart(fields); err != nil {
		return false, "", fmt.Errorf("operating_doc: %w", err)
	} else if has {
		return false, "", fmt.Errorf("operating_doc: start is only allowed on a playbook")
	}
	if HasRefPlaceholder(fields) {
		return false, "", fmt.Errorf("operating_doc: {{ref:}} placeholder in fields")
	}
	switch {
	case docsSlug != "":
		t.SeedItems = append([]SeedItem{{Key: d.Key, CollectionSlug: docsSlug, Title: d.Title, Content: body, Fields: fields}}, t.SeedItems...)
		return true, "", nil
	case startIdx >= 0:
		pb := &t.Playbooks[startIdx]
		// A library seed keeps the library's key, so a changed body would
		// name a second text under it, and a later library update would
		// replace the body, dropping the doc.
		if isLibraryPlaybookKey(pb.Key) {
			return false, "", fmt.Errorf("operating_doc cannot be inlined into the library playbook %q; give the template a docs collection", pb.Title)
		}
		pb.Content = operatingDocStepOne + body + operatingDocStepTwo + pb.Content
		return false, d.Key, nil
	default:
		return false, "", fmt.Errorf("operating_doc needs a docs collection or a start playbook")
	}
}

// checkTemplateSeeds checks seed keys and {{ref:}} placeholders. Keys are
// unique across every seed, and a keyed seed item's collection is declared by
// the template. A placeholder must name a key seeded BEFORE the body that
// carries it, in seed order (seed items, conventions, playbooks), so its ref
// is known when that body is created; never one in fields, and never an
// inlined operating doc, which becomes no item.
func checkTemplateSeeds(t WorkspaceTemplate, docInDocs bool, inlinedKey string) error {
	type seed struct{ where, key, coll, body, fields string }
	var seeds []seed
	for i, s := range t.SeedItems {
		where := fmt.Sprintf("seed_items[%d]", i)
		if docInDocs {
			where = fmt.Sprintf("seed_items[%d]", i-1)
			if i == 0 {
				where = "operating_doc"
			}
		}
		seeds = append(seeds, seed{where, s.Key, s.CollectionSlug, s.Content, s.Fields})
	}
	for i, c := range t.Conventions {
		seeds = append(seeds, seed{fmt.Sprintf("conventions[%d]", i), c.Key, "", c.Content, c.Fields})
	}
	for i, p := range t.Playbooks {
		seeds = append(seeds, seed{fmt.Sprintf("playbooks[%d]", i), p.Key, "", p.Content, p.Fields})
	}
	declared := map[string]bool{}
	for _, c := range t.Collections {
		declared[c.Slug] = true
	}
	pos := map[string]int{}
	if inlinedKey != "" {
		pos[inlinedKey] = -1
	}
	for i, s := range seeds {
		if s.key == "" {
			continue
		}
		if _, dup := pos[s.key]; dup {
			return fmt.Errorf("%s: duplicate seed key %q", s.where, s.key)
		}
		pos[s.key] = i
		if strings.HasPrefix(s.where, "seed_items") || s.where == "operating_doc" {
			if !declared[s.coll] {
				return fmt.Errorf("%s: keyed seed item collection %q is not declared", s.where, s.coll)
			}
		}
	}
	for i, s := range seeds {
		if HasRefPlaceholder(s.fields) {
			return fmt.Errorf("%s: {{ref:}} placeholder in fields", s.where)
		}
		keys, err := refPlaceholderKeys(s.body)
		if err != nil {
			return fmt.Errorf("%s: %w", s.where, err)
		}
		for _, k := range keys {
			at, ok := pos[k]
			switch {
			case k == inlinedKey:
				return fmt.Errorf("%s: {{ref:%s}} refers to the operating doc, which is inlined into the start playbook and becomes no item", s.where, k)
			case !ok:
				return fmt.Errorf("%s: unknown seed key %q in {{ref:}}", s.where, k)
			case at >= i:
				return fmt.Errorf("%s: {{ref:%s}} refers to a seed that is not created before it", s.where, k)
			}
		}
	}
	return nil
}

func loadManifestCollection(raw json.RawMessage) ([]DefaultCollection, error) {
	var keys map[string]json.RawMessage
	if err := decodeManifestJSON(raw, &keys); err != nil {
		return nil, err
	}
	if use, ok := keys["use"]; ok {
		var builder string
		if err := decodeManifestJSON(use, &builder); err != nil {
			return nil, err
		}
		switch builder {
		case "defaults":
			var ref struct {
				Use string `json:"use"`
			}
			if err := decodeManifestJSON(raw, &ref); err != nil {
				return nil, err
			}
			return Defaults(), nil
		case "tasks", "ideas", "docs":
			var ref struct {
				Use       string `json:"use"`
				SortOrder *int   `json:"sort_order"`
			}
			if err := decodeManifestJSON(raw, &ref); err != nil {
				return nil, err
			}
			if ref.SortOrder == nil {
				return nil, fmt.Errorf("%s requires sort_order", builder)
			}
			build := map[string]func(int) DefaultCollection{"tasks": tasksCollection, "ideas": ideasCollection, "docs": docsCollection}[builder]
			return []DefaultCollection{build(*ref.SortOrder)}, nil
		case "conventions", "playbooks":
			var ref struct {
				Use       string   `json:"use"`
				SortOrder *int     `json:"sort_order"`
				Triggers  []string `json:"triggers"`
				Scopes    []string `json:"scopes"`
			}
			if err := decodeManifestJSON(raw, &ref); err != nil {
				return nil, err
			}
			if ref.SortOrder == nil {
				return nil, fmt.Errorf("%s requires sort_order", builder)
			}
			if ref.Triggers == nil || ref.Scopes == nil {
				return nil, fmt.Errorf("%s requires triggers and scopes", builder)
			}
			build := conventionsCollection
			if builder == "playbooks" {
				build = playbooksCollection
			}
			return []DefaultCollection{build(*ref.SortOrder, ref.Triggers, ref.Scopes)}, nil
		default:
			return nil, fmt.Errorf("unknown builder %q", builder)
		}
	}
	var c manifestInlineCollection
	if err := decodeManifestJSON(raw, &c); err != nil {
		return nil, err
	}
	return []DefaultCollection{{Name: c.Name, Slug: c.Slug, Prefix: c.Prefix, Icon: c.Icon, Description: c.Description, SortOrder: c.SortOrder, Schema: c.Schema, Settings: c.Settings, Traits: c.Traits}}, nil
}

func loadManifestSeed(fsys fs.FS, raw json.RawMessage, convention bool) (SeedPlaybook, error) {
	var keys map[string]json.RawMessage
	if err := decodeManifestJSON(raw, &keys); err != nil {
		return SeedPlaybook{}, err
	}
	_, body := keys["body"]
	_, library := keys["from_library"]
	if body == library {
		return SeedPlaybook{}, fmt.Errorf("seed requires exactly one of body and from_library")
	}
	if library {
		var ref struct {
			FromLibrary string          `json:"from_library"`
			Fields      json.RawMessage `json:"fields"`
		}
		if err := decodeManifestJSON(raw, &ref); err != nil {
			return SeedPlaybook{}, fmt.Errorf("from_library seed: %w", err)
		}
		var seed SeedPlaybook
		if convention {
			entry := GetLibraryConvention(ref.FromLibrary)
			if entry == nil {
				return SeedPlaybook{}, fmt.Errorf("unknown library convention %q", ref.FromLibrary)
			}
			seed = SeedPlaybook(seedConventionFromLibrary(*entry))
		} else {
			entry := GetLibraryPlaybook(ref.FromLibrary)
			if entry == nil {
				return SeedPlaybook{}, fmt.Errorf("unknown library playbook %q", ref.FromLibrary)
			}
			seed = seedPlaybookFromLibrary(*entry)
		}
		return overlayLibraryStart(seed, ref.Fields)
	}
	return loadManifestBodySeed(fsys, raw)
}

// overlayLibraryStart applies a from_library seed's fields overlay
// (TASK-4918). It may set start and start_when (TASK-4926) and nothing else:
// both are outside the built-in hash, so the seed stays the library's text
// and keeps its origin, while any other key would make one key name two
// texts. The start checks run on the result with every other seed's.
func overlayLibraryStart(seed SeedPlaybook, raw json.RawMessage) (SeedPlaybook, error) {
	if len(raw) == 0 {
		return seed, nil
	}
	var overlay map[string]json.RawMessage
	if err := decodeManifestJSON(raw, &overlay); err != nil {
		return SeedPlaybook{}, fmt.Errorf("from_library fields: %w", err)
	}
	for k := range overlay {
		if k != "start" && k != "start_when" {
			return SeedPlaybook{}, fmt.Errorf("from_library fields may only set start and start_when, not %q", k)
		}
	}
	fields := map[string]any{}
	if err := models.DecodeJSONKeepingNumbers([]byte(seed.Fields), &fields); err != nil {
		return SeedPlaybook{}, fmt.Errorf("from_library fields: %w", err)
	}
	for _, key := range []string{"start", "start_when"} {
		v, ok := overlay[key]
		if !ok {
			continue
		}
		var value any
		if err := json.Unmarshal(v, &value); err != nil {
			return SeedPlaybook{}, fmt.Errorf("from_library fields: %w", err)
		}
		fields[key] = value
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return SeedPlaybook{}, fmt.Errorf("from_library fields: %w", err)
	}
	seed.Fields = string(encoded)
	return seed, nil
}

func loadManifestBodySeed(fsys fs.FS, raw json.RawMessage) (SeedPlaybook, error) {
	var seed manifestBodySeed
	if err := decodeManifestJSON(raw, &seed); err != nil {
		return SeedPlaybook{}, err
	}
	body, err := readManifestBody(fsys, seed.Body)
	if err != nil {
		return SeedPlaybook{}, err
	}
	fields, err := compactManifestFields(seed.Fields)
	if err != nil {
		return SeedPlaybook{}, err
	}
	return SeedPlaybook{Key: seed.Key, Title: seed.Title, Content: body, Fields: fields}, nil
}

func readManifestBody(fsys fs.FS, path string) (string, error) {
	if !fs.ValidPath(path) || path == "." || strings.Contains(path, "\\") {
		return "", fmt.Errorf("invalid body path %q", path)
	}
	data, err := fs.ReadFile(fsys, path)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(data), "\n"), nil
}

func compactManifestFields(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", err
	}
	return compact.String(), nil
}

// isLibraryPlaybookKey reports whether a playbook seed's key is one the
// playbook library or the onboard seed also ships, which means the seed
// carries the library's text.
func isLibraryPlaybookKey(key string) bool {
	if key == "" {
		return false
	}
	if key == OnboardSeedPlaybook().Key {
		return true
	}
	for _, cat := range PlaybookLibrary() {
		for _, p := range cat.Playbooks {
			if p.Key == key {
				return true
			}
		}
	}
	return false
}
