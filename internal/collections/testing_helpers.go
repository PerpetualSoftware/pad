package collections

import "io/fs"

// LoadTemplatesForTesting loads workspace templates from fsys, a filesystem
// rooted at a template data directory laid out like the embedded one
// (index.json plus one directory per template), with every load-time check
// the shipped templates go through. It lets a test outside this package seed
// a template the binary does not ship (TASK-4918).
//
// Production code MUST NOT call this. The "ForTesting" suffix is the grep
// signal — any non-test caller is a bug.
func LoadTemplatesForTesting(fsys fs.FS) ([]WorkspaceTemplate, error) {
	return loadTemplates(fsys)
}
