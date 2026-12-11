package buildtools

import (
	"bufio"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The product text is American English. This guard keeps British spellings
// out of the text a person or an agent reads outside the web UI:
//
//   - string literals in non-test Go files (comments and identifiers are not
//     scanned);
//   - docs/**/*.md and the top-level *.md files except the changelog;
//   - skills/**;
//   - the seeded templates, conventions and playbooks under
//     internal/collections/templates/ (Markdown by line, JSON by string value);
//   - the MCP instruction files internal/mcp/*.md.
//
// web/src is covered by web/src/lib/americanEnglishGuard.test.ts, which reads
// the same word list and allowlist.
//
// The word list is scripts/american-english-words.txt. Matching is whole word
// and case-insensitive. A Go or JSON string that is a single lowercase token
// (for example "cancelled" or "export_cancelled") is a stored value or a code,
// not prose, and is skipped. Anything else that must keep a British form goes
// in scripts/american-english-allow.txt as "<path>:<word or context>  # reason";
// an allowlist entry that no longer matches anything fails the test.

const (
	americanEnglishWordsFile = "scripts/american-english-words.txt"
	americanEnglishAllowFile = "scripts/american-english-allow.txt"
)

var singleLowercaseToken = regexp.MustCompile(`^[a-z0-9_.:-]+$`)

type spellingFinding struct {
	path    string // repo-relative, slash-separated
	line    int    // 0 when unknown
	word    string // as written in the source
	context string // the literal or line it was found in
}

type spellingAllow struct {
	path   string
	token  string
	reason string
	lineNo int
	used   bool
}

func repoRootForSpelling(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root %s has no go.mod: %v", root, err)
	}
	return root
}

func loadBritishWords(t *testing.T, root string) *regexp.Regexp {
	t.Helper()
	f, err := os.Open(filepath.Join(root, americanEnglishWordsFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var words []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		n++
		w := strings.TrimSpace(sc.Text())
		if w == "" || strings.HasPrefix(w, "#") {
			continue
		}
		if w != strings.ToLower(w) || strings.ContainsAny(w, " \t") {
			t.Fatalf("%s:%d: %q must be one lowercase word", americanEnglishWordsFile, n, w)
		}
		if seen[w] {
			t.Fatalf("%s:%d: duplicate word %q", americanEnglishWordsFile, n, w)
		}
		seen[w] = true
		words = append(words, regexp.QuoteMeta(w))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(words) == 0 {
		t.Fatalf("%s lists no words", americanEnglishWordsFile)
	}
	// Longest first so an alternation never stops at a shorter prefix.
	slices.SortFunc(words, func(a, b string) int { return len(b) - len(a) })
	return regexp.MustCompile(`(?i)\b(` + strings.Join(words, "|") + `)\b`)
}

// loadSpellingAllow returns the allowlist entries that fall inside this
// test's file set (everything outside web/).
func loadSpellingAllow(t *testing.T, root string) []*spellingAllow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, americanEnglishAllowFile))
	if err != nil {
		t.Fatal(err)
	}
	var out []*spellingAllow
	for i, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entry, reason, ok := strings.Cut(line, "#")
		reason = strings.TrimSpace(reason)
		if !ok || reason == "" {
			t.Fatalf("%s:%d: entry has no reason: %q", americanEnglishAllowFile, i+1, line)
		}
		path, tok, ok := strings.Cut(strings.TrimSpace(entry), ":")
		if !ok || path == "" || strings.TrimSpace(tok) == "" {
			t.Fatalf("%s:%d: want <path>:<word or context>  # reason, got %q", americanEnglishAllowFile, i+1, line)
		}
		if strings.HasPrefix(path, "web/") {
			continue
		}
		out = append(out, &spellingAllow{path: path, token: strings.TrimSpace(tok), reason: reason, lineNo: i + 1})
	}
	return out
}

func scanTextForBritish(re *regexp.Regexp, path string, line int, text string, out *[]spellingFinding) {
	for _, m := range re.FindAllString(text, -1) {
		*out = append(*out, spellingFinding{path: path, line: line, word: m, context: text})
	}
}

func scanGoFileForBritish(t *testing.T, re *regexp.Regexp, fset *token.FileSet, abs, rel string, out *[]spellingFinding) {
	t.Helper()
	src, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(fset, abs, src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	if ast.IsGenerated(f) {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("%s: unquote %s: %v", rel, lit.Value, err)
		}
		if singleLowercaseToken.MatchString(s) {
			return true
		}
		start := fset.Position(lit.Pos()).Line
		for i, l := range strings.Split(s, "\n") {
			scanTextForBritish(re, rel, start+i, l, out)
		}
		return true
	})
}

func scanLinesForBritish(t *testing.T, re *regexp.Regexp, abs, rel string, out *[]spellingFinding) {
	t.Helper()
	b, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(b), "\n") {
		scanTextForBritish(re, rel, i+1, l, out)
	}
}

func scanJSONForBritish(t *testing.T, re *regexp.Regexp, abs, rel string, out *[]spellingFinding) {
	t.Helper()
	b, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			if !singleLowercaseToken.MatchString(x) {
				scanTextForBritish(re, rel, 0, x, out)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
}

func collectBritishFindings(t *testing.T, root string, re *regexp.Regexp) []spellingFinding {
	t.Helper()
	var out []spellingFinding
	fset := token.NewFileSet()

	// Go string literals, everywhere outside web/ and the usual skip dirs.
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if rel != "." && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata" || rel == "web") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") {
			scanGoFileForBritish(t, re, fset, p, rel, &out)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Top-level Markdown except the changelog.
	top, err := filepath.Glob(filepath.Join(root, "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range top {
		if strings.HasPrefix(strings.ToUpper(filepath.Base(p)), "CHANGELOG") {
			continue
		}
		scanLinesForBritish(t, re, p, filepath.Base(p), &out)
	}

	// MCP instruction files.
	mcpDocs, err := filepath.Glob(filepath.Join(root, "internal", "mcp", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range mcpDocs {
		rel, _ := filepath.Rel(root, p)
		scanLinesForBritish(t, re, p, filepath.ToSlash(rel), &out)
	}

	// Trees scanned file by file.
	trees := []struct {
		dir  string
		only func(rel string) bool
	}{
		{"docs", func(rel string) bool { return strings.HasSuffix(rel, ".md") }},
		{"skills", func(string) bool { return true }},
		{"internal/collections/templates", func(string) bool { return true }},
	}
	for _, tr := range trees {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(tr.dir)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if !tr.only(rel) {
				return nil
			}
			switch filepath.Ext(rel) {
			case ".json":
				scanJSONForBritish(t, re, p, rel, &out)
			case ".md", ".txt", "":
				scanLinesForBritish(t, re, p, rel, &out)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func allowedSpelling(f spellingFinding, allow []*spellingAllow) bool {
	hit := false
	for _, a := range allow {
		if a.path != f.path {
			continue
		}
		if strings.EqualFold(a.token, f.word) || strings.Contains(f.context, a.token) {
			a.used = true
			hit = true
		}
	}
	return hit
}

func TestAmericanEnglishGuard(t *testing.T) {
	root := repoRootForSpelling(t)
	re := loadBritishWords(t, root)
	allow := loadSpellingAllow(t, root)

	var bad []string
	for _, f := range collectBritishFindings(t, root, re) {
		if allowedSpelling(f, allow) {
			continue
		}
		ctx := strings.TrimSpace(f.context)
		if len(ctx) > 120 {
			ctx = ctx[:120] + "..."
		}
		loc := f.path
		if f.line > 0 {
			loc = fmt.Sprintf("%s:%d", f.path, f.line)
		}
		bad = append(bad, fmt.Sprintf("%s: %q in %q", loc, f.word, ctx))
	}
	for _, a := range allow {
		if !a.used {
			bad = append(bad, fmt.Sprintf("%s:%d: stale allowlist entry %s:%s matches nothing", americanEnglishAllowFile, a.lineNo, a.path, a.token))
		}
	}
	if len(bad) > 0 {
		t.Errorf("%d British spelling finding(s); use the American form, or allowlist a stored value in %s:\n%s",
			len(bad), americanEnglishAllowFile, strings.Join(bad, "\n"))
	}
}
