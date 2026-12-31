package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/spf13/cobra"
)

// A write whose flags need neither the stored item nor the collection schema
// is one request. The writes that do need them keep their reads.
func TestItemWritesSkipUnneededReads(t *testing.T) {
	const (
		getItem   = "GET /api/v1/workspaces/demo/items/TASK-5"
		getSchema = "GET /api/v1/workspaces/demo/collections/tasks"
		patchItem = "PATCH /api/v1/workspaces/demo/items/TASK-5"
		postItem  = "POST /api/v1/workspaces/demo/collections/tasks/items"
	)
	for _, tc := range []struct {
		name string
		cmd  func() *cobra.Command
		args []string
		want []string
	}{
		{"create, title only", createCmd, []string{"tasks", "New"}, []string{postItem}},
		{"create, --field", createCmd, []string{"tasks", "New", "--field", "n=3"}, []string{getSchema, postItem}},
		{"update, status and comment", updateCmd, []string{"TASK-5", "--status", "done", "--comment", "why"}, []string{patchItem}},
		{"update, title", updateCmd, []string{"TASK-5", "--title", "New"}, []string{patchItem}},
		{"update, --field", updateCmd, []string{"TASK-5", "--field", "n=3"}, []string{getItem, getSchema, patchItem}},
		{"update, --fields-json", updateCmd, []string{"TASK-5", "--fields-json", `{"n":3}`}, []string{getItem, getSchema, patchItem}},
		{"update, --clear-parent", updateCmd, []string{"TASK-5", "--clear-parent"}, []string{getItem, getSchema, patchItem}},
		{"update, body", updateCmd, []string{"TASK-5", "--content", "new body"}, []string{getItem, patchItem}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.Method+" "+r.URL.Path)
				_ = json.NewEncoder(w).Encode(models.Item{Slug: "task-5", CollectionSlug: "tasks"})
			}))
			formatFlag = "table"
			cmd := tc.cmd()
			cmd.SetArgs(tc.args)
			var err error
			captureStdout(t, func() { err = cmd.Execute() })
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("requests\n got %v\nwant %v", got, tc.want)
			}
		})
	}
}
