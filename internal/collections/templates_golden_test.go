package collections

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestTemplateManifests_MatchGolden(t *testing.T) {
	dir := filepath.Join("testdata", "templates_golden")
	update := os.Getenv("PAD_UPDATE_TEMPLATE_GOLDEN") == "1"
	if update {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, want []byte) {
		t.Helper()
		path := filepath.Join(dir, name)
		if update {
			if err := os.WriteFile(path, want, 0644); err != nil {
				t.Fatal(err)
			}
			return
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
		} else if !bytes.Equal(got, want) {
			t.Errorf("%s differs from template output", path)
		}
	}
	var names, files []string
	for _, tmpl := range ListAllTemplates() {
		names = append(names, tmpl.Name)
		files = append(files, tmpl.Name+".json")
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(tmpl); err != nil {
			t.Fatal(err)
		}
		check(tmpl.Name+".json", buf.Bytes())
	}
	check("order.txt", []byte(strings.Join(names, "\n")+"\n"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var actual []string
	for _, entry := range entries {
		if entry.Name() != "order.txt" {
			actual = append(actual, entry.Name())
		}
	}
	sort.Strings(files)
	if strings.Join(actual, "\n") != strings.Join(files, "\n") {
		t.Errorf("golden file set = %v, want %v", actual, files)
	}
}
