package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// commandWords splits a compose command, written as a string or as a list,
// into words.
func commandWords(t *testing.T, command any) []string {
	t.Helper()
	switch c := command.(type) {
	case string:
		return strings.Fields(c)
	case []any:
		var words []string
		for _, arg := range c {
			words = append(words, strings.Fields(fmt.Sprint(arg))...)
		}
		return words
	default:
		t.Fatalf("redis command is %T, want a string or a list", command)
		return nil
	}
}

// Pad's Redis holds live session presence and event counters, so an evicting
// policy hides sessions that are still connected (BUG-3725).
func TestBUG3725_ComposeRedisDoesNotEvict(t *testing.T) {
	for _, name := range []string{"docker-compose.yml", "docker-compose.prod.yml"} {
		t.Run(name, func(t *testing.T) {
			redis, ok := parseComposeFile(t, filepath.Join("..", "..", name)).Services["redis"]
			if !ok {
				t.Fatalf("%s has no services.redis", name)
			}
			words := commandWords(t, redis.Command)
			found := false
			for i, word := range words {
				if word != "--maxmemory-policy" {
					continue
				}
				found = true
				if i+1 == len(words) || words[i+1] != "noeviction" {
					t.Errorf("%s redis command does not set --maxmemory-policy noeviction: %q", name, words)
				}
			}
			if !found {
				t.Errorf("%s redis command has no --maxmemory-policy: %q", name, words)
			}
		})
	}
}

// runtimePackages returns the sorted packages that `apk add` installs in the
// last stage of a Dockerfile.
func runtimePackages(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	text := strings.ReplaceAll(string(data), "\\\n", " ")
	var packages []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "FROM ") {
			packages = nil // a new stage starts from its own image
			continue
		}
		args, ok := strings.CutPrefix(line, "RUN apk add ")
		if !ok {
			continue
		}
		for _, arg := range strings.Fields(args) {
			if !strings.HasPrefix(arg, "-") {
				packages = append(packages, arg)
			}
		}
	}
	if len(packages) == 0 {
		t.Fatalf("%s: no `RUN apk add <packages>` line found in the runtime stage", name)
	}
	slices.Sort(packages)
	return packages
}

// `pad db backup` and `pad db restore` run pg_dump and psql, and pg_dump
// refuses a server newer than itself, so both images carry the client of the
// bundled server's major version (BUG-3720).
func TestBUG3720_RuntimeImagesCarryMatchingPostgresClient(t *testing.T) {
	local := runtimePackages(t, "Dockerfile")
	released := runtimePackages(t, "Dockerfile.goreleaser")
	if !slices.Equal(local, released) {
		t.Errorf("runtime packages differ:\nDockerfile            %v\nDockerfile.goreleaser %v", local, released)
	}

	image := parseComposeFile(t, filepath.Join("..", "..", "docker-compose.yml")).Services["postgres"].Image
	m := regexp.MustCompile(`^postgres:(\d+)`).FindStringSubmatch(image)
	if m == nil {
		t.Fatalf("docker-compose.yml postgres image %q names no major version", image)
	}
	client := "postgresql" + m[1] + "-client"
	if !slices.Contains(local, client) {
		t.Errorf("Dockerfile does not install %s, the client for %s: %v", client, image, local)
	}
	if !slices.Contains(released, client) {
		t.Errorf("Dockerfile.goreleaser does not install %s, the client for %s: %v", client, image, released)
	}
}
