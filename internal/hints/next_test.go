package hints

import (
	"strings"
	"testing"
)

func TestSelectList_OrderAndCap(t *testing.T) {
	steps := SelectList(ListInput{
		Collection:           "tasks",
		RowCount:             10,
		Offset:               0,
		HasMore:              false,
		Unfiltered:           true,
		CanCreate:            true,
		BlockedCount:         3,
		FirstBlockedRef:      "TASK-12",
		TopActiveStatus:      "in-progress",
		TopActiveStatusCount: 4,
		UnassignedCount:      6,
	})
	if len(steps) != 3 {
		t.Fatalf("len(steps) = %d, want 3: %+v", len(steps), steps)
	}
	wantActions := []string{ActionDeps, ActionListStatus, ActionAssign}
	for i, want := range wantActions {
		if steps[i].Action != want {
			t.Errorf("steps[%d].Action = %q, want %q", i, steps[i].Action, want)
		}
	}
	if steps[0].Count != 3 || steps[0].Args["ref"] != "TASK-12" {
		t.Errorf("steps[0] = %+v, want count=3 ref=TASK-12", steps[0])
	}
	if steps[1].Count != 4 || steps[1].Args["status"] != "in-progress" || steps[1].Args["collection"] != "tasks" {
		t.Errorf("steps[1] = %+v, want count=4 status=in-progress collection=tasks", steps[1])
	}
	if steps[2].Count != 6 {
		t.Errorf("steps[2] = %+v, want count=6", steps[2])
	}

	// Empty unfiltered collection with editor permissions returns create as the sole step.
	created := SelectList(ListInput{
		Collection: "tasks",
		RowCount:   0,
		Offset:     0,
		Unfiltered: true,
		CanCreate:  true,
	})
	if len(created) != 1 || created[0].Action != ActionCreate || created[0].Args["collection"] != "tasks" {
		t.Fatalf("create steps = %+v, want single create for tasks", created)
	}
}

func TestSelectList_NoBlockedNoDeps(t *testing.T) {
	steps := SelectList(ListInput{
		Collection:           "tasks",
		RowCount:             5,
		Unfiltered:           true,
		BlockedCount:         0,
		FirstBlockedRef:      "",
		TopActiveStatus:      "in-progress",
		TopActiveStatusCount: 2,
		UnassignedCount:      3,
	})
	if len(steps) != 2 {
		t.Fatalf("len(steps) = %d, want 2: %+v", len(steps), steps)
	}
	for _, s := range steps {
		if s.Action == ActionDeps {
			t.Fatalf("unexpected deps step when BlockedCount==0: %+v", steps)
		}
	}
	if steps[0].Action != ActionListStatus || steps[1].Action != ActionAssign {
		t.Errorf("steps = %+v, want [list_status, assign]", steps)
	}
}

func TestSelectList_FilteredSkipsStatusAndCreate(t *testing.T) {
	// Empty but filtered collection must not suggest create.
	emptyFiltered := SelectList(ListInput{
		Collection: "tasks",
		RowCount:   0,
		Offset:     0,
		Unfiltered: false,
		CanCreate:  true,
	})
	if len(emptyFiltered) != 0 {
		t.Errorf("empty filtered list returned steps: %+v", emptyFiltered)
	}

	// Non-empty filtered list skips list_status but still keeps deps and assign.
	filtered := SelectList(ListInput{
		Collection:           "tasks",
		RowCount:             5,
		Unfiltered:           false,
		BlockedCount:         2,
		FirstBlockedRef:      "TASK-2",
		TopActiveStatus:      "in-progress",
		TopActiveStatusCount: 2,
		UnassignedCount:      4,
	})
	if len(filtered) != 2 {
		t.Fatalf("len(filtered) = %d, want 2: %+v", len(filtered), filtered)
	}
	if filtered[0].Action != ActionDeps || filtered[1].Action != ActionAssign {
		t.Errorf("filtered steps = %+v, want [deps, assign]", filtered)
	}

	// Assign/role filter skips assign.
	withAssignFilter := SelectList(ListInput{
		Collection:            "tasks",
		RowCount:              5,
		Unfiltered:            false,
		HasAssignOrRoleFilter: true,
		UnassignedCount:       4,
	})
	if len(withAssignFilter) != 0 {
		t.Errorf("assign-filtered list returned steps: %+v", withAssignFilter)
	}
}

func TestSelectList_FloorRendersPlus(t *testing.T) {
	for _, tc := range []struct {
		name    string
		offset  int
		hasMore bool
		want    bool
	}{
		{"first page no more", 0, false, false},
		{"first page has more", 0, true, true},
		{"later page no more", 50, false, true},
		{"later page has more", 50, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := SelectList(ListInput{
				Collection:           "tasks",
				RowCount:             10,
				Offset:               tc.offset,
				HasMore:              tc.hasMore,
				Unfiltered:           true,
				BlockedCount:         3,
				FirstBlockedRef:      "TASK-12",
				TopActiveStatus:      "in-progress",
				TopActiveStatusCount: 4,
				UnassignedCount:      7,
			})
			if len(steps) != 3 {
				t.Fatalf("len(steps) = %d, want 3", len(steps))
			}
			for _, s := range steps {
				if s.Floor != tc.want {
					t.Errorf("step %s Floor = %v, want %v", s.Action, s.Floor, tc.want)
				}
			}
			depsCLI := RenderCLI(steps[0], "")
			statusCLI := RenderCLI(steps[1], "")
			assignCLI := RenderCLI(steps[2], "")
			if tc.want {
				if depsCLI != "3+ blocked; first: pad item deps TASK-12" {
					t.Errorf("depsCLI = %q", depsCLI)
				}
				if statusCLI != "4+ in-progress: pad item list tasks --status in-progress" {
					t.Errorf("statusCLI = %q", statusCLI)
				}
				if assignCLI != "7+ unassigned (action: assign)" {
					t.Errorf("assignCLI = %q", assignCLI)
				}
			} else {
				if depsCLI != "3 blocked; first: pad item deps TASK-12" {
					t.Errorf("depsCLI = %q", depsCLI)
				}
				if statusCLI != "4 in-progress: pad item list tasks --status in-progress" {
					t.Errorf("statusCLI = %q", statusCLI)
				}
				if assignCLI != "7 unassigned (action: assign)" {
					t.Errorf("assignCLI = %q", assignCLI)
				}
			}
		})
	}
}

func TestSelectShow_Order(t *testing.T) {
	// All four present -> capped at 3 in priority order: deps, list_children, comments.
	steps := SelectShow(ShowInput{
		ItemRef:      "TASK-5",
		OpenBlockers: 2,
		OpenChildren: 4,
		CommentCount: 3,
		ParentRef:    "PLAN-3",
	})
	if len(steps) != 3 {
		t.Fatalf("len(steps) = %d, want 3: %+v", len(steps), steps)
	}
	if steps[0].Action != ActionDeps || steps[1].Action != ActionListChildren || steps[2].Action != ActionComments {
		t.Fatalf("order = [%s, %s, %s], want [deps, list_children, comments]", steps[0].Action, steps[1].Action, steps[2].Action)
	}
	if got := RenderCLI(steps[0], ""); got != "blocked by 2 open: pad item deps TASK-5" {
		t.Errorf("deps CLI = %q", got)
	}
	if got := RenderCLI(steps[1], ""); got != "4 open children: pad item list --parent TASK-5" {
		t.Errorf("children CLI = %q", got)
	}
	if got := RenderCLI(steps[2], ""); got != "3 comments: pad item comments TASK-5" {
		t.Errorf("comments CLI = %q", got)
	}

	// Without comments, show_parent fits as the third step.
	withParent := SelectShow(ShowInput{
		ItemRef:      "TASK-5",
		OpenBlockers: 2,
		OpenChildren: 4,
		ParentRef:    "PLAN-3",
	})
	if len(withParent) != 3 || withParent[2].Action != ActionShowParent {
		t.Fatalf("withParent = %+v, want show_parent third", withParent)
	}
	if got := RenderCLI(withParent[2], ""); got != "parent: pad item show PLAN-3" {
		t.Errorf("parent CLI = %q", got)
	}
	if got := RenderMCP(withParent[2], "ws"); got != "parent: pad_item action=get workspace=ws ref=PLAN-3" {
		t.Errorf("parent MCP = %q", got)
	}

	// Archived item yields no steps.
	archived := SelectShow(ShowInput{
		ItemRef:      "TASK-5",
		Archived:     true,
		OpenBlockers: 2,
		OpenChildren: 4,
		CommentCount: 2,
		ParentRef:    "PLAN-3",
	})
	if len(archived) != 0 {
		t.Errorf("archived show steps = %+v, want empty", archived)
	}
}

func TestSanitize_UnknownActionDropped(t *testing.T) {
	in := []Next{
		{Action: "delete", Args: map[string]string{"ref": "TASK-1"}},
		{Action: "shell", Args: map[string]string{"cmd": "whoami"}},
		{Action: ActionShowParent, Args: map[string]string{"ref": "PLAN-3"}},
	}
	got := Sanitize(in)
	if len(got) != 1 || got[0].Action != ActionShowParent {
		t.Fatalf("Sanitize = %+v, want only show_parent", got)
	}
}

func TestSanitize_ValueWithSpaceOrSemicolonDropped(t *testing.T) {
	in := []Next{
		{Action: ActionListStatus, Count: 2, Args: map[string]string{"status": "needs review", "collection": "tasks"}},
		{Action: ActionDeps, Count: 1, Args: map[string]string{"ref": "T;rm", "scope": "list"}},
		{Action: ActionShowParent, Args: map[string]string{"ref": "PLAN-1\nrm -rf /"}},
		{Action: ActionComments, Count: 2, Args: map[string]string{"ref": "TASK-5"}},
	}
	got := Sanitize(in)
	if len(got) != 1 || got[0].Action != ActionComments || got[0].Args["ref"] != "TASK-5" {
		t.Fatalf("Sanitize = %+v, want only clean comments step", got)
	}
}

func TestSanitize_ValueOver64BytesDropped(t *testing.T) {
	okVal := strings.Repeat("a", 64)
	tooLong := strings.Repeat("a", 65)
	in := []Next{
		{Action: ActionShowParent, Args: map[string]string{"ref": tooLong}},
		{Action: ActionShowParent, Args: map[string]string{"ref": okVal}},
	}
	got := Sanitize(in)
	if len(got) != 1 || got[0].Args["ref"] != okVal {
		t.Fatalf("Sanitize = %+v, want only 64-byte value kept", got)
	}
}

func TestRender_WorkspaceFlagQuoting(t *testing.T) {
	step := Next{Action: ActionShowParent, Args: map[string]string{"ref": "PLAN-3"}}

	if got := RenderCLI(step, ""); got != "parent: pad item show PLAN-3" {
		t.Errorf("empty wsFlag = %q", got)
	}
	if got := RenderCLI(step, "my-ws_1.0:prod"); got != "parent: pad item show PLAN-3 --workspace my-ws_1.0:prod" {
		t.Errorf("safe wsFlag = %q", got)
	}
	if got := RenderCLI(step, "my ws"); got != "parent: pad item show PLAN-3 --workspace 'my ws'" {
		t.Errorf("space wsFlag = %q", got)
	}
	if got := RenderCLI(step, "a'b;rm"); got != `parent: pad item show PLAN-3 --workspace 'a'\''b;rm'` {
		t.Errorf("quote wsFlag = %q", got)
	}
	if got := RenderMCP(step, "my ws"); got != "" {
		t.Errorf("invalid MCP ws = %q, want empty", got)
	}
	if got := RenderMCP(step, "good-ws"); got != "parent: pad_item action=get workspace=good-ws ref=PLAN-3" {
		t.Errorf("valid MCP ws = %q", got)
	}
}

func TestEncodeHeader_ASCIIRoundTrip(t *testing.T) {
	in := NextSet{
		WS: "café-🚀",
		Next: []Next{
			{Action: ActionDeps, Count: 2, Floor: true, Args: map[string]string{"ref": "TASK-5", "scope": "list"}},
			{Action: ActionAssign, Count: 9},
		},
	}
	encoded, ok := EncodeHeader(in)
	if !ok {
		t.Fatal("EncodeHeader returned ok=false, want true")
	}
	for i := 0; i < len(encoded); i++ {
		if encoded[i] < 0x20 || encoded[i] > 0x7e {
			t.Fatalf("encoded header contains non-ASCII byte 0x%02x in %q", encoded[i], encoded)
		}
	}
	if !strings.Contains(encoded, `\u00e9`) {
		t.Errorf("expected \\u00e9 escape in %q", encoded)
	}
	decoded := DecodeHeader(encoded)
	if decoded == nil {
		t.Fatalf("DecodeHeader(%q) = nil", encoded)
	}
	if decoded.WS != in.WS {
		t.Errorf("decoded.WS = %q, want %q", decoded.WS, in.WS)
	}
	if len(decoded.Next) != 2 || decoded.Next[0].Action != ActionDeps || decoded.Next[0].Count != 2 || !decoded.Next[0].Floor {
		t.Errorf("decoded.Next = %+v", decoded.Next)
	}
}

func TestEncodeHeader_Over1KBNoHeader(t *testing.T) {
	// Empty steps -> no header.
	if _, ok := EncodeHeader(NextSet{WS: "ws"}); ok {
		t.Error("expected ok=false for empty steps")
	}

	// Build a NextSet whose encoded JSON exceeds 1024 bytes using valid 64-byte values.
	v := strings.Repeat("x", 64)
	hugeArgs := map[string]string{
		"ref": v, "a": v, "b": v, "c": v, "d": v, "e": v, "f": v, "g": v,
	}
	in := NextSet{
		WS: "ws",
		Next: []Next{
			{Action: ActionDeps, Count: 1, Args: hugeArgs},
			{Action: ActionComments, Count: 2, Args: hugeArgs},
			{Action: ActionShowParent, Args: hugeArgs},
		},
	}
	if encoded, ok := EncodeHeader(in); ok {
		t.Fatalf("expected ok=false when encoded length (%d) > 1024", len(encoded))
	}
}

func TestDecodeHeader_MalformedNil(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"{not json",
		`{"ws":"ws","next":[]}`,
		`{"ws":"ws","next":[{"action":"rm","args":{"ref":"TASK-1"}}]}`,
		`{"ws":"ws","next":[{"action":"deps","count":1,"args":{"ref":"bad ref"}}]}`,
	}
	for _, raw := range cases {
		if got := DecodeHeader(raw); got != nil {
			t.Errorf("DecodeHeader(%q) = %+v, want nil", raw, got)
		}
	}
}

func TestRender_ActKindsHaveNoCommand(t *testing.T) {
	step := Next{Action: ActionAssign, Count: 31}
	cliText := RenderCLI(step, "acme")
	mcpText := RenderMCP(step, "acme")
	want := "31 unassigned (action: assign)"
	if cliText != want {
		t.Errorf("RenderCLI(assign) = %q, want %q", cliText, want)
	}
	if mcpText != want {
		t.Errorf("RenderMCP(assign) = %q, want %q", mcpText, want)
	}
	if strings.Contains(cliText, "pad ") || strings.Contains(cliText, "--workspace") {
		t.Errorf("CLI assign hint must not contain a runnable command: %q", cliText)
	}
	if strings.Contains(mcpText, "pad_item") || strings.Contains(mcpText, "workspace=") {
		t.Errorf("MCP assign hint must not contain a runnable command: %q", mcpText)
	}
}
