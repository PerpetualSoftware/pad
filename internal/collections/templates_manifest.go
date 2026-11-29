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
	for i, raw := range m.Collections {
		collections, err := loadManifestCollection(raw)
		if err != nil {
			return t, fmt.Errorf("collections[%d]: %w", i, err)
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
		t.SeedItems = append(t.SeedItems, SeedItem{CollectionSlug: item.Collection, Title: item.Title, Content: body, Fields: fields})
	}
	return t, nil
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
			FromLibrary string `json:"from_library"`
		}
		if err := decodeManifestJSON(raw, &ref); err != nil {
			return SeedPlaybook{}, fmt.Errorf("from_library seed: %w", err)
		}
		if convention {
			entry := GetLibraryConvention(ref.FromLibrary)
			if entry == nil {
				return SeedPlaybook{}, fmt.Errorf("unknown library convention %q", ref.FromLibrary)
			}
			return SeedPlaybook(seedConventionFromLibrary(*entry)), nil
		}
		entry := GetLibraryPlaybook(ref.FromLibrary)
		if entry == nil {
			return SeedPlaybook{}, fmt.Errorf("unknown library playbook %q", ref.FromLibrary)
		}
		return seedPlaybookFromLibrary(*entry), nil
	}
	return loadManifestBodySeed(fsys, raw)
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
