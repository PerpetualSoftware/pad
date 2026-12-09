package main

import (
	"fmt"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// jsonContractEnv is a real server over a real store with two seeded tasks.
type jsonContractEnv struct {
	url  string
	refA string
	refB string
}

func newJSONContractEnv(t *testing.T, open func(*testing.T) *store.Store) *jsonContractEnv {
	t.Helper()
	s := open(t)
	api := padserver.New(s)
	t.Cleanup(api.Stop)
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Demo", Slug: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.GetCollectionBySlug(ws.ID, "tasks")
	if err != nil || tasks == nil {
		t.Fatalf("tasks collection: %v", err)
	}
	ref := func(title string) string {
		it, err := s.CreateItem(ws.ID, tasks.ID, models.ItemCreate{Title: title, Fields: `{"status":"open","priority":"high"}`})
		if err != nil {
			t.Fatal(err)
		}
		if it.ItemNumber == nil {
			t.Fatalf("%s has no item number", title)
		}
		return fmt.Sprintf("%s-%d", tasks.Prefix, *it.ItemNumber)
	}
	env := &jsonContractEnv{refA: ref("Task A"), refB: ref("Task B")}
	srv := setupFormatRoutingTest(t, api)
	env.url = srv.URL + "/"
	return env
}

// run executes one pad command line against the env with --format json and
// returns what it printed on stdout and stderr.
func (e *jsonContractEnv) run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := newRootCmd()
	root.SilenceUsage, root.SilenceErrors = true, true
	root.SetArgs(append(append([]string{}, args...), "--workspace", "demo", "--url", e.url, "--format", "json"))
	var err error
	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdoutDraining(t, func() { err = root.Execute() })
	})
	return stdout, stderr, err
}

// An item with no reminders lists them as an empty array, not null.
func TestJSONShapes_EmptyRemindersIsEmptyArray(t *testing.T) {
	env := newJSONContractEnv(t, storetest.NewSQLite)
	out, errOut, err := env.run(t, "item", "reminders", env.refA)
	if err != nil {
		t.Fatalf("item reminders: %v (stderr %q)", err, errOut)
	}
	if out != "[]\n" {
		t.Fatalf("item reminders with none printed %q, want %q", out, "[]\n")
	}
}
