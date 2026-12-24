package buildtools

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v4"
)

// TASK-2036: a release publishes a .deb and an .rpm built by GoReleaser, and
// release.yml attests what it built by file pattern. The two lists live in
// different files, so these tests tie them together.

type nfpmPackage struct {
	PackageName      string   `yaml:"package_name"`
	FileNameTemplate string   `yaml:"file_name_template"`
	Formats          []string `yaml:"formats"`
	Bindir           string   `yaml:"bindir"`
}

func readRepoYAML(t *testing.T, out any, elem ...string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, elem...)...))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: %v", path.Join(elem...), err)
	}
}

// releasePackages returns the one nfpms entry in .goreleaser.yaml.
func releasePackages(t *testing.T) nfpmPackage {
	t.Helper()
	var cfg struct {
		NFPMs []nfpmPackage `yaml:"nfpms"`
	}
	readRepoYAML(t, &cfg, ".goreleaser.yaml")
	if len(cfg.NFPMs) != 1 {
		t.Fatalf(".goreleaser.yaml has %d nfpms entries, want 1", len(cfg.NFPMs))
	}
	return cfg.NFPMs[0]
}

func TestGoReleaser_BuildsDebAndRPM(t *testing.T) {
	pkg := releasePackages(t)

	formats := slices.Sorted(slices.Values(pkg.Formats))
	if want := []string{"deb", "rpm"}; !slices.Equal(formats, want) {
		t.Errorf("nfpms formats = %v, want %v", formats, want)
	}
	if pkg.PackageName != "pad" {
		t.Errorf("nfpms package_name = %q, want %q", pkg.PackageName, "pad")
	}
	if pkg.Bindir != "/usr/bin" {
		t.Errorf("nfpms bindir = %q, want %q", pkg.Bindir, "/usr/bin")
	}
}

func TestReleaseWorkflow_AttestsEveryPackageFormat(t *testing.T) {
	pkg := releasePackages(t)

	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
				With struct {
					SubjectPath string `yaml:"subject-path"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	readRepoYAML(t, &wf, ".github", "workflows", "release.yml")

	var patterns []string
	for _, step := range wf.Jobs["release"].Steps {
		if !strings.HasPrefix(step.Uses, "actions/attest-build-provenance@") {
			continue
		}
		// The action accepts a comma- or newline-separated list.
		for _, p := range strings.FieldsFunc(step.With.SubjectPath, func(r rune) bool { return r == ',' || r == '\n' }) {
			patterns = append(patterns, strings.TrimSpace(p))
		}
	}
	if len(patterns) == 0 {
		t.Fatal("release.yml's release job has no actions/attest-build-provenance step with a subject-path")
	}

	name := strings.NewReplacer(
		"{{ .Version }}", "1.2.3",
		"{{ .Os }}", "linux",
		"{{ .Arch }}", "amd64",
	).Replace(pkg.FileNameTemplate)
	if name == "" || strings.Contains(name, "{{") {
		t.Fatalf("cannot render nfpms file_name_template %q", pkg.FileNameTemplate)
	}

	if len(pkg.Formats) == 0 {
		t.Fatal("nfpms lists no formats")
	}
	for _, format := range pkg.Formats {
		file := "dist/" + name + "." + format
		matched := slices.ContainsFunc(patterns, func(p string) bool {
			ok, err := path.Match(p, file)
			if err != nil {
				t.Fatalf("subject-path pattern %q: %v", p, err)
			}
			return ok
		})
		if !matched {
			t.Errorf("%s matches no provenance subject-path pattern %q, so it would ship unattested", file, patterns)
		}
	}
}
