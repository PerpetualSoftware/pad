package collections

import (
	"encoding/json"
	"fmt"
)

// Ship is also a library entry. Load its body seed independently before the
// template loader resolves library references, avoiding an initialization cycle.
var shipTemplateSeed = mustLoadShipSeed()
var shipLibraryPlaybook = mustShipLibraryPlaybook()

func mustLoadShipSeed() SeedPlaybook {
	m, err := readTemplateManifest(templateFS, "startup")
	if err != nil {
		panic(fmt.Sprintf("workspace templates: ship: %v", err))
	}
	for _, raw := range m.Playbooks {
		var keys map[string]json.RawMessage
		if err := decodeManifestJSON(raw, &keys); err != nil {
			panic(fmt.Sprintf("workspace templates: ship: %v", err))
		}
		var key string
		if err := json.Unmarshal(keys["key"], &key); err != nil || key != "playbook/ship" {
			continue
		}
		seed, err := loadManifestBodySeed(templateFS, raw)
		if err != nil {
			panic(fmt.Sprintf("workspace templates: ship: %v", err))
		}
		return seed
	}
	panic("workspace templates: missing ship body seed")
}

func mustShipLibraryPlaybook() LibraryPlaybook {
	var fields struct {
		Trigger        string           `json:"trigger"`
		Scope          string           `json:"scope"`
		InvocationSlug string           `json:"invocation_slug"`
		Arguments      []map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(shipTemplateSeed.Fields), &fields); err != nil {
		panic(fmt.Sprintf("workspace templates: ship fields: %v", err))
	}
	// Library callers historically receive enum choices as []string.
	for _, argument := range fields.Arguments {
		if choices, ok := argument["enum"].([]any); ok {
			values := make([]string, len(choices))
			for i, choice := range choices {
				value, ok := choice.(string)
				if !ok {
					panic("workspace templates: ship enum choice must be a string")
				}
				values[i] = value
			}
			argument["enum"] = values
		}
	}
	return LibraryPlaybook{
		Key: shipTemplateSeed.Key, Title: shipTemplateSeed.Title, Content: shipTemplateSeed.Content,
		Category: "agent-workflows", Trigger: fields.Trigger, Scope: fields.Scope,
		InvocationSlug: fields.InvocationSlug, Arguments: fields.Arguments,
	}
}

// ShipPlaybook returns the seeded ship playbook for the startup template.
func ShipPlaybook() SeedPlaybook { return shipTemplateSeed }

// SpecPlaybook returns the seeded spec-drafting playbook.
func SpecPlaybook() SeedPlaybook { return templatePlaybook("spec", "spec/playbook/spec") }

// VerifyPlaybook returns the seeded spec-verification playbook.
func VerifyPlaybook() SeedPlaybook { return templatePlaybook("spec", "spec/playbook/verify") }

// ExtractSpecsPlaybook returns the seeded spec-recovery playbook.
func ExtractSpecsPlaybook() SeedPlaybook {
	return templatePlaybook("spec", "spec/playbook/extract-specs")
}

func templatePlaybook(name, key string) SeedPlaybook {
	for _, playbook := range GetTemplate(name).Playbooks {
		if playbook.Key == key {
			return playbook
		}
	}
	panic(fmt.Sprintf("workspace templates: %q missing playbook %q", name, key))
}
